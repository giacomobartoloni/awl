package awl

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

const syncInterval = 5 * time.Minute

// State is shared by source worktrees and is separate from document history.
// The target fingerprint avoids storing remote URLs or credentials here.
type syncState struct {
	Target      string    `json:"target"`
	LastAttempt time.Time `json:"last_attempt"`
	LastSuccess time.Time `json:"last_success"`
}

func syncStatePath(p project) string {
	return filepath.Join(p.Common, "awl", "sync-state.json")
}

func syncTarget(p project) string {
	return hash([]byte(p.GitDir + "\x00" + p.Remote + "\x00" + p.RemoteBranch))
}

func readSyncState(path string) (syncState, error) {
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return syncState{}, nil
	}
	if err != nil {
		return syncState{}, err
	}
	if !st.Mode().IsRegular() {
		return syncState{}, fail("SYNC_STATE_INVALID", "sync state must be a regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return syncState{}, err
	}
	var state syncState
	if err = json.Unmarshal(data, &state); err != nil || state.Target == "" || state.LastAttempt.IsZero() {
		return syncState{}, fail("SYNC_STATE_INVALID", "invalid sync state")
	}
	return state, nil
}

func writeSyncState(path string, state syncState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".awl-sync-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func syncEligible(state syncState, target string, now time.Time) bool {
	return state.Target != target || state.LastAttempt.IsZero() || now.Sub(state.LastAttempt) >= syncInterval
}

// prepareSyncAttempt records the attempt before any remote operation. A false
// attempt means the automatic cooldown is still active.
func prepareSyncAttempt(p project, mode syncMode) (syncState, bool, error) {
	path := syncStatePath(p)
	state, stateErr := readSyncState(path)
	now := time.Now().UTC()
	target := syncTarget(p)
	if mode == automaticSync && stateErr == nil && !syncEligible(state, target, now) {
		return state, false, nil
	}
	if stateErr == nil {
		if state.Target != target {
			state = syncState{Target: target}
		}
		state.LastAttempt = now
		stateErr = writeSyncState(path, state)
	}
	return state, true, stateErr
}

// The caller holds sync.lock throughout eligibility, bookkeeping and exchange.
// Manual sync always attempts exchange, even when bookkeeping is unavailable.
func syncWithState(p project, mode syncMode) (result, error) {
	state, attempt, stateErr := prepareSyncAttempt(p, mode)
	if !attempt {
		return result{Status: "deferred"}, nil
	}
	r := result{Project: p.Slug, RemoteBranch: p.RemoteBranch}
	if stateErr != nil {
		if mode == automaticSync {
			return result{}, fail("SYNC_STATE_FAILED", "cannot record the sync attempt")
		}
		r.Warning = "Could not record sync timing."
	}
	var err error
	r.Status, r.Commit, r.RemoteCommit, err = syncFastForward(p)
	if err == nil && stateErr == nil {
		state.LastSuccess = time.Now().UTC()
		if writeSyncState(syncStatePath(p), state) != nil {
			r.Warning = "Could not record the successful sync time."
		}
	}
	return r, err
}

// finishWrite runs only after publication is confirmed. The accepted result
// remains authoritative even if synchronization or its bookkeeping fails.
func (c *cli) finishWrite(p project, parent string, r result) int {
	if p.Remote == "" {
		return c.emit(r)
	}
	before, err := treeOID(p, parent)
	if err == nil && before == r.Tree {
		return c.emit(r)
	}
	var synced result
	if err == nil {
		synced, err = c.runSync(automaticSync)
	}
	if err != nil {
		r.SyncStatus = "failed"
		// Git errors can contain remote URLs and transport output.
		code := coded(err).Code
		if code == "SYNC_RELATIVE_REMOTE" {
			r.Warning = "Local write saved. Automatic sync skipped (SYNC_RELATIVE_REMOTE). Verify the relative destination from the intended directory before manual sync."
		} else {
			r.Warning = "Local write saved. Automatic sync could not complete (" + code + "). Run awl sync to retry."
		}
		return c.emit(r)
	}
	r.SyncStatus = synced.Status
	r.RemoteCommit = synced.RemoteCommit
	r.RemoteBranch = synced.RemoteBranch
	r.Warning = synced.Warning
	return c.emit(r)
}
