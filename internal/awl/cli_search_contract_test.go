package awl

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func mustSearchCLI(t *testing.T, c testCLI, args ...string) searchResponse {
	t.Helper()
	code, out, stderr := c.call(nil, append([]string{"search", "--json"}, args...)...)
	if code != 0 || stderr != "" {
		t.Fatalf("search %v: exit=%d output=%q stderr=%q", args, code, out, stderr)
	}
	var got searchResponse
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "ok" || got.Project != "demo" || got.Revision == "" || got.Matches == nil {
		t.Fatalf("incomplete search result: %+v", got)
	}
	return got
}

func TestCLIContractSearchRanksOriginalLinesWithoutWrites(t *testing.T) {
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	if err := os.WriteFile(filepath.Join(c.Source, "not-managed.md"), []byte("SYNC failure"), 0600); err != nil {
		t.Fatal(err)
	}
	c.mustCall(t, []byte("---\nstatus: draft\n---\n# Sync\nFailure during SYNC\n"), "create", "Notes/a.md", "--json")
	c.mustCall(t, []byte("sync\n"), "create", "Notes/b.md", "--json")
	c.mustCall(t, []byte("sync\n"), "create", "Other/c.md", "--json")
	before := mustListCLI(t, c, "ls", "--json")
	got := mustSearchCLI(t, c, "--query", "sync", "--query", "FAILURE", "--query", "SYNC", "--directory", "Notes", "--limit", "2")
	if got.Revision != before.Revision || got.MatchingLines != 3 || !got.Truncated {
		t.Fatalf("unexpected search envelope: %+v", got)
	}
	want := []searchMatch{
		{Path: "Notes/a.md", Line: 5, MatchedTerms: 2, Excerpt: "Failure during SYNC", ExcerptStartByte: 1},
		{Path: "Notes/a.md", Line: 4, MatchedTerms: 1, Excerpt: "# Sync", ExcerptStartByte: 1},
	}
	if !reflect.DeepEqual(got.Matches, want) {
		t.Fatalf("got %+v, want %+v", got.Matches, want)
	}
	all := mustSearchCLI(t, c, "--query", "sync")
	if all.MatchingLines != 4 || all.Truncated {
		t.Fatalf("source worktree leaked or results lost: %+v", all)
	}
	empty := mustSearchCLI(t, c, "--query", "not present")
	if empty.MatchingLines != 0 || len(empty.Matches) != 0 || empty.Truncated {
		t.Fatalf("unexpected no-match result: %+v", empty)
	}
	if after := mustListCLI(t, c, "ls", "--json"); !reflect.DeepEqual(before, after) {
		t.Fatal("search changed managed state")
	}
	c.mustCall(t, []byte(`{"old":"Failure during SYNC","new":"Recovered"}`), "edit", "Notes/a.md", "--json")
	afterEdit := mustSearchCLI(t, c, "--query", "failure")
	if afterEdit.Revision == before.Revision || afterEdit.MatchingLines != 0 {
		t.Fatalf("search did not read the new committed snapshot: %+v", afterEdit)
	}
}

func TestCLIContractSearchValidationAndHelp(t *testing.T) {
	c := fixture(t)
	for _, args := range [][]string{
		{"search", "--json"},
		{"search", "--query", " ", "--json"},
		{"search", "--query", "x", "--limit", "0", "--json"},
		{"search", "--query", "x", "--directory", "../outside", "--json"},
	} {
		code, out, stderr := c.call(nil, args...)
		if code != 2 || !strings.Contains(string(out), `"status":"error"`) || stderr != "" {
			t.Fatalf("search %v: exit=%d output=%q stderr=%q", args, code, out, stderr)
		}
	}
	code, out, stderr := c.call(nil, "search", "--help")
	if code != 0 || !strings.Contains(string(out), "--query") || stderr != "" {
		t.Fatalf("search help: exit=%d output=%q stderr=%q", code, out, stderr)
	}
	code, out, stderr = c.call(nil, "search", "--query", "term", "--json")
	if code != 2 || !strings.Contains(string(out), "PROJECT_NOT_INITIALIZED") {
		t.Fatalf("search before init: exit=%d output=%q stderr=%q", code, out, stderr)
	}
	if _, err := os.Lstat(c.Data); !os.IsNotExist(err) {
		t.Fatalf("search created managed storage: %v", err)
	}
}
