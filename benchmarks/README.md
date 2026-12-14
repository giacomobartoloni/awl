# AWL retrieval evaluation — synthetic smoke

Experimental developer tooling, not a public AWL command, production quality gate, or benchmark leaderboard. This first increment exercises the actual binary and verifies the evaluation plumbing. It does not choose a search engine. See [ir-measures](https://ir-measur.es/en/latest/getting-started.html) for standard IR metrics.

## Run

From the repository root with Go 1.25, Git and Python 3.11+:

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
