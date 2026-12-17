package awl

import (
	"context"
	"database/sql"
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

// Read ordered edges for one seed and direction. Keep only the selected
// distinct documents, not every incident edge or a second in-memory graph.
func selectIndexedEdges(ctx context.Context, tx *sql.Tx, g *searchGraph, result *searchRelated, seen map[string]bool, hit searchMatch, outgoing bool) (bool, error) {
	const columns = "SELECT source_path,source_line,source_byte,target_path FROM links"
	const order = " ORDER BY source_path,source_line,source_byte,target_path"
	query := columns + " WHERE target_path=?" + order
	args := []any{hit.Path}
	direction := "backlink"
	if outgoing {
		query = columns + " WHERE source_path=? AND source_line BETWEEN ? AND ?" + order
		args = []any{hit.Path, hit.Section.StartLine, hit.Section.EndLine}
		direction = "outgoing"
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var edge searchEdge
		if err := rows.Scan(&edge.from, &edge.line, &edge.startByte, &edge.to); err != nil {
			return false, err
		}
		if _, ok := g.blobs[edge.from]; !ok {
			continue
		}
		if _, ok := g.blobs[edge.to]; !ok {
			continue
		}
		if edge.line < 1 || edge.startByte < 1 {
			return false, fail("INDEX_INVALID", "indexed link has invalid source coordinates")
		}
		target := edge.from
		if outgoing {
			target = edge.to
		}
		if seen[target] {
			continue
		}
		if len(result.Items) == maxRelatedDocuments {
			result.Truncated = true
			return true, nil
		}
		seen[target] = true
		result.Items = append(result.Items, relatedEvidence{
			Path: target, Direction: direction,
			LinkSource: edge.from, LinkLine: edge.line, LinkStartByte: edge.startByte, LinkTarget: edge.to,
		})
	}
	return false, rows.Err()
}

// Resolve against the whole project at refresh and verification time. Filter
// both endpoints at query time and preserve direct-seed/outgoing-first order.
func indexedRelated(ctx context.Context, tx *sql.Tx, p project, blobs []documentBlob, prefix string, hits []searchMatch, status indexStatus) (*searchRelated, error) {
	scoped := make([]documentBlob, 0, len(blobs))
	for _, blob := range blobs {
		if prefix == "" || strings.HasPrefix(blob.path, prefix+"/") {
			scoped = append(scoped, blob)
		}
	}
	g := newSearchGraph(scoped)
	result := &searchRelated{Items: []relatedEvidence{}, Truncated: status.GraphTruncated, Unresolved: status.UnresolvedLinks}
	seen := map[string]bool{}
	for _, hit := range hits {
		seen[hit.Path] = true
	}
	for _, hit := range hits {
		done, err := selectIndexedEdges(ctx, tx, g, result, seen, hit, true)
		if err != nil {
			return nil, err
		}
		if done {
			break
		}
		done, err = selectIndexedEdges(ctx, tx, g, result, seen, hit, false)
		if err != nil {
			return nil, err
		}
		if done {
			break
		}
	}

	// Verify only the selected edges against original Markdown. Walking their
	// sources without legacy caps also validates late links in large documents.
	verify := newSearchGraph(blobs)
	sources := map[string]bool{}
	wanted := map[searchEdge]bool{}
	for _, item := range result.Items {
		sources[item.LinkSource] = true
		wanted[searchEdge{from: item.LinkSource, to: item.LinkTarget, line: item.LinkLine, startByte: item.LinkStartByte}] = true
	}
	sourceBlobs := make([]documentBlob, 0, len(sources))
	for _, blob := range blobs {
		if sources[blob.path] {
			sourceBlobs = append(sourceBlobs, blob)
		}
	}
	if err := scanSearchBlobs(ctx, p, sourceBlobs, func(path, body string) error {
		md, err := parseSearchMarkdown(ctx, body)
		if err != nil {
			return err
		}
		return verify.walkMarkdownEdges(ctx, path, body, md, false, func(edge searchEdge) error {
			delete(wanted, edge)
			return nil
		})
	}); err != nil {
		return nil, err
	}
	if len(wanted) != 0 {
		return nil, fail("INDEX_INVALID", "indexed link does not match original Markdown")
	}
	return g.fillRelated(ctx, p, result)
}
