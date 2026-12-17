package awl

import (
	"context"
	"database/sql"
	"os"
	"regexp"
	"strings"

	_ "modernc.org/sqlite"
)

const ftsSchema = `
CREATE VIRTUAL TABLE sections_fts USING fts5(
	heading, path, body,
	blob_oid UNINDEXED, start_byte UNINDEXED, end_byte UNINDEXED,
	start_line UNINDEXED, end_line UNINDEXED,
	tokenize = "unicode61 remove_diacritics 0 tokenchars '-_'"
);
`

type ftsCandidate struct {
	path, oid   string
	start, end  int
	first, last int
	score       float64
}

// The CLI's terms are not FTS syntax. Bind a constructed expression of quoted
// phrases rather than exposing operators, wildcard expansion, or SQL.
func ftsExpression(queries []string) string {
	phrases := make([]string, 0, len(queries))
	var unique []string
	for _, query := range queries {
		duplicate := false
		for _, prior := range unique {
			if strings.EqualFold(prior, query) {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		unique = append(unique, query)
		phrases = append(phrases, "\""+strings.ReplaceAll(query, "\"", "\"\"")+"\"")
	}
	return strings.Join(phrases, " OR ")
}

func openSearchDatabase(dsn string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func populateFTS(ctx context.Context, tx *sql.Tx, p project, blobs []documentBlob, graph *searchGraph) (int, error) {
	oids := make(map[string]string, len(blobs))
	for _, blob := range blobs {
		oids[blob.path] = blob.oid
	}
	insert, err := tx.PrepareContext(ctx, "INSERT INTO sections_fts(heading,path,body,blob_oid,start_byte,end_byte,start_line,end_line) VALUES(?,?,?,?,?,?,?,?)")
	if err != nil {
		return 0, err
	}
	defer insert.Close()
	linkInsert, err := tx.PrepareContext(ctx, "INSERT INTO links(source_path,source_line,source_byte,target_path) VALUES(?,?,?,?)")
	if err != nil {
		return 0, err
	}
	defer linkInsert.Close()
	count := 0
	err = scanIndexBlobs(ctx, "Indexing documents", p, blobs, func(path, body string) error {
		md, err := parseSearchMarkdown(ctx, body)
		if err != nil {
			return err
		}
		if err := graph.walkMarkdownEdges(ctx, path, body, md, false, func(edge searchEdge) error {
			_, err := linkInsert.ExecContext(ctx, edge.from, edge.line, edge.startByte, edge.to)
			return err
		}); err != nil {
			return err
		}
		return walkMarkdownSections(ctx, body, md, func(start, end, first, last int, headings []searchHeading) error {
			var titles []string
			for _, heading := range headings {
				titles = append(titles, heading.Title)
			}
			_, err := insert.ExecContext(ctx, strings.Join(titles, "\n"), path, body[start:end], oids[path], start, end, first, last)
			count++
			return err
		})
	})
	return count, err
}

func queryFTS(ctx context.Context, tx *sql.Tx, expression, prefix string, limit int) ([]ftsCandidate, int, error) {
	if prefix != "" {
		prefix += "/"
	}
	const filter = " FROM sections_fts WHERE sections_fts MATCH ? AND substr(path,1,length(?)) = ?"
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT count(*)"+filter, expression, prefix, prefix).Scan(&count); err != nil {
		return nil, 0, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT path,blob_oid,start_byte,end_byte,start_line,end_line,bm25(sections_fts)"+filter+" ORDER BY 7,path,start_byte,rowid LIMIT ?", expression, prefix, prefix, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	candidates := make([]ftsCandidate, 0, min(count, limit))
	for rows.Next() {
		var hit ftsCandidate
		if err := rows.Scan(&hit.path, &hit.oid, &hit.start, &hit.end, &hit.first, &hit.last, &hit.score); err != nil {
			return nil, 0, err
		}
		candidates = append(candidates, hit)
	}
	return candidates, count, rows.Err()
}

// Select using FTS5, but obtain evidence only from the pinned Git blobs.
// Recompute the section spans of selected documents; never trust cache text,
// heading metadata, blob IDs or arbitrary paths as authoritative evidence.
func hydrateFTS(ctx context.Context, p project, blobs []documentBlob, candidates []ftsCandidate, terms []*regexp.Regexp) ([]searchMatch, error) {
	byPath := map[string][]int{}
	for i, hit := range candidates {
		byPath[hit.path] = append(byPath[hit.path], i)
	}
	selected := make([]documentBlob, 0, len(byPath))
	for _, blob := range blobs {
		if indices, ok := byPath[blob.path]; ok {
			for _, i := range indices {
				if candidates[i].oid != blob.oid {
					return nil, fail("INDEX_INVALID", "indexed blob differs from managed snapshot")
				}
			}
			selected = append(selected, blob)
		}
	}
	if len(selected) != len(byPath) {
		return nil, fail("INDEX_INVALID", "indexed document is outside the managed snapshot")
	}
	hits := make([]searchMatch, len(candidates))
	err := scanSearchBlobs(ctx, p, selected, func(path, body string) error {
		md, err := parseSearchMarkdown(ctx, body)
		if err != nil {
			return err
		}
		return walkMarkdownSections(ctx, body, md, func(start, end, first, last int, headings []searchHeading) error {
			for _, i := range byPath[path] {
				candidate := candidates[i]
				if candidate.start == start && candidate.end == end && candidate.first == first && candidate.last == last {
					hit := ftsPassage(path, body[start:end], first, last, headings, terms)
					score := candidate.score
					hit.BM25 = &score
					hit.sectionIdentity = semanticSectionIdentity{
						path: path, oid: candidate.oid, startByte: candidate.start, endByte: candidate.end,
					}
					hits[i] = hit
				}
			}
			return ctx.Err()
		})
	})
	if err != nil {
		return nil, err
	}
	for _, hit := range hits {
		if hit.Path == "" {
			return nil, fail("INDEX_INVALID", "indexed source range does not match managed Markdown")
		}
	}
	return hits, nil
}

// FTS token phrases need not be literal substrings. Use an actual literal
// anchor where available; otherwise return a clearly labeled section preview.
func ftsPassage(path, body string, first, last int, headings []searchHeading, terms []*regexp.Regexp) searchMatch {
	_, anchorEnd := physicalLine(body, 0)
	anchorStart, anchorLine, anchorByte, best := 0, first, 0, 0
	for pos, line := 0, first; pos < len(body); line++ {
		text, next := physicalLine(body, pos)
		score, offset := scoreSearchLine(text, terms)
		if score > best {
			anchorStart, anchorEnd, anchorLine, anchorByte, best = pos, next, line, offset, score
		}
		pos = next
	}
	kind := "section-preview"
	if best > 0 {
		kind = "literal-anchor"
	}
	excerpt, startLine, endLine, byteStart := sectionExcerpt(body, anchorStart, anchorEnd, anchorLine, anchorByte)
	return searchMatch{
		Path: path, Line: anchorLine, MatchedTerms: best, FTSAnchor: kind,
		Excerpt: excerpt, ExcerptStartByte: byteStart, ExcerptTruncated: len(excerpt) != len(body),
		Section: &searchSection{StartLine: first, EndLine: last, ExcerptStartLine: startLine, ExcerptEndLine: endLine, Headings: append([]searchHeading{}, headings...)},
	}
}

func persistentFTSSearch(p project, prefix string, queries []string, terms []*regexp.Regexp, limit int, related bool) (searchResponse, error) {
	ctx, cancel := context.WithTimeout(context.Background(), localGitTimeout)
	defer cancel()
	revision, err := headCommit(p)
	if err != nil {
		return searchResponse{}, err
	}
	db, err := openSearchIndex(p, false)
	if os.IsNotExist(err) {
		return searchResponse{}, fail("INDEX_MISSING", "run awl index --refresh before FTS5 search")
	}
	if err != nil {
		return searchResponse{}, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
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
		return searchResponse{}, fail("INDEX_MISSING", "run awl index --refresh before FTS5 search")
	case "stale":
		return searchResponse{}, fail("INDEX_STALE", "run awl index --refresh before FTS5 search")
	}
	// Link resolution still needs the full project identity set. Ordinary
	// indexed queries only need the retained candidate paths.
	if blobs == nil && related {
		blobs, err = listDocumentBlobs(ctx, p, revision, "")
		if err != nil {
			return searchResponse{}, err
		}
	}
	response, err := ftsResponse(ctx, tx, p, status.Revision, prefix, blobs, queries, terms, limit)
	if err != nil {
		return searchResponse{}, err
	}
	if related {
		response.Related, err = indexedRelated(ctx, tx, p, blobs, prefix, response.Matches, status)
		if err != nil {
			return searchResponse{}, err
		}
	}
	return response, nil
}

func ftsResponse(ctx context.Context, tx *sql.Tx, p project, revision, prefix string, blobs []documentBlob, queries []string, terms []*regexp.Regexp, limit int) (searchResponse, error) {
	candidates, count, err := queryFTS(ctx, tx, ftsExpression(queries), prefix, limit)
	if err != nil {
		return searchResponse{}, err
	}
	if blobs == nil {
		blobs, err = candidateBlobs(ctx, p, revision, prefix, candidates)
		if err != nil {
			return searchResponse{}, err
		}
	}
	scoped := make([]documentBlob, 0, len(blobs))
	for _, blob := range blobs {
		if prefix == "" || strings.HasPrefix(blob.path, prefix+"/") {
			scoped = append(scoped, blob)
		}
	}
	hits, err := hydrateFTS(ctx, p, scoped, candidates, terms)
	if err != nil {
		return searchResponse{}, err
	}
	return searchResponse{
		Status: "ok", Project: p.Slug, Revision: revision, Unit: "section",
		RankingMode: "sqlite-fts5", MatchingSections: &count, MatchingLinesUnavailable: true,
		Truncated: count > len(hits), Matches: hits,
	}, nil
}

// Pathspecs are literal, never expressions supplied by an index row. Keep
// argv modest on Windows; unusually long path lists use the existing full
// enumeration instead. In both paths hydrateFTS verifies the exact OIDs.
func candidateBlobs(ctx context.Context, p project, revision, prefix string, candidates []ftsCandidate) ([]documentBlob, error) {
	paths := make([]string, 0, len(candidates))
	seen := map[string]bool{}
	pathBytes := 0
	for _, hit := range candidates {
		if _, err := safePath(hit.path); err != nil || prefix != "" && !strings.HasPrefix(hit.path, prefix+"/") {
			return nil, fail("INDEX_INVALID", "indexed document is outside the managed scope")
		}
		if !seen[hit.path] {
			seen[hit.path] = true
			paths = append(paths, hit.path)
			pathBytes += len(hit.path) + 1
		}
	}
	if len(paths) == 0 {
		return []documentBlob{}, nil
	}
	if pathBytes > 8192 {
		return listDocumentBlobs(ctx, p, revision, prefix)
	}
	return listDocumentBlobs(ctx, p, revision, prefix, paths...)
}
