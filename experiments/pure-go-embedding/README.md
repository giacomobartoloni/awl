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

The final 15-fixture run measured a 0.458 s Go model/session load, 410 ms first batch, 32.06 ms warm-single median (32.93 ms p95), and 37.0 documents/s for ten 15-document batches. Its runtime heap was 1.45 GiB after load and 0.89 GiB after warm inference; `/usr/bin/time -l` reported 1.51 GB maximum RSS. The stripped arm64 binary was 40,252,210 bytes. The ONNX Runtime CPU reference measured a 0.429 s load, 38.0 ms first batch, 3.10 ms warm-single median (4.74 ms p95), and 421.2 documents/s for the same 15 texts; maximum RSS was 1.47 GB. Both batch outputs were `[15,31,384]`. The Go timings include its dynamic-shape fallback and its embeddings differ for seven tokenizer edge cases, so the speed comparison is exploratory rather than a viable-product comparison.

The Go binary links macOS system libraries/frameworks (`libSystem`, `libresolv`, CoreFoundation, Security); it did not link ONNX Runtime or CUDA libraries. The ONNX reference has its own native `libonnxruntime` dependency. `go version -m` confirms the Go binary was built with `CGO_ENABLED=0`.
