---
name: awl-cli
description: Use when a task requires awl to inspect or change managed Markdown documents, edit YAML frontmatter, initialize a project, synchronize a remote, recover missing managed storage, or handle write failures and retries.
---

# awl CLI

Use `awl` from the intended source Git repository or linked worktree. Documents live in a separate managed Git store, not the source working tree.

## Quick reference

Prefer text for direct comprehension; use `--json` for structured metadata, exact project/revision context, and programmatic consumers.

| Task | Command |
| --- | --- |
| Discover | `awl --help`, `awl --version`, `awl help COMMAND` |
| Diagnose | `awl doctor [--json]` |
| Restore missing storage | `awl recover [--json]` |
| Sync (may push) | `awl sync [--json]` |
| List/read | `awl ls [DIRECTORY]`, `awl read DOCUMENT.md` |
| Search | `awl search --query TEXT [--query TEXT ...] [--sections] --json` |
| Create | `awl create DOCUMENT.md --input FILE` |
| Edit body | `awl edit DOCUMENT.md --input FILE` |
| Move | `awl move SOURCE.md DESTINATION.md` |
| Frontmatter | `awl metadata get/set/insert/remove ...` |
| Ordered requests | `awl apply --input FILE` |

## Safe operating procedure

1. Check `command -v awl`, help/version and `awl doctor`. A development build identifier does not prove a release. Doctor is offline and read-only; inspect individual checks and readiness, not just its exit code.
2. Confirm project and revision with `awl ls --json`. A leading `--project SLUG` checks identity; it cannot select another repository. Obtain explicit authorization before initialization, configuration changes or recovery.
3. Use search for discovery: repeat literal queries for alternative terms, inspect original line excerpts and their revision, then read the document and verify current source code or decisions. Use experimental `--sections` for nearby original evidence and heading ancestry; use ordinary line search when exact isolated matches are preferable. Use experimental `--ranked` or `--full-text` to improve lexical selection, `--related` for explicitly linked documents, and `--context-bytes N` for bounded original evidence. Treat related previews as navigation hints. A match is not proof of authority or current implementation. Read the document or YAML pointer before editing. Document mutations require Git author identity. Use the narrowest command: `edit` replaces one unique exact body match; `metadata` handles supported frontmatter. Create never overwrites; move refuses occupied destinations and does not rewrite links or frontmatter.
4. Supply stable `--request-id` values for retriable writes. Inspect ambiguous outcomes, then retry with the **original ID and identical payload**.
5. Check exit code, overall status, every member outcome/error, and read back changes. Failed/no-op requests may create audit-only commits. Never report partial `apply` success as complete.

## Missing managed storage

If doctor reports `MANAGED_REPO_MISSING` for an initialized project, do not bootstrap, rebind or sync as a repair. Check `awl help recover` (introduced in v0.5.0), verify the intended configured remote independently and obtain authorization. Current builds recreate missing storage parents below an existing safe directory. Recovery reads without pushing, refuses existing storage, cannot restore local-only history and reports `continuity: unproven`. Read the recovery reference first; verify with doctor, ls and relevant reads before separately authorized sync.

## Limits

- Metadata set changes existing supported fields, not missing keys. Never silently rewrite unsupported YAML.
- Remote configuration commands neither fetch nor push. Do not bypass the verified-history branch migration guard.
- Respect sequence-insertion concurrency and power-loss durability limitations; avoid destructive repair or automatic migration.

## Detailed references

- [Commands and responses](references/commands.md): setup, recovery, diagnostics, sync, reads, writes, audit and retries.
- [YAML metadata](references/metadata.md): pointers, typed JSON, atomic sets and supported sequences.

Prefer installed CLI help when behavior differs from reference examples.

For experimental indexed token/phrase retrieval, inspect `awl index --json`, explicitly refresh with `awl index --refresh --json` when needed, then use `awl search --query TEXT --fts5 [--related] [--context-bytes N] --json`. A section preview is not a literal anchor; an FTS5 score is not authority. Preserve the existing literal mode for exact substrings and do not silently substitute it on stale-index errors.
