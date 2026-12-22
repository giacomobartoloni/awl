---
type: guide
scope: awl-worklog
status: active
created: 2026-10-15
updated: 2026-12-22
tags: [agent-worklog, product, roadmap, convention]
---

# Living Product Plan

## Contents

- [Purpose](#purpose) · [Location and naming](#location-and-naming) · [Frontmatter](#frontmatter) · [Document layout](#document-layout)
- [Feature register](#feature-register) · [Decision register](#decision-register) · [Update protocol](#update-protocol) · [Update ritual](#update-ritual)
- [Boundaries — keep OUT](#boundaries--keep-out)

## Purpose

Define one long-lived product artifact per product: a living document that holds the product vision, a feature register, and an append-only decision register, and that is updated as choices are made and features are added or removed.

The plan is a **thin staging and index**, not a container for implementation detail. Real work continues to live in `Activities/`, `Specs/`, `Plans/`, and `Research/`, which the plan links to.

## Location and naming

| Artifact | Path |
|---|---|
| The living plan | `AgentWorklog/<repo-slug>/Living/ProductPlan.md` (optional; create only if the repo has a product-focused roadmap) |
| Other living documents | `AgentWorklog/<repo-slug>/Living/<Name>.md` (for example `OperatingModel.md`) |
| Template | `assets/templates/product-plan.md` in the `awl-worklog` skill |
| This guide | `references/guides/living-product-plan.md` in the `awl-worklog` skill |

- **Optional, not mandatory.** Create a product plan only when the work is product-facing (multiple features, users, or a roadmap spanning branches/iterations). Projects that are tooling, research, spikes, or infrastructure may not need one.
- One plan per product. The file name is **stable and undated**; it represents current state across many branches.
- Do not create a dated copy. History lives in the decision register, not in the file name.
- In `<repo-slug>/_dashboard.md`, link the plan only. Never duplicate its feature or decision content.

## Frontmatter

```yaml
---
type: product-plan
schema_version: 1
repo: <repo-slug>
owner: <human decision-maker>
agent: <canonical agent name>
created: YYYY-MM-DD
updated: YYYY-MM-DD
last_reviewed: YYYY-MM-DD
tags: [product-plan, <repo-slug>]
---
```

- `updated` changes on every edit; `last_reviewed` only after a full review pass.
- Omit `branch`: the plan spans branches. Provenance lives in the linked Activities.

## Document layout

```markdown
# <Product> — Living Product Plan

## Vision and positioning
## Boundaries and success signals
## Feature register
## Decision register
## Open questions
```

## Feature register

One card per feature, **ordered by ID, never reordered by priority**:

```markdown
### F001 — <short title>
- Status: proposed            # proposed | planned | active | shipped | dropped | retired
- Priority: P0                # P0 next | P1 after | P2 optional (priority is NOT a delivery commitment)
- Outcome: <observable result for the user>
- Evidence: [<research or source>](../Research/YYYY/MM/YYYY-MM-DD-<topic>-research.md) / https://...
- Delivery: [activity](../Activities/YYYY/MM/YYYY-MM-DD-<topic>.md) · [spec](../Specs/YYYY/MM/YYYY-MM-DD-<topic>-spec.md) · [plan](../Plans/YYYY/MM/YYYY-MM-DD-<topic>-plan.md)
- Decision: [D001](#d001)  ·  Created YYYY-MM-DD · Updated YYYY-MM-DD
```

Status meaning: `proposed` (idea, unvalidated) → `planned` (accepted, not started) → `active` (in progress) → `shipped`. Terminal states: `dropped` (abandoned before shipping), `retired` (removed after shipping).

## Decision register

Append-only. **Decisions are never rewritten or deleted.** A reversal is a new decision with `Supersedes`.

```markdown
### D001
- Date: YYYY-MM-DD · Action: add     # add | drop | retire | reprioritize | vision | supersede
- Affects: F001 · Change: absent -> proposed
- Rationale: ...
- Evidence: [<research or source>](../Research/YYYY/MM/YYYY-MM-DD-<topic>-research.md)
- Authority: <owner request | delegated mandate>
- Review trigger: <a verifiable event, threshold, or date>
- Supersedes: none
```

Every `add`, `drop`, `retire`, `reprioritize`, and substantive vision change produces a decision. A review trigger must be verifiable (an event, a threshold, or a date).

## Update protocol

- **Add a feature** → assign `F<max+1>`, never reuse an ID. Set status `proposed`, write the outcome and evidence, and record an `add` decision. An unvalidated hypothesis must be labeled as such.
- **Drop / remove a feature** → keep the card; set status `dropped` or `retired`; record a decision with the reason and a re-review condition.
- **Record a decision** → append `D<max+1>`; existing decisions stay untouched.
- **Reprioritize** → change only priority, the `Updated` date, and the new decision reference; record `P1 -> P0`, rationale, and evidence.

Agents may propose; commitments require documented authority.

## Update ritual

Update the plan after: scope decisions, new evidence, a release, a drop, or the closing of a relevant Activity. The owner runs a monthly review **and** a review whenever a trigger fires.

- Each relevant Activity links to the plan and the feature; the plan links back to Activity, Spec, and Plan.
- Do not retro-edit completed Activity notes to add backlinks.
- Before saving: re-read the current file, verify IDs and links, apply local edits, and review the diff. One editor at a time.
- If an external indexer is configured for the worklog (for example qmd), refresh it from the workspace root after creating or substantially editing the plan.

## Boundaries — keep OUT

Deliberately excluded from the living plan:

- Executable checklists and task breakdowns (those belong in a Plan).
- Session chronologies and working notes (those belong in an Activity).
- Implementation detail, code snippets, file paths.
- Full research documents (link the research instead).
- Architecture Decision Records (link the repository ADR instead).

Also: no duplicated backlog, no priority implied by ordering, no rewritten decisions. Keep the plan plain Markdown with **relative Markdown links**; do not require Dataview, Bases, or Obsidian-style `[[...]]` wikilinks.

## Worked example

Start from `assets/templates/product-plan.md`. Seed the plan from a cross-repository research note under `AgentWorklog/_research/YYYY/MM/YYYY-MM-DD-<topic>.md` when the product vision and features need to be captured for the first time.
