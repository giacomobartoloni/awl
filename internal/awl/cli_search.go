package awl

import (
	"context"
	"flag"
	"fmt"
)

func (c *cli) commandSearch(fs *flag.FlagSet, args []string) int {
	fs.BoolVar(&c.jsonOut, "json", false, "machine-readable response")
	var queries []string
	fs.Func("query", "literal query (repeatable; max 16, 256 UTF-8 bytes each; --fts5 uses ordered token phrases)", func(value string) error {
		if len(queries) >= maxSearchQueries {
			return fail("USAGE", "too many search query values")
		}
		queries = append(queries, value)
		return nil
	})
	directory := fs.String("directory", "", "project-relative directory")
	limit := fs.Int("limit", 20, "maximum returned matches")
	semantic := fs.Bool("semantic", false, "use the explicitly provisioned Granite semantic index with one query")
	hybrid := fs.Bool("hybrid", false, "combine lexical and semantic rankings with one query")
	modelDir := fs.String("model-dir", "", "path to the explicitly provisioned pinned Granite model")
	sections := fs.Bool("sections", false, "return heading-aware source passages")
	ranked := fs.Bool("ranked", false, "rank structural passages with multiple lexical signals")
	fullText := fs.Bool("full-text", false, "add corpus-aware literal frequency ranking")
	related := fs.Bool("related", false, "include explicit one-hop related documents")
	fts := fs.Bool("fts5", false, "search ordered token phrases using SQLite FTS5; repeated queries are ORed")
	contextBytes := fs.Int("context-bytes", 0, "compose evidence within a UTF-8 byte budget")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *fts && (*sections || *ranked || *fullText) || *limit < 1 || *limit > maxSearchResults || *contextBytes != 0 && (*contextBytes < minContextBytes || *contextBytes > maxContextBytes) {
		return c.emitError(fail("USAGE", "search requires 1-16 --query values of at most 256 UTF-8 bytes each; semantic and hybrid require exactly one query and --model-dir; --limit is 1-100; --context-bytes is 256-65536"))
	}
	semanticMode := *semantic || *hybrid
	if *semantic && *hybrid || semanticMode && (len(queries) != 1 || *modelDir == "" || *fts || *sections || *ranked || *fullText) || *semantic && *related || !semanticMode && *modelDir != "" {
		return c.emitError(fail("USAGE", "semantic and hybrid search require one --query and --model-dir; --related is supported with --hybrid"))
	}
	terms, err := compileSearchTerms(queries)
	if err != nil {
		return c.emitError(err)
	}
	prefix, err := safeListPrefix(*directory)
	if err != nil {
		return c.emitError(err)
	}
	p, err := resolve(c.explicit)
	if err != nil {
		return c.emitError(err)
	}
	var response searchResponse
	if semanticMode {
		ctx, cancel := semanticOperationContext(localGitTimeout)
		defer cancel()
		profile := pinnedGraniteProfile()
		query := func(ctx context.Context) ([]float32, error) {
			model, err := openGraniteSemanticModel(ctx, *modelDir)
			if err != nil {
				return nil, err
			}
			defer func() {
				if err := model.close(); err != nil {
					fmt.Fprintf(c.stderr, "close Granite model: %v\n", err)
				}
			}()
			embeddings, err := model.embed(ctx, queries)
			if err != nil {
				return nil, searchScanError(ctx, err)
			}
			return embeddings[0], nil
		}
		if *hybrid {
			response, err = hybridSearch(ctx, p, prefix, queries, terms, profile, query, *limit, *related)
		} else {
			var semanticResponse semanticSearchResponse
			semanticResponse, err = searchSemantic(ctx, p, prefix, profile, query, *limit)
			response = semanticResponse.searchResponse()
		}
	} else if *fts {
		response, err = persistentFTSSearch(p, prefix, queries, terms, *limit, *related)
	} else if *ranked || *fullText || *related || *contextBytes > 0 {
		response, err = rankedSearch(p, prefix, terms, *limit, *fullText, *related)
	} else {
		response, err = searchDocuments(p, prefix, terms, *limit, *sections)
	}
	if err != nil {
		return c.emitError(err)
	}
	if *contextBytes > 0 {
		assembled := assembleSearchContext(response, *contextBytes)
		if c.jsonOut {
			return c.encode(assembled)
		}
		if _, err := fmt.Fprintf(c.stdout, "project: %q\nrevision: %s\nranking: %s\ncontext_bytes: %d/%d included=%d omitted=%d unanchored=%d duplicates=%d search_truncated=%t related_truncated=%t unresolved=%d\n%s", assembled.Project, assembled.Revision, assembled.RankingMode, assembled.ContextBytes, assembled.ContextBudget, assembled.Included, assembled.Omitted, assembled.Unanchored, assembled.Duplicates, assembled.SearchTruncated, assembled.RelatedTruncated, assembled.UnresolvedLinks, assembled.Context); err != nil {
			return 4
		}
		return 0
	}
	if c.jsonOut {
		return c.encode(response)
	}
	lineCount := fmt.Sprint(response.MatchingLines)
	if response.MatchingLinesUnavailable {
		lineCount = "unavailable"
	}
	if _, err := fmt.Fprintf(c.stdout, "project: %q\nrevision: %s\nmatching_lines: %s\ntruncated: %t\n", response.Project, response.Revision, lineCount, response.Truncated); err != nil {
		return 4
	}
	if response.MatchingSections != nil {
		if _, err := fmt.Fprintf(c.stdout, "unit: section\nmatching_sections: %d\n", *response.MatchingSections); err != nil {
			return 4
		}
	}
	if response.RankingMode != "" {
		if _, err := fmt.Fprintf(c.stdout, "ranking: %s\n", response.RankingMode); err != nil {
			return 4
		}
	}
	for _, hit := range response.Matches {
		if hit.SemanticDistance != nil {
			if _, err := fmt.Fprintf(c.stdout, "semantic_distance: %.9g\n", *hit.SemanticDistance); err != nil {
				return 4
			}
		}
		if hit.BM25 != nil {
			if _, err := fmt.Fprintf(c.stdout, "bm25: %.9g anchor=%s\n", *hit.BM25, hit.FTSAnchor); err != nil {
				return 4
			}
		}
		if hit.Ranking != nil {
			if _, err := fmt.Fprintf(c.stdout, "signals: whole=%d heading=%d path=%d corpus=%.6f\n", hit.Ranking.WholeTerms, hit.Ranking.HeadingTerms, hit.Ranking.PathTerms, hit.Ranking.CorpusScore); err != nil {
				return 4
			}
		}
		if hit.Section != nil {
			if _, err := fmt.Fprintf(c.stdout, "section: %d-%d excerpt: %d-%d\n", hit.Section.StartLine, hit.Section.EndLine, hit.Section.ExcerptStartLine, hit.Section.ExcerptEndLine); err != nil {
				return 4
			}
			for _, heading := range hit.Section.Headings {
				if _, err := fmt.Fprintf(c.stdout, "  heading: %d level=%d truncated=%t %q\n", heading.Line, heading.Level, heading.Truncated, heading.Title); err != nil {
					return 4
				}
			}
		}
		if _, err := fmt.Fprintf(c.stdout, "%q:%d (terms=%d, excerpt_start_byte=%d, excerpt_truncated=%t) %q\n", hit.Path, hit.Line, hit.MatchedTerms, hit.ExcerptStartByte, hit.ExcerptTruncated, hit.Excerpt); err != nil {
			return 4
		}
	}
	if response.Related != nil {
		if _, err := fmt.Fprintf(c.stdout, "related: %d truncated=%t unresolved=%d\n", len(response.Related.Items), response.Related.Truncated, response.Related.Unresolved); err != nil {
			return 4
		}
		for _, item := range response.Related.Items {
			if _, err := fmt.Fprintf(c.stdout, "related %s %q:%d-%d via %q:%d:%d -> %q %q\n", item.Direction, item.Path, item.StartLine, item.EndLine, item.LinkSource, item.LinkLine, item.LinkStartByte, item.LinkTarget, item.Excerpt); err != nil {
				return 4
			}
		}
	}
	return 0
}
