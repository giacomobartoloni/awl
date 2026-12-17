package awl

import (
	"bytes"
	"context"
	"strings"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/text"
	"github.com/yuin/goldmark/v2/util"
)

// AST construction has a separate input bound. Plain line search retains
// its existing blob/scan limits.
const maxStructuralDocumentBytes = 4 << 20

type searchMarkdown struct {
	source []byte
	offset int
	root   ast.Node
}

// Parse only the body. Closed frontmatter remains searchable as original
// text; no renderer, URL fetch, source rewrite or external configuration.
func parseSearchMarkdown(ctx context.Context, body string) (searchMarkdown, error) {
	if err := ctx.Err(); err != nil {
		return searchMarkdown{}, searchScanError(ctx, err)
	}
	if len(body) > maxStructuralDocumentBytes {
		return searchMarkdown{}, fail("SEARCH_LIMIT", "structural document exceeds 4 MiB; use line search or narrow --directory")
	}
	offset, err := searchFrontmatterEnd(ctx, body)
	if err != nil {
		return searchMarkdown{}, err
	}
	source := []byte(body[offset:])
	md := parser.New(parser.WithInlineParsers(util.Prioritized[parser.InlineParser](searchWikiParser{}, 199)))
	root := md.Parse(source)
	if err := ctx.Err(); err != nil {
		return searchMarkdown{}, searchScanError(ctx, err)
	}
	return searchMarkdown{source: source, offset: offset, root: root}, nil
}

// Physical coordinates in the original source, including frontmatter and CRLF.
// AST nodes arrive in source order; no per-line offset array is necessary.
type searchSourcePosition struct {
	body  string
	start int
	line  int
}

func (p *searchSourcePosition) at(offset int) (start, line int) {
	if p.line == 0 || offset < p.start {
		p.start, p.line = 0, 1
	}
	prefix := p.body[p.start:offset]
	if last := strings.LastIndexByte(prefix, '\n'); last >= 0 {
		p.line += strings.Count(prefix, "\n")
		p.start += last + 1
	}
	return p.start, p.line
}

func (m searchMarkdown) headingTitle(heading *ast.Heading) string {
	var title strings.Builder
	for i, segment := range heading.Source() {
		if i > 0 {
			title.WriteByte(' ')
		}
		title.WriteString(strings.TrimSpace(string(m.source[segment.Start:segment.Stop])))
	}
	return title.String()
}

// The released goldmark-wikilink package still targets v1. Keep only the
// small Obsidian-specific syntax extension until a compatible release exists;
// Goldmark owns all surrounding CommonMark parsing, including code/escaping.
type searchWikiLink struct {
	ast.BaseInline
	target string
	embed  bool
}

var kindSearchWikiLink = ast.NewNodeKind("AWLWikiLink")

func (n *searchWikiLink) Kind() ast.NodeKind { return kindSearchWikiLink }
func (n *searchWikiLink) Dump(_ []byte) *ast.NodeDump {
	return ast.NewNodeDump(n, map[string]any{"Target": n.target, "Embed": n.embed})
}

type searchWikiParser struct{}

func (searchWikiParser) Trigger() []byte { return []byte{'!', '['} }

func (searchWikiParser) Parse(_ ast.Node, reader text.Reader, _ parser.Context) ast.Node {
	line, segment := reader.PeekLine()
	prefix := 2
	embed := bytes.HasPrefix(line, []byte("![["))
	switch {
	case embed:
		prefix = 3
	case !bytes.HasPrefix(line, []byte("[[")):
		return nil
	}
	// Bound lookahead to the previous supported 512-byte link payload.
	tail := line[prefix:min(len(line), prefix+514)]
	closeAt := bytes.Index(tail, []byte("]]"))
	if closeAt <= 0 {
		return nil
	}
	payload := tail[:closeAt]
	if bytes.ContainsAny(payload, "[]\r\n") {
		return nil
	}
	target, _, _ := strings.Cut(string(payload), "|")
	if strings.TrimSpace(target) == "" {
		return nil
	}
	node := &searchWikiLink{target: target, embed: embed}
	node.Init(node)
	node.SetPos(segment.Start)
	node.AppendChild(ast.NewText(text.NewSingleLineValueFromIndex(text.NewIndex(segment.Start+prefix, segment.Start+prefix+closeAt), text.IdentityDecoder)))
	reader.Advance(prefix + closeAt + 2)
	return node
}
