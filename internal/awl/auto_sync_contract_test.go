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
	c, p, _ := autoSyncProject(t)
	const count = 4
	var wg sync.WaitGroup
	results := make(chan int, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			path := []string{"Notes/a.md", "Notes/b.md", "Notes/c.md", "Notes/d.md"}[i]
			rc, _, _ := c.call([]byte(path), "create", path, "--json")
			results <- rc
		}(i)
	}
	wg.Wait()
	close(results)
	for rc := range results {
		if rc != 0 {
			t.Fatalf("concurrent write exit %d", rc)
		}
	}
	state := mustSyncState(t, p)
	// A concurrent publication can advance the local head during the
	// exchange, causing a safe rejection. The attempt still starts cooldown.
	if state.LastAttempt.IsZero() {
		t.Fatalf("no shared attempt: %+v", state)
	}
	c.mustCall(t, []byte("last"), "create", "Notes/last.md", "--json")
	if mustSyncState(t, p) != state {
		t.Fatal("concurrent attempts did not share cooldown")
	}
	syncTestStatus(t, c, "published")
}
