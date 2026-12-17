package awl

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Use a real isolated Git tree, without thousands of CLI publication/audit
// operations. This is a capacity regression, not a latency benchmark.
func scaleFixture(t *testing.T, body string, count int) (project, string) {
	t.Helper()
	root := t.TempDir()
	p := project{Common: root, GitDir: filepath.Join(root, "store.git"), Slug: "scale"}
	if err := os.Mkdir(filepath.Join(root, "awl"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := git("", nil, nil, "init", "--bare", p.GitDir); err != nil {
		t.Fatal(err)
	}
	oid, err := gitText(p.GitDir, nil, []byte(body), "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	last, err := gitText(p.GitDir, nil, []byte("# Final\nunique-needle\n"), "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	var entries strings.Builder
	for i := 0; i < count; i++ {
		fmt.Fprintf(&entries, "100644 blob %s\tdoc-%06d.md\x00", oid, i)
	}
	fmt.Fprintf(&entries, "100644 blob %s\tz-final.md\x00", last)
	tree, err := gitText(p.GitDir, nil, []byte(entries.String()), "mktree", "-z")
	if err != nil {
		t.Fatal(err)
	}
	commit, err := gitText(p.GitDir, nil, []byte("scale fixture\n"), "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit-tree", tree)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := git(p.GitDir, nil, nil, "update-ref", managedRef, commit); err != nil {
		t.Fatal(err)
	}
	return p, oid
}

func TestFTS5IndexBeyondLegacyCardinality(t *testing.T) {
	// 4096 * 16 + 1 = 65537 sections across 4097 documents.
	p, _ := scaleFixture(t, strings.Repeat("# Archive\nbody\n", 16), 4096)
	built, err := inspectSearchIndex(context.Background(), p, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if built.Status != "current" || built.Sections != 65537 || !built.Rebuilt {
		t.Fatalf("unexpected large index: %+v", built)
	}
	terms := []*regexp.Regexp{regexp.MustCompile("unique-needle")}
	got, err := persistentFTSSearch(p, "", []string{"unique-needle"}, terms, 10, false)
	if err != nil || len(got.Matches) != 1 || got.Matches[0].Path != "z-final.md" {
		t.Fatalf("late document not retrieved: %+v err=%v", got, err)
	}
	status, err := inspectSearchIndex(context.Background(), p, false, false)
	if err != nil || status.Status != "current" || status.Sections != built.Sections {
		t.Fatalf("large index status: %+v err=%v", status, err)
	}
	if _, err := searchDocuments(p, "", terms, 10, false); err == nil || coded(err).Code != "SEARCH_LIMIT" {
		t.Fatalf("interactive sequential bound removed: %v", err)
	}
}

func TestIndexBatchBeyondLegacyByteBudget(t *testing.T) {
	body := strings.Repeat("x", 2<<20)
	p, oid := scaleFixture(t, body, 1)
	blobs := make([]documentBlob, 65)
	for i := range blobs {
		blobs[i] = documentBlob{path: fmt.Sprintf("doc-%d.md", i), oid: oid}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	count := 0
	err := scanIndexBlobs(ctx, "Indexing documents", p, blobs, func(_ string, raw string) error {
		if raw != body {
			return fmt.Errorf("batch reader changed source bytes")
		}
		count++
		return nil
	})
	if err != nil || count != len(blobs) {
		t.Fatalf("batch stopped at legacy byte limit: %d %v", count, err)
	}
}

func TestIndexSnapshotFastPath(t *testing.T) {
	p, oid := scaleFixture(t, "# Archive\nbody\n", 2)
	built, err := inspectSearchIndex(context.Background(), p, true, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	db, err := openSearchIndex(p, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	status, blobs, err := readIndexSnapshot(ctx, tx, p, built.Revision)
	if err != nil || status.Status != "current" || status.Fingerprint != built.Fingerprint || blobs != nil {
		t.Fatalf("unchanged snapshot enumerated tree: %+v %v %v", status, blobs, err)
	}
	selected, err := candidateBlobs(ctx, p, built.Revision, "", []ftsCandidate{{path: "doc-000001.md", oid: oid}})
	if err != nil || len(selected) != 1 || selected[0].path != "doc-000001.md" || selected[0].oid != oid {
		t.Fatalf("candidate path lookup: %+v %v", selected, err)
	}
	// A wildcard in a cache path is literal, not a way to select other blobs.
	selected, err = candidateBlobs(ctx, p, built.Revision, "", []ftsCandidate{{path: "doc-*.md"}})
	if err != nil || len(selected) != 0 {
		t.Fatalf("candidate pathspec expanded: %+v %v", selected, err)
	}
}
