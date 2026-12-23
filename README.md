<div align="center">

# awl

### Shared, durable memory for coding agents.

A local-first CLI that keeps project decisions, failed attempts, and test results in Git-backed Markdown.

[![Release](https://img.shields.io/github/v/release/giacomobartoloni/awl)](https://github.com/giacomobartoloni/awl/releases/latest)
[![Homebrew](https://img.shields.io/badge/Homebrew-tap-FBB040?logo=homebrew&logoColor=black)](https://github.com/giacomobartoloni/homebrew-tap)
[![Go checks](https://github.com/giacomobartoloni/awl/actions/workflows/go.yml/badge.svg)](https://github.com/giacomobartoloni/awl/actions/workflows/go.yml)
![Active](https://img.shields.io/badge/status-active-brightgreen)
[![License: AGPL-3.0](https://img.shields.io/badge/license-AGPL--3.0-blue)](LICENSE)

[Install](#installation) · [Quick start](#quick-start) · [Search](#find-evidence) · [Agent skill](#use-with-coding-agents) · [Commands](#command-reference) · [Status](#project-status)

</div>

```sh
brew install giacomobartoloni/tap/awl
```

## Why awl?

When a new agent takes over a bug fix, the diff shows what changed. It may leave out which approach failed, which test caught the bug, or what still needs checking.

With `awl` (AgentWorklog CLI), you record those details in a project worklog. A later session can search for the failing test, open the original note, and check whether the finding still applies. People and agents can use the same Markdown from different tools.

- **Local by default.** Worklog changes go to a separate managed Git repository. The source checkout stays clean.
- **Shared on your terms.** Linked worktrees share one local worklog. A [configured AWL remote](#team-collaboration) enables automatic sync after document changes.
- **Selective by design.** You choose what to record and retrieve. AWL does not capture conversations or inject notes into a session automatically.

> [!IMPORTANT]
> Keep independent backups of the managed worklog. Git synchronization is fast-forward only and does not resolve divergent histories automatically.

## Quick start

[Install awl](#installation) and check `awl help search` if you are using an older release. Run the following examples from an existing, disposable source Git repository with a configured Git author name and email. The examples use a POSIX-compatible shell; see the PowerShell alternative below for creating the document on Windows.

### 1. Initialize the worklog

```sh
awl doctor
awl init
```

`init` infers the project slug; use `awl init --slug my-project` to set it explicitly. It creates a separate managed Git store and records the canonical binding under the source repository's Git common directory. It writes nothing to the source working tree and never edits `.gitignore`; `--no-update-gitignore` is accepted only as a deprecated no-op. It does not stage or commit source files. Initialize only when you intend to change project configuration.

### 2. Leave a handoff for the next session

This fictional login bug illustrates what to preserve. In a real worklog, record only checks you ran and omit credentials and private session content.

```sh
awl create Activities/fix-login.md --request-id fix-login-create-001 <<'EOF'
---
status: in_progress
---

# Fix login validation

## Goal
Reject expired tokens even when their signatures are valid.

## Findings
Checking the signature alone left TestExpiredToken failing.
After adding an expiry check, TestExpiredToken passed locally.

## Next step
Check the boundary case where expiry equals the current time.
EOF
```

PowerShell alternative (save the same Markdown as a UTF-8 file, then pass its path):

```powershell
awl create Activities/fix-login.md --input draft.md --request-id fix-login-create-001
```

The path is relative to the managed worklog, not the source working tree. `Activities/` and `status` are example conventions, not mandatory CLI schemas.

### 3. Resume from a test name

In a fresh session in the same project, start with the identifier you know. Literal search needs no index or model.

```sh
awl search --query "TestExpiredToken" --json
awl read Activities/fix-login.md --json
```

Search returns the worklog path, line, excerpt, and revision. Read the returned path and compare revisions. If they differ, repeat the search before relying on line numbers.

The note explains why checking the signature was insufficient. It leaves the equality case open. Check the current implementation and tests before reusing the fix. Record the boundary test result before marking the activity complete.

### 4. Close the loop

Suppose the boundary test passed in this fictional example. Replace the open step with the observed result, then update the status and read back the handoff.

```sh
printf '%s' '{"old":"## Next step\nCheck the boundary case where expiry equals the current time.","new":"## Verification\nTestExpiryAtCurrentTime passed locally. The token was rejected."}' |
  awl edit Activities/fix-login.md --input - --request-id fix-login-result-001
awl metadata set Activities/fix-login.md /status completed --request-id fix-login-complete-001
awl read Activities/fix-login.md
```

Check each command before continuing. If a write outcome is unclear, inspect the document first. Retry with the original request ID and identical payload.

## Use with coding agents

Expose two skills through your agent harness:

- [`awl-worklog`](skills/awl-worklog/SKILL.md) — when and why to use awl, AgentWorklog layout and naming (`YYYY/MM`, `Living/`, `Research/`), knowledge base conventions, relative Markdown links, guides and templates. Tell the agent to use it for all substantive work tracking.
- [`awl-cli`](skills/awl-cli/SKILL.md) — the CLI itself: search modes, reads, writes, metadata, recovery and sync.

Try this instruction in an initialized project.

> Before changing login validation, search the worklog for TestExpiredToken. Read the original note and compare it with the current tests. Tell me what still needs verification. After the change, update the note with the result, the source revision if known, and any remaining risk. Read it back. Keep the update local.

## Find evidence

Search covers committed Markdown in the local worklog. It does not search your source checkout or contact the worklog remote. Choose a mode based on what you remember.

| What you remember | Mode | Preparation |
| --- | --- | --- |
| A test name, error fragment, or exact wording | Literal substring (default) | None |
| A phrase such as `expiry check` | `--fts5` | Refresh the lexical index |
| The idea in different words | `--semantic` | Refresh the semantic index |
| Both wording and meaning | `--hybrid` | Refresh both indexes with a semantic refresh |

### Experimental SQLite FTS5 retrieval

On a locally initialized project, explicitly refresh the disposable Markdown index:

```sh
awl index --refresh --json
awl index --json
awl search --query "expiry check" --fts5 --json
awl search --query expiry --fts5 --related --context-bytes 8000 --json
```

Ordinary literal search matches case-insensitive substrings and does not require a model. Each FTS5 `--query` value is treated as one ordered token phrase after SQLite's tokenizer; repeated values are ORed. A phrase is not a bag of words or FTS query syntax. Queries accept 1–16 values, each at most 256 UTF-8 bytes; `--limit` is 1–100. Missing or stale indexes are rejected, not implicitly refreshed. Index updates never publish Git commits or synchronize documents. See the [design](docs/design/2026-12-13-sqlite-fts5-retrieval.md) and [scalability increment](docs/design/2026-12-14-indexed-retrieval-scalability.md).

### Experimental semantic and hybrid retrieval

The first run may download a model. Set `HF_HUB_OFFLINE=1` to prevent downloads. To try these modes, explicitly build the semantic index and try a query:

```sh
awl index --refresh --semantic --json
awl search --semantic --query "How do we reject old login tokens?" --json
awl search --hybrid --query "expiry check" --related --context-bytes 8000 --json
```

Semantic and hybrid search return ranked candidates, which can include historical or irrelevant material. Inspect the source excerpts and verify their applicability. Use literal or FTS5 search when you know the exact wording. Refresh the index explicitly after changing documents if it becomes stale.

In an interactive terminal, `awl index --refresh` shows document progress on stderr. With `--semantic`, it also reports model verification, downloads (bytes received and percentage when the size is known), passage extraction and embedding. Longer operations show an estimated time remaining when the total is known. With `--json`, progress stays on interactive stderr and stdout carries only the JSON response. Redirect stderr or set `TERM=dumb` to disable progress.

AWL uses concrete input shapes from the first Granite batch to avoid the GoMLX dynamic compilation retry. Existing v0.6.0 indexes remain compatible. See the [v0.6.1 release notes](docs/releases/v0.6.1.md).

Check the final `semantic_status` for the outcome. If managed Markdown changes during embedding, AWL rejects the outdated result with `INDEX_STALE`. Rerun `awl index --refresh --semantic` once writes finish.

Semantic retrieval uses IBM Granite Embedding 97M Multilingual R2 at a pinned revision. On the first explicit semantic or hybrid operation, AWL downloads the ten manifest-listed files into its model cache if that exact snapshot is not already present. By default, the cache root is the platform user cache directory followed by `awl/models`. Set `models.cacheDir` in the AWL user configuration file to choose a different root. The cache is reused across projects and works offline once complete. AWL verifies every artifact before loading it. Lexical commands never download a model. Semantic and hybrid search require one query of at most 256 UTF-8 bytes. They do not refresh during search, expand the query, truncate input, or fall back to lexical retrieval. Hybrid applies the same FTS phrase behavior described above and fuses its result list with semantic retrieval. See the [model provisioning design](docs/design/2026-12-16-lazy-granite-model-provisioning.md) and [semantic retrieval design](docs/design/2026-12-15-semantic-retrieval-integration.md) for cache, profile identity, bounds, and verification details.

## Team collaboration

Agents working in the same source repository or its linked worktrees can use the same local managed worklog. For work across machines, configure an optional shared Git destination:

```sh
awl remote add git@example.com:team/worklogs.git --branch worklogs/my-project
awl sync
```

**Configuring an AWL remote enables automatic publication.** Choose a trusted URL and branch. Configuration itself contacts no remote. The first document change can publish all pending worklog history. The source repository’s Git remote alone never enables this behavior.

For a local Git destination, `init --remote` and `remote add` store an absolute path so that changing directories or worktrees cannot redirect a push. Older configurations with relative paths skip automatic publication and issue a warning. Check the destination from the intended directory before running a manual sync.

AWL commits locally first. The first changed write attempts a foreground sync. Later writes do so once at least five minutes have elapsed since the last attempt. Linked worktrees share the interval. If another operation holds the sync lock, the write returns immediately after saving locally. A failed attempt starts the same five-minute wait and produces a warning.

Read `status` for the local write and `sync_status` for the automatic sync outcome. A successful local write alone does not confirm publication.

A write during the interval stays local until a later sync. There is no timer. Run `awl sync` to publish immediately, for example before switching machines. **Sync before editing on another machine** to avoid creating divergent histories.

`sync` supports first publication to an absent branch, fast-forward publication and import, and adoption from a recognized pristine local bootstrap. After an authorized sync, the second agent can repeat the [test-name lookup](#quick-start) to find the published result.

**Important limits:** divergent or unrelated meaningful histories are rejected; automatic merges, force pushes, history rewrites, and background synchronization are not supported. Each project has one authoritative remote URL-and-branch target. Separate branches do not provide access isolation. The target must be trusted by the user; its name does not prove project identity.

See the [command reference](skills/awl-cli/references/commands.md) for remote setup and pre-verification branch changes.

## Installation

### Homebrew (macOS and Linux)

```sh
brew install giacomobartoloni/tap/awl
awl --version
```

The [Homebrew tap](https://github.com/giacomobartoloni/homebrew-tap) installs checksum-pinned official release archives for macOS and Linux (ARM64 and x86-64). It depends on Git; Go is not required.

To upgrade to the version currently available in the tap:

```sh
brew update
brew upgrade giacomobartoloni/tap/awl
```

The tap is updated through reviewed pull requests after releases are published, so a new release may not be immediately available through Homebrew.

### Prebuilt binaries

Download the appropriate archive and `checksums.txt` from the same [GitHub Release](https://github.com/giacomobartoloni/awl/releases). Verify the SHA-256 digest before extracting and install the executable into a user-controlled directory on `PATH`.

| Platform | Archive suffix |
| --- | --- |
| macOS Apple Silicon | `darwin_arm64.tar.gz` |
| macOS Intel | `darwin_amd64.tar.gz` |
| Linux x86-64 | `linux_amd64.tar.gz` |
| Linux ARM64 | `linux_arm64.tar.gz` |
| Windows x86-64 | `windows_amd64.zip` |

Prebuilt binaries require Git on `PATH`, not the Go toolchain. Binaries built with Go 1.27 require macOS 13 Ventura or later. macOS release binaries are not yet signed or notarized; follow platform and organizational security policies. The build matrix is not a certification of all operations on every platform.

See the [installation guide](docs/installation.md) for checksum verification, extraction, prerequisites, and platform-specific notes.

### Install with Go

The module uses a pinned dependency replacement. With Go 1.27.5 or later, build from a checkout so Go applies it:

```sh
git clone https://github.com/giacomobartoloni/awl.git
cd awl
# Optionally check out a published tag, for example after release:
# git checkout v0.6.1
CGO_ENABLED=0 GOEXPERIMENT=simd go install ./cmd/awl
```

Make sure `GOBIN`, or `$(go env GOPATH)/bin` when `GOBIN` is unset, is on `PATH`. Version-suffixed `go install` cannot apply the replacement. Source builds may report development version metadata.

### Build from source

From a checkout, using a POSIX-compatible shell:

```sh
mkdir -p ./bin
CGO_ENABLED=0 GOEXPERIMENT=simd go build -o ./bin/awl ./cmd/awl
export PATH="$(pwd)/bin:$PATH"
```

### Verify your setup

```sh
git --version
awl --version
awl --help
awl doctor
```

`doctor` performs read-only local diagnostics and works before project initialization. It does not repair configuration, certify storage integrity, or test remote connectivity. Inspect its individual checks and readiness, not only its exit code.

## Recover missing managed storage

If `awl doctor` reports `MANAGED_REPO_MISSING` for an already initialized project with a configured remote, run from a source worktree (including a linked worktree with its matching project configuration):

```sh
awl recover
awl doctor
awl ls
awl sync
```

Recovery reads the configured remote branch, validates its AWL history and Git objects, verifies the observed tip again, and installs the complete bare store at the existing canonical binding's path. Run `awl recover` even if one or more storage parents are missing. It creates each missing parent from an existing ordinary directory, with owner-only permissions on Unix and inherited ACLs on Windows. The destination must be absent. Symlinks, non-directory or inaccessible ancestors, and Windows reparse points are refused. Explicit `awl init --repo-dir` still requires an existing parent.

On Linux and macOS, directory descriptors and no-follow lookups anchor creation and installation to the inspected directories. AWL rechecks their identities before and after the exclusive rename. If an ancestor moves during the rename itself, the store can land in the original, moved parent and recovery reports a path change when the recheck detects it. The rename cannot follow a replacement path. Windows holds directory handles that deny write and delete sharing and uses an exclusive move. The filesystem must support the platform's exclusive move operation. A concurrent destination is preserved.

Recovery needs no author identity and leaves the binding and remote unchanged. Retry a failed or interrupted recovery if the destination is still absent. Newly created parents are kept for retry. An interruption can leave private scratch files. A failed or interrupted installation can also leave an unpublished `.awl-recover-*` sibling, which AWL does not use as a worklog.

**Data loss and identity:** commits that existed only locally or no longer reachable on the remote branch cannot be restored by this command. The prior checkpoint (`refs/awl/verified`) was stored in the missing repository. A compatible history at the configured URL and branch does not prove it is the original history. Recovery creates a new verified checkpoint and reports continuity as unproven. Verify the intended remote independently before invoking recovery. The remote can change again after final observation; normal sync checks ancestry against the new checkpoint.

Text output reports `status: recovered`, project, local and remote commit, remote branch, `continuity: unproven` and a warning. `awl recover --json` returns the same information as structured fields (`commit`, `remote_commit`, `remote_branch`, `continuity`, `warning`). Exit 0 means recovery installed; exit 2 means refusal/failure (structured `error.code` with JSON), exit 4 means JSON output failed. Errors include `RECOVERY_REMOTE_MISSING`, `SYNC_REMOTE_UNAVAILABLE`, `SYNC_REMOTE_CHANGED`, `SYNC_UNSUPPORTED_HISTORY`, `MANAGED_REPO_EXISTS`, `MANAGED_REPO_CORRUPT`, `MANAGED_REPO_INACCESSIBLE`, `RECOVERY_DESTINATION_EXISTS`, `RECOVERY_UNSAFE_PATH`, `RECOVERY_PATH_CHANGED`, `PROJECT_CONFLICT`, and `REMOTE_NOT_CONFIGURED`. Do not use recovery to overwrite or repair an existing repository. This is a process-interruption safety boundary, not a power-loss durability guarantee.

## How it works

```text
Source Git repository / linked worktrees
         |  project binding (.git/awl/local.yaml)
         v
       awl CLI
         |  explicit document operations
         v
Local managed bare Git repository
  Markdown + YAML frontmatter + audit history
         ^
         |  on change or awl sync (fast-forward only)
         v
Optional shared Git repository / project branch
```

The source repository supplies context; its working tree is not the worklog store. `awl` uses a separate managed bare Git repository, normally under the user’s application-data directory. `awl init --repo-dir ABSOLUTE_PATH` can select an exact new, absent storage directory. Direct filesystem mutation of the managed store is not a supported editing interface.

The binding is stored in the source Git common directory, outside the source working tree, so every linked worktree resolves the same local store regardless of branch. An optional `.awl/local.yaml` symlink is not created automatically. A legacy `.awl/project.yaml` is still read and validated when present, but it is optional, deprecated, and never created or migrated automatically.

No Obsidian, Google Drive, daemon, or agent-specific SDK is required. Plain Markdown is the document format, not a promise that an arbitrary existing vault can be adopted in place. Back up the managed worklog separately from the source repository.

## Command reference

| Task | Command |
| --- | --- |
| Inspect the CLI | `awl --help`, `awl help COMMAND`, `awl --version` |
| Diagnose local setup | `awl doctor [--json]` |
| Recover missing storage | `awl recover` (see [recovery limits](#recover-missing-managed-storage)) |
| Initialize project storage | `awl init [--slug NAME]` |
| List documents | `awl ls [DIRECTORY]` |
| Read a document | `awl read Notes/example.md` |
| Search committed Markdown | `awl search --query "fast-forward" --json` |
| Inspect or refresh the lexical index | `awl index --json`, `awl index --refresh --json` |
| Create without overwriting | `awl create Notes/example.md --input draft.md` |
| Replace one exact body match | `awl edit Notes/example.md --input edit.json` |
| Move without rewriting links | `awl move Notes/example.md Plans/example.md` |
| Read YAML metadata | `awl metadata get Notes/example.md /status` |
| Modify YAML metadata | `awl metadata set Notes/example.md /status completed` (also `insert`, `remove`) |
| Apply ordered operations | `awl apply --input request.json` |
| Configure a Git remote | `awl remote add URL [--branch BRANCH]` |
| Change branch before verified sync | `awl remote set-branch BRANCH` |
| Synchronize explicitly | `awl sync [--json]` |

Plain text is the default; use `--json` for structured operational responses. Raw Markdown reads and path-per-line listings remain unchanged in plain mode. Metadata mutations support a conservative YAML subset and may reject unsupported layouts. Ordered `apply` operations can partially succeed (exit code 3); inspect every member outcome.

For exact flags, payload formats, exit codes, audit behavior, and safety rules, see the [CLI command reference](skills/awl-cli/references/commands.md) and [metadata reference](skills/awl-cli/references/metadata.md).

## Project status

`awl` is an actively maintained CLI with published releases. Review release notes when upgrading. Individual retrieval features remain experimental as noted below.

| Available today | Not implemented / not certified |
| --- | --- |
| Local Git-backed Markdown operations, literal search and audit history | Automatic session capture and background sync |
| Guarded YAML metadata edits and request replay | Merge/reconciliation of divergent histories |
| Experimental SQLite FTS5 indexing and opt-in local semantic/hybrid retrieval | Production-grade durability and full cross-platform operation coverage |
| Automatic and manual fast-forward-only Git sync, local diagnostics, reusable agent skill, GitHub Release archives and a reviewed Homebrew tap | Windows ARM64 release archives, Scoop, WinGet, Debian and RPM packages |

See [GitHub Releases](https://github.com/giacomobartoloni/awl/releases) for published versions and changes. Crash recovery, concurrency edge cases, and platform hardening remain open areas of work.

## Documentation

**Users and agents**

- [Installation and prerequisites](docs/installation.md)
- [CLI command reference](skills/awl-cli/references/commands.md)
- [YAML metadata reference](skills/awl-cli/references/metadata.md)
- [AgentWorklog worklog skill](skills/awl-worklog/SKILL.md)
- [CLI agent skill](skills/awl-cli/SKILL.md)

**Contributors and design**

- [Document operation contract](docs/requirements/document-operation-contract.md)
- [Project configuration and worktree resolution](docs/design/2026-11-04-project-config-and-worktree-resolution.md)
- [Remote branch reconfiguration](docs/design/2026-11-17-remote-branch-reconfiguration.md)
- [Core requirements (proposed revision)](docs/requirements/core-requirements.md)
- [Architecture decision: modular monolith](docs/adr/0001-modular-monolith.md)
- [Local-first storage evaluation](docs/architecture/2026-10-23-local-first-storage-evaluation.md)
- [Synchronization design proposal](docs/architecture/2026-11-06-sync-backends-and-transports-design-proposal.md) — proposed directions, not shipped features.

## Contributing

Bug reports, reproducible edge cases, documentation improvements, and focused proposals are welcome, especially around data integrity, Markdown/YAML compatibility, and agent-friendly CLI behavior.

Open a [GitHub issue](https://github.com/giacomobartoloni/awl/issues) or a focused pull request. Distinguish implemented behavior from proposed design and include verification for changes. For Go development, use Go 1.27.5 or later and run `go test ./...` from the repository root.

## License

Licensed under the **GNU Affero General Public License v3.0**. See [LICENSE](LICENSE).
