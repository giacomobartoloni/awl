---
name: awl-worklog
description: Always use this skill to track substantive work in AgentWorklog. Covers the rationale for using awl, document types and locations (Activities, Specs, Plans, Research, Living, kb), naming and YYYY/MM layout, frontmatter and relative Markdown links, project knowledge base rules, and vault-to-awl mirroring.
---

# AgentWorklog with awl — worklog conventions

## Why and when

AgentWorklog is the agent's writable operational workspace; Git is the project's durable knowledge and implementation record. Use AgentWorklog to coordinate work and preserve reusable context: goals, plans, evidence, decisions, research, handoffs, verification and working knowledge. Durable project knowledge (requirements, ADRs, glossary, curated docs, code-coupled docs) belongs in the source Git repository.

**Always track substantive work.** Invoke this skill before creating, updating or closing anything under `AgentWorklog/`, and after every meaningful step of work. Quick Q&A or exploratory reading with no persistent output does not need an activity. Never delete completed activity notes: they are the repository's historical work memory.

## Vault and layout

`AgentWorklog/...` paths are relative to the vault root (`<vault-root>`, configured by the user's global instructions), never to the active repository or worktree.

```text
AgentWorklog/<repo-slug>/
  Activities/YYYY/MM/YYYY-MM-DD-<topic>.md
  Specs/YYYY/MM/YYYY-MM-DD-<topic>-spec.md
  Plans/YYYY/MM/YYYY-MM-DD-<topic>-plan.md
  Research/YYYY/MM/YYYY-MM-DD-<topic>-research.md
  Living/ProductPlan.md
  Living/EditorialPromotionPlan.md
  Living/ProductOperatingModel.md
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
- Living documents have stable, undated filenames and live under `Living/`. `_dashboard.md` stays at the repository storage root.
- Templates are in `assets/templates/`; detailed guides are in `references/guides/` (index: [guides README](references/guides/README.md)).

## Worklog rules

- Use one activity note per objective: `YYYY-MM-DD-<slug>.md`. Record `branch` and `worktree` in frontmatter; one activity file represents one branch/worktree. Add `--<normalized-branch>` to the filename only when same-date/same-slug activities collide.
- At kickoff, read current repository instructions, Git state, relevant AgentWorklog records and existing canonical documents. Record actual branch/worktree or `null` for vault-only work; never invent implementation state.
- Label assertions honestly as inspected evidence, inference, hypothesis, recommendation or accepted decision. Cite inspected primary sources, versions and limitations.
- Close an activity by setting both `status: completed` and `completed_at: YYYY-MM-DD` and filling its Outcome and Verification sections. Completed historical activities are never retro-edited (except explicitly requested corrections); never delete them.
- Templates include an `agent:` field: fill it with the canonical harness identity (see the user's Agent Identity rules); use `unknown` and describe the harness when not listed.
- A **Living Product Plan** is optional, not mandatory per project: create `Living/ProductPlan.md` only for product-focused work (features, users, a roadmap spanning branches). Tooling, research, spikes and infrastructure repos typically do not need one. When present, it is a thin staging/index with an `F` feature register and an append-only `D` decision register; keep executable checklists, session notes, implementation detail, full research and ADRs out of it — link them instead. Follow [Living Product Plan](references/guides/living-product-plan.md).
- Superpowers execution workspaces (`subagent-driven-development`, `executing-plans`) are transient scratch, not durable knowledge: when deviating from repository-local `.superpowers/sdd/`, place them beside the owning plan as `Plans/YYYY/MM/<plan-basename-without-plan>-execution/`. The Superpowers skill lifecycle owns creation and deletion of these workspaces.
- ADRs and `GLOSSARY.md` belong to the source Git repository, never to AgentWorklog. Reference repository ADRs from AgentWorklog through `adr_refs` using repository-relative paths, and refer to `GLOSSARY.md` by its repository-relative path.
- Existing legacy flat paths, `AgentWorklog/_guides/`, `AgentWorklog/_templates/`, and Obsidian wikilinks may remain until an explicitly authorized migration. For new documents follow the current conventions and use the skill copies of guides/templates; do not migrate existing files unless the task is the migration.

## Links and references

- Use relative Markdown links in all awl-managed documents (`AgentWorklog/`); do not introduce Obsidian `[[...]]` wikilinks.
- Frontmatter references (`spec`, `plan`, `activity`, `adr_refs`, `sources`, and similar fields) are project-relative paths ending in `.md`, or YAML lists of such paths — never Markdown link syntax inside YAML.
- Relative links resolve inside one repository's managed store and are understood by `awl --related`. Links that leave the repository (other repositories, cross-repository `_research`, skill guides) remain vault/filesystem navigation and are not resolved by awl.
- References to documents that live in the source Git repository (ADRs, `GLOSSARY.md`, code docs) are written as repository-relative code paths, not links.

## Project knowledge base (kb)

- Each repository may have one knowledge base at `AgentWorklog/<repo-slug>/kb/` (vault is the source of truth, mirrored to awl for enrolled repositories like other AgentWorklog documents). Create it lazily on first ingest; it starts empty.
- Layout: `schema.md` (repo-specific categories + ingest/query/lint rules), `index.md` (catalog by category: link + one-line summary), `log.md` (append-only: `## [YYYY-MM-DD] ingest|query|lint | <title>`), immutable `raw/` sources (attachments in `raw/assets/`), and `wiki/<category>/<slug>.md` pages.
- `schema.md` declares the wiki categories for that repository. Minimal suggested set: `concepts/`, `entities/`, `operations/`, `comparisons/`; add repository-specific categories only when needed. The category comes from the path, not frontmatter.
- Wiki page frontmatter:

  ```yaml
  ---
  type: kb-page
  repo: <repo-slug>
  agent: <canonical agent name>
  title: <title>
  status: draft | stable | stale | archived
  created: YYYY-MM-DD
  updated: YYYY-MM-DD
  sources:
    - kb/raw/<...>
    - https://...
  tags: [...]
  ---
  ```

  `status`: `draft` (work in progress), `stable` (consolidated synthesis), `stale` (newer source or contradiction needs review), `archived` (superseded).
- `sources` paths are relative to the managed store root (`kb/...`). Every primary cited source MUST be an immutable copy under `kb/raw/`; external URLs are supplementary only. awl indexes Markdown only, so binary assets in `raw/assets/` are read via filesystem/Obsidian.
- Operations: **ingest** writes or updates wiki pages, `index.md`, and appends `log.md`; read-only **query** operations are not logged, but an answer filed as a new/updated wiki page is logged as `query`/`ingest`; **lint** is an explicit operation that checks orphan pages, broken links, missing `sources`, `index.md` drift, contradictions and stale pages, and may set `status: stale` plus `updated` and append to `log.md`.
- awl is the primary consumption path for repositories with an awl-managed store: `awl search --directory kb/wiki --sections --related`, `awl read kb/wiki/<category>/<slug>.md`, `awl index --refresh --semantic`, `awl search --hybrid`. Search `kb/raw` only when tracing a cited source. qmd remains the vault-wide fallback and the path for repositories not managed by awl.
- Detailed workflow: [Project knowledge base](references/guides/project-knowledge-base.md). Starter files: `assets/templates/kb-schema.md`, `assets/templates/kb-index.md`, `assets/templates/kb-page.md`.

## Ownership, lifecycle and migration

- Apply the ownership test before deciding whether knowledge belongs in AgentWorklog or Git: would a future maintainer, reviewer, agent or researcher need it from a repository checkout? If yes, its curated durable form belongs in Git; if it coordinates the current task or holds mutable working material, it belongs in AgentWorklog.
- Full policy: [Project knowledge lifecycle](references/guides/project-knowledge-lifecycle.md).
- Before migrating operational artifacts out of a repository, follow [Repository document migration](references/guides/repository-document-migration.md). Keep ADRs, local conventions, README files, API/user documentation and code-coupled documentation in the repository; perform a verified clean cutover with provenance, never leave duplicates or redirect stubs.
- Repository-level `AGENTS.md`, `CLAUDE.md`, or equivalent files contain only repository-specific stack, commands, paths and conventions; do not copy global agent instructions into the vault.

## Framework-generated documents

When a framework such as Superpowers generates specifications, plans or research while working on repository `<repo-slug>`:

- Write specifications to `AgentWorklog/<repo-slug>/Specs/YYYY/MM/YYYY-MM-DD-<topic>-spec.md`.
- Write plans to `AgentWorklog/<repo-slug>/Plans/YYYY/MM/YYYY-MM-DD-<topic>-plan.md`.
- Write repository-specific research to `AgentWorklog/<repo-slug>/Research/YYYY/MM/YYYY-MM-DD-<topic>-research.md`.
- Write cross-repository research to `AgentWorklog/_research/YYYY/MM/YYYY-MM-DD-<topic>.md` with a home `repo:`.
- Never write framework-generated documents to `<repo>/docs/superpowers/` or another repository-local planning directory.
- Repository `docs/` is reserved for documentation coupled to the codebase.

## Using awl

- For the awl CLI itself (commands, search modes, metadata, recovery, sync and safety rules), use the **`awl-cli`** skill. Follow it for command syntax, request IDs, error handling and verification; do not duplicate CLI docs here.
- Keep AgentWorklog Markdown documents and the awl managed store conceptually separate: the CLI does not automatically synchronize with Obsidian. The canonical Markdown documents in the vault remain authoritative.
- Do not initialize projects, configure remotes, migrate existing documents, or enable dual-write without explicit authorization; the user manages awl initialization and usage personally. The presence of the `awl` executable or skill does not imply enrollment in dual-write.
- For repositories explicitly enrolled in dual-write:
  - Maintain canonical Markdown documents in the Obsidian vault.
  - Map `AgentWorklog/<repo-slug>/{Activities,Specs,Plans,Research,Living,kb}/...` to project-relative `{Activities,Specs,Plans,Research,Living,kb}/...` paths in `awl`.
  - Mirror only operations supported by the CLI via the `awl-cli` skill.
  - Verify the vault write and the awl write independently.
  - If an awl operation fails or is unsupported, preserve the vault document and report the divergence. Never silently overwrite, migrate, or repair content.
- For repositories not managed by awl, qmd remains the vault-wide search fallback. After creating or substantially editing an Activity, Spec, Plan, Research document, Living document or kb page, run `qmd update` from the vault root when qmd is configured.

## Guides and templates

- [Guides index](references/guides/README.md): living product plan, project knowledge lifecycle, project knowledge base, repository document migration, MuleSoft startup runbook.
- Templates in `assets/templates/`: `activity.md`, `spec.md`, `plan.md`, `research.md`, `product-plan.md`, `kb-schema.md`, `kb-index.md`, `kb-page.md`.
