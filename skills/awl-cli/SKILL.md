---
name: awl-cli
description: Use when a task requires the awl command-line tool to inspect or change managed Markdown documents, edit YAML frontmatter, initialize a project, synchronize a configured remote, recover missing managed storage, or handle write failures and request retries.
---

# awl CLI

Use `awl` to manage Markdown documents associated with the current project. The CLI resolves project context from the current Git repository or linked worktree. Managed documents are not written directly to the source working tree.

## Quick reference

Prefer plain text for agent-driven interactions: it reports operation outcomes and context without requiring JSON decoding. Use `--json` for programmatic consumers and when inspecting structured metadata, exact project/revision information, or typed values.

| Task | Command |
| --- | --- |
| Inspect CLI | `awl --help`, `awl --version` |
| Command help | `awl help COMMAND` |
| Diagnose local setup | `awl doctor [--json]` |
| Restore missing storage | `awl recover [--json]` (explicit authorization) |
| Sync configured remote | `awl sync [--json]` (may push) |
| Check project | `awl ls --json` |
| List/read documents | `awl ls [DIRECTORY]`, `awl read DOCUMENT.md` |
| Create document | `awl create DOCUMENT.md --input FILE` |
| Edit body | `awl edit DOCUMENT.md --input FILE` |
| Move document | `awl move SOURCE.md DESTINATION.md` |
| Edit frontmatter | `awl metadata get/set/insert/remove ...` |
| Ordered requests | `awl apply --input FILE` |

## Safe operating procedure

1. Check `command -v awl`; inspect `awl --help` or `awl --version` without initializing a project. A development build identifier does not imply a published release. Use `awl doctor` for local diagnostics before initialization or when setup fails; inspect individual checks and readiness, not just its exit code. It makes no repairs and does not check remote access.
2. Run commands from the intended source Git repository or linked worktree. Use `awl ls --json` to verify the resolved `project` and `revision`. Initialize or change project configuration only with explicit authorization. If `doctor` reports `MANAGED_REPO_MISSING`, do not bootstrap, rebind or sync as a repair. Verify the intended remote independently, check `awl help recover` (introduced in v0.5.0), and obtain authorization before `awl recover`. Read the recovery reference first.
3. Read the target document or YAML pointer before editing. Mutations require a Git author identity.
4. Use the narrowest supported command. `edit` replaces one unique exact match in the Markdown **body**; `metadata` handles supported frontmatter changes. `create` never overwrites an existing document. `move` refuses an occupied destination and does not rewrite Markdown links or frontmatter.
5. Supply a stable `--request-id` for retriable writes. Retry an ambiguous operation only with its **original request ID and identical payload**; inspect current state first.
6. Check the exit code, overall status, every reported operation outcome and error; read back the document to verify changes. A failed or no-op request may still create an audit commit without changing document content. Text output is intended for direct comprehension, not as a stable parsing format.

## Limits and common mistakes

- A leading `--project SLUG` confirms the current project; it does not select an unrelated repository.
- `awl metadata set` changes existing supported fields; it does not add missing keys. Unsupported YAML layouts must not be silently rewritten.
- Ordered `apply` requests may partially succeed. Never report `partial` as full success.
- `awl remote add` configures the URL and optional branch. `awl remote set-branch BRANCH` changes only a pre-verification branch binding. Neither command fetches, pushes, or synchronizes documents; do not bypass the verified-history migration guard.
- Recovery reads the configured remote without pushing; it refuses existing storage, cannot restore local-only commits and reports `continuity: unproven`. Verify with `doctor`, `ls` and relevant reads before any separately authorized sync.
- The CLI has documented limitations around concurrent sequence insertions and power-loss durability. Avoid destructive recovery or automatic data migration.

## Detailed references

- [Commands and responses](references/commands.md): project setup, recovery, sync, diagnostics, reads, writes, audit and retries.
- [YAML metadata](references/metadata.md): RFC 6901 pointers, typed JSON, atomic sets, supported sequences and rejection rules.

Prefer the installed CLI's `--help` output when its behavior differs from these reference examples.
