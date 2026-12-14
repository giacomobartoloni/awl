package awl

import (
	"context"
	"net/url"
	"path"
	"strings"

	"github.com/yuin/goldmark/v2/ast"
)

const (
	maxGraphEdges       = 8192
	maxGraphLinksPerDoc = 64
	maxRelatedDocuments = 6
)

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

// Goldmark identifies links and their source positions. Resolution remains
// AWL policy over the scoped Git blob map; it never fetches a URL.
func (g *searchGraph) add(ctx context.Context, source, body string) error {
	md, err := parseSearchMarkdown(ctx, body)
	if err != nil {
		return err
	}
	return g.addMarkdown(ctx, source, body, md)
}

func (g *searchGraph) addMarkdown(ctx context.Context, source, body string, md searchMarkdown) error {
	return g.walkMarkdownEdges(ctx, source, body, md, true, func(edge searchEdge) error {
		g.edges = append(g.edges, edge)
		return nil
	})
}

// Keep the legacy in-memory graph bounded. A persistent index consumes edges
// immediately and has no corpus-wide edge or per-document candidate cap.
func (g *searchGraph) walkMarkdownEdges(ctx context.Context, source, body string, md searchMarkdown, bounded bool, emit func(searchEdge) error) error {
	if bounded && len(g.edges) >= maxGraphEdges {
		g.truncated = true
		return nil
	}
	positions := searchSourcePosition{body: body}
	seen := 0
	return ast.Walk(md.root, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if err := ctx.Err(); err != nil {
			return ast.WalkStop, searchScanError(ctx, err)
		}
		if !entering {
			return ast.WalkContinue, nil
		}
		var target string
		var wiki bool
		switch n := node.(type) {
		case *ast.Image:
			return ast.WalkSkipChildren, nil
		case *ast.Link:
			target = n.Destination.Value(md.source)
		case *searchWikiLink:
			if n.embed {
				return ast.WalkSkipChildren, nil
			}
			target, wiki = n.target, true
		default:
			return ast.WalkContinue, nil
		}
		if bounded && (seen == maxGraphLinksPerDoc || len(g.edges) == maxGraphEdges) {
			g.truncated = true
			return ast.WalkStop, nil
		}
		seen++
		pos := node.Pos()
		if pos < 0 || pos >= len(md.source) || md.source[pos] != '[' {
			g.unresolved++
			return ast.WalkSkipChildren, nil
		}
		resolved := g.resolve(source, target, wiki)
		if resolved == "" {
			g.unresolved++
			return ast.WalkSkipChildren, nil
		}
		if source != resolved {
			offset := md.offset + pos
			start, line := positions.at(offset)
			if err := emit(searchEdge{from: source, to: resolved, line: line, startByte: offset - start + 1}); err != nil {
				return ast.WalkStop, err
			}
		}
		return ast.WalkSkipChildren, nil
	})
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
	return g.fillRelated(ctx, p, g.selectRelated(hits))
}

func (g *searchGraph) fillRelated(ctx context.Context, p project, result *searchRelated) (*searchRelated, error) {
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
