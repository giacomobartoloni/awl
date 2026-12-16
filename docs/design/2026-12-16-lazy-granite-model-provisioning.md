# Lazy Granite model provisioning

Status: implemented in draft PR #46, stacked on draft PR #43. Not merged or released.

## Decision

An explicit semantic operation provisions its model from the public Hugging Face Hub when the pinned snapshot is missing from the AWL-owned local cache. Semantic indexing, semantic search, and hybrid search can trigger this behavior. Lexical commands remain model-independent and make no model request.

The first supported model remains IBM Granite Embedding 97M Multilingual R2 at immutable revision `d0638e6c9b1f30388df3fd3187951b547c422883`. AWL downloads only the ten files in the embedded artifact manifest. The existing SHA-256 verification runs before Hugot loads the local model. A supplied `--model-dir` selects a local snapshot and bypasses the AWL cache and download path.

Downloaded files use a cancellable HTTP client and an AWL-owned cache under the operating system user cache directory at `awl/models/<model-id>/<revision>`. The Go `os.UserCacheDir` location honors `$XDG_CACHE_HOME` on Unix, uses `~/Library/Caches` on macOS, and `%LocalAppData%` on Windows. Each artifact is streamed to a temporary file in its destination directory. AWL checks the manifest SHA-256 before atomically publishing the file. The default request sends no `HF_TOKEN` credential. HTTPS is required for public Hub and redirect URLs. Per-artifact and total cache limits are 1 GiB and 2 GiB. Download status goes to stderr, leaving JSON stdout available for machine-readable responses.

The downloader boundary accepts a model ID, an immutable 40-character commit revision, and a manifest file list. This provides a reusable artifact-acquisition path for future model adapters. Granite is still the only supported runtime profile. This increment does not add a model selector, model registry, alternate runtime, or latest-revision behavior.

## Network and offline behavior

- Network access is possible only when the user explicitly selects semantic or hybrid behavior and the complete pinned snapshot is absent from the cache.
- A complete cached snapshot is used without contacting the Hub. Its files are still checked against the embedded SHA-256 manifest before model load.
- If `HF_HUB_OFFLINE=1` is set and the snapshot is incomplete or absent, AWL fails with `SEMANTIC_MODEL_UNAVAILABLE` without attempting a request.
- A failed download or hash mismatch does not trigger a different model, unpinned revision, lexical fallback, or implicit index refresh.
- Search never refreshes semantic or lexical indexes. Semantic index refresh remains a separate explicit `index --refresh --semantic` operation.
- Download and model provisioning receive a 30-minute cancellable timeout. Existing indexing and Git-search paths keep their own operation limits.

## TokenSave research

The requested `aovestdipaperino/tokensave` repository now identifies itself as a signing relay and release mirror and points to `tokensave-dev/tokensave-cli` as the project home. The current design document describes a code graph in SQLite and an FTS5/BM25 retrieval path with agent-supplied keyword expansion. It does not provide the local embedding model acquisition/runtime flow relevant to AWL's semantic branch.

The transferable operational idea is to verify downloaded artifacts before using them. TokenSave's mirror maintains release archives and checksums for its binary update route. AWL applies that general principle to a different object: model files pinned to an immutable Hub revision and checked against the repository's existing embedded SHA-256 manifest. TokenSave's search architecture is not treated as an AWL model or runtime requirement.

## Risks and rejected alternatives

- Requiring `hf` installation or a manual download leaves the common first-use path dependent on operator tooling. Rejected for this increment.
- Downloading the latest model revision makes embeddings and index profiles unstable. Rejected.
- Downloading on ordinary search/index inspection would create surprising network access. Rejected. Only semantic mode selection can provision.
- A public `--model` selector now would imply a supported model contract and compatible tokenizer, pooling, dimensions, and profile identity. Deferred until another model has passed those gates.
- Reusing the Go Hugging Face cache downloader would create symlinks that are unreliable on Windows without symlink privileges. AWL keeps its own cache to preserve the existing Windows target.
- Automatically deleting damaged entries from a shared model cache could affect other tools. Rejected. AWL fails closed and leaves repair to the operator or a verified `--model-dir`.

## Verification contract

Tests cover a synthetic local HTTP download, offline cache reuse, corrupted cache rejection without network access, an offline cache miss, required manifest hash verification, and semantic CLI use with and without `--model-dir`. Existing native semantic integration continues to provision a pinned test model and run inference offline. CI for this PR must validate the changed Go code and documentation before the branch is marked ready.
