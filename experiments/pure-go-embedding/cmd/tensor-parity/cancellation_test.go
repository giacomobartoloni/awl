package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/knights-analytics/hugot"
	"github.com/knights-analytics/hugot/backends"
	"github.com/knights-analytics/hugot/pipelines"
)

type preCanceledProbe struct {
	ElapsedMilliseconds float64 `json:"elapsed_milliseconds"`
	Honored             bool    `json:"honored"`
	Error               string  `json:"error"`
}

type interruptionProbe struct {
	TimeoutMilliseconds    float64 `json:"timeout_milliseconds"`
	ElapsedMilliseconds    float64 `json:"elapsed_milliseconds"`
	BlockedAfterDeadlineMS float64 `json:"blocked_after_deadline_milliseconds,omitempty"`
	Interruptible          bool    `json:"interruptible"`
	Error                  string  `json:"error"`
}

type cancellationProbeReport struct {
	GOOS               string             `json:"goos"`
	GOARCH             string             `json:"goarch"`
	InputShape         []int64            `json:"input_shape"`
	LongInputShape     []int64            `json:"long_input_shape,omitempty"`
	ShortWarmupMS      float64            `json:"short_warmup_milliseconds"`
	LongWarmupMS       float64            `json:"long_warmup_milliseconds,omitempty"`
	LongBaselineMS     float64            `json:"long_baseline_milliseconds,omitempty"`
	PreCanceled        preCanceledProbe   `json:"pre_canceled"`
	DeadlineDuring     *interruptionProbe `json:"deadline_during_inference,omitempty"`
	CancellationDuring *interruptionProbe `json:"cancellation_during_inference,omitempty"`
}

func TestRunTensorsCancellation(t *testing.T) {
	modelDir := os.Getenv("AWL_TENSOR_MODEL_DIR")
	if modelDir == "" {
		t.Skip("set AWL_TENSOR_MODEL_DIR to the explicitly provisioned pinned model directory")
	}
	shortInputsPath := os.Getenv("AWL_TENSOR_INPUTS")
	if shortInputsPath == "" {
		t.Skip("set AWL_TENSOR_INPUTS to an official reference tensor JSON file")
	}
	manifestPath := os.Getenv("AWL_TENSOR_MANIFEST")
	if manifestPath == "" {
		manifestPath = filepath.Join("..", "..", "testdata", "model-manifest.json")
		if _, err := os.Stat(manifestPath); err != nil {
			manifestPath = "testdata/model-manifest.json"
		}
	}
	if _, err := verifyArtifacts(modelDir, manifestPath); err != nil {
		t.Fatalf("verify model artifacts: %v", err)
	}
	model := loadTestModel(t, modelDir)
	shortArtifact := loadTestTensorArtifact(t, shortInputsPath)
	shortInputs := buildInputTensors(t, shortArtifact)

	report := cancellationProbeReport{
		GOOS:       runtime.GOOS,
		GOARCH:     runtime.GOARCH,
		InputShape: shortArtifact.Shape,
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	started := time.Now()
	_, err := model.RunTensors(ctx, shortInputs)
	elapsed := time.Since(started)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled context returned %v, want context.Canceled", err)
	}
	if elapsed > time.Second {
		t.Fatalf("pre-canceled context took %s, want an immediate rejection", elapsed)
	}
	report.PreCanceled = preCanceledProbe{
		ElapsedMilliseconds: milliseconds(elapsed),
		Honored:             true,
		Error:               err.Error(),
	}

	started = time.Now()
	if _, err := model.RunTensors(context.Background(), shortInputs); err != nil {
		t.Fatalf("short warmup inference failed: %v", err)
	}
	report.ShortWarmupMS = milliseconds(time.Since(started))

	longInputsPath := os.Getenv("AWL_TENSOR_LONG_INPUTS")
	if longInputsPath != "" {
		longArtifact := loadTestTensorArtifact(t, longInputsPath)
		longInputs := buildInputTensors(t, longArtifact)
		report.LongInputShape = longArtifact.Shape

		started = time.Now()
		if _, err := model.RunTensors(context.Background(), longInputs); err != nil {
			t.Fatalf("long warmup inference failed: %v", err)
		}
		report.LongWarmupMS = milliseconds(time.Since(started))

		started = time.Now()
		if _, err := model.RunTensors(context.Background(), longInputs); err != nil {
			t.Fatalf("long baseline inference failed: %v", err)
		}
		baseline := time.Since(started)
		report.LongBaselineMS = milliseconds(baseline)

		timeout := baseline / 4
		if timeout < time.Millisecond {
			timeout = time.Millisecond
		}
		if timeout > 100*time.Millisecond {
			timeout = 100 * time.Millisecond
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		started = time.Now()
		_, err := model.RunTensors(ctx, longInputs)
		elapsed = time.Since(started)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expired inference deadline returned %v, want context.DeadlineExceeded", err)
		}
		report.DeadlineDuring = &interruptionProbe{
			TimeoutMilliseconds:    milliseconds(timeout),
			ElapsedMilliseconds:    milliseconds(elapsed),
			BlockedAfterDeadlineMS: milliseconds(max(elapsed-timeout, 0)),
			Interruptible:          elapsed < baseline/2,
			Error:                  err.Error(),
		}

		cancelCtx, cancelFunc := context.WithCancel(context.Background())
		started = time.Now()
		go func() {
			time.Sleep(timeout)
			cancelFunc()
		}()
		_, err = model.RunTensors(cancelCtx, longInputs)
		elapsed = time.Since(started)
		cancelFunc()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled inference returned %v, want context.Canceled", err)
		}
		report.CancellationDuring = &interruptionProbe{
			TimeoutMilliseconds:    milliseconds(timeout),
			ElapsedMilliseconds:    milliseconds(elapsed),
			BlockedAfterDeadlineMS: milliseconds(max(elapsed-timeout, 0)),
			Interruptible:          elapsed < baseline/2,
			Error:                  err.Error(),
		}
	}

	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("cancellation_probe=%s", encoded)
	if reportPath := os.Getenv("AWL_CANCELLATION_REPORT"); reportPath != "" {
		if err := os.MkdirAll(filepath.Dir(reportPath), 0o755); err != nil {
			t.Fatalf("create cancellation report directory: %v", err)
		}
		pretty, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		pretty = append(pretty, '\n')
		if err := os.WriteFile(reportPath, pretty, 0o600); err != nil {
			t.Fatalf("write cancellation report: %v", err)
		}
	}
}

func milliseconds(duration time.Duration) float64 {
	return float64(duration.Nanoseconds()) / 1e6
}

func loadTestTensorArtifact(t *testing.T, path string) tensorArtifact {
	t.Helper()
	var artifact tensorArtifact
	if err := readJSON(path, &artifact); err != nil {
		t.Fatalf("read tensor artifact %s: %v", path, err)
	}
	if artifact.Format != "awl-granite-reference-tensors-v1" || len(artifact.Shape) != 2 {
		t.Fatalf("tensor artifact %s does not have the expected format and shape", path)
	}
	return artifact
}

func buildInputTensors(t *testing.T, artifact tensorArtifact) map[string]backends.Tensor {
	t.Helper()
	batch, sequence := artifact.Shape[0], artifact.Shape[1]
	flatIDs, err := flatten(artifact.InputIDs, sequence)
	if err != nil {
		t.Fatalf("flatten input IDs: %v", err)
	}
	flatMask, err := flatten(artifact.AttentionMask, sequence)
	if err != nil {
		t.Fatalf("flatten attention mask: %v", err)
	}
	if int64(len(flatIDs)) != batch*sequence || int64(len(flatMask)) != batch*sequence {
		t.Fatalf("input tensor dimensions do not match declared shape %v", artifact.Shape)
	}
	return map[string]backends.Tensor{
		"input_ids":      {Shape: artifact.Shape, Data: flatIDs},
		"attention_mask": {Shape: artifact.Shape, Data: flatMask},
	}
}

func loadTestModel(t *testing.T, modelDir string) *backends.Model {
	t.Helper()
	session, err := hugot.NewGoSession(context.Background())
	if err != nil {
		t.Fatalf("create GoMLX session: %v", err)
	}
	t.Cleanup(func() {
		if err := session.Destroy(); err != nil {
			t.Errorf("destroy GoMLX session: %v", err)
		}
	})
	pipeline, err := session.NewPipeline(hugot.FeatureExtractionConfig{
		ModelPath:    modelDir,
		OnnxFilename: "onnx/model.onnx",
		Name:         "granite-r2-97m-cancellation",
		Options:      []hugot.FeatureExtractionOption{pipelines.WithOutputName(outputName)},
	})
	if err != nil {
		t.Fatalf("load local GoMLX model: %v", err)
	}
	model := pipeline.GetModel()
	if model.GoMLXModel == nil {
		t.Fatal("loaded model is not using Hugot's GoMLX backend")
	}
	return model
}
