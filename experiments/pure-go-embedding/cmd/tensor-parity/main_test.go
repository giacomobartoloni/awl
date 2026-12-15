package main

import (
	"encoding/json"
	"math"
	"testing"
)

func TestCompareTensorParityRejectsBeyondTolerance(t *testing.T) {
	reference := [][]float32{
		{0.8, 0.6, 0},
		{0.6, 0.8, 0},
		{1, 0, 0},
	}
	candidate := [][]float32{
		{0.8, 0.6, 0},
		{0.6, 0.8, 0},
		{1, 0, 0},
	}
	candidate[1][0] += 2e-4
	candidate[1][1] -= 2e-4

	parity, err := compareTensorParity(testArtifact(reference), testCases(candidate))
	if err != nil {
		t.Fatal(err)
	}
	if parity.NumericalParity {
		t.Fatal("expected numerical parity to fail beyond atol/rtol")
	}
	if parity.RankOrderConsistent == false {
		t.Fatal("small perturbation should not flip a non-tied ranking check")
	}
	if parity.Cases[1].AllClose {
		t.Fatal("perturbed case unexpectedly passed allclose")
	}
	if len(parity.Failures) == 0 {
		t.Fatal("expected at least one parity failure")
	}
}

func TestCompareTensorParityPassesWithinTolerance(t *testing.T) {
	reference := [][]float32{
		{0.8, 0.6, 0},
		{0.6, 0.8, 0},
		{1, 0, 0},
	}
	candidate := [][]float32{
		{0.8, 0.6, 0},
		{0.6, 0.8, 0},
		{1, 0, 0},
	}
	candidate[0][0] += 1e-5
	candidate[0][1] -= 1e-5

	parity, err := compareTensorParity(testArtifact(reference), testCases(candidate))
	if err != nil {
		t.Fatal(err)
	}
	if !parity.NumericalParity || !parity.RankOrderConsistent {
		t.Fatalf("expected parity pass, failures=%v", parity.Failures)
	}
	if parity.ComparedOrderings == 0 {
		t.Fatal("expected at least one non-tied ranking comparison")
	}
}

func TestCompareTensorParitySkipsNearTies(t *testing.T) {
	reference := [][]float32{
		{0.8, 0.6, 0},
		{0.6, 0.8, 0},
		{0.8, 0.6, 0},
	}
	candidate := [][]float32{
		{0.8, 0.6, 0},
		{0.6, 0.8, 0},
		{0.8, 0.6, 0},
	}
	parity, err := compareTensorParity(testArtifact(reference), testCases(candidate))
	if err != nil {
		t.Fatal(err)
	}
	if !parity.NumericalParity || !parity.RankOrderConsistent {
		t.Fatalf("identical near-tie inputs should pass, failures=%v", parity.Failures)
	}
	if parity.SkippedNearTies == 0 {
		t.Fatal("expected identical similarity ordering to be counted as a near tie")
	}
}

func TestVerifyExpectations(t *testing.T) {
	model := modelOutput{
		GOOS:                "darwin",
		GOARCH:              "arm64",
		BackendDescription:  "Go Portable Compute Backend (darwin/arm64, SIMD, NEON, parallelism=10)",
		ActiveArchitectures: []string{"darwin/arm64", "SIMD", "NEON"},
	}
	if err := verifyExpectations("darwin", "arm64", "enabled", model); err != nil {
		t.Fatal(err)
	}
	model.ActiveArchitectures = []string{"darwin/arm64"}
	if err := verifyExpectations("darwin", "arm64", "disabled", model); err != nil {
		t.Fatal(err)
	}
	if err := verifyExpectations("linux", "arm64", "disabled", model); err == nil {
		t.Fatal("expected GOOS mismatch to fail")
	}
	if err := verifyExpectations("darwin", "arm64", "enabled", model); err == nil {
		t.Fatal("expected disabled SIMD to fail enabled expectation")
	}
}

func testArtifact(reference [][]float32) tensorArtifact {
	cases := make([]refCase, len(reference))
	for i, values := range reference {
		row := make([]float32, vectorSize)
		copy(row, values)
		cases[i] = refCase{ID: "case-" + string(rune('a'+i)), ONNXEmbedding: row}
	}
	return tensorArtifact{Cases: cases}
}

func testCases(candidate [][]float32) []caseOutput {
	cases := make([]caseOutput, len(candidate))
	for i, values := range candidate {
		row := make([]float32, vectorSize)
		copy(row, values)
		cases[i] = caseOutput{ID: "case-" + string(rune('a'+i)), Embedding: row}
	}
	return cases
}

func TestParityOutputJSONUsesExistingThresholds(t *testing.T) {
	encoded, err := json.Marshal(toleranceOutput{
		Absolute:       absoluteTolerance,
		Relative:       relativeTolerance,
		MinimumCosine:  minimumCosine,
		RankTieEpsilon: rankTieEpsilon,
	})
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]float64
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if math.Abs(decoded["absolute"]-1e-4) > 0 || math.Abs(decoded["relative"]-1e-4) > 0 || math.Abs(decoded["minimum_cosine"]-0.99999) > 0 || math.Abs(decoded["rank_tie_epsilon"]-1e-4) > 0 {
		t.Fatalf("unexpected parity thresholds: %v", decoded)
	}
}
