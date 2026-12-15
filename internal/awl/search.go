package awl

import (
	"context"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	maxSearchQueries   = 16
	maxSearchTermBytes = 256
	maxSearchResults   = 100
	maxSearchDocuments = 4096
	maxSearchBytes     = 128 << 20
	maxExcerptBytes    = 1024
)

type searchMatch struct {
	Path             string         `json:"path"`
	Line             int            `json:"line"`
	MatchedTerms     int            `json:"matched_terms"`
	Excerpt          string         `json:"excerpt"`
	ExcerptStartByte int            `json:"excerpt_start_byte"`
	ExcerptTruncated bool           `json:"excerpt_truncated"`
	Section          *searchSection `json:"section,omitempty"`
	Ranking          *searchSignals `json:"ranking,omitempty"`
	BM25             *float64       `json:"bm25,omitempty"`
	FTSAnchor        string         `json:"fts_anchor,omitempty"`
	SemanticDistance *float64       `json:"semantic_distance,omitempty"`
	sectionIdentity  semanticSectionIdentity
	passageStartByte int
	passageEndByte   int
}

type searchResponse struct {
	Status                   string         `json:"status"`
	Project                  string         `json:"project"`
	Revision                 string         `json:"revision"`
	MatchingLines            int            `json:"matching_lines"`
	Truncated                bool           `json:"truncated"`
	Matches                  []searchMatch  `json:"matches"`
	Unit                     string         `json:"unit,omitempty"`
	MatchingSections         *int           `json:"matching_sections,omitempty"`
	RankingMode              string         `json:"ranking_mode,omitempty"`
	Related                  *searchRelated `json:"related,omitempty"`
	MatchingLinesUnavailable bool           `json:"matching_lines_unavailable,omitempty"`
}

// compileSearchTerms uses Unicode simple case folding, not a user-supplied
// regular expression language. Equivalent terms count only once.
func compileSearchTerms(queries []string) ([]*regexp.Regexp, error) {
	if len(queries) == 0 || len(queries) > maxSearchQueries {
		return nil, fail("USAGE", "search requires 1-16 query values")
	}
	terms := make([]*regexp.Regexp, 0, len(queries))
	unique := make([]string, 0, len(queries))
	for _, query := range queries {
		if !utf8.ValidString(query) || len(query) > maxSearchTermBytes || strings.TrimSpace(query) == "" || strings.ContainsAny(query, "\r\n\x00") {
			return nil, fail("INVALID_QUERY", "search terms must be nonblank UTF-8 literals of at most 256 bytes without line breaks or NUL")
		}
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
		term, err := regexp.Compile("(?i:" + regexp.QuoteMeta(query) + ")")
		if err != nil {
			return nil, err
		}
		unique = append(unique, query)
		terms = append(terms, term)
	}
	return terms, nil
}

// searchDocuments deliberately scans the pinned Git snapshot rather than
// maintaining a second data store. No source worktree or remote is searched.
func searchDocuments(p project, prefix string, terms []*regexp.Regexp, limit int, sections bool) (searchResponse, error) {
	revision, err := headCommit(p)
	if err != nil {
		return searchResponse{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), localGitTimeout)
	defer cancel()
	blobs, err := listDocumentBlobs(ctx, p, revision, prefix)
	if err != nil {
		return searchResponse{}, searchScanError(ctx, err)
	}
	ranked := newSearchRanking(len(terms), limit)
	err = scanSearchBlobs(ctx, p, blobs, func(path, body string) error {
		if sections {
			return ranked.addSections(ctx, path, body, terms)
		}
		return ranked.addDocument(ctx, path, body, terms)
	})
	if err != nil {
		return searchResponse{}, err
	}
	if err := ctx.Err(); err != nil {
		return searchResponse{}, fail("SEARCH_LIMIT", "search deadline exceeded; narrow --directory")
	}
	matches := ranked.matches()
	response := searchResponse{
		Status:        "ok",
		Project:       p.Slug,
		Revision:      revision,
		MatchingLines: ranked.count,
		Truncated:     ranked.count > len(matches),
		Matches:       matches,
	}
	if sections {
		response.Unit = "section"
		response.MatchingSections = &ranked.count
		response.MatchingLines = ranked.sectionMatchingLines
	}
	return response, nil
}

// scanSearchBlobs is the common bounded, read-only snapshot scan.
func scanSearchBlobs(ctx context.Context, p project, blobs []documentBlob, visit func(path, body string) error) error {
	if len(blobs) > maxSearchDocuments {
		return fail("SEARCH_LIMIT", "too many documents; narrow --directory")
	}
	totalBytes := 0
	for _, blob := range blobs {
		if !utf8.ValidString(blob.path) {
			return fail("INVALID_CONTENT", "document path is not valid UTF-8")
		}
		raw, err := gitContext(ctx, p.GitDir, localInspectionEnv(), nil, "cat-file", "blob", blob.oid)
		if err != nil {
			return searchScanError(ctx, err)
		}
		totalBytes += len(raw)
		if totalBytes > maxSearchBytes {
			return fail("SEARCH_LIMIT", "search byte budget exceeded; narrow --directory")
		}
		if !utf8.Valid(raw) {
			return fail("INVALID_CONTENT", "document is not valid UTF-8")
		}
		if err := visit(blob.path, string(raw)); err != nil {
			return err
		}
	}
	return searchScanError(ctx, ctx.Err())
}

// A cancelled or expired operation is a bounded search failure even when Git
// was the operation interrupted. Preserve other diagnostics from the Git runner.
func searchScanError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fail("SEARCH_LIMIT", "search deadline exceeded; narrow --directory")
	}
	return err
}

// Each score is an integer in [1, number of terms]. Retain at most limit
// hits per score. Input documents arrive in path order, and lines in physical
// order, so ties need no sorting and memory does not grow with hit count.
type searchRanking struct {
	buckets              [][]searchMatch
	limit                int
	count                int
	sectionMatchingLines int
	acceptSection        func(searchMatch, string)
}

func newSearchRanking(termCount, limit int) *searchRanking {
	return &searchRanking{buckets: make([][]searchMatch, termCount+1), limit: limit}
}

func (r *searchRanking) addDocument(ctx context.Context, path, body string, terms []*regexp.Regexp) error {
	for line := 1; body != ""; line++ {
		if ctx.Err() != nil {
			return fail("SEARCH_LIMIT", "search deadline exceeded; narrow --directory")
		}
		text, rest, newline := strings.Cut(body, "\n")
		body = rest
		if newline {
			text = strings.TrimSuffix(text, "\r")
		}
		score, first := scoreSearchLine(text, terms)
		if score == 0 {
			continue
		}
		r.count++
		if len(r.buckets[score]) == r.limit {
			continue
		}
		excerpt, start := searchExcerpt(text, first)
		r.buckets[score] = append(r.buckets[score], searchMatch{
			Path:             path,
			Line:             line,
			MatchedTerms:     score,
			Excerpt:          excerpt,
			ExcerptStartByte: start + 1,
			ExcerptTruncated: len(excerpt) != len(text),
		})
	}
	return nil
}

func scoreSearchLine(text string, terms []*regexp.Regexp) (score, first int) {
	first = len(text)
	for _, term := range terms {
		if loc := term.FindStringIndex(text); loc != nil {
			score++
			first = min(first, loc[0])
		}
	}
	return score, first
}

func (r *searchRanking) matches() []searchMatch {
	hits := make([]searchMatch, 0, min(r.limit, r.count))
	for score := len(r.buckets) - 1; score > 0 && len(hits) < r.limit; score-- {
		bucket := r.buckets[score]
		hits = append(hits, bucket[:min(len(bucket), r.limit-len(hits))]...)
	}
	return hits
}

// Return a verbatim UTF-8 substring including the earliest matching term.
// The byte coordinate is relative to the original physical line.
func searchExcerpt(text string, first int) (string, int) {
	if len(text) <= maxExcerptBytes {
		return strings.Clone(text), 0
	}
	start := max(0, first-128)
	for !utf8.RuneStart(text[start]) {
		start--
	}
	end := min(start+maxExcerptBytes, len(text))
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	return strings.Clone(text[start:end]), start
}
