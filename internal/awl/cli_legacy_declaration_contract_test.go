package awl

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// A legacy source declaration is optional: it is validated when present, never
// required, never created and never migrated automatically.
func TestCLIContractLegacyDeclarationIsOptionalAndValidated(t *testing.T) {
	c := fixture(t)
	c.init(t)
	c.mustCall(t, []byte("present"), "create", "Docs/one.md", "--json")

	path := c.writeLegacyDeclaration(t)
	if got := c.read(t, "Docs/one.md"); string(got) != "present" {
		t.Fatalf("coherent legacy declaration rejected: %q", got)
	}

	if err := os.WriteFile(path, []byte("schema: 1\nproject:\n  slug: demo\nstorage:\n  remote: git@example.invalid:other.git\n"), 0600); err != nil {
		t.Fatal(err)
	}
	rc, out, _ := c.call(nil, "read", "Docs/one.md", "--json")
	if rc == 0 || !bytes.Contains(out, []byte("PROJECT_CONFLICT")) {
		t.Fatalf("incompatible legacy declaration accepted: %d %s", rc, out)
	}

	if err := os.WriteFile(path, []byte("schema: 1\nproject:\n  slug: Demo!\n"), 0600); err != nil {
		t.Fatal(err)
	}
	rc, out, _ = c.call(nil, "read", "Docs/one.md", "--json")
	if rc == 0 || !bytes.Contains(out, []byte("INVALID_CONFIG")) {
		t.Fatalf("malformed legacy declaration accepted: %d %s", rc, out)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got := c.read(t, "Docs/one.md"); string(got) != "present" {
		t.Fatalf("resolution must not require a legacy declaration: %q", got)
	}
}

func TestCLIContractLegacyDeclarationConflictIsBranchIndependent(t *testing.T) {
	c := fixture(t)
	c.init(t)
	c.mustCall(t, []byte("shared"), "create", "Docs/one.md", "--json")
	c.git(t, "commit", "-q", "--allow-empty", "-m", "fixture work")
	linked := filepath.Join(filepath.Dir(c.Source), "linked")
	c.git(t, "worktree", "add", "-q", "-b", "legacy-conflict", linked)

	// An incompatible declaration checked out only in the linked worktree must
	// fail there while the main worktree keeps resolving.
	conflict := filepath.Join(linked, ".awl")
	if err := os.MkdirAll(conflict, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conflict, "project.yaml"), []byte("schema: 1\nproject:\n  slug: other\n"), 0600); err != nil {
		t.Fatal(err)
	}
	other := c
	other.Source = linked
	rc, out, _ := other.call(nil, "read", "Docs/one.md", "--json")
	if rc == 0 || !bytes.Contains(out, []byte("PROJECT_CONFLICT")) {
		t.Fatalf("conflicting branch declaration accepted: %d %s", rc, out)
	}
	if got := c.read(t, "Docs/one.md"); string(got) != "shared" {
		t.Fatalf("main worktree resolution was affected: %q", got)
	}
}

func TestCLIContractLegacyDeclarationWithoutBindingIsNotInitialized(t *testing.T) {
	c := fixture(t)
	c.writeLegacyDeclarationBody(t, "schema: 1\nproject:\n  slug: demo\n")
	rc, out, _ := c.call(nil, "read", "Docs/one.md", "--json")
	if rc == 0 || !bytes.Contains(out, []byte("PROJECT_NOT_INITIALIZED")) {
		t.Fatalf("declaration alone must not resolve a project: %d %s", rc, out)
	}
	init := c.mustCall(t, nil, "init", "--json")
	if init.Project != "demo" {
		t.Fatalf("init must adopt the declared slug: %+v", init)
	}
	c.mustCall(t, []byte("created"), "create", "Docs/one.md", "--json")
}

// Configuration writers update the canonical binding and the declaration in
// the invoking worktree only. A sibling linked worktree that still carries the
// previous declaration fails closed rather than resolving a drifted project;
// reverting or updating that declaration restores resolution without
// rewriting sibling working trees.
func TestCLIContractLegacyDeclarationInSiblingWorktreeStaysFailClosed(t *testing.T) {
	c := fixture(t)
	c.init(t)
	c.mustCall(t, []byte("shared"), "create", "Docs/one.md", "--json")
	c.git(t, "commit", "-q", "--allow-empty", "-m", "fixture work")
	linked := filepath.Join(filepath.Dir(c.Source), "linked")
	c.git(t, "worktree", "add", "-q", "-b", "sibling", linked)
	sibling := c
	sibling.Source = linked
	sibDecl := sibling.writeLegacyDeclarationBody(t, "schema: 1\nproject:\n  slug: demo\n")

	// The writer runs in the main worktree and repairs its own declaration,
	// never the sibling's.
	c.writeLegacyDeclaration(t)
	c.mustCall(t, nil, "remote", "add", "git@example.invalid:demo-worklog.git", "--json")
	rc, out, _ := sibling.call(nil, "ls", "--json")
	if rc == 0 || !bytes.Contains(out, []byte("PROJECT_CONFLICT")) {
		t.Fatalf("sibling worktree with stale declaration resolved: %d %s", rc, out)
	}
	// The sibling's file was not touched; once it matches the binding, it
	// resolves again without reinitialization.
	body, err := os.ReadFile(sibDecl)
	if err != nil || bytes.Contains(body, []byte("remote:")) {
		t.Fatalf("writer modified sibling working tree declaration: %q %v", body, err)
	}
	sibling.writeLegacyDeclarationBody(t, "schema: 1\nproject:\n  slug: demo\nstorage:\n  remote: git@example.invalid:demo-worklog.git\n")
	if got := sibling.read(t, "Docs/one.md"); string(got) != "shared" {
		t.Fatalf("coherent sibling did not resolve: %q", got)
	}
}

// A checkout that still carries a slug-only declaration is configured in two
// explicit steps: init creates the binding and leaves the declaration alone,
// then remote add fills both files. Init must not absorb a remote on its own,
// because that would immediately contradict the untouched declaration.
func TestCLIContractLegacyOnlyProjectConfiguresRemoteInTwoSteps(t *testing.T) {
	c := fixture(t)
	decl := c.writeLegacyDeclarationBody(t, "schema: 1\nproject:\n  slug: demo\n")
	url := "git@example.invalid:demo.git"

	rc, out, _ := c.call(nil, "init", "--remote", url, "--json")
	if rc == 0 || !bytes.Contains(out, []byte("REMOTE_CHANGE_REQUIRES_COMMAND")) {
		t.Fatalf("legacy-only init accepted a remote: %d %s", rc, out)
	}
	if _, err := os.Lstat(filepath.Join(c.Source, ".git", "awl", "local.yaml")); !os.IsNotExist(err) {
		t.Fatalf("failed init created a binding: %v", err)
	}

	c.mustCall(t, nil, "init", "--json")
	c.mustCall(t, []byte("present"), "create", "Docs/one.md", "--json")
	c.mustCall(t, nil, "remote", "add", url, "--json")
	if got := c.read(t, "Docs/one.md"); string(got) != "present" {
		t.Fatalf("configured legacy project did not resolve: %q", got)
	}
	body, err := os.ReadFile(decl)
	if err != nil || !bytes.Contains(body, []byte("remote: "+url)) {
		t.Fatalf("remote add did not repair the empty legacy remote: %q %v", body, err)
	}
}
