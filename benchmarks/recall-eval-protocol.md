# recall-eval `funes-memory` protocol

**Protocol ID:** `funes-memory-awl-v1`  
**Status:** frozen before any AWL retrieval run on the public corpus  
**Dataset revision:** `dde312766314aa0e9b52a0066cad8b7bb8a21533`

This is a developer experiment. It is not an official recall-eval submission, an independent holdout, a product quality gate, or evidence that one retrieval architecture is generally superior.

## Dataset provenance and use

The selected source is the `funes-memory` subset in [`huggingface/recall-eval`](https://huggingface.co/datasets/huggingface/recall-eval), pinned to commit `dde312766314aa0e9b52a0066cad8b7bb8a21533`. The release README declares Apache-2.0 for the questions, session lists and code, and Apache-2.0 for `funes-memory/traces.parquet` from `huggingface/funes-memory`. Recheck the upstream notice when acquiring the files. AWL does not redistribute transcripts, questions, or raw results.

The dataset acquisition is stored under the ignored `benchmarks/data/recall-eval/` directory. The adapter requires a local `REVISION` sidecar containing the exact pinned commit; `REVISION` and `SHA256SUMS` are local provenance sidecars, not files from the Hub revision. If a local `SHA256SUMS` exists, the adapter checks it against the pinned values. Independently of either sidecar, it requires every data/code hash below to match and records all actual hashes in its manifest. It must not download or change the acquisition.

The pinned files used by the adapter are:

| File | SHA-256 |
|---|---|
| `README.md` | `389f0fa04b1b5d5cbffbb8b4141d024159a09167c2e712b52ef6e1096806141c` |
| `funes-memory/questions.jsonl` | `d9e26fac2d93baafdbc4549d826dacc6b0c8d5dfcd9171f8d23fd6d66ed3901a` |
| `funes-memory/sessions.jsonl` | `b7bd3a719929f1a75cbf1029961879f9a627cd1d338604107572f36636d57db7` |
| `funes-memory/traces.parquet` | `c5cebd1956f0cdc98c388fa0380fec6821b3b864439c0c829e8c57757134ec1d` |
| `baseline.py` | `c276050b16ea0c3eeed58258509548891f6d9fc811428d6cb127c9416f21d62b` |
| `score.py` | `9a1bf21ada9b387b62715d28a3ca5a2fae5055e49bb53b7ba93a128eed47adb5` |

The release has 139 sessions and 240 English questions in one evaluation file; it does not publish an independent development/holdout split for `funes-memory`. There are 38,703 messages. All 240 questions have gold references. Gold references are alternative answer-bearing messages (OR), not a checklist requiring every listed message. Forty-four questions have alternatives across more than one session. The upstream author reports using `funes-memory` to tune Funes; public results are therefore subject to benchmark contamination and are exploratory.

The upstream evaluator is reused by its pinned `score.rank` function. It scores the first eight hit groups; a group counts if it shows any gold `(session_id, message)` reference. It reports hit@1, hit@5, found@8 and MRR. Its `quote` field is a reading aid, not a reliable universal byte-span annotation: it is not an exact prefix of the official message text for every question, so it is excluded from evidence scoring.

The upstream lexical baseline represents a message as truthy `reasoning_content`, `content`, and tool-call function `name`/`arguments`, joined with LF; dictionary arguments use the upstream Python `json.dumps(value, ensure_ascii=False)` serialization, preserving the decoded dictionary insertion order and Python default separators. Its tokenizer lowercases and splits words, with overlapping bigrams for CJK runs. The baseline ORs its unique terms and returns eight message hits. The adapted AWL run does not claim to reproduce the upstream BM25: AWL accepts at most 16 literal query terms, uses different FTS tokenization/ranking, and returns source excerpts. The official scorer is reused for the gold OR/rank semantics, not to label AWL output as an official baseline result.

## Frozen representation

Use one Markdown document per source session and one section per source message. This keeps 139 documents while preserving all 38,703 original message identities as structural retrieval units. The measured largest source session text is 1,570,456 UTF-8 bytes; the generated document must be measured and rejected if it reaches AWL's 4 MiB structural parser limit. Do not partition sessions or change boundaries based on gold labels or retrieval results.

Each generated session file has a deterministic, SHA-256-derived path so source IDs cannot become paths. For each message, append an empty ATX heading (`##`), then a tilde-fenced block containing exactly the upstream baseline message text. Choose the fence length as one greater than the longest run of tildes in that message (minimum three). Append one LF before the closing fence only when the original text does not end in LF. This keeps arbitrary Markdown, headings, links, prompt text, and tool output inside literal code blocks; it avoids interpreting message content as adapter structure. Preserve CR, NUL, Unicode and chronological array order. Do not sort messages by timestamps; timestamps can be non-monotone.

The body bytes inside each fence must exactly equal the UTF-8 bytes of the upstream baseline's `text_of(message)` result. The source map records the session ID, zero-based Parquet row and message positions, original message role, trace role/sequence/timestamp when present, canonical source-message hash, derived-text hash, generated path, exact generated body byte range, generated line range and original-text byte range `[0, len(text))`. Message and trace array lengths and positional alignment must be validated. The question, `prompt`, gold labels, quote, filenames, roles, timestamps, tool metadata, and source-map fields are not imported into AWL.

Gold alternatives and queries are stored in separate generated JSONL files. Only `corpus/**/*.md` is imported. The adapter verifies every question/session/message reference, rejects duplicate IDs and invalid paths, and fails closed on unknown record shapes or hash mismatches.

## Frozen query policy

Keep each original question unchanged in `prepared-queries.jsonl`. Extract technical compounds first using the fixed regular expression `(?<![A-Za-z0-9_])[A-Za-z0-9]+(?:[-._/\\][A-Za-z0-9]+)+(?![A-Za-z0-9_])` for identifier/path/version-like terms, preserving their original spelling and source order. Then add unique tokens from the pinned upstream baseline tokenizer in its sorted order. Deduplicate using Unicode case-folding, discard blank/over-256-byte terms, and retain the first 16 terms in this ordered list. No IDF, stop-word list, stemming, answer text, gold reference, retrieval output, or model is used. Record the full candidate-term list, the selected terms and any discarded terms for every question. This prioritizes recognizable compound identifiers within AWL's 16-term limit while keeping the transformation deterministic.

The initial dataset check found that 74 of 240 upstream question token lists exceed AWL's 16-term limit (maximum 25). The cap is an explicit AWL interface constraint, not a benchmark-specific tuning parameter.

## Frozen retrieval design

All supported arms use the same prepared query, explicit managed snapshot, and `--limit 8`:

| Arm | Command mode | Workload |
|---|---|---|
| `literal` | default | 30-question comparison sample |
| `sections` | `--sections` | 30-question comparison sample |
| `ranked` | `--ranked` | 30-question comparison sample |
| `full-text` | `--full-text` | 30-question comparison sample |
| `fts5` | `--fts5` | all 240 questions; same 30 are the comparison arm |
| `fts5-related` | `--fts5 --related` | not applicable: the source supplies no AWL relations; no links are generated from gold or message co-occurrence |

Select the comparison sample independently of AWL output: within each `kind`, sort by SHA-256 of `funes-memory-awl-v1\0` followed by the UTF-8 question ID, then take the first ten questions. This yields 30 queries across `decision`, `investigation`, and `verdict`. This is a deterministic descriptive subset, not a development or holdout set.

Run the 30-query comparison with arm order shuffled per query using `random.Random(20261214)`. Run FTS5 once for every remaining question in the same seeded shuffled question order. Then repeat only the six timing queries (the first two hash-sorted questions per kind) twice more for each supported arm, with a seeded shuffled arm order on each repeat. Thus latency has three observations per arm for six fixed queries; quality metrics use the first observation only. Record each raw duration, repeat index, query, arm, and order. The sample is too small for a reliable p95; report median and p90 descriptively and retain raw times. Do not call any observation cold-cache.

Run context assembly for the 30 comparison questions at 2,048 and 8,192 byte budgets. Reconstruct the expected context blocks from the paired FTS response and the exact AWL block rules, apply the same duplicate and byte-budget behavior, and require byte-for-byte equality with AWL's returned context plus matching counters before scoring it. Only then map included excerpt coordinates back to original message text. Do not parse the composed context with a regular expression. Report context evidence coverage separately from raw candidate coverage.

## Gold semantics and measures

The primary message-level outcome for each successful query is the pinned scorer's OR result over the first eight AWL hits. A hit group contains only original message identities whose non-whitespace original message bytes intersect the returned source excerpt; path, heading, fence, provenance header, or generated metadata alone receives no credit. Keep hit groups and order exactly as AWL emitted them. This is a source-mapped adaptation of the upstream scorer, not an official benchmark submission.

Also measure, separately:

- Source-mapped session discovery: deduplicated session IDs in emitted order, credited only where excerpt bytes overlap original message text.
- Gold alternative visibility: whether any annotated message has original non-whitespace bytes in a returned excerpt.
- Best-alternative non-whitespace source-byte coverage: for each gold message, the fraction of its non-whitespace UTF-8 bytes included in returned original-source spans; choose the maximum across the OR alternatives.
- Complete gold message delivery: whether one entire alternative message body was returned byte-for-byte.
- `excerpt_bytes`: the sum of UTF-8 bytes in all returned excerpts, counting duplicates. `unique_original_source_bytes`: the union of excerpt intersections with original message bodies, including whitespace. `unique_non_whitespace_source_bytes`: the union count for UTF-8 bytes belonging to code points for which Python `str.isspace()` is false. `redundant_or_generated_bytes` is `excerpt_bytes - unique_original_source_bytes`; it includes repeated excerpts and adapter delimiters. `evidence_density` is `unique_non_whitespace_source_bytes / excerpt_bytes`; report `null` when the denominator is zero. Also record raw JSON response bytes and per-query latency.
- Context equivalents calculated only after exact context reconstruction succeeds. For context, use `context_bytes` (the full UTF-8 composed context, including provenance headers and separators) as the density denominator; compare it to the union of original-source body bytes. Report `null` for zero-byte contexts. Report covered byte ratios as `null` for a whitespace-only gold alternative, and retain its identity in the raw record.

The gold annotations identify messages, not answer-bearing source spans. Byte coverage is therefore a transparent delivery measure, not a claim that the returned fragment contains the answer. The release's quote field is not used as gold span evidence.

Delegate standard session-level Recall@5, Precision@5, RR@5 and nDCG@5 to `ir_measures` only for questions whose alternatives all point to exactly one unique session. The others have OR alternatives across sessions, which ordinary binary qrels would misrepresent as multiple simultaneously required relevant sessions. Keep that 44-query exclusion and denominator explicit. Use the actual emitted order after source-mapped session deduplication. Official message-level OR metrics are reported separately.

No-gold and abstention analysis is not applicable because all 240 questions have gold. Do not describe retrieved candidates as answers or claim answer abstention.

## Import, isolation and failure policy

Use the explicit AWL executable, public `apply` API in deterministic batches, `read`, `ls`, `index --refresh`, and `search`. Batch by both the 100-operation limit and a serialized JSON input ceiling of 7 MiB, below the CLI's 8 MiB request limit. Verify each batch response, then read every imported document back and compare exact bytes. Index only after the byte and document gates pass; require 139 documents and 38,703 sections. Measure preparation, import, byte verification, index build and retrieval separately.

Each run uses a new temporary source Git repository, explicitly located disposable managed store, isolated HOME/XDG directories and Git configuration, and no remote. No dataset string is executed, no URL in the corpus is fetched, and no external model or LLM service receives the corpus. Output directories must not exist before a run. Clean up only the runner's temporary directory. Capture and verify the managed revision before and after retrieval.

Use explicit subprocess deadlines. Record a timeout, nonzero exit, malformed JSON, unexpected CLI status, or unsupported resource limit as a failure observation with command identity and bounded diagnostics. Do not convert a failed query to a zero-relevance success. Stop on dataset/hash/source-byte/index/revision invariant violations. Summaries state attempted, successful and failed counts; metrics use only successful observations and report their denominators. For arm comparisons, additionally report the shared successful-query intersection.

## Environment and computational measurements

Record AWL binary version and SHA-256, repository commit, Go version, Git version, Python and dependency versions, OS and CPU architecture, Parquet/SQLite driver versions, dataset revision and hashes, document/source/index section counts, generated corpus bytes, import and index duration, managed/index storage bytes where observable, each query's end-to-end CLI duration, returned excerpt/context bytes, response bytes, failures and timeouts. End-to-end query time includes process startup and Git validation; corpus preparation, import, byte verification and index construction are separate. Do not claim peak RSS, token count, cold-cache latency, throughput, or production capacity from this experiment.

The existing smoke fixture remains unchanged. CI runs pure adapter tests and the existing synthetic CLI smoke; it does not download the public dataset or upload transcript-bearing artifacts. Public raw results stay in ignored local `benchmarks/results/` directories. Only methodology and aggregate, non-transcript summaries belong in Git.

## Interpretation limits

Discuss the following with every report: coding conversation histories differ from curated engineering worklogs; the Markdown adapter changes session/message document statistics; the 16-term query cap changes upstream query semantics; gold references are message-level alternatives without dependable spans; incomplete relevance judgments are possible; questions may be correlated; the upstream system was tuned on this benchmark; retrieval arms return different payload sizes; parser/time/resource limits can censor observations; and process/OS cache state varies. A public benchmark result is not independent confirmation of AWL quality, nor a reason by itself to change production retrieval.
