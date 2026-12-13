package awl

import (
	"flag"
	"fmt"
)

func (c *cli) commandSearch(fs *flag.FlagSet, args []string) int {
	fs.BoolVar(&c.jsonOut, "json", false, "machine-readable response")
	var queries []string
	fs.Func("query", "literal search term (repeatable)", func(value string) error {
		if len(queries) >= maxSearchQueries {
			return fail("USAGE", "too many search terms")
		}
		queries = append(queries, value)
		return nil
	})
	directory := fs.String("directory", "", "project-relative directory")
	limit := fs.Int("limit", 20, "maximum returned matches")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *limit < 1 || *limit > maxSearchResults {
		return c.emitError(fail("USAGE", "search requires --query TEXT, optional repeated --query, --directory, --limit 1-100 and --json"))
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
	response, err := searchDocuments(p, prefix, terms, *limit)
	if err != nil {
		return c.emitError(err)
	}
	if c.jsonOut {
		return c.encode(response)
	}
	if _, err := fmt.Fprintf(c.stdout, "project: %q\nrevision: %s\nmatching_lines: %d\ntruncated: %t\n", response.Project, response.Revision, response.MatchingLines, response.Truncated); err != nil {
		return 4
	}
	for _, hit := range response.Matches {
		if _, err := fmt.Fprintf(c.stdout, "%q:%d (terms=%d, excerpt_start_byte=%d, excerpt_truncated=%t) %q\n", hit.Path, hit.Line, hit.MatchedTerms, hit.ExcerptStartByte, hit.ExcerptTruncated, hit.Excerpt); err != nil {
			return 4
		}
	}
	return 0
}
