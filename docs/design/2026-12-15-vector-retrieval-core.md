# AWL source-first vector retrieval core

Status: internal experimental retrieval slice, stacked on SQLite capability PR #39. It adds no CLI mode or production embedder.

## Storage and source identity

The semantic checkpoint and semantic_passages table are additive tables in the existing `awl/search-index-v1/index.sqlite`. FTS5 keeps its existing application ID, user version, tables, refresh path and freshness checkpoint. Semantic freshness is tracked separately by document fingerprint, Git revision, profile hash and passage count. An FTS refresh does not claim that semantic vectors are current; a semantic refresh does not change FTS rows or freshness.

`awl index --refresh` must first create the derived index. Internal semantic refresh then adds the semantic tables lazily. If semantic tables or vectors are absent or invalid, semantic search fails explicitly; FTS queries do not read them. Hybrid search requires both checkpoints to match the same managed Git document snapshot.

Passages come from `walkMarkdownSections`. A section of at most 2 KiB remains one passage. Larger sections split on original physical line boundaries, preferring a blank paragraph boundary. A line longer than 2 KiB is rejected instead of being cut at an arbitrary byte. Source bytes are not normalized and offsets are half-open UTF-8 byte ranges. Existing Goldmark heading ancestry and physical lines are retained. The embedding input is the original passage text, including any frontmatter bytes in that source range; no YAML semantics are inferred.

The stored passage key is path, Git blob OID, section byte start/end, and passage byte start/end. It does not depend on FTS rowid or a SQLite-generated ID. Query results are rehydrated from the pinned Git commit: AWL checks path and OID, regenerates Goldmark ranges, locates the exact winning passage and returns only those original bytes.

## Profile, bounds and publication

`semanticProfile` includes model name/revision, a SHA-256 artifact digest, preprocessing, dimension, float32 little-endian encoding, pooling, normalization and cosine metric. The canonical profile JSON is SHA-256 hashed and must match exactly for refresh and query. Vectors are checked for matching dimensions, finite elements, nonzero norm and declared normalization. Dimension is capped at 4096.

One refresh is bounded to 10,000 passages, 24 MiB of passage text, 64 MiB of vector BLOBs and 2 KiB per passage. These passage and aggregate bounds are explicitly provisional safeguards, not selected capacity targets or tokenizer limits. A single overlong line, exceeded bound, cancelled embedder or invalid output fails explicitly. No token-bound correctness is claimed; E must use a tokenizer validated for its selected model before enabling real text ingestion/query.

`refreshSemanticIndex(ctx, p, profile, embed, rebuild)` accepts one batch embedder `func(context.Context, []string) ([][]float32, error)`. It reads and parses the captured Git snapshot, then calls the embedder before taking SQLite's writer transaction. The transaction verifies the managed Markdown fingerprint again, replaces vectors and checkpoint together, and rolls back on any error. After publication it checks the current Git snapshot again and reports stale if the document tree advanced.

An unchanged fingerprint and profile skip embedding unless rebuild is true. Audit-only commits remain current because the document fingerprint hashes ordered Markdown path/blob-OID pairs, not commit identity. This state is independent of the FTS checkpoint.

## Search and hybrid integration

`searchSemantic(ctx, p, prefix, profile, queryVector, limit)` accepts a precomputed query vector. It filters the normalized project directory in SQLite before ranking, uses exact `vec_distance_cosine` over float32 BLOBs, returns sections ordered by distance then path/byte identity, and keeps the best passage per parent section. No ANN table, manual cosine ranking, calibration or fallback is used.

`hybridSearch` reads current FTS and semantic state from one SQLite read transaction and the same pinned Git revision. Each arm supplies up to `min(2*requested limit, 100)` candidates before reciprocal-rank fusion, which returns the requested page. Fusion uses section path/OID/byte identity, `1/(60+rank)`, one contribution per section per arm, and path/section-byte/OID tie breaks. When both arms find a section, the semantic passage remains the evidence and the section-level FTS BM25 score is retained. FTS anchor and matched-term metadata are cleared from that result because they describe the lexical excerpt, which may be a different source span. `Truncated` reports either an incomplete arm or unique fused candidates discarded beyond the requested page. Existing graph expansion runs after fusion, and its `searchResponse` can go to `assembleSearchContext`.

## Workstream E seam

E can bind a concrete local embedder without adding Hugot to AWL:

1. Initialize/currentize the existing FTS database with the existing explicit index refresh.
2. Construct a complete semanticProfile, including stable model revision and SHA-256 artifact digest, exact preprocessing, dimension, encoding, pooling, normalization and cosine metric.
3. Call refreshSemanticIndex with an order-preserving batch function over `[]string`. Return exactly one finite vector of the profile dimension per input passage. For a normalized profile, vectors must have unit L2 norm within 1e-3.
4. Embed the query with that same profile and call searchSemantic with the project-relative prefix from safeListPrefix. Do not send paths/OIDs to the embedder or infer/query them from the index.
5. For hybrid mode call hybridSearch with the same profile/query vector and lexical terms. It requires both semantic and FTS freshness. Pass its response through the existing context assembler when context is requested.

These are package-internal functions. They do not select a model, provision weights, perform inference, expose CLI syntax, or claim support for any target beyond the tests run for this slice.

## Verification and footprint

Real Git and SQLite integration tests create commits and blobs in a temporary bare Git repository, publish/reopen the existing index, and exercise exact cosine ranking, path scope, source hydration, freshness, RRF, graph expansion, context assembly, rollback, cancellation and concurrent source changes. Hybrid regressions verify that a semantic excerpt does not inherit lexical provenance from a different excerpt in the same section and that a complete pair of arms still reports candidates discarded by the final fused page. The test vectors are deterministic fixtures; they verify retrieval mechanics only and say nothing about embedding quality.

Verified with Go 1.27.5 on darwin/arm64, including the focused RRF correctness follow-up:

- `go test ./... -count=1` — passed; `internal/awl` completed in 271.753s.
- `CGO_ENABLED=0 go test ./internal/awl -run 'TestSemantic|TestHybrid|TestSQLiteVectorCapability' -count=1` — passed.
- `TestHybridSemanticPassageDoesNotInheritLexicalExcerptProvenance` and `TestHybridTruncatedIncludesCandidatesDiscardedAfterFusion` — passed.
- CLI binary built from #39 baseline: 13,147,586 bytes; this branch: 13,596,274 bytes (+448,688 bytes, about 3.4%). The vec import is now linked into the shipped binary.

No scale/latency or relevance benchmark was run. The bounded 10,000-passage limit and binary-size measurement are implementation safeguards/footprint observations, not evidence that the retrieval slice is production-ready.
