package awl

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAssembleSearchContextBudgetAndProvenance(t *testing.T) {
	hit := searchMatch{Path: "Notes/a.md", Line: 2, Excerpt: "needle café\n", ExcerptStartByte: 1, Section: &searchSection{StartLine: 2, EndLine: 3, ExcerptStartLine: 2, ExcerptEndLine: 2}}
	big := searchMatch{Path: "Notes/b.md", Line: 1, Excerpt: strings.Repeat("x", 1024), ExcerptStartByte: 1}
	related := relatedEvidence{Path: "Notes/c.md", Direction: "outgoing", LinkSource: hit.Path, LinkLine: 3, LinkStartByte: 1, LinkTarget: "Notes/c.md", StartLine: 1, EndLine: 1, ExcerptStartByte: 1, Excerpt: "original constraint"}
	response := searchResponse{Status: "ok", Project: "demo", Revision: "abc", RankingMode: "multi-signal", Matches: []searchMatch{hit, hit, big}, Related: &searchRelated{Items: []relatedEvidence{related}}}
	got := assembleSearchContext(response, 500)
	if got.ContextBytes != len(got.Context) || got.ContextBytes > 500 || got.Included != 2 || got.Omitted != 1 || got.Duplicates != 1 {
		t.Fatalf("unexpected assembly counts: %+v", got)
	}
	if strings.Count(got.Context, "needle café") != 1 || !strings.Contains(got.Context, "original constraint") || strings.Contains(got.Context, "Notes/b.md") || strings.Index(got.Context, "--- direct") > strings.Index(got.Context, "--- related") {
		t.Fatalf("incorrect source ordering or duplicate: %q", got.Context)
	}
}

func TestCLIContractContextAssembly(t *testing.T) {
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	c.mustCall(t, []byte("# Needle\n[constraint](target.md)"), "create", "Notes/source.md", "--json")
	c.mustCall(t, []byte("Never overwrite data."), "create", "Notes/target.md", "--json")
	before := mustListCLI(t, c, "ls", "--json")
	code, raw, stderr := c.call(nil, "search", "--query", "needle", "--related", "--context-bytes", "1024", "--json")
	var got contextResponse
	if code != 0 || stderr != "" || json.Unmarshal(raw, &got) != nil || got.Revision != before.Revision || got.ContextBytes != len(got.Context) || got.ContextBytes > 1024 || got.Included != 2 || !strings.Contains(got.Context, "Never overwrite data.") {
		t.Fatalf("unexpected assembly: exit=%d raw=%s stderr=%q", code, raw, stderr)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields["matches"] != nil || fields["related"] != nil {
		t.Fatal("assembled response duplicates original evidence arrays")
	}
	code, _, _ = c.call(nil, "search", "--query", "needle", "--context-bytes", "255", "--json")
	if code != 2 {
		t.Fatalf("invalid context budget accepted: %d", code)
	}
	if after := mustListCLI(t, c, "ls", "--json"); after.Revision != before.Revision {
		t.Fatal("context assembly changed managed state")
	}
}

func TestContextOmitsRelatedWithoutIncludedSeed(t *testing.T) {
	large := searchMatch{Path: "a.md", Line: 1, Excerpt: strings.Repeat("x", 1024), ExcerptStartByte: 1}
	small := searchMatch{Path: "b.md", Line: 1, Excerpt: "needle", ExcerptStartByte: 1}
	related := relatedEvidence{Path: "c.md", Direction: "outgoing", LinkSource: "a.md", LinkLine: 1, LinkTarget: "c.md", Excerpt: "unanchored"}
	got := assembleSearchContext(searchResponse{Matches: []searchMatch{large, small}, Related: &searchRelated{Items: []relatedEvidence{related}}}, 500)
	if got.Included != 1 || got.Omitted != 2 || got.Unanchored != 1 || strings.Contains(got.Context, "unanchored") {
		t.Fatalf("orphaned graph hint entered context: %+v", got)
	}
}
