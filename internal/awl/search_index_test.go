package awl

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mustIndexCLI(t *testing.T, c testCLI, args ...string) indexStatus {
	t.Helper()
	code, raw, stderr := c.call(nil, append(append([]string{"index"}, args...), "--json")...)
	var got indexStatus
	if code != 0 || json.Unmarshal(raw, &got) != nil {
		t.Fatalf("index exit=%d raw=%s stderr=%q", code, raw, stderr)
	}
	return got
}

func TestCLIContractFTS5IndexLifecycle(t *testing.T) {
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	if got := mustIndexCLI(t, c); got.Status != "missing" {
		t.Fatalf("expected missing: %+v", got)
	}
	code, _, _ := c.call(nil, "search", "--query", "needle", "--fts5", "--json")
	if code != 2 {
		t.Fatalf("missing index accepted: %d", code)
	}
	c.mustCall(t, []byte("# Heading\nneedle"), "create", "Notes/a.md", "--json")
	built := mustIndexCLI(t, c, "--refresh")
	if built.Status != "current" || !built.Rebuilt || built.Sections != 1 || built.Indexed != built.Fingerprint {
		t.Fatalf("unexpected checkpoint: %+v", built)
	}
	if got := mustIndexCLI(t, c, "--refresh"); got.Rebuilt || got.Status != "current" {
		t.Fatalf("unchanged refresh rebuilt: %+v", got)
	}
	noop := c.mustCall(t, []byte(`{"old":"needle","new":"needle"}`), "edit", "Notes/a.md", "--request-id", "index-noop", "--json")
	if noop.Commit == built.Revision {
		t.Fatal("fixture did not publish an audit-only commit")
	}
	if got := mustIndexCLI(t, c, "--refresh"); got.Status != "current" || got.Rebuilt || got.Fingerprint != built.Fingerprint || got.Revision != noop.Commit || got.BuiltAt != built.Revision {
		t.Fatalf("audit-only commit invalidated index: %+v", got)
	}
	c.mustCall(t, []byte("{\"old\":\"needle\",\"new\":\"updated\"}"), "edit", "Notes/a.md", "--json")
	if got := mustIndexCLI(t, c); got.Status != "stale" || got.Indexed != built.Indexed {
		t.Fatalf("expected stale: %+v", got)
	}
	code, _, _ = c.call(nil, "search", "--query", "needle", "--fts5", "--json")
	if code != 2 {
		t.Fatalf("stale index accepted: %d", code)
	}
	mustIndexCLI(t, c, "--refresh")
	if got := mustSearchCLI(t, c, "--query", "needle", "--fts5"); len(got.Matches) != 0 {
		t.Fatalf("stale hit survived: %+v", got)
	}
	if got := mustSearchCLI(t, c, "--query", "updated", "--fts5"); len(got.Matches) != 1 {
		t.Fatalf("updated hit missing: %+v", got)
	}
	if got := mustIndexCLI(t, c, "--refresh", "--rebuild"); !got.Rebuilt || got.Status != "current" {
		t.Fatalf("explicit rebuild failed: %+v", got)
	}
}

func TestDocumentFingerprintIgnoresCommitIdentity(t *testing.T) {
	a := []documentBlob{{path: "a.md", oid: "one"}, {path: "b.md", oid: "two"}}
	b := []documentBlob{{path: "a.md", oid: "one"}, {path: "b.md", oid: "three"}}
	if documentFingerprint(a) == documentFingerprint(b) || documentFingerprint(a) != hash([]byte("a.md\x00one\x00b.md\x00two\x00")) {
		t.Fatal("document fingerprint does not track content identity")
	}
}

func TestCLIContractFTS5FailedRefreshPreservesCheckpoint(t *testing.T) {
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	c.mustCall(t, []byte("# A\nneedle"), "create", "Notes/a.md", "--json")
	old := mustIndexCLI(t, c, "--refresh")
	c.mustCall(t, []byte(strings.Repeat("x", maxStructuralDocumentBytes+1)), "create", "Notes/large.md", "--json")
	before := mustListCLI(t, c, "ls", "--json")
	code, raw, _ := c.call(nil, "index", "--refresh", "--json")
	if code != 2 || !strings.Contains(string(raw), "SEARCH_LIMIT") {
		t.Fatalf("expected structural limit, exit=%d raw=%s", code, raw)
	}
	got := mustIndexCLI(t, c)
	if got.Status != "stale" || got.Indexed != old.Indexed || got.Sections != old.Sections || got.BuiltAt != old.BuiltAt {
		t.Fatalf("failed refresh changed checkpoint: old=%+v got=%+v", old, got)
	}
	if after := mustListCLI(t, c, "ls", "--json"); after.Revision != before.Revision {
		t.Fatal("failed refresh changed managed Git")
	}
}

func TestSQLiteIndexRejectsUnknownDatabase(t *testing.T) {
	ctx := context.Background()
	p := project{Common: t.TempDir()}
	if err := os.Mkdir(filepath.Join(p.Common, "awl"), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := openSearchIndex(p, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, "CREATE TABLE unrelated(value TEXT); INSERT INTO unrelated VALUES('retain me')"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if valid, err := indexIdentity(ctx, tx); valid || err == nil || coded(err).Code != "INDEX_INVALID" {
		tx.Rollback()
		t.Fatalf("unrecognized DB accepted: valid=%t err=%v", valid, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var value string
	if err := db.QueryRowContext(ctx, "SELECT value FROM unrelated").Scan(&value); err != nil || value != "retain me" {
		t.Fatalf("unrelated data changed: %q %v", value, err)
	}
}
