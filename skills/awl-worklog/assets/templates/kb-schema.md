---
type: kb-schema
repo: {{repo}}
agent: {{agent}}
created: {{created}}
updated: {{created}}
tags: [kb, {{repo}}]
---

# Knowledge base schema — {{repo}}

## Categories

Declare the wiki categories for this repository. The category comes from the path `kb/wiki/<category>/<slug>.md` and is not repeated in frontmatter.

- `concepts/` — definitions, models, domain vocabulary, invariants.
- `entities/` — systems, components, people, organizations, datasets.
- `operations/` — how-to, runbooks, procedures, workflows.
- `comparisons/` — option evaluations, trade-offs, before/after, alternatives.
- `<repo-specific>/` — add only when the categories above do not fit.

## Ingest rules

- Save every primary source as an immutable copy under `kb/raw/` before writing or updating a wiki page.
- Update `kb/index.md` and append to `kb/log.md` on every ingest.
- Set `sources` on the wiki page using managed-store-relative paths (`kb/raw/...`); external URLs are supplementary only.
- Use relative Markdown links between wiki pages; never introduce Obsidian-style `[[...]]` wikilinks.
- Keep raw sources immutable: a changed source becomes a new raw file.

## Query rules

- Start from `kb/index.md` or `awl search --directory kb/wiki ...`.
- Read-only queries are not logged; file a durable answer as a wiki page and log it as `query`/`ingest`.
- Search `kb/raw/` only when tracing a cited source.

## Lint rules

- [ ] Orphan wiki pages not reachable from `index.md` or another page.
- [ ] Broken relative links.
- [ ] Missing or non-existent `sources` entries.
- [ ] `index.md` drift from actual pages.
- [ ] Pages missing required frontmatter (`type`, `repo`, `title`, `status`, `created`, `updated`, `sources`, `tags`).
- [ ] Stale pages contradicted by newer raw sources or research.
- [ ] Set `status: stale` and update `updated` when a page needs review; append a `lint` entry to `kb/log.md`.
