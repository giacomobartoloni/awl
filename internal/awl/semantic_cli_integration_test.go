package awl

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIContractLexicalSearchNeedsNoModelProvisioning(t *testing.T) {
	c := fixture(t)
	c.init(t)
	body := "# Journal recovery\n\nReplay the transaction journal to restore the local note index after an interrupted write.\n"
	c.mustCall(t, []byte(body), "create", "Notes/recovery.md", "--json")

	code, out, stderr := c.call(nil, "index", "--refresh", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("lexical index without a model: exit=%d output=%q stderr=%q", code, out, stderr)
	}
	var index indexStatus
	if err := json.Unmarshal(out, &index); err != nil || index.Status != "current" {
		t.Fatalf("lexical index without a model: %+v err=%v", index, err)
	}

	plain := mustSearchCLI(t, c, "--query", "transaction journal", "--directory", "Notes")
	if len(plain.Matches) != 1 || plain.Matches[0].Path != "Notes/recovery.md" {
		t.Fatalf("literal search unexpectedly required a model: %+v", plain)
	}
	phrase := mustSearchCLI(t, c, "--query", "transaction journal", "--fts5", "--directory", "Notes")
	if len(phrase.Matches) != 1 || phrase.Matches[0].Path != "Notes/recovery.md" {
		t.Fatalf("FTS token phrase did not match in order: %+v", phrase)
	}
	code, out, stderr = c.call(nil, "search", "--json", "--query", "journal transaction", "--fts5", "--directory", "Notes")
	var reversed searchResponse
	if code != 0 || stderr != "" || json.Unmarshal(out, &reversed) != nil || len(reversed.Matches) != 0 {
		t.Fatalf("FTS query was not treated as an ordered token phrase: exit=%d output=%q stderr=%q", code, out, stderr)
	}
}

func TestSemanticCLIReportsOfflineCacheMiss(t *testing.T) {
	c := fixture(t)
	c.init(t)
	cacheRoot := t.TempDir()
	offline := []string{
		"HF_HUB_OFFLINE=1",
		"HOME=" + cacheRoot,
		"XDG_CACHE_HOME=" + cacheRoot,
		"XDG_CONFIG_HOME=" + cacheRoot,
		"AppData=" + cacheRoot,
		"LocalAppData=" + cacheRoot,
	}

	for _, args := range [][]string{
		{"index", "--refresh", "--semantic", "--json"},
	} {
		code, out, stderr := c.callWithEnv(offline, nil, args...)
		if code == 0 || stderr != "" || !strings.Contains(string(out), `"code":"SEMANTIC_MODEL_UNAVAILABLE"`) ||
			!strings.Contains(string(out), "HF_HUB_OFFLINE=1") {
			t.Fatalf("semantic command should fail clearly when offline cache is empty: args=%q exit=%d output=%q stderr=%q", args, code, out, stderr)
		}
	}
}

func TestSemanticHybridCLIWithProvisionedModel(t *testing.T) {
	sourceModelDir := os.Getenv("AWL_TEST_SEMANTIC_MODEL_DIR")
	if sourceModelDir == "" {
		t.Skip("set AWL_TEST_SEMANTIC_MODEL_DIR to run the native semantic CLI integration")
	}
	sourceModelDir, err := filepath.Abs(sourceModelDir)
	if err != nil {
		t.Fatal(err)
	}

	c := fixture(t)
	c.init(t)
	configHome := t.TempDir()
	cacheRoot := t.TempDir()
	t.Setenv("HOME", configHome)
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("AppData", configHome)
	userConfigHome, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(userConfigHome, "awl", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		t.Fatal(err)
	}
	config := "schema: 1\nmodels:\n  cacheDir: " + cacheRoot + "\n"
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	seedSemanticModelCache(t, sourceModelDir, cacheRoot)
	c.mustCall(t, []byte("# Restore the note index\n\nReplay the SQLite journal to rebuild a consistent local note index after an interrupted write.\n"), "create", "Notes/recovery.md", "--json")
	c.mustCall(t, []byte("# Export a backup\n\nSave the completed notes as Markdown in a dated external backup.\n"), "create", "Notes/backup.md", "--json")

	// Lexical commands stay model-independent. Semantic commands use the preseeded cache.
	code, out, stderr := c.call(nil, "index", "--refresh", "--json")
	var lexical indexStatus
	if code != 0 || stderr != "" || json.Unmarshal(out, &lexical) != nil || lexical.Status != "current" {
		t.Fatalf("lexical indexing without model provisioning: exit=%d output=%q stderr=%q", code, out, stderr)
	}

	query := "How can I make my notes searchable again after a failed write?"
	code, out, stderr = c.call(nil, "search", "--json", "--query", query, "--fts5", "--directory", "Notes")
	var lexicalPhrase searchResponse
	if code != 0 || stderr != "" || json.Unmarshal(out, &lexicalPhrase) != nil || len(lexicalPhrase.Matches) != 0 {
		t.Fatalf("natural-language regression query unexpectedly matched as one lexical phrase: exit=%d output=%q stderr=%q", code, out, stderr)
	}

	offline := []string{
		"HF_HUB_OFFLINE=1", "TRANSFORMERS_OFFLINE=1", "HF_DATASETS_OFFLINE=1",
		"GOPROXY=off", "GOSUMDB=off", "http_proxy=http://127.0.0.1:9",
		"https_proxy=http://127.0.0.1:9", "NO_PROXY=",
		"HOME=" + configHome,
		"XDG_CACHE_HOME=" + cacheRoot,
		"LocalAppData=" + cacheRoot,
		"XDG_CONFIG_HOME=" + configHome,
		"AppData=" + configHome,
	}
	code, out, stderr = c.callWithEnv(offline, nil, "index", "--refresh", "--semantic", "--json")
	if code != 0 || strings.Contains(stderr, "GoMLX: dynamic execution failed") {
		t.Fatalf("semantic index with a preseeded AWL cache: exit=%d output=%q stderr=%q", code, out, stderr)
	}
	var semanticIndex struct {
		Status   string              `json:"status"`
		Lexical  indexStatus         `json:"lexical"`
		Semantic semanticIndexStatus `json:"semantic"`
	}
	if err := json.Unmarshal(out, &semanticIndex); err != nil || semanticIndex.Semantic.Status != "current" || semanticIndex.Semantic.ProfileID == "" {
		t.Fatalf("semantic index checkpoint: %+v err=%v output=%q", semanticIndex, err, out)
	}

	code, out, stderr = c.callWithEnv(offline, nil, "search", "--json", "--hybrid", "--query", query, "--directory", "Notes", "--limit", "5")
	var hybrid searchResponse
	if code != 0 || strings.Contains(stderr, "GoMLX: dynamic execution failed") {
		t.Fatalf("offline natural-language hybrid query: exit=%d output=%q stderr=%q", code, out, stderr)
	}
	if err := json.Unmarshal(out, &hybrid); err != nil || hybrid.Status != "ok" || hybrid.RankingMode != "reciprocal-rank-fusion" {
		t.Fatalf("hybrid response: %+v err=%v output=%q", hybrid, err, out)
	}
	for _, match := range hybrid.Matches {
		if match.Path == "Notes/recovery.md" && match.SemanticDistance != nil && strings.Contains(match.Excerpt, "Replay the SQLite journal") {
			return
		}
	}
	t.Fatalf("natural-language hybrid query did not return its source-grounded semantic result: %+v", hybrid.Matches)
}

func seedSemanticModelCache(t *testing.T, sourceDir, cacheHome string) {
	t.Helper()
	var manifest graniteArtifactManifest
	if err := json.Unmarshal(graniteManifestBytes, &manifest); err != nil {
		t.Fatalf("decode embedded semantic model manifest: %v", err)
	}
	snapshotDir := filepath.Join(cacheHome, filepath.FromSlash(manifest.ModelID), manifest.Revision)
	for _, artifact := range manifest.Files {
		sourcePath := filepath.Join(sourceDir, filepath.FromSlash(artifact.Path))
		destination := filepath.Join(snapshotDir, filepath.FromSlash(artifact.Path))
		if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
			t.Fatalf("create semantic model cache directory: %v", err)
		}
		source, err := os.Open(sourcePath)
		if err != nil {
			t.Fatalf("open provisioned test model artifact %q: %v", artifact.Path, err)
		}
		cached, err := os.OpenFile(destination, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			_ = source.Close()
			t.Fatalf("create cached test model artifact %q: %v", artifact.Path, err)
		}
		if _, err := io.Copy(cached, source); err != nil {
			_ = source.Close()
			_ = cached.Close()
			t.Fatalf("seed cached test model artifact %q: %v", artifact.Path, err)
		}
		if err := source.Close(); err != nil {
			_ = cached.Close()
			t.Fatalf("close source test model artifact %q: %v", artifact.Path, err)
		}
		if err := cached.Close(); err != nil {
			t.Fatalf("close cached test model artifact %q: %v", artifact.Path, err)
		}
	}
}

func TestSemanticSearchMissingCheckpointBeforeModelLoad(t *testing.T) {
	c := fixture(t)
	c.init(t)
	c.mustCall(t, nil, "index", "--refresh", "--json")
	cache := t.TempDir()
	env := []string{"HF_HUB_OFFLINE=1", "HOME=" + cache, "XDG_CACHE_HOME=" + cache, "XDG_CONFIG_HOME=" + cache, "AppData=" + cache, "LocalAppData=" + cache}
	for _, mode := range []string{"--semantic", "--hybrid"} {
		code, out, stderr := c.callWithEnv(env, nil, "search", "--json", mode, "--query", "#124")
		var got result
		if code != 2 || stderr != "" || json.Unmarshal(out, &got) != nil || got.Status != "error" || got.Error == nil || got.Error.Code != "INDEX_MISSING" {
			t.Errorf("%s missing checkpoint: exit=%d output=%q stderr=%q", mode, code, out, stderr)
		}
	}
}
