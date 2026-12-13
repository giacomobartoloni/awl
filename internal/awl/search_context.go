package awl

import (
	"fmt"
	"strings"
)

const (
	minContextBytes = 256
	maxContextBytes = 65536
)

type contextResponse struct {
	Status                   string `json:"status"`
	Project                  string `json:"project"`
	Revision                 string `json:"revision"`
	RankingMode              string `json:"ranking_mode"`
	MatchingLines            int    `json:"matching_lines"`
	MatchingLinesUnavailable bool   `json:"matching_lines_unavailable,omitempty"`
	MatchingSections         int    `json:"matching_sections"`
	SearchTruncated          bool   `json:"search_truncated"`
	RelatedTruncated         bool   `json:"related_truncated"`
	UnresolvedLinks          int    `json:"unresolved_links"`
	ContextBudget            int    `json:"context_budget_bytes"`
	ContextBytes             int    `json:"context_bytes"`
	Included                 int    `json:"included_items"`
	Omitted                  int    `json:"omitted_items"`
	Unanchored               int    `json:"unanchored_items"`
	Duplicates               int    `json:"duplicate_items"`
	Context                  string `json:"context"`
}

type evidenceSpan struct {
	path               string
	start, end, offset int
	excerpt            string
}

// assembleSearchContext emits only the composed context, not a second copy
// of search hits. The budget includes provenance headers and separators.
// Keep direct evidence before graph hints; never clip away a matched anchor.
func assembleSearchContext(response searchResponse, budget int) contextResponse {
	out := contextResponse{
		Status: response.Status, Project: response.Project, Revision: response.Revision,
		RankingMode: response.RankingMode, MatchingLines: response.MatchingLines,
		SearchTruncated: response.Truncated, ContextBudget: budget, MatchingLinesUnavailable: response.MatchingLinesUnavailable,
	}
	if response.MatchingSections != nil {
		out.MatchingSections = *response.MatchingSections
	}
	var text strings.Builder
	seen := map[evidenceSpan]bool{}
	includedSections := map[string][][2]int{}
	add := func(span evidenceSpan, block string) bool {
		if seen[span] {
			out.Duplicates++
			return false
		}
		seen[span] = true
		if len(block) > budget-text.Len() {
			out.Omitted++
			return false
		}
		text.WriteString(block)
		out.Included++
		return true
	}
	for _, hit := range response.Matches {
		start, end := hit.Line, hit.Line
		sectionStart, sectionEnd := start, end
		var headingText strings.Builder
		if hit.Section != nil {
			start, end = hit.Section.ExcerptStartLine, hit.Section.ExcerptEndLine
			sectionStart, sectionEnd = hit.Section.StartLine, hit.Section.EndLine
			for _, heading := range hit.Section.Headings {
				fmt.Fprintf(&headingText, "heading line=%d level=%d truncated=%t %q\n", heading.Line, heading.Level, heading.Truncated, heading.Title)
			}
		}
		kind := "direct"
		if hit.FTSAnchor != "" {
			kind = "fts5-" + hit.FTSAnchor
		}
		header := fmt.Sprintf("--- %s path=%q lines=%d-%d start_byte=%d anchor=%d excerpt_truncated=%t\n", kind, hit.Path, start, end, hit.ExcerptStartByte, hit.Line, hit.ExcerptTruncated)
		span := evidenceSpan{path: hit.Path, start: start, end: end, offset: hit.ExcerptStartByte, excerpt: hit.Excerpt}
		if add(span, header+headingText.String()+hit.Excerpt+"\n\n") {
			includedSections[hit.Path] = append(includedSections[hit.Path], [2]int{sectionStart, sectionEnd})
		}
	}
	if response.Related != nil {
		out.RelatedTruncated = response.Related.Truncated
		out.UnresolvedLinks = response.Related.Unresolved
		for _, item := range response.Related.Items {
			anchored := false
			if item.Direction == "backlink" {
				anchored = len(includedSections[item.LinkTarget]) > 0
			} else {
				for _, span := range includedSections[item.LinkSource] {
					if item.LinkLine >= span[0] && item.LinkLine <= span[1] {
						anchored = true
						break
					}
				}
			}
			if !anchored {
				out.Omitted++
				out.Unanchored++
				continue
			}
			header := fmt.Sprintf("--- related direction=%s path=%q lines=%d-%d start_byte=%d excerpt_truncated=%t via=%q:%d:%d -> %q\n", item.Direction, item.Path, item.StartLine, item.EndLine, item.ExcerptStartByte, item.ExcerptTruncated, item.LinkSource, item.LinkLine, item.LinkStartByte, item.LinkTarget)
			span := evidenceSpan{path: item.Path, start: item.StartLine, end: item.EndLine, offset: item.ExcerptStartByte, excerpt: item.Excerpt}
			add(span, header+item.Excerpt+"\n\n")
		}
	}
	out.Context = text.String()
	out.ContextBytes = len(out.Context)
	return out
}
