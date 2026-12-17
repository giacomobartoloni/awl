package awl

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/knights-analytics/hugot"
	"github.com/knights-analytics/hugot/backends"
	"github.com/knights-analytics/hugot/pipelines"
	"github.com/knights-analytics/hugot/util/vectorutil"
)

const (
	graniteModelID       = "ibm-granite/granite-embedding-97m-multilingual-r2"
	graniteModelRevision = "d0638e6c9b1f30388df3fd3187951b547c422883"
	graniteTokenizerID   = "github.com/gomlx/go-huggingface:sha256:35d83797c05b91864acedebd9f1ac11c03a661fa25ee02b9e3e6d8639030c087"
	graniteOutputName    = "last_hidden_state"
	graniteEmbeddingSize = 384
	graniteMaximumTokens = 32768
	maxSemanticBatchSize = 8
)

//go:embed semantic_model_manifest.json
var graniteManifestBytes []byte

type graniteArtifactManifest struct {
	ModelID  string            `json:"model_id"`
	Revision string            `json:"revision"`
	Files    []graniteArtifact `json:"files"`
}

type graniteArtifact struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type graniteSemanticModel struct {
	session  *hugot.Session
	pipeline *pipelines.FeatureExtractionPipeline
	model    *backends.Model
	profile  semanticProfile
}

func openGraniteSemanticModel(ctx context.Context, modelDir string) (*graniteSemanticModel, error) {
	if modelDir == "" {
		return nil, fail("SEMANTIC_MODEL_UNAVAILABLE", "semantic mode requires --model-dir for an explicitly provisioned local model")
	}
	modelDir, err := filepath.Abs(modelDir)
	if err != nil {
		return nil, fail("SEMANTIC_MODEL_UNAVAILABLE", "cannot resolve the local model directory")
	}
	info, err := os.Stat(modelDir)
	if err != nil || !info.IsDir() {
		return nil, fail("SEMANTIC_MODEL_UNAVAILABLE", "--model-dir must name a provisioned local Granite model directory")
	}
	manifestHash, err := verifyGraniteArtifacts(ctx, modelDir)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, searchScanError(ctx, err)
	}

	session, err := hugot.NewGoSession(ctx)
	if err != nil {
		return nil, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("create local GoMLX session: %v", err))
	}
	keepSession := false
	defer func() {
		if !keepSession {
			_ = session.Destroy()
		}
	}()
	pipeline, err := session.NewPipeline(hugot.FeatureExtractionConfig{
		ModelPath:    modelDir,
		OnnxFilename: "onnx/model.onnx",
		Name:         "awl-granite-r2-97m",
		Options:      []hugot.FeatureExtractionOption{pipelines.WithOutputName(graniteOutputName)},
	})
	if err != nil {
		return nil, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("load the pinned local Granite model: %v", err))
	}
	model := pipeline.GetModel()
	if err := validateGraniteModel(model); err != nil {
		return nil, fail("SEMANTIC_MODEL_UNAVAILABLE", err.Error())
	}
	if err := ctx.Err(); err != nil {
		return nil, searchScanError(ctx, err)
	}

	profile := graniteSemanticProfile(manifestHash)
	if _, _, err := profile.identity(); err != nil {
		return nil, err
	}
	keepSession = true
	return &graniteSemanticModel{session: session, pipeline: pipeline, model: model, profile: profile}, nil
}

func (m *graniteSemanticModel) close() error {
	return m.session.Destroy()
}

func semanticOperationContext(timeout time.Duration) (context.Context, func()) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	return ctx, func() {
		cancel()
		stop()
	}
}

func (m *graniteSemanticModel) embed(ctx context.Context, texts []string) ([][]float32, error) {
	embeddings := make([][]float32, len(texts))
	for start := 0; start < len(texts); start += maxSemanticBatchSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end := min(start+maxSemanticBatchSize, len(texts))
		batch := texts[start:end]
		if err := m.validateInputs(batch); err != nil {
			return nil, err
		}
		raw, err := m.pipeline.RunRaw(ctx, batch)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fail("SEMANTIC_INFERENCE_FAILED", fmt.Sprintf("run Granite inference batch: %v", err))
		}
		// GoMLX inference is synchronous and cannot be interrupted mid-call. Stop
		// before the next batch and discard this result if cancellation arrived.
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		batchEmbeddings, err := graniteCLSEmbeddings(raw)
		if err != nil {
			return nil, fail("SEMANTIC_INFERENCE_FAILED", err.Error())
		}
		copy(embeddings[start:end], batchEmbeddings)
	}
	return embeddings, nil
}

func (m *graniteSemanticModel) validateInputs(texts []string) error {
	for i, text := range texts {
		if !utf8.ValidString(text) {
			return fail("INVALID_CONTENT", "semantic input must be valid UTF-8")
		}
		if len(text) > maxSemanticPassageBytes {
			return fail("SEARCH_LIMIT", "semantic input exceeds the 2048-byte passage limit")
		}
		tokenCount := len(m.model.Tokenizer.GoTokenizer.Tokenizer.EncodeWithAnnotations(text).IDs)
		if tokenCount > graniteMaximumTokens {
			return fail("SEARCH_LIMIT", fmt.Sprintf("semantic input %d has %d tokens; refusing truncation above the %d-token model limit", i, tokenCount, graniteMaximumTokens))
		}
	}
	return nil
}

func verifyGraniteArtifacts(ctx context.Context, modelDir string) (string, error) {
	var manifest graniteArtifactManifest
	if err := json.Unmarshal(graniteManifestBytes, &manifest); err != nil {
		return "", fail("SEMANTIC_MODEL_UNAVAILABLE", "embedded Granite artifact manifest is invalid")
	}
	if manifest.ModelID != graniteModelID || manifest.Revision != graniteModelRevision || len(manifest.Files) == 0 {
		return "", fail("SEMANTIC_MODEL_UNAVAILABLE", "embedded artifact manifest does not pin the supported Granite revision")
	}

	seen := make(map[string]struct{}, len(manifest.Files))
	for _, artifact := range manifest.Files {
		if artifact.Path == "" || !filepath.IsLocal(artifact.Path) || artifact.Path == "." {
			return "", fail("SEMANTIC_MODEL_UNAVAILABLE", "embedded artifact manifest contains an unsafe path")
		}
		if _, ok := seen[artifact.Path]; ok {
			return "", fail("SEMANTIC_MODEL_UNAVAILABLE", "embedded artifact manifest contains a duplicate path")
		}
		seen[artifact.Path] = struct{}{}
		if err := ctx.Err(); err != nil {
			return "", searchScanError(ctx, err)
		}
		path := filepath.Join(modelDir, filepath.FromSlash(artifact.Path))
		file, err := os.Open(path)
		if err != nil {
			return "", fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("open pinned model artifact %q: %v", artifact.Path, err))
		}
		info, statErr := file.Stat()
		if statErr != nil || !info.Mode().IsRegular() {
			_ = file.Close()
			return "", fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("pinned model artifact %q is not a regular file", artifact.Path))
		}
		hasher := sha256.New()
		buffer := make([]byte, 128<<10)
		for {
			if err := ctx.Err(); err != nil {
				_ = file.Close()
				return "", searchScanError(ctx, err)
			}
			n, readErr := file.Read(buffer)
			if n > 0 {
				_, _ = hasher.Write(buffer[:n])
			}
			if readErr != nil {
				if !errors.Is(readErr, io.EOF) {
					_ = file.Close()
					return "", fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("read pinned model artifact %q: %v", artifact.Path, readErr))
				}
				break
			}
		}
		closeErr := file.Close()
		if closeErr != nil {
			return "", fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("close pinned model artifact %q: %v", artifact.Path, closeErr))
		}
		if actual := hex.EncodeToString(hasher.Sum(nil)); actual != artifact.SHA256 {
			return "", fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("pinned model artifact %q has SHA-256 %s; expected %s", artifact.Path, actual, artifact.SHA256))
		}
	}
	digest := sha256.Sum256(graniteManifestBytes)
	return hex.EncodeToString(digest[:]), nil
}

func validateGraniteModel(model *backends.Model) error {
	if model == nil || model.GoMLXModel == nil {
		return errors.New("the pinned Granite model did not load with Hugot's GoMLX backend")
	}
	if model.MaxPositionEmbeddings != graniteMaximumTokens {
		return fmt.Errorf("pinned Granite model has max_position_embeddings=%d; expected %d", model.MaxPositionEmbeddings, graniteMaximumTokens)
	}
	if model.Tokenizer == nil || model.Tokenizer.GoTokenizer == nil || model.Tokenizer.GoTokenizer.Tokenizer == nil {
		return errors.New("pinned Granite model did not load Hugot's Go tokenizer")
	}
	if len(model.InputsMeta) != 2 || model.InputsMeta[0].Name != "input_ids" || model.InputsMeta[1].Name != "attention_mask" {
		return fmt.Errorf("pinned Granite model has unexpected inputs: %v", model.InputsMeta)
	}
	if len(model.OutputsMeta) != 1 || model.OutputsMeta[0].Name != graniteOutputName || len(model.OutputsMeta[0].Dimensions) != 3 || model.OutputsMeta[0].Dimensions[2] != graniteEmbeddingSize {
		return fmt.Errorf("pinned Granite model has unexpected outputs: %v", model.OutputsMeta)
	}
	return nil
}

func graniteCLSEmbeddings(raw *pipelines.RawFeatureOutput) ([][]float32, error) {
	if raw == nil || raw.OutputName != graniteOutputName || len(raw.Dimensions) != 3 || raw.Dimensions[2] != graniteEmbeddingSize {
		return nil, errors.New("pinned Granite model returned an unexpected raw output")
	}
	if len(raw.HiddenStates) != int(raw.Dimensions[0]) {
		return nil, errors.New("pinned Granite model output batch size does not match")
	}
	embeddings := make([][]float32, len(raw.HiddenStates))
	profile := pinnedGraniteProfile()
	for i, tokens := range raw.HiddenStates {
		if len(tokens) == 0 || len(tokens[0]) != graniteEmbeddingSize {
			return nil, fmt.Errorf("pinned Granite output %d has no CLS vector", i)
		}
		embedding := vectorutil.Normalize(append([]float32(nil), tokens[0]...), 2)
		if _, err := encodeSemanticVector(profile, embedding); err != nil {
			return nil, fmt.Errorf("pinned Granite output %d is invalid: %w", i, err)
		}
		embeddings[i] = embedding
	}
	return embeddings, nil
}

func graniteSemanticProfile(manifestHash string) semanticProfile {
	return semanticProfile{
		Model:                   graniteModelID,
		Revision:                graniteModelRevision,
		ArtifactDigest:          "sha256:" + manifestHash,
		TokenizerImplementation: graniteTokenizerID,
		Preprocessing:           "raw-markdown-utf8-v1",
		Dimension:               graniteEmbeddingSize,
		Encoding:                "float32-le",
		Pooling:                 "cls-token-l2",
		Normalized:              true,
		Metric:                  "cosine",
	}
}

func pinnedGraniteProfile() semanticProfile {
	digest := sha256.Sum256(graniteManifestBytes)
	return graniteSemanticProfile(hex.EncodeToString(digest[:]))
}
