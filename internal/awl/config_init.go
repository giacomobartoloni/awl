package awl

import (
	"fmt"
	"os"
	"path/filepath"
)

// initializeWithBranch creates a canonical binding, or reuses the identity of
// an initialized project. A present legacy declaration is validated but never
// written, and no file is created in the source working tree.
func initializeWithBranch(slug, remote, requestedBranch, repoDir, explicit string) (project, error) {
	branchProvided := requestedBranch != ""
	if branchProvided {
		if e := validRemoteBranch(requestedBranch); e != nil {
			return project{}, e
		}
	}
	root, common, e := source()
	if e != nil {
		return project{}, e
	}
	// The canonical binding is authoritative. A legacy source declaration is
	// only read to preserve an existing identity; init never creates one and
	// never touches the source .gitignore.
	localPath := filepath.Join(common, "awl", "local.yaml")
	bind, bindErr := parseLocal(localPath)
	bindingPresent := bindErr == nil
	if bindErr != nil && !os.IsNotExist(bindErr) {
		return project{}, bindErr
	}
	legacy, legacyPresent, e := readLegacyProject(filepath.Join(root, ".awl", "project.yaml"))
	if e != nil {
		return project{}, e
	}
	if legacyPresent && bindingPresent {
		if legacy.Slug != bind.Slug || legacy.Remote != bind.Remote || legacy.RemoteBranch != bind.RemoteBranch {
			return project{}, fail("PROJECT_CONFLICT", "canonical project binding conflicts with source configuration")
		}
	}
	existing, initialized := binding{}, false
	switch {
	case bindingPresent:
		existing, initialized = bind, true
	case legacyPresent:
		existing, initialized = legacy, true
	}
	if initialized {
		if slug != "" && slug != existing.Slug {
			return project{}, fail("PROJECT_CONFLICT", "init slug differs from existing configuration")
		}
		slug = existing.Slug
	} else {
		if slug == "" {
			slug, e = repositorySlug(root, common)
			if e != nil {
				return project{}, e
			}
		}
		if !slugPattern.MatchString(slug) {
			return project{}, fail("INVALID_SLUG", "new project requires a valid --slug")
		}
	}
	if explicit != "" && explicit != slug {
		return project{}, fail("PROJECT_CONFLICT", "--project disagrees with source project")
	}
	remoteBranch := requestedBranch
	if initialized {
		if remote != "" && remote != existing.Remote {
			return project{}, fail("REMOTE_CHANGE_REQUIRES_COMMAND", "run awl init without --remote, then awl remote add")
		}
		if remote == "" {
			remote = existing.Remote
		}
		if existing.Remote != "" {
			if branchProvided && requestedBranch != existing.RemoteBranch {
				return project{}, fail("REMOTE_ALREADY_CONFIGURED", "changing the remote branch requires a separate migration")
			}
			remoteBranch = existing.RemoteBranch
		}
	}
	if remoteBranch == "" {
		remoteBranch = defaultRemoteBranch
	}
	if branchProvided && remote == "" {
		return project{}, fail("REMOTE_REQUIRED", "--remote-branch requires a remote URL")
	}
	if e = validRemote(remote); e != nil {
		return project{}, e
	}
	if repoDir != "" {
		if e = validateRepoDir(repoDir, root, common); e != nil {
			return project{}, e
		}
		if bindingPresent {
			if repoDir != bind.LocalRepo {
				return project{}, fail("PROJECT_CONFLICT", "--repo-dir cannot relocate an initialized project")
			}
		} else if _, targetErr := os.Lstat(repoDir); targetErr == nil {
			return project{}, fail("REPO_DIR_EXISTS", "explicit repository directory already exists")
		} else if !os.IsNotExist(targetErr) {
			return project{}, targetErr
		}
	}
	if e = noSymlinkDir(filepath.Join(common, "awl")); e != nil {
		return project{}, e
	}
	unlock, e := flock(filepath.Join(common, "awl", "init.lock"))
	if e != nil {
		return project{}, e
	}
	defer unlock()
	if e = validateOptionalLocalLink(root, common); e != nil {
		return project{}, e
	}
	if bindingPresent {
		if e = managedStorage(bind.LocalRepo); e != nil {
			return project{}, e
		}
		p := project{Root: root, Common: common, Slug: bind.Slug, Remote: bind.Remote, RemoteBranch: bind.RemoteBranch, GitDir: bind.LocalRepo}
		if _, e = headCommit(p); e != nil {
			return project{}, e
		}
		return p, nil
	}
	// The binding was read before the lock: another command may have created it
	// meanwhile. Re-check before creating a store, so a lost race fails closed
	// instead of leaving a second managed repository behind.
	_, freshErr := parseLocal(localPath)
	if freshErr == nil {
		return project{}, fail("PROJECT_CONFLICT", "project was initialized concurrently; re-run awl init")
	}
	if !os.IsNotExist(freshErr) {
		return project{}, freshErr
	}
	user, email, e := identity(root)
	if e != nil {
		return project{}, e
	}
	dest := repoDir
	if dest == "" {
		data, err := appDataHome()
		if err != nil {
			return project{}, err
		}
		base := filepath.Join(data, "awl", "repos")
		if err = os.MkdirAll(base, 0700); err != nil {
			return project{}, err
		}
		nonce, err := randomID()
		if err != nil {
			return project{}, err
		}
		dest = filepath.Join(base, slug+"-"+nonce)
	} else {
		// Only a new, explicitly named directory is accepted. Never let
		// git init --bare reuse or modify an existing user-owned path.
		if err := os.Mkdir(dest, 0700); err != nil {
			if os.IsExist(err) {
				return project{}, fail("REPO_DIR_EXISTS", "explicit repository directory already exists")
			}
			return project{}, fail("INVALID_REPO_DIR", "cannot create explicit repository directory: "+err.Error())
		}
	}
	if _, e = gitText("", nil, nil, "init", "--bare", dest); e != nil {
		return project{}, e
	}
	p := project{Root: root, Common: common, Slug: slug, Remote: remote, RemoteBranch: remoteBranch, GitDir: dest, UserName: user, UserEmail: email}
	// An empty initial tree is a bootstrap state, not an audited mutation request.
	tree, e := gitText(dest, nil, []byte{}, "hash-object", "-w", "-t", "tree", "--stdin")
	if e != nil {
		return project{}, e
	}
	initial, e := gitText(dest, p.commitEnv(), []byte("awl bootstrap\n"), "commit-tree", tree)
	if e != nil {
		return project{}, e
	}
	if _, e = gitText(dest, nil, nil, "update-ref", managedRef, initial); e != nil {
		return project{}, e
	}
	local := fmt.Sprintf("schema: 1\nbinding:\n  slug: %s\n", slug)
	if remote != "" {
		local += fmt.Sprintf("  remote: %s\n", remote)
		if remoteBranch != defaultRemoteBranch {
			local += fmt.Sprintf("  remoteBranch: %s\n", remoteBranch)
		}
	}
	local += fmt.Sprintf("storage:\n  localRepo: %s\n", dest)
	if e = atomicNewFile(localPath, []byte(local)); e != nil {
		return project{}, e
	}
	return p, nil
}
