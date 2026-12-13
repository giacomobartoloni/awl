package awl

import (
	"context"
	"strings"
	"testing"
)

func TestLiteralCorpusRarityAndLength(t *testing.T) {
	terms, err := compileSearchTerms([]string{"rare", "common"})
	if err != nil {
		t.Fatal(err)
	}
	c := newLiteralCorpus(len(terms))
	for path, body := range map[string]string{
		"a": "rare  ",
		"b": "common",
		"c": "common",
		"d": "common " + strings.Repeat("x", 100),
	} {
		if err := c.add(context.Background(), path, body, terms); err != nil {
			t.Fatal(err)
		}
	}
	if c.df[0] != 1 || c.df[1] != 3 || c.score("a") <= c.score("b") || c.score("b") <= c.score("d") {
		t.Fatalf("unexpected corpus ranking: rare=%g common=%g long=%g", c.score("a"), c.score("b"), c.score("d"))
	}
}

func TestLiteralCorpusFrequencyBound(t *testing.T) {
	terms, err := compileSearchTerms([]string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	c := newLiteralCorpus(len(terms))
	if err := c.add(context.Background(), "a", strings.Repeat("x", 1000), terms); err != nil {
		t.Fatal(err)
	}
	if c.docs["a"].freq[0] != maxLiteralFrequency || c.df[0] != 1 {
		t.Fatal("frequency bound or document count changed")
	}
}

func TestCLIContractFullTextRanking(t *testing.T) {
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	c.mustCall(t, []byte("needle " + strings.Repeat("padding ", 100)), "create", "Notes/a.md", "--json")
	c.mustCall(t, []byte("needle"), "create", "Notes/z.md", "--json")
	ranked := mustSearchCLI(t, c, "--query", "needle", "--ranked", "--limit", "1")
	full := mustSearchCLI(t, c, "--query", "needle", "--full-text", "--limit", "1")
	if ranked.Matches[0].Path != "Notes/a.md" || full.Matches[0].Path != "Notes/z.md" || full.RankingMode != "full-text" || full.Matches[0].Ranking.CorpusScore <= 0 || full.MatchingLines != ranked.MatchingLines {
		t.Fatalf("unexpected full-text result: ranked=%+v full=%+v", ranked, full)
	}
}
