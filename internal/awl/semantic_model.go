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
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/knights-analytics/hugot"
	"github.com/knights-analytics/hugot/backends"
	"github.com/knights-analytics/hugot/pipelines"
	"github.com/knights-analytics/hugot/util/vectorutil"
)

const (
	graniteModelID                = "ibm-granite/granite-embedding-97m-multilingual-r2"
	graniteModelRevision          = "d0638e6c9b1f30388df3fd3187951b547c422883"
	graniteTokenizerID            = "github.com/gomlx/go-huggingface:sha256:35d83797c05b91864acedebd9f1ac11c03a661fa25ee02b9e3e6d8639030c087"
	graniteOutputName             = "last_hidden_state"
	graniteEmbeddingSize          = 384
	graniteMaximumTokens          = 32768
	maxSemanticBatchSize          = 8
	maxSemanticModelArtifactBytes = 1 << 30
	maxSemanticModelCacheBytes    = 2 << 30
	semanticModelProvisionTimeout = 30 * time.Minute
)

//go:embed semantic_model_manifest.json
var graniteManifestBytes []byte

type graniteArtifactManifest struct {
	ModelID  string                  `json:"model_id"`
	Revision string                  `json:"revision"`
	Files    []semanticModelArtifact `json:"files"`
}

type semanticModelArtifact struct {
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
	manifestHash := ""
	if modelDir == "" {
		var err error
		modelDir, err = downloadGraniteModel(ctx)
		if err != nil {
			return nil, err
		}
		digest := sha256.Sum256(graniteManifestBytes)
		manifestHash = hex.EncodeToString(digest[:])
	}
	modelDir, err := filepath.Abs(modelDir)
	if err != nil {
		return nil, fail("SEMANTIC_MODEL_UNAVAILABLE", "cannot resolve the local model directory")
	}
	info, err := os.Stat(modelDir)
	if err != nil || !info.IsDir() {
		return nil, fail("SEMANTIC_MODEL_UNAVAILABLE", "--model-dir must name a provisioned local Granite model directory")
	}
	if manifestHash == "" {
		manifestHash, err = verifyGraniteArtifacts(ctx, modelDir)
		if err != nil {
			return nil, err
		}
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

func downloadGraniteModel(ctx context.Context) (string, error) {
	var manifest graniteArtifactManifest
	if err := json.Unmarshal(graniteManifestBytes, &manifest); err != nil {
		return "", fail("SEMANTIC_MODEL_UNAVAILABLE", "embedded Granite artifact manifest is invalid")
	}
	if manifest.ModelID != graniteModelID || manifest.Revision != graniteModelRevision || len(manifest.Files) == 0 {
		return "", fail("SEMANTIC_MODEL_UNAVAILABLE", "embedded artifact manifest does not pin the supported Granite revision")
	}
	return downloadPinnedSemanticModel(ctx, manifest.ModelID, manifest.Revision, manifest.Files)
}

func downloadPinnedSemanticModel(ctx context.Context, modelID, revision string, artifacts []semanticModelArtifact) (string, error) {
	cacheRoot, err := os.UserCacheDir()
	if err != nil {
		return "", fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("resolve the user cache directory: %v", err))
	}
	return downloadPinnedSemanticModelToCache(ctx, cacheRoot, modelID, revision, artifacts)
}

func downloadPinnedSemanticModelToCache(ctx context.Context, cacheRoot, modelID, revision string, artifacts []semanticModelArtifact) (string, error) {
	if cacheRoot == "" || !validHubModelID(modelID) || len(revision) != 40 || len(artifacts) == 0 {
		return "", fail("SEMANTIC_MODEL_UNAVAILABLE", "pinned semantic model metadata is incomplete or invalid")
	}
	if _, err := hex.DecodeString(revision); err != nil {
		return "", fail("SEMANTIC_MODEL_UNAVAILABLE", "pinned semantic model revision is not a commit hash")
	}

	files := make(map[string]struct{}, len(artifacts))
	for _, artifact := range artifacts {
		if artifact.Path == "" || !filepath.IsLocal(artifact.Path) || artifact.Path == "." || strings.ContainsRune(artifact.Path, 92) || strings.ContainsRune(artifact.Path, ':') {
			return "", fail("SEMANTIC_MODEL_UNAVAILABLE", "pinned semantic model manifest contains an unsafe path")
		}
		if _, ok := files[artifact.Path]; ok {
			return "", fail("SEMANTIC_MODEL_UNAVAILABLE", "pinned semantic model manifest contains a duplicate path")
		}
		files[artifact.Path] = struct{}{}
	}

	snapshotDir := filepath.Join(cacheRoot, "awl", "models", filepath.FromSlash(modelID), revision)
	if err := os.MkdirAll(snapshotDir, 0o700); err != nil {
		return "", fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("create the AWL model cache: %v", err))
	}

	var missing []semanticModelArtifact
	totalBytes := int64(0)
	for _, artifact := range artifacts {
		if err := ctx.Err(); err != nil {
			return "", fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("pinned semantic model provisioning was canceled or timed out: %v", err))
		}
		path := filepath.Join(snapshotDir, filepath.FromSlash(artifact.Path))
		cached, size, err := cachedSemanticArtifact(ctx, path, artifact)
		if err != nil {
			return "", err
		}
		if !cached {
			missing = append(missing, artifact)
			continue
		}
		totalBytes += size
		if totalBytes > maxSemanticModelCacheBytes {
			return "", fail("SEMANTIC_MODEL_UNAVAILABLE", "cached semantic model exceeds the 2 GiB provisioning limit")
		}
	}
	if len(missing) == 0 {
		return snapshotDir, nil
	}
	if huggingFaceOffline() {
		return "", fail("SEMANTIC_MODEL_UNAVAILABLE", "the pinned semantic model is not fully cached and HF_HUB_OFFLINE=1; provide --model-dir or unset HF_HUB_OFFLINE while online")
	}
	if err := ctx.Err(); err != nil {
		return "", fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("pinned semantic model provisioning was canceled or timed out: %v", err))
	}
	endpoint, err := huggingFaceEndpoint()
	if err != nil {
		return "", fail("SEMANTIC_MODEL_UNAVAILABLE", err.Error())
	}
	client := semanticModelHTTPClient()
	fmt.Fprintf(os.Stderr, "Downloading pinned semantic model %s at %s (%d files)\n", modelID, revision, len(missing))

	for _, artifact := range missing {
		if err := ctx.Err(); err != nil {
			return "", fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("pinned semantic model provisioning was canceled or timed out: %v", err))
		}
		remaining := maxSemanticModelCacheBytes - totalBytes
		if remaining <= 0 {
			return "", fail("SEMANTIC_MODEL_UNAVAILABLE", "pinned semantic model exceeds the 2 GiB provisioning limit")
		}
		maxBytes := min(maxSemanticModelArtifactBytes, remaining)
		size, err := downloadPinnedSemanticArtifact(ctx, client, endpoint, modelID, revision, artifact, filepath.Join(snapshotDir, filepath.FromSlash(artifact.Path)), maxBytes)
		if err != nil {
			return "", err
		}
		totalBytes += size
	}
	return snapshotDir, nil
}

func validHubModelID(modelID string) bool {
	parts := strings.Split(modelID, "/")
	if len(parts) != 2 {
		return false
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return false
		}
		for _, r := range part {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
				return false
			}
		}
	}
	return true
}

func huggingFaceEndpoint() (string, error) {
	endpoint := strings.TrimRight(strings.TrimSpace(os.Getenv("HF_ENDPOINT")), "/")
	if endpoint == "" {
		endpoint = "https://huggingface.co"
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || !secureModelDownloadURL(parsed) {
		return "", errors.New("HF_ENDPOINT must be an HTTPS URL without user information, query, or fragment")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

func secureModelDownloadURL(u *url.URL) bool {
	if u == nil {
		return false
	}
	if u.Scheme == "https" && u.Hostname() != "" && u.User == nil {
		return true
	}
	if u.Scheme != "http" {
		return false
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func semanticModelHTTPClient() *http.Client {
	return &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many Hugging Face redirects")
			}
			if req.URL.Scheme != "https" || req.URL.Hostname() == "" || req.URL.User != nil {
				return errors.New("refusing a non-HTTPS Hugging Face redirect")
			}
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
			return nil
		},
	}
}

func downloadPinnedSemanticArtifact(ctx context.Context, client *http.Client, endpoint, modelID, revision string, artifact semanticModelArtifact, destination string, maxBytes int64) (int64, error) {
	if maxBytes <= 0 {
		return 0, fail("SEMANTIC_MODEL_UNAVAILABLE", "pinned semantic model exceeds the 2 GiB provisioning limit")
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		return 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("create model cache path for %q: %v", artifact.Path, err))
	}
	artifactURL := pinnedSemanticArtifactURL(endpoint, modelID, revision, artifact.Path)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, artifactURL, nil)
	if err != nil {
		return 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("create model download request for %q: %v", artifact.Path, err))
	}
	request.Header.Set("Accept", "application/octet-stream")
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("pinned semantic model provisioning was canceled or timed out: %v", ctx.Err()))
		}
		return 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("download pinned model artifact %q: %v", artifact.Path, err))
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("download pinned model artifact %q returned HTTP %s", artifact.Path, response.Status))
	}
	if response.ContentLength > maxBytes {
		return 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("model artifact %q exceeds the provisioning size limit", artifact.Path))
	}

	file, err := os.CreateTemp(filepath.Dir(destination), ".awl-model-download-*")
	if err != nil {
		return 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("create temporary model artifact %q: %v", artifact.Path, err))
	}
	tempPath := file.Name()
	defer os.Remove(tempPath)

	hasher := sha256.New()
	size, copyErr := io.Copy(io.MultiWriter(file, hasher), io.LimitReader(response.Body, maxBytes+1))
	if copyErr != nil {
		_ = file.Close()
		return 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("read model artifact %q: %v", artifact.Path, copyErr))
	}
	if size > maxBytes {
		_ = file.Close()
		return 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("model artifact %q exceeds the provisioning size limit", artifact.Path))
	}
	if actual := hex.EncodeToString(hasher.Sum(nil)); actual != artifact.SHA256 {
		_ = file.Close()
		return 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("model artifact %q has SHA-256 %s; expected %s", artifact.Path, actual, artifact.SHA256))
	}
	if err := ctx.Err(); err != nil {
		_ = file.Close()
		return 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("pinned semantic model provisioning was canceled or timed out: %v", err))
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("sync temporary model artifact %q: %v", artifact.Path, err))
	}
	if err := file.Close(); err != nil {
		return 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("close temporary model artifact %q: %v", artifact.Path, err))
	}
	if err := os.Rename(tempPath, destination); err != nil {
		if cached, _, cacheErr := cachedSemanticArtifact(ctx, destination, artifact); cacheErr == nil && cached {
			return size, nil
		}
		return 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("publish model artifact %q into the AWL cache: %v", artifact.Path, err))
	}
	return size, nil
}

func pinnedSemanticArtifactURL(endpoint, modelID, revision, artifactPath string) string {
	escapeSegments := func(value string) string {
		parts := strings.Split(value, "/")
		for i := range parts {
			parts[i] = url.PathEscape(parts[i])
		}
		return strings.Join(parts, "/")
	}
	return endpoint + "/" + escapeSegments(modelID) + "/resolve/" + revision + "/" + escapeSegments(artifactPath)
}

func cachedSemanticArtifact(ctx context.Context, path string, artifact semanticModelArtifact) (bool, int64, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, 0, nil
	}
	if err != nil {
		return false, 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("inspect cached model artifact %q: %v", artifact.Path, err))
	}
	if !info.Mode().IsRegular() {
		return false, 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("cached model artifact %q is not a regular file", artifact.Path))
	}
	if info.Size() > maxSemanticModelArtifactBytes {
		return false, 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("cached model artifact %q exceeds the 1 GiB provisioning limit", artifact.Path))
	}

	file, err := os.Open(path)
	if err != nil {
		return false, 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("open cached model artifact %q: %v", artifact.Path, err))
	}
	hasher := sha256.New()
	buffer := make([]byte, 128<<10)
	for {
		if err := ctx.Err(); err != nil {
			_ = file.Close()
			return false, 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("pinned semantic model provisioning was canceled or timed out: %v", err))
		}
		n, readErr := file.Read(buffer)
		if n > 0 {
			_, _ = hasher.Write(buffer[:n])
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			_ = file.Close()
			return false, 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("read cached model artifact %q: %v", artifact.Path, readErr))
		}
	}
	if err := file.Close(); err != nil {
		return false, 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("close cached model artifact %q: %v", artifact.Path, err))
	}
	if actual := hex.EncodeToString(hasher.Sum(nil)); actual != artifact.SHA256 {
		return false, 0, fail("SEMANTIC_MODEL_UNAVAILABLE", fmt.Sprintf("cached model artifact %q has SHA-256 %s; expected %s", artifact.Path, actual, artifact.SHA256))
	}
	return true, info.Size(), nil
}

func huggingFaceOffline() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("HF_HUB_OFFLINE"))) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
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
	manifestDigest := sha256.Sum256(graniteManifestBytes)
	profile := graniteSemanticProfile(hex.EncodeToString(manifestDigest[:]))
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
