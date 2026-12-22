---
name: awl-worklog
description: "Use when starting or recording substantive work in a repository that tracks work in AgentWorklog, or when creating, updating, closing or migrating AgentWorklog documents, living documents, research notes or the project knowledge base (kb)."
---

# AgentWorklog with awl — worklog conventions

## Overview

**AgentWorklog is the agent's writable operational workspace; Git is the project's durable knowledge and implementation record.**

Use AgentWorklog to coordinate work and preserve reusable context: goals, plans, evidence, decisions, research, handoffs, verification and working knowledge. Durable project knowledge (requirements, ADRs, glossary, curated docs, code-coupled docs) belongs in the source Git repository.

**Always track substantive work.** Invoke this skill before creating, updating or closing anything under `AgentWorklog/`, and after every meaningful step of work. Quick Q&A or exploratory reading with no persistent output does not need an activity. Never delete completed activity notes: they are the repository's historical work memory.

## Worklog root and layout

`AgentWorklog/...` paths are relative to the configured **workspace root** — the directory that *contains* the `AgentWorklog/` folder (for example an Obsidian vault or any Markdown workspace exposed to your tools). For a workspace root `/path/to/workspace`, an activity lives at `/path/to/workspace/AgentWorklog/<repo-slug>/Activities/YYYY/MM/YYYY-MM-DD-<topic>.md`. Paths are never relative to the active repository or worktree.

```text
AgentWorklog/<repo-slug>/
  Activities/YYYY/MM/YYYY-MM-DD-<topic>.md
  Specs/YYYY/MM/YYYY-MM-DD-<topic>-spec.md
  Plans/YYYY/MM/YYYY-MM-DD-<topic>-plan.md
  Research/YYYY/MM/YYYY-MM-DD-<topic>-research.md
  Living/<Name>.md
  kb/
    schema.md
    index.md
    log.md
    raw/
    wiki/<category>/<slug>.md
  _dashboard.md
AgentWorklog/_research/YYYY/MM/YYYY-MM-DD-<topic>.md
```

- Dated documents MUST keep `YYYY-MM-DD` in the filename and live under `YYYY/MM` matching their `created` date. Create `YYYY/MM` directories automatically.
- `Research/` holds repository-specific research. Cross-repository research lives in `AgentWorklog/_research/YYYY/MM/` and MUST declare `repo:` for its home repository (and `related_repos: []` when useful).
- Living documents have stable, undated filenames and live under `Living/` (for example `Living/ProductPlan.md`). `_dashboard.md` stays at the repository storage root.
- Guides are in `references/guides/` (index: [guides README](references/guides/README.md)); templates are in `assets/templates/`.

## Worklog rules

- Use one activity note per objective: `YYYY-MM-DD-<slug>.md`. Record `branch` and `worktree` in frontmatter; one activity file represents one branch/worktree. Add `--<normalized-branch>` to the filename only when same-date/same-slug activities collide.
- At kickoff, read current repository instructions, Git state, relevant AgentWorklog records and existing canonical documents. Record actual branch/worktree or `null` for workspace-only work; never invent implementation state.
- Label assertions honestly as inspected evidence, inference, hypothesis, recommendation or accepted decision. Cite inspected primary sources, versions and limitations.
- Close an activity by setting both `status: completed` and `completed_at: YYYY-MM-DD` and filling its Outcome and Verification sections. Completed historical activities are never retro-edited (except explicitly requested corrections); never delete them.
- Templates include an `agent:` field: fill it with the canonical harness identity if your environment defines one; otherwise use `unknown` and describe the harness when not listed.
- A **Living Product Plan** is optional, not mandatory per project: create `Living/ProductPlan.md` only for product-focused work (features, users, a roadmap spanning branches). Tooling, research, spikes and infrastructure repos typically do not need one. When present, it is a thin staging/index with an `F` feature register and an append-only `D` decision register; keep executable checklists, session notes, implementation detail, full research and ADRs out of it — link them instead. Follow [Living Product Plan](references/guides/living-product-plan.md).
- Framework-managed execution workspaces (for example Superpowers `subagent-driven-development` or `executing-plans` scratch directories) are transient, not durable knowledge: when deviating from repository-local scratch paths, place them beside the owning plan as `Plans/YYYY/MM/<plan-basename-without-plan>-execution/`. Let the framework own creation and deletion of these workspaces.
- ADRs and `GLOSSARY.md` belong to the source Git repository, never to AgentWorklog. Reference repository ADRs from AgentWorklog through `adr_refs` using repository-relative paths, and refer to `GLOSSARY.md` by its repository-relative path.
- Legacy flat paths, `AgentWorklog/_guides/`, `AgentWorklog/_templates/`, and `[[...]]` wikilinks may remain until an explicitly authorized migration. For new documents follow the current conventions and use the skill copies of guides/templates; do not migrate existing files unless the task is the migration.

## Links and references

- Use relative Markdown links in all awl-managed documents (`AgentWorklog/`); do not introduce Obsidian-style `[[...]]` wikilinks.
- Frontmatter references (`spec`, `plan`, `activity`, `adr_refs`, `sources`, and similar fields) are project-relative paths ending in `.md`, or YAML lists of such paths — never Markdown link syntax inside YAML.
- Relative links resolve inside one repository's managed store and are understood by `awl --related`. Links that leave the repository (other repositories, cross-repository `_research`, skill guides) remain filesystem/workspace navigation and are not resolved by awl.
- References to documents that live in the source Git repository (ADRs, `GLOSSARY.md`, code docs) are written as repository-relative code paths, not links.

## Project knowledge base (kb)

Each repository may have one knowledge base at `AgentWorklog/<repo-slug>/kb/` (the worklog copy is the source of truth; enrolled repositories mirror it to awl like other AgentWorklog documents). Create it lazily on first ingest; it starts empty. Layout: `schema.md` (repo-specific categories and rules), `index.md` (catalog by category), `log.md` (append-only), immutable `raw/` sources, and `wiki/<category>/<slug>.md` pages.

Every primary cited source MUST be an immutable copy under `kb/raw/`; external URLs are supplementary only. `ingest` writes pages, updates `index.md` and appends to `log.md`; read-only `query` operations are not logged; `lint` is explicit and may set `status: stale` and log. Consume the kb through awl when the repository is managed by awl, and through the workspace/external indexer otherwise.

Full workflow and page frontmatter: [Project knowledge base](references/guides/project-knowledge-base.md). Starter files: `assets/templates/kb-schema.md`, `assets/templates/kb-index.md`, `assets/templates/kb-page.md`.

## Ownership, lifecycle and migration

- Apply the ownership test before deciding whether knowledge belongs in AgentWorklog or Git: would a future maintainer, reviewer, agent or researcher need it from a repository checkout? If yes, its curated durable form belongs in Git; if it coordinates the current task or holds mutable working material, it belongs in AgentWorklog.
- Full policy: [Project knowledge lifecycle](references/guides/project-knowledge-lifecycle.md).
- Before migrating operational artifacts out of a repository, follow [Repository document migration](references/guides/repository-document-migration.md). Keep ADRs, local conventions, README files, API/user documentation and code-coupled documentation in the repository; perform a verified clean cutover with provenance, never leave duplicates or redirect stubs.
- Repository-level `AGENTS.md`, `CLAUDE.md`, or equivalent files contain only repository-specific stack, commands, paths and conventions; do not copy global agent instructions into the worklog.

## Framework-generated documents

When an agent framework generates specifications, plans or research while working on repository `<repo-slug>`:

- Write specifications to `AgentWorklog/<repo-slug>/Specs/YYYY/MM/YYYY-MM-DD-<topic>-spec.md`.
- Write plans to `AgentWorklog/<repo-slug>/Plans/YYYY/MM/YYYY-MM-DD-<topic>-plan.md`.
- Write repository-specific research to `AgentWorklog/<repo-slug>/Research/YYYY/MM/YYYY-MM-DD-<topic>-research.md`.
- Write cross-repository research to `AgentWorklog/_research/YYYY/MM/YYYY-MM-DD-<topic>.md` with a home `repo:`.
- Never write framework-generated documents to `<repo>/docs/superpowers/` or another repository-local planning directory.
- Repository `docs/` is reserved for documentation coupled to the codebase.

## Using awl

- For the awl CLI itself (commands, search modes, metadata, recovery, sync and safety rules), use the **`awl-cli`** skill. Follow it for command syntax, request IDs, error handling and verification; do not duplicate CLI docs here.
- Keep AgentWorklog Markdown documents and the awl managed store conceptually separate: the CLI does not automatically synchronize with an external workspace. The canonical Markdown documents in the workspace root remain authoritative.
- Do not initialize projects, configure remotes, migrate existing documents, or enable dual-write without explicit authorization; the user manages awl initialization and usage personally. The presence of the `awl` executable or skill does not imply enrollment in dual-write.
- For repositories explicitly enrolled in dual-write:
  - Maintain canonical Markdown documents in the workspace root.
  - Map `AgentWorklog/<repo-slug>/{Activities,Specs,Plans,Research,Living,kb}/...` to project-relative `{Activities,Specs,Plans,Research,Living,kb}/...` paths in `awl`.
  - Mirror only operations supported by the CLI via the `awl-cli` skill.
  - Verify the worklog write and the awl write independently.
  - If an awl operation fails or is unsupported, preserve the worklog document and report the divergence. Never silently overwrite, migrate, or repair content.
- For repositories not managed by awl, use the configured workspace search tool. If an external indexer is configured for the worklog (for example qmd), refresh it from the workspace root after creating or substantially editing Activity, Spec, Plan, Research, Living or kb documents.

## Quick reference

| Task | Destination / rule |
| --- | --- |
| Start work | `Activities/YYYY/MM/YYYY-MM-DD-<topic>.md` |
| Write a spec, plan or research note | `Specs/`, `Plans/`, `Research/` under `YYYY/MM` |
| Cross-repository research | `AgentWorklog/_research/YYYY/MM/` with home `repo:` |
| Living document | `Living/<Name>.md`, stable undated filename |
| Project knowledge | `kb/` — raw sources immutable, wiki pages categorized by path |
| Durable decision or glossary | Source Git repository (ADR / `GLOSSARY.md`), not AgentWorklog |
| Reference another document | Relative Markdown link; frontmatter paths without link syntax |
| Manage the awl store | Use the `awl-cli` skill |

## Common mistakes

- **Dated document in a flat folder** — `Activities/YYYY-MM-DD-topic.md` is legacy; new notes go under `Activities/YYYY/MM/`.
- **Copying an ADR or `GLOSSARY.md` into AgentWorklog** — keep them in the repository and reference them by repository-relative path.
- **Editing a completed activity** — append a new activity and link the old one instead.
- **Using `[[...]]` wikilinks** — write relative Markdown links; awl `--related` does not resolve wikilinks.
- **Wrong relative-link depth from a dated folder** — a file in `Specs/YYYY/MM/` (or `Activities/`, `Plans/`, `Research/`) is three levels below `<repo-slug>/`; links to sibling dated folders need `../../../`.
- **Creating a Living Product Plan by default** — it is optional and only for product-facing repositories.
- **Storing wiki page category only in frontmatter** — the category comes from `kb/wiki/<category>/`.
- **Logging read-only queries** — only ingest, filed answers and lint entries go to `kb/log.md`.
- **Mirroring automatically** — never initialize, configure or dual-write without explicit authorization.

## Guides and templates

- [Guides index](references/guides/README.md): living product plan, project knowledge lifecycle, project knowledge base, repository document migration.
- Templates in `assets/templates/`: `activity.md`, `spec.md`, `plan.md`, `research.md`, `product-plan.md`, `kb-schema.md`, `kb-index.md`, `kb-page.md`.
