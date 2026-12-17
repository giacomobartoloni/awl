package awl

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

func TestGraniteSemanticModelRequiresAvailableCacheSnapshot(t *testing.T) {
	setSemanticModelTestCache(t)
	t.Setenv("HF_HUB_OFFLINE", "1")
	if _, err := openGraniteSemanticModel(context.Background()); err == nil || coded(err).Code != "SEMANTIC_MODEL_UNAVAILABLE" {
		t.Fatalf("semantic model opened without a complete offline cache: %v", err)
	}
}

func TestDownloadPinnedSemanticModelFetchesAndReusesVerifiedCache(t *testing.T) {
	cacheRoot := t.TempDir()
	payload := []byte("small pinned model fixture")
	digest := sha256.Sum256(payload)
	expectedHash := hex.EncodeToString(digest[:])
	revision := strings.Repeat("a", 40)
	expectedPath := "/test/model/resolve/" + revision + "/weights.bin"
	var requestMu sync.Mutex
	requestCount := 0

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestMu.Lock()
		requestCount++
		requestMu.Unlock()
		if r.Method != http.MethodGet || r.URL.Path != expectedPath {
			t.Errorf("unexpected model request: method=%q path=%q", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("model download unexpectedly sent credentials")
		}
		_, _ = w.Write(payload)
	}))
	defer server.Close()
	t.Setenv("HF_ENDPOINT", server.URL)
	t.Setenv("HF_HUB_OFFLINE", "0")

	artifacts := []semanticModelArtifact{{Path: "weights.bin", SHA256: expectedHash}}
	var progress bytes.Buffer
	ctx := context.WithValue(context.Background(), progressKey{}, &progress)
	snapshotDir, err := downloadPinnedSemanticModelToCache(ctx, cacheRoot, "test/model", revision, artifacts)
	if err != nil {
		t.Fatalf("download synthetic pinned model: %v", err)
	}
	if !strings.Contains(progress.String(), "Downloading 1/1 weights.bin") || !strings.Contains(progress.String(), "100% 26 B/26 B") {
		t.Fatalf("download progress: %q", progress.String())
	}
	progress.Reset()
	artifactPath := filepath.Join(snapshotDir, "weights.bin")
	got, err := os.ReadFile(artifactPath)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("downloaded artifact=%q err=%v", got, err)
	}

	t.Setenv("HF_HUB_OFFLINE", "1")
	reusedDir, err := downloadPinnedSemanticModelToCache(ctx, cacheRoot, "test/model", revision, artifacts)
	if progress.Len() != 0 {
		t.Fatalf("unexpected download on cache hit: %q", progress.String())
	}
	if err != nil || reusedDir != snapshotDir {
		t.Fatalf("complete model cache was not reused offline: dir=%q err=%v", reusedDir, err)
	}
	requestMu.Lock()
	gotRequests := requestCount
	requestMu.Unlock()
	if gotRequests != 1 {
		t.Fatalf("cache reuse made another network request: count=%d", gotRequests)
	}

	if err := os.WriteFile(artifactPath, []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := downloadPinnedSemanticModelToCache(context.Background(), cacheRoot, "test/model", revision, artifacts); err == nil ||
		coded(err).Code != "SEMANTIC_MODEL_UNAVAILABLE" || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("corrupt cached model artifact was accepted: %v", err)
	}
	requestMu.Lock()
	gotRequests = requestCount
	requestMu.Unlock()
	if gotRequests != 1 {
		t.Fatalf("corrupt cache caused an unexpected network request: count=%d", gotRequests)
	}
}

func TestDownloadGraniteModelHonorsOfflineCacheMiss(t *testing.T) {
	setSemanticModelTestCache(t)
	t.Setenv("HF_HUB_OFFLINE", "1")
	_, err := downloadGraniteModel(context.Background())
	if err == nil || coded(err).Code != "SEMANTIC_MODEL_UNAVAILABLE" || !strings.Contains(err.Error(), "HF_HUB_OFFLINE=1") {
		t.Fatalf("offline cache miss should produce a semantic model diagnostic, got %v", err)
	}
}

func setSemanticModelTestCache(t *testing.T) {
	t.Helper()
	cacheRoot := t.TempDir()
	setSemanticModelUserDirectories(t, cacheRoot, cacheRoot)
}

func TestSemanticCLIRequiresExplicitOptInContract(t *testing.T) {
	for _, args := range [][]string{
		{"search", "--query", "offline notes", "--semantic", "--fts5", "--json"},
		{"search", "--query", "offline notes", "--hybrid", "--sections", "--json"},
		{"index", "--semantic", "--json"},
		{"search", "--json", "--query", "offline notes", "--semantic", "--model-dir", "unused"},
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
	if d := coded(semanticRefreshError(ctx, context.Canceled)); d.Code != "SEARCH_LIMIT" || d.Message != "semantic index refresh canceled" {
		t.Fatalf("refresh cancellation=%+v", d)
	}
	if err := searchScanError(ctx, context.Canceled); coded(err).Code != "SEARCH_LIMIT" {
		t.Fatalf("cancellation diagnostic=%+v", coded(err))
	}

	deadlineCtx, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	if d := coded(semanticRefreshError(deadlineCtx, context.DeadlineExceeded)); d.Code != "SEARCH_LIMIT" || d.Message != "semantic index refresh deadline exceeded" {
		t.Fatalf("refresh deadline=%+v", d)
	}
	if err := searchScanError(deadlineCtx, context.DeadlineExceeded); coded(err).Code != "SEARCH_LIMIT" {
		t.Fatalf("deadline diagnostic=%+v", coded(err))
	}
}
