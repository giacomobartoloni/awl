package awl

import (
	"context"
	"strings"
	"testing"
)

func TestSQLiteFTS5DriverAndPhraseQuery(t *testing.T) {
	ctx := context.Background()
	db, err := openSearchDatabase(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, ftsSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO sections_fts(heading,path,body,blob_oid,start_byte,end_byte,start_line,end_line) VALUES(?,?,?,?,?,?,?,?)", "Recovery", "Notes/a.md", "FR-04 GIT_OUTPUT_LIMIT fast-forward", "oid", 0, 36, 1, 1); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"FR-04", "GIT_OUTPUT_LIMIT", "fast-forward", "Recovery"} {
		hits, count, err := queryFTS(ctx, tx, ftsExpression([]string{query}), "Notes", 10)
		if err != nil || count != 1 || len(hits) != 1 || hits[0].score >= 0 {
			t.Fatalf("query %q: count=%d hits=%+v err=%v", query, count, hits, err)
		}
	}
	hits, count, err := queryFTS(ctx, tx, ftsExpression([]string{"FR 04", "x\" OR *"}), "Notes", 10)
	if err != nil || count != 0 || len(hits) != 0 {
		t.Fatalf("phrase escaped incorrectly: %+v %d %v", hits, count, err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO sections_fts(sections_fts) VALUES('integrity-check')"); err != nil {
		t.Fatal(err)
	}
}

func TestCLIContractFTS5Evidence(t *testing.T) {
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	body := "# Sync\r\nFR-04 is accepted.\r\nNever overwrite data.\r\n"
	c.mustCall(t, []byte(body), "create", "Notes/a.md", "--json")
	c.mustCall(t, []byte("Unrelated body"), "create", "Other/FR-04.md", "--json")
	before := mustListCLI(t, c, "ls", "--json")
	mustIndexCLI(t, c, "--refresh")
	got := mustSearchCLI(t, c, "--query", "FR-04", "--fts5", "--directory", "Notes")
	if got.Revision != before.Revision || got.RankingMode != "sqlite-fts5" || len(got.Matches) != 1 || got.Matches[0].Excerpt != body || got.Matches[0].FTSAnchor != "literal-anchor" || got.Matches[0].BM25 == nil {
		t.Fatalf("unexpected FTS evidence: %+v", got)
	}
	preview := mustSearchCLI(t, c, "--query", "FR-04", "--fts5", "--directory", "Other")
	if len(preview.Matches) != 1 || preview.Matches[0].FTSAnchor != "section-preview" || preview.Matches[0].MatchedTerms != 0 || !strings.Contains(preview.Matches[0].Excerpt, "Unrelated body") {
		t.Fatalf("path match claimed literal evidence: %+v", preview)
	}
	if after := mustListCLI(t, c, "ls", "--json"); before.Revision != after.Revision {
		t.Fatal("FTS search modified Git")
	}
}
