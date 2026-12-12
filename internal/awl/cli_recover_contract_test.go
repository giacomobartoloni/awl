package awl

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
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
	recoveryError(t, c, "RECOVERY_DESTINATION_EXISTS")
	if err := os.WriteFile(filepath.Join(dest, "HEAD"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	recoveryError(t, c, "MANAGED_REPO_CORRUPT")
	if err := os.Remove(filepath.Join(dest, "HEAD")); err != nil {
		t.Fatal(err)
	}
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
	before := doctorSnapshot(t, url)
	var wg sync.WaitGroup
	type outcome struct {
		name string
		exit int
		out  []byte
	}
	exits := make(chan outcome, 4)
	for _, name := range []string{"recover", "recover", "init", "sync"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			exit, out, _ := c.call(nil, name, "--json")
			exits <- outcome{name, exit, out}
		}()
	}
	wg.Wait()
	close(exits)
	success := 0
	for o := range exits {
		var got result
		if err := json.Unmarshal(o.out, &got); err != nil {
			t.Fatalf("concurrent %s returned invalid output: %q", o.name, o.out)
		}
		if o.exit == 0 {
			if o.name == "recover" {
				success++
			}
			if o.name == "sync" && got.Status != "up_to_date" {
				t.Fatalf("concurrent sync published or changed state: %+v", got)
			}
			continue
		}
		want := "MANAGED_REPO_MISSING"
		if o.name == "recover" {
			want = "MANAGED_REPO_EXISTS"
		}
		if o.exit != 2 || got.Error == nil || got.Error.Code != want {
			t.Fatalf("unexpected %s refusal: %d %+v", o.name, o.exit, got)
		}
	}
	if success != 1 || syncTestStatus(t, c, "up_to_date").Commit != tip {
		t.Fatal("concurrent recovery did not install exactly one correct store")
	}
	if !reflect.DeepEqual(before, doctorSnapshot(t, url)) {
		t.Fatal("concurrent operations modified the remote")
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

func TestCLIContractRecoverUnavailableOrConflictingBinding(t *testing.T) {
	url := syncTestBareRemote(t)
	c := syncTestProject(t, url, "worklog/demo")
	c.mustCall(t, []byte("# One\n"), "create", "Notes/one.md", "--json")
	tip := syncTestStatus(t, c, "published").Commit
	dest := missingRecoveryStore(t, c)
	if err := os.Rename(url, url+".offline"); err != nil {
		t.Fatal(err)
	}
	before := doctorSnapshot(t, url+".offline")
	recoveryError(t, c, "SYNC_REMOTE_UNAVAILABLE")
	r := readDoctor(t, c, 2, "doctor", "--json")
	requireDoctorCheck(t, r, "remote.connectivity", "skip", "NOT_REQUESTED")
	if !reflect.DeepEqual(before, doctorSnapshot(t, url+".offline")) {
		t.Fatal("unavailable remote changed")
	}
	if err := os.Rename(url+".offline", url); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(c.Source, ".awl", "project.yaml")
	original, err := os.ReadFile(shared)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shared, bytes.Replace(original, []byte("worklog/demo"), []byte("worklog/other"), 1), 0600); err != nil {
		t.Fatal(err)
	}
	recoveryError(t, c, "PROJECT_CONFLICT")
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatalf("failed recovery installed storage: %v", err)
	}
	if err := os.WriteFile(shared, original, 0600); err != nil {
		t.Fatal(err)
	}
	if got := c.mustCall(t, nil, "recover", "--json"); got.Commit != tip {
		t.Fatalf("recovery retry failed: %+v", got)
	}
	if !reflect.DeepEqual(before, doctorSnapshot(t, url)) {
		t.Fatal("recovery changed remote files")
	}

	local := fixture(t)
	local.mustCall(t, nil, "init", "--json")
	missingRecoveryStore(t, local)
	recoveryError(t, local, "REMOTE_NOT_CONFIGURED")
}

func TestCLIContractRecoverInterruptedOrRacingPublication(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("Git wrapper requires a POSIX shell and SIGKILL")
	}
	for _, mode := range []string{"kill-fetch", "kill-checkpoint", "move", "occupy"} {
		t.Run(mode, func(t *testing.T) {
			url := syncTestBareRemote(t)
			c := syncTestProject(t, url, "worklog/demo")
			first := c.mustCall(t, []byte("# First\n"), "create", "Notes/one.md", "--json")
			c.mustCall(t, []byte("# Second\n"), "create", "Notes/two.md", "--json")
			tip := syncTestStatus(t, c, "published").Commit
			dest := missingRecoveryStore(t, c)
			before := doctorSnapshot(t, url)
			realGit, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			wrapperDir := t.TempDir()
			marker := filepath.Join(t.TempDir(), "injected")
			wrapper := `#!/bin/sh
if [ "$2" = push ]; then exit 90; fi
case "$AWL_TEST_MODE:$2:$3" in
  kill-fetch:fetch:*|kill-checkpoint:update-ref:refs/awl/verified)
    "$AWL_TEST_GIT" "$@" || exit $?
    : > "$AWL_TEST_MARKER" || exit 81
    kill -KILL "$PPID" || exit 82
    exit 83
    ;;
  move:fetch:*)
    "$AWL_TEST_GIT" "$@" || exit $?
    "$AWL_TEST_GIT" --git-dir="$AWL_TEST_REMOTE" update-ref refs/heads/worklog/demo "$AWL_TEST_OLD" || exit 84
    : > "$AWL_TEST_MARKER" || exit 85
    exit 0
    ;;
  occupy:fetch:*)
    "$AWL_TEST_GIT" "$@" || exit $?
    mkdir "$AWL_TEST_DEST" || exit 86
    : > "$AWL_TEST_MARKER" || exit 87
    exit 0
    ;;
esac
exec "$AWL_TEST_GIT" "$@"
`
			if err := os.WriteFile(filepath.Join(wrapperDir, "git"), []byte(wrapper), 0700); err != nil {
				t.Fatal(err)
			}
			exit, out, stderr := c.callWithEnv([]string{
				"PATH=" + wrapperDir + string(os.PathListSeparator) + os.Getenv("PATH"),
				"AWL_TEST_MODE=" + mode, "AWL_TEST_GIT=" + realGit,
				"AWL_TEST_MARKER=" + marker, "AWL_TEST_REMOTE=" + url,
				"AWL_TEST_OLD=" + first.Commit, "AWL_TEST_DEST=" + dest,
			}, nil, "recover", "--json")
			if _, err := os.Stat(marker); err != nil {
				t.Fatalf("injection did not execute: %d %q %q %v", exit, out, stderr, err)
			}
			switch mode {
			case "kill-fetch", "kill-checkpoint":
				if exit == 0 || len(out) != 0 {
					t.Fatalf("killed recovery acknowledged success: %d %q", exit, out)
				}
			case "move", "occupy":
				var got result
				want := "SYNC_REMOTE_CHANGED"
				if mode == "occupy" {
					want = "RECOVERY_DESTINATION_EXISTS"
				}
				if exit != 2 || json.Unmarshal(out, &got) != nil || got.Error == nil || got.Error.Code != want {
					t.Fatalf("expected %s: %d %q %q", want, exit, out, stderr)
				}
			}
			if mode == "occupy" {
				entries, err := os.ReadDir(dest)
				if err != nil || len(entries) != 0 {
					t.Fatalf("occupied directory was replaced: %v %v", entries, err)
				}
				if err := os.Remove(dest); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := os.Lstat(dest); !os.IsNotExist(err) {
				t.Fatalf("incomplete storage exposed: %v", err)
			}
			if mode == "move" {
				if syncTestTip(t, url, "worklog/demo") != first.Commit {
					t.Fatal("recovery modified the injected remote tip")
				}
				// Undo only the test's own remote change before retrying.
				syncTestGit(t, "--git-dir="+url, "update-ref", "refs/heads/worklog/demo", tip)
			}
			if !reflect.DeepEqual(before, doctorSnapshot(t, url)) {
				t.Fatal("failed recovery changed remote files")
			}
			syncTestRejected(t, c, "MANAGED_REPO_MISSING")
			if got := c.mustCall(t, nil, "recover", "--json"); got.Commit != tip {
				t.Fatalf("retry failed: %+v", got)
			}
			syncTestStatus(t, c, "up_to_date")
			if !reflect.DeepEqual(before, doctorSnapshot(t, url)) {
				t.Fatal("retry changed remote files")
			}
		})
	}
}
