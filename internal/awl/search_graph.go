package awl

import (
	"context"
	"net/url"
	"path"
	"regexp"
	"strings"
)

const (
	maxGraphEdges       = 8192
	maxGraphLinksPerDoc = 64
	maxRelatedDocuments = 6
)

var markdownSearchLink = regexp.MustCompile(`\[\[([^\]\r\n]{1,512})\]\]|\[[^\]\r\n]{0,512}\]\(([^)\s]{1,512})\)`)

type searchEdge struct {
	from, to  string
	line      int
	startByte int
}

type searchRelated struct {
	Items      []relatedEvidence `json:"items"`
	Truncated  bool              `json:"truncated"`
	Unresolved int               `json:"unresolved_links"`
}

type relatedEvidence struct {
	Path             string `json:"path"`
	Direction        string `json:"direction"`
	LinkSource       string `json:"link_source"`
	LinkLine         int    `json:"link_line"`
	LinkStartByte    int    `json:"link_start_byte"`
	LinkTarget       string `json:"link_target"`
	StartLine        int    `json:"start_line"`
	EndLine          int    `json:"end_line"`
	Excerpt          string `json:"excerpt"`
	ExcerptStartByte int    `json:"excerpt_start_byte"`
	ExcerptTruncated bool   `json:"excerpt_truncated"`
}

type searchGraph struct {
	blobs      map[string]documentBlob
	edges      []searchEdge
	truncated  bool
	unresolved int
}

func newSearchGraph(blobs []documentBlob) *searchGraph {
	g := &searchGraph{blobs: make(map[string]documentBlob, len(blobs))}
	for _, blob := range blobs {
		g.blobs[blob.path] = blob
	}
	return g
}

// Links are a deliberately conservative discovery hint, not a CommonMark
// parser or proof of a semantic relationship. Never open external targets.
func (g *searchGraph) add(ctx context.Context, source, body string) error {
	if len(g.edges) >= maxGraphEdges {
		g.truncated = true
		return nil
	}
	frontmatterEnd, err := searchFrontmatterEnd(ctx, body)
	if err != nil {
		return err
	}
	var fence byte
	var fenceLen, seen int
	for pos, line := 0, 1; pos < len(body); line++ {
		if err := ctx.Err(); err != nil {
			return searchScanError(ctx, err)
		}
		text, next := physicalLine(body, pos)
		inFrontmatter := pos < frontmatterEnd
		pos = next
		if inFrontmatter {
			continue
		}
		marker, length, suffix := fenceMarker(text)
		if fence != 0 {
			if marker == fence && length >= fenceLen && strings.Trim(suffix, " \t") == "" {
				fence, fenceLen = 0, 0
			}
			continue
		}
		if length >= 3 && (marker != '`' || !strings.ContainsRune(suffix, '`')) {
			fence, fenceLen = marker, length
			continue
		}
		if _, ok := headingIndent(text); !ok || strings.ContainsRune(text, '`') {
			continue
		}
		for _, match := range markdownSearchLink.FindAllStringSubmatchIndex(text, maxGraphLinksPerDoc-seen+1) {
			if seen == maxGraphLinksPerDoc || len(g.edges) == maxGraphEdges {
				g.truncated = true
				return nil
			}
			seen++
			if match[0] > 0 && (text[match[0]-1] == '!' || text[match[0]-1] == '\\') {
				continue
			}
			wiki := match[2] >= 0
			target := ""
			if wiki {
				target = text[match[2]:match[3]]
			} else {
				target = text[match[4]:match[5]]
			}
			resolved := g.resolve(source, target, wiki)
			if resolved == "" {
				g.unresolved++
				continue
			}
			if source != resolved {
				g.edges = append(g.edges, searchEdge{from: source, to: resolved, line: line, startByte: match[0] + 1})
			}
		}
	}
	return nil
}

func (g *searchGraph) resolve(source, target string, wiki bool) string {
	if wiki {
		target, _, _ = strings.Cut(target, "|")
	}
	target, _, _ = strings.Cut(target, "#")
	target = strings.TrimSpace(target)
	if !wiki {
		decoded, err := url.PathUnescape(target)
		if err != nil {
			return ""
		}
		target = decoded
	}
	if target == "" || strings.HasPrefix(target, "/") || strings.ContainsAny(target, ":?\\\x00") {
		return ""
	}
	if wiki && !strings.HasSuffix(strings.ToLower(target), ".md") {
		target += ".md"
	}
	lookup := func(candidate string) string {
		if _, err := safePath(candidate); err != nil {
			return ""
		}
		if blob, ok := g.blobs[candidate]; ok {
			return blob.path
		}
		return ""
	}
	relative := lookup(path.Join(path.Dir(source), target))
	if !wiki || strings.HasPrefix(target, "./") || strings.HasPrefix(target, "../") {
		return relative
	}
	root := lookup(path.Clean(target))
	if root != "" && relative != "" && root != relative {
		return ""
	}
	if relative != "" {
		return relative
	}
	return root
}

// One hop only. Outgoing edges must originate in the matching section;
// backlinks point to its document. Already-direct documents are excluded.
func (g *searchGraph) selectRelated(hits []searchMatch) *searchRelated {
	result := &searchRelated{Items: []relatedEvidence{}, Truncated: g.truncated, Unresolved: g.unresolved}
	seen := map[string]bool{}
	for _, hit := range hits {
		seen[hit.Path] = true
	}
	add := func(edge searchEdge, target, direction string) {
		if seen[target] {
			return
		}
		seen[target] = true
		if len(result.Items) == maxRelatedDocuments {
			result.Truncated = true
			return
		}
		result.Items = append(result.Items, relatedEvidence{
			Path: target, Direction: direction,
			LinkSource: edge.from, LinkLine: edge.line, LinkStartByte: edge.startByte, LinkTarget: edge.to,
		})
	}
	for _, hit := range hits {
		for _, edge := range g.edges {
			if edge.from == hit.Path && edge.line >= hit.Section.StartLine && edge.line <= hit.Section.EndLine {
				add(edge, edge.to, "outgoing")
			}
		}
		for _, edge := range g.edges {
			if edge.to == hit.Path {
				add(edge, edge.from, "backlink")
			}
		}
	}
	return result
}

func (g *searchGraph) expand(ctx context.Context, p project, hits []searchMatch) (*searchRelated, error) {
	result := g.selectRelated(hits)
	blobs := make([]documentBlob, 0, len(result.Items))
	for _, item := range result.Items {
		blobs = append(blobs, g.blobs[item.Path])
	}
	i := 0
	err := scanSearchBlobs(ctx, p, blobs, func(_ string, body string) error {
		item := &result.Items[i]
		i++
		return fillRelatedPreview(ctx, item, body)
	})
	return result, err
}

// Related previews are original source, not lexical matches. Anchor a
// backlink at the linking line; use the first body line for an outgoing link.
func fillRelatedPreview(ctx context.Context, item *relatedEvidence, body string) error {
	if body == "" {
		return nil
	}
	wanted := 1
	if item.Direction == "backlink" {
		wanted = item.LinkLine
	} else {
		end, err := searchFrontmatterEnd(ctx, body)
		if err != nil {
			return err
		}
		if end < len(body) {
			wanted = physicalLineCount(body[:end]) + 1
		}
	}
	for pos, line := 0, 1; pos < len(body); line++ {
		if err := ctx.Err(); err != nil {
			return searchScanError(ctx, err)
		}
		_, next := physicalLine(body, pos)
		if line == wanted {
			anchor := 0
			if item.Direction == "backlink" {
				anchor = item.LinkStartByte - 1
			}
			excerpt, first, last, offset := sectionExcerpt(body, pos, next, line, anchor)
			item.Excerpt, item.StartLine, item.EndLine = excerpt, first, last
			item.ExcerptStartByte, item.ExcerptTruncated = offset, len(excerpt) != len(body)
			return nil
		}
		pos = next
	}
	return fail("INTERNAL_ERROR", "related link source line missing from snapshot")
}
