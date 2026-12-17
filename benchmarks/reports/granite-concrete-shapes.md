# Granite concrete input shapes

On 2026-12-17, AWL's pinned Granite model triggered Hugot's dynamic graph retry in all 30 measured CLI processes on main (`30ade80`). Selecting concrete shapes and padding before the first batch eliminated all 30 retries. The latency ranges overlap for every operation. This sample supports a cleaner startup, with no clear overall speedup.

## Numerical equivalence

`TestGraniteConcreteEquivalence` compares the default Hugot executor with AWL's concrete executor. Each row starts fresh sessions with the same verified Granite snapshot. The test compares each normalized 384-dimensional CLS vector in input order. The 11-passage case exercises an eight-passage batch followed by three passages.

| Passages | Largest absolute component difference | Lowest cosine similarity |
|---:|---:|---:|
| 1 | 0 | 1.000000000000000 |
| 3 | 1.04308128e-7 | 0.999999999999831 |
| 8 | 1.78813934e-7 | 0.999999999999751 |
| 11 | 1.78813934e-7 | 0.999999999999831 |

The acceptance limits are 1e-5 absolute difference and 0.999999 minimum cosine similarity. These results cover the multilingual fixtures in the test. The reference executor can print its expected retry during a verbose test run.

```sh
export CGO_ENABLED=0 GOEXPERIMENT=simd HF_HUB_OFFLINE=1
AWL_TEST_SEMANTIC_MODEL_DIR=/path/to/verified/snapshot \
  go test -count=1 -v -run '^TestGraniteConcreteEquivalence$' ./internal/awl
```

## Offline CLI latency

Apple M4, darwin/arm64, Go 1.27.5, Hugot v0.9.1, GoMLX v0.28.48. Both builds used the environment above and `go build ./cmd/awl`. Each timed operation started a fresh process with a populated model cache. Times include Git access, artifact verification, model startup and inference. OS caches were uncontrolled.

| Operation | Main median (range), ms | Concrete median (range), ms |
|---|---:|---:|
| Rebuild 24 passages | 1006.14 (982.32–1058.68) | 980.27 (967.41–1017.51) |
| Semantic query | 716.16 (708.95–735.62) | 724.28 (704.89–786.25) |
| Hybrid query | 717.83 (702.70–788.81) | 719.20 (707.11–729.17) |

To repeat, initialize an isolated AWL project and create `Notes/bench.md` from the following Python expression.

```python
"".join(f"# Section {i}\\n\\n" + "Restore the local journal after a failed write. " * (1 + i % 6) + "\\n\\n" for i in range(24))
```

For each command, run both binaries consecutively. Alternate which binary goes first each round. Discard one warm-up round, then record ten rounds using wall time from process launch through exit, capturing stdout and stderr separately. Both binaries use the same local index. Check for 24 rebuilt passages, nonempty query results and occurrences of `GoMLX: dynamic execution failed` on stderr.

```sh
awl index --refresh --semantic --rebuild --json
awl search --semantic --query 'restore journal' --json
awl search --hybrid --query 'restore journal' --json
```
