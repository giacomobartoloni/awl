package awl

import (
	"encoding/json"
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

func TestSemanticCLIReportsOfflineCacheMissWithoutModelDir(t *testing.T) {
	c := fixture(t)
	c.init(t)
	cacheRoot := t.TempDir()
	offline := []string{
		"HF_HUB_OFFLINE=1",
		"HOME=" + cacheRoot,
		"XDG_CACHE_HOME=" + cacheRoot,
		"LocalAppData=" + cacheRoot,
	}

	for _, args := range [][]string{
		{"search", "--json", "--semantic", "--query", "offline model cache"},
		{"index", "--refresh", "--semantic", "--json"},
	} {
		code, out, stderr := c.callWithEnv(offline, nil, args...)
		if code == 0 || stderr != "" || !strings.Contains(string(out), `"code":"SEMANTIC_MODEL_UNAVAILABLE"`) ||
			!strings.Contains(string(out), "HF_HUB_OFFLINE=1") {
			t.Fatalf("semantic command without --model-dir should fail clearly when offline cache is empty: args=%q exit=%d output=%q stderr=%q", args, code, out, stderr)
		}
	}
}

func TestSemanticHybridCLIWithProvisionedModel(t *testing.T) {
	modelDir := os.Getenv("AWL_TEST_SEMANTIC_MODEL_DIR")
	if modelDir == "" {
		t.Skip("set AWL_TEST_SEMANTIC_MODEL_DIR to run the native semantic CLI integration")
	}
	modelDir, err := filepath.Abs(modelDir)
	if err != nil {
		t.Fatal(err)
	}

	c := fixture(t)
	c.init(t)
	c.mustCall(t, []byte("# Restore the note index\n\nReplay the SQLite journal to rebuild a consistent local note index after an interrupted write.\n"), "create", "Notes/recovery.md", "--json")
	c.mustCall(t, []byte("# Export a backup\n\nSave the completed notes as Markdown in a dated external backup.\n"), "create", "Notes/backup.md", "--json")

	// These lexical commands run without --model-dir; the model is opened only
	// by the explicit semantic index and hybrid query commands below.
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
	}
	code, out, stderr = c.callWithEnv(offline, nil, "index", "--refresh", "--semantic", "--model-dir", modelDir, "--json")
	if code != 0 {
		t.Fatalf("semantic index with explicitly provisioned local model: exit=%d output=%q stderr=%q", code, out, stderr)
	}
	var semanticIndex struct {
		Status   string              `json:"status"`
		Lexical  indexStatus         `json:"lexical"`
		Semantic semanticIndexStatus `json:"semantic"`
	}
	if err := json.Unmarshal(out, &semanticIndex); err != nil || semanticIndex.Semantic.Status != "current" || semanticIndex.Semantic.ProfileID == "" {
		t.Fatalf("semantic index checkpoint: %+v err=%v output=%q", semanticIndex, err, out)
	}

	code, out, stderr = c.callWithEnv(offline, nil, "search", "--json", "--hybrid", "--query", query, "--directory", "Notes", "--limit", "5", "--model-dir", modelDir)
	var hybrid searchResponse
	if code != 0 {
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
