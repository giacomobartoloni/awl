package awl

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSectionSearchHeadingsAndFences(t *testing.T) {
	body := "---\r\n# metadata needle\r\n---\r\npreamble needle\r\n# Parent\r\n## Child\r\nneedle alpha\r\n```md\r\n# not a heading\r\nneedle\r\n```\r\nSame\r\n----\r\nneedle\r\n## Child\r\nneedle"
	terms, err := compileSearchTerms([]string{"needle", "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	r := newSearchRanking(len(terms), 10)
	if err := r.addSections(context.Background(), "note.md", body, terms); err != nil {
		t.Fatal(err)
	}
	hits := r.matches()
	if r.count != 4 || r.sectionMatchingLines != 6 || len(hits) != 4 {
		t.Fatalf("unexpected counts: sections=%d lines=%d hits=%+v", r.count, r.sectionMatchingLines, hits)
	}
	best := hits[0]
	want := []searchHeading{{Line: 5, Level: 1, Title: "Parent"}, {Line: 6, Level: 2, Title: "Child"}}
	if best.Line != 7 || best.MatchedTerms != 2 || best.Section.StartLine != 6 || best.Section.EndLine != 11 || !reflect.DeepEqual(best.Section.Headings, want) {
		t.Fatalf("unexpected best hit: %+v section=%+v", best, best.Section)
	}
	if best.Excerpt != "## Child\r\nneedle alpha\r\n```md\r\n# not a heading\r\nneedle\r\n```\r\n" || best.ExcerptTruncated {
		t.Fatalf("source excerpt changed: %q", best.Excerpt)
	}
	if len(hits[1].Section.Headings) != 0 || hits[1].Line != 2 {
		t.Fatalf("frontmatter/preamble was assigned a heading: %+v", hits[1])
	}
	if hits[2].Section.Headings[1].Title != "Same" || hits[2].Section.StartLine != 12 || hits[3].Section.Headings[1].Line != 15 {
		t.Fatalf("setext/repeated heading lost: %+v %+v", hits[2].Section, hits[3].Section)
	}
}

func TestSectionSearchBoundsAndSourceCoordinates(t *testing.T) {
	terms, err := compileSearchTerms([]string{"needle"})
	if err != nil {
		t.Fatal(err)
	}
	body := "# " + strings.Repeat("界", 100) + "\n" + strings.Repeat("long filler\n", 300) + strings.Repeat("é", 900) + "needle\nend"
	r := newSearchRanking(len(terms), 1)
	if err := r.addSections(context.Background(), "note.md", body, terms); err != nil {
		t.Fatal(err)
	}
	hit := r.matches()[0]
	if !hit.ExcerptTruncated || len(hit.Excerpt) > maxExcerptBytes || !utf8.ValidString(hit.Excerpt) || !strings.Contains(hit.Excerpt, "needle") {
		t.Fatalf("bad bounded evidence: %+v", hit)
	}
	if hit.Line != 302 || hit.Section.ExcerptStartLine != 302 || hit.Section.ExcerptEndLine != 302 || !hit.Section.Headings[0].Truncated || len(hit.Section.Headings[0].Title) > maxHeadingBytes {
		t.Fatalf("bad provenance: %+v section=%+v", hit, hit.Section)
	}
	line := strings.Split(body, "\n")[hit.Line-1]
	start := hit.ExcerptStartByte - 1
	if line[start:start+len(hit.Excerpt)] != hit.Excerpt {
		t.Fatal("excerpt is not original source bytes")
	}
}

func TestSectionSearchPlainAndUnclosedBlocks(t *testing.T) {
	terms, err := compileSearchTerms([]string{"needle"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, body string
		sections   int
	}{
		{"plain", "needle\nneedle", 1},
		{"tilde fence", "# H\n~~~~\n# needle\n~~~\n# needle\n~~~~\n# Next\nneedle", 2},
		{"unclosed frontmatter", "---\n# First\nneedle\n# Second\nneedle", 2},
		{"unclosed fence", "# H\n```\n# needle\n# needle", 1},
		{"no matches", "# H\nnone", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newSearchRanking(len(terms), 10)
			if err := r.addSections(context.Background(), "note.md", tc.body, terms); err != nil {
				t.Fatal(err)
			}
			if r.count != tc.sections {
				t.Fatalf("got %d sections, want %d", r.count, tc.sections)
			}
		})
	}
}

func TestSectionSearchSyntheticEvidenceComparison(t *testing.T) {
	// This is a fixed mechanical comparison, not a relevance benchmark.
	// Both arms receive one result and the same maximum excerpt byte budget.
	body := "# Sync\nDivergence is rejected.\nNever overwrite accepted local commits.\n## Other\nDivergence is logged.\n"
	terms, err := compileSearchTerms([]string{"divergence"})
	if err != nil {
		t.Fatal(err)
	}
	lines, sections := newSearchRanking(len(terms), 1), newSearchRanking(len(terms), 1)
	if err := lines.addDocument(context.Background(), "note.md", body, terms); err != nil {
		t.Fatal(err)
	}
	if err := sections.addSections(context.Background(), "note.md", body, terms); err != nil {
		t.Fatal(err)
	}
	lineHit, sectionHit := lines.matches()[0], sections.matches()[0]
	if lines.count != sections.sectionMatchingLines || lineHit.Line != sectionHit.Line || lineHit.MatchedTerms != sectionHit.MatchedTerms {
		t.Fatal("comparison changed the lexical anchor or line count")
	}
	const adjacentEvidence = "Never overwrite accepted local commits."
	if strings.Contains(lineHit.Excerpt, adjacentEvidence) || !strings.Contains(sectionHit.Excerpt, adjacentEvidence) {
		t.Fatal("expected adjacent evidence only in the structural passage")
	}
	if len(sectionHit.Excerpt) > maxExcerptBytes || strings.Contains(sectionHit.Excerpt, "## Other") {
		t.Fatal("passage crossed its bound or section boundary")
	}
}

func TestSectionExcerptExactFitPrecedingLine(t *testing.T) {
	body := "ignored\n" + strings.Repeat("a", maxExcerptBytes-8) + "\nneedle\n"
	start := strings.LastIndex(body, "needle")
	excerpt, first, last, offset := sectionExcerpt(body, start, len(body), 3, 0)
	if len(excerpt) != maxExcerptBytes || first != 2 || last != 3 || offset != 1 || strings.HasPrefix(excerpt, "ignored") {
		t.Fatalf("unexpected window: size=%d lines=%d-%d offset=%d", len(excerpt), first, last, offset)
	}
}
