package awl

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func autoSyncProject(t *testing.T) (testCLI, project, string) {
	t.Helper()
	remote := syncTestBareRemote(t)
	c := fixture(t)
	c.mustCall(t, nil, "init", "--slug", "demo", "--remote", remote, "--json")
	common := filepath.Join(c.Source, ".git")
	b, err := parseLocal(filepath.Join(common, "awl", "local.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return c, project{Common: common, GitDir: b.LocalRepo, Remote: b.Remote, RemoteBranch: b.RemoteBranch}, remote
}

func mustSyncState(t *testing.T, p project) syncState {
	t.Helper()
	state, err := readSyncState(syncStatePath(p))
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func expireSyncAttempt(t *testing.T, p project) syncState {
	t.Helper()
	state := mustSyncState(t, p)
	state.LastAttempt = time.Now().UTC().Add(-syncInterval)
	if err := writeSyncState(syncStatePath(p), state); err != nil {
		t.Fatal(err)
	}
	return state
}

func TestAutoSyncEligibilityBoundary(t *testing.T) {
	now := time.Now().UTC()
	state := syncState{Target: "one", LastAttempt: now}
	for _, tc := range []struct {
		target  string
		elapsed time.Duration
		want    bool
	}{
		{"one", syncInterval - time.Nanosecond, false},
		{"one", syncInterval, true},
		{"one", syncInterval + time.Second, true},
		{"two", 0, true},
	} {
		if got := syncEligible(state, tc.target, now.Add(tc.elapsed)); got != tc.want {
			t.Errorf("target %q elapsed %s: got %v", tc.target, tc.elapsed, got)
		}
	}
}

func TestAutoSyncFirstWriteCooldownAndManualOverride(t *testing.T) {
	c, p, remote := autoSyncProject(t)
	first := c.mustCall(t, []byte("first\n"), "create", "Notes/first.md", "--request-id", "first", "--json")
	state := mustSyncState(t, p)
	if first.Warning != "" || state.LastAttempt.IsZero() || state.LastSuccess.IsZero() ||
		syncTestTip(t, remote, p.RemoteBranch) != first.Commit {
		t.Fatalf("first write did not publish: result=%+v state=%+v", first, state)
	}
	second := c.mustCall(t, []byte("second\n"), "create", "Notes/second.md", "--json")
	if second.Warning != "" || syncTestTip(t, remote, p.RemoteBranch) != first.Commit || mustSyncState(t, p) != state {
		t.Fatalf("cooldown changed remote or timing: %+v", second)
	}
	manual := syncTestStatus(t, c, "published")
	if manual.Commit != second.Commit || syncTestTip(t, remote, p.RemoteBranch) != second.Commit {
		t.Fatalf("manual sync failed to override cooldown: %+v", manual)
	}
	after := mustSyncState(t, p)
	if !after.LastAttempt.After(state.LastAttempt) || !after.LastSuccess.After(state.LastSuccess) {
		t.Fatalf("manual sync did not update timing: before=%+v after=%+v", state, after)
	}
	third := c.mustCall(t, []byte("third\n"), "create", "Notes/third.md", "--json")
	if third.Warning != "" || syncTestTip(t, remote, p.RemoteBranch) != second.Commit {
		t.Fatalf("manual sync did not begin cooldown: %+v", third)
	}
}

func TestAutoSyncFailurePreservesLocalResultAndSuccessTime(t *testing.T) {
	c, p, remote := autoSyncProject(t)
	first := c.mustCall(t, []byte("first"), "create", "Notes/first.md", "--json")
	old := expireSyncAttempt(t, p)
	if err := os.Rename(remote, remote+".offline"); err != nil {
		t.Fatal(err)
	}
	second := c.mustCall(t, []byte("second"), "create", "Notes/second.md", "--json")
	if second.Status != "applied" || len(second.Members) != 1 || second.Members[0].Status != "applied" ||
		!strings.Contains(second.Warning, "SYNC_REMOTE_UNAVAILABLE") || strings.Contains(second.Warning, remote) {
		t.Fatalf("failed sync changed local result or leaked target: %+v", second)
	}
	if string(c.read(t, "Notes/second.md")) != "second" {
		t.Fatal("local document lost")
	}
	state := mustSyncState(t, p)
	if !state.LastAttempt.After(old.LastAttempt) || state.LastSuccess != old.LastSuccess {
		t.Fatalf("failure changed success time: old=%+v new=%+v", old, state)
	}
	rc, out, stderr := c.call([]byte("third"), "create", "Notes/third.md")
	if rc != 0 || stderr != "" || bytes.Contains(out, []byte("warning:")) {
		t.Fatalf("failed attempt did not start cooldown: %d %q %q", rc, out, stderr)
	}
	if err := os.Rename(remote+".offline", remote); err != nil {
		t.Fatal(err)
	}
	if syncTestTip(t, remote, p.RemoteBranch) != first.Commit {
		t.Fatal("failed attempt altered remote")
	}
	syncTestStatus(t, c, "published")
}

func TestAutoSyncSkipsReplayAuditAndNetZeroButPublishesPartial(t *testing.T) {
	c, p, remote := autoSyncProject(t)
	first := c.mustCall(t, []byte("A"), "create", "Notes/a.md", "--request-id", "original", "--json")
	state := expireSyncAttempt(t, p)
	replay := c.mustCall(t, []byte("A"), "create", "Notes/a.md", "--request-id", "original", "--json")
	if !replay.Replayed {
		t.Fatal("expected replay")
	}
	rc, _, _ := c.call([]byte("duplicate"), "create", "Notes/a.md", "--json")
	if rc != 2 {
		t.Fatalf("duplicate exit %d", rc)
	}
	netZero := []byte(`{"request_id":"net-zero","operations":[{"op":"edit","path":"Notes/a.md","old":"A","new":"B"},{"op":"edit","path":"Notes/a.md","old":"B","new":"A"}]}`)
	c.mustCall(t, netZero, "apply", "--json")
	if mustSyncState(t, p) != state || syncTestTip(t, remote, p.RemoteBranch) != first.Commit {
		t.Fatal("replay, audit or net-zero triggered synchronization")
	}
	partial := []byte(`{"request_id":"partial","operations":[{"op":"create","path":"Notes/a.md","content":"duplicate"},{"op":"create","path":"Notes/b.md","content":"B"}]}`)
	rc, out, stderr := c.call(partial, "apply", "--json")
	var r result
	if err := json.Unmarshal(out, &r); err != nil || rc != 3 || stderr != "" || r.Status != "partial" || len(r.Members) != 2 ||
		syncTestTip(t, remote, p.RemoteBranch) != r.Commit {
		t.Fatalf("partial request did not publish: %d %s %s", rc, out, stderr)
	}
}

func TestAutoSyncStateFailureDoesNotRejectWriteOrBlockManualSync(t *testing.T) {
	c, p, remote := autoSyncProject(t)
	if err := os.WriteFile(syncStatePath(p), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	r := c.mustCall(t, []byte("accepted"), "create", "Notes/a.md", "--json")
	if r.Status != "applied" || !strings.Contains(r.Warning, "SYNC_STATE_FAILED") {
		t.Fatalf("bookkeeping failure changed local result: %+v", r)
	}
	manual := c.mustCall(t, nil, "sync", "--json")
	if manual.Status != "published" || manual.Warning == "" || syncTestTip(t, remote, p.RemoteBranch) != r.Commit {
		t.Fatalf("manual sync did not proceed with warning: %+v", manual)
	}
}

func TestAutoSyncConcurrentWritesShareAttempt(t *testing.T) {
	c, p, remote := autoSyncProject(t)
	if err := os.Rename(remote, remote+".offline"); err != nil {
		t.Fatal(err)
	}
	const count = 4
	var wg sync.WaitGroup
	results := make(chan result, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			path := []string{"Notes/a.md", "Notes/b.md", "Notes/c.md", "Notes/d.md"}[i]
			rc, out, stderr := c.call([]byte(path), "create", path, "--json")
			var r result
			if err := json.Unmarshal(out, &r); err != nil || rc != 0 || stderr != "" {
				t.Errorf("concurrent write: %d %s %s", rc, out, stderr)
			}
			results <- r
		}(i)
	}
	wg.Wait()
	close(results)
	failures := 0
	for r := range results {
		switch r.SyncStatus {
		case "failed":
			failures++
			if !strings.Contains(r.Warning, "SYNC_REMOTE_UNAVAILABLE") {
				t.Errorf("unexpected failure: %+v", r)
			}
		case "busy", "deferred":
		default:
			t.Errorf("unexpected sync status: %+v", r)
		}
	}
	if failures != 1 {
		t.Fatalf("got %d failed attempts, want exactly one", failures)
	}
	state := mustSyncState(t, p)
	if state.LastAttempt.IsZero() || !state.LastSuccess.IsZero() {
		t.Fatalf("unexpected shared attempt: %+v", state)
	}
	if err := os.Rename(remote+".offline", remote); err != nil {
		t.Fatal(err)
	}
	syncTestStatus(t, c, "published")
}

func TestAutoSyncStatusAndBusyLock(t *testing.T) {
	c, p, _ := autoSyncProject(t)
	unlock, err := flock(filepath.Join(p.Common, "awl", "sync.lock"))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan result, 1)
	go func() {
		rc, out, _ := c.call([]byte("busy"), "create", "Notes/busy.md", "--json")
		var r result
		if rc != 0 || json.Unmarshal(out, &r) != nil {
			t.Errorf("busy write: %d %s", rc, out)
		}
		done <- r
	}()
	select {
	case r := <-done:
		if r.Status != "applied" || r.SyncStatus != "busy" || r.RemoteCommit != "" {
			t.Errorf("busy result: %+v", r)
		}
	case <-time.After(5 * time.Second):
		unlock()
		t.Fatal("automatic sync blocked on lock")
	}
	unlock()
	r := c.mustCall(t, []byte("publish"), "create", "Notes/publish.md", "--json")
	if r.SyncStatus != "published" || r.RemoteCommit == "" || r.RemoteBranch != p.RemoteBranch {
		t.Fatalf("published result: %+v", r)
	}
	r = c.mustCall(t, []byte("deferred"), "create", "Notes/deferred.md", "--json")
	if r.SyncStatus != "deferred" || r.RemoteCommit != "" || r.RemoteBranch != "" {
		t.Fatalf("deferred result: %+v", r)
	}
}

func TestRelativeRemoteAnchoredAtConfiguration(t *testing.T) {
	for _, method := range []string{"init", "add"} {
		t.Run(method, func(t *testing.T) {
			c := fixture(t)
			nested := filepath.Join(c.Source, "nested")
			if err := os.Mkdir(nested, 0700); err != nil {
				t.Fatal(err)
			}
			real := filepath.Join(nested, "remote.git")
			decoy := filepath.Join(c.Source, "remote.git")
			syncTestGit(t, "init", "--bare", "-q", real)
			syncTestGit(t, "init", "--bare", "-q", decoy)
			sourceDir := c.Source
			if method == "add" {
				c.mustCall(t, nil, "init", "--slug", "demo", "--json")
			}
			c.Source = nested
			if method == "init" {
				c.mustCall(t, nil, "init", "--slug", "demo", "--remote", "./remote.git", "--json")
			} else {
				c.mustCall(t, nil, "remote", "add", "./remote.git", "--json")
			}
			c.Source = sourceDir
			r := c.mustCall(t, []byte("document"), "create", "Notes/a.md", "--json")
			if r.SyncStatus != "published" || syncTestTip(t, real, defaultRemoteBranch) != r.Commit {
				t.Fatalf("wrong publication: %+v", r)
			}
			if out := syncTestGit(t, "--git-dir", decoy, "for-each-ref", "--format=%(refname)"); out != "" {
				t.Fatalf("decoy was modified: %s", out)
			}
		})
	}
}

func TestAutoSyncRejectsLegacyRelativeRemote(t *testing.T) {
	c, p, _ := autoSyncProject(t)
	path := filepath.Join(p.Common, "awl", "local.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.ReplaceAll(data, []byte(p.Remote), []byte("./legacy.git"))
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(c.Source, "legacy.git")
	syncTestGit(t, "init", "--bare", "-q", legacy)
	r := c.mustCall(t, []byte("saved"), "create", "Notes/a.md", "--json")
	if r.Status != "applied" || r.SyncStatus != "failed" || !strings.Contains(r.Warning, "SYNC_RELATIVE_REMOTE") || r.RemoteCommit != "" {
		t.Fatalf("legacy result: %+v", r)
	}
	if out := syncTestGit(t, "--git-dir", legacy, "for-each-ref", "--format=%(refname)"); out != "" {
		t.Fatalf("legacy remote modified: %s", out)
	}
	actual, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(actual, data) {
		t.Fatalf("legacy configuration changed: %v", err)
	}
}
