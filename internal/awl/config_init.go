package awl

import (
	"fmt"
	"os"
	"path/filepath"
)

// initState is the configuration init decides on: the canonical binding when
// present, optionally alongside a validated legacy declaration.
type initState struct {
	bind, legacy            binding
	bindPresent, legPresent bool
}

// readInitState reads the canonical binding and optional legacy declaration.
// The canonical binding is authoritative; a legacy declaration is only
// validated against it and never created or rewritten by init.
func readInitState(root, localPath string) (initState, error) {
	s := initState{}
	bind, err := parseLocal(localPath)
	switch {
	case err == nil:
		s.bind, s.bindPresent = bind, true
	case os.IsNotExist(err):
	default:
		return s, err
	}
	legacy, present, err := readLegacyProject(filepath.Join(root, ".awl", "project.yaml"))
	if err != nil {
		return s, err
	}
	s.legacy, s.legPresent = legacy, present
	if s.bindPresent && s.legPresent && (legacy.Slug != bind.Slug || legacy.Remote != bind.Remote || legacy.RemoteBranch != bind.RemoteBranch) {
		return s, fail("PROJECT_CONFLICT", "canonical project binding conflicts with source configuration")
	}
	return s, nil
}

// initRequest is the effective configuration requested by one init call.
type initRequest struct {
	slug, remote, remoteBranch string
	bindingPresent             bool
}

// resolveInitRequest combines command-line flags with the existing identity
// and rejects requests that would conflict with or silently change it.
func resolveInitRequest(s initState, slug, remote, requestedBranch, repoDir, explicit, root, common string) (initRequest, error) {
	existing, initialized := binding{}, false
	switch {
	case s.bindPresent:
		existing, initialized = s.bind, true
	case s.legPresent:
		existing, initialized = s.legacy, true
	}
	if initialized {
		if slug != "" && slug != existing.Slug {
			return initRequest{}, fail("PROJECT_CONFLICT", "init slug differs from existing configuration")
		}
		slug = existing.Slug
	} else {
		if slug == "" {
			var e error
			slug, e = repositorySlug(root, common)
			if e != nil {
				return initRequest{}, e
			}
		}
		if !slugPattern.MatchString(slug) {
			return initRequest{}, fail("INVALID_SLUG", "new project requires a valid --slug")
		}
	}
	if explicit != "" && explicit != slug {
		return initRequest{}, fail("PROJECT_CONFLICT", "--project disagrees with source project")
	}
	remote, err := resolveRemote(remote, existing.Remote)
	if err != nil {
		return initRequest{}, err
	}
	remoteBranch := requestedBranch
	if initialized {
		if remote != "" && remote != existing.Remote {
			return initRequest{}, fail("REMOTE_CHANGE_REQUIRES_COMMAND", "run awl init without --remote, then awl remote add")
		}
		if remote == "" {
			remote = existing.Remote
		}
		if existing.Remote != "" {
			if requestedBranch != "" && requestedBranch != existing.RemoteBranch {
				return initRequest{}, fail("REMOTE_ALREADY_CONFIGURED", "changing the remote branch requires a separate migration")
			}
			remoteBranch = existing.RemoteBranch
		}
	}
	if requestedBranch != "" && remote == "" {
		return initRequest{}, fail("REMOTE_REQUIRED", "--remote-branch requires a remote URL")
	}
	if remoteBranch == "" {
		remoteBranch = defaultRemoteBranch
	}
	if e := validRemote(remote); e != nil {
		return initRequest{}, e
	}
	if repoDir != "" {
		if e := validateRepoDir(repoDir, root, common); e != nil {
			return initRequest{}, e
		}
		if s.bindPresent {
			if repoDir != s.bind.LocalRepo {
				return initRequest{}, fail("PROJECT_CONFLICT", "--repo-dir cannot relocate an initialized project")
			}
		} else if _, e := os.Lstat(repoDir); e == nil {
			return initRequest{}, fail("REPO_DIR_EXISTS", "explicit repository directory already exists")
		} else if !os.IsNotExist(e) {
			return initRequest{}, e
		}
	}
	return initRequest{slug: slug, remote: remote, remoteBranch: remoteBranch, bindingPresent: s.bindPresent}, nil
}

// initializeWithBranch creates a canonical binding, or reuses the identity of
// an initialized project. A present legacy declaration is validated but never
// written, and no file is created in the source working tree.
func initializeWithBranch(slug, remote, requestedBranch, repoDir, explicit string) (project, error) {
	if requestedBranch != "" {
		if e := validRemoteBranch(requestedBranch); e != nil {
			return project{}, e
		}
	}
	root, common, e := source()
	if e != nil {
		return project{}, e
	}
	configDir := filepath.Join(common, "awl")
	localPath := filepath.Join(configDir, "local.yaml")

	// A configuration directory that already exists must be a real directory
	// before any preflight reads through it. An absent directory is fine: the
	// locked section below creates it only after validation succeeds.
	if st, err := os.Lstat(configDir); err == nil && (st.Mode()&os.ModeSymlink != 0 || !st.IsDir()) {
		return project{}, fail("UNSAFE_PATH", "configuration directory is not an ordinary directory")
	} else if err != nil && !os.IsNotExist(err) {
		return project{}, err
	}
	// Preflight rejects requests that are already invalid against the current
	// configuration before init creates its lock file. The result is discarded:
	// every value that decides the outcome is re-read under init.lock below.
	pre, e := readInitState(root, localPath)
	if e != nil {
		return project{}, e
	}
	if _, e = resolveInitRequest(pre, slug, remote, requestedBranch, repoDir, explicit, root, common); e != nil {
		return project{}, e
	}

	if e = validateOptionalLocalLink(root, common); e != nil {
		return project{}, e
	}
	if e = noSymlinkDir(configDir); e != nil {
		return project{}, e
	}
	unlock, e := flock(filepath.Join(configDir, "init.lock"))
	if e != nil {
		return project{}, e
	}
	defer unlock()
	// Read configuration only under the lock every configuration writer takes,
	// so the decision below uses the latest binding or a post-race conflict.
	state, e := readInitState(root, localPath)
	if e != nil {
		return project{}, e
	}
	// Re-resolve against the locked state: a concurrent writer may have
	// changed the binding between preflight and lock acquisition.
	req, e := resolveInitRequest(state, slug, remote, requestedBranch, repoDir, explicit, root, common)
	if e != nil {
		return project{}, e
	}
	slug, remote, remoteBranch := req.slug, req.remote, req.remoteBranch
	if req.bindingPresent {
		bind := state.bind
		if e = managedStorage(bind.LocalRepo); e != nil {
			return project{}, e
		}
		p := project{Root: root, Common: common, Slug: bind.Slug, Remote: bind.Remote, RemoteBranch: bind.RemoteBranch, GitDir: bind.LocalRepo}
		if _, e = headCommit(p); e != nil {
			return project{}, e
		}
		return p, nil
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
