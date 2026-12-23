package awl

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func readDoctor(t *testing.T, c testCLI, exit int, args ...string) doctorReport {
	t.Helper()
	code, out, stderr := c.call(nil, args...)
	var report doctorReport
	if code != exit || stderr != "" || json.Unmarshal(out, &report) != nil {
		t.Fatalf("doctor %v: exit=%d, stdout=%s, stderr=%s", args, code, out, stderr)
	}
	if len(report.Checks) != report.Summary.Passed+report.Summary.Warnings+report.Summary.Failed+report.Summary.Skipped {
		t.Fatalf("inconsistent diagnostic summary: %+v", report)
	}
	return report
}

func requireDoctorCheck(t *testing.T, r doctorReport, id, status, code string) {
	t.Helper()
	for _, check := range r.Checks {
		if check.ID == id {
			if check.Status != status || check.Code != code {
				t.Fatalf("check %s: %+v; expected %s %s", id, check, status, code)
			}
			return
		}
	}
	t.Fatalf("missing check %s: %+v", id, r)
}

func TestCLIContractDoctorBeforeInit(t *testing.T) {
	c := fixture(t)
	r := readDoctor(t, c, 0, "doctor", "--json")
	requireDoctorCheck(t, r, "configuration.binding", "warn", "PROJECT_NOT_INITIALIZED")
	if r.Status != "warning" || r.Readiness.Read != "not_applicable" {
		t.Fatalf("unexpected uninitialized report: %+v", r)
	}
	outside := c
	outside.Source = filepath.Dir(c.Source)
	r = readDoctor(t, outside, 0, "doctor", "--json")
	requireDoctorCheck(t, r, "configuration.context", "skip", "NO_SOURCE_PROJECT")
	r = readDoctor(t, outside, 2, "--project", "demo", "doctor", "--json")
	requireDoctorCheck(t, r, "configuration.context", "fail", "PROJECT_NOT_RESOLVED")
	for _, path := range []string{filepath.Join(c.Source, ".awl"), filepath.Join(c.Source, ".git", "awl"), c.Data} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("doctor created state at %s: %v", path, err)
		}
	}
	for _, args := range [][]string{{"doctor", "--help"}, {"help", "doctor"}} {
		code, out, stderr := c.call(nil, args...)
		if code != 0 || stderr != "" || !bytes.Contains(out, []byte("doctor [--json]")) {
			t.Fatalf("doctor help: %d %q %q", code, out, stderr)
		}
	}
	code, out, _ := c.call(nil, "doctor", "--remote", "--json")
	if code != 2 || !bytes.Contains(out, []byte("USAGE")) {
		t.Fatalf("unsupported doctor option: %d %s", code, out)
	}
}

func doctorSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			files[rel] = "directory"
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[rel] = hash(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestCLIContractDoctorReadOnlyAndRedacted(t *testing.T) {
	c := fixture(t)
	c.init(t)
	created := c.mustCall(t, []byte("# Private document\n"), "create", "Notes/private.md", "--request-id", "doctor-test", "--json")
	remote := syncTestBareRemote(t)
	c.mustCall(t, nil, "remote", "add", remote, "--json")
	before := doctorSnapshot(t, filepath.Dir(c.Source))
	for i := 0; i < 2; i++ {
		r := readDoctor(t, c, 0, "--project", "demo", "doctor", "--json")
		if r.Status != "ok" || r.Project != "demo" || r.Commit != created.Commit || r.Tree != created.Tree || r.Readiness != (doctorReadiness{"prerequisites_met", "prerequisites_met", "not_checked"}) {
			t.Fatalf("unexpected healthy report: %+v", r)
		}
		requireDoctorCheck(t, r, "configuration.gitignore", "pass", "")
		requireDoctorCheck(t, r, "remote.checkpoint", "skip", "NOT_VERIFIED")
	}
	for _, args := range [][]string{{"doctor"}, {"doctor", "--json"}} {
		code, out, stderr := c.call(nil, args...)
		if code != 0 || stderr != "" {
			t.Fatalf("doctor %v: %d %s %s", args, code, out, stderr)
		}
		for _, secret := range []string{remote, "fixture@example.invalid", "Fixture User", "Private document"} {
			if strings.Contains(string(out), secret) {
				t.Fatalf("doctor leaked %q", secret)
			}
		}
	}
	if after := doctorSnapshot(t, filepath.Dir(c.Source)); !reflect.DeepEqual(before, after) {
		t.Fatal("doctor modified persistent files or created new files")
	}
}

func TestCLIContractDoctorWarningsAndFailures(t *testing.T) {
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	c.writeLegacyDeclaration(t)
	c.git(t, "config", "user.name", "")
	r := readDoctor(t, c, 0, "doctor", "--json")
	requireDoctorCheck(t, r, "environment.identity", "warn", "IDENTITY_UNAVAILABLE")
	requireDoctorCheck(t, r, "remote.configuration", "warn", "REMOTE_NOT_CONFIGURED")
	if r.Readiness != (doctorReadiness{"prerequisites_met", "blocked", "not_configured"}) {
		t.Fatalf("unexpected capability assessment: %+v", r)
	}
	r = readDoctor(t, c, 2, "--project", "other", "doctor", "--json")
	requireDoctorCheck(t, r, "configuration.binding", "fail", "PROJECT_NOT_RESOLVED")
	file := filepath.Join(c.Source, ".awl", "project.yaml")
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, bytes.Replace(original, []byte("slug: demo"), []byte("slug: other"), 1), 0600); err != nil {
		t.Fatal(err)
	}
	r = readDoctor(t, c, 2, "doctor", "--json")
	requireDoctorCheck(t, r, "configuration.binding", "fail", "PROJECT_CONFLICT")
	requireDoctorCheck(t, r, "storage.repository", "skip", "PREREQUISITE_UNAVAILABLE")
	if err := os.WriteFile(file, []byte("schema: invalid\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r = readDoctor(t, c, 2, "doctor", "--json")
	requireDoctorCheck(t, r, "configuration.binding", "fail", "INVALID_CONFIG")
}

func TestCLIContractDoctorMissingOrInvalidManagedStore(t *testing.T) {
	c := fixture(t)
	dir := filepath.Join(filepath.Dir(c.Source), "managed.git")
	c.mustCall(t, nil, "init", "--slug", "demo", "--repo-dir", dir, "--json")
	if err := os.Rename(dir, dir+".saved"); err != nil {
		t.Fatal(err)
	}
	r := readDoctor(t, c, 2, "doctor", "--json")
	requireDoctorCheck(t, r, "configuration.binding", "fail", "MANAGED_REPO_MISSING")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	r = readDoctor(t, c, 2, "doctor", "--json")
	requireDoctorCheck(t, r, "storage.repository", "fail", "MANAGED_REPO_CORRUPT")
}

func TestCLIContractDoctorMissingGit(t *testing.T) {
	c := fixture(t)
	code, out, stderr := c.callWithEnv([]string{"PATH=" + t.TempDir()}, nil, "doctor", "--json")
	var r doctorReport
	if code != 2 || stderr != "" || json.Unmarshal(out, &r) != nil {
		t.Fatalf("doctor with missing Git: %d %q %q", code, out, stderr)
	}
	requireDoctorCheck(t, r, "environment.git", "fail", "GIT_UNAVAILABLE")
	requireDoctorCheck(t, r, "configuration.context", "skip", "PREREQUISITE_UNAVAILABLE")
}

func TestCLIContractDoctorLinkedWorktreeAndTrackedLocalConfig(t *testing.T) {
	c := fixture(t)
	c.init(t)
	created := c.mustCall(t, []byte("Shared worklog\n"), "create", "Notes/shared.md", "--json")
	c.git(t, "commit", "-q", "--allow-empty", "-m", "fixture project")
	linked := c
	linked.Source = filepath.Join(filepath.Dir(c.Source), "linked")
	c.git(t, "worktree", "add", "-q", "-b", "linked", linked.Source)
	r := readDoctor(t, linked, 0, "doctor", "--json")
	if r.Project != "demo" || r.Commit != created.Commit {
		t.Fatalf("linked worktree did not resolve shared store: %+v", r)
	}
	// A tracked optional local path is unsafe even if it is absent from
	// the working tree and the ordinary resolver accepts the binding.
	local := filepath.Join(linked.Source, ".awl", "local.yaml")
	if err := os.MkdirAll(filepath.Dir(local), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(local, []byte("fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	linked.git(t, "add", "-f", ".awl/local.yaml")
	if err := os.Remove(local); err != nil {
		t.Fatal(err)
	}
	r = readDoctor(t, linked, 2, "doctor", "--json")
	requireDoctorCheck(t, r, "configuration.gitignore", "fail", "LOCAL_CONFIG_CONFLICT")
}

func TestCLIContractDoctorCheckpointIsLocalObservation(t *testing.T) {
	remote := syncTestBareRemote(t)
	c := syncTestProject(t, remote, "worklogs/api")
	first := syncTestStatus(t, c, "published")
	created := c.mustCall(t, []byte("# Offline edit\n"), "create", "Notes/offline.md", "--json")
	// Remove access to the disposable remote; doctor must not contact it.
	if err := os.Rename(remote, remote+".offline"); err != nil {
		t.Fatal(err)
	}
	r := readDoctor(t, c, 0, "doctor", "--json")
	if r.RemoteBranch != "worklogs/api" || r.VerifiedRemoteCommit != first.RemoteCommit || r.Commit != created.Commit || r.Readiness.Sync != "not_checked" {
		t.Fatalf("doctor misrepresented last verified remote observation: %+v", r)
	}
	requireDoctorCheck(t, r, "remote.checkpoint", "pass", "")
	requireDoctorCheck(t, r, "remote.connectivity", "skip", "NOT_REQUESTED")
	p, err := resolveFromFixture(c)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise a malformed loose checkpoint where the Git ref backend uses
	// loose files. Other ref backends still use Git's reference checks.
	checkpointFile := filepath.Join(p.GitDir, filepath.FromSlash(syncVerifiedRef))
	if original, err := os.ReadFile(checkpointFile); err == nil {
		if err := os.WriteFile(checkpointFile, []byte("malformed\n"), 0600); err != nil {
			t.Fatal(err)
		}
		r = readDoctor(t, c, 2, "doctor", "--json")
		requireDoctorCheck(t, r, "remote.checkpoint", "fail", "SYNC_CHECKPOINT_INVALID")
		if r.Readiness.Sync != "blocked" || r.Readiness.Read != "prerequisites_met" {
			t.Fatalf("checkpoint failure must not invalidate readable local history: %+v", r)
		}
		if err := os.WriteFile(checkpointFile, original, 0600); err != nil {
			t.Fatal(err)
		}
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	syncTestGit(t, "--git-dir="+p.GitDir, "update-ref", "-d", managedRef)
	r = readDoctor(t, c, 2, "doctor", "--json")
	requireDoctorCheck(t, r, "storage.revision", "fail", "MANAGED_REPO_CORRUPT")
}

func TestCLIContractDoctorUnsafeConfigurationAndPromisorStore(t *testing.T) {
	c := fixture(t)
	c.init(t)
	c.writeLegacyDeclaration(t)
	projectFile := filepath.Join(c.Source, ".awl", "project.yaml")
	if err := os.Rename(projectFile, projectFile+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(projectFile, 0700); err != nil {
		t.Fatal(err)
	}
	r := readDoctor(t, c, 2, "doctor", "--json")
	requireDoctorCheck(t, r, "configuration.binding", "fail", "UNSAFE_PATH")
	if err := os.Remove(projectFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(projectFile+".saved", projectFile); err != nil {
		t.Fatal(err)
	}
	p, err := resolveFromFixture(c)
	if err != nil {
		t.Fatal(err)
	}
	syncTestGit(t, "--git-dir="+p.GitDir, "config", "remote.fixture.promisor", "true")
	r = readDoctor(t, c, 2, "doctor", "--json")
	requireDoctorCheck(t, r, "storage.repository", "fail", "MANAGED_REPO_UNSUPPORTED")
	requireDoctorCheck(t, r, "storage.revision", "skip", "PREREQUISITE_UNAVAILABLE")
}
