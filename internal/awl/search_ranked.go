package awl

import (
	"context"
	"regexp"
	"sort"
	"unicode"
	"unicode/utf8"
)

const maxRankedPerDocument = 3

type searchSignals struct {
	WholeTerms   int     `json:"whole_terms"`
	HeadingTerms int     `json:"heading_terms"`
	PathTerms    int     `json:"path_terms"`
	CorpusScore  float64 `json:"corpus_score,omitempty"`
}

// ranked search uses the same source spans and literal eligibility as section
// mode. Signals only reorder actual matching candidates.
func rankedSearch(p project, prefix string, terms []*regexp.Regexp, limit int, fullText, related bool) (searchResponse, error) {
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
	r := newSearchRanking(len(terms), limit)
	var candidates []searchMatch
	corpus := newLiteralCorpus(len(terms))
	var graph *searchGraph
	if related {
		graph = newSearchGraph(blobs)
	}
	err = scanSearchBlobs(ctx, p, blobs, func(path, body string) error {
		if fullText {
			if err := corpus.add(ctx, path, body, terms); err != nil {
				return err
			}
		}
		md, err := parseSearchMarkdown(ctx, body)
		if err != nil {
			return err
		}
		if graph != nil {
			if err := graph.addMarkdown(ctx, path, body, md); err != nil {
				return err
			}
		}
		var best []searchMatch
		r.acceptSection = func(hit searchMatch, anchor string) {
			hit.Ranking = rankSignals(hit, anchor, terms)
			best = append(best, hit)
			sort.Slice(best, func(i, j int) bool { return betterSearchMatch(best[i], best[j]) })
			if len(best) > maxRankedPerDocument {
				best[len(best)-1] = searchMatch{}
				best = best[:maxRankedPerDocument]
			}
		}
		if err := r.addMarkdownSections(ctx, path, body, terms, md); err != nil {
			return err
		}
		candidates = append(candidates, best...)
		return nil
	})
	if err != nil {
		return searchResponse{}, err
	}
	mode := "multi-signal"
	if fullText {
		mode = "full-text"
		for i := range candidates {
			candidates[i].Ranking.CorpusScore = corpus.score(candidates[i].Path)
		}
	}
	hits := diverseMatches(candidates, limit)
	response := searchResponse{
		Status: "ok", Project: p.Slug, Revision: revision,
		Unit: "section", RankingMode: mode,
		MatchingLines: r.sectionMatchingLines, MatchingSections: &r.count,
		Truncated: r.count > len(hits), Matches: hits,
	}
	if graph != nil {
		response.Related, err = graph.expand(ctx, p, hits)
		if err != nil {
			return searchResponse{}, err
		}
	}
	return response, nil
}

func rankSignals(hit searchMatch, anchor string, terms []*regexp.Regexp) *searchSignals {
	s := &searchSignals{}
	for _, term := range terms {
		if wholeLiteral(anchor, term) {
			s.WholeTerms++
		}
		if term.MatchString(hit.Path) {
			s.PathTerms++
		}
		for _, heading := range hit.Section.Headings {
			if term.MatchString(heading.Title) {
				s.HeadingTerms++
				break
			}
		}
	}
	return s
}

// A whole literal has no adjacent Unicode letter, digit or underscore.
// Inspect bounded non-overlapping occurrences to avoid penalizing a line
// that contains both an identifier substring and a later whole literal.
func wholeLiteral(text string, term *regexp.Regexp) bool {
	const maxChecks = 256
	offset := 0
	for checks := 0; checks < maxChecks; checks++ {
		loc := term.FindStringIndex(text[offset:])
		if loc == nil {
			return false
		}
		start, end := offset+loc[0], offset+loc[1]
		left, _ := utf8.DecodeLastRuneInString(text[:start])
		right, _ := utf8.DecodeRuneInString(text[end:])
		if !identifierRune(left) && !identifierRune(right) {
			return true
		}
		offset = end
	}
	return false
}

func identifierRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_'
}

func betterSearchMatch(a, b searchMatch) bool {
	if a.MatchedTerms != b.MatchedTerms {
		return a.MatchedTerms > b.MatchedTerms
	}
	if a.Ranking.WholeTerms != b.Ranking.WholeTerms {
		return a.Ranking.WholeTerms > b.Ranking.WholeTerms
	}
	if a.Ranking.CorpusScore != b.Ranking.CorpusScore {
		return a.Ranking.CorpusScore > b.Ranking.CorpusScore
	}
	if a.Ranking.HeadingTerms != b.Ranking.HeadingTerms {
		return a.Ranking.HeadingTerms > b.Ranking.HeadingTerms
	}
	if a.Ranking.PathTerms != b.Ranking.PathTerms {
		return a.Ranking.PathTerms > b.Ranking.PathTerms
	}
	if a.Path != b.Path {
		return a.Path < b.Path
	}
	return a.Line < b.Line
}

// Round-robin by document within each distinct-term coverage tier. A weaker
// tier never displaces a stronger one merely to increase document diversity.
func diverseMatches(candidates []searchMatch, limit int) []searchMatch {
	sort.Slice(candidates, func(i, j int) bool { return betterSearchMatch(candidates[i], candidates[j]) })
	hits := make([]searchMatch, 0, min(limit, len(candidates)))
	for len(candidates) > 0 && len(hits) < limit {
		tier := candidates[0].MatchedTerms
		end := 0
		for end < len(candidates) && candidates[end].MatchedTerms == tier {
			end++
		}
		pending := candidates[:end]
		for len(pending) > 0 && len(hits) < limit {
			seen := map[string]bool{}
			remaining := pending[:0]
			for _, hit := range pending {
				if seen[hit.Path] {
					remaining = append(remaining, hit)
					continue
				}
				seen[hit.Path] = true
				hits = append(hits, hit)
				if len(hits) == limit {
					return hits
				}
			}
			pending = remaining
		}
		candidates = candidates[end:]
	}
	return hits
}
