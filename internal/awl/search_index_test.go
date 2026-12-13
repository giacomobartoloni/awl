package awl

import (
	"encoding/json"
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
	if documentFingerprint(a) == documentFingerprint(b) || documentFingerprint(a) != documentFingerprint(a) {
		t.Fatal("document fingerprint does not track content identity")
	}
}
