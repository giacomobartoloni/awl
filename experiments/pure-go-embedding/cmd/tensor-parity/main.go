package main

import (
	"context"
	"crypto/sha256"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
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

	absoluteTolerance = 1e-4
	relativeTolerance = 1e-4
	minimumCosine     = 0.99999
	rankTieEpsilon    = 1e-4
	normTolerance     = 1e-5
)

var processStarted = time.Now()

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
	ID            string    `json:"id"`
	InputIDs      []uint32  `json:"input_ids"`
	AttentionMask []uint32  `json:"attention_mask"`
	ONNXEmbedding []float32 `json:"onnx_embedding"`
}

type caseOutput struct {
	ID            string    `json:"id"`
	InputIDs      []uint32  `json:"input_ids"`
	AttentionMask []uint32  `json:"attention_mask"`
	Embedding     []float32 `json:"embedding"`
}

type modelOutput struct {
	ID                     string            `json:"id"`
	Revision               string            `json:"revision"`
	ArtifactManifestSHA256 string            `json:"artifact_manifest_sha256"`
	Backend                string            `json:"backend"`
	GoVersion              string            `json:"go_version"`
	GoExperiment           string            `json:"goexperiment,omitempty"`
	GOOS                   string            `json:"goos"`
	GOARCH                 string            `json:"goarch"`
	CompiledGOOS           string            `json:"compiled_goos,omitempty"`
	CompiledGOARCH         string            `json:"compiled_goarch,omitempty"`
	CGOEnabled             string            `json:"cgo_enabled,omitempty"`
	GOMAXPROCS             int               `json:"gomaxprocs"`
	BackendDescription     string            `json:"backend_description"`
	ActiveArchitectures    []string          `json:"active_architectures"`
	BinaryFormat           string            `json:"binary_format"`
	ImportedLibraries      []string          `json:"imported_libraries"`
	Environment            map[string]string `json:"environment"`
	Pooling                string            `json:"pooling"`
}

type timingOutput struct {
	ColdModelLoadSeconds        float64 `json:"cold_model_load_seconds"`
	ArtifactVerificationSeconds float64 `json:"artifact_verification_seconds"`
	FirstBatchInferenceMS       float64 `json:"first_batch_inference_ms"`
	FirstBatchOutputShape       []int64 `json:"first_batch_output_shape"`
	TotalProcessSeconds         float64 `json:"total_process_seconds"`
}

type memoryOutput struct {
	PeakRSSBytes                 uint64 `json:"peak_rss_bytes"`
	PeakRSSMethod                string `json:"peak_rss_method"`
	HeapAllocAfterLoadBytes      uint64 `json:"heap_alloc_after_load_bytes"`
	HeapAllocAfterInferenceBytes uint64 `json:"heap_alloc_after_inference_bytes"`
	HeapSysAfterInferenceBytes   uint64 `json:"heap_sys_after_inference_bytes"`
}

type toleranceOutput struct {
	Absolute       float64 `json:"absolute"`
	Relative       float64 `json:"relative"`
	MinimumCosine  float64 `json:"minimum_cosine"`
	RankTieEpsilon float64 `json:"rank_tie_epsilon"`
}

type parityCaseMetric struct {
	ID                        string  `json:"id"`
	MaximumAbsoluteDifference float64 `json:"maximum_absolute_difference"`
	CosineSimilarity          float64 `json:"cosine_similarity"`
	AllClose                  bool    `json:"allclose"`
}

type parityOutput struct {
	Tolerance            toleranceOutput    `json:"tolerance"`
	NumericalParity      bool               `json:"numerical_parity"`
	RankOrderConsistent  bool               `json:"rank_order_consistent"`
	MaximumAbsoluteError float64            `json:"maximum_absolute_error"`
	MinimumCosine        float64            `json:"minimum_cosine"`
	ComparedOrderings    int                `json:"compared_orderings"`
	FlippedComparisons   int                `json:"flipped_comparisons"`
	SkippedNearTies      int                `json:"skipped_near_ties"`
	Cases                []parityCaseMetric `json:"cases"`
	Failures             []string           `json:"failures"`
}

type summaryOutput struct {
	GOOS                  string   `json:"goos"`
	GOARCH                string   `json:"goarch"`
	GoVersion             string   `json:"go_version"`
	GoExperiment          string   `json:"goexperiment,omitempty"`
	CGOEnabled            string   `json:"cgo_enabled,omitempty"`
	BackendDescription    string   `json:"backend_description"`
	ActiveArchitectures   []string `json:"active_architectures"`
	BinaryFormat          string   `json:"binary_format"`
	ImportedLibraries     []string `json:"imported_libraries"`
	InputShape            []int64  `json:"input_shape"`
	ColdModelLoadSeconds  float64  `json:"cold_model_load_seconds"`
	FirstBatchInferenceMS float64  `json:"first_batch_inference_ms"`
	TotalProcessSeconds   float64  `json:"total_process_seconds"`
	PeakRSSBytes          uint64   `json:"peak_rss_bytes"`
	NumericalParity       bool     `json:"numerical_parity"`
	RankOrderConsistent   bool     `json:"rank_order_consistent"`
	MaximumAbsoluteError  float64  `json:"maximum_absolute_error"`
	MinimumCosine         float64  `json:"minimum_cosine"`
	ComparedOrderings     int      `json:"compared_orderings"`
	FlippedComparisons    int      `json:"flipped_comparisons"`
	SkippedNearTies       int      `json:"skipped_near_ties"`
}

type result struct {
	Model                modelOutput       `json:"model"`
	InputSource          string            `json:"input_source"`
	SharedInputShape     []int64           `json:"shared_input_shape"`
	SharedInputSHA256    string            `json:"shared_input_sha256"`
	Timings              timingOutput      `json:"timings"`
	Memory               memoryOutput      `json:"memory"`
	Parity               parityOutput      `json:"parity"`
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
	diagnosticsPath := flag.String("tokenizer-diagnostics", "", "optional actual Hugot text-tokenization output to retain for the raw-text comparator")
	outputPath := flag.String("output", "", "output JSON path")
	summaryOutputPath := flag.String("summary-output", "", "optional concise one-line summary JSON path")
	verifyGOOS := flag.String("verify-goos", "", "optional required runtime.GOOS for native verification")
	verifyGOARCH := flag.String("verify-goarch", "", "optional required runtime.GOARCH for native verification")
	verifySIMD := flag.String("verify-simd", "", "optional required SIMD state: enabled or disabled")
	flag.Parse()
	if *modelDir == "" || *inputsPath == "" || *outputPath == "" {
		return errors.New("-model-dir, -inputs, and -output are required")
	}
	modelDirAbs, err := filepath.Abs(*modelDir)
	if err != nil {
		return err
	}
	verificationStarted := time.Now()
	manifestHash, err := verifyArtifacts(modelDirAbs, *manifestPath)
	if err != nil {
		return err
	}
	artifactVerificationSeconds := time.Since(verificationStarted).Seconds()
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
	if *diagnosticsPath != "" {
		if err := readJSON(*diagnosticsPath, &tokenizerDiagnostic); err != nil {
			return fmt.Errorf("read actual tokenizer diagnostic: %w", err)
		}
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
	if model.GoMLXModel.Backend == nil {
		return errors.New("loaded GoMLX backend is nil")
	}
	backendDescription := model.GoMLXModel.Backend.Description()
	loadSeconds := time.Since(loadStarted).Seconds()
	if len(model.InputsMeta) != 2 || len(model.OutputsMeta) == 0 || model.OutputsMeta[0].Name != outputName {
		return fmt.Errorf("unexpected model signature: inputs=%v outputs=%v", model.InputsMeta, model.OutputsMeta)
	}
	heapAfterLoad, _, err := heapBytes()
	if err != nil {
		return err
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
	parity, err := compareTensorParity(shared, cases)
	if err != nil {
		return err
	}
	heapAfterInference, heapSysAfterInference, err := heapBytes()
	if err != nil {
		return err
	}
	peakRSS, peakRSSMethod := peakRSSBytes()
	executablePath, err := os.Executable()
	if err != nil {
		return err
	}
	binaryFormat, importedLibraries, err := inspectLinkage(executablePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "inspect binary linkage: %v\n", err)
	}
	buildInfo, _ := debug.ReadBuildInfo()
	goVersion := "unknown"
	goExperiment := ""
	compiledGOOS := ""
	compiledGOARCH := ""
	cgoEnabled := ""
	if buildInfo != nil {
		goVersion = buildInfo.GoVersion
		for _, setting := range buildInfo.Settings {
			switch setting.Key {
			case "GOEXPERIMENT":
				goExperiment = setting.Value
			case "CGO_ENABLED":
				cgoEnabled = setting.Value
			case "GOOS":
				compiledGOOS = setting.Value
			case "GOARCH":
				compiledGOARCH = setting.Value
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
			GOOS:                   runtime.GOOS,
			GOARCH:                 runtime.GOARCH,
			CompiledGOOS:           compiledGOOS,
			CompiledGOARCH:         compiledGOARCH,
			CGOEnabled:             cgoEnabled,
			GOMAXPROCS:             runtime.GOMAXPROCS(0),
			BackendDescription:     backendDescription,
			ActiveArchitectures:    parseActiveArchitectures(backendDescription),
			BinaryFormat:           binaryFormat,
			ImportedLibraries:      importedLibraries,
			Environment:            collectEnvironment(),
			Pooling:                "shared input last_hidden_state[:,0,:] followed by Hugot vectorutil.Normalize(p=2)",
		},
		InputSource:       "official ONNX CPU tokenizer output; identical int64 input_ids and attention_mask tensors",
		SharedInputShape:  shared.Shape,
		SharedInputSHA256: hex.EncodeToString(sharedDigest[:]),
		Timings: timingOutput{
			ColdModelLoadSeconds:        loadSeconds,
			ArtifactVerificationSeconds: artifactVerificationSeconds,
			FirstBatchInferenceMS:       inferenceMS,
			FirstBatchOutputShape:       hiddenTensor.Shape,
			TotalProcessSeconds:         time.Since(processStarted).Seconds(),
		},
		Memory: memoryOutput{
			PeakRSSBytes:                 peakRSS,
			PeakRSSMethod:                peakRSSMethod,
			HeapAllocAfterLoadBytes:      heapAfterLoad,
			HeapAllocAfterInferenceBytes: heapAfterInference,
			HeapSysAfterInferenceBytes:   heapSysAfterInference,
		},
		Parity:               parity,
		Cases:                cases,
		TokenizerBoundary:    tokenizerDiagnostic.TokenizerBoundary,
		TokenizerOverlong:    tokenizerDiagnostic.TokenizerOverlong,
		TokenizerNearLimit:   tokenizerDiagnostic.TokenizerNearLimit,
		BatchSingletonParity: tokenizerDiagnostic.BatchSingletonParity,
	}
	if err := writeJSON(*outputPath, result); err != nil {
		return fmt.Errorf("write GoMLX tensor parity output: %w", err)
	}
	if *summaryOutputPath != "" {
		summary := summaryOutput{
			GOOS:                  result.Model.GOOS,
			GOARCH:                result.Model.GOARCH,
			GoVersion:             result.Model.GoVersion,
			GoExperiment:          result.Model.GoExperiment,
			CGOEnabled:            result.Model.CGOEnabled,
			BackendDescription:    result.Model.BackendDescription,
			ActiveArchitectures:   result.Model.ActiveArchitectures,
			BinaryFormat:          result.Model.BinaryFormat,
			ImportedLibraries:     result.Model.ImportedLibraries,
			InputShape:            result.SharedInputShape,
			ColdModelLoadSeconds:  result.Timings.ColdModelLoadSeconds,
			FirstBatchInferenceMS: result.Timings.FirstBatchInferenceMS,
			TotalProcessSeconds:   result.Timings.TotalProcessSeconds,
			PeakRSSBytes:          result.Memory.PeakRSSBytes,
			NumericalParity:       result.Parity.NumericalParity,
			RankOrderConsistent:   result.Parity.RankOrderConsistent,
			MaximumAbsoluteError:  result.Parity.MaximumAbsoluteError,
			MinimumCosine:         result.Parity.MinimumCosine,
			ComparedOrderings:     result.Parity.ComparedOrderings,
			FlippedComparisons:    result.Parity.FlippedComparisons,
			SkippedNearTies:       result.Parity.SkippedNearTies,
		}
		encoded, err := json.Marshal(summary)
		if err != nil {
			return err
		}
		if err := os.WriteFile(*summaryOutputPath, append(encoded, '\n'), 0o600); err != nil {
			return fmt.Errorf("write summary output: %w", err)
		}
	}
	if err := verifyExpectations(*verifyGOOS, *verifyGOARCH, *verifySIMD, result.Model); err != nil {
		return err
	}
	if !parity.NumericalParity || !parity.RankOrderConsistent {
		return fmt.Errorf("official tensor parity failed: %s", strings.Join(parity.Failures, "; "))
	}
	return nil
}

func verifyExpectations(expectedGOOS, expectedGOARCH, expectedSIMD string, model modelOutput) error {
	if expectedGOOS != "" && model.GOOS != expectedGOOS {
		return fmt.Errorf("native runtime GOOS is %q, expected %q", model.GOOS, expectedGOOS)
	}
	if expectedGOARCH != "" && model.GOARCH != expectedGOARCH {
		return fmt.Errorf("native runtime GOARCH is %q, expected %q", model.GOARCH, expectedGOARCH)
	}
	hasSIMD := false
	for _, architecture := range model.ActiveArchitectures {
		if architecture == "SIMD" {
			hasSIMD = true
			break
		}
	}
	switch expectedSIMD {
	case "":
		return nil
	case "enabled":
		if !hasSIMD {
			return fmt.Errorf("SIMD is not active in backend description %q", model.BackendDescription)
		}
	case "disabled":
		if hasSIMD {
			return fmt.Errorf("SIMD is unexpectedly active in backend description %q", model.BackendDescription)
		}
	default:
		return fmt.Errorf("invalid -verify-simd value %q: use enabled or disabled", expectedSIMD)
	}
	return nil
}

func compareTensorParity(shared tensorArtifact, cases []caseOutput) (parityOutput, error) {
	parity := parityOutput{
		Tolerance: toleranceOutput{
			Absolute:       absoluteTolerance,
			Relative:       relativeTolerance,
			MinimumCosine:  minimumCosine,
			RankTieEpsilon: rankTieEpsilon,
		},
		MaximumAbsoluteError: 0,
		MinimumCosine:        1,
		Cases:                make([]parityCaseMetric, 0, len(cases)),
	}
	if len(shared.Cases) != len(cases) {
		return parity, errors.New("reference tensor cases do not match candidate cases")
	}
	numericalParity := true
	referenceVectors := make([][]float64, len(cases))
	candidateVectors := make([][]float64, len(cases))
	for i, actualCase := range cases {
		expectedCase := shared.Cases[i]
		if expectedCase.ID != actualCase.ID {
			return parity, fmt.Errorf("reference tensor case ordering mismatch at row %d", i)
		}
		expected := float64Vector(expectedCase.ONNXEmbedding)
		actual := float64Vector(actualCase.Embedding)
		if len(expected) != vectorSize || len(actual) != vectorSize {
			parity.Failures = append(parity.Failures, fmt.Sprintf("%s: expected a 384-dimensional embedding", actualCase.ID))
			numericalParity = false
			continue
		}
		if !allFinite(expected) || !allFinite(actual) {
			parity.Failures = append(parity.Failures, fmt.Sprintf("%s: embedding contains a non-finite value", actualCase.ID))
			numericalParity = false
			continue
		}
		referenceVectors[i] = expected
		candidateVectors[i] = actual
		maximumAbsolute := 0.0
		allClose := true
		for j := range expected {
			difference := math.Abs(actual[j] - expected[j])
			if difference > maximumAbsolute {
				maximumAbsolute = difference
			}
			if difference > absoluteTolerance+relativeTolerance*math.Abs(expected[j]) {
				allClose = false
			}
		}
		expectedNorm := vectorNorm(expected)
		actualNorm := vectorNorm(actual)
		cosine := math.NaN()
		if expectedNorm > 0 && actualNorm > 0 {
			cosine = vectorDot(expected, actual) / (expectedNorm * actualNorm)
		}
		parity.Cases = append(parity.Cases, parityCaseMetric{
			ID:                        actualCase.ID,
			MaximumAbsoluteDifference: maximumAbsolute,
			CosineSimilarity:          cosine,
			AllClose:                  allClose,
		})
		if maximumAbsolute > parity.MaximumAbsoluteError {
			parity.MaximumAbsoluteError = maximumAbsolute
		}
		if !math.IsNaN(cosine) && cosine < parity.MinimumCosine {
			parity.MinimumCosine = cosine
		}
		if !allClose {
			parity.Failures = append(parity.Failures, fmt.Sprintf("%s: values exceed atol/rtol tolerance", actualCase.ID))
			numericalParity = false
		}
		if math.IsNaN(cosine) || cosine < minimumCosine {
			parity.Failures = append(parity.Failures, fmt.Sprintf("%s: cosine %v is below %.5f", actualCase.ID, cosine, minimumCosine))
			numericalParity = false
		}
		if math.Abs(expectedNorm-1) > normTolerance || math.Abs(actualNorm-1) > normTolerance {
			parity.Failures = append(parity.Failures, fmt.Sprintf("%s: embedding norm is not one", actualCase.ID))
			numericalParity = false
		}
	}
	parity.NumericalParity = numericalParity
	rankingConsistent := len(referenceVectors) == len(cases) && len(candidateVectors) == len(cases)
	if rankingConsistent {
		for query := range referenceVectors {
			for left := range referenceVectors {
				if left == query {
					continue
				}
				for right := left + 1; right < len(referenceVectors); right++ {
					if right == query {
						continue
					}
					expectedDelta := vectorDot(referenceVectors[query], referenceVectors[left]) - vectorDot(referenceVectors[query], referenceVectors[right])
					actualDelta := vectorDot(candidateVectors[query], candidateVectors[left]) - vectorDot(candidateVectors[query], candidateVectors[right])
					if math.Abs(expectedDelta) <= rankTieEpsilon {
						parity.SkippedNearTies++
						continue
					}
					parity.ComparedOrderings++
					if sign(expectedDelta) != sign(actualDelta) {
						parity.FlippedComparisons++
						rankingConsistent = false
					}
				}
			}
		}
	}
	parity.RankOrderConsistent = rankingConsistent
	if !rankingConsistent {
		parity.Failures = append(parity.Failures, "similarity ordering differs for non-tied synthetic pairs")
	}
	if parity.MinimumCosine == 1 && len(parity.Cases) == 0 {
		parity.MinimumCosine = 0
	}
	return parity, nil
}

func float64Vector(values []float32) []float64 {
	result := make([]float64, len(values))
	for i, value := range values {
		result[i] = float64(value)
	}
	return result
}

func allFinite(values []float64) bool {
	for _, value := range values {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return false
		}
	}
	return true
}

func vectorNorm(values []float64) float64 {
	return math.Sqrt(vectorDot(values, values))
}

func vectorDot(left, right []float64) float64 {
	sum := 0.0
	for i := range left {
		sum += left[i] * right[i]
	}
	return sum
}

func sign(value float64) int {
	switch {
	case value > 0:
		return 1
	case value < 0:
		return -1
	default:
		return 0
	}
}

func heapBytes() (uint64, uint64, error) {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return stats.HeapAlloc, stats.HeapSys, nil
}

func collectEnvironment() map[string]string {
	keys := []string{
		"GOMLX_BACKEND",
		"GOMLX_GO_SIMD_AVX2",
		"GOMLX_GO_SIMD_AVX512",
		"GOMLX_GO_SIMD_AVX512_BF16",
		"GOMLX_GO_SIMD_NEON",
		"GOMLX_GO_SIMD_SVE",
		"GOMLX_GO_SIMD_SME",
		"HF_HUB_OFFLINE",
		"TRANSFORMERS_OFFLINE",
		"HF_DATASETS_OFFLINE",
		"GOPROXY",
		"GOSUMDB",
		"CGO_ENABLED",
		"GOEXPERIMENT",
	}
	environment := make(map[string]string)
	for _, key := range keys {
		if value, ok := os.LookupEnv(key); ok {
			environment[key] = value
		}
	}
	return environment
}

func parseActiveArchitectures(description string) []string {
	start := strings.Index(description, "(")
	if start < 0 {
		return nil
	}
	rest := description[start+1:]
	if end := strings.Index(rest, ", parallelism="); end >= 0 {
		rest = rest[:end]
	}
	var architectures []string
	for _, part := range strings.Split(rest, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			architectures = append(architectures, part)
		}
	}
	return architectures
}

func inspectLinkage(path string) (string, []string, error) {
	if file, err := elf.Open(path); err == nil {
		defer file.Close()
		libraries, libraryErr := file.ImportedLibraries()
		sort.Strings(libraries)
		return "elf", libraries, libraryErr
	}
	if file, err := macho.Open(path); err == nil {
		defer file.Close()
		libraries, libraryErr := file.ImportedLibraries()
		sort.Strings(libraries)
		return "macho", libraries, libraryErr
	}
	if file, err := pe.Open(path); err == nil {
		defer file.Close()
		libraries, libraryErr := file.ImportedLibraries()
		sort.Strings(libraries)
		return "pe", libraries, libraryErr
	}
	return "unknown", nil, errors.New("unrecognized executable format")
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
