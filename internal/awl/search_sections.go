package awl

import (
	"context"
	"regexp"
	"strings"
	"unicode/utf8"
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

// addSections partitions a document at supported top-level headings. Each
// section contributes at most one hit, anchored to its best matching line.
func (r *searchRanking) addSections(ctx context.Context, path, body string, terms []*regexp.Regexp) error {
	frontmatterEnd, err := searchFrontmatterEnd(ctx, body)
	if err != nil {
		return err
	}
	start, startLine, line := 0, 1, 1
	var headings []searchHeading
	var fence byte
	var fenceLen int
	for pos := 0; pos < len(body); {
		if ctx.Err() != nil {
			return searchScanError(ctx, ctx.Err())
		}
		text, next := physicalLine(body, pos)
		level, title := 0, ""
		if pos >= frontmatterEnd {
			marker, length, suffix := fenceMarker(text)
			switch {
			case fence != 0:
				if marker == fence && length >= fenceLen && strings.Trim(suffix, " \t") == "" {
					fence, fenceLen = 0, 0
				}
			case length >= 3 && (marker != '`' || !strings.ContainsRune(suffix, '`')):
				fence, fenceLen = marker, length
			default:
				level, title = atxHeading(text)
				if level == 0 && next < len(body) && setextTitle(text) {
					underline, after := physicalLine(body, next)
					level = setextLevel(underline)
					if level != 0 {
						title = strings.TrimSpace(text)
						next = after
					}
				}
			}
		}
		if level != 0 {
			if pos > start {
				if err := r.addSection(ctx, path, body[start:pos], startLine, line-1, headings, terms); err != nil {
					return err
				}
			}
			for len(headings) > 0 && headings[len(headings)-1].Level >= level {
				headings = headings[:len(headings)-1]
			}
			short := title
			if len(short) > maxHeadingBytes {
				end := maxHeadingBytes
				for !utf8.RuneStart(short[end]) {
					end--
				}
				short = short[:end]
			}
			headings = append(headings, searchHeading{Line: line, Level: level, Title: strings.Clone(short), Truncated: len(short) != len(title)})
			start, startLine = pos, line
		}
		// A setext heading consumes two physical lines; a final line need
		// not have a terminator.
		line += physicalLineCount(body[pos:next])
		pos = next
	}
	if start < len(body) {
		return r.addSection(ctx, path, body[start:], startLine, line-1, headings, terms)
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

// Only up to three leading ASCII spaces are recognized for top-level markup.
func headingIndent(text string) (string, bool) {
	trimmed := strings.TrimLeft(text, " ")
	return trimmed, len(text)-len(trimmed) <= 3 && !strings.HasPrefix(trimmed, "\t")
}

func fenceMarker(text string) (byte, int, string) {
	text, ok := headingIndent(text)
	if !ok || text == "" || text[0] != '`' && text[0] != '~' {
		return 0, 0, ""
	}
	marker := text[0]
	n := len(text) - len(strings.TrimLeft(text, string(marker)))
	return marker, n, text[n:]
}

func atxHeading(text string) (int, string) {
	text, ok := headingIndent(text)
	if !ok {
		return 0, ""
	}
	n := len(text) - len(strings.TrimLeft(text, "#"))
	if n < 1 || n > 6 || n < len(text) && text[n] != ' ' && text[n] != '\t' {
		return 0, ""
	}
	title := strings.Trim(text[n:], " \t")
	without := strings.TrimRight(title, "#")
	if without == "" || strings.HasSuffix(without, " ") || strings.HasSuffix(without, "\t") {
		title = strings.TrimRight(without, " \t")
	}
	return n, title
}

func setextTitle(text string) bool {
	text, ok := headingIndent(text)
	text = strings.TrimSpace(text)
	if !ok || text == "" || strings.ContainsAny(text[:1], "#>`~*-+|<") {
		return false
	}
	// Avoid treating common ordered-list markers as a plain title.
	digits := strings.TrimLeft(text, "0123456789")
	return digits == text || !strings.HasPrefix(digits, ". ") && !strings.HasPrefix(digits, ") ")
}

func setextLevel(text string) int {
	text, ok := headingIndent(text)
	text = strings.TrimRight(text, " \t")
	if !ok || text == "" {
		return 0
	}
	if strings.Trim(text, "=") == "" {
		return 1
	}
	if strings.Trim(text, "-") == "" {
		return 2
	}
	return 0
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
