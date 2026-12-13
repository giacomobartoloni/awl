package awl

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestGoldmarkStructuralBoundaries(t *testing.T) {
	body := "---\r\n# hidden\r\n---\r\n#\r\nneedle\r\n> # quoted\r\n> needle\r\n\r\n<div>\r\n# not a heading\r\n</div>\r\n\r\nLong\r\nheading\r\n=======\r\nneedle\r\n"
	terms, err := compileSearchTerms([]string{"needle"})
	if err != nil {
		t.Fatal(err)
	}
	r := newSearchRanking(len(terms), 10)
	if err := r.addSections(context.Background(), "note.md", body, terms); err != nil {
		t.Fatal(err)
	}
	hits := r.matches()
	if len(hits) != 2 || r.sectionMatchingLines != 3 {
		t.Fatalf("unexpected sections: %+v", hits)
	}
	first, second := hits[0].Section, hits[1].Section
	if first.StartLine != 4 || first.EndLine != 12 || !reflect.DeepEqual(first.Headings, []searchHeading{{Line: 4, Level: 1}}) {
		t.Fatalf("unexpected empty heading boundary: %+v", first)
	}
	if second.StartLine != 13 || second.EndLine != 16 || !reflect.DeepEqual(second.Headings, []searchHeading{{Line: 13, Level: 1, Title: "Long heading"}}) {
		t.Fatalf("unexpected multiline heading: %+v", second)
	}
	if hits[1].Excerpt != "Long\r\nheading\r\n=======\r\nneedle\r\n" {
		t.Fatalf("source bytes changed: %q", hits[1].Excerpt)
	}
}

func TestGoldmarkLinkSources(t *testing.T) {
	body := "---\r\nref: [[ignored]]\r\n---\r\n# H\r\nUse `[ignored](ignored.md)` and [real](target.md).\r\n[[target|alias]] ![[ignored]]\r\n[reference][id]\r\n\r\n[id]: target.md\r\n\r\n```\r\n[ignored](ignored.md)\r\n```\r\n"
	g := newSearchGraph([]documentBlob{{path: "source.md"}, {path: "target.md"}, {path: "ignored.md"}})
	if err := g.add(context.Background(), "source.md", body); err != nil {
		t.Fatal(err)
	}
	want := []searchEdge{
		{from: "source.md", to: "target.md", line: 5, startByte: strings.Index("Use `[ignored](ignored.md)` and [real](target.md).", "[real]") + 1},
		{from: "source.md", to: "target.md", line: 6, startByte: 1},
		{from: "source.md", to: "target.md", line: 7, startByte: 1},
	}
	if !reflect.DeepEqual(g.edges, want) {
		t.Fatalf("unexpected links: got %+v want %+v", g.edges, want)
	}
}

func TestGoldmarkStructuralInputBound(t *testing.T) {
	if _, err := parseSearchMarkdown(context.Background(), strings.Repeat("x", maxStructuralDocumentBytes+1)); err == nil {
		t.Fatal("oversized structural document was parsed")
	}
}
