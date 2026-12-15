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
