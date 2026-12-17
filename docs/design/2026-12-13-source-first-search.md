# Source-first lexical discovery

Status: proposed first increment; implemented on the review branch, not yet merged or released.

## Purpose

Make original, explicitly recorded engineering memory discoverable by a later authorized agent. FR-19, FR-21 and FR-22 in the core requirements remain in scope; this increment is a lexical baseline, not fulfillment of persistent indexing, semantic or hybrid retrieval. FR-04's bounded and revision-pinned reads remain a separate requirement; they are deferred in the retrieval sequence and are not a dependency for improving search. Structured frontmatter filtering (FR-23) is out of scope. See ADR 0001 and the prior QMD assessment.

## Evidence and design

TokenSave ([core](https://github.com/tokensave-dev/tokensave-core)) demonstrates multi-term retrieval, structure-aware units, graph navigation and bounded context. Transfer the general principles, not its Rust implementation, weights or database schema. A managed worklog is already a Git tree of human-readable documents, not a code symbol graph. Exact evidence discovery and iterative agent query expansion are useful before committing to a retrieval engine.

Alternatives:
- Direct snapshot scan: minimal deployment, no freshness lifecycle; linear I/O and limited relevance ranking. Selected as a reviewable baseline.
- Git grep: efficient subprocess search but requires careful no-match exit handling, output parsing, path and binary semantics; evaluate if scanning is too slow.
- FTS5 or QMD: strong candidate for scalable lexical and hybrid retrieval, but introduces index lifecycle and deployment choices. QMD remains the existing first trial candidate; no dependency selection here.
- Embeddings, graph expansion, LLM-derived summaries: potentially helpful on paraphrase and multi-hop tasks; defer until measured incremental utility and provenance safeguards justify them.

## Contract

Search resolves the existing project, pins one local managed commit, enumerates regular Markdown blobs with the same scope as listing, and reads those immutable blob IDs. It never searches the source worktree or remote, writes an index, executes document content, follows links, or creates audit commits. Search all physical lines including frontmatter as text without assigning semantics to YAML or document types. Repeat literal query terms to implement agent-directed expansion. Match OR, rank by distinct matching terms, deterministic path/line tie breaks. Do not equate score with confidence or authority. Bound terms, results, scan size/time and UTF-8 excerpts. Report original coordinates and revision, exact match count and truncation. No-match is normal success; failures are explicit and no partial result is represented as complete.

## Implementation boundary

Keep CLI parsing/rendering separate from search and reuse existing project resolution, Git execution and managed tree enumeration. Concrete Go functions and types, no new dependencies or backend interfaces. No write-path changes. Ranking retains at most limit hits per distinct term-count bucket; the scan is linear in source bytes for fixed query count. Per-blob subprocess overhead is a known scaling constraint. No cache invalidation or schema migration because no persistent index exists.

## Follow-up and evaluation

### Priority clarification (2026-12-13)

The owner considers revision-pinned partial reads lower priority and does not want subsequent retrieval work to depend on them. Preserve the existing FR-04 requirement; this changes sequencing, not requirement scope. The product goal is shared, durable memory for coding agents. Prioritize whether an agent can discover, understand and reuse relevant original evidence. Keep the existing per-search snapshot and result provenance; a separate historical-read API is not necessary to evaluate retrieval quality. A subsequent ordinary read may observe a different revision; do not imply otherwise.

The following order is a proposed investigation sequence, not a commitment to ship every mechanism or a choice of search engine. Retain the current lexical command as the control.

| Increment | Hypothesis | Gate |
| --- | --- | --- |
| 1. Structure-aware retrieval | Heading context and bounded contiguous source passages improve evidence usefulness over isolated lines. | Compare on the same corpus and excerpt budget; preserve physical coordinates and original bytes. |
| 2. Multi-signal lexical ranking | Exact identifiers/phrases, term coverage, heading and path relevance and document diversity improve top-k selection. | Demonstrate better ranking/evidence recall without hiding useful body-only matches. Avoid opaque confidence or fixed worklog-type authority rules. |
| 3. Ranked full-text / index trial | A real index improves scale or relevance enough to justify lifecycle and deployment costs. | Compare current scan, Git grep and existing QMD candidate; consider FTS only as warranted. No engine chosen. |
| 4. Graph-assisted discovery | Explicit in-scope Markdown links help find evidence without direct lexical overlap. | Compare with direct retrieval under equal budgets; bounded traversal, unresolved/ambiguous targets explicit, no external link following, no graph DB assumed. |
| 5. Context assembly | Grouping related passages and eliminating overlap reduces redundant context while retaining primary evidence. | Measure coverage, redundancy, bytes/tokens and agent task success; preserve original provenance, expose truncation. |
| 6. Semantic/hybrid | Paraphrase recall improves over strong lexical methods. | Evaluate the approved retrieval modes against the lexical control; measure quality, model/runtime/privacy costs and offline behavior. No model or provider selected. |

These increments may be combined or reordered when measured evidence justifies it. Persistent indexing and semantic/hybrid remain in the approved core scope (FR-19, FR-21, FR-22); deferral of implementation is not rejection. Structured frontmatter filtering remains deferred (FR-23).

### Next proposed experiment: structural evidence units

Use synthetic Markdown fixtures first, then an authorized, frozen, independently reviewed corpus. Compare the existing line-based search with a minimal heading-aware passage candidate. Treat headings as navigation context, not evidence of correctness. A candidate passage should contain an actual matched source line, provide its heading ancestry and physical source range, and respect explicit byte/result limits. Test preamble, no headings, repeated headings, fenced code containing heading-like text, setext headings, frontmatter, Unicode, CRLF and long sections. Do not silently normalize documents or require worklog-specific headings. Choose the simplest parsing approach that meets the documented syntax and test cases; do not introduce a general parser framework or a new dependency in anticipation of other features.

Keep ranking signals and passage assembly separable so that a comparison can distinguish a change of retrieval unit from a change of ranking. Start with fixed query terms and stable ordering, compare original evidence recall at matched byte/token budgets, precision, reciprocal rank, document diversity, excerpt usefulness, latency and resource usage. Include exact identifiers, paraphrases, old decisions, contradictory notes, missing evidence, moved files, long lines and project isolation. Add independently reviewed task-level outcomes and false-current claims before asserting better memory utility. Use source-only, derivative-as-navigation and semantic variants only with matched budgets and separate holdout; preserve existing experiments and authorization gates.

A persisted index remains derived data: key it to document tree and publish explicit freshness without coupling indexing to writes. Later explicit link traversal and context assembly must remain project-scoped and preserve original evidence. Do not add a daemon, mandatory embeddings, generic backend interface or autonomous memory consolidation merely to prepare for these experiments.

No benchmark superiority claim is made. The structural experiment is the next proposed independent implementation objective; this PR remains the line-based lexical baseline. Revision-pinned partial reads can be revisited independently when a concrete consistency or bounded-output use case justifies their priority.
