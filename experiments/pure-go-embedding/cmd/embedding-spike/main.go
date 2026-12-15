package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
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
	"strconv"
	"strings"
	"time"

	"github.com/knights-analytics/hugot"
	"github.com/knights-analytics/hugot/backends"
	hugotoptions "github.com/knights-analytics/hugot/options"
	"github.com/knights-analytics/hugot/pipelines"
	"github.com/knights-analytics/hugot/util/vectorutil"
)

const (
	modelID              = "ibm-granite/granite-embedding-97m-multilingual-r2"
	modelRevision        = "d0638e6c9b1f30388df3fd3187951b547c422883"
	outputName           = "last_hidden_state"
	embeddingSize        = 384
	maximumModelTokens   = 32768
	benchmarkRepetitions = 31
	batchRepetitions     = 10
)

type testCase struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type caseResult struct {
	ID            string    `json:"id"`
	InputIDs      []uint32  `json:"input_ids"`
	AttentionMask []uint32  `json:"attention_mask"`
	Embedding     []float32 `json:"embedding"`
}

type tensorInfo struct {
	Name       string  `json:"name"`
	DataType   string  `json:"data_type"`
	Dimensions []int64 `json:"dimensions"`
}

type memoryInfo struct {
	HeapAllocAfterLoad  uint64 `json:"heap_alloc_after_load_bytes"`
	HeapAllocAfterWarm  uint64 `json:"heap_alloc_after_warm_bytes"`
	HeapSysAfterWarm    uint64 `json:"heap_sys_after_warm_bytes"`
	TotalAllocAfterWarm uint64 `json:"total_alloc_after_warm_bytes"`
}

type tokenizationProbe struct {
	InputCharacters int      `json:"input_characters"`
	MaximumTokens   int      `json:"maximum_tokens"`
	TokenCount      int      `json:"token_count"`
	InputIDs        []uint32 `json:"input_ids"`
	AttentionMask   []uint32 `json:"attention_mask"`
	TokenIDsSHA256  string   `json:"token_ids_sha256"`
}

type overlongProbe struct {
	InputCharacters   int    `json:"input_characters"`
	MaximumTokens     int    `json:"maximum_tokens"`
	RawTokenCount     int    `json:"raw_token_count"`
	WouldReject       bool   `json:"would_reject"`
	RawTokenIDsSHA256 string `json:"raw_token_ids_sha256"`
}

type singleBatchParity struct {
	CaseID              string  `json:"case_id"`
	MaximumAbsoluteDiff float64 `json:"maximum_absolute_diff"`
	CosineSimilarity    float64 `json:"cosine_similarity"`
}

type modelInfo struct {
	ID                      string       `json:"id"`
	Revision                string       `json:"revision"`
	ArtifactManifestSHA256  string       `json:"artifact_manifest_sha256"`
	Backend                 string       `json:"backend"`
	GoVersion               string       `json:"go_version"`
	GOOS                    string       `json:"goos"`
	GOARCH                  string       `json:"goarch"`
	CGOEnabled              string       `json:"cgo_enabled"`
	GOMAXPROCS              int          `json:"gomaxprocs"`
	MaximumTokens           int          `json:"maximum_tokens"`
	GoMLXBatchBuckets       []int        `json:"gomlx_batch_buckets"`
	GoMLXSequenceBuckets    []int        `json:"gomlx_sequence_buckets"`
	GoMLXMaxCache           int          `json:"gomlx_max_cache"`
	GoMLXDynamicAxesEnabled bool         `json:"gomlx_dynamic_axes_enabled"`
	GoMLXPaddingEnabled     bool         `json:"gomlx_padding_enabled"`
	RuntimeModules          []moduleInfo `json:"runtime_modules"`
	Inputs                  []tensorInfo `json:"inputs"`
	Outputs                 []tensorInfo `json:"outputs"`
	Pooling                 string       `json:"pooling"`
}

type timingInfo struct {
	ColdModelLoadSeconds    float64   `json:"cold_model_load_seconds"`
	FirstBatchInferenceMS   float64   `json:"first_batch_inference_ms"`
	FirstBatchOutputShape   []int64   `json:"first_batch_output_shape"`
	WarmSingleInferenceMS   []float64 `json:"warm_single_inference_ms"`
	WarmSingleP50MS         float64   `json:"warm_single_p50_ms"`
	WarmSingleP95MS         float64   `json:"warm_single_p95_ms"`
	BatchSize               int       `json:"batch_size"`
	BatchRepetitions        int       `json:"batch_repetitions"`
	BatchTotalMS            float64   `json:"batch_total_ms"`
	BatchDocumentsPerSecond float64   `json:"batch_documents_per_second"`
	MicrobatchSize          int       `json:"microbatch_size,omitempty"`
	MicrobatchCalls         int       `json:"microbatch_calls,omitempty"`
	MicrobatchInputShapes   [][]int   `json:"microbatch_input_shapes,omitempty"`
	MicrobatchTotalMS       float64   `json:"microbatch_total_ms,omitempty"`
	MicrobatchDocumentsPS   float64   `json:"microbatch_documents_per_second,omitempty"`
}

type result struct {
	Model             modelInfo           `json:"model"`
	Timings           timingInfo          `json:"timings"`
	Memory            memoryInfo          `json:"memory"`
	Cases             []caseResult        `json:"cases"`
	TokenizerBoundary tokenizationProbe   `json:"tokenizer_boundary"`
	TokenizerOverlong overlongProbe       `json:"tokenizer_overlong"`
	TokenizerLimit    overlongProbe       `json:"tokenizer_near_limit"`
	BatchParity       []singleBatchParity `json:"batch_singleton_parity"`
}

type moduleInfo struct {
	Path    string `json:"path"`
	Version string `json:"version"`
}

type modelManifest struct {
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
	modelDir := flag.String("model-dir", "", "path to the explicitly provisioned Granite snapshot")
	manifestPath := flag.String("manifest", "testdata/model-manifest.json", "path to the pinned model artifact manifest")
	casesPath := flag.String("cases", "testdata/cases.json", "path to the synthetic input cases")
	outputPath := flag.String("output", "", "required JSON result file path")
	batchBucketArg := flag.String("batch-buckets", "", "optional comma-separated GoMLX batch buckets, for example 1,8,16")
	sequenceBucketArg := flag.String("sequence-buckets", "", "optional comma-separated GoMLX sequence buckets, for example 32,64,128")
	microbatchSize := flag.Int("microbatch-size", 0, "optional size for repeated grouped batches with variable sequence lengths")
	flag.Parse()
	if *modelDir == "" {
		return errors.New("-model-dir is required; the experiment never downloads a model")
	}
	if *outputPath == "" {
		return errors.New("-output is required because the GoMLX fallback logs to stdout")
	}
	if *microbatchSize < 0 {
		return errors.New("-microbatch-size cannot be negative")
	}
	batchBuckets, err := parseBuckets(*batchBucketArg)
	if err != nil {
		return fmt.Errorf("parse batch buckets: %w", err)
	}
	sequenceBuckets, err := parseBuckets(*sequenceBucketArg)
	if err != nil {
		return fmt.Errorf("parse sequence buckets: %w", err)
	}
	modelDirAbs, err := filepath.Abs(*modelDir)
	if err != nil {
		return fmt.Errorf("resolve model directory: %w", err)
	}
	manifestHash, err := verifyModelArtifacts(modelDirAbs, *manifestPath)
	if err != nil {
		return err
	}
	if err := requireFile(filepath.Join(modelDirAbs, "config.json")); err != nil {
		return err
	}
	if err := requireFile(filepath.Join(modelDirAbs, "tokenizer.json")); err != nil {
		return err
	}
	if err := requireFile(filepath.Join(modelDirAbs, "onnx", "model.onnx")); err != nil {
		return err
	}
	cases, err := readCases(*casesPath)
	if err != nil {
		return err
	}
	texts := make([]string, len(cases))
	for i, input := range cases {
		texts[i] = input.Text
	}

	ctx := context.Background()
	loadStarted := time.Now()
	var sessionOptions []hugotoptions.WithOption
	if len(batchBuckets) > 0 {
		sessionOptions = append(sessionOptions, hugotoptions.WithGoMLXBatchBuckets(batchBuckets))
	}
	if len(sequenceBuckets) > 0 {
		sessionOptions = append(sessionOptions, hugotoptions.WithGoMLXSequenceBuckets(sequenceBuckets))
	}
	session, err := hugot.NewGoSession(ctx, sessionOptions...)
	if err != nil {
		return fmt.Errorf("create Hugot Go session: %w", err)
	}
	defer func() {
		if err := session.Destroy(); err != nil {
			fmt.Fprintf(os.Stderr, "destroy Hugot session: %v\n", err)
		}
	}()
	pipeline, err := session.NewPipeline(hugot.FeatureExtractionConfig{
		ModelPath:    modelDirAbs,
		OnnxFilename: "onnx/model.onnx",
		Name:         "granite-r2-97m",
		Options:      []hugot.FeatureExtractionOption{pipelines.WithOutputName(outputName)},
	})
	if err != nil {
		return fmt.Errorf("load local Granite ONNX model: %w", err)
	}
	loadElapsed := time.Since(loadStarted)
	model := pipeline.GetModel()
	if model.GoMLXModel == nil {
		return errors.New("expected Hugot's GoMLX model backend")
	}
	if err := validateModelSignature(model.InputsMeta, model.OutputsMeta); err != nil {
		return err
	}
	if model.MaxPositionEmbeddings != maximumModelTokens {
		return fmt.Errorf("model configuration has max_position_embeddings=%d; expected %d", model.MaxPositionEmbeddings, maximumModelTokens)
	}
	var memoryAfterLoad runtime.MemStats
	runtime.ReadMemStats(&memoryAfterLoad)

	firstStarted := time.Now()
	firstRaw, err := pipeline.RunRaw(ctx, texts)
	if err != nil {
		return fmt.Errorf("run first batch: %w", err)
	}
	firstElapsed := time.Since(firstStarted)
	tokenized, err := tokenize(model, texts)
	if err != nil {
		return err
	}
	embeddings, err := clsEmbeddings(firstRaw)
	if err != nil {
		return err
	}
	caseResults := make([]caseResult, len(cases))
	for i, input := range cases {
		caseResults[i] = caseResult{
			ID:            input.ID,
			InputIDs:      tokenized[i].TokenIDs,
			AttentionMask: tokenized[i].AttentionMask,
			Embedding:     embeddings[i],
		}
	}

	for range 2 {
		if _, err := pipeline.RunRaw(ctx, texts); err != nil {
			return fmt.Errorf("warm batch inference: %w", err)
		}
	}
	for range 2 {
		if _, err := pipeline.RunRaw(ctx, []string{texts[0]}); err != nil {
			return fmt.Errorf("warm single inference: %w", err)
		}
	}
	singleTimes := make([]float64, 0, benchmarkRepetitions)
	for range benchmarkRepetitions {
		started := time.Now()
		if _, err := pipeline.RunRaw(ctx, []string{texts[0]}); err != nil {
			return fmt.Errorf("warm single inference: %w", err)
		}
		singleTimes = append(singleTimes, float64(time.Since(started).Microseconds())/1000)
	}
	batchStarted := time.Now()
	for range batchRepetitions {
		if _, err := pipeline.RunRaw(ctx, texts); err != nil {
			return fmt.Errorf("warm batch inference: %w", err)
		}
	}
	batchElapsed := time.Since(batchStarted)
	batchMS := float64(batchElapsed.Microseconds()) / 1000

	parity, err := compareBatchAndSingleton(ctx, pipeline, firstRaw, cases)
	if err != nil {
		return err
	}
	var microbatchTotalMS float64
	var microbatchCalls int
	var microbatchInputShapes [][]int
	if *microbatchSize > 0 {
		groups := textGroups(texts, *microbatchSize)
		microbatchCalls = len(groups)
		microbatchInputShapes = inputShapes(tokenized, *microbatchSize)
		for range 2 {
			for _, group := range groups {
				if _, err := pipeline.RunRaw(ctx, group); err != nil {
					return fmt.Errorf("warm variable-length microbatch: %w", err)
				}
			}
		}
		started := time.Now()
		for range batchRepetitions {
			for _, group := range groups {
				if _, err := pipeline.RunRaw(ctx, group); err != nil {
					return fmt.Errorf("run variable-length microbatch: %w", err)
				}
			}
		}
		microbatchTotalMS = float64(time.Since(started).Microseconds()) / 1000
	}
	var memoryAfterWarm runtime.MemStats
	runtime.ReadMemStats(&memoryAfterWarm)

	boundaryText := strings.Repeat("token ", maximumModelTokens-3)
	boundaryTokenized, err := tokenize(model, []string{boundaryText})
	if err != nil {
		return err
	}
	boundary := boundaryTokenized[0]
	if len(boundary.TokenIDs) != maximumModelTokens {
		return fmt.Errorf("boundary tokenizer probe produced %d tokens; expected %d", len(boundary.TokenIDs), maximumModelTokens)
	}
	boundaryHash := hashTokenIDs(boundary.TokenIDs)
	overlongText := strings.Repeat("token ", 33000)
	overlongIDs := model.Tokenizer.GoTokenizer.Tokenizer.EncodeWithAnnotations(overlongText).IDs
	if _, err := tokenize(model, []string{overlongText}); err == nil {
		return errors.New("overlong tokenizer probe should be rejected before inference")
	}
	overlongHash := hashTokenIDsFromInts(overlongIDs)
	nearLimitText := "Token\u00a0\u00a0word" + strings.Repeat(" token", maximumModelTokens-5)
	nearLimitIDs := model.Tokenizer.GoTokenizer.Tokenizer.EncodeWithAnnotations(nearLimitText).IDs
	_, nearLimitErr := tokenize(model, []string{nearLimitText})
	nearLimitHash := hashTokenIDsFromInts(nearLimitIDs)

	measurement := result{
		Model: modelInfo{
			ID:                      modelID,
			Revision:                modelRevision,
			ArtifactManifestSHA256:  manifestHash,
			Backend:                 "Hugot NewGoSession / GoMLX Go backend",
			GOOS:                    runtime.GOOS,
			GOARCH:                  runtime.GOARCH,
			CGOEnabled:              buildSetting("CGO_ENABLED"),
			GOMAXPROCS:              runtime.GOMAXPROCS(0),
			MaximumTokens:           model.MaxPositionEmbeddings,
			GoMLXBatchBuckets:       append([]int(nil), model.GoMLXModel.BatchBuckets...),
			GoMLXSequenceBuckets:    append([]int(nil), model.GoMLXModel.SequenceBuckets...),
			GoMLXMaxCache:           model.GoMLXModel.MaxCache,
			GoMLXDynamicAxesEnabled: model.GoMLXModel.DynamicAxesEnabled,
			GoMLXPaddingEnabled:     model.GoMLXModel.PaddingEnabled,
			Pooling:                 "raw last_hidden_state[0] followed by Hugot vectorutil.Normalize(p=2)",
		},
		Timings: timingInfo{
			BatchRepetitions: batchRepetitions,
		},
		Memory: memoryInfo{
			HeapAllocAfterLoad:  memoryAfterLoad.HeapAlloc,
			HeapAllocAfterWarm:  memoryAfterWarm.HeapAlloc,
			HeapSysAfterWarm:    memoryAfterWarm.HeapSys,
			TotalAllocAfterWarm: memoryAfterWarm.TotalAlloc,
		},
		Cases:       caseResults,
		BatchParity: parity,
		TokenizerBoundary: tokenizationProbe{
			InputCharacters: len([]rune(boundaryText)),
			MaximumTokens:   maximumModelTokens,
			TokenCount:      len(boundary.TokenIDs),
			InputIDs:        boundary.TokenIDs,
			AttentionMask:   boundary.AttentionMask,
			TokenIDsSHA256:  hex.EncodeToString(boundaryHash[:]),
		},
		TokenizerOverlong: overlongProbe{
			InputCharacters:   len([]rune(overlongText)),
			MaximumTokens:     maximumModelTokens,
			RawTokenCount:     len(overlongIDs),
			WouldReject:       true,
			RawTokenIDsSHA256: hex.EncodeToString(overlongHash[:]),
		},
		TokenizerLimit: overlongProbe{
			InputCharacters:   len([]rune(nearLimitText)),
			MaximumTokens:     maximumModelTokens,
			RawTokenCount:     len(nearLimitIDs),
			WouldReject:       nearLimitErr != nil,
			RawTokenIDsSHA256: hex.EncodeToString(nearLimitHash[:]),
		},
	}
	measurement.Timings.ColdModelLoadSeconds = loadElapsed.Seconds()
	measurement.Timings.FirstBatchInferenceMS = float64(firstElapsed.Microseconds()) / 1000
	measurement.Timings.FirstBatchOutputShape = append([]int64(nil), firstRaw.Dimensions...)
	measurement.Timings.WarmSingleInferenceMS = singleTimes
	measurement.Timings.WarmSingleP50MS = percentile(singleTimes, 0.50)
	measurement.Timings.WarmSingleP95MS = percentile(singleTimes, 0.95)
	measurement.Timings.BatchSize = len(cases)
	measurement.Timings.BatchTotalMS = batchMS
	measurement.Timings.BatchDocumentsPerSecond = float64(len(cases)*batchRepetitions) / batchElapsed.Seconds()
	if *microbatchSize > 0 {
		measurement.Timings.MicrobatchSize = *microbatchSize
		measurement.Timings.MicrobatchCalls = microbatchCalls
		measurement.Timings.MicrobatchInputShapes = microbatchInputShapes
		measurement.Timings.MicrobatchTotalMS = microbatchTotalMS
		measurement.Timings.MicrobatchDocumentsPS = float64(len(cases)*batchRepetitions) / (microbatchTotalMS / 1000)
	}
	measurement.Model.GoVersion = runtime.Version()
	measurement.Model.RuntimeModules = relevantModules()
	measurement.Model.Inputs = tensorInfos(model.InputsMeta)
	measurement.Model.Outputs = tensorInfos(model.OutputsMeta)

	encoded, err := json.MarshalIndent(measurement, "", "  ")
	if err != nil {
		return fmt.Errorf("encode result: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(*outputPath), 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	if err := os.WriteFile(*outputPath, encoded, 0o600); err != nil {
		return fmt.Errorf("write result: %w", err)
	}
	return nil
}

func readCases(path string) ([]testCase, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read synthetic cases: %w", err)
	}
	var cases []testCase
	if err := json.Unmarshal(content, &cases); err != nil {
		return nil, fmt.Errorf("decode synthetic cases: %w", err)
	}
	if len(cases) == 0 {
		return nil, errors.New("synthetic case list must not be empty")
	}
	for _, input := range cases {
		if input.ID == "" {
			return nil, errors.New("synthetic case ID must not be empty")
		}
	}
	seen := make(map[string]struct{}, len(cases))
	for _, input := range cases {
		if _, ok := seen[input.ID]; ok {
			return nil, fmt.Errorf("synthetic case ID %q is duplicated", input.ID)
		}
		seen[input.ID] = struct{}{}
	}
	return cases, nil
}

func parseBuckets(value string) ([]int, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}

	parts := strings.Split(value, ",")
	buckets := make([]int, 0, len(parts))
	previous := 0
	for _, part := range parts {
		bucket, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil {
			return nil, fmt.Errorf("%q is not an integer", part)
		}
		if bucket <= previous {
			return nil, fmt.Errorf("bucket sizes must be positive and strictly increasing")
		}
		buckets = append(buckets, bucket)
		previous = bucket
	}
	return buckets, nil
}

func textGroups(texts []string, size int) [][]string {
	groups := make([][]string, 0, (len(texts)+size-1)/size)
	for start := 0; start < len(texts); start += size {
		end := min(start+size, len(texts))
		groups = append(groups, texts[start:end])
	}
	return groups
}

func inputShapes(tokenized []backends.TokenizedInput, size int) [][]int {
	shapes := make([][]int, 0, (len(tokenized)+size-1)/size)
	for start := 0; start < len(tokenized); start += size {
		end := min(start+size, len(tokenized))
		sequenceLength := 0
		for _, input := range tokenized[start:end] {
			sequenceLength = max(sequenceLength, len(input.TokenIDs))
		}
		shapes = append(shapes, []int{end - start, sequenceLength})
	}
	return shapes
}

func verifyModelArtifacts(modelDir, manifestPath string) (string, error) {
	content, err := os.ReadFile(manifestPath)
	if err != nil {
		return "", fmt.Errorf("read model artifact manifest: %w", err)
	}
	var manifest modelManifest
	if err := json.Unmarshal(content, &manifest); err != nil {
		return "", fmt.Errorf("decode model artifact manifest: %w", err)
	}
	if manifest.ModelID != modelID || manifest.Revision != modelRevision || len(manifest.Files) == 0 {
		return "", fmt.Errorf("model artifact manifest must pin %s at %s", modelID, modelRevision)
	}
	for _, artifact := range manifest.Files {
		if !filepath.IsLocal(artifact.Path) || artifact.Path == "." || artifact.Path == "" {
			return "", fmt.Errorf("model artifact path %q must be local to the model directory", artifact.Path)
		}
		path := filepath.Join(modelDir, artifact.Path)
		file, err := os.Open(path)
		if err != nil {
			return "", fmt.Errorf("open model artifact %q: %w", artifact.Path, err)
		}
		hasher := sha256.New()
		_, copyErr := io.Copy(hasher, file)
		closeErr := file.Close()
		if copyErr != nil {
			return "", fmt.Errorf("hash model artifact %q: %w", artifact.Path, copyErr)
		}
		if closeErr != nil {
			return "", fmt.Errorf("close model artifact %q: %w", artifact.Path, closeErr)
		}
		actual := hex.EncodeToString(hasher.Sum(nil))
		if actual != artifact.SHA256 {
			return "", fmt.Errorf("model artifact %q has SHA-256 %s; expected %s", artifact.Path, actual, artifact.SHA256)
		}
	}
	manifestHash := sha256.Sum256(content)
	return hex.EncodeToString(manifestHash[:]), nil
}

func requireFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("required local model artifact %q: %w", filepath.Base(path), err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("required local model artifact %q is not a regular file", filepath.Base(path))
	}
	return nil
}

func tokenize(model *backends.Model, texts []string) ([]backends.TokenizedInput, error) {
	for _, text := range texts {
		tokenCount := len(model.Tokenizer.GoTokenizer.Tokenizer.EncodeWithAnnotations(text).IDs)
		if err := validateTokenCount(tokenCount); err != nil {
			return nil, err
		}
	}
	batch := backends.NewBatch(len(texts))
	backends.TokenizeInputs(batch, model.Tokenizer, texts)
	inputs := make([]backends.TokenizedInput, len(batch.Input))
	copy(inputs, batch.Input)
	if err := batch.Destroy(); err != nil {
		return nil, fmt.Errorf("destroy tokenizer batch: %w", err)
	}
	return inputs, nil
}

func validateTokenCount(count int) error {
	if count > maximumModelTokens {
		return fmt.Errorf("input has %d tokens; refusing Hugot's silent truncation above the %d-token model limit", count, maximumModelTokens)
	}
	return nil
}

func hashTokenIDs(ids []uint32) [32]byte {
	encoded := make([]byte, len(ids)*4)
	for i, id := range ids {
		binary.LittleEndian.PutUint32(encoded[i*4:], id)
	}
	return sha256.Sum256(encoded)
}

func hashTokenIDsFromInts(ids []int) [32]byte {
	encoded := make([]uint32, len(ids))
	for i, id := range ids {
		encoded[i] = uint32(id)
	}
	return hashTokenIDs(encoded)
}

func validateModelSignature(inputs, outputs []backends.InputOutputInfo) error {
	if len(inputs) != 2 || inputs[0].Name != "input_ids" || inputs[1].Name != "attention_mask" {
		return fmt.Errorf("unexpected model inputs: %v", tensorInfos(inputs))
	}
	if len(outputs) != 1 || outputs[0].Name != outputName || len(outputs[0].Dimensions) != 3 || outputs[0].Dimensions[2] != embeddingSize {
		return fmt.Errorf("unexpected model outputs: %v", tensorInfos(outputs))
	}
	return nil
}

func clsEmbeddings(raw *pipelines.RawFeatureOutput) ([][]float32, error) {
	if raw == nil || raw.OutputName != outputName || len(raw.Dimensions) != 3 || raw.Dimensions[2] != embeddingSize {
		return nil, fmt.Errorf("unexpected raw model output: %#v", raw)
	}
	if len(raw.HiddenStates) != int(raw.Dimensions[0]) {
		return nil, errors.New("raw hidden state batch size does not match model output")
	}
	embeddings := make([][]float32, len(raw.HiddenStates))
	for i, tokens := range raw.HiddenStates {
		if len(tokens) == 0 || len(tokens[0]) != embeddingSize {
			return nil, fmt.Errorf("raw hidden state %d does not contain a CLS vector", i)
		}
		embeddings[i] = vectorutil.Normalize(append([]float32(nil), tokens[0]...), 2)
		if err := validateEmbedding(embeddings[i]); err != nil {
			return nil, fmt.Errorf("embedding %d: %w", i, err)
		}
	}
	return embeddings, nil
}

func validateEmbedding(embedding []float32) error {
	if len(embedding) != embeddingSize {
		return fmt.Errorf("embedding length is %d; expected %d", len(embedding), embeddingSize)
	}
	for _, value := range embedding {
		if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
			return errors.New("embedding contains a non-finite value")
		}
	}
	norm := vectorutil.Norm(embedding, 2)
	if math.Abs(norm-1) > 1e-5 {
		return fmt.Errorf("embedding norm is %.8f; expected 1", norm)
	}
	return nil
}

func compareBatchAndSingleton(ctx context.Context, pipeline *pipelines.FeatureExtractionPipeline, batch *pipelines.RawFeatureOutput, cases []testCase) ([]singleBatchParity, error) {
	results := make([]singleBatchParity, 0, len(cases))
	for index := range cases {
		single, err := pipeline.RunRaw(ctx, []string{cases[index].Text})
		if err != nil {
			return nil, fmt.Errorf("singleton parity inference for %s: %w", cases[index].ID, err)
		}
		batchVectors, err := clsEmbeddings(&pipelines.RawFeatureOutput{
			OutputName:   batch.OutputName,
			Dimensions:   backends.Shape{1, batch.Dimensions[1], batch.Dimensions[2]},
			HiddenStates: [][][]float32{batch.HiddenStates[index]},
		})
		if err != nil {
			return nil, err
		}
		singleVectors, err := clsEmbeddings(single)
		if err != nil {
			return nil, err
		}
		results = append(results, singleBatchParity{
			CaseID:              cases[index].ID,
			MaximumAbsoluteDiff: maximumAbsoluteDifference(batchVectors[0], singleVectors[0]),
			CosineSimilarity:    cosineSimilarity(batchVectors[0], singleVectors[0]),
		})
	}
	return results, nil
}

func buildSetting(name string) string {
	buildInfo, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	for _, setting := range buildInfo.Settings {
		if setting.Key == name {
			return setting.Value
		}
	}
	return "unknown"
}

func maximumAbsoluteDifference(a, b []float32) float64 {
	maximum := 0.0
	for i := range a {
		difference := math.Abs(float64(a[i] - b[i]))
		if difference > maximum {
			maximum = difference
		}
	}
	return maximum
}

func cosineSimilarity(a, b []float32) float64 {
	var dot, normA, normB float64
	for i := range a {
		x, y := float64(a[i]), float64(b[i])
		dot += x * y
		normA += x * x
		normB += y * y
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

func percentile(samples []float64, fraction float64) float64 {
	ordered := append([]float64(nil), samples...)
	sort.Float64s(ordered)
	if len(ordered) == 0 {
		return 0
	}
	index := int(math.Ceil(fraction*float64(len(ordered)))) - 1
	return ordered[max(0, min(index, len(ordered)-1))]
}

func tensorInfos(inputs []backends.InputOutputInfo) []tensorInfo {
	infos := make([]tensorInfo, len(inputs))
	for i, input := range inputs {
		infos[i] = tensorInfo{
			Name:       input.Name,
			DataType:   string(input.DataType),
			Dimensions: append([]int64(nil), input.Dimensions...),
		}
	}
	return infos
}

func relevantModules() []moduleInfo {
	buildInfo, ok := debug.ReadBuildInfo()
	if !ok {
		return nil
	}
	var modules []moduleInfo
	for _, dependency := range buildInfo.Deps {
		if strings.Contains(dependency.Path, "hugot") || strings.Contains(dependency.Path, "gomlx") || strings.Contains(dependency.Path, "/compute") {
			modules = append(modules, moduleInfo{Path: dependency.Path, Version: dependency.Version})
		}
	}
	sort.Slice(modules, func(i, j int) bool { return modules[i].Path < modules[j].Path })
	return modules
}
