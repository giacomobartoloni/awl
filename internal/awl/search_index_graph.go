package awl

import (
	"context"
	"database/sql"
	"sort"
	"strings"
)

const indexLinksSchema = `
CREATE TABLE links(
	source_path TEXT NOT NULL,
	source_line INTEGER NOT NULL,
	source_byte INTEGER NOT NULL,
	target_path TEXT NOT NULL
);
CREATE INDEX links_outgoing ON links(source_path, source_line);
CREATE INDEX links_incoming ON links(target_path);
`

func writeIndexedLinks(ctx context.Context, tx *sql.Tx, graph *searchGraph) error {
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO links(source_path,source_line,source_byte,target_path) VALUES(?,?,?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, edge := range graph.edges {
		if _, err := stmt.ExecContext(ctx, edge.from, edge.line, edge.startByte, edge.to); err != nil {
			return err
		}
	}
	return nil
}

// Query only edges incident to retained seeds. Resolve all targets at refresh
// against the full project, then apply directory eligibility to both endpoints.
func indexedRelated(ctx context.Context, tx *sql.Tx, p project, blobs []documentBlob, prefix string, hits []searchMatch, status indexStatus) (*searchRelated, error) {
	scoped := make([]documentBlob, 0, len(blobs))
	for _, blob := range blobs {
		if prefix == "" || strings.HasPrefix(blob.path, prefix+"/") {
			scoped = append(scoped, blob)
		}
	}
	g := newSearchGraph(scoped)
	g.truncated, g.unresolved = status.GraphTruncated, status.UnresolvedLinks
	seen := map[searchEdge]bool{}
	const query = `SELECT source_path,source_line,source_byte,target_path FROM links
		WHERE (source_path=? AND source_line BETWEEN ? AND ?) OR target_path=?
		ORDER BY source_path,source_line,source_byte,target_path LIMIT 8193`
	for _, hit := range hits {
		rows, err := tx.QueryContext(ctx, query, hit.Path, hit.Section.StartLine, hit.Section.EndLine, hit.Path)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var edge searchEdge
			if err := rows.Scan(&edge.from, &edge.line, &edge.startByte, &edge.to); err != nil {
				rows.Close()
				return nil, err
			}
			if _, ok := g.blobs[edge.from]; !ok {
				continue
			}
			if _, ok := g.blobs[edge.to]; !ok {
				continue
			}
			if edge.line < 1 || edge.startByte < 1 {
				rows.Close()
				return nil, fail("INDEX_INVALID", "indexed link has invalid source coordinates")
			}
			if seen[edge] {
				continue
			}
			if len(g.edges) >= maxGraphEdges {
				rows.Close()
				return nil, fail("INDEX_INVALID", "indexed link count exceeds graph bound")
			}
			seen[edge] = true
			g.edges = append(g.edges, edge)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(g.edges, func(i, j int) bool {
		a, b := g.edges[i], g.edges[j]
		if a.from != b.from {
			return a.from < b.from
		}
		if a.line != b.line {
			return a.line < b.line
		}
		if a.startByte != b.startByte {
			return a.startByte < b.startByte
		}
		return a.to < b.to
	})
	// Validate the selected relations against original source markup, not
	// just coordinates in a disposable database. Resolve against full project
	// paths to preserve refresh-time ambiguity semantics.
	related := g.selectRelated(hits)
	verify := newSearchGraph(blobs)
	sources := map[string]bool{}
	for _, item := range related.Items {
		sources[item.LinkSource] = true
	}
	sourceBlobs := make([]documentBlob, 0, len(sources))
	for _, blob := range blobs {
		if sources[blob.path] {
			sourceBlobs = append(sourceBlobs, blob)
		}
	}
	if err := scanSearchBlobs(ctx, p, sourceBlobs, func(path, body string) error {
		return verify.add(ctx, path, body)
	}); err != nil {
		return nil, err
	}
	verified := map[searchEdge]bool{}
	for _, edge := range verify.edges {
		verified[edge] = true
	}
	for _, item := range related.Items {
		edge := searchEdge{from: item.LinkSource, to: item.LinkTarget, line: item.LinkLine, startByte: item.LinkStartByte}
		if !verified[edge] {
			return nil, fail("INDEX_INVALID", "indexed link does not match original Markdown")
		}
	}
	return g.expand(ctx, p, hits)
}
