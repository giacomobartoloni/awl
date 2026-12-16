# ADR 0002 — Make the Git Common-Dir Binding the Sole Operational Configuration

- **Status:** Accepted by the project owner on 2026-12-16; implementation in the `feat/source-repository-transparency` branch
- **Date:** 2026-12-16
- **Decision makers:** Project owner
- **Product:** AgentWorklog CLI (`awl`)
- **Supersedes (configuration decision only):** [Project configuration and worktree resolution](../design/2026-11-04-project-config-and-worktree-resolution.md), the mandatory-source-configuration parts of [CLI command context and project selection](../design/2026-11-06-cli-command-context-and-project-selection.md), and the `init` ignore-rule behavior defined by the AgentWorklog spec `2026-11-17-awl-init-gitignore-safety-spec`

## Context

The 2026-11-04 decision made `.awl/project.yaml` a mandatory, version-controllable source-project declaration and stored the operational binding in `<git-common-dir>/awl/local.yaml`. Resolution required both files and compared them field by field.

That model has three costs:

1. **Branch coupling.** A source checkout or branch that does not carry `.awl/project.yaml` cannot resolve an already initialized project, even though the memory store is shared by every worktree and independent of the source branch.
2. **Working-tree footprint.** Adopting AWL on a repository required committing an AWL-specific file and editing `.gitignore`, which is unwanted when AWL is a personal or agent-side tool on third-party code.
3. **Duplicate representation.** Two files described the same slug, remote URL and remote branch, so they could drift and needed cross-file repair logic.

TokenSave demonstrates that Git itself is sufficient to recognize a repository, and that source-checkout configuration can be optional. AWL's memory, unlike a derived index, is not reconstructible from source, so initialization must stay explicit.

## Decision

The canonical local binding `<git-common-dir>/awl/local.yaml` is the **sole operational source of project configuration**. The source repository does not need to know about AWL.

1. **Canonical binding is authoritative.** Resolution reads the canonical binding only. It is shared by all linked worktrees of the same Git repository and is independent of the checked-out branch.
2. **Legacy declaration is optional.** `.awl/project.yaml` is deprecated but supported as a read-only legacy declaration. When present it is validated against the binding; any slug, remote URL or branch difference fails closed with `PROJECT_CONFLICT`; malformed content fails with an invalid-configuration error. When absent, resolution succeeds.
3. **No source working-tree writes.** `init` does not create `.awl/`, `.awl/project.yaml` or `.gitignore` content, and never modifies existing `.gitignore` bytes. `--no-update-gitignore` is accepted as a deprecated no-op.
4. **No destructive migration.** Ordinary resolution never writes a legacy declaration. Explicit configuration commands may update one that already exists, and never create it: `remote add` fills only an empty legacy `storage.remote`/`storage.remoteBranch`; `remote set-branch` may also rewrite a non-empty legacy `storage.remoteBranch` in the invoking worktree so the declaration stays coherent with the canonical binding. `init` never writes it.
5. **Explicit association.** A fresh clone is not automatically associated with an existing memory store. Initialization and remote configuration remain explicit; no global registry, discovery, or implicit initialization is introduced.

### Resolution matrix

| Canonical binding | `.awl/project.yaml` | Result |
|---|---|---|
| Valid | Absent | Resolve |
| Valid | Coherent | Resolve |
| Valid | Incompatible | `PROJECT_CONFLICT` |
| Valid | Malformed | invalid-configuration error |
| Absent | Absent | `PROJECT_NOT_INITIALIZED` |
| Absent | Present | `PROJECT_NOT_INITIALIZED` |
| Corrupt or unsafe | Any | error |

## Consequences

### Positive

- AWL works from every linked worktree and from any branch, including branches created before AWL was adopted.
- Adopting AWL on a shared or third-party repository requires no tracked change and no ignore-rule change.
- One representation of the project configuration, so slug, remote and branch cannot drift between files.
- Existing installations keep working; legacy declarations remain a detectable, fail-closed declaration.

### Costs and constraints

- Configuration no longer travels through Git. A new clone on another machine must be initialized and bound explicitly. This is accepted: cloning a repository should not silently attach it to a possibly private memory store.
- A legacy declaration can still be committed by users; it is tolerated, validated and documented as deprecated, not removed.
- Configuration commands update only the declaration in the invoking worktree. Another linked worktree whose committed declaration still names the previous remote or branch fails closed with `PROJECT_CONFLICT` until its declaration is made coherent (update it or check out a branch without it); AWL does not rewrite sibling working trees.
- A canonical binding that is a symlink or non-regular file, or a configuration directory replaced by a symlink, is rejected with `UNSAFE_PATH` before any read.
- Doctor and recovery must treat the declaration as optional; their diagnostics changed accordingly.
- If a future requirement for portable configuration appears, it must be satisfied without reintroducing a mandatory source file.
- `init` reads and validates configuration again under `init.lock` before reusing or creating state, so a concurrent configuration change is observed or fails closed rather than being overwritten.

## Alternatives considered

- **Keep `project.yaml` mandatory but tolerate its absence on reads:** rejected; it keeps two representations and leaves branch coupling in place.
- **Remove legacy support entirely:** rejected; it would break existing installations and remove a useful conflict signal, contrary to the no-destructive-migration constraint.
- **Introduce a per-machine global project registry:** rejected as YAGNI; no concrete requirement exists and it would add a discovery surface.
- **Automatic initialization, as TokenSave does for derived indexes:** rejected; AWL memory is not reconstructible from source, so implicit initialization risks losing or duplicating durable memory.

## Scope and implementation status

**Implemented:** resolver, `init`, `remote add`, `remote set-branch`, `doctor`, `recover`, deprecation of `.gitignore` editing, and regression tests for absent, coherent, conflicting and malformed legacy declarations.

**Not in scope:** deleting user files, remote history migration, cross-clone configuration portability, and managed-store layout changes.

## Review trigger

Revisit only if a validated requirement demands configuration portability across clones or machines, or if evidence shows that tolerated legacy declarations cause repeated operational confusion. Document supersession with another ADR rather than rewriting this decision.
