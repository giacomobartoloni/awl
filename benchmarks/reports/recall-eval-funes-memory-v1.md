# Public retrieval evaluation: recall-eval `funes-memory` v1

**Status:** completed exploratory experiment; not an official benchmark submission, independent holdout, or product release.
**Protocol:** [`funes-memory-awl-v1`](../recall-eval-protocol.md), frozen before public-corpus retrieval.
**Execution date:** 2026-12-14.

## Question and scope

This experiment measures AWL's existing retrieval arms against the public `funes-memory` coding-agent conversation corpus. It tests whether lexical FTS5 retrieval finds annotated source messages more often than AWL's other supported modes, whether session retrieval is a useful proxy for message evidence, and how much evidence survives bounded context assembly. It does not change product behavior or establish that a retrieval architecture is generally superior.

The upstream project reports that `funes-memory` was used while tuning Funes. This corpus is therefore contaminated for independent comparison of systems developed with it. The result is a reproducible exploratory measurement on one public dataset.

## Dataset provenance and license

- Repository: [`huggingface/recall-eval`](https://huggingface.co/datasets/huggingface/recall-eval)
- Split/task: `funes-memory`
- Pinned Hub revision: `dde312766314aa0e9b52a0066cad8b7bb8a21533`
- License declared in the pinned README: Apache-2.0 for the listed dataset files, including `funes-memory/traces.parquet` from `huggingface/funes-memory`.
- The already-downloaded acquisition was verified locally against the pinned file hashes. No dataset download occurred during the experiment.
- No transcripts, prepared Markdown, questions, or raw observations are committed. Raw results remain in ignored `benchmarks/results/funes-memory-v1/` because they include transcript excerpts.

Pinned source hashes:

| File | SHA-256 |
|---|---|
| `README.md` | `389f0fa04b1b5d5cbffbb8b4141d024159a09167c2e712b52ef6e1096806141c` |
| `baseline.py` | `c276050b16ea0c3eeed58258509548891f6d9fc811428d6cb127c9416f21d62b` |
| `score.py` | `9a1bf21ada9b387b62715d28a3ca5a2fae5055e49bb53b7ba93a128eed47adb5` |
| `funes-memory/questions.jsonl` | `d9e26fac2d93baafdbc4549d826dacc6b0c8d5dfcd9171f8d23fd6d66ed3901a` |
| `funes-memory/sessions.jsonl` | `b7bd3a719929f1a75cbf1029961879f9a627cd1d338604107572f36636d57db7` |
| `funes-memory/traces.parquet` | `c5cebd1956f0cdc98c388fa0380fec6821b3b864439c0c829e8c57757134ec1d` |

The data contains 139 English coding-agent sessions and 38,703 messages, with 240 English questions: 77 decision, 85 investigation, and 78 verdict questions. Every question has gold evidence. There are 864 gold references; 169 questions have multiple alternative valid messages, and 44 have alternatives across more than one session. There are no no-gold questions. The upstream scorer accepts any gold alternative appearing among the first eight returned message groups and reports hit@1, hit@5, found@8, and MRR. The optional quote field is not used as gold or as a query source.

The pinned official scorer was executed from hash-verified source in memory. The official baseline's message extraction and tokenization rules were inspected and used by the adapter; its retrieval results were not rerun here.

## Representation and frozen protocol

The adapter creates one Markdown document per source session and one section per message. It uses the pinned official baseline's `text_of(message)` serialization, preserves source order, and records the mapping from generated UTF-8 byte ranges back to session ID, message index, role, trace position, and timestamp. Fence lengths adapt deterministically to each message's longest tilde run. Queries, gold labels, quotes, and adapter metadata are kept out of the managed corpus. No relationships are inferred from gold labels.

The 47,434,057 source-text bytes became 139 documents containing 47,898,539 UTF-8 bytes. The largest document is 1,587,712 bytes, below AWL's 4 MiB parser limit. The adapter was prepared twice and produced identical documents, mappings, evidence groups, and queries.

The frozen query adapter retains technical compounds first, then appends unique terms from the upstream tokenizer in deterministic order. It case-folds only for deduplication and caps the query at AWL's 16 terms and 256 UTF-8 bytes per term. The 30-query comparison has 10 questions from each gold kind. The five supported arms—literal, sections, ranked, full-text, and FTS5—share those queries, result limit 8, corpus, and managed revision. FTS5 also runs on all 240 questions. Six preselected questions receive three timing observations per arm. Context is evaluated at 2,048 and 8,192 bytes on the 30-query subset. FTS5 plus related documents is not applicable because the corpus contains no AWL relations.

The official OR message scorer is used for message-level metrics. `ir_measures` computes standard document-level metrics only for the 196 questions whose complete set of gold alternatives resolves to one session; cross-session alternatives are excluded from these qrels. AWL-specific evidence measures verify returned excerpts against original bytes and report the best alternative's non-whitespace byte coverage, complete-message delivery, and evidence density. Context evidence is calculated only after reconstructing the exact context bytes returned by AWL; the density denominator includes context headers and separators. Byte coverage indicates delivered overlap, not answer correctness.

## Retrieval results

All 30 comparison questions completed successfully on every arm. There were no failed observations. The table reports official message-level OR scores and, separately, standard session metrics. Session metrics use 24 eligible single-session questions in this subset.

| Arm | Message hit@1 | Message hit@5 | Found@8 | MRR | Session R@5 / nDCG@5 | Mean best-alternative byte coverage |
|---|---:|---:|---:|---:|---:|---:|
| Literal | 0.067 | 0.100 | 3/30 | 0.083 | 0.125 / 0.063 | 0.045 |
| Sections | 0.067 | 0.100 | 3/30 | 0.083 | 0.125 / 0.063 | 0.045 |
| Ranked | 0.067 | 0.100 | 3/30 | 0.073 | 0.167 / 0.081 | 0.041 |
| Full-text | 0.067 | 0.100 | 3/30 | 0.073 | 0.167 / 0.099 | 0.041 |
| FTS5 | 0.267 | 0.400 | 14/30 | 0.319 | 0.667 / 0.610 | 0.256 |

On the full 240-question set, FTS5 found an annotated message within eight hits for 104 questions (43.3%); hit@1 was 0.196, hit@5 0.371, and MRR 0.267. Counts by kind were 32/77 decision, 42/85 investigation, and 30/78 verdict questions. On the 196 single-session qrels, session Recall@5 was 0.816 and nDCG@5 was 0.688.

Within the paired 30-query subset, FTS5 found 11 cases missed by each other arm; no other arm found a gold message missed by FTS5. All four legacy arms found the same three cases. This is a result for the frozen adapter and sample, not proof that the legacy modes can be removed.

### Miss analysis

FTS5 missed 16 of 30 sampled questions. For eight, a gold session appeared in the returned top eight sessions but none of the annotated gold messages did. For the other eight, no gold session appeared in the top eight. This difference shows that retrieving the containing session is not equivalent to returning the relevant message evidence.

| Miss type | Question IDs |
|---|---|
| Gold session returned, gold message not returned | `q020`, `q021`, `q052`, `q109`, `q156`, `q176`, `q209`, `q240` |
| No gold session returned | `q025`, `q078`, `q101`, `q125`, `q155`, `q194`, `q216`, `q221` |

Ten of the 30 sampled queries reached the 16-term query cap; four of those are among FTS5's misses. That co-occurrence does not establish that the cap caused the misses. The next query-representation experiment should inspect these cases without tuning against a holdout.

## Context and delivered evidence

| Context budget | Message found@8 | Mean best-alternative byte coverage | Complete gold messages | Mean evidence density | Median actual context bytes |
|---:|---:|---:|---:|---:|---:|
| 2,048 | 10/30 | 0.162 | 1 | 0.617 | 1,611 |
| 8,192 | 13/30 | 0.234 | 2 | 0.656 | 7,482 |

For reference, the direct FTS5 excerpts on the same subset had 14/30 gold messages within eight hits, mean source-byte coverage 0.256, and three complete gold-message cases. These payloads are not byte-equivalent: context includes provenance headers and separators, while direct excerpt bytes do not. This experiment therefore verifies context evidence accounting and shows budget effects, but does not establish that context assembly reduces waste at equivalent delivered payload.

## Computational measurements

Measurements used the real AWL CLI on macOS 27.2.1 / arm64, Go 1.25.0, Git 2.54.0, Python 3.13.18, SQLite 3.55.0 in Python, and AWL's `modernc.org/sqlite` v1.58.0. Evaluation dependencies were `ir-measures` 0.4.3 and PyArrow 26.0.1. AWL binary SHA-256 was `08d0f1eecda46d4442a40b87ed94fc167a4fdecbc87cab6431d9618e1da06fe9`. The clean retrieval execution used repository commit `f233ec633c64c72c7ab5fba084d323f581e90a5c`.

| Operation / arm | Observations | Median ms | P90 ms |
|---|---:|---:|---:|
| Literal search | 18 | 5,998 | 7,015 |
| Sections search | 18 | 6,354 | 6,922 |
| Ranked search | 18 | 7,975 | 9,455 |
| Full-text search | 18 | 13,618 | 16,365 |
| FTS5 search | 18 | 327 | 452 |

Each timing arm covers six predetermined questions with three observations each; timing includes CLI startup and Git validation. The clean run followed an earlier complete attempt on the same host, so filesystem cache state may have been warm. These are end-to-end timings with uncontrolled cache state, not cold-cache or isolated index timings. No peak RSS or throughput claim is made.

The deterministic adapter preparation took approximately 3.37 seconds. AWL imported 139 documents in eight `apply` batches in 9.06 seconds; exact `awl read` verification covered 47,898,539 bytes in 13.03 seconds. FTS5 index construction covered 38,703 sections in 2.44 seconds. The recorded search-index footprint was 84,209,664 bytes and the managed Git store was 15,913,071 bytes. The managed revision remained unchanged throughout retrieval. The complete isolated run took about 28 minutes 29 seconds; ingestion, exact readback, and index construction are reported separately from per-query timing.

## Execution and finalization record

The final clean CLI run completed all 480 planned observations: 360 quality observations (including the full 240-query FTS5 pass), 60 timing observations, and 60 context observations. Every observation has status `ok`; all subprocess steps succeeded, and the final `awl ls` check confirmed the managed revision was unchanged. The pre-summary checkpoint recorded 480 rows and hashes for qrels, raw responses, and step records. The completed manifest also records hashes for all four result files.

A first execution on commit `81a90611964b9d67bc545c428059d649a558f65b` completed the same queries and retrieval operations but failed during summary aggregation because `_payload_aggregate` was not imported. The raw first-attempt files remain local and ignored under `benchmarks/results/funes-memory-v1/`; they are not the source of the final report because that run had no pre-summary checkpoint. Astra 6.3 recommended correcting the aggregation import and repeating the frozen protocol instead of retaining a bespoke one-off recovery path. The corrected runner and tests are in commit `f233ec633c64c72c7ab5fba084d323f581e90a5c`. The clean run was executed from 2026-12-14 13:59:57 UTC to 14:28:26 UTC in ignored `benchmarks/results/funes-memory-v1-clean/`.

Quality aggregates from the clean run exactly match the first attempt for all five comparison arms, the full-corpus FTS5 pass, and both context budgets. This is a useful consistency check under the same frozen protocol; it does not provide an independent replication because the data, machine, binary, and protocol are shared. The clean run's local output hashes are:

| Artifact | SHA-256 |
|---|---|
| `manifest.json` | `274712121d8bac65403fca6efa5511fb9e1541b733b74a83c6020641afbea291` |
| `qrels.tsv` | `8c3db341834536153844bb44e897aa9adf22804e05ed51c0a1330be741d9de12` |
| `runs.jsonl` | `d069c51b8e5be0fa5bfd11ef2691600ac7774a089901ee78f301e0668f3cddbd` |
| `run-steps.jsonl` | `285c03826a04da788c368fb13309012a3593266ab923d9240fc0f502e6e351e6` |
| `summary.json` | `ccc1ec13e342797645c3f2baf2481ed0c4bda708fe6a5961046dace8cc318ed4` |

The synthetic smoke fixture remains unchanged. The public dataset, prepared corpus, and transcript-bearing raw results are not tracked by Git. The protocol, adapter, clean raw output, and this aggregate report distinguish public-corpus execution from synthetic smoke and independent scientific validation.

## Threats to validity and next step

- Conversation histories are not curated engineering worklogs; the dataset is a domain and format mismatch for AWL's target product.
- Upstream use of this corpus to tune Funes means it is not an independent holdout.
- The one-session-per-document Markdown adapter and its generated headings/fences change document statistics and ranking behavior.
- Deterministic lexical query extraction is a separate experimental variable; 10/30 comparison queries hit AWL's term cap.
- Gold labels identify messages rather than exact character spans; source-byte coverage measures delivery overlap, not answer correctness.
- Multi-alternative judgments are handled as OR for official message scores, but session metrics omit 44 cross-session questions from the full set.
- Questions may be correlated within sessions, relevance judgments may be incomplete, and only 30 questions support the paired multi-arm comparison.
- Returned payload sizes differ by arm and context budget; timing varies and includes process startup.
- FTS5 plus related-document retrieval is not evaluated because no authentic AWL relations exist in this corpus.

The next increment should inspect the concrete missed-query IDs and compare query representation choices on a separately frozen development set, followed by an independent holdout or another suitable corpus. Do not change production retrieval based on this run alone. Keep the private November pilot and its protocol gate untouched.
