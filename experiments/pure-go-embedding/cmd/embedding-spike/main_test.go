package main

import (
	"math"
	"testing"

	"github.com/knights-analytics/hugot/backends"
	"github.com/knights-analytics/hugot/pipelines"
)

func TestCLSEmbeddingsUseFirstTokenAndNormalize(t *testing.T) {
	// This local shape only exercises the selected CLS vector and Hugot's existing L2 helper.
	// The production model contract is checked separately against its 384-wide ONNX output.
	raw := &pipelines.RawFeatureOutput{
		OutputName:   outputName,
		Dimensions:   backends.Shape{1, 2, embeddingSize},
		HiddenStates: [][][]float32{make([][]float32, 2)},
	}
	first := make([]float32, embeddingSize)
	second := make([]float32, embeddingSize)
	first[0], first[1] = 3, 4
	second[0], second[1] = 0, 100
	raw.HiddenStates[0][0] = first
	raw.HiddenStates[0][1] = second

	embeddings, err := clsEmbeddings(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(embeddings) != 1 || math.Abs(float64(embeddings[0][0])-0.6) > 1e-6 || math.Abs(float64(embeddings[0][1])-0.8) > 1e-6 {
		t.Fatalf("expected normalized first token [0.6, 0.8], got [%f, %f]", embeddings[0][0], embeddings[0][1])
	}
	if embeddings[0][2] != 0 {
		t.Fatalf("unexpected nonzero value from a non-CLS token: %f", embeddings[0][2])
	}
}

func TestCLSEmbeddingsRejectEmptySequence(t *testing.T) {
	_, err := clsEmbeddings(&pipelines.RawFeatureOutput{
		OutputName:   outputName,
		Dimensions:   backends.Shape{1, 0, embeddingSize},
		HiddenStates: [][][]float32{nil},
	})
	if err == nil {
		t.Fatal("expected an empty sequence error")
	}
}

func TestValidateTokenCountAllowsModelLimit(t *testing.T) {
	if err := validateTokenCount(maximumModelTokens); err != nil {
		t.Fatalf("expected the exact model limit to be accepted, got %v", err)
	}
}

func TestValidateTokenCountRejectsOverLimit(t *testing.T) {
	if err := validateTokenCount(maximumModelTokens + 1); err == nil {
		t.Fatal("expected an input above the model limit to be rejected")
	}
}

func TestParseBuckets(t *testing.T) {
	buckets, err := parseBuckets("1, 8, 32")
	if err != nil {
		t.Fatal(err)
	}
	if len(buckets) != 3 || buckets[0] != 1 || buckets[1] != 8 || buckets[2] != 32 {
		t.Fatalf("unexpected buckets: %v", buckets)
	}

	for _, value := range []string{"1,1", "8,1", "1,0", "1,nope", "1,,8"} {
		if _, err := parseBuckets(value); err == nil {
			t.Errorf("expected %q to be rejected", value)
		}
	}
}

func TestTextGroupsAndInputShapes(t *testing.T) {
	groups := textGroups([]string{"a", "b", "c", "d", "e"}, 2)
	if len(groups) != 3 || len(groups[0]) != 2 || len(groups[1]) != 2 || len(groups[2]) != 1 || groups[2][0] != "e" {
		t.Fatalf("unexpected text groups: %v", groups)
	}

	tokenized := []backends.TokenizedInput{
		{TokenIDs: []uint32{1, 2, 3}},
		{TokenIDs: []uint32{1, 2, 3, 4, 5}},
		{TokenIDs: []uint32{1, 2}},
	}
	shapes := inputShapes(tokenized, 2)
	if len(shapes) != 2 || len(shapes[0]) != 2 || shapes[0][0] != 2 || shapes[0][1] != 5 || shapes[1][0] != 1 || shapes[1][1] != 2 {
		t.Fatalf("unexpected grouped input shapes: %v", shapes)
	}
}

func TestBuildSettingReportsCompiledCGOState(t *testing.T) {
	if got := buildSetting("CGO_ENABLED"); got != "0" {
		t.Fatalf("expected binary build setting CGO_ENABLED=0, got %q", got)
	}
}
