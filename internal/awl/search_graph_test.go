package awl

import (
	"context"
	"strings"
	"testing"
)

func TestSearchGraphScopeAndResolution(t *testing.T) {
	g := newSearchGraph([]documentBlob{
		{path: "Notes/source.md"}, {path: "Notes/target.md"}, {path: "target.md"},
		{path: "Specs/target.md"}, {path: "Notes/back.md"},
	})
	for _, tc := range []struct {
		target string
		wiki   bool
		want   string
	}{
		{"target.md", false, "Notes/target.md"},
		{"../Specs/target.md#why", false, "Specs/target.md"},
		{"target", true, ""},
		{"./target|alias", true, "Notes/target.md"},
		{"../../target.md", false, ""},
		{"https://example.invalid/a.md", false, ""},
		{"%2Ftarget.md", false, ""},
	} {
		if got := g.resolve("Notes/source.md", tc.target, tc.wiki); got != tc.want {
			t.Errorf("resolve %q = %q, want %q", tc.target, got, tc.want)
		}
	}
	ctx := context.Background()
	body := "---\nref: [[target]]\n---\n# First\n[target](target.md)\n```\n[ignored](../Specs/target.md)\n```\n# Other\n[other](../Specs/target.md)"
	if err := g.add(ctx, "Notes/source.md", body); err != nil {
		t.Fatal(err)
	}
	if err := g.add(ctx, "Notes/back.md", "[ref](source.md)"); err != nil {
		t.Fatal(err)
	}
	hits := []searchMatch{{Path: "Notes/source.md", Section: &searchSection{StartLine: 4, EndLine: 8}}}
	got := g.selectRelated(hits)
	if len(got.Items) != 2 || got.Items[0].Path != "Notes/target.md" || got.Items[0].LinkLine != 5 || got.Items[1].Path != "Notes/back.md" || got.Items[1].Direction != "backlink" {
		t.Fatalf("unexpected related evidence: %+v", got)
	}
}

func TestSearchGraphBound(t *testing.T) {
	g := newSearchGraph([]documentBlob{{path: "a.md"}, {path: "b.md"}})
	if err := g.add(context.Background(), "a.md", strings.Repeat("[b](b.md)\n", 100)); err != nil {
		t.Fatal(err)
	}
	if len(g.edges) != maxGraphLinksPerDoc || !g.truncated {
		t.Fatalf("unbounded graph: %d truncated=%t", len(g.edges), g.truncated)
	}
}

func TestCLIContractRelatedSearch(t *testing.T) {
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	c.mustCall(t, []byte("# Needle\n[details](target.md)\n"), "create", "Notes/source.md", "--json")
	c.mustCall(t, []byte("# Constraint\nNever overwrite data.\n"), "create", "Notes/target.md", "--json")
	c.mustCall(t, []byte("[source](source.md)\nPrevious attempt failed.\n"), "create", "Notes/back.md", "--json")
	c.mustCall(t, []byte("[source](../Notes/source.md)"), "create", "Other/outside.md", "--json")
	before := mustListCLI(t, c, "ls", "--json")
	got := mustSearchCLI(t, c, "--query", "needle", "--related", "--directory", "Notes")
	if len(got.Matches) != 1 || got.Related == nil || len(got.Related.Items) != 2 || got.Revision != before.Revision {
		t.Fatalf("unexpected graph results: %+v", got)
	}
	if got.Related.Items[0].Path != "Notes/target.md" || !strings.Contains(got.Related.Items[0].Excerpt, "Never overwrite data.") || got.Related.Items[1].Path != "Notes/back.md" || !strings.Contains(got.Related.Items[1].Excerpt, "Previous attempt failed.") {
		t.Fatalf("unexpected previews: %+v", got.Related.Items)
	}
}
