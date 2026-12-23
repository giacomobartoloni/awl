package awl

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestCLIContractRemotePathPreservesSymlinkParent(t *testing.T) {
	for _, method := range []string{"init", "add"} {
		t.Run(method, func(t *testing.T) {
			c := fixture(t)
			realDir := filepath.Join(filepath.Dir(c.Source), "real")
			if err := os.MkdirAll(filepath.Join(realDir, "sub"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("../real/sub", filepath.Join(c.Source, "link")); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			real := filepath.Join(realDir, "dest.git")
			decoy := filepath.Join(c.Source, "dest.git")
			syncTestGit(t, "init", "--bare", "-q", real)
			syncTestGit(t, "init", "--bare", "-q", decoy)
			// Do not use filepath.Join here because it cleans the path.
			const remote = "link/../dest.git"
			if method == "init" {
				c.mustCall(t, nil, "init", "--slug", "demo", "--remote", remote, "--json")
			} else {
				c.init(t)
				c.mustCall(t, nil, "remote", "add", remote, "--json")
			}
			// The stored path remains usable for a retry and from another cwd.
			bind, err := parseLocal(filepath.Join(c.Source, ".git", "awl", "local.yaml"))
			if err != nil || !filepath.IsAbs(bind.Remote) {
				t.Fatalf("stored remote: %+v, %v", bind, err)
			}
			if got := c.mustCall(t, nil, "remote", "add", bind.Remote, "--json"); got.Status != "remote_unchanged" {
				t.Fatalf("absolute retry: %+v", got)
			}
			linked := filepath.Join(filepath.Dir(c.Source), "linked")
			c.git(t, "commit", "-q", "--allow-empty", "-m", "fixture")
			c.git(t, "worktree", "add", "-q", "-b", "linked", linked)
			c.Source = linked
			got := c.mustCall(t, []byte("saved"), "create", "Notes/a.md", "--json")
			if got.SyncStatus != "published" || syncTestTip(t, real, defaultRemoteBranch) != got.Commit {
				t.Fatalf("wrong publication: %+v", got)
			}
			if refs := syncTestGit(t, "--git-dir", decoy, "for-each-ref", "--format=%(refname)"); refs != "" {
				t.Fatalf("decoy modified: %s", refs)
			}
		})
	}
}

func TestCLIContractLegacyRelativeRemoteRetries(t *testing.T) {
	const remote = "./remote.git"
	for _, advanced := range []string{"local", "shared"} {
		t.Run(advanced, func(t *testing.T) {
			c := fixture(t)
			c.init(t)
			c.writeLegacyDeclaration(t)
			shared, local := remoteBranchPaths(c)
			target, section := local, "binding"
			if advanced == "shared" {
				target, section = shared, "storage"
			}
			// Simulate an interrupted update with just one file configured.
			data, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			original, err := withRemote(data, section, remote)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, original, 0600); err != nil {
				t.Fatal(err)
			}
			if got := c.mustCall(t, nil, "remote", "add", remote, "--json"); got.Status != "remote_added" {
				t.Fatalf("repair: %+v", got)
			}
			c.mustCall(t, nil, "init", "--slug", "demo", "--remote", remote, "--json")
			if got := c.mustCall(t, nil, "remote", "add", remote, "--json"); got.Status != "remote_unchanged" {
				t.Fatalf("retry: %+v", got)
			}
			rc, out, _ := c.call(nil, "remote", "add", "./other.git", "--json")
			if rc != 2 || !bytes.Contains(out, []byte("REMOTE_ALREADY_CONFIGURED")) {
				t.Fatalf("conflicting retry: %d %s", rc, out)
			}
			assertRemoteBranch(t, c, remote, defaultRemoteBranch)
			if after, err := os.ReadFile(target); err != nil || !bytes.Equal(original, after) {
				t.Fatalf("retry changed %s: %v", target, err)
			}
		})
	}
}
