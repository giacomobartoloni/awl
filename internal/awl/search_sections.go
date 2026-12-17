package awl

import (
	"context"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark/v2/ast"
)

const maxHeadingBytes = 128

type searchHeading struct {
	Line      int    `json:"line"`
	Level     int    `json:"level"`
	Title     string `json:"title"`
	Truncated bool   `json:"truncated"`
}

type searchSection struct {
	StartLine        int             `json:"start_line"`
	EndLine          int             `json:"end_line"`
	ExcerptStartLine int             `json:"excerpt_start_line"`
	ExcerptEndLine   int             `json:"excerpt_end_line"`
	Headings         []searchHeading `json:"headings"`
}

// Partition at document-level Goldmark headings. Nested headings do not
// become section boundaries. Retain original source bytes and line ranges.
func (r *searchRanking) addSections(ctx context.Context, path, body string, terms []*regexp.Regexp) error {
	md, err := parseSearchMarkdown(ctx, body)
	if err != nil {
		return err
	}
	return r.addMarkdownSections(ctx, path, body, terms, md)
}

func (r *searchRanking) addMarkdownSections(ctx context.Context, path, body string, terms []*regexp.Regexp, md searchMarkdown) error {
	return walkMarkdownSections(ctx, body, md, func(start, end, startLine, endLine int, headings []searchHeading) error {
		return r.addSection(ctx, path, body[start:end], startLine, endLine, headings, terms)
	})
}

// Walk the same original, non-overlapping ranges for both retrieval engines.
// The callback consumes heading ancestry before the next section mutates it.
func walkMarkdownSections(ctx context.Context, body string, md searchMarkdown, visit func(start, end, startLine, endLine int, headings []searchHeading) error) error {
	start, startLine := 0, 1
	positions := searchSourcePosition{body: body}
	var headings []searchHeading
	for node := md.root.FirstChild(); node != nil; node = node.NextSibling() {
		if err := ctx.Err(); err != nil {
			return searchScanError(ctx, err)
		}
		heading, ok := node.(*ast.Heading)
		if !ok {
			continue
		}
		if heading.Pos() < 0 || heading.Pos() >= len(md.source) {
			return fail("INTERNAL_ERROR", "Markdown heading has no valid source position")
		}
		pos, line := positions.at(md.offset + heading.Pos())
		if pos > start {
			if err := visit(start, pos, startLine, line-1, headings); err != nil {
				return err
			}
		}
		for len(headings) > 0 && headings[len(headings)-1].Level >= heading.Level {
			headings = headings[:len(headings)-1]
		}
		title := md.headingTitle(heading)
		short := title
		if len(short) > maxHeadingBytes {
			end := maxHeadingBytes
			for !utf8.RuneStart(short[end]) {
				end--
			}
			short = short[:end]
		}
		headings = append(headings, searchHeading{Line: line, Level: heading.Level, Title: strings.Clone(short), Truncated: len(short) != len(title)})
		start, startLine = pos, line
	}
	if start < len(body) {
		return visit(start, len(body), startLine, startLine+physicalLineCount(body[start:])-1, headings)
	}
	return nil
}

func physicalLine(body string, pos int) (string, int) {
	text, _, newline := strings.Cut(body[pos:], "\n")
	next := pos + len(text)
	if newline {
		next++
		text = strings.TrimSuffix(text, "\r")
	}
	return text, next
}

func physicalLineCount(text string) int {
	n := strings.Count(text, "\n")
	if text != "" && !strings.HasSuffix(text, "\n") {
		n++
	}
	return n
}

// A closed leading --- block is treated as frontmatter without interpreting
// YAML. An unclosed marker is ordinary text, not an instruction to hide data.
func searchFrontmatterEnd(ctx context.Context, body string) (int, error) {
	first, next := physicalLine(body, 0)
	if first != "---" {
		return 0, nil
	}
	for pos := next; pos < len(body); {
		if ctx.Err() != nil {
			return 0, searchScanError(ctx, ctx.Err())
		}
		text, after := physicalLine(body, pos)
		if text == "---" || text == "..." {
			return after, nil
		}
		pos = after
	}
	return 0, nil
}

func (r *searchRanking) addSection(ctx context.Context, path, body string, startLine, endLine int, headings []searchHeading, terms []*regexp.Regexp) error {
	bestScore, bestFirst, bestStart, bestEnd, bestLine := 0, 0, 0, 0, 0
	line := startLine
	for pos := 0; pos < len(body); line++ {
		if ctx.Err() != nil {
			return searchScanError(ctx, ctx.Err())
		}
		text, next := physicalLine(body, pos)
		score, first := scoreSearchLine(text, terms)
		if score > 0 {
			r.sectionMatchingLines++
		}
		if score > bestScore {
			bestScore, bestFirst, bestStart, bestEnd, bestLine = score, first, pos, next, line
		}
		pos = next
	}
	if bestScore == 0 {
		return nil
	}
	r.count++
	if r.acceptSection == nil && len(r.buckets[bestScore]) == r.limit {
		return nil
	}
	excerpt, excerptLine, excerptEndLine, byteStart := sectionExcerpt(body, bestStart, bestEnd, bestLine, bestFirst)
	ancestry := append(make([]searchHeading, 0, len(headings)), headings...)
	hit := searchMatch{
		Path: path, Line: bestLine, MatchedTerms: bestScore,
		Excerpt: excerpt, ExcerptStartByte: byteStart,
		ExcerptTruncated: len(excerpt) != len(body),
		Section: &searchSection{
			StartLine: startLine, EndLine: endLine,
			ExcerptStartLine: excerptLine, ExcerptEndLine: excerptEndLine, Headings: ancestry,
		},
	}
	if r.acceptSection != nil {
		anchor, _ := physicalLine(body, bestStart)
		r.acceptSection(hit, anchor)
	} else {
		r.buckets[bestScore] = append(r.buckets[bestScore], hit)
	}
	return nil
}

// Return a contiguous original substring. Prefer whole lines, expanding
// around the best line without crossing the section boundary. A long anchor
// falls back to the existing match-centered UTF-8 excerpt.
func sectionExcerpt(body string, start, end, line, first int) (string, int, int, int) {
	if end-start > maxExcerptBytes {
		text, _ := physicalLine(body, start)
		excerpt, offset := searchExcerpt(text, first)
		return excerpt, line, line, offset + 1
	}
	firstLine, lastLine := line, line
	for {
		changed := false
		remaining := maxExcerptBytes - (end - start)
		if start > 0 && remaining > 0 {
			// The preceding physical line ends with the LF at start-1.
			lower := max(0, start-remaining)
			prev := strings.LastIndexByte(body[lower:start-1], '\n')
			if prev >= 0 || lower == 0 || body[lower-1] == '\n' {
				start = lower + prev + 1
				firstLine--
				changed = true
			}
		}
		remaining = maxExcerptBytes - (end - start)
		if end < len(body) && remaining > 0 {
			upper := min(len(body), end+remaining)
			next := strings.IndexByte(body[end:upper], '\n')
			if next >= 0 {
				end += next + 1
				lastLine++
				changed = true
			} else if upper == len(body) {
				end = upper
				lastLine++
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	return strings.Clone(body[start:end]), firstLine, lastLine, 1
}
