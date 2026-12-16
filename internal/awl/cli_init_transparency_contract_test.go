package awl

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// Source repository transparency: initialization must not require, create or
// modify anything in the source working tree.
func TestCLIContractInitLeavesSourceWorkingTreeUntouched(t *testing.T) {
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	if _, err := os.Lstat(filepath.Join(c.Source, ".awl")); !os.IsNotExist(err) {
		t.Fatalf("init created .awl in the source worktree: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(c.Source, ".gitignore")); !os.IsNotExist(err) {
		t.Fatalf("init created source .gitignore: %v", err)
	}
	if got := c.git(t, "status", "--porcelain"); got != "" {
		t.Fatalf("init changed the source working tree: %q", got)
	}
	if got := c.git(t, "ls-files", "--others", "--exclude-standard"); got != "" {
		t.Fatalf("init left untracked files behind: %q", got)
	}
	c.mustCall(t, []byte("Doc\n"), "create", "Docs/one.md", "--json")
	if got := c.git(t, "status", "--porcelain"); got != "" {
		t.Fatalf("ordinary operation changed the source working tree: %q", got)
	}
}

func TestCLIContractInitPreservesExistingGitignore(t *testing.T) {
	c := fixture(t)
	ignore := filepath.Join(c.Source, ".gitignore")
	initial := []byte("# existing rules\r\nbuild/\r\n# tail without newline")
	if err := os.WriteFile(ignore, initial, 0600); err != nil {
		t.Fatal(err)
	}
	c.mustCall(t, nil, "init", "--json")
	got, err := os.ReadFile(ignore)
	if err != nil || !bytes.Equal(got, initial) {
		t.Fatalf("init modified source .gitignore: %v %q", err, got)
	}
	c.mustCall(t, nil, "init", "--json")
	got, err = os.ReadFile(ignore)
	if err != nil || !bytes.Equal(got, initial) {
		t.Fatalf("reinit modified source .gitignore: %v %q", err, got)
	}
}

func TestCLIContractInitNoUpdateGitignoreIsDeprecatedNoOp(t *testing.T) {
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--no-update-gitignore", "--json")
	if _, err := os.Lstat(filepath.Join(c.Source, ".awl")); !os.IsNotExist(err) {
		t.Fatalf("deprecated flag must still leave the worktree untouched: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(c.Source, ".gitignore")); !os.IsNotExist(err) {
		t.Fatalf("deprecated flag must not create .gitignore: %v", err)
	}
	if _, err := os.Stat(filepath.Join(c.Source, ".git", "awl", "local.yaml")); err != nil {
		t.Fatalf("deprecated flag must still initialize the canonical binding: %v", err)
	}
}

// The optional worktree-local symlink is user-owned. AWL validates it but no
// longer requires a source ignore rule.
func TestCLIContractInitAcceptsUnignoredOptionalLocalSymlink(t *testing.T) {
	c := fixture(t)
	if err := os.Mkdir(filepath.Join(c.Source, ".awl"), 0700); err != nil {
		t.Fatal(err)
	}
	canonical := filepath.Join(c.Source, ".git", "awl", "local.yaml")
	if err := os.Symlink(canonical, filepath.Join(c.Source, ".awl", "local.yaml")); err != nil {
		t.Skipf("symlinks unavailable on this system: %v", err)
	}
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	if _, err := os.Stat(canonical); err != nil {
		t.Fatalf("missing canonical binding: %v", err)
	}
	c.mustCall(t, []byte("present"), "create", "Docs/one.md", "--json")
	if got := c.read(t, "Docs/one.md"); string(got) != "present" {
		t.Fatalf("optional local symlink broke resolution: %q", got)
	}
}

func TestCLIContractInitRejectsUnsafeLegacyDeclaration(t *testing.T) {
	c := fixture(t)
	other := filepath.Join(filepath.Dir(c.Source), "untouched.yaml")
	if err := os.WriteFile(other, []byte("schema: 1\nproject:\n  slug: demo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(c.Source, ".awl"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(c.Source, ".awl", "project.yaml")); err != nil {
		t.Skipf("symlinks unavailable on this system: %v", err)
	}
	code, output, stderr := c.call(nil, "init", "--slug", "demo", "--json")
	if code != 2 || stderr != "" || !bytes.Contains(output, []byte("UNSAFE_PATH")) {
		t.Fatalf("unsafe legacy declaration was accepted: exit=%d output=%q stderr=%q", code, output, stderr)
	}
	if _, err := os.Stat(filepath.Join(c.Source, ".git", "awl")); !os.IsNotExist(err) {
		t.Fatalf("unsafe declaration created a binding: %v", err)
	}
}
