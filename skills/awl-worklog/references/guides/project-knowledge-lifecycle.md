---
type: guide
scope: awl-worklog
status: active
created: 2026-10-17
updated: 2026-12-22
tags: [agent-worklog, documentation, knowledge-lifecycle, git, research]
---

# Project Knowledge Lifecycle — AgentWorklog and Git

## Purpose and governing principle

**AgentWorklog is the agent's writable operational workspace. Git is the project's durable knowledge and implementation record.**

Choose ownership by a document's purpose and reuse value, **not** by its filename, author, development phase, or approval status. Draft requirements, exploratory research, negative experiments and rejected alternatives can all be durable project knowledge. A working note does not become a Git deliverable merely because an agent wrote it, nor does a project specification become operational merely because it was drafted during an activity.

This guide governs **both directions** of the document lifecycle. The [Repository document migration](repository-document-migration.md) guide covers the narrower procedure for moving *operational* materials **out of Git and into AgentWorklog**; apply the ownership test below **before** following that migration procedure. Project-specific repository conventions and approved ADRs still govern repository content. Do not copy global agent instructions into the vault.

## Ownership test

Ask: **Would a future maintainer, reviewer, coding agent or researcher need this information to understand, justify, reproduce, test or evolve the project from a repository checkout?** If yes, its curated, durable form belongs in Git, even if the outcome is inconclusive or the document remains a draft.

Ask: **Is this primarily needed to coordinate the current task or to hold mutable working material before it has become a coherent project result?** If yes, its operational form belongs in AgentWorklog.

When both answers are yes, **split by purpose**: place the coherent project knowledge in Git and retain the execution record, open task notes and links in AgentWorklog. Prefer references over two independently edited copies. If the split would lose essential meaning, prefer a coherent Git project document plus a concise AgentWorklog activity record.

| Knowledge/artifact | Default authoritative home | Notes |
| --- | --- | --- |
| Repository README, code-coupled technical docs, APIs, ontology/model definitions, architecture, user docs | Git | Follow repository conventions and version with the implementation. |
| Project requirements, ORSD, competency questions, acceptance contracts, conceptual/formal models, mapping specifications | Git | `draft` and `proposed` states are acceptable; not necessarily approved or implemented. |
| Curated, project-relevant bibliography and reuse/gap assessment | Git | Include evidence status, sources, versions, limitations and unresolved claims. |
| Durable exploratory findings, comparative studies, rejected approaches, reproducible experiments and negative results | Git | A durable result need not be successful or conclusive. |
| Architectural/product decisions and supersession rationale | Git (ADRs or existing repository decision mechanism) | Keep decision context and rejected alternatives; do not duplicate ADRs into the vault. |
| Activity ownership, worklog, task progress, blocker tracking, session handoffs, verification log | AgentWorklog `Activities/YYYY/MM/` | Link to branch, PR, Git commits and resulting documents. |
| Time-bounded execution plans, implementation checklists and task-scoped planning specifications | AgentWorklog `Plans/YYYY/MM/` and `Specs/YYYY/MM/` | These plan the work; they are not the canonical, durable product requirement. |
| Mutable literature screening notes, raw exploration, partial hypotheses, temporary analysis and scratchpads | AgentWorklog `Research/YYYY/MM/`, `Specs/YYYY/MM/`, or `_research/YYYY/MM/` | Promote durable findings when coherent; preserve honest evidence-status labels. |
| Synthesized repository knowledge (concepts, entities, operations, comparisons) with immutable raw sources | AgentWorklog `kb/` while mutable; promote durable curated knowledge to Git | The kb is the agent's living synthesis; ADRs, glossary, requirements and curated docs move to the repository. |
| Mixed research material | Split deliberately | A project bibliography/assessment may be in Git while a query log and access blockers remain in AgentWorklog. |

This is a **default ownership policy**, not a command to bulk-copy every vault note to Git. Check project-specific decisions, permissions, confidentiality and licensing before promotion.

## Lifecycle and ownership handoff

### 1. Working — AgentWorklog

- At activity kickoff, read current repository instructions, Git state, relevant AgentWorklog records and existing canonical documents. Record actual branch/worktree or `null` for vault-only work; do not invent implementation state.
- Write exploratory notes, plans and progress to AgentWorklog. Label assertions as inspected evidence, inference, hypothesis, recommendation or accepted decision. Cite inspected primary sources, their versions and limitations.
- A **new** draft of a durable project artifact may start in AgentWorklog while being developed; clearly label it `working`, link its activity and identify its intended repository destination. Do not imply that this is already an approved repository specification.
- If a canonical project document **already exists in Git**, edit it on an appropriate Git branch instead of making another mutable canonical copy in the vault. Use AgentWorklog for supporting notes and tracking.

### 2. Qualify — decide which results deserve a project record

Promote material if at least one applies:

- It defines or changes a project requirement, competency question, architecture, semantic assumption, verification criterion, model or interface.
- It provides evidence or design rationale for a decision or a future reevaluation, including rejected or failed approaches.
- It records reproducible methodology, a meaningful experiment/result or an important limitation of a claim.
- A future reader would lose important context about the project if only the activity summary survived.

Do not promote mere status messages, transient tool output, personal filesystem paths, raw copyrighted third-party texts or credentials. An inconclusive experiment with meaningful controls and observations can still qualify; a casual unexamined idea need not.

### 3. Promote — reviewable Git proposal

- Read the latest vault working source and current Git target before writing; check ownership and concurrent edits. Preserve source provenance and exact evidence limits.
- Consolidate the **current, complete meaningful content** into coherent repository Markdown, not necessarily a literal unedited copy. Preserve requirement/CQ IDs, substantive examples, limitations, links, alternatives and negative results. Distinguish still-open claims from approved design.
- For bibliographies, include citation metadata, reviewed sections, source type, version and explicit verification status. Do not include non-redistributable full texts or private data.
- Add or revise files on a feature branch and review them by PR. `draft`, `exploratory`, `proposed`, `accepted`, `rejected` and `superseded` describe the **knowledge status** independently from PR status. PR acceptance does not by itself establish a theorem, scientific novelty or a working implementation.
- Record the destination path, PR and commit SHA in the AgentWorklog activity. Where useful, record the vault document ID/path and a content fingerprint or dated source snapshot. Do not rely on the original migration's `source_commit` as evidence of later, uncommitted vault revisions.
- **Ownership baton:** once the Git PR version becomes the proposed project record, edit that proposal in Git, not both copies. Leave the vault working note as an explicitly noncanonical historical reference or convert it to a concise summary/link after Git content has been verified. Never silently delete meaningful work.

### 4. Integrate and maintain — Git

- After merge, the Git default branch becomes authoritative for that project-record revision; earlier Git history remains the provenance trail. A draft PR is a proposed version, not yet the default-branch baseline.
- Subsequent changes to the project's canonical knowledge are Git changes reviewed with related code, tests, ontology modules and ADRs. Update or supersede documents explicitly; do not rewrite previous completed AgentWorklog activities.
- AgentWorklog continues to track work performed, review gates, outstanding blockers, outcomes and links to the accepted Git artifacts. Avoid mirrored mutable copies and bidirectional synchronization.

## Activity closure, incomplete results and evidence gaps

- An activity can be completed when its **agreed scope and verification** are satisfied; not every research question, license check or later follow-up must be closed. Record remaining gaps and create a subsequent objective when appropriate.
- Conversely, a document being promoted or merged does not automatically complete its activity. Document what was reviewed, what remains hypothetical and what was actually tested.
- Failed or inconclusive research may be promoted with `exploratory` or `inconclusive` status. A negative result is bounded by its setup and assumptions, not a general proof of impossibility.
- Keep `status: completed`, `completed_at`, Outcome and Verification for closed activity notes. Keep already-completed historical activities unchanged.

## Cross-system links and integrity checks

Before declaring a promotion complete:

1. Identify each file's **source and destination**, intended authoritative owner, activity, related PR/branch and actual revision/hash when available.
2. Verify all substantive headings, assertions, ID references, tables, examples and caveats survive consolidation; document deliberate changes, merges or omissions.
3. Verify repository-relative links work from a standalone Git checkout. Do not commit personal absolute Google Drive/Obsidian paths, secrets or inaccessible dependencies required to understand the design.
4. Verify AgentWorklog's links/backlinks resolve to the repository files, PR/commits and affected activities; note any vault note whose authority has changed. Within awl-managed documents use relative Markdown links and project-relative frontmatter references, never Obsidian wikilinks.
5. Verify the repository has only one authoritative **current** version per project artifact. Historical Git versions and explicitly noncanonical working notes do not count as competing current sources.
6. Keep source notes intact until the reviewed Git content is verified; avoid destructive deletion, unreviewed merges or silently overwriting another agent's work.
7. Record actual checks and outcomes, and distinguish content review from executable tests or formal proofs.

## Policy for an existing Git-to-vault migration

If a prior operational migration is later found to have moved durable project knowledge out of Git:

1. Preserve the completed migration activity as accurate historical evidence; do not edit it retroactively.
2. Audit the **current vault revision** against the **original Git revision**. The vault may have gained new substantive content since migration; an old Git commit is not enough.
3. Classify each current section as durable project record or operational process trace. Decide whether to restore the full document or consolidate/split it; use a new activity and PR for the work.
4. Promote the reviewed durable form to Git and verify its completeness, links, status and provenance. Keep the vault note intact until verification.
5. Mark the vault note as noncanonical or replace it with a short operational summary/reference only **after** successful Git promotion and with permission to change that note; do not keep two mutable authoritative copies.
6. Do not merge an existing PR solely because these policy steps are proposed; review the actual diff and repository state separately.

## Causae application — classification, not an executed migration

This policy was prompted by Causae PR #1 and its four subsequent vault refinements. The following is a proposed ownership target, not an assertion that files have moved or been approved:

| Current vault artifact | Durable Git outcome to review | Worklog remainder |
| --- | --- | --- |
| Causae ORSD (draft) | Coherent, status-labeled ontology requirements specification | Research task progress, outstanding review gates |
| CQ-01–CQ-18 catalog | Versioned CQ/acceptance contract, including future-only questions and limitations | Fixture preparation notes and execution checklists |
| Annotated bibliography (25 candidate sources) | Curated evidence register with verification statuses and unresolved citations | Temporary search queries/access issues, if not essential to reproduce claims |
| Ontology reuse assessment | Versioned comparison, rationale, gaps and rejected/deferred options | Screening/progress notes |

Do not change or merge PR #1, move files, edit Causae's four current specs or close its active validation activity as part of adopting this guide. First confirm ownership/versions and agree on a separate cutover objective.

## Related guidance

- [Repository document migration](repository-document-migration.md) — narrow Git-to-vault operational cleanup procedure; this lifecycle guide governs classification and promotion in either direction.
- [Project knowledge base (kb)](project-knowledge-base.md) — how the agent-maintained kb organizes raw sources and curated wiki pages.
- AgentWorklog templates in this skill at `assets/templates/` — activity, specification, plan, research, living-plan and kb frontmatter and conventions.
