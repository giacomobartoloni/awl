# Source-first lexical discovery

Status: proposed first increment; implemented on the review branch, not yet merged or released.

## Purpose

Make original, explicitly recorded engineering memory discoverable by a later authorized agent. FR-19, FR-21 and FR-22 in the core requirements remain in scope; this increment is a lexical baseline, not fulfillment of persistent indexing, semantic or hybrid retrieval. FR-04's bounded and revision-pinned reads remain a separate increment. Structured frontmatter filtering (FR-23) is out of scope. See ADR 0001 and the prior QMD assessment.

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

Compare the baseline with structural heading-aware snippets and an explicit indexing spike (QMD or FTS) on frozen, independently reviewed cases. Measure original evidence recall/precision, MRR, actual agent task success, false-current claims, latency and token/tool budgets. Include literal identifiers, Unicode, paraphrases, old decisions, contradictory notes, missing evidence, moved files, long lines and project isolation. Use source-only, derivative-as-navigation and semantic variants only with matched budgets and separate holdout; preserve existing experiments. No benchmark superiority claim is made. Introduce a persisted index only if corpus size/latency or relevance evidence justifies it; key derived state to document tree and publish explicit freshness without coupling indexing to writes. Later bounded revision-pinned reads, structural units and explicit link traversal should preserve original evidence and remain generic Markdown operations.
