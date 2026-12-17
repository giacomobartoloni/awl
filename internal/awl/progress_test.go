package awl

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

func TestProgressUnknownDownloadSize(t *testing.T) {
	var out bytes.Buffer
	ctx := context.WithValue(t.Context(), progressKey{}, &out)
	bar := newProgress(ctx, "Download", -1, true)
	bar.update(0)
	bar.Write(make([]byte, 1024))
	bar.finish()
	if strings.Contains(out.String(), "%") || !strings.HasSuffix(out.String(), "Download 1.0 KiB\n") {
		t.Fatalf("indeterminate progress: %q", out.String())
	}
}

func TestIndexProgressCountsDocumentsAndPassages(t *testing.T) {
	var out bytes.Buffer
	ctx := context.WithValue(t.Context(), progressKey{}, &out)
	p, _ := semanticProject(t, map[string]string{"Notes/a.md": strings.Repeat("# A\n\nsemantic-alpha\n", 9), "Notes/b.md": "# B\n\nsemantic-beta\n"})
	if _, err := inspectSearchIndex(ctx, p, true, false); err != nil {
		t.Fatal(err)
	}
	var sizes []int
	_, err := refreshSemanticIndex(ctx, p, syntheticProfile(), func(ctx context.Context, texts []string) ([][]float32, error) {
		sizes = append(sizes, len(texts))
		return semanticFixtureEmbedder(ctx, texts)
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(sizes) != 2 || sizes[0] != 8 || sizes[1] != 2 {
		t.Fatalf("unexpected batches %v", sizes)
	}
	for _, part := range []string{"Indexing documents", "100% 2/2", "Reading documents", "Embedding passages", "80% 8/10", "100% 10/10", "Saving semantic index"} {
		if !strings.Contains(out.String(), part) {
			t.Fatalf("missing %q in %q", part, out.String())
		}
	}
	out.Reset()
	if _, err := refreshSemanticIndex(ctx, p, syntheticProfile(), semanticFixtureEmbedder, false); err != nil || out.Len() != 0 {
		t.Fatalf("current index: %q, %v", out.String(), err)
	}
}

func TestProgressEstimateAndInterruptedLine(t *testing.T) {
	var out bytes.Buffer
	ctx := context.WithValue(t.Context(), progressKey{}, &out)
	bar := newProgress(ctx, "Embedding passages", 100, false)
	bar.started = time.Now().Add(-10 * time.Second)
	bar.update(25)
	bar.finish()
	if !strings.Contains(out.String(), "25% 25/100 ETA ") || !strings.HasSuffix(out.String(), "\n") || strings.Contains(out.String(), "100%") {
		t.Fatalf("interrupted progress: %q", out.String())
	}
}

func TestSemanticSnapshotAllowsUnchangedDocuments(t *testing.T) {
	files := map[string]string{"Notes/a.md": "# A\n"}
	p, revision := semanticProject(t, files)
	blobs, err := listDocumentBlobs(t.Context(), p, revision, "")
	if err != nil {
		t.Fatal(err)
	}
	files["other.txt"] = "new"
	next := commitSemanticFiles(t, p, revision, files)
	got, err := checkSemanticSnapshot(t.Context(), p, revision, documentFingerprint(blobs))
	if err != nil || got != next {
		t.Fatalf("unchanged markdown: got %q, err=%v", got, err)
	}
}
