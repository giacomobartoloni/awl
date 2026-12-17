# AWL retrieval evaluation

Experimental developer tooling, not a public AWL command, production quality gate, or benchmark leaderboard. It exercises the actual binary against synthetic fixtures and pinned public data. It does not choose a search engine. See [ir-measures](https://ir-measur.es/en/latest/getting-started.html) for standard IR metrics.

## Synthetic smoke

From the repository root with Go 1.27.5 or later, Git and Python 3.11+:

```sh
go build -o ./bin/awl ./cmd/awl
python3 -m venv benchmarks/.venv
benchmarks/.venv/bin/python -m pip install -r benchmarks/requirements.txt
cd benchmarks
.venv/bin/python -m unittest discover -s tests -v
.venv/bin/python run.py --awl ../bin/awl --out results/smoke-001
```

The runner accepts only an explicit executable and a fixture directory; it creates a fresh isolated source Git repository, private HOME/XDG directories and explicitly located managed store, uses public init/create/read/ls/index/search commands, and deletes only its own temporary directory. No remote, no network in the runner, no writes to the actual project. It assumes a trusted AWL executable and fixture; this is not an OS sandbox. Dependency installation needs network or predownloaded wheels. Output directory must not already exist. Any failed subprocess, unexpected revision, invalid excerpt or context-budget violation fails the run; raw prior records may remain, no success summary is written.

## Corpus and protocol

The versioned eight-document synthetic fixture separates original Markdown (including CRLF, UTF-8, an explicit link and historical distractor), fixed query terms and gold source lines. Six answerable queries and one no-gold case. The relation case requires two documents; the phrase case spans two physical lines. Gold is author-written, not independent review or a representative workload. All arms use the same terms, snapshot, limit=20 and no query expansion. The six modes are literal, sections, ranked, full-text, FTS5, FTS5+related. No gold labels enter AWL's managed store. Document relevance is binary, projected from gold spans; deduplicate paths in emitted order, append related paths after direct ones, preserve direct-only metrics separately. Recall@5, P@5, RR@5 and nDCG@5 use ir-measures, including zero scores for empty positive queries. A raw limit of 20 passages plus related items is not identical to 20 unique documents. No-gold cases are excluded from positive metric means and reported as returned hits, not answer abstention.

Evidence recall counts complete gold line byte intervals covered by the union of verified original excerpts (one-based physical line and byte offset, no credit for a heading/path label or merely finding the right document). A gold interval excludes CRLF/LF. Evidence metrics use all returned passages, not top five documents; complete evidence and redundant byte counts are separate. Overlapping spans are merged only for scoring, not to simulate an agent's actual context. The two additional FTS5 context calls check decoded UTF-8 context byte budget and snapshot; raw composed text lacks a structured source-span manifest, so no claimed context evidence recall or ranking metric. Do not regex-parse arbitrary Markdown as trusted provenance. Future context comparison needs explicit span representation or a rigorously constrained adapter.

## Outputs and interpretation

manifest.json records binary/fixture hashes, versions, snapshot, index rows and refresh time, arms and budgets; qrels.tsv is standard four-column TREC qrels; runs.jsonl records every query/arm response and metrics, summary.json reports aggregate/per-query standard metrics, mean evidence recall, complete cases, negative hits, median observed CLI latency and payload. The six ranking arms yield 42 observations; two context arms add 14. Single observation per combination, rotated order; no p95, RSS, token count, cold/warm or throughput claim. Timing includes process startup and Git validation, not just SQL. Managed fixture imports are excluded from query timing. Record dependency versions/environment before treating results as reproducible; top-level dependency pinned, transitive versions not locked yet. Generated corpora and results excluded under data/ and results/.

## Next gates

Public corpus adapters only after data access/license checks and pinned source versions. Preserve source IDs, query/gold separation, exact source coordinates and freeze adapter before measuring held-out cases. First candidates recall-eval and LongMemEval-S; BRIGHT technical subsets later. A Markdown adaptation is not an official leaderboard result. Add a separate scalable ingestion/load experiment and repeated timings (100/1k/10k/50k docs, RSS, disk, refresh and audit-only costs), not thousands of create commands in routine CI. Consider the existing CLI apply contract for controlled large import. Compare fixed-term retrieval before separate query expansion; retain the old ranking controls and QMD alternative until measured evidence. Do not touch the private November pilot or use LLM judging in this stage. No product dependency or runtime feature introduced.

## Public experiment: recall-eval `funes-memory`

This is a local, exploratory adaptation of the public [`huggingface/recall-eval`](https://huggingface.co/datasets/huggingface/recall-eval) release, pinned to commit `dde312766314aa0e9b52a0066cad8b7bb8a21533`. The pinned release README declares Apache-2.0 for the questions, session lists and code, and Apache-2.0 for `funes-memory/traces.parquet` from `huggingface/funes-memory`. Check the notice when acquiring the corpus. AWL does not commit or redistribute transcripts, prepared Markdown, questions, or raw observations. The upstream project reports that `funes-memory` was used to tune Funes; results are not an independent holdout or an official benchmark submission.

The adapter verifies fixed SHA-256 values for the dataset, baseline, and scorer files and requires a local `REVISION` sidecar. It never downloads data. To acquire the exact files in a fresh local environment, install the official [Hugging Face Hub CLI](https://huggingface.co/docs/huggingface_hub/guides/cli) and download the pinned revision:

```sh
hf download huggingface/recall-eval \
  README.md baseline.py score.py \
  funes-memory/questions.jsonl funes-memory/sessions.jsonl funes-memory/traces.parquet \
  --repo-type dataset \
  --revision dde312766314aa0e9b52a0066cad8b7bb8a21533 \
  --local-dir benchmarks/data/recall-eval
printf '%s\n' dde312766314aa0e9b52a0066cad8b7bb8a21533 \
  > benchmarks/data/recall-eval/REVISION
```

The downloaded files are ignored by Git. A local `SHA256SUMS` sidecar is optional; when present it must list exactly the three data files. Run the pinned adapter tests and prepare the deterministic corpus with Python 3.13, `uv`, and the repository's Go toolchain:

```sh
cd benchmarks
mise x go@1.25.0 uv@0.13.15 -- uv run --no-project --python 3.13 \
  --with-requirements requirements-public.lock -- python -m unittest discover -s tests -v
mise x go@1.25.0 uv@0.13.15 -- uv run --no-project --python 3.13 \
  --with-requirements requirements-public.lock -- python prepare_recall_eval.py \
  --dataset-root data/recall-eval --out data/recall-eval-prepared-v1
```

Build an explicit AWL executable from this checkout, then run the public experiment from `benchmarks/`:

```sh
cd ..
mise x go@1.25.0 -- go build -o /tmp/awl-recall-eval ./cmd/awl
cd benchmarks
mise x go@1.25.0 uv@0.13.15 -- uv run --no-project --python 3.13 \
  --with-requirements requirements-public.lock -- python run_recall_eval.py \
  --awl /tmp/awl-recall-eval \
  --dataset-root data/recall-eval \
  --prepared data/recall-eval-prepared-v1 \
  --out results/funes-memory-v1-clean
```

`requirements-public.lock` pins the existing `ir-measures` dependency and PyArrow plus their transitive dependencies with hashes. The preparation uses PyArrow's Parquet reader only; it does not install Hugging Face Datasets or make network requests. To regenerate the lock after an intentional dependency change, edit `requirements-public.in` and compile it for Python 3.13 with hashes.

### Representation and query policy

The pinned release contains 139 sessions, 38,703 messages, and 240 questions. One Markdown document represents each session; every source message is a section with an empty heading and a tilde fence. The fenced body bytes exactly reproduce the upstream baseline's `text_of(message)` output. A machine-readable source map preserves session/message identities, roles, trace position/time, body byte ranges, and hashes. Gold annotations, questions, quotes, prompts, filenames, and source metadata are kept outside the indexed corpus. All session documents were measured below AWL's 4 MiB structural parser limit.

The query adapter keeps technical compounds such as paths, versions, and hyphenated identifiers first, then appends unique tokens from the pinned upstream baseline tokenizer in sorted order. It case-folds only for deduplication and caps the result to AWL's 16 terms and 256 UTF-8 bytes per term. Every original question, candidate term, selected term, and discarded term is recorded outside the corpus. No answer, annotation, retrieval result, or model is used to form a query.

The official `score.rank` function is reused from the hash-verified scorer, scoring alternative gold messages with OR semantics among the first eight AWL hits. Ordinary session-level qrels are emitted only when all alternatives for a query refer to one session; cross-session alternatives are excluded from those `ir-measures` aggregates. AWL-specific evidence measures map exact returned source bytes back to original messages. Generated headings, fences, paths, and provenance headers earn no message evidence credit. Context evidence is scored only after exact byte-for-byte reconstruction of AWL's context output; its density denominator includes the full context headers and separators.

The protocol is frozen in [`recall-eval-protocol.md`](recall-eval-protocol.md) before any public-corpus retrieval. It compares five supported arms on a deterministic, stratified 30-question subset; FTS5 also runs once over all 240 questions. Six fixed questions receive three timing observations per arm, and two context budgets (2,048 and 8,192 bytes) run on the comparison subset. `fts5-related` is reported as not applicable because this corpus contains no AWL relations; the adapter does not invent links. Failures remain explicit and are excluded from successful-query metric denominators. A failed index/count/source/revision invariant stops the run before retrieval.

`manifest.json`, `qrels.tsv`, `runs.jsonl`, `run-steps.jsonl`, and `summary.json` record provenance, environment, commands, revisions, timings, raw responses, metrics, and failures. Raw observations may contain transcript excerpts, so keep `benchmarks/results/` local and ignored. Share only aggregate summaries that do not reproduce source text. The run measures end-to-end CLI latency, including process startup and Git validation; it does not claim cold-cache latency, peak RSS, or token counts. Conversation history, Markdown adaptation, the 16-term query cap, message-level gold without reliable byte spans, upstream benchmark tuning, correlated questions, incomplete relevance judgments, different returned payloads, and runtime variability limit interpretation. These results guide later experiments; they do not justify product changes by themselves.

The aggregate report with the frozen protocol, final clean-run results, misses, runtime costs, and limitations is in [reports/recall-eval-funes-memory-v1.md](reports/recall-eval-funes-memory-v1.md). The runner does not resume a failed run; use a new `--out` directory for a fresh execution. Raw observations may contain transcript excerpts, so keep `benchmarks/results/` local and ignored.
