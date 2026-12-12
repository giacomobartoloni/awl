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

	// Preflight before parsing: never read a FIFO or redirected config.
	for _, path := range []string{filepath.Join(root, ".awl", "project.yaml"), filepath.Join(dir, "local.yaml")} {
		ok, e := doctorConfigPresent(path)
		if e != nil {
			return project{}, "", fail("UNSAFE_PATH", "recovery requires ordinary accessible configuration files")
		}
		if !ok {
			return project{}, "", fail("PROJECT_NOT_INITIALIZED", "recover requires existing project configuration and canonical binding")
		}
	}
	p, err := resolveBinding(explicit)
	if err != nil {
		return project{}, "", err
	}
	if err := recoveryDestination(p); err != nil {
		return project{}, "", err
	}
	if p.Remote == "" {
		return project{}, "", fail("REMOTE_NOT_CONFIGURED", "recover requires a configured remote branch")
	}
	if err := validateRepoDir(p.GitDir, p.Root, p.Common); err != nil {
		return project{}, "", err
	}

	// Stage on the destination filesystem, with a unique private name.
	stage, err := os.MkdirTemp(filepath.Dir(p.GitDir), ".awl-recover-")
	if err != nil {
		return project{}, "", fail("RECOVERY_STAGE_FAILED", "cannot create private recovery directory")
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
	if err := verifyRemote(staged, oid); err != nil {
		switch coded(err).Code {
		case "SYNC_OUTCOME_UNKNOWN":
			return project{}, "", fail("SYNC_OUTCOME_UNKNOWN", "remote confirmation unavailable; no storage installed; retry recover")
		case "SYNC_REMOTE_CHANGED":
			return project{}, "", fail("SYNC_REMOTE_CHANGED", "remote branch moved during recovery; retry recover")
		default:
			return project{}, "", err
		}
	}
	// Recheck configuration in case it was edited outside the CLI.
	current, err := resolveBinding(explicit)
	if err != nil {
		return project{}, "", err
	}
	if current != p {
		return project{}, "", fail("PROJECT_CONFLICT", "project binding changed during recovery")
	}
	if err := validateRepoDir(p.GitDir, p.Root, p.Common); err != nil {
		return project{}, "", err
	}
	// Plain os.Rename can replace an empty directory on Unix. Publish
	// exclusively, even if an external process creates the path meanwhile.
	if err := publishRecoveredStore(stage, p.GitDir); err != nil {
		if _, e := os.Lstat(p.GitDir); e == nil {
			return project{}, "", fail("RECOVERY_DESTINATION_EXISTS", "managed storage appeared during recovery; it was not replaced")
		}
		return project{}, "", fail("RECOVERY_INSTALL_FAILED", "cannot install recovered storage without replacing an existing path")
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
