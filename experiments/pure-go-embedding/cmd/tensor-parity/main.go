package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"

	"github.com/knights-analytics/hugot"
	"github.com/knights-analytics/hugot/backends"
	"github.com/knights-analytics/hugot/pipelines"
	"github.com/knights-analytics/hugot/util/vectorutil"
)

const (
	modelID       = "ibm-granite/granite-embedding-97m-multilingual-r2"
	modelRevision = "d0638e6c9b1f30388df3fd3187951b547c422883"
	outputName    = "last_hidden_state"
	vectorSize    = 384
)

type tensorArtifact struct {
	Format string `json:"format"`
	Model  struct {
		ID                     string `json:"id"`
		Revision               string `json:"revision"`
		ArtifactManifestSHA256 string `json:"artifact_manifest_sha256"`
	} `json:"model"`
	Shape         []int64   `json:"shape"`
	CaseIDs       []string  `json:"case_ids"`
	InputIDs      [][]int64 `json:"input_ids"`
	AttentionMask [][]int64 `json:"attention_mask"`
	Cases         []refCase `json:"cases"`
}

type refCase struct {
	ID            string   `json:"id"`
	InputIDs      []uint32 `json:"input_ids"`
	AttentionMask []uint32 `json:"attention_mask"`
}

type caseOutput struct {
	ID            string    `json:"id"`
	InputIDs      []uint32  `json:"input_ids"`
	AttentionMask []uint32  `json:"attention_mask"`
	Embedding     []float32 `json:"embedding"`
}

type modelOutput struct {
	ID                     string `json:"id"`
	Revision               string `json:"revision"`
	ArtifactManifestSHA256 string `json:"artifact_manifest_sha256"`
	Backend                string `json:"backend"`
	GoVersion              string `json:"go_version"`
	GoExperiment           string `json:"goexperiment,omitempty"`
	Pooling                string `json:"pooling"`
}

type timingOutput struct {
	ColdModelLoadSeconds  float64 `json:"cold_model_load_seconds"`
	FirstBatchInferenceMS float64 `json:"first_batch_inference_ms"`
	FirstBatchOutputShape []int64 `json:"first_batch_output_shape"`
}

type result struct {
	Model                modelOutput       `json:"model"`
	InputSource          string            `json:"input_source"`
	SharedInputShape     []int64           `json:"shared_input_shape"`
	SharedInputSHA256    string            `json:"shared_input_sha256"`
	Timings              timingOutput      `json:"timings"`
	Cases                []caseOutput      `json:"cases"`
	TokenizerBoundary    json.RawMessage   `json:"tokenizer_boundary"`
	TokenizerOverlong    json.RawMessage   `json:"tokenizer_overlong"`
	TokenizerNearLimit   json.RawMessage   `json:"tokenizer_near_limit"`
	BatchSingletonParity []json.RawMessage `json:"batch_singleton_parity"`
}

type manifest struct {
	ModelID  string             `json:"model_id"`
	Revision string             `json:"revision"`
	Files    []manifestArtifact `json:"files"`
}

type manifestArtifact struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	modelDir := flag.String("model-dir", "", "explicitly provisioned pinned model directory")
	manifestPath := flag.String("manifest", "testdata/model-manifest.json", "pinned model manifest")
	inputsPath := flag.String("inputs", "", "official ONNX reference tensor JSON")
	diagnosticsPath := flag.String("tokenizer-diagnostics", "", "actual Hugot text-tokenization output to retain")
	outputPath := flag.String("output", "", "output JSON path")
	flag.Parse()
	if *modelDir == "" || *inputsPath == "" || *diagnosticsPath == "" || *outputPath == "" {
		return errors.New("-model-dir, -inputs, -tokenizer-diagnostics, and -output are required")
	}
	modelDirAbs, err := filepath.Abs(*modelDir)
	if err != nil {
		return err
	}
	manifestHash, err := verifyArtifacts(modelDirAbs, *manifestPath)
	if err != nil {
		return err
	}
	var shared tensorArtifact
	if err := readJSON(*inputsPath, &shared); err != nil {
		return fmt.Errorf("read shared reference tensors: %w", err)
	}
	if shared.Format != "awl-granite-reference-tensors-v1" || shared.Model.ID != modelID || shared.Model.Revision != modelRevision || shared.Model.ArtifactManifestSHA256 != manifestHash {
		return errors.New("shared tensors do not match the pinned Granite R2 model artifacts")
	}
	if len(shared.Shape) != 2 || len(shared.CaseIDs) == 0 || len(shared.CaseIDs) != len(shared.Cases) {
		return errors.New("shared tensor artifact has invalid shape or case metadata")
	}
	batch, sequence := shared.Shape[0], shared.Shape[1]
	if batch != int64(len(shared.CaseIDs)) || len(shared.InputIDs) != int(batch) || len(shared.AttentionMask) != int(batch) {
		return errors.New("shared tensor matrix dimensions do not match the declared shape")
	}
	flatIDs, err := flatten(shared.InputIDs, sequence)
	if err != nil {
		return fmt.Errorf("flatten input IDs: %w", err)
	}
	flatMask, err := flatten(shared.AttentionMask, sequence)
	if err != nil {
		return fmt.Errorf("flatten attention mask: %w", err)
	}
	var tokenizerDiagnostic struct {
		TokenizerBoundary    json.RawMessage   `json:"tokenizer_boundary"`
		TokenizerOverlong    json.RawMessage   `json:"tokenizer_overlong"`
		TokenizerNearLimit   json.RawMessage   `json:"tokenizer_near_limit"`
		BatchSingletonParity []json.RawMessage `json:"batch_singleton_parity"`
	}
	if err := readJSON(*diagnosticsPath, &tokenizerDiagnostic); err != nil {
		return fmt.Errorf("read actual tokenizer diagnostic: %w", err)
	}

	loadStarted := time.Now()
	session, err := hugot.NewGoSession(context.Background())
	if err != nil {
		return fmt.Errorf("create GoMLX session: %w", err)
	}
	defer func() {
		if err := session.Destroy(); err != nil {
			fmt.Fprintf(os.Stderr, "destroy GoMLX session: %v\n", err)
		}
	}()
	pipeline, err := session.NewPipeline(hugot.FeatureExtractionConfig{
		ModelPath:    modelDirAbs,
		OnnxFilename: "onnx/model.onnx",
		Name:         "granite-r2-97m-tensor-parity",
		Options:      []hugot.FeatureExtractionOption{pipelines.WithOutputName(outputName)},
	})
	if err != nil {
		return fmt.Errorf("load local GoMLX model: %w", err)
	}
	model := pipeline.GetModel()
	if model.GoMLXModel == nil {
		return errors.New("loaded model is not using Hugot's GoMLX backend")
	}
	loadSeconds := time.Since(loadStarted).Seconds()
	if len(model.InputsMeta) != 2 || len(model.OutputsMeta) == 0 || model.OutputsMeta[0].Name != outputName {
		return fmt.Errorf("unexpected model signature: inputs=%v outputs=%v", model.InputsMeta, model.OutputsMeta)
	}

	sharedBytes, err := json.Marshal(struct {
		Shape         []int64   `json:"shape"`
		InputIDs      [][]int64 `json:"input_ids"`
		AttentionMask [][]int64 `json:"attention_mask"`
	}{
		Shape:         shared.Shape,
		InputIDs:      shared.InputIDs,
		AttentionMask: shared.AttentionMask,
	})
	if err != nil {
		return err
	}
	sharedDigest := sha256.Sum256(sharedBytes)
	inferenceStarted := time.Now()
	outputs, err := model.RunTensors(context.Background(), map[string]backends.Tensor{
		"input_ids":      {Shape: shared.Shape, Data: flatIDs},
		"attention_mask": {Shape: shared.Shape, Data: flatMask},
	})
	if err != nil {
		return fmt.Errorf("run GoMLX with the shared reference input tensors: %w", err)
	}
	inferenceMS := float64(time.Since(inferenceStarted).Nanoseconds()) / 1e6
	hiddenTensor, ok := outputs[outputName]
	if !ok {
		return fmt.Errorf("GoMLX output does not include %q", outputName)
	}
	hidden, ok := hiddenTensor.Data.([]float32)
	if !ok || len(hiddenTensor.Shape) != 3 || hiddenTensor.Shape[0] != batch || hiddenTensor.Shape[1] != sequence || hiddenTensor.Shape[2] != vectorSize {
		return fmt.Errorf("unexpected GoMLX output shape or type: %v %T", hiddenTensor.Shape, hiddenTensor.Data)
	}
	cases := make([]caseOutput, len(shared.Cases))
	for i, input := range shared.Cases {
		if input.ID != shared.CaseIDs[i] {
			return fmt.Errorf("case ordering mismatch at row %d", i)
		}
		start := i * int(sequence) * vectorSize
		cls := append([]float32(nil), hidden[start:start+vectorSize]...)
		cases[i] = caseOutput{
			ID:            input.ID,
			InputIDs:      input.InputIDs,
			AttentionMask: input.AttentionMask,
			Embedding:     vectorutil.Normalize(cls, 2),
		}
	}

	var buildInfo *debug.BuildInfo
	buildInfo, _ = debug.ReadBuildInfo()
	goVersion := "unknown"
	goExperiment := ""
	if buildInfo != nil {
		goVersion = buildInfo.GoVersion
		for _, setting := range buildInfo.Settings {
			if setting.Key == "GOEXPERIMENT" {
				goExperiment = setting.Value
			}
		}
	}
	result := result{
		Model: modelOutput{
			ID:                     modelID,
			Revision:               modelRevision,
			ArtifactManifestSHA256: manifestHash,
			Backend:                "Hugot NewGoSession / GoMLX Go backend",
			GoVersion:              goVersion,
			GoExperiment:           goExperiment,
			Pooling:                "shared input last_hidden_state[:,0,:] followed by Hugot vectorutil.Normalize(p=2)",
		},
		InputSource:       "official ONNX CPU tokenizer output; identical int64 input_ids and attention_mask tensors",
		SharedInputShape:  shared.Shape,
		SharedInputSHA256: hex.EncodeToString(sharedDigest[:]),
		Timings: timingOutput{
			ColdModelLoadSeconds:  loadSeconds,
			FirstBatchInferenceMS: inferenceMS,
			FirstBatchOutputShape: hiddenTensor.Shape,
		},
		Cases:                cases,
		TokenizerBoundary:    tokenizerDiagnostic.TokenizerBoundary,
		TokenizerOverlong:    tokenizerDiagnostic.TokenizerOverlong,
		TokenizerNearLimit:   tokenizerDiagnostic.TokenizerNearLimit,
		BatchSingletonParity: tokenizerDiagnostic.BatchSingletonParity,
	}
	if err := writeJSON(*outputPath, result); err != nil {
		return fmt.Errorf("write GoMLX tensor parity output: %w", err)
	}
	return nil
}

func flatten(matrix [][]int64, width int64) ([]int64, error) {
	flat := make([]int64, 0, len(matrix)*int(width))
	for row, values := range matrix {
		if len(values) != int(width) {
			return nil, fmt.Errorf("row %d has %d values, expected %d", row, len(values), width)
		}
		flat = append(flat, values...)
	}
	return flat, nil
}

func verifyArtifacts(modelDir, manifestPath string) (string, error) {
	content, err := os.ReadFile(manifestPath)
	if err != nil {
		return "", fmt.Errorf("read model manifest: %w", err)
	}
	var expected manifest
	if err := json.Unmarshal(content, &expected); err != nil {
		return "", err
	}
	if expected.ModelID != modelID || expected.Revision != modelRevision || len(expected.Files) == 0 {
		return "", errors.New("manifest does not pin the expected model and revision")
	}
	for _, artifact := range expected.Files {
		path := filepath.Join(modelDir, filepath.Clean(artifact.Path))
		file, err := os.Open(path)
		if err != nil {
			return "", fmt.Errorf("open model artifact %q: %w", artifact.Path, err)
		}
		digest := sha256.New()
		_, copyErr := io.Copy(digest, file)
		closeErr := file.Close()
		if err := errors.Join(copyErr, closeErr); err != nil {
			return "", err
		}
		if hex.EncodeToString(digest.Sum(nil)) != artifact.SHA256 {
			return "", fmt.Errorf("model artifact hash mismatch: %s", artifact.Path)
		}
	}
	digest := sha256.Sum256(content)
	return hex.EncodeToString(digest[:]), nil
}

func readJSON(path string, value any) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(content, value)
}

func writeJSON(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	return os.WriteFile(path, encoded, 0o600)
}
