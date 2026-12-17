package awl

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	searchIndexAppID    = 0x41574c49
	searchIndexVersion  = 1
	indexRefreshTimeout = 10 * time.Minute
)

const indexStateSchema = `
CREATE TABLE index_state(
	singleton INTEGER PRIMARY KEY CHECK(singleton=1),
	fingerprint TEXT NOT NULL,
	revision TEXT NOT NULL,
	sections INTEGER NOT NULL,
	graph_truncated INTEGER NOT NULL,
	unresolved_links INTEGER NOT NULL
);
`

type indexStatus struct {
	Status          string `json:"status"`
	Project         string `json:"project"`
	Revision        string `json:"revision"`
	Fingerprint     string `json:"document_fingerprint"`
	Indexed         string `json:"indexed_fingerprint,omitempty"`
	BuiltAt         string `json:"indexed_revision,omitempty"`
	Sections        int    `json:"sections"`
	Rebuilt         bool   `json:"rebuilt"`
	GraphTruncated  bool   `json:"graph_truncated"`
	UnresolvedLinks int    `json:"unresolved_links"`
}

// Hash the ordered managed Markdown path/blob pairs, not the entire Git
// tree. Audit-only commits and non-document entries do not invalidate it.
func documentFingerprint(blobs []documentBlob) string {
	digest := sha256.New()
	for _, blob := range blobs {
		_, _ = digest.Write([]byte(blob.path))
		_, _ = digest.Write([]byte{0})
		_, _ = digest.Write([]byte(blob.oid))
		_, _ = digest.Write([]byte{0})
	}
	return hex.EncodeToString(digest.Sum(nil))
}

// The cache belongs to the source repository's canonical local binding.
// It is neither a managed Markdown document nor a published Git object.
// Refuse symlinks/nonregular files, including SQLite companion files.
// This is a local private-directory policy, not an adversarial TOCTOU sandbox.
func searchIndexPath(p project, create bool) (string, error) {
	parent := filepath.Join(p.Common, "awl")
	info, err := os.Lstat(parent)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fail("UNSAFE_PATH", "index parent is not an ordinary directory")
	}
	dir := filepath.Join(parent, "search-index-v1")
	if create {
		if err := noSymlinkDir(dir); err != nil {
			return "", err
		}
	}
	info, err = os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fail("UNSAFE_PATH", "index directory is not an ordinary directory")
	}
	path := filepath.Join(dir, "index.sqlite")
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		st, err := os.Lstat(path + suffix)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !st.Mode().IsRegular() {
			return "", fail("UNSAFE_PATH", "index or companion file is not regular")
		}
	}
	return path, nil
}

func openSearchIndex(p project, write bool) (*sql.DB, error) {
	path, err := searchIndexPath(p, write)
	if err != nil {
		return nil, err
	}
	if write {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			if err := file.Close(); err != nil {
				return nil, err
			}
		} else if !os.IsExist(err) {
			return nil, err
		}
	} else if _, err := os.Lstat(path); err != nil {
		return nil, err
	}
	uriPath := filepath.ToSlash(path)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	u := url.URL{Scheme: "file", Path: uriPath}
	q := u.Query()
	q.Set("_pragma", "busy_timeout(3000)")
	q.Set("mode", "ro")
	if write {
		q.Set("mode", "rw")
		q.Set("_txlock", "immediate")
	}
	u.RawQuery = q.Encode()
	return openSearchDatabase(u.String())
}

func indexIdentity(ctx context.Context, tx *sql.Tx) (bool, error) {
	var app, version int
	if err := tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&app); err != nil {
		return false, err
	}
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return false, err
	}
	if app == searchIndexAppID && version == searchIndexVersion {
		return true, nil
	}
	if app == 0 && version == 0 {
		var objects int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&objects); err != nil {
			return false, err
		}
		if objects == 0 {
			return false, nil
		}
	}
	return false, fail("INDEX_INVALID", "unknown search index format; move the derived index aside and refresh")
}

func readIndexCheckpoint(ctx context.Context, tx *sql.Tx, status *indexStatus) error {
	valid, err := indexIdentity(ctx, tx)
	if err != nil {
		return err
	}
	status.Status = "missing"
	if !valid {
		return nil
	}
	err = tx.QueryRowContext(ctx, "SELECT fingerprint,revision,sections,graph_truncated,unresolved_links FROM index_state WHERE singleton=1").Scan(&status.Indexed, &status.BuiltAt, &status.Sections, &status.GraphTruncated, &status.UnresolvedLinks)
	if err == sql.ErrNoRows {
		return fail("INDEX_INVALID", "search index has no committed checkpoint")
	}
	if err != nil {
		return err
	}
	status.Status = "stale"
	return nil
}

// An unchanged immutable commit already identifies the same document tree.
// A changed commit may be audit-only, so compare the document fingerprint.
// A nil blob list means the fast path did not enumerate the tree.
func readIndexSnapshot(ctx context.Context, tx *sql.Tx, p project, revision string) (indexStatus, []documentBlob, error) {
	status := indexStatus{Status: "missing", Project: p.Slug, Revision: revision}
	if err := readIndexCheckpoint(ctx, tx, &status); err != nil {
		return status, nil, err
	}
	if status.Status != "missing" && status.BuiltAt == revision && status.Indexed != "" {
		status.Status, status.Fingerprint = "current", status.Indexed
		return status, nil, nil
	}
	blobs, err := listDocumentBlobs(ctx, p, revision, "")
	if err != nil {
		return status, nil, err
	}
	status.Fingerprint = documentFingerprint(blobs)
	if status.Status != "missing" && status.Indexed == status.Fingerprint {
		status.Status = "current"
	}
	return status, blobs, nil
}

func captureIndexSnapshot(ctx context.Context, p project) (indexStatus, []documentBlob, error) {
	revision, err := headCommit(p)
	if err != nil {
		return indexStatus{}, nil, err
	}
	blobs, err := listDocumentBlobs(ctx, p, revision, "")
	if err != nil {
		return indexStatus{}, nil, err
	}
	return indexStatus{Status: "missing", Project: p.Slug, Revision: revision, Fingerprint: documentFingerprint(blobs)}, blobs, nil
}

func inspectSearchIndex(parent context.Context, p project, refresh, rebuild bool) (indexStatus, error) {
	timeout := localGitTimeout
	if refresh {
		timeout = indexRefreshTimeout
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	if refresh {
		progressMessage(ctx, "Checking lexical index...")
	}
	defer cancel()
	revision, err := headCommit(p)
	if err != nil {
		return indexStatus{}, err
	}
	status := indexStatus{Project: p.Slug, Revision: revision}
	db, err := openSearchIndex(p, refresh)
	if os.IsNotExist(err) && !refresh {
		status, _, err := captureIndexSnapshot(ctx, p)
		return status, err
	}
	if err != nil {
		return status, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return status, err
	}
	defer tx.Rollback()
	status, _, err = readIndexSnapshot(ctx, tx, p, revision)
	if err != nil {
		return status, err
	}
	if !refresh || status.Status == "current" && !rebuild && !status.GraphTruncated {
		return status, nil
	}
	// Recheck the snapshot after acquiring the writer lock. An older
	// concurrent refresh must not replace a more recently captured index.
	statusNow, currentBlobs, err := captureIndexSnapshot(ctx, p)
	if err != nil {
		return status, err
	}
	if statusNow.Fingerprint != status.Fingerprint {
		return status, fail("INDEX_STALE", "managed documents changed during refresh; retry")
	}
	status.Revision = statusNow.Revision
	blobs := currentBlobs
	if status.Status == "missing" {
		for _, stmt := range []string{
			ftsSchema, indexStateSchema, indexLinksSchema,
			fmt.Sprintf("PRAGMA application_id=%d", searchIndexAppID), fmt.Sprintf("PRAGMA user_version=%d", searchIndexVersion),
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return status, err
			}
		}
	} else {
		for _, stmt := range []string{"DELETE FROM sections_fts", "DELETE FROM links"} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return status, err
			}
		}
	}
	graph := newSearchGraph(blobs)
	count, err := populateFTS(ctx, tx, p, blobs, graph)
	if err != nil {
		return status, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO sections_fts(sections_fts) VALUES('integrity-check')"); err != nil {
		return status, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO index_state(singleton,fingerprint,revision,sections,graph_truncated,unresolved_links) VALUES(1,?,?,?,?,?)", status.Fingerprint, status.Revision, count, graph.truncated, graph.unresolved); err != nil {
		return status, err
	}
	if err := tx.Commit(); err != nil {
		return status, err
	}
	status.Status, status.Indexed, status.BuiltAt, status.Sections, status.Rebuilt = "current", status.Fingerprint, status.Revision, count, true
	status.GraphTruncated, status.UnresolvedLinks = graph.truncated, graph.unresolved
	// Report the indexed snapshot separately if Git advanced after commit.
	now, _, err := captureIndexSnapshot(ctx, p)
	if err != nil {
		return status, err
	}
	status.Revision, status.Fingerprint = now.Revision, now.Fingerprint
	if status.Indexed != status.Fingerprint {
		status.Status = "stale"
	}
	return status, nil
}
