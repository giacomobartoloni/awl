package awl

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"path/filepath"
	"sort"
	"strings"
)

// safeListPrefix accepts a project-relative directory, not a document edit
// target. An empty prefix selects the entire managed document tree.
func safeListPrefix(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	trimmed := strings.TrimSuffix(raw, "/")
	if trimmed == "" || strings.Contains(trimmed, "\\") || strings.ContainsRune(trimmed, '\x00') ||
		strings.Contains(trimmed, ":") || filepath.IsAbs(trimmed) {
		return "", fail("INVALID_PATH", "expected a project-relative directory prefix")
	}
	clean := filepath.ToSlash(filepath.Clean(trimmed))
	if clean != trimmed || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") ||
		clean == ".git" || strings.HasPrefix(clean, ".git/") ||
		clean == ".awl" || strings.HasPrefix(clean, ".awl/") {
		return "", fail("INVALID_PATH", "invalid or unsafe directory prefix")
	}
	return clean, nil
}

// listDocuments enumerates regular Markdown blobs in one committed managed
// snapshot. It never traverses the source worktree or creates a Git commit.
func listDocuments(p project, revision, prefix string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), localGitTimeout)
	defer cancel()
	blobs, err := listDocumentBlobs(ctx, p, revision, prefix)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(blobs))
	for _, blob := range blobs {
		paths = append(paths, blob.path)
	}
	return paths, nil
}

type documentBlob struct {
	path string
	oid  string
}

// listDocumentBlobs shares the managed-document scope between listing and search.
func listDocumentBlobs(ctx context.Context, p project, revision, prefix string, paths ...string) ([]documentBlob, error) {
	args := []string{"--literal-pathspecs", "ls-tree", "-r", "-z", revision}
	if len(paths) > 0 {
		args = append(args, "--")
		args = append(args, paths...)
	}
	blobs := []documentBlob{}
	err := readGitStream(ctx, p.GitDir, args, func(_ io.Writer, out *bufio.Reader) error {
		for {
			record, err := out.ReadSlice(0)
			if err == io.EOF && len(record) == 0 {
				return nil
			}
			if err != nil {
				return err
			}
			record = record[:len(record)-1]
			if len(record) == 0 {
				return fail("MANAGED_REPO_CORRUPT", "empty Git tree entry")
			}
			separator := bytes.IndexByte(record, '\t')
			if separator < 0 {
				return fail("MANAGED_REPO_CORRUPT", "malformed Git tree entry")
			}
			info := strings.Fields(string(record[:separator]))
			if len(info) != 3 {
				return fail("MANAGED_REPO_CORRUPT", "malformed Git entry metadata")
			}
			if info[1] != "blob" || info[0] != "100644" && info[0] != "100755" {
				continue
			}
			name := string(record[separator+1:])
			if !strings.HasSuffix(strings.ToLower(name), ".md") {
				continue
			}
			if _, err := safePath(name); err != nil {
				return fail("MANAGED_REPO_CORRUPT", "managed Markdown tree contains an unsafe path")
			}
			if prefix != "" && !strings.HasPrefix(name, prefix+"/") {
				continue
			}
			blobs = append(blobs, documentBlob{path: name, oid: info[2]})
		}
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(blobs, func(i, j int) bool { return blobs[i].path < blobs[j].path })
	return blobs, nil
}
