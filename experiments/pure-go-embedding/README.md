# Pure-Go Granite embedding spike

This nested Go module isolates Hugot v0.9.1 + GoMLX's Go backend from AWL's production module. It does not change `go.mod`, the CLI, or the MathBoard benchmark. The Go runner requires an already provisioned model directory and a pinned SHA-256 manifest; it has no model download path.

## Provision the model explicitly

Use the exact public Hugging Face commit below. Network access is needed only for this provisioning command:

```sh
MODEL_REVISION=d0638e6c9b1f30388df3fd3187951b547c422883
MODEL_DIR="${XDG_CACHE_HOME:-$HOME/.cache}/awl/pure-go-embedding/model-${MODEL_REVISION}"
hf download ibm-granite/granite-embedding-97m-multilingual-r2 \
  --revision "$MODEL_REVISION" \
  --local-dir "$MODEL_DIR" \
  LICENSE config.json config_sentence_transformers.json modules.json \
  sentence_bert_config.json special_tokens_map.json tokenizer.json \
  tokenizer_config.json 1_Pooling/config.json onnx/model.onnx
```

Both runners hash every listed artifact against [`testdata/model-manifest.json`](testdata/model-manifest.json) before loading it. The model weights and ONNX file stay outside the repository.

## Run offline

The reference environment is Python 3.12.16 with the exact pins in `reference/pyproject.toml` and `reference/uv.lock`:

```sh
uv sync --project reference --python 3.12.16 --locked
MODEL_REVISION=d0638e6c9b1f30388df3fd3187951b547c422883
MODEL_DIR="${XDG_CACHE_HOME:-$HOME/.cache}/awl/pure-go-embedding/model-${MODEL_REVISION}"

HF_HUB_OFFLINE=1 TRANSFORMERS_OFFLINE=1 HF_DATASETS_OFFLINE=1 \
  uv run --project reference --offline python reference/reference.py \
  --model-dir "$MODEL_DIR" --output "$MODEL_DIR/reference.json"

CGO_ENABLED=0 GOPROXY=off GOSUMDB=off GOMLX_BACKEND=go \
  go test ./...
CGO_ENABLED=0 GOPROXY=off GOSUMDB=off GOMLX_BACKEND=go \
  go build -trimpath -ldflags '-s -w' \
  -o "$MODEL_DIR/embedding-spike" ./cmd/embedding-spike

CGO_ENABLED=0 GOPROXY=off GOSUMDB=off GOMLX_BACKEND=go \
  HF_HUB_OFFLINE=1 TRANSFORMERS_OFFLINE=1 \
  "$MODEL_DIR/embedding-spike" \
  --model-dir "$MODEL_DIR" \
  --cases testdata/cases.json \
  --output "$MODEL_DIR/candidate.json"

uv run --project reference --offline python reference/compare.py \
  --reference "$MODEL_DIR/reference.json" \
  --candidate "$MODEL_DIR/candidate.json"
```

The output file flag is required because Hugot's GoMLX adapter writes its dynamic-shape fallback diagnostic to stdout. The ONNX reference uses only local files (`local_files_only=True`) and the CPU execution provider. Go module and Python package network access are disabled during inference.

## Embedding contract

The pinned model card and `1_Pooling/config.json` specify CLS pooling followed by L2 normalization. Hugot's feature-extraction default mean-pools rank-three tensors, so the spike selects `last_hidden_state[:, 0, :]` via `RunRaw` and normalizes with Hugot's existing `vectorutil.Normalize`; no generic pooling layer was added. The ONNX graph has one `last_hidden_state` output of width 384 and was exercised on the GoMLX Go backend. Its dynamic execution path fails on an `Add` broadcast involving dynamic axes, then retries with concrete shapes. Both batch and singleton results complete through that fallback.

## Compatibility result

The first eight English, Italian, code, Unicode, and empty-text fixtures matched the official tokenizer and ONNX CPU output within `atol=rtol=1e-4` and cosine `>= 0.99999`. This was a useful initial smoke check, not sufficient tokenizer coverage.

Supplemental fixtures show that the pinned Go tokenizer is not generally equivalent to the official tokenizer. The model's tokenizer JSON sets `ignore_merges: true`; GoMLX's pinned `go-huggingface` tokenizer does not implement that setting. For example, the official tokenizer encodes `Congratulations` as `[179934, 66304, 179938]`, while Go emits `[179934, 38768, 11777, 14301, 179938]`. Other tested differences include `Gujarati`, `@Autowired`, repeated/leading whitespace, NBSP, and a non-special added token.

The limit probe also finds opposite admission decisions: `Token\u00a0\u00a0word` followed by 32,763 copies of ` token` has 32,769 official tokens but 32,768 Go tokens. The Go guard therefore accepts an input over the official model limit. The regular all-ASCII overlong case is explicitly rejected by the Go guard, but that does not make the guard safe for arbitrary text.

The comparator includes these negative cases and must fail until the tokenizer used by Hugot produces exact IDs and masks for the pinned model. No production model dependency, semantic CLI, or default change is justified by this spike. Treat performance numbers below as exploratory measurements for the named short synthetic workload; they are not a compatibility or product-readiness claim.

## Recorded environment and measurements

Measured on macOS 15, darwin/arm64, Apple Silicon, 10 logical CPUs, Go 1.27.5. All inference runs used `CGO_ENABLED=0`, `GOMLX_BACKEND=go`, local artifacts, and Hugging Face offline flags. See the AgentWorklog activity for the exact run evidence and PR checks.

The initial 15-fixture run measured a 0.458 s Go model/session load, 410 ms first batch, 32.06 ms warm-single median (32.93 ms p95), and 37.0 documents/s for ten 15-document batches. Its runtime heap was 1.45 GiB after load and 0.89 GiB after warm inference; `/usr/bin/time -l` reported 1.51 GB maximum RSS. The stripped arm64 binary was 40,252,210 bytes. The ONNX Runtime CPU reference measured a 0.429 s load, 38.0 ms first batch, 3.10 ms warm-single median (4.74 ms p95), and 421.2 documents/s for the same 15 texts; maximum RSS was 1.47 GB. Both batch outputs were `[15,31,384]`. The Go timings include its dynamic-shape fallback and its embeddings differ for seven tokenizer edge cases, so the speed comparison is exploratory rather than a viable-product comparison.

## Follow-up verification (2026-12-15)

The original PR #40 binary's `go version -m` metadata has no `GOEXPERIMENT` setting and reports `go1.27.5`, not the SIMD experiment toolchain suffix. Paired Go 1.27.5, `CGO_ENABLED=0` builds on eight parity-passing fixtures show a strong SIMD gain, with the original negative tokenizer gate retained:

| Runtime/build | Cold model load | First batch | Warm single p50 / p95 | Batch docs/s | Peak RSS | Stripped binary |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| GoMLX, no SIMD | 0.424 s | 263.6 ms | 31.98 / 35.06 ms | 38.1 | 1.505 GB | 40,252,210 B |
| GoMLX, `GOEXPERIMENT=simd` | 0.397 s | 74.8 ms | 10.15 / 10.52 ms | 288.6 | 1.505 GB | 43,702,658 B |
| ONNX Runtime CPU | 0.352 s | 19.9 ms | 2.97 / 3.26 ms | 427.2 | 1.471 GB | Python runtime |

Each Go value is the median of three fresh processes; ONNX values are the median of three runs of the unchanged official reference. Runtime feature tests on the Apple Silicon host report active `darwin/arm64 SIMD NEON SME`, `IsNEONAllowed=true`, and `IsSMEAllowed=true`. The SIMD build is about 7.6x faster than no-SIMD Go on this workload, but remains slower than ONNX Runtime and still fails text compatibility.

Explicit buckets `[1,8,16,32]` and `[32,64,128,256,512]` were checked against 16 variable-length texts from 4 to 511 tokens. They did not improve the full batch (23.78 vs 23.91 docs/s) and reduced grouped microbatch throughput from 65.41 to 35.87 docs/s. Warm-single p50 rose from 6.55 to 7.76 ms; observed peak RSS rose from 2.442 to 2.544 GB. A 514-token text is rejected by the explicit sequence bucket cap of 512, so that small bucket configuration is not suitable for arbitrary model context lengths.

Tokenizer diagnosis isolates three independent differences in GoHuggingFace v0.4.49: `ignore_merges` changes the BPE result even when pre-token boundaries match; repeated NBSP changes the initial Split boundaries (`Token`, NBSP, NBSP+`word` officially vs `Token`, NBSP+NBSP, `word` in Go); and the Go added-token matcher ignores `single_word=true` for a non-special added token. NBSP once, thin/em/ideographic space, tabs, CRLF, and the tested unassigned Unicode noncharacter retain reference IDs. The full 16-case Go text run still reports 5 ID/mask mismatches, including the original word and punctuation boundary probes; the official near-limit case remains 32,769 tokens and Go admits it as 32,768.

The standalone webtyp tokenizer v0.4.4, configured from the exact pinned `tokenizer.json`, matches 13/16 targeted token-ID sequences and all tested pre-token boundaries. Its ignore-merges and Unicode whitespace behavior match, but it has no added-token matcher and fails the three actual added-token cases. It also silently drops a mapped byte symbol missing from the model vocabulary: U+00F4 in the U+10FFFF probe. The official tokenizer produces the same lossy sequence for this model because `byte_fallback=false` and no unknown token is configured. This is not a lossless-Unicode or drop-in Hugot solution.

Finally, the experimental runner passed the same `[16,12]` official ONNX `input_ids` and `attention_mask` tensors directly to Hugot's GoMLX `Model.RunTensors`, bypassing text tokenization. CLS pooling, L2 normalization, the unchanged comparator tolerances and ranking checks all pass (0/1,678 non-tied ordering flips). The overall comparator correctly remains negative because it also retains Go's failing near-limit tokenizer admission probe. This confirms numerical inference parity for shared tensors only; it does not establish text compatibility.

Hugot v0.9.1 calls `compute.NewWithConfig("go")`; `GOMLX_BACKEND` suffixes are not the effective configuration path for this adapter. Full build flags, source revisions, artifact hashes, upstream issue scope, run commands, CI statuses and report file locations are recorded in the linked AgentWorklog follow-up activity.

The Go binary links macOS system libraries/frameworks (`libSystem`, `libresolv`, CoreFoundation, Security); it did not link ONNX Runtime or CUDA libraries. The ONNX reference has its own native `libonnxruntime` dependency. `go version -m` confirms the Go binary was built with `CGO_ENABLED=0`.

## Native runtime portability verification (2026-12-15)

This follow-up keeps the text-tokenizer gate negative and verifies only tensor-level Granite inference through the existing Hugot v0.9.1 / GoMLX Go backend. The runner still requires an explicitly provisioned pinned model directory and verifies every artifact hash from [`testdata/model-manifest.json`](testdata/model-manifest.json); it performs no model download during inference.

Two official ONNX CPU reference tensor sidecars are committed for the portability suite:

- [`testdata/reference-tensors-short.json`](testdata/reference-tensors-short.json), shape `[15,31]`, generated from [`testdata/cases.json`](testdata/cases.json).
- [`testdata/reference-tensors-long-mixed.json`](testdata/reference-tensors-long-mixed.json), shape `[8,128]`, generated from [`testdata/cases-long-mixed.json`](testdata/cases-long-mixed.json), with active token lengths from 6 through 128 in one padded batch.

Both sidecars retain the pinned Granite R2 97M revision `d0638e6c9b1f30388df3fd3187951b547c422883`, official ONNX Runtime `CPUExecutionProvider` embeddings, CLS pooling, L2 normalization, and `maximum_absolute_difference_from_saved_reference=0.0`. Regenerate them with the pinned Python reference environment and the existing scripts, for example:

```sh
HF_HUB_OFFLINE=1 TRANSFORMERS_OFFLINE=1 HF_DATASETS_OFFLINE=1 \
  uv run --project reference --offline python reference/reference.py \
  --model-dir "$MODEL_DIR" --cases testdata/cases-long-mixed.json \
  --output "$MODEL_DIR/reference-long-mixed.json"
HF_HUB_OFFLINE=1 TRANSFORMERS_OFFLINE=1 HF_DATASETS_OFFLINE=1 \
  uv run --project reference --offline python reference/tensor_inputs.py \
  --model-dir "$MODEL_DIR" --cases testdata/cases-long-mixed.json \
  --reference "$MODEL_DIR/reference-long-mixed.json" \
  --output testdata/reference-tensors-long-mixed.json
```

`cmd/tensor-parity` now performs the same numerical checks in Go so native CI can run without Python: `atol=rtol=1e-4`, cosine similarity `>= 0.99999`, rank tie epsilon `1e-4`, unit-norm tolerance `1e-5`, and non-tied similarity ordering. It also records runtime OS/architecture, build metadata, backend description and active architectures, binary format and imported libraries, offline environment flags, cold model load, artifact verification time, first-batch inference time, total process time, peak RSS, and Go heap statistics. Optional `-verify-goos`, `-verify-goarch`, and `-verify-simd` flags make native platform expectations explicit without assuming universal SIMD activation.

[`.github/workflows/embedding-runtime-portability.yml`](../../.github/workflows/embedding-runtime-portability.yml) separates compile-time evidence from native execution. The cross-compile job builds all supported release targets from `.goreleaser.yaml` (`darwin/amd64`, `darwin/arm64`, `linux/amd64`, `linux/arm64`, `windows/amd64`) with `CGO_ENABLED=0` and `GOEXPERIMENT=simd`, capturing `go version -m` metadata; it does not run those binaries. The native matrix runs on real hosted runners for the same five targets: it explicitly downloads the bounded public pinned model files during the provisioning/build phase, builds the SIMD and no-SIMD fallback binaries, then disables network access (`HF_HUB_OFFLINE=1`, `TRANSFORMERS_OFFLINE=1`, `HF_DATASETS_OFFLINE=1`, `GOPROXY=off`, `GOSUMDB=off`, and an unreachable localhost proxy) for inference, feature-disabled fallback, and cancellation probes. Results and metadata are uploaded as artifacts; native runner evidence is recorded in the linked AgentWorklog activity rather than claimed from cross-compilation.

### Local darwin/arm64 evidence

Measured on the same Apple M4 host (Darwin 27.2.0, arm64, 10 logical CPUs) with Go 1.27.5, `CGO_ENABLED=0`, the pinned local model directory, and offline/proxy-blocked inference. The `GOEXPERIMENT=simd` build was compared with a runtime-feature-disabled variant (`GOMLX_GO_SIMD_NEON=0`, `GOMLX_GO_SIMD_SVE=0`, `GOMLX_GO_SIMD_SME=0`, `GOMLX_GO_SIMD_AVX2=0`, `GOMLX_GO_SIMD_AVX512=0`) and with the default no-SIMD fallback build.

| Build | Fixture shape | Active architectures | Load | First batch | Total | Peak RSS | Max abs error | Min cosine | Ordering checks |
| --- | --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `GOEXPERIMENT=simd` | `[15,31]` | `darwin/arm64 SIMD NEON SME` | 0.414 s | 92.3 ms | 0.668 s | 1.493 GB | 2.68e-7 | 0.99999999999865 | 1,363 / 0 flips |
| `GOEXPERIMENT=simd` | `[8,128]` | `darwin/arm64 SIMD NEON SME` | 0.414 s | 108.2 ms | 0.675 s | 1.493 GB | 1.79e-7 | 0.99999999999978 | 162 / 0 flips |
| `GOEXPERIMENT=simd`, specialized features disabled | `[15,31]` | `darwin/arm64 SIMD` | 0.405 s | 414.5 ms | 0.973 s | 1.493 GB | 3.58e-7 | 0.99999999999923 | 1,363 / 0 flips |
| No `GOEXPERIMENT` fallback | `[15,31]` | `darwin/arm64` | 0.401 s | 430.8 ms | 0.987 s | 1.492 GB | 4.17e-7 | 0.99999999999925 | 1,363 / 0 flips |
| No `GOEXPERIMENT` fallback | `[8,128]` | `darwin/arm64` | 0.415 s | 893.6 ms | 1.463 s | 1.491 GB | 3.91e-7 | 0.99999999999960 | 162 / 0 flips |

Build metadata reported `go1.27.5-X:simd` with `GOEXPERIMENT=simd` for the SIMD binary and `go1.27.5` for the fallback binary; both reported `CGO_ENABLED=0`. The darwin Mach-O imports only system libraries/frameworks (`libSystem`, `libresolv`, CoreFoundation, Security) and no ONNX Runtime or CUDA libraries. Every parity run succeeded offline with the committed fixtures.

Cancellation semantics were measured with `cmd/tensor-parity/cancellation_test.go` using the same reference tensors and long input shape `[8,128]`. A pre-canceled context was rejected in 0.001 ms. A 16.2 ms deadline and an explicit cancel fired during inference both returned the correct context error, but only after the synchronous GoMLX execution completed: 64.4 ms and 65.3 ms respectively, about 48-49 ms after the requested cancellation point (warm baseline 64.8 ms). The GoMLX/Hugot path is therefore not preemptible mid-inference in this version; callers can reject before starting and observe cancellation only at the execution boundary.

The negative text-tokenizer result above remains unchanged: these portability checks validate shared official input tensors and numerical inference only, not raw-text equivalence.

### Native CI evidence (all five release targets)

Run [`49571500934`](https://github.com/giacomobartoloni/awl/actions/runs/49571500934) on commit `5ca8bf5` completed successfully for the cross-compile job and all five native hosted-runner jobs (`darwin/amd64`, `darwin/arm64`, `linux/amd64`, `linux/arm64`, `windows/amd64`). Each native job provisioned the pinned public model through the explicit bounded curl step, built the binaries, and then ran every inference and cancellation probe offline with proxy blocking. All five platforms passed the committed `[15,31]` and `[8,128]` parity fixtures with SIMD, runtime-feature-disabled SIMD, and no-`GOEXPERIMENT` fallback builds: `numerical_parity=true`, `rank_order_consistent=true`, 0 ordering flips, and all errors far inside the unchanged `1e-4` / `0.99999` thresholds.

| Native runner | Active SIMD architectures | SIMD short / long first batch | SIMD features disabled short | No-SIMD short / long | Peak RSS | Worst max abs | Worst min cosine |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `darwin/amd64` | `darwin/amd64 SIMD AVX2` | 538.6 / 1,145.9 ms | 7,581.1 ms | 6,101.7 / 18,205.5 ms | 1.482 GB | 4.17e-7 | 0.9999999999989 |
| `darwin/arm64` | `darwin/arm64 SIMD NEON` | 267.7 / 698.2 ms | 1,622.7 ms | 1,857.0 / 4,039.8 ms | 1.488 GB | 4.17e-7 | 0.9999999999990 |
| `linux/amd64` | `linux/amd64 SIMD AVX2 AVX512` | 147.4 / 234.8 ms | 1,696.9 ms | 1,563.4 / 3,384.5 ms | 1.481 GB | 4.69e-7 | 0.9999999999985 |
| `linux/arm64` | `linux/arm64 SIMD NEON SVE` | 267.9 / 459.8 ms | 1,215.3 ms | 1,239.5 / 2,679.5 ms | 1.481 GB | 4.17e-7 | 0.9999999999990 |
| `windows/amd64` | `windows/amd64 SIMD AVX2` | 307.6 / 547.4 ms | 2,563.4 ms | 2,960.6 / 5,461.9 ms | 1.486 GB | 4.17e-7 | 0.9999999999989 |

Runtime feature-disabled builds reported only `<os>/<arch> SIMD` active, and fallback builds reported only `<os>/<arch>` with `go version -m` showing `go1.27.5` and no `GOEXPERIMENT`; SIMD builds reported `go1.27.5-X:simd` with `GOEXPERIMENT=simd`. All builds reported `CGO_ENABLED=0`. Linkage was system-only: ELF imported `libc.so.6`, `libdl.so.2`, `libpthread.so.0`; PE reported no dynamic C library imports; Mach-O imported system frameworks/libraries only. No ONNX Runtime or CUDA library was linked. Cold model load on CI ranged from 0.73 to 1.19 s for most SIMD builds (3.19 s on the first `darwin/amd64` process) and 0.71 to 2.61 s for fallback builds. Parity passed from byte-identical LF JSON fixtures on Windows after the experiment-local `.gitattributes` (`*.json text eol=lf`) fixed CRLF checkout hash mismatch.

Cancellation probes on all five native runners reported `interruptible=false` for inference in flight: pre-canceled contexts were rejected immediately (<= 0.02 ms), but deadline and explicit cancellation returned the expected context error only after the synchronous call completed, between 108 and 990 ms after the deadline and between 129 and 680 ms after cancellation. This confirms the same non-preemptible behavior observed locally across all supported platforms.
