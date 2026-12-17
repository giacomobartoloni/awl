package awl

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSearchLiteralUnicodeAndPhysicalLines(t *testing.T) {
	terms, err := compileSearchTerms([]string{"CAFÉ", "a.b", "café"})
	if err != nil || len(terms) != 2 {
		t.Fatalf("terms=%v err=%v", terms, err)
	}
	ranked := newSearchRanking(len(terms), 10)
	body := "---\r\nlabel: café\r\n---\r\n\r\naXb\r\ncafé a.b"
	if err := ranked.addDocument(context.Background(), "note.md", body, terms); err != nil {
		t.Fatal(err)
	}
	hits := ranked.matches()
	if ranked.count != 2 || len(hits) != 2 || hits[0].Line != 6 || hits[0].MatchedTerms != 2 || hits[1].Line != 2 || hits[1].Excerpt != "label: café" {
		t.Fatalf("unexpected matches: %+v", hits)
	}
}

func TestSearchExcerptContainsLateMatchAndPreservesUTF8(t *testing.T) {
	line := strings.Repeat("界", 700) + "needle" + strings.Repeat("é", 700)
	first := strings.Index(line, "needle")
	excerpt, start := searchExcerpt(line, first)
	if len(excerpt) > maxExcerptBytes || !utf8.ValidString(excerpt) || !strings.Contains(excerpt, "needle") || line[start:start+len(excerpt)] != excerpt {
		t.Fatalf("invalid excerpt: start=%d size=%d", start, len(excerpt))
	}
}

func TestSearchRankingBoundsRetainedHits(t *testing.T) {
	terms, err := compileSearchTerms([]string{"alpha", "beta"})
	if err != nil {
		t.Fatal(err)
	}
	ranked := newSearchRanking(len(terms), 2)
	if err := ranked.addDocument(context.Background(), "a.md", strings.Repeat("alpha\n", 100)+"alpha beta\n", terms); err != nil {
		t.Fatal(err)
	}
	hits := ranked.matches()
	if ranked.count != 101 || len(ranked.buckets[1]) != 2 || len(hits) != 2 || hits[0].Line != 101 || hits[1].Line != 1 {
		t.Fatalf("unexpected bounded ranking: %+v", hits)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := ranked.addDocument(ctx, "b.md", "alpha", terms); err == nil {
		t.Fatal("cancelled scan succeeded")
	}
}

func TestSearchScanErrorPreservesGitDiagnostics(t *testing.T) {
	original := fail("GIT_OUTPUT_LIMIT", "bounded capture exceeded")
	if got := coded(searchScanError(context.Background(), original)); got.Code != "GIT_OUTPUT_LIMIT" {
		t.Fatalf("original diagnostic lost: %+v", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := coded(searchScanError(ctx, original)); got.Code != "SEARCH_LIMIT" {
		t.Fatalf("deadline diagnostic lost: %+v", got)
	}
}
