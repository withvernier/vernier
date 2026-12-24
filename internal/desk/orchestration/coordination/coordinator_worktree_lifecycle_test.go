package coordination_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/orchestration/coordination"
)

func countCoordWorktreeDirs(t *testing.T, repoPath string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(repoPath, ".worktrees"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("ReadDir .worktrees: %v", err)
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "coord-") {
			dirs = append(dirs, e.Name())
		}
	}
	return dirs
}

func retryDispatchHTTP(t *testing.T, f *coordTestFixture, id int64, profileID string) coordination.CoordinatorDispatch {
	t.Helper()
	rec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/dispatches/%d/retry", id), map[string]string{"profile_id": profileID})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/coordinator/dispatches/%d/retry = %d %s", id, rec.Code, rec.Body.String())
	}
	var out coordination.CoordinatorDispatch
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode retry response: %v (%s)", err, rec.Body.String())
	}
	return out
}

func waitForDispatchRunningWithWorktree(t *testing.T, f *coordTestFixture, id int64, timeout time.Duration) coordination.CoordinatorDispatch {
	t.Helper()
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(30 * time.Millisecond) {
		if d, ok := findDispatchByID(f.getStatus(t), id); ok && d.Status == coordinator.DispatchRunning && d.WorktreePath != "" && d.Branch != "" {
			return d
		}
	}
	t.Fatalf("timed out waiting for dispatch %d to start running with worktree", id)
	return coordination.CoordinatorDispatch{}
}

func TestCoordinatorWorktreeRetryReusesPoolSlotWithoutLeak(t *testing.T) {
	f, _, _ := newSupervisorFixture(t, coordination.WithSupervisorWorktreePoolSize(2), coordination.WithSupervisorBreaker(10, 2*time.Minute))
	allowTestBinaries(f, "/bin/sh")

	// First run leaves dirty tracked file, untracked junk, and web/node_modules, then fails.
	saveShellProfile(t, f, "dirty-fail", "Dirty Fail",
		"mkdir -p pkg web/node_modules/demo && echo '// dirty1' >> pkg/a.go && echo 'junk' > stale.tmp && echo 'cached' > web/node_modules/demo/index.js && exit 1")
	d1Queued := refreshAndApproveSingle(t, f, "P1 · pool retry reuse", []string{"pkg/a.go"}, "dirty-fail")
	d1 := waitForDispatchTerminal(t, f, d1Queued.ID, 15*time.Second)
	if d1.Status != coordinator.DispatchFailed || d1.WorktreePath == "" || d1.Branch == "" {
		t.Fatalf("expected failed dispatch #1 with worktree, got %+v", d1)
	}

	repoPath := f.app.repos[f.app.project].Path
	if dirs := countCoordWorktreeDirs(t, repoPath); len(dirs) != 1 {
		t.Fatalf("expected 1 coord worktree after first failure, got %v", dirs)
	}

	// Second run checks stale.tmp was cleaned and web/node_modules survived, then dirties again and fails.
	checkScript := "if [ -e stale.tmp ]; then echo 'STALE_LEAKED' >&2; exit 9; fi; " +
		"if [ ! -f web/node_modules/demo/index.js ]; then echo 'NODE_MODULES_LOST' >&2; exit 8; fi; " +
		"echo '// dirty2' >> pkg/a.go; exit 1"
	saveShellProfile(t, f, "dirty-fail", "Dirty Fail", checkScript)

	d2Created := retryDispatchHTTP(t, f, d1.ID, "dirty-fail")
	d2 := waitForDispatchTerminal(t, f, d2Created.ID, 15*time.Second)
	if d2.Status != coordinator.DispatchFailed {
		t.Fatalf("expected failed dispatch #2, got %+v", d2)
	}
	if d2.ExitCode == nil || *d2.ExitCode != 1 {
		t.Fatalf("expected exit code 1 (stale cleaned & web/node_modules preserved), got %v; logs=%s",
			d2.ExitCode, fetchDispatchLogs(t, f, d2.ID, 50).Lines)
	}
	if d2.WorktreePath != d1.WorktreePath {
		t.Fatalf("expected retry #2 to reuse pooled worktree %q, got %q", d1.WorktreePath, d2.WorktreePath)
	}
	if d2.Branch == d1.Branch || !strings.HasPrefix(d2.Branch, "coord/") {
		t.Fatalf("expected fresh coord/* branch on retry #2, got %q (prev %q)", d2.Branch, d1.Branch)
	}
	if gitBranchExists(t, repoPath, d1.Branch) {
		t.Fatalf("expected replaced branch %q to be deleted", d1.Branch)
	}
	if dirs := countCoordWorktreeDirs(t, repoPath); len(dirs) != 1 {
		t.Fatalf("expected 1 coord worktree after retry #2 (no leak), got %v", dirs)
	}

	// Third retry must also reuse the same single slot without leaking worktrees.
	d3Created := retryDispatchHTTP(t, f, d2.ID, "dirty-fail")
	d3 := waitForDispatchTerminal(t, f, d3Created.ID, 15*time.Second)
	if d3.WorktreePath != d1.WorktreePath {
		t.Fatalf("expected retry #3 to reuse pooled worktree %q, got %q", d1.WorktreePath, d3.WorktreePath)
	}
	if gitBranchExists(t, repoPath, d2.Branch) {
		t.Fatalf("expected replaced branch %q to be deleted", d2.Branch)
	}
	if dirs := countCoordWorktreeDirs(t, repoPath); len(dirs) != 1 {
		t.Fatalf("expected 1 coord worktree after retry #3 (no leak), got %v", dirs)
	}
}

func TestCoordinatorWorktreeRetryWithPoolDisabledDeletesReplacedWorktree(t *testing.T) {
	f, _, _ := newSupervisorFixture(t, coordination.WithSupervisorWorktreePoolSize(0), coordination.WithSupervisorBreaker(10, 2*time.Minute))
	allowTestBinaries(f, "/bin/sh")
	saveShellProfile(t, f, "dirty-fail", "Dirty Fail", "mkdir -p pkg && echo '// dirty' >> pkg/a.go && exit 1")

	d1Queued := refreshAndApproveSingle(t, f, "P1 · pool disabled retry", []string{"pkg/a.go"}, "dirty-fail")
	d1 := waitForDispatchTerminal(t, f, d1Queued.ID, 15*time.Second)
	if d1.Status != coordinator.DispatchFailed || d1.WorktreePath == "" {
		t.Fatalf("expected failed dispatch #1 with worktree, got %+v", d1)
	}

	d2Created := retryDispatchHTTP(t, f, d1.ID, "dirty-fail")
	d2 := waitForDispatchTerminal(t, f, d2Created.ID, 15*time.Second)
	if d2.WorktreePath == "" || d2.WorktreePath == d1.WorktreePath {
		t.Fatalf("expected fresh worktree when pool is disabled, d1=%q d2=%q", d1.WorktreePath, d2.WorktreePath)
	}
	if _, err := os.Stat(d1.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("expected replaced worktree %q deleted when pool disabled, err=%v", d1.WorktreePath, err)
	}
	repoPath := f.app.repos[f.app.project].Path
	if gitBranchExists(t, repoPath, d1.Branch) {
		t.Fatalf("expected replaced branch %q deleted", d1.Branch)
	}
	if dirs := countCoordWorktreeDirs(t, repoPath); len(dirs) != 1 {
		t.Fatalf("expected exactly 1 coord worktree on disk, got %v", dirs)
	}
}

func TestRetryStoppedPartRecyclesWorktreeAcrossRestart(t *testing.T) {
	f, _, _ := newSupervisorFixture(t, coordination.WithSupervisorWorktreePoolSize(2))
	allowTestBinaries(f, "/bin/sh")
	saveShellProfile(t, f, "sleep-sh", "Sleep SH", "echo READY; sleep 30")

	d1Queued := refreshAndApproveSingle(t, f, "P1 · stopped part retry", []string{"pkg/a.go"}, "sleep-sh")
	d1 := waitForDispatchRunningWithWorktree(t, f, d1Queued.ID, 15*time.Second)

	if rec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/dispatches/%d/stop", d1.ID), nil); rec.Code != http.StatusOK {
		t.Fatalf("stop dispatch #1 = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(d1.WorktreePath); err != nil {
		t.Fatalf("expected stopped worktree preserved until retry/resume, err=%v", err)
	}

	d2Created := retryDispatchHTTP(t, f, d1.ID, "sleep-sh")
	d2 := waitForDispatchRunningWithWorktree(t, f, d2Created.ID, 15*time.Second)
	defer func() {
		_ = f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/dispatches/%d/stop", d2.ID), nil)
	}()

	if d2.WorktreePath != d1.WorktreePath {
		t.Fatalf("expected retry of stopped part to reuse pooled worktree %q, got %q", d1.WorktreePath, d2.WorktreePath)
	}
	if d2.Branch == d1.Branch {
		t.Fatalf("expected new branch on retry, got %q", d2.Branch)
	}
	repoPath := f.app.repos[f.app.project].Path
	if gitBranchExists(t, repoPath, d1.Branch) {
		t.Fatalf("expected stopped branch %q deleted on retry", d1.Branch)
	}
	if dirs := countCoordWorktreeDirs(t, repoPath); len(dirs) != 1 {
		t.Fatalf("expected 1 coord worktree on disk (no leak), got %v", dirs)
	}
}
