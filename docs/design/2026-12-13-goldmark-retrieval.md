# Goldmark v2 for source-aware retrieval

Status: proposed implementation on a stacked review branch, based on PR #31. The owner explicitly authorized Go upgrade for Goldmark v2. Go minimum becomes 1.25.0; CI and GoReleaser already read go.mod. Pin Goldmark v2.1.16, whose module checksums were available from the upstream wikilink compatibility branch. No unstable extension dependency. No SQLite dependency in this PR.

## Responsibility boundary

Use Goldmark's CommonMark parser and AST source positions for document-level heading boundaries and standard Markdown links, including reference links. Parse once per document when ranking and graph retrieval are combined. Exclude closed leading frontmatter from parsing, but preserve it for literal search and original excerpts. Original bytes, physical line coordinates, source identity, scope, relation resolution and context assembly remain AWL's responsibility. No renderer or source rewriting. Nested headings remain inside their parent section; multiline setext and empty ATX headings are recognized. Heading display text is raw heading content joined across lines, not a rendered or normalized source document.

The released goldmark-wikilink v0.6.0 depends on Goldmark v1. The observed v2 migration branch is not a released package. Retain a small, bounded AWL inline syntax extension for single-line wikilinks within Goldmark rather than bringing in a second parser or a mutable prerelease branch. Do not follow embeds or URLs. A future stable v2-compatible extension may replace it after source-coordinate tests.

AST parsing allocates nodes proportional to source complexity. Bound each structural document to 4 MiB; this intentionally tightens the structural path relative to existing blob limits, without changing ordinary line search. The parser does not expose a context interruption API: check cancellation before and after parsing and during traversal; do not claim a hard preemptive parser deadline. Preserve existing snapshot scan limits and graph caps. Report invalid source coordinates rather than inventing evidence.

## Verification

Run the existing Go and native package workflows, plus tests for empty and multiline headings, nested blocks/HTML, CRLF, inline code plus real links, reference links, wikilinks, excluded embeds, byte coordinates, and AST input limits. No general retrieval-quality or performance claim. The previous scan and corpus ranking remain experimental; SQLite FTS5 evaluation is separate.
