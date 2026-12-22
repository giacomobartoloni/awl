---
type: guide
scope: awl-worklog
status: active
created: 2026-09-04
updated: 2026-12-22
tags: [agent-worklog, documentation, migration]
---

# Repository Operational Documentation Migration

## Contents

- [Purpose](#purpose) · [Ownership boundary](#ownership-boundary) · [Preconditions](#preconditions) · [Destination mapping](#destination-mapping)
- [Provenance frontmatter](#provenance-frontmatter) · [Migration procedure](#migration-procedure) · [Mixed documents](#mixed-documents)
- [Worktree and concurrency rules](#worktree-and-concurrency-rules) · [Rollback](#rollback) · [Completion checklist](#completion-checklist) · [Examples](#examples)

## Purpose

Use this guide to migrate legacy operational artifacts from a source repository into that repository's `AgentWorklog` storage. The goal is one authoritative copy in the correct domain: code-coupled documentation remains in Git; operational work artifacts move to the worklog.

This is a selective clean cutover, not a bulk move of every file under `docs/`.

> **Classification prerequisite (2026-10-17):** First apply [Project knowledge lifecycle](project-knowledge-lifecycle.md). This guide is limited to migrating **operational** artifacts *from Git to AgentWorklog* after that classification. A durable project requirement, research finding, experimental result or design rationale may belong in Git even while it is `draft`, `exploratory` or unapproved. The lifecycle guide takes precedence for ownership decisions; this document supplies the Git-to-worklog cutover procedure.

## Ownership Boundary

| Artifact | Action | Authoritative location |
|---|---|---|
| Task-scoped feature/change working specification or execution checklist | Migrate | `AgentWorklog/<repo-slug>/Specs/YYYY/MM/` |
| Durable project requirements/specification (including draft ORSD or acceptance CQs) | Keep | Source repository |
| Task execution plan | Migrate | `AgentWorklog/<repo-slug>/Plans/YYYY/MM/` |
| Raw research/screening for an ongoing activity | Migrate | `AgentWorklog/<repo-slug>/Research/YYYY/MM/` or `_research/YYYY/MM/` |
| Curated project bibliography, reuse assessment, reproducible experiment or rejected-option rationale | Keep or split | Source repository for durable knowledge; AgentWorklog for operational notes |
| Worklog, activity tracker, session handoff, or status note | Migrate or consolidate | `AgentWorklog/<repo-slug>/Activities/YYYY/MM/` |
| ADR or architectural decision record | Keep | Source repository (`docs/adr/`) — never in AgentWorklog |
| `GLOSSARY.md` | Keep | Source repository root — never in AgentWorklog |
| `README`, contributing guide, build/release guide, API documentation, user documentation | Keep | Source repository |
| Architecture documentation required to understand or change the code | Keep | Source repository |
| Repository-specific commands, conventions, or agent instructions | Keep | Source repository |
| Document mixing operational and code-coupled content | Split deliberately | Each part goes to its authoritative location |

Do not migrate a document merely because it is Markdown or lives under `docs/`.
Do not migrate a document **solely because it is a specification, research note or draft**. If a checkout needs it to understand, justify, test or evolve the project, keep the durable version in Git.

## Preconditions

Before changing either location:

1. Identify the source repository and canonical `<repo-slug>`.
2. Record the active branch and worktree.
3. Ensure one agent/worktree owns the migration of each source file.
4. Identify the related AgentWorklog activity. If none exists, create one for the migration; use `completed` immediately only for purely historical material whose original work is already closed.
5. Confirm the destination directory exists.
6. Check whether a target with the proposed name already exists. Never overwrite it.
7. Inspect the source for credentials, tokens, private keys, personal data, or generated secrets. Do not migrate secrets; redact them and reference the approved secret store instead.
8. Stop for manual review when the document depends on repository assets, generated files, CI paths, publication tooling, or binary attachments.

## Destination Mapping

All paths below are relative to the configured workspace root (the directory containing `AgentWorklog/`), never to the repository worktree. `YYYY/MM` matches the document's `created` date; agents create the `YYYY/MM` directories automatically.

```text
Specification   -> AgentWorklog/<repo-slug>/Specs/YYYY/MM/YYYY-MM-DD-<topic>-spec.md
Plan            -> AgentWorklog/<repo-slug>/Plans/YYYY/MM/YYYY-MM-DD-<topic>-plan.md
Activity        -> AgentWorklog/<repo-slug>/Activities/YYYY/MM/YYYY-MM-DD-<topic>.md
Repo research   -> AgentWorklog/<repo-slug>/Research/YYYY/MM/YYYY-MM-DD-<topic>-research.md
Shared research -> AgentWorklog/_research/YYYY/MM/YYYY-MM-DD-<topic>.md
```

Use the original creation date when it can be established reliably. Otherwise use the migration date and preserve the known source history in frontmatter.

## Provenance Frontmatter

Add the normal destination template fields plus migration provenance:

```yaml
migrated_at: YYYY-MM-DD
source_repo: owner/repository
source_path: docs/original/path.md
source_commit: <full-git-commit-sha>
source_branch: <branch-containing-the-file>
```

For specs, plans, and repo-specific research, also set:

```yaml
repo: <repo-slug>
activity: Activities/YYYY/MM/<activity-note>.md
branch: <active-migration-branch>
```

`activity` and other frontmatter references are project-relative paths ending in `.md` (or YAML lists of such paths), never wikilinks or Markdown links.

`source_commit` records where the source content can be recovered from Git history. It does not make the repository copy authoritative.

## Migration Procedure

### 1. Inventory and classify

List exact candidate paths. Assign each file one result from the ownership table: `migrate`, `keep`, or `split`. Do not use filename or directory alone as the decision.

### 2. Capture provenance

Before editing the source repository, record:

- repository identity;
- original relative path;
- full commit SHA containing the source;
- source branch;
- active worktree;
- related issue, PR, ADR, activity, spec, or plan links.

If the source has uncommitted content, either commit it through the repository's normal workflow or record that the migrated content does not correspond to `source_commit`. Never claim an uncommitted version is recoverable from that commit.

### 3. Select the target

Choose the destination from the mapping above. Normalize the filename to lowercase kebab-case. If the target exists:

- compare provenance and content;
- merge only when both files describe the same artifact;
- otherwise append `--<normalized-branch>` or choose a more specific topic slug;
- never overwrite or silently discard either document.

### 4. Create the worklog document

Create the destination from the relevant AgentWorklog template in this skill at `assets/templates/`. Add provenance frontmatter, link the related activity, and migrate the complete meaningful content.

All resulting documentation must be in English. Translate legacy prose without changing requirements, decisions, commands, code samples, dates, identifiers, or quoted external text. Preserve headings, checklists, code fences, tables, and links unless they are obsolete.

Use **relative Markdown links** within awl-managed documents; never introduce Obsidian-style `[[...]]` wikilinks. Links that leave the repository's managed store remain workspace/filesystem navigation and are not resolved by awl. Reference repository documents (ADRs, `GLOSSARY.md`, code docs) as repository-relative code paths, not links.

Do not copy an ADR into the worklog. Replace embedded ADR content with `adr_refs` (repository-relative paths) and a concise operational explanation only when required by the activity. Do not copy `GLOSSARY.md` into the worklog either; link to its repository-relative path.

### 5. Verify content before cutover

Before deleting the source, verify:

- every substantive section is present;
- code blocks and tables are intact;
- requirements and decisions retain their meaning;
- all relative links were reviewed;
- the activity links to the migrated document and the migrated document links back;
- no secret or credential entered the worklog;
- frontmatter values are valid and the target appears in the expected Markdown workspace view.

If this verification fails, keep the source and fix the target. Do not proceed with partial content.

### 6. Update references

Update worklog links to the new canonical note using relative Markdown links. In the repository:

- remove references whose only purpose was to point at the legacy operational artifact;
- do not commit a personal absolute worklog path;
- do not leave a redirect stub or a duplicate copy;
- keep or rewrite references only when the codebase still needs code-coupled information.

If another tracked repository document materially depends on the migrated content, reconsider classification: that content may belong in the repository.

### 7. Complete the clean cutover

Delete the migrated source file from the active branch only after the target passes verification. Commit the repository deletion and reference updates through the repository's normal workflow. Git history remains the recovery source identified by `source_commit`.

Update the AgentWorklog activity with:

- migrated source and target paths;
- source commit;
- repository commit that removed the legacy file;
- verification performed;
- any document intentionally retained and the reason.

Set `status: completed` and `completed_at` only when the migration activity itself is complete.

## Mixed Documents

When one file combines operational planning with durable code documentation:

1. keep the smallest coherent code-coupled document in the repository;
2. move only the operational sections to AgentWorklog;
3. rewrite each result so it is understandable independently;
4. link from the AgentWorklog note to repository ADRs or durable docs when needed;
5. do not create bidirectional dependencies on a user-specific absolute worklog path.

If the split cannot produce two coherent documents, keep the file in the repository and record the decision in the activity.

## Worktree and Concurrency Rules

- One source file has one migration owner.
- Parallel worktrees may migrate different files.
- Do not migrate the same source path concurrently across branches.
- Before cutover, check whether another branch already removed or migrated the file.
- Use `--<normalized-branch>` only for genuine target collisions, not as the default layout.
- Record related activities when coordinated migrations span repositories; each activity still belongs to one repository.

## Rollback

If a cutover must be reversed:

1. restore the source from the recorded `source_commit` through Git;
2. restore any repository references;
3. remove the worklog target only after confirming no activity, plan, spec, or research note depends on it;
4. record the rollback and reason in the migration activity.

Never leave both copies active after rollback. Explicitly choose the authoritative location again.

## Completion Checklist

- [ ] Every candidate was classified as `migrate`, `keep`, or `split`
- [ ] Repo slug, activity, branch, and worktree are recorded
- [ ] Provenance includes source repo, path, branch, commit, and migration date
- [ ] Destination follows the AgentWorklog naming, `YYYY/MM`, and folder rules
- [ ] Migrated content is complete and in English
- [ ] ADRs and code-coupled documentation remain in the repository
- [ ] No secrets or personal worklog paths were committed to the repository
- [ ] Target collision was checked; nothing was overwritten
- [ ] Worklog links and frontmatter are valid; relative Markdown links only
- [ ] Obsolete repository references were removed
- [ ] Legacy operational source was deleted after target verification
- [ ] No duplicate or redirect stub remains
- [ ] Repository cutover commit is recorded in the activity
- [ ] Activity Outcome and Verification sections describe the migration

## Examples

### Migrate

```text
repo/docs/framework/specs/2026-08-10-payment-retry-design.md
-> AgentWorklog/payment-service/Specs/2026/08/2026-08-10-payment-retry-spec.md
```

### Keep

```text
repo/docs/adr/0042-payment-retry-policy.md
repo/GLOSSARY.md
repo/README.md
repo/docs/api/payments.md
repo/AGENTS.md
```

### Split

A release-planning note containing both a temporary rollout checklist and durable release commands becomes:

- `AgentWorklog/<repo>/Plans/YYYY/MM/YYYY-MM-DD-release-rollout-plan.md` for the temporary rollout plan;
- a concise repository release guide containing only commands and invariants required for future releases.
