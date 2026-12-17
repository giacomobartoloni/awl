package awl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type testCLI struct{ Binary, Source, Data string }

// Share only the executable. Each fixture owns its Git repository and data.
var fixtureBinary func() (string, error)

func TestMain(m *testing.M) {
	var buildDir string
	fixtureBinary = sync.OnceValues(func() (string, error) {
		if bin := os.Getenv("AWL_TEST_CLI_BINARY"); bin != "" {
			return filepath.Abs(bin)
		}
		if bin := os.Getenv("AWL_TEST_SEMANTIC_CLI_BINARY"); bin != "" {
			return filepath.Abs(bin)
		}
		dir, err := os.MkdirTemp("", "awl-test-cli-*")
		if err != nil {
			return "", err
		}
		buildDir = dir
		bin := filepath.Join(dir, "awl")
		build := exec.Command("go", "build", "-o", bin, "./cmd/awl")
		build.Dir = filepath.Join("..", "..")
		if out, err := build.CombinedOutput(); err != nil {
			return "", fmt.Errorf("build CLI: %w: %s", err, out)
		}
		return bin, nil
	})
	m.Run()
	if buildDir != "" {
		os.RemoveAll(buildDir)
	}
}

func fixture(t *testing.T) testCLI {
	t.Helper()
	root := t.TempDir()
	// Canonicalize the temporary root on platforms where the system temp
	// directory is itself a symlink (e.g. macOS /var -> /private/var).
	// Git reports canonical paths, so tests must use the same form to avoid
	// spurious symlink-redirect mismatches.
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	src := filepath.Join(root, "source")
	if err := os.Mkdir(src, 0700); err != nil {
		t.Fatal(err)
	}
	bin, err := fixtureBinary()
	if err != nil {
		t.Fatal(err)
	}
	c := testCLI{Binary: bin, Source: src, Data: filepath.Join(root, "data")}
	c.git(t, "init", "-q", "-b", "main")
	c.git(t, "config", "user.name", "Fixture User")
	c.git(t, "config", "user.email", "fixture@example.invalid")
	return c
}
func (c testCLI) git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = c.Source
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("git %v: %v: %s", args, e, out)
	} else {
		return strings.TrimSpace(string(out))
	}
	return ""
}
func (c testCLI) call(input []byte, args ...string) (int, []byte, string) {
	cmd := exec.Command(c.Binary, args...)
	cmd.Dir = c.Source
	cmd.Stdin = bytes.NewReader(input)
	cmd.Env = append(os.Environ(), "XDG_DATA_HOME="+c.Data)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	e := cmd.Run()
	if e == nil {
		return 0, stdout.Bytes(), stderr.String()
	}
	if x, ok := e.(*exec.ExitError); ok {
		return x.ExitCode(), stdout.Bytes(), stderr.String()
	}
	return 127, stdout.Bytes(), e.Error() + stderr.String()
}

// callWithEnv runs the CLI with additional environment variables, preserving
// the standard fixture environment.
func (c testCLI) callWithEnv(env []string, input []byte, args ...string) (int, []byte, string) {
	cmd := exec.Command(c.Binary, args...)
	cmd.Dir = c.Source
	cmd.Stdin = bytes.NewReader(input)
	cmd.Env = append(os.Environ(), "XDG_DATA_HOME="+c.Data)
	cmd.Env = append(cmd.Env, env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	e := cmd.Run()
	if e == nil {
		return 0, stdout.Bytes(), stderr.String()
	}
	if x, ok := e.(*exec.ExitError); ok {
		return x.ExitCode(), stdout.Bytes(), stderr.String()
	}
	return 127, stdout.Bytes(), e.Error() + stderr.String()
}
func (c testCLI) mustCall(t *testing.T, input []byte, args ...string) result {
	t.Helper()
	rc, out, err := c.call(input, args...)
	if rc != 0 {
		t.Fatalf("awl %v: exit %d: %s; stderr: %s", args, rc, out, err)
	}
	var v result
	if e := json.Unmarshal(out, &v); e != nil {
		t.Fatalf("awl %v invalid JSON: %s: %v", args, out, e)
	}
	return v
}
func (c testCLI) init(t *testing.T) {
	t.Helper()
	r := c.mustCall(t, nil, "init", "--slug", "demo", "--remote", "git@example.invalid:demo-worklog.git", "--json")
	if r.Status != "initialized" {
		t.Fatalf("init: %+v", r)
	}
}
func (c testCLI) read(t *testing.T, path string) []byte {
	t.Helper()
	rc, out, err := c.call(nil, "read", path)
	if rc != 0 {
		t.Fatalf("read %s: %v %s", path, rc, err)
	}
	return out
}
func TestCreateReadEditExactBytesAndIdempotentAudit(t *testing.T) {
	c := fixture(t)
	c.init(t)
	initial := []byte("---\r\nstatus: active\r\n---\r\nHello, α!\r\n")
	made := c.mustCall(t, initial, "create", "Activities/demo.md", "--request-id", "create-01", "--json")
	if len(made.Members) != 1 || made.Members[0].Status != "applied" {
		t.Fatalf("create: %+v", made)
	}
	if got := c.read(t, "Activities/demo.md"); !bytes.Equal(got, initial) {
		t.Fatalf("create changed bytes: %q != %q", got, initial)
	}
	again := c.mustCall(t, initial, "create", "Activities/demo.md", "--request-id", "create-01", "--json")
	if !again.Replayed || again.Commit != made.Commit {
		t.Fatalf("idempotency: %+v vs %+v", again, made)
	}
	changed := c.mustCall(t, []byte(`{"old":"Hello, α!","new":"Hello, β!"}`), "edit", "Activities/demo.md", "--request-id", "edit-01", "--json")
	if changed.Tree == made.Tree {
		t.Fatal("edit should change tree")
	}
	expected := []byte("---\r\nstatus: active\r\n---\r\nHello, β!\r\n")
	if got := c.read(t, "Activities/demo.md"); !bytes.Equal(got, expected) {
		t.Fatalf("frontmatter/EOL damaged: %q != %q", got, expected)
	}
	noop := c.mustCall(t, []byte(`{"old":"Hello, β!","new":"Hello, β!"}`), "edit", "Activities/demo.md", "--request-id", "noop-01", "--json")
	if noop.Tree != changed.Tree || noop.Commit == changed.Commit || noop.Members[0].Status != "no_op" {
		t.Fatalf("no-op audit: %+v", noop)
	}
	rc, out, _ := c.call([]byte(`{"old":"unmatched","new":"new"}`), "edit", "Activities/demo.md", "--request-id", "fail-01", "--json")
	var failed result
	if e := json.Unmarshal(out, &failed); e != nil {
		t.Fatal(e)
	}
	if rc != 2 || failed.Status != "failed" || failed.Tree != changed.Tree || failed.Commit == noop.Commit {
		t.Fatalf("ordinary failure must publish audit-only: exit %d %+v", rc, failed)
	}
	rc, out, _ = c.call([]byte(`{"old":"Hello, β!","new":"different"}`), "edit", "Activities/demo.md", "--request-id", "edit-01", "--json")
	if rc != 2 || !bytes.Contains(out, []byte("REQUEST_ID_CONFLICT")) {
		t.Fatalf("changed retry must be rejected: %d %s", rc, out)
	}
	if got := c.read(t, "Activities/demo.md"); !bytes.Equal(got, expected) {
		t.Fatal("retry changed source document")
	}
}
func TestCompositeContinuesOrdinaryFailureAndAuditsOnce(t *testing.T) {
	c := fixture(t)
	c.init(t)
	req := `{"request_id":"composite-01","operations":[{"id":"first","op":"create","path":"Activities/a.md","content":"A\n"},{"id":"middle","op":"edit","path":"Activities/absent.md","old":"old","new":"new"},{"id":"last","op":"create","path":"Specs/b.md","content":"B\n"}]}`
	rc, out, err := c.call([]byte(req), "apply", "--input", "-", "--json")
	var res result
	if e := json.Unmarshal(out, &res); e != nil {
		t.Fatalf("bad JSON: %s / %v", out, e)
	}
	if rc != 3 || res.Status != "partial" || len(res.Members) != 3 || res.Members[0].Status != "applied" || res.Members[1].Status != "failed" || res.Members[2].Status != "applied" {
		t.Fatalf("composite: %d %+v stderr %s", rc, res, err)
	}
	if string(c.read(t, "Activities/a.md")) != "A\n" || string(c.read(t, "Specs/b.md")) != "B\n" {
		t.Fatal("missing composite content")
	}
	rc, out, _ = c.call([]byte(req), "apply", "--input", "-", "--json")
	var replay result
	json.Unmarshal(out, &replay)
	if rc != 3 || !replay.Replayed || replay.Commit != res.Commit {
		t.Fatalf("composite replay: %d %+v", rc, replay)
	}
}
func TestInitIsExplicitAndSharesGitCommonDirAcrossWorktrees(t *testing.T) {
	c := fixture(t)
	rc, _, _ := c.call(nil, "read", "Activities/one.md")
	if rc == 0 {
		t.Fatal("read must not bootstrap")
	}
	if _, e := os.Stat(filepath.Join(c.Source, ".awl")); !os.IsNotExist(e) {
		t.Fatalf("read created configuration: %v", e)
	}
	c.init(t)
	c.git(t, "commit", "-q", "--allow-empty", "-m", "fixture project binding")
	other := filepath.Join(filepath.Dir(c.Source), "linked")
	c.git(t, "worktree", "add", "-q", "-b", "linked", other)
	linked := c
	linked.Source = other
	r := linked.mustCall(t, nil, "init", "--json")
	if r.Status != "initialized" {
		t.Fatalf("linked init: %+v", r)
	}
	b := c.mustCall(t, []byte("Same shared state\n"), "create", "Activities/shared.md", "--json")
	if b.Commit == "" || string(linked.read(t, "Activities/shared.md")) != "Same shared state\n" {
		t.Fatal("linked worktree did not resolve same store")
	}
	rc, out, _ := linked.call(nil, "--project", "other", "read", "Activities/shared.md", "--json")
	if rc == 0 || !bytes.Contains(out, []byte("PROJECT_NOT_RESOLVED")) {
		t.Fatalf("unrelated project selection unexpectedly succeeded: %d %s", rc, out)
	}
}
func TestUnsafePathsAndMalformedRequestsAreRejectedBeforePublication(t *testing.T) {
	c := fixture(t)
	c.init(t)
	cases := []string{"../secret.md", "/etc/passwd.md", "Activities/../../bad.md", ".awl/private.md", "docs//bad.md"}
	for _, path := range cases {
		rc, out, _ := c.call([]byte("oops"), "create", path, "--json")
		if rc == 0 || !bytes.Contains(out, []byte("INVALID_PATH")) {
			t.Fatalf("unsafe path %q: %d %s", path, rc, out)
		}
	}
	rc, out, _ := c.call([]byte("not JSON"), "edit", "Activities/file.md", "--json")
	if rc == 0 || !bytes.Contains(out, []byte("INVALID_INPUT")) {
		t.Fatalf("invalid edit: %d %s", rc, out)
	}
}
func TestConcurrentDisjointCreatesDoNotLoseCommittedData(t *testing.T) {
	c := fixture(t)
	c.init(t)
	type callResult struct {
		code int
		out  []byte
		err  string
	}
	cases := []string{"Activities/first.md", "Activities/second.md"}
	ch := make(chan callResult, len(cases))
	var wg sync.WaitGroup
	for i, name := range cases {
		wg.Add(1)
		go func(i int, path string) {
			defer wg.Done()
			code, out, err := c.call([]byte("document"), "create", path, "--request-id", "parallel-0"+string(rune('1'+i)), "--json")
			ch <- callResult{code, out, err}
		}(i, name)
	}
	wg.Wait()
	close(ch)
	for r := range ch {
		if r.code != 0 {
			t.Fatalf("concurrent operation failed: %d %s %s", r.code, r.out, r.err)
		}
	}
	for _, name := range cases {
		if string(c.read(t, name)) != "document" {
			t.Fatalf("lost content: %s", name)
		}
	}
}

func TestFrontmatterBOMAndMalformedFenceAreProtected(t *testing.T) {
	c := fixture(t)
	c.init(t)
	initial := append([]byte{0xef, 0xbb, 0xbf}, []byte("---\r\nstatus: active\r\n---\r\nBody\r\n")...)
	c.mustCall(t, initial, "create", "Specs/bom.md", "--json")
	bodyEdit := []byte(`{"old":"Body","new":"Changed"}`)
	c.mustCall(t, bodyEdit, "edit", "Specs/bom.md", "--json")
	got := c.read(t, "Specs/bom.md")
	expected := append([]byte{0xef, 0xbb, 0xbf}, []byte("---\r\nstatus: active\r\n---\r\nChanged\r\n")...)
	if !bytes.Equal(got, expected) {
		t.Fatalf("BOM/frontmatter mismatch: %q", got)
	}
	rc, out, _ := c.call([]byte(`{"old":"active","new":"destroyed"}`), "edit", "Specs/bom.md", "--json")
	if rc != 2 || !bytes.Contains(out, []byte("EDIT_TARGET_MISSING")) {
		t.Fatalf("edited YAML frontmatter: %d %s", rc, out)
	}
	c.mustCall(t, []byte("---\nstatus: active\nmissing closing fence\n"), "create", "Specs/malformed.md", "--json")
	rc, out, _ = c.call([]byte(`{"old":"active","new":"unsafe"}`), "edit", "Specs/malformed.md", "--json")
	if rc != 2 || !bytes.Contains(out, []byte("MALFORMED_FRONTMATTER")) {
		t.Fatalf("malformed YAML edit: %d %s", rc, out)
	}
}

func TestRejectedInitAndDuplicateOperationIDsHaveNoSideEffects(t *testing.T) {
	c := fixture(t)
	rc, out, _ := c.call(nil, "init", "--slug", "Invalid Slug!", "--json")
	if rc != 2 || !bytes.Contains(out, []byte("INVALID_SLUG")) {
		t.Fatalf("invalid explicit slug accepted: exit=%d output=%q", rc, out)
	}
	if _, e := os.Stat(filepath.Join(c.Source, ".awl")); !os.IsNotExist(e) {
		t.Fatalf("invalid init created source .awl: %v", e)
	}
	c.init(t)
	req := `{"request_id":"bad-members","operations":[{"id":"duplicate","op":"create","path":"one.md","content":"A"},{"id":"duplicate","op":"create","path":"two.md","content":"B"}]}`
	rc, out, _ = c.call([]byte(req), "apply", "--json")
	if rc == 0 || !bytes.Contains(out, []byte("INVALID_REQUEST")) {
		t.Fatalf("duplicate accepted: %d %s", rc, out)
	}
	if rc, _, _ := c.call(nil, "read", "one.md"); rc == 0 {
		t.Fatal("bad composite changed documents")
	}
}

func TestCommitMessageAuditAndNoUnexpectedSourceCommit(t *testing.T) {
	c := fixture(t)
	c.init(t)
	if log := c.git(t, "rev-list", "--all", "--count"); log != "0" {
		t.Fatalf("init unexpectedly committed to source Git: %s", log)
	}
	bindingFile := filepath.Join(c.Source, ".git", "awl", "local.yaml")
	b, e := parseLocal(bindingFile)
	if e != nil {
		t.Fatalf("local binding: %v", e)
	}
	req := `{"request_id":"audit-01","operations":[{"id":"ok","op":"create","path":"Activities/a.md","content":"hello"},{"id":"bad","op":"edit","path":"Activities/missing.md","old":"value","new":"new"}]}`
	rc, out, _ := c.call([]byte(req), "apply", "--json")
	if rc != 3 {
		t.Fatalf("expected partial success: %d %s", rc, out)
	}
	cmd := exec.Command("git", "--git-dir="+b.LocalRepo, "log", "-1", "--format=%B", managedRef)
	payload, e := cmd.Output()
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.HasPrefix(payload, []byte("AWL-AUDIT-V1\n")) || !bytes.Contains(payload, []byte(`"request_id":"audit-01"`)) || !bytes.Contains(payload, []byte(`"id":"bad"`)) || !bytes.Contains(payload, []byte(`"status":"failed"`)) {
		t.Fatalf("incomplete audit: %s", payload)
	}
	tree := exec.Command("git", "--git-dir="+b.LocalRepo, "rev-parse", managedRef+"^{tree}")
	if out, e := tree.CombinedOutput(); e != nil || len(bytes.TrimSpace(out)) != 40 {
		t.Fatalf("invalid tree: %s %v", out, e)
	}
}

// The optional worktree symlink is user-owned: AWL validates its target and
// Git tracking but never requires a source ignore rule.
func TestOptionalLocalSymlinkMustBeCanonicalAndUntracked(t *testing.T) {
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	c.mustCall(t, []byte("present"), "create", "Docs/one.md", "--json")
	if e := os.Mkdir(filepath.Join(c.Source, ".awl"), 0700); e != nil {
		t.Fatal(e)
	}
	link := filepath.Join(c.Source, ".awl", "local.yaml")
	if e := os.Symlink(filepath.Join(c.Source, ".git", "awl", "local.yaml"), link); e != nil {
		t.Fatal(e)
	}
	if got := c.read(t, "Docs/one.md"); string(got) != "present" {
		t.Fatalf("valid optional link rejected without an ignore rule: %q", got)
	}
	os.Remove(link)
	if e := os.Symlink(filepath.Join(c.Source, "outside-local.yaml"), link); e != nil {
		t.Fatal(e)
	}
	rc, out, _ := c.call(nil, "read", "Docs/one.md", "--json")
	if rc == 0 || !bytes.Contains(out, []byte("LOCAL_CONFIG_CONFLICT")) {
		t.Fatalf("unexpected symlink accepted: %d %s", rc, out)
	}
}

func TestInitWithoutRemoteAndAddRemoteLater(t *testing.T) {
	c := fixture(t)
	initialized := c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	if initialized.Project != "demo" {
		t.Fatalf("unexpected project: %+v", initialized)
	}
	sharedPath := filepath.Join(c.Source, ".awl", "project.yaml")
	localPath := filepath.Join(c.Source, ".git", "awl", "local.yaml")
	if bind, err := parseLocal(localPath); err != nil || bind.Slug != "demo" || bind.Remote != "" {
		t.Fatalf("local-only canonical binding: %+v %v", bind, err)
	}
	if _, err := os.Lstat(sharedPath); !os.IsNotExist(err) {
		t.Fatalf("init must not create a legacy declaration: %v", err)
	}
	original := []byte("---\r\nstatus: active\r\n---\r\nOriginal Markdown\r\n")
	created := c.mustCall(t, original, "create", "Activities/test.md", "--request-id", "local-only-create", "--json")
	before := c.git(t, "rev-list", "--all", "--count")
	added := c.mustCall(t, nil, "remote", "add", "git@example.invalid:demo.git", "--json")
	if added.Status != "remote_added" || added.Project != "demo" {
		t.Fatalf("remote add result: %+v", added)
	}
	if bind, err := parseLocal(localPath); err != nil || bind.Remote != "git@example.invalid:demo.git" {
		t.Fatalf("canonical remote config: %+v %v", bind, err)
	}
	if _, err := os.Lstat(sharedPath); !os.IsNotExist(err) {
		t.Fatalf("remote add must not create a legacy declaration: %v", err)
	}
	again := c.mustCall(t, nil, "remote", "add", "git@example.invalid:demo.git", "--json")
	if again.Status != "remote_unchanged" {
		t.Fatalf("same remote must be idempotent: %+v", again)
	}
	initAgain := c.mustCall(t, nil, "init", "--json")
	if initAgain.Status != "initialized" {
		t.Fatalf("init repeated after remote add: %+v", initAgain)
	}
	rc, out, _ := c.call(nil, "remote", "add", "git@example.invalid:other.git", "--json")
	if rc == 0 || !bytes.Contains(out, []byte("REMOTE_ALREADY_CONFIGURED")) {
		t.Fatalf("different remote was accepted: %d %s", rc, out)
	}
	if got := c.read(t, "Activities/test.md"); !bytes.Equal(got, original) {
		t.Fatalf("remote config changed documents: %q", got)
	}
	if before != c.git(t, "rev-list", "--all", "--count") || created.Commit == "" {
		t.Fatal("remote add unexpectedly committed in source repository")
	}
	bind, err := parseLocal(localPath)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "--git-dir="+bind.LocalRepo, "rev-parse", managedRef)
	head, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(head)) != created.Commit {
		t.Fatalf("remote add unexpectedly advanced managed Git head: %s %v", head, err)
	}
}

func TestRemoteAddRejectsInvalidOrUninitialized(t *testing.T) {
	c := fixture(t)
	rc, out, _ := c.call(nil, "remote", "add", "git@example.invalid:demo.git", "--json")
	if rc == 0 || !bytes.Contains(out, []byte("PROJECT_NOT_INITIALIZED")) {
		t.Fatalf("remote add without init: %d %s", rc, out)
	}
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	shared := filepath.Join(c.Source, ".git", "awl", "local.yaml")
	original, err := os.ReadFile(shared)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"-upload-pack=evil", "https://user:token@host.test/repo", "https://host.test/a#frag"} {
		rc, out, _ = c.call(nil, "remote", "add", invalid, "--json")
		if rc == 0 || !bytes.Contains(out, []byte("INVALID_REMOTE")) {
			t.Fatalf("unsafe remote accepted %q: %d %s", invalid, rc, out)
		}
	}
	now, err := os.ReadFile(shared)
	if err != nil || !bytes.Equal(now, original) {
		t.Fatalf("invalid remote changed config: %q %v", now, err)
	}
}

func TestRemoteAddRepairsPartialConfigAndPreservesComments(t *testing.T) {
	for _, advanced := range []string{"shared", "local"} {
		t.Run(advanced, func(t *testing.T) {
			c := fixture(t)
			c.mustCall(t, nil, "init", "--slug", "demo", "--json")
			c.writeLegacyDeclaration(t)
			shared := filepath.Join(c.Source, ".awl", "project.yaml")
			local := filepath.Join(c.Source, ".git", "awl", "local.yaml")
			// Simulate an interrupted two-file update using the same non-destructive injection step.
			target, section := shared, "storage"
			if advanced == "local" {
				target, section = local, "binding"
			}
			original, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			withComment := bytes.ReplaceAll(original, []byte("\n"), []byte("\r\n"))
			withComment = append(withComment, []byte("# existing user comment\r\n")...)
			after, err := withRemote(withComment, section, "git@example.invalid:demo.git")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, after, 0600); err != nil {
				t.Fatal(err)
			}
			r := c.mustCall(t, nil, "remote", "add", "git@example.invalid:demo.git", "--json")
			if r.Status != "remote_added" {
				t.Fatalf("repair: %+v", r)
			}
			r = c.mustCall(t, nil, "remote", "add", "git@example.invalid:demo.git", "--json")
			if r.Status != "remote_unchanged" {
				t.Fatalf("second repair: %+v", r)
			}
			now, err := os.ReadFile(target)
			if err != nil || !bytes.Contains(now, []byte("# existing user comment\r\n")) || !bytes.Contains(now, []byte("\r\n")) {
				t.Fatalf("updated config reformatted user bytes: %q %v", now, err)
			}
			if _, err := parseLocal(local); err != nil {
				t.Fatal(err)
			}
			if _, _, _, err := parseSharedTarget(shared); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestConcurrentIdenticalRemoteAdd(t *testing.T) {
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	type outcome struct {
		code   int
		output []byte
		stderr string
	}
	resultCh := make(chan outcome, 2)
	for range 2 {
		go func() {
			code, out, err := c.call(nil, "remote", "add", "git@example.invalid:demo.git", "--json")
			resultCh <- outcome{code, out, err}
		}()
	}
	statuses := map[string]int{}
	for range 2 {
		r := <-resultCh
		if r.code != 0 {
			t.Fatalf("racing remote add: %d %s %s", r.code, r.output, r.stderr)
		}
		var parsed result
		if e := json.Unmarshal(r.output, &parsed); e != nil {
			t.Fatal(e)
		}
		statuses[parsed.Status]++
	}
	if statuses["remote_added"] != 1 || statuses["remote_unchanged"] != 1 {
		t.Fatalf("race outcomes: %+v", statuses)
	}
}

// A racing init must never leave a second managed store or surface a raw
// filesystem error: the loser either reuses the winner's binding or fails with
// a domain conflict.
// While init.lock is held, a re-init must wait rather than act on the state it
// read before locking. After the lock is released it re-reads the canonical
// binding and observes a writer's update instead of failing or overwriting it.
func TestReinitReReadsBindingUnderLock(t *testing.T) {
	c := fixture(t)
	first := c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	if first.Status != "initialized" {
		t.Fatalf("initial setup: %+v", first)
	}
	localPath := filepath.Join(c.Source, ".git", "awl", "local.yaml")
	unlock, err := flock(filepath.Join(c.Source, ".git", "awl", "init.lock"))
	if err != nil {
		t.Fatalf("lock init.lock: %v", err)
	}
	type outcome struct {
		code int
		out  []byte
	}
	done := make(chan outcome, 1)
	go func() {
		code, out, _ := c.call(nil, "init", "--json")
		done <- outcome{code, out}
	}()
	// Give init time to read its preflight and block on init.lock. While the
	// lock is held the binding changes directly: init must not return before
	// the lock is released.
	time.Sleep(500 * time.Millisecond)
	select {
	case r := <-done:
		unlock()
		t.Fatalf("reinit finished without holding init.lock: %d %s", r.code, r.out)
	default:
	}
	before, err := parseLocal(localPath)
	if err != nil {
		unlock()
		t.Fatal(err)
	}
	updated := []byte("schema: 1\nbinding:\n  slug: demo\n  remote: git@example.invalid:racy.git\nstorage:\n  localRepo: " + before.LocalRepo + "\n")
	if err := os.WriteFile(localPath, updated, 0600); err != nil {
		unlock()
		t.Fatal(err)
	}
	unlock()
	r := <-done
	if r.code != 0 || !bytes.Contains(r.out, []byte(`"status":"initialized"`)) {
		t.Fatalf("reinit rejected or failed: %d %s", r.code, r.out)
	}
	if bind, err := parseLocal(localPath); err != nil || bind.Remote != "git@example.invalid:racy.git" {
		t.Fatalf("reinit did not observe the locked binding: %+v %v", bind, err)
	}
}

func TestConcurrentIdenticalInitCreatesOneStore(t *testing.T) {
	c := fixture(t)
	type outcome struct {
		code   int
		output []byte
		stderr string
	}
	resultCh := make(chan outcome, 2)
	for range 2 {
		go func() {
			code, out, err := c.call(nil, "init", "--slug", "demo", "--json")
			resultCh <- outcome{code, out, err}
		}()
	}
	succeeded := 0
	for range 2 {
		r := <-resultCh
		switch {
		case r.code == 0:
			succeeded++
		case bytes.Contains(r.output, []byte("PROJECT_CONFLICT")):
		default:
			t.Fatalf("racing init failed unexpectedly: %d %s %s", r.code, r.output, r.stderr)
		}
	}
	if succeeded == 0 {
		t.Fatal("no racing init succeeded")
	}
	entries, err := os.ReadDir(filepath.Join(c.Data, "awl", "repos"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("racing init left %d managed stores: %v", len(entries), err)
	}
}

func TestReadAndRemoteAddDoNotRequireWriterIdentity(t *testing.T) {
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	c.mustCall(t, []byte("Persisted markdown\n"), "create", "Docs/one.md", "--json")
	c.git(t, "config", "--local", "--unset", "user.name")
	c.git(t, "config", "--local", "--unset", "user.email")
	if got := c.read(t, "Docs/one.md"); string(got) != "Persisted markdown\n" {
		t.Fatalf("identity-free read returned %q", got)
	}
	added := c.mustCall(t, nil, "remote", "add", "ssh://git@example.invalid/worklog.git", "--json")
	if added.Status != "remote_added" {
		t.Fatalf("identity-free remote config: %+v", added)
	}
	home := t.TempDir()
	code, out, _ := c.callWithEnv([]string{"HOME=" + home}, []byte("New content"), "create", "Docs/new.md", "--json")
	if code == 0 || !bytes.Contains(out, []byte("IDENTITY_UNAVAILABLE")) {
		t.Fatalf("write without attribution succeeded: %d %s", code, out)
	}
}

func TestGitRefLockFailureIsNotMisclassifiedAsConcurrentConflict(t *testing.T) {
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")

	repos, err := filepath.Glob(filepath.Join(c.Data, "awl", "repos", "*"))
	if err != nil || len(repos) != 1 {
		t.Fatalf("find managed repository: %v, paths=%v", err, repos)
	}
	gitDir := repos[0]
	before, err := headCommit(project{GitDir: gitDir})
	if err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(gitDir, "refs", "heads", "awl.lock")
	// An existing Git ref lock makes update-ref fail without changing HEAD.
	// This is an infrastructure failure, not a concurrent accepted request.
	if err := os.WriteFile(lockPath, []byte("held by another Git process"), 0600); err != nil {
		t.Fatal(err)
	}
	content := []byte("# Retriable document\n")
	code, output, stderr := c.call(content, "create", "Specs/retry.md", "--request-id", "ref-lock-01", "--json")
	if code == 0 {
		t.Fatalf("unexpected success with locked Git ref: %s, stderr=%s", output, stderr)
	}
	var response result
	if err := json.Unmarshal(output, &response); err != nil {
		t.Fatalf("expected structured failure: %s: %v", output, err)
	}
	if response.Error == nil || response.Error.Code != "GIT_PUBLICATION_FAILED" {
		t.Fatalf("ref lock misclassified as a concurrent conflict: %+v; stderr=%s", response, stderr)
	}
	after, err := headCommit(project{GitDir: gitDir})
	if err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("a failed publication changed managed HEAD: before %s, after %s", before, after)
	}
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	published := c.mustCall(t, content, "create", "Specs/retry.md", "--request-id", "ref-lock-01", "--json")
	if published.Status != "applied" || published.Replayed || published.Commit == before {
		t.Fatalf("retry should create one valid audited commit: %+v", published)
	}
	if got := c.read(t, "Specs/retry.md"); !bytes.Equal(got, content) {
		t.Fatalf("retry corrupted Markdown: %q", got)
	}
}

func TestGitContextCancellationAndBoundedCapture(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := gitContext(ctx, "", nil, nil, "--version"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Git subprocess must preserve context error: %v", err)
	}
	var out boundedOutput
	out.limit = 4
	if n, err := out.Write([]byte("abc")); err != nil || n != 3 {
		t.Fatalf("first write: n=%d error=%v", n, err)
	}
	if n, err := out.Write([]byte("defgh")); err != nil || n != 5 {
		t.Fatalf("truncated write must still drain all bytes: n=%d error=%v", n, err)
	}
	if !out.overflow || out.String() != "abcd" {
		t.Fatalf("unexpected bounded output state: overflow=%t contents=%q", out.overflow, out.String())
	}
}

func TestGitRefPublishedDespiteFailedSubprocessResponse(t *testing.T) {
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--json")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	toolDir := t.TempDir()
	// This test-only wrapper lets the real Git ref update succeed but then
	// reports a nonzero exit code, modeling a lost/ambiguous acknowledgement.
	wrapper := "#!/bin/sh\n" +
		"if [ \"$2\" = \"update-ref\" ]; then\n" +
		"  \"$AWL_TEST_REAL_GIT\" \"$@\" || exit $?\n" +
		"  exit 73\n" +
		"fi\n" +
		"exec \"$AWL_TEST_REAL_GIT\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(toolDir, "git"), []byte(wrapper), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWL_TEST_REAL_GIT", realGit)
	t.Setenv("PATH", toolDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	content := []byte("# accepted even with lost Git response\n")
	first := c.mustCall(t, content, "create", "Specs/confirmed.md", "--request-id", "lost-git-response", "--json")
	if first.Status != "applied" || first.Commit == "" || first.Replayed {
		t.Fatalf("published commit should be confirmed by re-reading the Git ref: %+v", first)
	}
	retry := c.mustCall(t, content, "create", "Specs/confirmed.md", "--request-id", "lost-git-response", "--json")
	if !retry.Replayed || retry.Commit != first.Commit {
		t.Fatalf("same request must replay the published audited commit: first=%+v retry=%+v", first, retry)
	}
	if got := c.read(t, "Specs/confirmed.md"); !bytes.Equal(got, content) {
		t.Fatalf("confirmed commit did not preserve Markdown: %q", got)
	}
}

// writeLegacyDeclarationBody materializes an optional legacy .awl/project.yaml
// declaration, mirroring an installation that still tracks one. Ordinary init
// never creates this file.
func (c testCLI) writeLegacyDeclarationBody(t *testing.T, body string) string {
	t.Helper()
	dir := filepath.Join(c.Source, ".awl")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "project.yaml")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// writeLegacyDeclaration writes a declaration coherent with the canonical
// binding already created by init.
func (c testCLI) writeLegacyDeclaration(t *testing.T) string {
	t.Helper()
	bind, err := parseLocal(filepath.Join(c.Source, ".git", "awl", "local.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	body := "schema: 1\nproject:\n  slug: " + bind.Slug + "\n"
	if bind.Remote != "" {
		body += "storage:\n  remote: " + bind.Remote + "\n"
		if bind.RemoteBranch != defaultRemoteBranch {
			body += "  remoteBranch: " + bind.RemoteBranch + "\n"
		}
	}
	return c.writeLegacyDeclarationBody(t, body)
}
