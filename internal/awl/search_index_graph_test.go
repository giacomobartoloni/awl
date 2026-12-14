package awl

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCLIContractFTS5IndexedGraphAndContext(t *testing.T) {
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	c.mustCall(t, []byte("# Needle\n[constraint](target.md)"), "create", "Notes/source.md", "--json")
	c.mustCall(t, []byte("Never overwrite data."), "create", "Notes/target.md", "--json")
	c.mustCall(t, []byte("[source](source.md)\nPrevious failure."), "create", "Notes/back.md", "--json")
	c.mustCall(t, []byte("[source](../Notes/source.md)"), "create", "Other/outside.md", "--json")
	before := mustListCLI(t, c, "ls", "--json")
	mustIndexCLI(t, c, "--refresh")
	got := mustSearchCLI(t, c, "--query", "needle", "--fts5", "--related", "--directory", "Notes")
	if len(got.Matches) != 1 || got.Related == nil || len(got.Related.Items) != 2 || !got.MatchingLinesUnavailable || got.Revision != before.Revision {
		t.Fatalf("unexpected indexed graph: %+v", got)
	}
	if got.Related.Items[0].Path != "Notes/target.md" || got.Related.Items[1].Path != "Notes/back.md" {
		t.Fatalf("unexpected relation order or scope: %+v", got.Related)
	}
	code, raw, stderr := c.call(nil, "search", "--query", "needle", "--fts5", "--related", "--directory", "Notes", "--context-bytes", "2048", "--json")
	var assembled contextResponse
	if code != 0 || json.Unmarshal(raw, &assembled) != nil || assembled.ContextBytes > 2048 || assembled.Included != 3 || !assembled.MatchingLinesUnavailable || !strings.Contains(assembled.Context, "Never overwrite data.") {
		t.Fatalf("unexpected context: exit=%d raw=%s stderr=%q", code, raw, stderr)
	}
	if after := mustListCLI(t, c, "ls", "--json"); after.Revision != before.Revision {
		t.Fatal("index or graph changed Git")
	}
	c.mustCall(t, nil, "move", "Notes/target.md", "Notes/moved.md", "--json")
	mustIndexCLI(t, c, "--refresh")
	got = mustSearchCLI(t, c, "--query", "needle", "--fts5", "--related", "--directory", "Notes")
	if got.Related == nil || len(got.Related.Items) != 1 || got.Related.Items[0].Path != "Notes/back.md" || got.Related.Unresolved == 0 {
		t.Fatalf("renamed target retained a stale relation: %+v", got.Related)
	}
}

func TestCLIContractFTS5IndexesLateLinks(t *testing.T) {
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	body := "# needle\n" + strings.Repeat("[repeat](first.md)\n", maxGraphEdges+1) + "[late](last.md)\n"
	c.mustCall(t, []byte(body), "create", "Notes/source.md", "--json")
	c.mustCall(t, []byte("first evidence"), "create", "Notes/first.md", "--json")
	c.mustCall(t, []byte("late evidence"), "create", "Notes/last.md", "--json")
	status := mustIndexCLI(t, c, "--refresh")
	if status.Status != "current" || status.GraphTruncated {
		t.Fatalf("persistent graph truncated: %+v", status)
	}
	got := mustSearchCLI(t, c, "--query", "needle", "--fts5", "--related")
	if got.Related == nil || got.Related.Truncated || len(got.Related.Items) != 2 || got.Related.Items[1].Path != "Notes/last.md" {
		t.Fatalf("late link missing or unverified: %+v", got.Related)
	}
}
