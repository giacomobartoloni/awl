# AWL semantic retrieval integration

Status: experimental vertical slice on `feat/semantic-retrieval`, based on PR #41 after the focused RRF correction. Dedicated draft PR; not merged or released. No MathBoard changes.

## CLI and local model contract

The existing literal search stays the default. `awl index --refresh --semantic --model-dir DIR` explicitly refreshes the lexical index and then builds the semantic index. `awl search --semantic --query TEXT --model-dir DIR` runs exact cosine retrieval; `--hybrid` combines current FTS and semantic rankings through the existing RRF, graph and context paths. These modes require exactly one query and an explicitly provisioned local model. They never download, refresh during search, truncate inputs, or fall back to another retrieval mode. Missing or stale state and profile mismatches are errors.

The sole adapter uses IBM Granite Embedding 97M Multilingual R2 at immutable revision `d0638e6c9b1f30388df3fd3187951b547c422883`. The embedded artifact manifest [`internal/awl/semantic_model_manifest.json`](../../internal/awl/semantic_model_manifest.json) has SHA-256 `e9e53932e677bff522f2a2a412764dbc86eda5727b5682c34a7c783f6369a2ec` and pins ten model, tokenizer and configuration files. AWL verifies every listed file before opening Hugot's local GoMLX session. The operator provisions files separately (for example with the Hugging Face Hub `hf download` command described in the [CLI guide](https://huggingface.co/docs/huggingface_hub/guides/cli)); AWL has no network model path.

The profile is raw source Markdown UTF-8, 384 float32 little-endian dimensions, CLS-token L2 normalization and cosine distance. Passages are Goldmark source ranges, max 2048 bytes each, with existing aggregate passage, input, and vector bounds. A physical line that cannot be split within the passage bound is rejected. Inference is batched in groups of at most eight. GoMLX calls are synchronous and not preemptible mid-batch; cancellation is checked before and after each call, and a result is discarded if cancellation arrived during inference. Index publication remains atomic after full extraction, embedding, validation and snapshot recheck.

The semantic/hybrid flags are mutually exclusive with FTS5, section-only and ranked/full-text selection. `--related` and `--context-bytes` use the existing graph expansion and evidence assembler. CLI dependency diagnostics from Hugot are routed to stderr so JSON stdout remains a single response.

## Validated dependency and tokenizer identity

The validated build graph is Go `1.27.5`, Hugot `v0.9.1`, GoMLX `v0.28.48`, GoMLX compute `v0.1.41`, onnx-gomlx `v0.5.45`, GoHF module requirement `v0.4.49`, and its validated tokenizer candidate, with `CGO_ENABLED=0` and `GOEXPERIMENT=simd`. Root `go.mod`/`go.sum` pin this graph and contain no `replace` directive or machine-specific path.

Tokenizer candidate manifest: `candidate_id=sha256:35d83797c05b91864acedebd9f1ac11c03a661fa25ee02b9e3e6d8639030c087`; `patchset_id=sha256:b76ed9c948b43093af944171a4ee7349fc2490b841fab5b2b876810be22f81a3`; manifest SHA-256 `17012e33b9f4a4753347037003548c9ac3f2caf1c6dc4dc346e6b3cdfe1b5a1a`. It is based on `gomlx/go-huggingface` commit `518e24069c7ac4f411db115fcf0f5f742ae317f6` with four immutable patches (BPE ignore-merges, Unicode whitespace splitting, AddedToken single-word behavior, and changelog), individually hashed in the manifest. B supplied this reproducible candidate as an out-of-tree local overlay. E used a temporary modfile replacement to that overlay for build and end-to-end validation; it is not committed. The tokenizer source candidate is not yet a published Go module. The PR remains a draft pending an owner-approved dependency path or upstream availability; no fork dependency is introduced here.

Tokenizer ID/mask and numerical parity gates were already passed by the prior handoff. This integration did not repeat model selection, runtime comparison, SIMD optimization, or tokenizer investigation.

## End-to-end scope and limits

End-to-end semantic indexing and semantic/hybrid CLI queries are verified on Darwin/arm64 only with local synthetic Markdown fixtures and the pre-provisioned pinned model. The metrics below are cold CLI process observations, not a relevance benchmark. Tensor runtime checks from the portability handoff on other release targets do not certify the CLI or model pipeline. Semantic/hybrid CLI operation on Darwin/amd64, Linux/amd64, Linux/arm64 and Windows/amd64 remains unsupported/unverified for this slice. Windows/arm64 and other OS/architecture pairs are outside the configured release matrix. No cross-platform E2E claim is made.

The semantic index is additive to the existing SQLite FTS index. Search hydrates selected evidence and source ranges from the captured managed Git snapshot. Hybrid retrieval uses the A handoff's correction: candidate pool up to `min(2*limit,100)` per arm; truncation includes unique candidates removed after fusion; semantic evidence does not inherit lexical excerpt anchors or matched-term provenance when the spans differ.

## Verification and footprint

Verified on Darwin/arm64 with Go 1.27.5, `CGO_ENABLED=0`, `GOEXPERIMENT=simd`, and the temporary modfile replacement to the immutable tokenizer candidate:

- `go test ./... -count=1` passed; `internal/awl` completed in 433.770s. Focused new adapter/CLI tests and both A RRF regressions also passed.
- Built the real CLI with `go build -ldflags '-s -w' -o /tmp/awl-semantic-e ./cmd/awl`. `go version -m` reports `go1.27.5-X:simd`, `CGO_ENABLED=0`, `GOARCH=arm64`, `GOOS=darwin`, and the verified base revision `98e6cc54740e59ad9a750c505352c37f91fc907d`.
- A fresh temporary source Git project with three synthetic Markdown documents indexed successfully: lexical and semantic checkpoints both `current`, three Goldmark sections and three semantic passages. The same pinned local model directory was used for every CLI invocation. Offline environment flags were set (`HF_HUB_OFFLINE=1`, `GOPROXY=off`, and loopback HTTP proxy endpoints); no model was downloaded.
- Fresh CLI process timings measured with `/usr/bin/time -l`: semantic index refresh **1.109s**, semantic query **0.795s**, and hybrid query with `--limit 1 --related --context-bytes 8000` **1.103s**. These include model file validation and local session initialization. A fresh lexical baseline query for `transaction` also returned the expected original Markdown hit; FTS5 returned the same section.
- Peak RSS was **1,387,413,504 bytes** for indexing, **1,382,907,904 bytes** for semantic search, and **1,383,546,880 bytes** for the focused hybrid/graph/context search (about 1.29 GiB). These are substantial measured costs of this concrete model/runtime stack.
- Stripped Darwin/arm64 CLI binary size: **49,388,258 bytes** (about 47.1 MiB), built with the repository's `-s -w` release flags.
- The hybrid `transaction` query fused the original `Notes/atomic-index.md` passage and added `Notes/recovery.md` through its explicit Markdown link; context assembly stayed within the 8,000-byte budget. Semantic/hybrid JSON parsed as a single stdout response. GoMLX wrote a dynamic-shape execution warning to stderr, retried with concrete input shapes, and completed inference successfully.

Each latency is a new CLI process without a daemon. The OS page cache was not explicitly evicted; these numbers are cold-process timings, not guaranteed disk-cold readings. They describe one synthetic corpus and one validated machine. They do not measure retrieval quality, production capacity, or other platforms.
