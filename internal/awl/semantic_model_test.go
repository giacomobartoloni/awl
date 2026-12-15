package awl

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

func TestGraniteSemanticProfilePinsValidatedArtifacts(t *testing.T) {
	digest := sha256.Sum256(graniteManifestBytes)
	if got := hex.EncodeToString(digest[:]); got != "e9e53932e677bff522f2a2a412764dbc86eda5727b5682c34a7c783f6369a2ec" {
		t.Fatalf("embedded model manifest digest changed: %s", got)
	}
	profile := graniteSemanticProfile(hex.EncodeToString(digest[:]))
	if profile.Model != graniteModelID || profile.Revision != graniteModelRevision || profile.ArtifactDigest != "sha256:"+hex.EncodeToString(digest[:]) ||
		profile.TokenizerImplementation != graniteTokenizerID || profile.Dimension != graniteEmbeddingSize ||
		profile.Pooling != "cls-token-l2" || !profile.Normalized || profile.Metric != "cosine" {
		t.Fatalf("Granite semantic profile differs from the validated contract: %+v", profile)
	}
	if _, _, err := profile.identity(); err != nil {
		t.Fatalf("pinned Granite semantic profile is invalid: %v", err)
	}
}

func TestGraniteSemanticModelRequiresExplicitProvisionedDirectory(t *testing.T) {
	if _, err := openGraniteSemanticModel(context.Background(), ""); err == nil || coded(err).Code != "SEMANTIC_MODEL_UNAVAILABLE" {
		t.Fatalf("semantic model opened without an explicit local directory: %v", err)
	}
	if _, err := verifyGraniteArtifacts(context.Background(), t.TempDir()); err == nil || coded(err).Code != "SEMANTIC_MODEL_UNAVAILABLE" {
		t.Fatalf("unprovisioned directory was accepted: %v", err)
	}
}

func TestSemanticCLIRequiresExplicitOptInContract(t *testing.T) {
	for _, args := range [][]string{
		{"search", "--query", "offline notes", "--semantic", "--json"},
		{"search", "--query", "offline notes", "--hybrid", "--json"},
		{"index", "--semantic", "--model-dir", "/tmp/model", "--json"},
	} {
		var stdout, stderr bytes.Buffer
		if code := Run(args, nil, &stdout, &stderr); code == 0 || !strings.Contains(stdout.String(), `"code":"USAGE"`) {
			t.Fatalf("invalid semantic CLI contract was accepted: args=%q exit=%d stdout=%q stderr=%q", args, code, stdout.String(), stderr.String())
		}
	}
}

func TestSemanticCancellationUsesExistingSearchLimitDiagnostic(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := searchScanError(ctx, context.Canceled); coded(err).Code != "SEARCH_LIMIT" {
		t.Fatalf("cancellation diagnostic=%+v", coded(err))
	}

	deadlineCtx, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	if err := searchScanError(deadlineCtx, context.DeadlineExceeded); coded(err).Code != "SEARCH_LIMIT" {
		t.Fatalf("deadline diagnostic=%+v", coded(err))
	}
}
