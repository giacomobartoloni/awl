# Experimental heading-aware evidence passages

Status: proposed implementation on a stacked review branch; not merged or released. Builds on the lexical baseline in PR #29 and its owner-confirmed priority clarification.

## Hypothesis and scope

Original source passages with heading ancestry can expose adjacent constraints, rationale and verification evidence that line-only retrieval misses. Evaluate the hypothesis independently of new ranking signals. The explicit `--sections` option preserves the default search contract, corpus, lexical matching, directory scope, scan limits and 1024-byte excerpt ceiling. No revision-pinned partial read prerequisite, new dependency, index, graph, model, document schema or write operation.

## Structural model

Partition the physical source at supported top-level headings into non-overlapping spans (preamble, heading plus direct content before the next heading). Maintain at most six ancestors by heading level; duplicate names are distinct by source line. Recognize ATX headings, simple single-line setext headings and backtick/tilde fences with matching close marker and length. Treat a closed initial frontmatter block as ordinary searchable text without interpreting its internal headings. Unclosed frontmatter is ordinary text; unclosed fences suppress later heading recognition but do not hide text from lexical search. No full CommonMark AST; nested containers, HTML blocks and multiline setext are limitations, not silently advertised as supported. Original bytes are never rewritten.

Rank a section by its best matching line's distinct-term count, earliest on ties. Do not accumulate scores across lines or boost titles, paths, age or document type yet. One result per matching section reduces repeated hits, but may suppress useful distant matches; line mode remains available. Report all matching line and section counts and explicit limit truncation.

Return a contiguous excerpt around the anchor, growing by whole adjacent physical lines until the byte budget or section boundary is reached. Preserve CRLF/LF and original Unicode; if anchor exceeds the budget, reuse match-centered clipping. Retain the section span, excerpt span and bounded heading display titles with source lines. The heading metadata adds at most 768 title bytes per result, plus JSON overhead; comparisons must count actual total payload, not just excerpt bytes.

## Implementation and verification

Concrete Go helpers separate heading recognition, passage selection and existing lexical scoring. Streaming source offsets avoid a full per-line index or storing every section. Retained candidates remain bounded by existing rank buckets, with copied excerpts and bounded heading titles. Keep the existing Git snapshot scope and scan deadline. Synthetic tests exercise structural syntax, repeated titles, source fidelity, CRLF/Unicode, long anchor clipping, exact-fit windows, empty results and CLI backward compatibility. The fixed synthetic comparison demonstrates adjacent evidence availability in one constructed case at the same result and maximum excerpt-byte cap; this does not establish equal actual payload or improved retrieval quality.

## Evaluation gate

Before changing defaults, freeze independently reviewed cases and compare line versus section mode at matched actual context budgets, recording evidence recall/precision, reciprocal rank, diversity, redundancy, actual bytes/tokens, latency and resource use. Include cases where the best evidence is far from the anchor, repeated headings, code and malformed Markdown, supersession, misleading context, and absent evidence. Preserve November research gates and no private data/model upload without authorization. Measure actual agent task success separately. Consider stronger Markdown parsing only if observed syntax failures justify it. Multi-signal ranking, explicit indexing and graph navigation remain separate experiments; do not select QMD/FTS or introduce cache infrastructure here.
