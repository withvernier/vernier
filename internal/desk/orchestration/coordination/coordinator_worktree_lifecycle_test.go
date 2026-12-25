package coordination_test

import (
	"context"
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

func saveShellProfiles(t *testing.T, f *coordTestFixture, defaultID string, scripts map[string]string) {
	t.Helper()
	profiles := make(map[string]coordinator.RunnerProfile, len(scripts))
	for id, script := range scripts {
		profiles[id] = coordinator.RunnerProfile{
			Label: id, Binary: "/bin/sh", Args: []string{"-c", script},
			Parser: coordinator.ParserText, PromptMode: coordinator.PromptModeStdin,
		}
	}
	if rec := f.doOperator(t, http.MethodPut, "/api/coordinator/runners", coordinator.RunnersConfig{
		DefaultProfile: defaultID, Profiles: profiles,
	}); rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/coordinator/runners = %d %s", rec.Code, rec.Body.String())
	}
}

func refreshAndApprovePending(t *testing.T, f *coordTestFixture, title string, paths []string, profileID string) coordination.CoordinatorDispatch {
	t.Helper()
	f.createApprovedTask(t, title, paths)
	if rec := f.doOperator(t, http.MethodPost, "/api/coordinator/refresh", nil); rec.Code != http.StatusOK {
		t.Fatalf("refresh = %d %s", rec.Code, rec.Body.String())
	}
	st := f.getStatus(t)
	var targetID int64
	for _, d := range st.Dispatches {
		if d.Status == coordinator.DispatchPendingConfirm && d.TaskTitle == title {
			targetID = d.ID
			break
		}
	}
	if targetID == 0 {
		t.Fatalf("expected pending dispatch for %q, got %+v", title, st.Dispatches)
	}
	rec := f.doOperator(t, http.MethodPost, "/api/coordinator/dispatches/approve", coordination.CoordinatorApproveRequest{
		IDs: []int64{targetID}, ProfileID: profileID,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("approve = %d %s", rec.Code, rec.Body.String())
	}
	var resp coordination.CoordinatorDispatchesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || len(resp.Dispatches) != 1 {
		t.Fatalf("decode approve = %+v err=%v", resp, err)
	}
	return resp.Dispatches[0]
}

func TestWorktreePoolDrainedOnShutdown(t *testing.T) {
	f, sup, _ := newSupervisorFixture(t, coordination.WithSupervisorWorktreePoolSize(2), coordination.WithSupervisorBreaker(10, 2*time.Minute))
	allowTestBinaries(f, "/bin/sh")
	saveShellProfiles(t, f, "quick-fail", map[string]string{
		"quick-fail": "mkdir -p pkg && printf '// dirty' > pkg/a.go && exit 1",
		"sleep-wip":  "mkdir -p pkg && printf 'wip' > pkg/wip.txt && sleep 30",
	})

	d2Queued := refreshAndApprovePending(t, f, "P1 · active wip", []string{"pkg/b.go"}, "sleep-wip")
	d2 := waitForDispatchRunningWithWorktree(t, f, d2Queued.ID, 15*time.Second)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(d2.WorktreePath, "pkg/wip.txt")); err == nil {
			break
		}
	}

	d1Queued := refreshAndApprovePending(t, f, "P1 · idle pooled slot", []string{"pkg/a.go"}, "quick-fail")
	d1 := waitForDispatchTerminal(t, f, d1Queued.ID, 15*time.Second)
	if d1.Status != coordinator.DispatchFailed || d1.WorktreePath == "" || d1.WorktreePath == d2.WorktreePath {
		t.Fatalf("expected distinct failed dispatch #1 with worktree, got d1=%+v d2=%+v", d1, d2)
	}
	repoPath := f.app.repos[f.app.project].Path
	if !sup.RecycleDispatchWorktree(t.Context(), f.app.project, d1.WorktreePath, d1.Branch) {
		t.Fatalf("expected d1 worktree %q retained in pool", d1.WorktreePath)
	}
	if got := sup.WorktreePool().Len(repoPath); got != 1 {
		t.Fatalf("pool len before shutdown = %d, want 1", got)
	}

	sup.Shutdown(context.Background())

	if got := sup.WorktreePool().Len(repoPath); got != 0 {
		t.Fatalf("pool len after shutdown = %d, want 0", got)
	}
	if _, err := os.Stat(d1.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("expected drained pooled worktree %q removed on Shutdown, err=%v", d1.WorktreePath, err)
	}
	if raw, err := os.ReadFile(filepath.Join(d2.WorktreePath, "pkg/wip.txt")); err != nil || string(raw) != "wip" {
		t.Fatalf("expected interrupted dispatch worktree preserved on Shutdown, raw=%q err=%v", string(raw), err)
	}
}

func TestRetryDispatchRespectsMaxParallel(t *testing.T) {
	f, _, _ := newSupervisorFixture(t, coordination.WithSupervisorWorktreePoolSize(1), coordination.WithSupervisorBreaker(10, 2*time.Minute))
	allowTestBinaries(f, "/bin/sh")
	saveShellProfiles(t, f, "quick-fail", map[string]string{
		"quick-fail": "mkdir -p pkg && printf '// wip' > pkg/a.go && exit 1",
		"sleep-sh":   "sleep 30",
	})

	maxParallel := 1
	if _, err := f.app.coordination().CoordinatorEngine().UpdateMode(t.Context(), coordination.CoordinatorModeRequest{
		Mode: coordinator.ModeSuggest, MaxParallel: &maxParallel,
	}); err != nil {
		t.Fatalf("UpdateMode max_parallel=1: %v", err)
	}

	d1Queued := refreshAndApprovePending(t, f, "P1 · retry target", []string{"pkg/a.go"}, "quick-fail")
	d1 := waitForDispatchTerminal(t, f, d1Queued.ID, 15*time.Second)
	if d1.Status != coordinator.DispatchFailed {
		t.Fatalf("expected failed dispatch #1, got %+v", d1)
	}

	d2Queued := refreshAndApprovePending(t, f, "P1 · slot occupier", []string{"pkg/b.go"}, "sleep-sh")
	d2 := waitForDispatchRunningWithWorktree(t, f, d2Queued.ID, 15*time.Second)
	defer func() {
		_ = f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/dispatches/%d/stop", d2.ID), nil)
	}()

	beforeCount := len(f.getStatus(t).Dispatches)
	retryRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/dispatches/%d/retry", d1.ID), map[string]string{"profile_id": "quick-fail"})
	if retryRec.Code != http.StatusBadRequest || !strings.Contains(retryRec.Body.String(), "max_parallel=1") {
		t.Fatalf("expected HTTP 400 with max_parallel=1 on retry, got %d %s", retryRec.Code, retryRec.Body.String())
	}
	resumeRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/dispatches/%d/resume", d1.ID), coordination.CoordinatorResumeRequest{})
	if resumeRec.Code != http.StatusBadRequest || !strings.Contains(resumeRec.Body.String(), "max_parallel=1") {
		t.Fatalf("expected HTTP 400 with max_parallel=1 on resume, got %d %s", resumeRec.Code, resumeRec.Body.String())
	}
	if afterCount := len(f.getStatus(t).Dispatches); afterCount != beforeCount {
		t.Fatalf("rejected retry/resume created dispatch rows: before=%d after=%d", beforeCount, afterCount)
	}

	if rec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/dispatches/%d/stop", d2.ID), nil); rec.Code != http.StatusOK {
		t.Fatalf("stop slot occupier = %d %s", rec.Code, rec.Body.String())
	}
	retried := retryDispatchHTTP(t, f, d1.ID, "quick-fail")
	done := waitForDispatchTerminal(t, f, retried.ID, 15*time.Second)
	if done.Status != coordinator.DispatchFailed {
		t.Fatalf("expected retried dispatch to run after slot freed, got %+v", done)
	}
}
