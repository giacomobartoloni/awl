package awl

import (
	"flag"
	"os"
	"path/filepath"
)

const recoveryWarning = "Only history reachable from the configured remote branch was recovered; local-only commits may be lost and continuity with the previous checkpoint is unproven."

func (c *cli) commandRecover(fs *flag.FlagSet, args []string) int {
	fs.BoolVar(&c.jsonOut, "json", false, "machine-readable recovery result")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return c.emitError(fail("USAGE", "recover accepts only --json"))
	}
	p, oid, err := recoverManaged(c.explicit)
	if err != nil {
		return c.emitError(err)
	}
	return c.emit(result{
		Status: "recovered", Project: p.Slug, Commit: oid,
		RemoteCommit: oid, RemoteBranch: p.RemoteBranch,
		Continuity: "unproven", Warning: recoveryWarning,
	})
}

// Recover is intentionally not init followed by sync: there must never be
// a bootstrap or a push, and the bound path must remain absent until ready.
func recoverManaged(explicit string) (project, string, error) {
	root, common, err := source()
	if err != nil {
		return project{}, "", err
	}
	dir := filepath.Join(common, "awl")
	st, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return project{}, "", fail("PROJECT_NOT_INITIALIZED", "recover requires an existing canonical binding")
	}
	if err != nil {
		return project{}, "", err
	}
	if !st.IsDir() {
		return project{}, "", fail("UNSAFE_PATH", "canonical configuration directory is unsafe")
	}
	// Same lock order as setRemoteBranch: sync first, then init.
	unlockSync, err := flock(filepath.Join(dir, "sync.lock"))
	if err != nil {
		return project{}, "", err
	}
	defer unlockSync()
	unlockInit, err := flock(filepath.Join(dir, "init.lock"))
	if err != nil {
		return project{}, "", err
	}
	defer unlockInit()

	// Preflight before parsing: never read a FIFO or redirected config. The
	// canonical binding is required; a legacy source declaration is optional.
	if _, e := doctorConfigPresent(filepath.Join(root, ".awl", "project.yaml")); e != nil {
		return project{}, "", fail("UNSAFE_PATH", "recovery requires ordinary accessible configuration files")
	}
	ok, e := doctorConfigPresent(filepath.Join(dir, "local.yaml"))
	if e != nil {
		return project{}, "", fail("UNSAFE_PATH", "recovery requires ordinary accessible configuration files")
	}
	if !ok {
		return project{}, "", fail("PROJECT_NOT_INITIALIZED", "recover requires an existing canonical binding")
	}
	p, err := resolveBinding(explicit)
	if err != nil {
		return project{}, "", err
	}
	if !validRecoveryPath(p) {
		return project{}, "", fail("RECOVERY_UNSAFE_PATH", "recover requires a clean absolute storage path outside the source worktree and its Git directory")
	}
	if p.Remote == "" {
		// Preserve the diagnostic for an already initialized local store.
		if err := recoveryDestination(p); err != nil {
			return project{}, "", err
		}
		return project{}, "", fail("REMOTE_NOT_CONFIGURED", "recover requires a configured remote branch")
	}
	parent, err := openRecoveryParent(filepath.Dir(p.GitDir), true, p.Root, p.Common)
	if err != nil {
		return project{}, "", err
	}
	defer parent.close()
	if err := recoveryDestination(p); err != nil {
		return project{}, "", err
	}
	if err := parent.recheck(); err != nil {
		return project{}, "", err
	}

	// Git works in private scratch space independently of the bound path.
	// Installation copies the verified store into a sibling on the destination
	// filesystem using the pinned parent.
	stage, err := os.MkdirTemp("", "awl-recover-")
	if err != nil {
		return project{}, "", fail("RECOVERY_STAGE_FAILED", "recover cannot create private scratch storage")
	}
	defer os.RemoveAll(stage)
	staged := p
	staged.GitDir = stage
	if _, err := gitText("", nil, nil, "init", "--bare", "--template=", stage); err != nil {
		return project{}, "", err
	}
	oid, err := remoteHead(staged)
	if err != nil {
		return project{}, "", err
	}
	if oid == "" {
		return project{}, "", fail("RECOVERY_REMOTE_MISSING", "configured remote branch does not exist; nothing was published")
	}
	if err := fetchRemoteHead(staged, oid); err != nil {
		// If the branch disappeared or moved before fetch, report that
		// explicitly rather than treating it as first publication.
		actual, readErr := remoteHead(staged)
		if coded(err).Code == "SYNC_REMOTE_CHANGED" || readErr == nil && actual != oid {
			return project{}, "", fail("SYNC_REMOTE_CHANGED", "remote branch changed during recovery; retry recover")
		}
		return project{}, "", err
	}
	if err := validateImportedHistory(staged, oid); err != nil {
		return project{}, "", err
	}
	if _, err := gitText(stage, nil, nil, "fsck", "--full", "--no-reflogs", oid); err != nil {
		return project{}, "", fail("SYNC_UNSUPPORTED_HISTORY", "imported Git objects failed integrity verification")
	}
	if _, err := gitText(stage, nil, nil, "update-ref", managedRef, oid); err != nil {
		return project{}, "", err
	}
	// The checkpoint remains private until the remote tip and binding have
	// been confirmed again, after copying to the destination filesystem.
	if err := checkpointRemote(staged, oid); err != nil {
		return project{}, "", err
	}
	confirm := func() error {
		actual, err := remoteHead(staged)
		if err != nil {
			return fail("SYNC_OUTCOME_UNKNOWN", "remote confirmation unavailable; no storage installed; retry recover")
		}
		if actual != oid {
			return fail("SYNC_REMOTE_CHANGED", "remote branch moved during recovery; retry recover")
		}
		current, err := resolveBinding(explicit)
		if err != nil {
			return err
		}
		if current != p {
			return fail("PROJECT_CONFLICT", "project binding changed during recovery")
		}
		return nil
	}
	if err := parent.install(stage, filepath.Base(p.GitDir), confirm); err != nil {
		return project{}, "", err
	}
	return p, oid, nil
}

func recoveryDestination(p project) error {
	err := managedStorage(p.GitDir)
	if err != nil {
		switch coded(err).Code {
		case "MANAGED_REPO_MISSING":
			return nil
		case "UNSAFE_PATH":
			return fail("RECOVERY_DESTINATION_EXISTS", "configured path is occupied; recovery will not replace it")
		default:
			return err
		}
	}
	// An unrelated directory is an occupied path, not necessarily a corrupt
	// Git repository. Recognize partial Git layout without trying to fix it.
	entries, err := os.ReadDir(p.GitDir)
	if err != nil {
		return fail("MANAGED_REPO_INACCESSIBLE", "existing managed storage is unreadable")
	}
	gitLayout := false
	for _, entry := range entries {
		switch entry.Name() {
		case "HEAD", "objects", "refs", "config", "packed-refs", "reftable":
			gitLayout = true
		}
	}
	if !gitLayout {
		return fail("RECOVERY_DESTINATION_EXISTS", "configured path is occupied by a non-Git directory")
	}
	// Local diagnostic only: never fetch objects from an existing store.
	var report doctorReport
	if !report.inspectStorage(p) {
		return fail("MANAGED_REPO_CORRUPT", "existing managed storage is unreadable, unsupported or corrupt; inspect it without replacing it")
	}
	return fail("MANAGED_REPO_EXISTS", "managed storage already exists; use ordinary awl commands")
}
