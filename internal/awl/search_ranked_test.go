package awl

import "testing"

func TestRankedSearchSignalsAndDiversity(t *testing.T) {
	terms, err := compileSearchTerms([]string{"sync"})
	if err != nil {
		t.Fatal(err)
	}
	makeHit := func(path string, line int, anchor string, headings ...searchHeading) searchMatch {
		hit := searchMatch{Path: path, Line: line, MatchedTerms: 1, Section: &searchSection{Headings: headings}}
		hit.Ranking = rankSignals(hit, anchor, terms)
		return hit
	}
	a := makeHit("Notes/a.md", 1, "async")
	b := makeHit("Notes/b.md", 1, "sync", searchHeading{Title: "Sync"})
	c := makeHit("Notes/b.md", 2, "sync", searchHeading{Title: "Sync"})
	d := makeHit("Notes/sync.md", 1, "sync")
	if a.Ranking.WholeTerms != 0 || b.Ranking.WholeTerms != 1 || b.Ranking.HeadingTerms != 1 || d.Ranking.PathTerms != 1 {
		t.Fatalf("unexpected signals: %+v %+v %+v", a.Ranking, b.Ranking, d.Ranking)
	}
	hits := diverseMatches([]searchMatch{a, b, c, d}, 4)
	if hits[0].Path != b.Path || hits[1].Path != d.Path || hits[2].Path != a.Path || hits[3].Line != c.Line {
		t.Fatalf("unexpected diversified order: %+v", hits)
	}
}

func TestCLIContractRankedSearchOptIn(t *testing.T) {
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	c.mustCall(t, []byte("# Async\nasync example\n"), "create", "Notes/a.md", "--json")
	c.mustCall(t, []byte("# Sync\nsync example\n"), "create", "Notes/z.md", "--json")
	plain := mustSearchCLI(t, c, "--query", "sync", "--sections", "--limit", "1")
	got := mustSearchCLI(t, c, "--query", "sync", "--ranked", "--limit", "1")
	if plain.Matches[0].Path != "Notes/a.md" || got.Matches[0].Path != "Notes/z.md" || got.RankingMode != "multi-signal" || got.Matches[0].Ranking == nil || got.MatchingLines != plain.MatchingLines || got.Revision != plain.Revision {
		t.Fatalf("ranking or baseline changed: plain=%+v ranked=%+v", plain, got)
	}
}

func TestWholeLiteralChecksLaterOccurrences(t *testing.T) {
	terms, err := compileSearchTerms([]string{"sync"})
	if err != nil {
		t.Fatal(err)
	}
	if wholeLiteral("async syncer sync_worker", terms[0]) || !wholeLiteral("async then sync", terms[0]) {
		t.Fatal("whole literal boundary detection lost a later exact match")
	}
}
