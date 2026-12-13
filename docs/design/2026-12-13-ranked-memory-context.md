# Ranked source-first retrieval, explicit relationships, and context assembly

Status: proposed experimental implementation on a stacked review branch based on PR #30. No merge or release implied.

## Scope and evidence

The owner authorized incremental work through context assembly. Preserve the existing line and structural modes as controls. TokenSave's lexical candidate retrieval, ranking signals, query expansion, graph traversal, and bounded snippet assembly motivate the approach; AWL works on original Markdown rather than code symbols. Do not copy upstream weights, storage or parser. Existing requirements FR-19, FR-21, FR-22 remain in scope; persistent index selection and semantic/hybrid remain distinct work. FR-04 revision-pinned partial reads are independently deferred, not a dependency. FR-23 structured YAML search remains out of scope.

## Increment 1 — multi-signal ranking

Keep lexical eligibility and section anchors. Rank by distinct anchor-term coverage, whole-literal match (up to 256 non-overlapping occurrences), ancestor heading term coverage, path term coverage, then path and line. No heuristic authority weighting by worklog type, status or recency. A document contributes at most three candidates; round-robin within coverage tiers provides diversity. All matching line/section counts remain observable and candidate omissions are explicit. Concrete Go functions reuse existing section scanning; no generic backend interface or new dependencies. Bounded retention is proportional to document count (maximum 4096 × 3 candidates), not section count.

## Increment 2 — corpus-aware full-text ranking

Use query-scoped per-document non-overlapping literal counts (max 255), document frequencies, bytes and average document length. BM25-style IDF = ln(1 + (N - df + 0.5)/(df + 0.5)); TF saturation k1=1.2, b=0.75 with byte-length normalization. Corpus score breaks ties after coverage and whole-literal signals before heading/path. It preserves literal query semantics and adds no stemming, tokenizer, model or persistent index. The corpus is the selected directory scope and score is not a calibrated probability. Compare direct scan, Git grep and QMD/FTS in a later measured index experiment; this is not a completion claim for persistent indexing.

## Increment 3 — graph-assisted discovery

Build bounded query-time edges from conservative explicit relative Markdown links and exact wiki paths. Resolve only to the same pinned scoped blob map, reject ambiguous/root-escaping/external targets, do not fetch URLs or infer relations. Skip fenced and frontmatter content, indented lines and backtick-containing lines; no full parser. Cap 64 link candidates per document, 8192 retained edges and six related documents. Outgoing edges originate in matching sections; backlinks point to seed documents. One hop; direct documents excluded. Record source link path, line and byte offset plus target path. Related previews are original bounded text, not lexical matches or evidence of truth. No recursive BFS, graph database or implicit external access. Caps and unresolved counts are visible; re-read selected related blobs from the same commit under the same deadline with separate scan-byte cap.

## Increment 4 — context assembly

Compose direct ranked passages first, then optional related previews. Deduplicate identical source spans, preserve non-overlapping section boundaries, do not merge fabricated gaps or rewrite evidence. Every block includes provenance header, excerpt and separators; headings/link provenance included as appropriate. Budget decoded UTF-8 bytes, not tokens or total wire size. Skip whole blocks that do not fit rather than clipping away their evidence. Related blocks require an included direct seed section (outgoing) or target document (backlink); count unanchored omissions separately. Count omitted/duplicate/included blocks and preserve search and graph truncation. No second copy of excerpts in context-mode JSON. This deliberately does not implement a general context orchestration engine or summary generation.

## Verification and evaluation gates

Synthetic tests check ranking, diversity, literal rarity/length and bounded frequency, graph scope/ambiguity/fences/backlinks/limits, context budget, source provenance and no duplicate hit arrays or writes. Compare each opt-in arm with frozen, independently labeled cases at matched actual payload budgets before changing defaults. Measure evidence recall and precision, MRR, redundancy, document diversity, real agent task success, false-current claims, latency and resource use. Test negative cases, stale/contradictory notes, irrelevant links, malformed Markdown and long documents. No quality, performance or token-reduction claim from mechanics tests. Preserve earlier November experiment gates; no private data/model transmission. Continue semantic/hybrid evaluation and index lifecycle only as separate evidence-driven work.
