package awl

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

func recoveryError(t *testing.T, c testCLI, code string) {
	t.Helper()
	exit, out, stderr := c.call(nil, "recover", "--json")
	var r result
	if exit != 2 || stderr != "" || json.Unmarshal(out, &r) != nil || r.Error == nil || r.Error.Code != code {
		t.Fatalf("recover wanted %s: %d %q %q", code, exit, out, stderr)
	}
}

func missingRecoveryStore(t *testing.T, c testCLI) string {
	t.Helper()
	p, err := resolveFromFixture(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p.GitDir, p.GitDir+".saved"); err != nil {
		t.Fatal(err)
	}
	return p.GitDir
}

func TestCLIContractRecoverRemoteHistory(t *testing.T) {
	for _, linked := range []bool{false, true} {
		name := "root"
		if linked {
			name = "linked"
		}
		t.Run(name, func(t *testing.T) {
			url := syncTestBareRemote(t)
			c := syncTestProject(t, url, "worklog/demo")
			body := []byte("# Recovered document\n")
			first := c.mustCall(t, body, "create", "Notes/one.md", "--request-id", "recover-one", "--json")
			c.mustCall(t, []byte("# Two\n"), "create", "Notes/two.md", "--request-id", "recover-two", "--json")
			published := syncTestStatus(t, c, "published")
			c.mustCall(t, []byte("# Local only\n"), "create", "Notes/local.md", "--json")
			c.git(t, "add", ".awl/project.yaml", ".gitignore")
			c.git(t, "commit", "-m", "configure awl")
			shared := filepath.Join(c.Source, ".awl", "project.yaml")
			binding := filepath.Join(c.Source, ".git", "awl", "local.yaml")
			sharedBefore, err := os.ReadFile(shared)
			if err != nil {
				t.Fatal(err)
			}
			bindingBefore, err := os.ReadFile(binding)
			if err != nil {
				t.Fatal(err)
			}
			dest := missingRecoveryStore(t, c)
			remoteBefore := doctorSnapshot(t, url)
			r := readDoctor(t, c, 2, "doctor", "--json")
			requireDoctorCheck(t, r, "configuration.binding", "fail", "MANAGED_REPO_MISSING")
			found := false
			for _, check := range r.Checks {
				if check.ID == "configuration.binding" && bytes.Contains([]byte(check.Suggestion), []byte("awl recover")) {
					found = true
				}
			}
			if !found {
				t.Fatal("doctor did not suggest recovery")
			}
			syncTestRejected(t, c, "MANAGED_REPO_MISSING")
			if exit, _, _ := c.call(nil, "init", "--json"); exit != 2 {
				t.Fatal("ordinary init must not recreate missing storage")
			}
			run := c
			if linked {
				run.Source = filepath.Join(filepath.Dir(c.Source), "linked")
				c.git(t, "worktree", "add", "-b", "recovery-test", run.Source)
			}
			got := run.mustCall(t, nil, "recover", "--json")
			if got.Status != "recovered" || got.Commit != published.Commit || got.RemoteCommit != published.Commit || got.RemoteBranch != "worklog/demo" || got.Continuity != "unproven" || got.Warning == "" {
				t.Fatalf("bad recovery result: %+v", got)
			}
			if !bytes.Equal(c.read(t, "Notes/one.md"), body) {
				t.Fatal("document was not restored")
			}
			if exit, out, _ := run.call(nil, "ls"); exit != 0 || !bytes.Contains(out, []byte("Notes/two.md")) || bytes.Contains(out, []byte("Notes/local.md")) {
				t.Fatalf("unexpected restored listing: %d %q", exit, out)
			}
			replayed := run.mustCall(t, body, "create", "Notes/one.md", "--request-id", "recover-one", "--json")
			if !replayed.Replayed || replayed.Commit != first.Commit {
				t.Fatalf("audit replay not preserved: %+v", replayed)
			}
			r = readDoctor(t, c, 0, "doctor", "--json")
			if r.VerifiedRemoteCommit != published.Commit {
				t.Fatalf("checkpoint not restored: %+v", r)
			}
			recoveryError(t, run, "MANAGED_REPO_EXISTS")
			syncTestStatus(t, c, "up_to_date")
			for path, before := range map[string][]byte{shared: sharedBefore, binding: bindingBefore} {
				after, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(before, after) {
					t.Fatalf("binding changed: %s %v", path, err)
				}
			}
			if !reflect.DeepEqual(remoteBefore, doctorSnapshot(t, url)) {
				t.Fatal("remote storage changed")
			}
			if got := syncTestGit(t, "--git-dir="+dest, "rev-parse", managedRef); got != published.Commit {
				t.Fatalf("managed tip: %s", got)
			}
		})
	}
}

func TestCLIContractRecoverRefusalsAndRetry(t *testing.T) {
	url := syncTestBareRemote(t)
	c := syncTestProject(t, url, "worklog/demo")
	dest := missingRecoveryStore(t, c)
	before := doctorSnapshot(t, url)
	recoveryError(t, c, "RECOVERY_REMOTE_MISSING")
	if !reflect.DeepEqual(before, doctorSnapshot(t, url)) {
		t.Fatal("missing branch was published")
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatalf("partial recovery visible: %v", err)
	}
	if err := os.Mkdir(dest, 0700); err != nil {
		t.Fatal(err)
	}
	recoveryError(t, c, "MANAGED_REPO_CORRUPT")
	if err := os.Remove(dest); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	recoveryError(t, c, "RECOVERY_DESTINATION_EXISTS")
	if got, err := os.ReadFile(dest); err != nil || string(got) != "keep" {
		t.Fatalf("occupied path modified: %q %v", got, err)
	}
	if err := os.Remove(dest); err != nil {
		t.Fatal(err)
	}
	other := syncTestProject(t, url, "worklog/demo")
	other.mustCall(t, []byte("# Restore\n"), "create", "Notes/one.md", "--json")
	syncTestStatus(t, other, "published")
	// An unrelated non-AWL commit on the exact branch must fail validation.
	tip := syncTestTip(t, url, "worklog/demo")
	tree := syncTestGit(t, "--git-dir="+url, "rev-parse", tip+"^{tree}")
	bad := syncTestGit(t, "--git-dir="+url, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit-tree", tree, "-p", tip, "-m", "not AWL")
	syncTestGit(t, "--git-dir="+url, "update-ref", "refs/heads/worklog/demo", bad)
	before = doctorSnapshot(t, url)
	recoveryError(t, c, "SYNC_UNSUPPORTED_HISTORY")
	if !reflect.DeepEqual(before, doctorSnapshot(t, url)) {
		t.Fatal("incompatible remote changed")
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatalf("invalid history became available: %v", err)
	}
	syncTestGit(t, "--git-dir="+url, "update-ref", "refs/heads/worklog/demo", tip)
	if got := c.mustCall(t, nil, "recover", "--json"); got.Commit != tip {
		t.Fatalf("retry failed: %+v", got)
	}
}

func TestCLIContractRecoverConcurrentAttempts(t *testing.T) {
	url := syncTestBareRemote(t)
	c := syncTestProject(t, url, "worklog/demo")
	c.mustCall(t, []byte("# One\n"), "create", "Notes/one.md", "--json")
	tip := syncTestStatus(t, c, "published").Commit
	missingRecoveryStore(t, c)
	var wg sync.WaitGroup
	exits := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			exit, _, _ := c.call(nil, "recover", "--json")
			exits <- exit
		}()
	}
	wg.Wait()
	close(exits)
	success := 0
	for exit := range exits {
		if exit == 0 {
			success++
		} else if exit != 2 {
			t.Fatalf("unexpected exit: %d", exit)
		}
	}
	if success != 1 || syncTestStatus(t, c, "up_to_date").Commit != tip {
		t.Fatal("concurrent recovery did not install exactly one correct store")
	}
}

func TestRecoveryExclusivePublication(t *testing.T) {
	parent := t.TempDir()
	stage := filepath.Join(parent, "stage")
	dest := filepath.Join(parent, "destination")
	for _, path := range []string{stage, dest} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(stage, "marker"), []byte("staged"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishRecoveredStore(stage, dest); err == nil {
		t.Fatal("exclusive publication replaced an existing empty directory")
	}
	if _, err := os.Stat(filepath.Join(stage, "marker")); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dest); err != nil || len(entries) != 0 {
		t.Fatalf("existing directory changed: %v %v", entries, err)
	}
}
