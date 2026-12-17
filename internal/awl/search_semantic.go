package awl

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite/vec"
)

const (
	semanticFormatVersion   = 1
	maxSemanticDimension    = 4096
	maxSemanticPassageBytes = 2048
	maxSemanticPassages     = 10000
	maxSemanticInputBytes   = 24 << 20
	maxSemanticVectorBytes  = 64 << 20
	maxSemanticProfileBytes = 4096
)

const semanticSchema = `
CREATE TABLE semantic_state(
	singleton INTEGER PRIMARY KEY CHECK(singleton=1),
	format_version INTEGER NOT NULL,
	fingerprint TEXT NOT NULL,
	revision TEXT NOT NULL,
	profile_id TEXT NOT NULL,
	profile_json TEXT NOT NULL,
	passages INTEGER NOT NULL CHECK(passages >= 0)
);
CREATE TABLE semantic_passages(
	id INTEGER PRIMARY KEY,
	profile_id TEXT NOT NULL,
	path TEXT NOT NULL,
	blob_oid TEXT NOT NULL,
	section_start_byte INTEGER NOT NULL CHECK(section_start_byte >= 0),
	section_end_byte INTEGER NOT NULL CHECK(section_end_byte > section_start_byte),
	section_start_line INTEGER NOT NULL CHECK(section_start_line > 0),
	section_end_line INTEGER NOT NULL CHECK(section_end_line >= section_start_line),
	passage_start_byte INTEGER NOT NULL CHECK(passage_start_byte >= section_start_byte),
	passage_end_byte INTEGER NOT NULL CHECK(passage_end_byte > passage_start_byte),
	passage_start_line INTEGER NOT NULL CHECK(passage_start_line > 0),
	passage_end_line INTEGER NOT NULL CHECK(passage_end_line >= passage_start_line),
	embedding BLOB NOT NULL,
	UNIQUE(profile_id,path,blob_oid,section_start_byte,section_end_byte,passage_start_byte,passage_end_byte)
);
CREATE INDEX semantic_passages_profile_path ON semantic_passages(profile_id,path);
`

// semanticProfile names every input that can change vector meaning. Its hash
// is persisted with the checkpoint and must match for both indexing and query.
type semanticProfile struct {
	Model                   string `json:"model"`
	Revision                string `json:"revision"`
	ArtifactDigest          string `json:"artifact_digest"`
	TokenizerImplementation string `json:"tokenizer_implementation"`
	Preprocessing           string `json:"preprocessing"`
	Dimension               int    `json:"dimension"`
	Encoding                string `json:"encoding"`
	Pooling                 string `json:"pooling"`
	Normalized              bool   `json:"normalized"`
	Metric                  string `json:"metric"`
}

// semanticProfileV1 identifies indexes created before tokenizer implementation
// identity became part of the profile. It is read only so those vectors can be
// reported as incompatible and explicitly rebuilt.
type semanticProfileV1 struct {
	Model          string `json:"model"`
	Revision       string `json:"revision"`
	ArtifactDigest string `json:"artifact_digest"`
	Preprocessing  string `json:"preprocessing"`
	Dimension      int    `json:"dimension"`
	Encoding       string `json:"encoding"`
	Pooling        string `json:"pooling"`
	Normalized     bool   `json:"normalized"`
	Metric         string `json:"metric"`
}

// semanticPassage is an original UTF-8 source interval. The embedder receives
// only these bounded source passages; it never receives cached/indexed text.
type semanticPassage struct {
	path, oid                        string
	sectionStartByte, sectionEndByte int
	sectionStartLine, sectionEndLine int
	passageStartByte, passageEndByte int
	passageStartLine, passageEndLine int
	headings                         []searchHeading
	text                             string
}

type semanticEmbedder func(context.Context, []string) ([][]float32, error)

type semanticIndexStatus struct {
	Status      string `json:"status"`
	Revision    string `json:"revision"`
	Fingerprint string `json:"document_fingerprint"`
	Indexed     string `json:"indexed_fingerprint,omitempty"`
	BuiltAt     string `json:"indexed_revision,omitempty"`
	ProfileID   string `json:"profile_id"`
	Passages    int    `json:"passages"`
	Rebuilt     bool   `json:"rebuilt"`
}

type semanticCheckpoint struct {
	fingerprint string
	revision    string
	profileID   string
	profileJSON string
	passages    int
}

type semanticSectionIdentity struct {
	path      string
	oid       string
	startByte int
	endByte   int
}

type semanticPassageIdentity struct {
	section semanticSectionIdentity
	start   int
	end     int
}

type semanticCandidate struct {
	identity                         semanticPassageIdentity
	sectionStartLine, sectionEndLine int
	passageStartLine, passageEndLine int
	distance                         float64
}

type semanticSearchResponse struct {
	Status           string
	Project          string
	Revision         string
	Fingerprint      string
	ProfileID        string
	MatchingSections int
	Truncated        bool
	Matches          []searchMatch
}

func (r semanticSearchResponse) searchResponse() searchResponse {
	sections := r.MatchingSections
	return searchResponse{
		Status: r.Status, Project: r.Project, Revision: r.Revision,
		Unit: "section", MatchingSections: &sections, RankingMode: "exact-cosine",
		MatchingLinesUnavailable: true, Truncated: r.Truncated, Matches: r.Matches,
	}
}

type semanticFusionCandidate struct {
	match        searchMatch
	score        float64
	lexicalSeen  bool
	semanticSeen bool
}

func (p semanticProfile) identity() (string, string, error) {
	for _, field := range []string{p.Model, p.Revision, p.ArtifactDigest, p.TokenizerImplementation, p.Preprocessing, p.Pooling} {
		if strings.TrimSpace(field) == "" || strings.TrimSpace(field) != field {
			return "", "", fail("INVALID_PROFILE", "semantic profile identity fields must be nonempty and trimmed")
		}
	}
	digest, ok := strings.CutPrefix(p.ArtifactDigest, "sha256:")
	if !ok || len(digest) != 64 {
		return "", "", fail("INVALID_PROFILE", "semantic artifact digest must be a SHA-256 identity")
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return "", "", fail("INVALID_PROFILE", "semantic artifact digest must be a SHA-256 identity")
	}
	if p.Dimension < 1 || p.Dimension > maxSemanticDimension {
		return "", "", fail("INVALID_PROFILE", "semantic dimension is outside the supported bound")
	}
	if p.Encoding != "float32-le" || p.Metric != "cosine" {
		return "", "", fail("INVALID_PROFILE", "semantic profile requires float32-le encoding and cosine distance")
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return "", "", err
	}
	if len(raw) > maxSemanticProfileBytes {
		return "", "", fail("INVALID_PROFILE", "semantic profile exceeds the supported bound")
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), string(raw), nil
}

func (p semanticProfileV1) identity() (string, string, error) {
	// Validate the legacy fields with the same constraints as a current profile.
	current := semanticProfile{
		Model: p.Model, Revision: p.Revision, ArtifactDigest: p.ArtifactDigest,
		TokenizerImplementation: "legacy-unpinned", Preprocessing: p.Preprocessing,
		Dimension: p.Dimension, Encoding: p.Encoding, Pooling: p.Pooling,
		Normalized: p.Normalized, Metric: p.Metric,
	}
	if _, _, err := current.identity(); err != nil {
		return "", "", err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return "", "", err
	}
	if len(raw) > maxSemanticProfileBytes {
		return "", "", fail("INVALID_PROFILE", "semantic profile exceeds the supported bound")
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), string(raw), nil
}

func encodeSemanticVector(profile semanticProfile, vector []float32) ([]byte, error) {
	norm, err := validateSemanticVector(profile, vector)
	if err != nil {
		return nil, err
	}
	if profile.Normalized && math.Abs(norm-1) > 1e-3 {
		return nil, fail("INVALID_VECTOR", "semantic vector does not match the normalized profile")
	}
	raw := make([]byte, len(vector)*4)
	for i, value := range vector {
		binary.LittleEndian.PutUint32(raw[i*4:], math.Float32bits(value))
	}
	return raw, nil
}

func validateSemanticVector(profile semanticProfile, vector []float32) (float64, error) {
	if len(vector) != profile.Dimension {
		return 0, fail("INVALID_VECTOR", "semantic vector dimension does not match its profile")
	}
	var sum float64
	for _, value := range vector {
		if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
			return 0, fail("INVALID_VECTOR", "semantic vector contains a non-finite value")
		}
		sum += float64(value) * float64(value)
	}
	if sum == 0 || math.IsInf(sum, 0) || math.IsNaN(sum) {
		return 0, fail("INVALID_VECTOR", "cosine distance requires a finite nonzero vector")
	}
	return math.Sqrt(sum), nil
}

func semanticSchemaState(ctx context.Context, tx *sql.Tx, create bool) (bool, error) {
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name IN ('semantic_state','semantic_passages')").Scan(&count); err != nil {
		return false, err
	}
	if count == 0 {
		if !create {
			return false, nil
		}
		if _, err := tx.ExecContext(ctx, semanticSchema); err != nil {
			return false, err
		}
		return true, nil
	}
	if count != 2 {
		return false, fail("INDEX_INVALID", "semantic index schema is incomplete")
	}
	for _, query := range []string{
		"SELECT singleton,format_version,fingerprint,revision,profile_id,profile_json,passages FROM semantic_state LIMIT 0",
		"SELECT id,profile_id,path,blob_oid,section_start_byte,section_end_byte,section_start_line,section_end_line,passage_start_byte,passage_end_byte,passage_start_line,passage_end_line,embedding FROM semantic_passages LIMIT 0",
	} {
		rows, err := tx.QueryContext(ctx, query)
		if err != nil {
			return false, fail("INDEX_INVALID", "semantic index schema is invalid")
		}
		if err := rows.Close(); err != nil {
			return false, err
		}
	}
	return true, nil
}

func readSemanticCheckpoint(ctx context.Context, tx *sql.Tx) (semanticCheckpoint, bool, error) {
	ready, err := semanticSchemaState(ctx, tx, false)
	if err != nil || !ready {
		return semanticCheckpoint{}, false, err
	}
	var checkpoint semanticCheckpoint
	var format int
	err = tx.QueryRowContext(ctx, "SELECT format_version,fingerprint,revision,profile_id,profile_json,passages FROM semantic_state WHERE singleton=1").
		Scan(&format, &checkpoint.fingerprint, &checkpoint.revision, &checkpoint.profileID, &checkpoint.profileJSON, &checkpoint.passages)
	if err == sql.ErrNoRows {
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM semantic_passages").Scan(&count); err != nil {
			return semanticCheckpoint{}, false, err
		}
		if count != 0 {
			return semanticCheckpoint{}, false, fail("INDEX_INVALID", "semantic passages have no checkpoint")
		}
		return semanticCheckpoint{}, false, nil
	}
	if err != nil {
		return semanticCheckpoint{}, false, fail("INDEX_INVALID", "semantic checkpoint is invalid")
	}
	if format != semanticFormatVersion || checkpoint.fingerprint == "" || checkpoint.revision == "" ||
		checkpoint.profileID == "" || checkpoint.passages < 0 {
		return semanticCheckpoint{}, false, fail("INDEX_INVALID", "semantic checkpoint fields are invalid")
	}
	var profile semanticProfile
	if err := json.Unmarshal([]byte(checkpoint.profileJSON), &profile); err != nil {
		return semanticCheckpoint{}, false, fail("INDEX_INVALID", "semantic profile checkpoint is invalid")
	}
	var profileID, profileJSON string
	if profile.TokenizerImplementation == "" {
		var legacy semanticProfileV1
		if err := json.Unmarshal([]byte(checkpoint.profileJSON), &legacy); err != nil {
			return semanticCheckpoint{}, false, fail("INDEX_INVALID", "semantic profile checkpoint is invalid")
		}
		profileID, profileJSON, err = legacy.identity()
	} else {
		profileID, profileJSON, err = profile.identity()
	}
	if err != nil || profileID != checkpoint.profileID || profileJSON != checkpoint.profileJSON {
		return semanticCheckpoint{}, false, fail("INDEX_INVALID", "semantic profile checkpoint identity does not match")
	}
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM semantic_passages").Scan(&count); err != nil {
		return semanticCheckpoint{}, false, err
	}
	if count != checkpoint.passages {
		return semanticCheckpoint{}, false, fail("INDEX_INVALID", "semantic passage count differs from its checkpoint")
	}
	return checkpoint, true, nil
}

func inspectSemanticIndex(ctx context.Context, p project, profile semanticProfile) (semanticIndexStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, localGitTimeout)
	defer cancel()
	profileID, _, err := profile.identity()
	if err != nil {
		return semanticIndexStatus{}, err
	}
	revision, err := headCommit(p)
	if err != nil {
		return semanticIndexStatus{}, err
	}
	db, err := openSearchIndex(p, false)
	if os.IsNotExist(err) {
		return semanticIndexStatus{Status: "missing", Revision: revision, ProfileID: profileID}, nil
	}
	if err != nil {
		return semanticIndexStatus{}, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return semanticIndexStatus{}, err
	}
	defer tx.Rollback()
	if _, err := indexIdentity(ctx, tx); err != nil {
		return semanticIndexStatus{}, err
	}
	checkpoint, found, err := readSemanticCheckpoint(ctx, tx)
	if err != nil {
		return semanticIndexStatus{}, err
	}
	status := semanticIndexStatus{Status: "missing", Revision: revision, ProfileID: profileID}
	if !found {
		return status, nil
	}
	status.Indexed, status.BuiltAt, status.Passages = checkpoint.fingerprint, checkpoint.revision, checkpoint.passages
	if checkpoint.profileID != profileID {
		status.Status = "profile_mismatch"
		return status, nil
	}
	if checkpoint.revision == revision {
		status.Status, status.Fingerprint = "current", checkpoint.fingerprint
		return status, nil
	}
	blobs, err := listDocumentBlobs(ctx, p, revision, "")
	if err != nil {
		return status, err
	}
	status.Fingerprint = documentFingerprint(blobs)
	if status.Fingerprint == checkpoint.fingerprint {
		status.Status = "current"
	} else {
		status.Status = "stale"
	}
	return status, nil
}

// A changed revision can be an audit-only commit. Reject only changes to managed Markdown.
func checkSemanticSnapshot(ctx context.Context, p project, revision, fingerprint string) (string, error) {
	current, err := headCommit(p)
	if err != nil || current == revision {
		return current, err
	}
	blobs, err := listDocumentBlobs(ctx, p, current, "")
	if err != nil {
		return "", err
	}
	if documentFingerprint(blobs) != fingerprint {
		return "", fail("INDEX_STALE", fmt.Sprintf("managed Markdown changed during semantic refresh (%s to %s). Retry awl index --refresh --semantic after writes finish", revision, current))
	}
	return current, nil
}

func embedPassages(ctx context.Context, p project, revision, fingerprint string, texts []string, embed semanticEmbedder) ([][]float32, error) {
	vectors := make([][]float32, 0, len(texts))
	if len(texts) == 0 {
		return vectors, nil
	}
	// Leave the first inference on its own line for GoMLX's fallback diagnostic.
	progressMessage(ctx, fmt.Sprintf("Embedding %d passages...", len(texts)))
	lastCheck := time.Now()
	bar := newProgress(ctx, "Embedding passages", int64(len(texts)), false)
	defer bar.finish()
	for start := 0; start < len(texts); start += maxSemanticBatchSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if time.Since(lastCheck) >= 10*time.Second {
			current, err := checkSemanticSnapshot(ctx, p, revision, fingerprint)
			if err != nil {
				return nil, err
			}
			revision = current
			lastCheck = time.Now()
		}
		end := min(start+maxSemanticBatchSize, len(texts))
		batch, err := embed(ctx, texts[start:end])
		if err != nil {
			return nil, err
		}
		if len(batch) != end-start {
			return nil, fail("INVALID_VECTOR", "embedder returned a different number of vectors than source passages")
		}
		vectors = append(vectors, batch...)
		bar.update(int64(end))
	}
	return vectors, nil
}

// Keep the existing error code for callers that handle interrupted searches.
func semanticRefreshError(ctx context.Context, err error) error {
	switch ctx.Err() {
	case context.Canceled:
		return fail("SEARCH_LIMIT", "semantic index refresh canceled")
	case context.DeadlineExceeded:
		return fail("SEARCH_LIMIT", "semantic index refresh deadline exceeded")
	default:
		return err
	}
}

// refreshSemanticIndex embeds a bounded batch before taking SQLite's writer
// transaction, then publishes vectors and checkpoint together. rebuild skips
// the unchanged-profile fast path but still leaves the previous snapshot intact
// if extraction, embedding, validation, Git recheck, or SQLite publication fails.
func refreshSemanticIndex(ctx context.Context, p project, profile semanticProfile, embed semanticEmbedder, rebuild bool) (semanticIndexStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, indexRefreshTimeout)
	defer cancel()
	if embed == nil {
		return semanticIndexStatus{}, fail("INVALID_EMBEDDER", "semantic refresh requires a passage embedder")
	}
	profileID, profileJSON, err := profile.identity()
	if err != nil {
		return semanticIndexStatus{}, err
	}
	revision, err := headCommit(p)
	if err != nil {
		return semanticIndexStatus{}, err
	}
	blobs, err := listDocumentBlobs(ctx, p, revision, "")
	if err != nil {
		return semanticIndexStatus{}, err
	}
	fingerprint := documentFingerprint(blobs)
	if _, err := searchIndexPath(p, false); os.IsNotExist(err) {
		return semanticIndexStatus{}, fail("INDEX_MISSING", "run awl index --refresh before semantic indexing")
	} else if err != nil {
		return semanticIndexStatus{}, err
	}

	db, err := openSearchIndex(p, true)
	if err != nil {
		return semanticIndexStatus{}, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		db.Close()
		return semanticIndexStatus{}, err
	}
	if err := requireSearchIndex(ctx, tx); err != nil {
		tx.Rollback()
		db.Close()
		return semanticIndexStatus{}, err
	}
	checkpoint, found, err := readSemanticCheckpoint(ctx, tx)
	if err != nil {
		tx.Rollback()
		db.Close()
		return semanticIndexStatus{}, err
	}
	if found && !rebuild && checkpoint.fingerprint == fingerprint && checkpoint.profileID == profileID {
		if err := tx.Commit(); err != nil {
			db.Close()
			return semanticIndexStatus{}, err
		}
		db.Close()
		return semanticIndexStatus{
			Status: "current", Revision: revision, Fingerprint: fingerprint,
			Indexed: fingerprint, BuiltAt: checkpoint.revision, ProfileID: profileID,
			Passages: checkpoint.passages,
		}, nil
	}
	if err := tx.Rollback(); err != nil {
		db.Close()
		return semanticIndexStatus{}, err
	}
	if err := db.Close(); err != nil {
		return semanticIndexStatus{}, err
	}

	passages, err := extractSemanticPassages(ctx, p, blobs)
	if err != nil {
		return semanticIndexStatus{}, err
	}
	vectorBytes := int64(len(passages)) * int64(profile.Dimension) * 4
	if vectorBytes > maxSemanticVectorBytes {
		return semanticIndexStatus{}, fail("SEARCH_LIMIT", "semantic vectors exceed the bounded in-memory publication size")
	}
	texts := make([]string, len(passages))
	for i := range passages {
		texts[i] = passages[i].text
	}
	vectors, err := embedPassages(ctx, p, revision, fingerprint, texts, embed)
	if err != nil {
		if ctx.Err() != nil {
			return semanticIndexStatus{}, semanticRefreshError(ctx, err)
		}
		return semanticIndexStatus{}, err
	}
	progressMessage(ctx, "Saving semantic index...")
	encoded := make([][]byte, len(vectors))
	for i := range vectors {
		if err := ctx.Err(); err != nil {
			return semanticIndexStatus{}, semanticRefreshError(ctx, err)
		}
		encoded[i], err = encodeSemanticVector(profile, vectors[i])
		if err != nil {
			return semanticIndexStatus{}, err
		}
	}

	db, err = openSearchIndex(p, true)
	if err != nil {
		return semanticIndexStatus{}, err
	}
	defer db.Close()
	tx, err = db.BeginTx(ctx, nil)
	if err != nil {
		return semanticIndexStatus{}, err
	}
	defer tx.Rollback()
	if err := requireSearchIndex(ctx, tx); err != nil {
		return semanticIndexStatus{}, err
	}
	if _, err := semanticSchemaState(ctx, tx, true); err != nil {
		return semanticIndexStatus{}, err
	}
	currentRevision, err := checkSemanticSnapshot(ctx, p, revision, fingerprint)
	if err != nil {
		return semanticIndexStatus{}, err
	}

	if _, err := tx.ExecContext(ctx, "DELETE FROM semantic_passages"); err != nil {
		return semanticIndexStatus{}, err
	}
	insert, err := tx.PrepareContext(ctx, `INSERT INTO semantic_passages(
profile_id,path,blob_oid,section_start_byte,section_end_byte,section_start_line,section_end_line,
passage_start_byte,passage_end_byte,passage_start_line,passage_end_line,embedding
) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return semanticIndexStatus{}, err
	}
	for i, passage := range passages {
		if err := ctx.Err(); err != nil {
			insert.Close()
			return semanticIndexStatus{}, semanticRefreshError(ctx, err)
		}
		if _, err := insert.ExecContext(ctx, profileID, passage.path, passage.oid,
			passage.sectionStartByte, passage.sectionEndByte, passage.sectionStartLine, passage.sectionEndLine,
			passage.passageStartByte, passage.passageEndByte, passage.passageStartLine, passage.passageEndLine, encoded[i]); err != nil {
			insert.Close()
			return semanticIndexStatus{}, err
		}
	}
	if err := insert.Close(); err != nil {
		return semanticIndexStatus{}, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM semantic_state"); err != nil {
		return semanticIndexStatus{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO semantic_state(singleton,format_version,fingerprint,revision,profile_id,profile_json,passages)
VALUES(1,?,?,?,?,?,?)`, semanticFormatVersion, fingerprint, currentRevision, profileID, profileJSON, len(passages)); err != nil {
		return semanticIndexStatus{}, err
	}
	if err := tx.Commit(); err != nil {
		return semanticIndexStatus{}, err
	}
	latestRevision, err := headCommit(p)
	if err != nil {
		return semanticIndexStatus{}, err
	}
	latestBlobs, err := listDocumentBlobs(ctx, p, latestRevision, "")
	if err != nil {
		return semanticIndexStatus{}, err
	}
	latestFingerprint := documentFingerprint(latestBlobs)
	status := semanticIndexStatus{
		Status: "current", Revision: latestRevision, Fingerprint: latestFingerprint,
		Indexed: fingerprint, BuiltAt: currentRevision, ProfileID: profileID,
		Passages: len(passages), Rebuilt: true,
	}
	if latestFingerprint != fingerprint {
		status.Status = "stale"
	}
	return status, nil
}

func requireSearchIndex(ctx context.Context, tx *sql.Tx) error {
	valid, err := indexIdentity(ctx, tx)
	if err != nil {
		return err
	}
	if !valid {
		return fail("INDEX_MISSING", "run awl index --refresh before semantic indexing")
	}
	status := indexStatus{}
	if err := readIndexCheckpoint(ctx, tx, &status); err != nil {
		return err
	}
	if status.Status == "missing" {
		return fail("INDEX_MISSING", "run awl index --refresh before semantic indexing")
	}
	return nil
}

func extractSemanticPassages(ctx context.Context, p project, blobs []documentBlob) ([]semanticPassage, error) {
	passages := make([]semanticPassage, 0)
	inputBytes := 0
	oids := make(map[string]string, len(blobs))
	for _, blob := range blobs {
		oids[blob.path] = blob.oid
	}
	err := scanIndexBlobs(ctx, "Reading documents", p, blobs, func(path, body string) error {
		return walkSemanticPassages(ctx, path, oids[path], body, func(passage semanticPassage) error {
			inputBytes += len(passage.text)
			if inputBytes > maxSemanticInputBytes {
				return fail("SEARCH_LIMIT", "semantic source passages exceed the bounded input size")
			}
			if len(passages) == maxSemanticPassages {
				return fail("SEARCH_LIMIT", "semantic source passages exceed the supported count")
			}
			passages = append(passages, passage)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return passages, nil
}

func walkSemanticPassages(ctx context.Context, path, oid, body string, visit func(semanticPassage) error) error {
	md, err := parseSearchMarkdown(ctx, body)
	if err != nil {
		return err
	}
	return walkMarkdownSections(ctx, body, md, func(sectionStart, sectionEnd, sectionFirst, sectionLast int, headings []searchHeading) error {
		ranges, err := semanticPassageRanges(ctx, body, sectionStart, sectionEnd)
		if err != nil {
			return err
		}
		lineOffset, lineNumber := sectionStart, sectionFirst
		for _, span := range ranges {
			if err := ctx.Err(); err != nil {
				return searchScanError(ctx, err)
			}
			lineNumber += strings.Count(body[lineOffset:span[0]], "\n")
			lineOffset = span[0]
			startLine := lineNumber
			endLine := startLine + physicalLineCount(body[span[0]:span[1]]) - 1
			passage := semanticPassage{
				path: path, oid: oid,
				sectionStartByte: sectionStart, sectionEndByte: sectionEnd,
				sectionStartLine: sectionFirst, sectionEndLine: sectionLast,
				passageStartByte: span[0], passageEndByte: span[1],
				passageStartLine: startLine, passageEndLine: endLine,
				headings: append([]searchHeading{}, headings...),
				text:     strings.Clone(body[span[0]:span[1]]),
			}
			if err := visit(passage); err != nil {
				return err
			}
		}
		return nil
	})
}

// Prefer paragraph and physical line boundaries. A line larger than the
// passage limit is split at UTF-8 code point boundaries in the original body.
func semanticPassageRanges(ctx context.Context, body string, start, end int) ([][2]int, error) {
	if start < 0 || end < start || end > len(body) {
		return nil, fail("INTERNAL_ERROR", "semantic source range is outside its document")
	}
	if start == end || strings.TrimSpace(body[start:end]) == "" {
		return nil, nil
	}
	if !utf8.ValidString(body[start:end]) {
		return nil, fail("INVALID_CONTENT", "semantic source must be valid UTF-8")
	}
	var ranges [][2]int
	for cursor := start; cursor < end; {
		if err := ctx.Err(); err != nil {
			return nil, searchScanError(ctx, err)
		}
		if end-cursor <= maxSemanticPassageBytes {
			ranges = append(ranges, [2]int{cursor, end})
			break
		}
		lastLine, lastParagraph := -1, -1
		limit := cursor + maxSemanticPassageBytes
		for pos := cursor; pos < limit; {
			newline := strings.IndexByte(body[pos:limit], '\n')
			if newline < 0 {
				if pos == cursor {
					boundary := limit
					for boundary > cursor && !utf8.RuneStart(body[boundary]) {
						boundary--
					}
					if boundary == cursor {
						return nil, fail("SEARCH_LIMIT", "semantic source has no safe UTF-8 boundary within the passage bound")
					}
					lastLine = boundary
				}
				break
			}
			next := pos + newline + 1
			line := strings.TrimSuffix(body[pos:next-1], "\r")
			lastLine = next
			if strings.TrimSpace(line) == "" {
				lastParagraph = next
			}
			pos = next
		}
		boundary := lastParagraph
		if boundary <= cursor {
			boundary = lastLine
		}
		if boundary <= cursor {
			return nil, fail("SEARCH_LIMIT", "semantic source has no safe line boundary within the passage bound")
		}
		if strings.TrimSpace(body[cursor:boundary]) != "" {
			ranges = append(ranges, [2]int{cursor, boundary})
		}
		cursor = boundary
	}
	return ranges, nil
}

func semanticCandidateSections(ctx context.Context, tx *sql.Tx, profile semanticProfile, query []byte, prefix string, limit int) ([]semanticCandidate, int, error) {
	if limit < 1 || limit > maxSearchResults {
		return nil, 0, fail("USAGE", "semantic limit must be between 1 and 100")
	}
	scope := prefix
	if scope != "" {
		scope += "/"
	}
	const scoped = "profile_id=? AND (?='' OR substr(path,1,length(?))=?)"
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM (
SELECT DISTINCT path,blob_oid,section_start_byte,section_end_byte FROM semantic_passages WHERE `+scoped+")",
		profileID(profile), scope, scope, scope).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := tx.QueryContext(ctx, `WITH scored AS (
	SELECT id,path,blob_oid,section_start_byte,section_end_byte,section_start_line,section_end_line,
		passage_start_byte,passage_end_byte,passage_start_line,passage_end_line,
		vec_distance_cosine(embedding,?) AS distance
	FROM semantic_passages WHERE `+scoped+`
), best_passage AS (
	SELECT *,row_number() OVER (
		PARTITION BY path,blob_oid,section_start_byte,section_end_byte
		ORDER BY distance,passage_start_byte,passage_end_byte,id
	) AS passage_rank
	FROM scored
)
SELECT path,blob_oid,section_start_byte,section_end_byte,section_start_line,section_end_line,
	passage_start_byte,passage_end_byte,passage_start_line,passage_end_line,distance
FROM best_passage WHERE passage_rank=1
ORDER BY distance,path,section_start_byte,blob_oid,passage_start_byte,id LIMIT ?`,
		query, profileID(profile), scope, scope, scope, limit)
	if err != nil {
		return nil, 0, fail("INDEX_INVALID", "SQLite vector search failed: "+err.Error())
	}
	defer rows.Close()
	candidates := make([]semanticCandidate, 0, min(total, limit))
	for rows.Next() {
		var candidate semanticCandidate
		if err := rows.Scan(
			&candidate.identity.section.path, &candidate.identity.section.oid,
			&candidate.identity.section.startByte, &candidate.identity.section.endByte,
			&candidate.sectionStartLine, &candidate.sectionEndLine,
			&candidate.identity.start, &candidate.identity.end,
			&candidate.passageStartLine, &candidate.passageEndLine,
			&candidate.distance,
		); err != nil {
			return nil, 0, fail("INDEX_INVALID", "semantic vector result is malformed")
		}
		candidates = append(candidates, candidate)
	}
	return candidates, total, rows.Err()
}

func profileID(profile semanticProfile) string {
	id, _, _ := profile.identity()
	return id
}

func hydrateSemantic(ctx context.Context, p project, revision, prefix string, candidates []semanticCandidate) ([]searchMatch, error) {
	refs := make([]ftsCandidate, 0, len(candidates))
	wanted := make(map[semanticPassageIdentity]int, len(candidates))
	for i, candidate := range candidates {
		id := candidate.identity
		refs = append(refs, ftsCandidate{
			path: id.section.path, oid: id.section.oid,
			start: id.section.startByte, end: id.section.endByte,
			first: candidate.sectionStartLine, last: candidate.sectionEndLine,
		})
		wanted[semanticPassageIdentity{section: id.section, start: id.start, end: id.end}] = i
	}
	blobs, err := candidateBlobs(ctx, p, revision, prefix, refs)
	if err != nil {
		return nil, err
	}
	oids := make(map[string]string, len(blobs))
	for _, blob := range blobs {
		oids[blob.path] = blob.oid
	}
	for _, candidate := range candidates {
		if oid := oids[candidate.identity.section.path]; oid != candidate.identity.section.oid {
			return nil, fail("INDEX_INVALID", "semantic document differs from the managed snapshot")
		}
	}
	matches := make([]searchMatch, len(candidates))
	found := make([]bool, len(candidates))
	err = scanSearchBlobs(ctx, p, blobs, func(path, body string) error {
		oid := oids[path]
		if err := walkSemanticPassages(ctx, path, oid, body, func(passage semanticPassage) error {
			id := semanticPassageIdentity{
				section: semanticSectionIdentity{
					path: path, oid: oid,
					startByte: passage.sectionStartByte, endByte: passage.sectionEndByte,
				},
				start: passage.passageStartByte, end: passage.passageEndByte,
			}
			index, ok := wanted[id]
			if !ok {
				return nil
			}
			lineStart := strings.LastIndexByte(body[:passage.passageStartByte], '\n') + 1
			distance := candidates[index].distance
			matches[index] = searchMatch{
				Path: path, Line: passage.passageStartLine, Excerpt: passage.text,
				ExcerptStartByte: passage.passageStartByte - lineStart + 1,
				ExcerptTruncated: passage.passageStartByte != passage.sectionStartByte || passage.passageEndByte != passage.sectionEndByte,
				Section: &searchSection{
					StartLine: passage.sectionStartLine, EndLine: passage.sectionEndLine,
					ExcerptStartLine: passage.passageStartLine, ExcerptEndLine: passage.passageEndLine,
					Headings: passage.headings,
				},
				SemanticDistance: &distance,
				sectionIdentity: semanticSectionIdentity{
					path: path, oid: oid, startByte: passage.sectionStartByte, endByte: passage.sectionEndByte,
				},
				passageStartByte: passage.passageStartByte,
				passageEndByte:   passage.passageEndByte,
			}
			found[index] = true
			return nil
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, ok := range found {
		if !ok {
			return nil, fail("INDEX_INVALID", "semantic passage range does not match managed Markdown")
		}
	}
	return matches, nil
}

// Defer inference until the search snapshot and its profile have been validated.
type semanticQuery func(context.Context) ([]float32, error)

func (q semanticQuery) encode(ctx context.Context, profile semanticProfile) ([]byte, error) {
	vector, err := q(ctx)
	if err != nil {
		return nil, err
	}
	return encodeSemanticVector(profile, vector)
}

func searchSemantic(ctx context.Context, p project, prefix string, profile semanticProfile, query semanticQuery, limit int) (semanticSearchResponse, error) {
	// Model provisioning may outlast the local Git validation deadline.
	operationCtx := ctx
	ctx, cancel := context.WithTimeout(ctx, localGitTimeout)
	defer cancel()
	profileID, _, err := profile.identity()
	if err != nil {
		return semanticSearchResponse{}, err
	}
	prefix, err = safeListPrefix(prefix)
	if err != nil {
		return semanticSearchResponse{}, err
	}
	revision, err := headCommit(p)
	if err != nil {
		return semanticSearchResponse{}, err
	}
	db, err := openSearchIndex(p, false)
	if os.IsNotExist(err) {
		return semanticSearchResponse{}, fail("INDEX_MISSING", "run awl index --refresh before semantic search")
	}
	if err != nil {
		return semanticSearchResponse{}, err
	}
	defer db.Close()
	tx, err := db.BeginTx(operationCtx, nil)
	if err != nil {
		return semanticSearchResponse{}, err
	}
	defer tx.Rollback()
	if _, err := indexIdentity(ctx, tx); err != nil {
		return semanticSearchResponse{}, err
	}
	checkpoint, found, err := readSemanticCheckpoint(ctx, tx)
	if err != nil {
		return semanticSearchResponse{}, err
	}
	if !found {
		return semanticSearchResponse{}, fail("INDEX_MISSING", "run semantic refresh before semantic search")
	}
	if checkpoint.profileID != profileID {
		return semanticSearchResponse{}, fail("SEMANTIC_PROFILE_MISMATCH", "semantic index profile does not match the query profile")
	}
	if checkpoint.revision != revision {
		blobs, err := listDocumentBlobs(ctx, p, revision, "")
		if err != nil {
			return semanticSearchResponse{}, err
		}
		if documentFingerprint(blobs) != checkpoint.fingerprint {
			return semanticSearchResponse{}, fail("INDEX_STALE", "run semantic refresh before semantic search")
		}
	}
	queryBytes, err := query.encode(operationCtx, profile)
	if err != nil {
		return semanticSearchResponse{}, err
	}
	ctx, cancelSearch := context.WithTimeout(operationCtx, localGitTimeout)
	defer cancelSearch()
	candidates, total, err := semanticCandidateSections(ctx, tx, profile, queryBytes, prefix, limit)
	if err != nil {
		return semanticSearchResponse{}, err
	}
	matches, err := hydrateSemantic(ctx, p, revision, prefix, candidates)
	if err != nil {
		return semanticSearchResponse{}, err
	}
	return semanticSearchResponse{
		Status: "ok", Project: p.Slug, Revision: revision, Fingerprint: checkpoint.fingerprint,
		ProfileID: profileID, MatchingSections: total, Truncated: total > len(matches), Matches: matches,
	}, nil
}

// hybridSearch uses the current FTS5 candidates, exact cosine candidates and
// their shared Git section identity. Graph expansion stays downstream of
// fusion, and callers can pass the result to the existing context assembler.
func hybridSearch(ctx context.Context, p project, prefix string, queries []string, terms []*regexp.Regexp, profile semanticProfile, query semanticQuery, limit int, related bool) (searchResponse, error) {
	// Model provisioning may outlast the local Git validation deadline.
	operationCtx := ctx
	ctx, cancel := context.WithTimeout(ctx, localGitTimeout)
	defer cancel()
	if limit < 1 || limit > maxSearchResults {
		return searchResponse{}, fail("USAGE", "hybrid limit must be between 1 and 100")
	}
	if len(queries) == 0 || len(terms) == 0 {
		return searchResponse{}, fail("USAGE", "hybrid search requires lexical terms")
	}
	prefix, err := safeListPrefix(prefix)
	if err != nil {
		return searchResponse{}, err
	}
	profileID, _, err := profile.identity()
	if err != nil {
		return searchResponse{}, err
	}
	revision, err := headCommit(p)
	if err != nil {
		return searchResponse{}, err
	}
	db, err := openSearchIndex(p, false)
	if os.IsNotExist(err) {
		return searchResponse{}, fail("INDEX_MISSING", "run awl index --refresh before hybrid search")
	}
	if err != nil {
		return searchResponse{}, err
	}
	defer db.Close()
	tx, err := db.BeginTx(operationCtx, nil)
	if err != nil {
		return searchResponse{}, err
	}
	defer tx.Rollback()
	status, blobs, err := readIndexSnapshot(ctx, tx, p, revision)
	if err != nil {
		return searchResponse{}, err
	}
	switch status.Status {
	case "missing":
		return searchResponse{}, fail("INDEX_MISSING", "run awl index --refresh before hybrid search")
	case "stale":
		return searchResponse{}, fail("INDEX_STALE", "run awl index --refresh before hybrid search")
	}
	checkpoint, found, err := readSemanticCheckpoint(ctx, tx)
	if err != nil {
		return searchResponse{}, err
	}
	if !found {
		return searchResponse{}, fail("INDEX_MISSING", "run semantic refresh before hybrid search")
	}
	if checkpoint.profileID != profileID {
		return searchResponse{}, fail("SEMANTIC_PROFILE_MISMATCH", "semantic index profile does not match the query profile")
	}
	if checkpoint.revision != revision && checkpoint.fingerprint != status.Fingerprint {
		return searchResponse{}, fail("INDEX_STALE", "run semantic refresh before hybrid search")
	}
	if related && blobs == nil {
		blobs, err = listDocumentBlobs(ctx, p, revision, "")
		if err != nil {
			return searchResponse{}, err
		}
	}
	queryBytes, err := query.encode(operationCtx, profile)
	if err != nil {
		return searchResponse{}, err
	}
	ctx, cancelSearch := context.WithTimeout(operationCtx, localGitTimeout)
	defer cancelSearch()
	// Each arm can contribute distinct sections. Keep the candidate pool wider
	// than the final result page so truncation after fusion is observable.
	candidateLimit := min(maxSearchResults, limit*2)
	lexical, err := ftsResponse(ctx, tx, p, revision, prefix, blobs, queries, terms, candidateLimit)
	if err != nil {
		return searchResponse{}, err
	}
	candidates, semanticCount, err := semanticCandidateSections(ctx, tx, profile, queryBytes, prefix, candidateLimit)
	if err != nil {
		return searchResponse{}, err
	}
	semantic, err := hydrateSemantic(ctx, p, revision, prefix, candidates)
	if err != nil {
		return searchResponse{}, err
	}
	matches, fusionTruncated, err := reciprocalRankFusion(lexical.Matches, semantic, limit)
	if err != nil {
		return searchResponse{}, err
	}
	response := searchResponse{
		Status: "ok", Project: p.Slug, Revision: revision,
		Unit: "section", RankingMode: "reciprocal-rank-fusion",
		MatchingLinesUnavailable: true,
		Truncated:                lexical.Truncated || semanticCount > len(semantic) || fusionTruncated,
		Matches:                  matches,
	}
	if related {
		response.Related, err = indexedRelated(ctx, tx, p, blobs, prefix, matches, status)
		if err != nil {
			return searchResponse{}, err
		}
	}
	return response, nil
}

func reciprocalRankFusion(lexical, semantic []searchMatch, limit int) ([]searchMatch, bool, error) {
	if limit < 1 || limit > maxSearchResults {
		return nil, false, fail("USAGE", "hybrid limit must be between 1 and 100")
	}
	const rankConstant = 60.0
	bySection := make(map[semanticSectionIdentity]*semanticFusionCandidate, len(lexical)+len(semantic))
	add := func(candidates []searchMatch, semanticSource bool) error {
		seen := map[semanticSectionIdentity]bool{}
		for rank, match := range candidates {
			id := match.sectionIdentity
			if id.path == "" || id.oid == "" || id.endByte <= id.startByte {
				return fail("INTERNAL_ERROR", "rank fusion candidate has no stable source section identity")
			}
			if seen[id] {
				continue
			}
			seen[id] = true
			item := bySection[id]
			if item == nil {
				item = &semanticFusionCandidate{match: match}
				bySection[id] = item
			}
			item.score += 1 / (rankConstant + float64(rank+1))
			if semanticSource {
				if !item.semanticSeen {
					lexicalHit := item.match
					item.match = match
					if item.lexicalSeen {
						// BM25 is a section-level score; lexical anchors and term counts
						// describe the lexical excerpt and do not transfer to this span.
						item.match.BM25 = lexicalHit.BM25
					}
					item.semanticSeen = true
				}
			} else if !item.lexicalSeen {
				if item.semanticSeen {
					item.match.BM25 = match.BM25
					item.match.FTSAnchor = match.FTSAnchor
					item.match.MatchedTerms = match.MatchedTerms
				} else {
					item.match = match
				}
				item.lexicalSeen = true
			}
		}
		return nil
	}
	if err := add(lexical, false); err != nil {
		return nil, false, err
	}
	if err := add(semantic, true); err != nil {
		return nil, false, err
	}
	items := make([]semanticFusionCandidate, 0, len(bySection))
	for _, item := range bySection {
		items = append(items, *item)
	}
	sort.Slice(items, func(i, j int) bool {
		left, right := items[i], items[j]
		if left.score != right.score {
			return left.score > right.score
		}
		a, b := left.match.sectionIdentity, right.match.sectionIdentity
		if a.path != b.path {
			return a.path < b.path
		}
		if a.startByte != b.startByte {
			return a.startByte < b.startByte
		}
		if a.oid != b.oid {
			return a.oid < b.oid
		}
		return a.endByte < b.endByte
	})
	hits := make([]searchMatch, 0, min(limit, len(items)))
	for _, item := range items[:min(limit, len(items))] {
		hits = append(hits, item.match)
	}
	return hits, len(items) > limit, nil
}
