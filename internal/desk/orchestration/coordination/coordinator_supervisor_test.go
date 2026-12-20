package coordination_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
)

func newSupervisorFixture(t *testing.T, opts ...CoordinatorSupervisorOption) (*coordTestFixture, *DeskCoordinatorSupervisor, string) {
	t.Helper()
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_HUB_REPO", "")
	dataDir := newTempDeskDir(t, "ctx-sup-test-")
	repoDir := initTestGitRepo(t)
	for _, rel := range []string{"pkg/a.go", "pkg/b.go", "pkg/c.go"} {
		full := filepath.Join(repoDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("package pkg\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfgDir, logDir := newTempDeskDir(t, "ctx-sup-cfg-"), newTempDeskDir(t, "ctx-sup-logs-")
	app, err := OpenProject(t.Context(), dataDir, repoDir, "main")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	t.Cleanup(app.Close)
	app.coordination().SetCoordinatorConfigDir(cfgDir)
	sup := app.coordination().AttachCoordinatorSupervisor(append([]CoordinatorSupervisorOption{coordination.WithSupervisorLogDir(logDir), coordination.WithSupervisorStopGrace(150 * time.Millisecond)}, opts...)...)
	t.Cleanup(func() { sup.Shutdown(context.Background()) })
	const host = "127.0.0.1:8791"
	return &coordTestFixture{app: app, handler: app.Handler(host), host: host, cfgDir: cfgDir}, sup, logDir
}

func saveShellProfile(t *testing.T, f *coordTestFixture, id, label, script string) coordinator.RunnerProfile {
	t.Helper()
	prof := coordinator.RunnerProfile{Label: label, Binary: "/bin/sh", Args: []string{"-c", script}, Parser: coordinator.ParserText, PromptMode: coordinator.PromptModeStdin}
	saveTestRunnerProfile(t, f, id, prof)
	return prof
}

func fetchDispatchLogs(t *testing.T, f *coordTestFixture, dispatchID int64, tail int) coordination.CoordinatorLogsResponse {
	t.Helper()
	rec := f.doOperator(t, http.MethodGet, fmt.Sprintf("/api/coordinator/dispatches/%d/logs?tail=%d", dispatchID, tail), nil)
	var logs coordination.CoordinatorLogsResponse
	if rec.Code == http.StatusOK {
		_ = json.Unmarshal(rec.Body.Bytes(), &logs)
	}
	return logs
}

func waitForBreakerPause(t *testing.T, f *coordTestFixture, timeout time.Duration) coordination.CoordinatorStatusResponse {
	t.Helper()
	var st coordination.CoordinatorStatusResponse
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(35 * time.Millisecond) {
		if st = f.getStatus(t); st.Mode == coordinator.ModePaused && st.PausedByBreaker {
			return st
		}
	}
	return st
}

func allowTestBinaries(f *coordTestFixture, bins ...string) {
	f.app.coordination().SetCoordinatorLookPath(func(bin string) (string, error) {
		for _, b := range bins {
			if bin == b {
				if b == "sh" {
					return "/bin/sh", nil
				}
				return b, nil
			}
		}
		return "", fmt.Errorf("not found: %s", bin)
	})
}

func saveTestRunnerProfile(t *testing.T, f *coordTestFixture, id string, prof coordinator.RunnerProfile) {
	t.Helper()
	if rec := f.doOperator(t, http.MethodPut, "/api/coordinator/runners", coordinator.RunnersConfig{
		DefaultProfile: id, Profiles: map[string]coordinator.RunnerProfile{id: prof},
	}); rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/coordinator/runners = %d %s", rec.Code, rec.Body.String())
	}
}

func refreshAndApproveSingle(t *testing.T, f *coordTestFixture, title string, paths []string, profileID string) coordination.CoordinatorDispatch {
	t.Helper()
	f.createApprovedTask(t, title, paths)
	if rec := f.doOperator(t, http.MethodPost, "/api/coordinator/refresh", nil); rec.Code != http.StatusOK {
		t.Fatalf("refresh = %d %s", rec.Code, rec.Body.String())
	}
	st := f.getStatus(t)
	if len(st.Dispatches) == 0 {
		t.Fatalf("expected pending dispatch, got none")
	}
	d := st.Dispatches[0]
	if rec := f.doOperator(t, http.MethodPost, "/api/coordinator/dispatches/approve", coordination.CoordinatorApproveRequest{IDs: []int64{d.ID}, ProfileID: profileID}); rec.Code != http.StatusOK {
		t.Fatalf("approve = %d %s", rec.Code, rec.Body.String())
	}
	return d
}

func findDispatchByID(st coordination.CoordinatorStatusResponse, id int64) (coordination.CoordinatorDispatch, bool) {
	for _, d := range st.Dispatches {
		if d.ID == id {
			return d, true
		}
	}
	return coordination.CoordinatorDispatch{}, false
}

func TestCoordinatorSupervisorWorktreeStrippedEnvLogsAndProcessGroupStop(t *testing.T) {
	t.Setenv("VRN_OPERATOR_TOKEN", "op-secret-should-not-leak")
	t.Setenv("VRN_CONNECTOR_TOKEN", "conn-secret-should-not-leak")
	t.Setenv("VRN_ALLOW_DIRECT_MAIN", "1")
	t.Setenv("VRN_HOOK_UNBOUND_MAIN", "1")

	f, _, _ := newSupervisorFixture(t)
	allowTestBinaries(f, "sh", "/bin/sh")

	childPIDFile := filepath.Join(f.cfgDir, "grandchild.pid")
	script := fmt.Sprintf("trap '' TERM\nprompt=$(cat)\nsleep 60 &\necho $! > %q\n"+
		"printf 'ENV_CHECK op=%%s conn=%%s direct=%%s unbound=%%s mode=%%s task=%%s\\n' \"${VRN_OPERATOR_TOKEN:-}\" \"${VRN_CONNECTOR_TOKEN:-}\" \"${VRN_ALLOW_DIRECT_MAIN:-}\" \"${VRN_HOOK_UNBOUND_MAIN:-}\" \"${VRN_AGENT_MODE:-}\" \"${VRN_TASK:-}\"\n"+
		"printf 'CWD_CHECK %%s\\n' \"$(pwd)\"\nprintf 'PROMPT_CHECK %%s\\n' \"$(printf '%%s' \"$prompt\" | head -n 1)\"\nwait\n", childPIDFile)
	saveShellProfile(t, f, "test-sh", "Test SH", script)
	dispatched := refreshAndApproveSingle(t, f, "P1 · supervisor e2e", []string{"pkg/a.go"}, "test-sh")
	dispatchID, taskKey := dispatched.ID, dispatched.TaskKey
	var logs coordination.CoordinatorLogsResponse
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(40 * time.Millisecond) {
		if logs = fetchDispatchLogs(t, f, dispatchID, 50); strings.Contains(logs.Lines, "PROMPT_CHECK") {
			break
		}
	}
	if !strings.Contains(logs.Lines, "ENV_CHECK op= conn= direct= unbound= mode=1 task="+taskKey) {
		t.Fatalf("expected stripped agent-only env in logs, got:\n%s", logs.Lines)
	}
	if !strings.Contains(logs.Lines, ".worktrees/coord-") {
		t.Fatalf("expected child cwd inside isolated .worktrees/coord-*, got:\n%s", logs.Lines)
	}
	if !strings.Contains(logs.Lines, "PROMPT_CHECK Task: "+taskKey) {
		t.Fatalf("expected prompt delivered via stdin, got:\n%s", logs.Lines)
	}
	if info, err := os.Stat(logs.LogPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 log file at %q: info=%v err=%v", logs.LogPath, info, err)
	}
	rawPID, err := os.ReadFile(childPIDFile)
	if err != nil {
		t.Fatalf("read grandchild pid: %v", err)
	}
	grandchildPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil || grandchildPID <= 0 {
		t.Fatalf("invalid grandchild pid %q", string(rawPID))
	}
	if stopRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/dispatches/%d/stop", dispatchID), nil); stopRec.Code != http.StatusOK {
		t.Fatalf("stop = %d %s", stopRec.Code, stopRec.Body.String())
	}
	waitForPIDGone(t, grandchildPID, 15*time.Second)
}

func TestCoordinatorSupervisorWatchdogMarksStalledAndBreakerAutoPauses(t *testing.T) {
	f, _, _ := newSupervisorFixture(t, coordination.WithSupervisorTimeouts(120*time.Millisecond, 10*time.Second), coordination.WithSupervisorBreaker(2, 2*time.Minute))
	allowTestBinaries(f, "/bin/sh")
	saveShellProfile(t, f, "silent-sh", "Silent SH", "sleep 30")
	stalledID := refreshAndApproveSingle(t, f, "P1 · stalled test", []string{"pkg/a.go"}, "silent-sh").ID

	var sawStalled bool
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(35 * time.Millisecond) {
		if f.getStatus(t).StalledCount == 1 {
			sawStalled = true
			break
		}
	}
	if !sawStalled {
		t.Fatalf("expected watchdog to mark dispatch stalled, got %+v", f.getStatus(t))
	}
	_ = f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/dispatches/%d/stop", stalledID), nil)

	// Now verify circuit breaker auto-pauses coordinator after 2 rapid failures.
	saveShellProfile(t, f, "fail-sh", "Fail SH", "echo 'boom' >&2; exit 1")
	f.createApprovedTask(t, "P1 · fail 1", []string{"pkg/b.go"})
	f.createApprovedTask(t, "P1 · fail 2", []string{"pkg/c.go"})
	_ = f.doOperator(t, http.MethodPost, "/api/coordinator/refresh", nil)

	cur := f.getStatus(t)
	var pendingIDs []int64
	for _, d := range cur.Dispatches {
		if d.Status == coordinator.DispatchPendingConfirm && strings.Contains(d.TaskTitle, "fail ") {
			pendingIDs = append(pendingIDs, d.ID)
		}
	}
	if len(pendingIDs) != 2 {
		t.Fatalf("expected 2 pending fail dispatches for breaker test, got %+v", cur.Dispatches)
	}
	if rec := f.doOperator(t, http.MethodPost, "/api/coordinator/dispatches/approve", coordination.CoordinatorApproveRequest{IDs: pendingIDs, ProfileID: "fail-sh"}); rec.Code != http.StatusOK {
		t.Fatalf("approve failing dispatches = %d %s", rec.Code, rec.Body.String())
	}

	finalStatus := waitForBreakerPause(t, f, 15*time.Second)
	if finalStatus.Mode != coordinator.ModePaused || !finalStatus.PausedByBreaker || finalStatus.PauseReason == "" {
		t.Fatalf("expected circuit breaker auto-pause after 2 rapid failures, got mode=%q paused_by_breaker=%v reason=%q",
			finalStatus.Mode, finalStatus.PausedByBreaker, finalStatus.PauseReason)
	}
}

func startLongRunningTestDispatch(t *testing.T, f *coordTestFixture, title string) (dispatchID int64, grandchildPID int) {
	t.Helper()
	allowTestBinaries(f, "sh", "/bin/sh")
	childPIDFile := filepath.Join(f.cfgDir, fmt.Sprintf("shutdown-grandchild-%d.pid", time.Now().UnixNano()))
	saveShellProfile(t, f, "shutdown-sh", "Shutdown SH", fmt.Sprintf("trap '' TERM\nsleep 60 &\necho $! > %q\necho READY\nwait\n", childPIDFile))
	dispatchID = refreshAndApproveSingle(t, f, title, []string{"pkg/a.go"}, "shutdown-sh").ID
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(30 * time.Millisecond) {
		if raw, err := os.ReadFile(childPIDFile); err == nil {
			if pid, parseErr := strconv.Atoi(strings.TrimSpace(string(raw))); parseErr == nil && pid > 0 {
				return dispatchID, pid
			}
		}
	}
	t.Fatalf("timed out waiting for grandchild pid file %s", childPIDFile)
	return 0, 0
}

func waitForPIDGone(t *testing.T, pid int, timeout time.Duration) {
	t.Helper()
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		if err := syscall.Kill(pid, 0); err == syscall.ESRCH {
			return
		}
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("grandchild pid %d survived coordinator shutdown", pid)
}

func TestCoordinatorShutdownStopsActiveProcessGroups(t *testing.T) {
	t.Run("StopCoordinator", func(t *testing.T) {
		f, sup, _ := newSupervisorFixture(t)
		dispatchID, grandchildPID := startLongRunningTestDispatch(t, f, "P1 · stop coordinator cleanup")
		if !sup.HasActiveDispatch(dispatchID) {
			t.Fatalf("expected dispatch %d active before StopCoordinator", dispatchID)
		}
		f.app.coordination().StopCoordinator()
		waitForPIDGone(t, grandchildPID, 15*time.Second)
		if sup.HasActiveDispatch(dispatchID) {
			t.Fatalf("expected dispatch %d inactive after StopCoordinator", dispatchID)
		}
	})
	t.Run("WarmupCtxCancel", func(t *testing.T) {
		f, sup, _ := newSupervisorFixture(t)
		dispatchID, grandchildPID := startLongRunningTestDispatch(t, f, "P1 · warmup cancel cleanup")
		if !sup.HasActiveDispatch(dispatchID) {
			t.Fatalf("expected dispatch %d active before warmupCtx cancel", dispatchID)
		}
		stopHybridWarmup(f.app)
		waitForPIDGone(t, grandchildPID, 15*time.Second)
		for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline) && sup.HasActiveDispatch(dispatchID); time.Sleep(25 * time.Millisecond) {
		}
		if sup.HasActiveDispatch(dispatchID) {
			t.Fatalf("expected dispatch %d inactive after warmupCtx cancel", dispatchID)
		}
	})
}

func gitBranchExists(t *testing.T, repoPath, branch string) bool {
	t.Helper()
	cmd := exec.Command("git", "-C", repoPath, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	cmd.Env = runnerGitEnv()
	return cmd.Run() == nil
}

func waitForDispatchTerminal(t *testing.T, f *coordTestFixture, dispatchID int64, timeout time.Duration) coordination.CoordinatorDispatch {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st := f.getStatus(t)
		for _, d := range st.Dispatches {
			if d.ID == dispatchID && (d.Status == coordinator.DispatchFailed || d.Status == coordinator.DispatchCompleted || d.Status == coordinator.DispatchStopped) {
				return d
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for dispatch %d to finish; status=%+v", dispatchID, f.getStatus(t))
	return coordination.CoordinatorDispatch{}
}

func TestCoordinatorSupervisorPathConflictDoesNotTripBreaker(t *testing.T) {
	f, sup, _ := newSupervisorFixture(t, coordination.WithSupervisorBreaker(2, 2*time.Minute))
	allowTestBinaries(f, "/bin/sh")
	prof := saveShellProfile(t, f, "busy-sh", "Busy Test SH", "echo ok")

	// Occupy pkg/a.go with an active work_run on task 1.
	holderTask := f.createApprovedTask(t, "P1 · active holder", []string{"pkg/a.go"})
	repo := f.app.repos[f.app.project]
	holdWT, holdBranch, holdSHA, err := coordination.CoordinatorWorktrees().Create(t.Context(), repo, "VRN-1", "R1", "hold", repo.Branch)
	if err != nil {
		t.Fatalf("create holder worktree: %v", err)
	}
	t.Cleanup(func() { cleanupRunnerWorktree(repo.Path, holdWT, holdBranch) })

	if _, err := sup.StartWorkRun(t.Context(), dbgen.New(f.app.db), coordination.CoordinatorDispatch{PartKey: "R1", PlanVersion: 1}, holderTask, "hold-vrn-1-r1", holdWT, holdBranch, holdSHA); err != nil {
		t.Fatalf("start holder work_run: %v", err)
	}

	conflictTask := f.createApprovedTask(t, "P1 · conflicting task", []string{"pkg/a.go"})
	for attempt := 1; attempt <= 3; attempt++ {
		err := sup.StartDispatch(t.Context(), coordination.CoordinatorDispatch{
			ID: int64(100 + attempt), TaskID: conflictTask, TaskKey: "VRN-2", TaskTitle: "P1 · conflicting task",
			PartKey: "R1", PlanVersion: 1, Repo: f.app.project, ProfileID: "busy-sh",
			Holder: fmt.Sprintf("busy-vrn-2-r1-%d", attempt), Paths: []string{"pkg/a.go"},
		}, prof)
		if err == nil {
			t.Fatalf("attempt %d: expected path conflict error, got nil", attempt)
		}
		if !coord.IsStartWorkRunPathConflict(err) {
			t.Fatalf("attempt %d: expected path conflict classification for %q", attempt, err.Error())
		}
	}
	if sup.IsBreakerOpen() {
		t.Fatalf("expected circuit breaker to stay closed after 3 path conflicts")
	}
	if st := f.getStatus(t); st.PausedByBreaker || st.Mode == coordinator.ModePaused {
		t.Fatalf("expected coordinator not paused by breaker on path conflicts, got %+v", st)
	}
	entries, err := os.ReadDir(filepath.Join(repo.Path, ".worktrees"))
	if err != nil {
		t.Fatalf("readdir .worktrees: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(holdWT) {
		t.Fatalf("expected only holder worktree to remain after conflicted starts, got %v", entries)
	}
	for _, nonConflict := range []error{
		errors.New("connection refused"),
		errors.New("Git не подтвердил рабочую ветку и каталог проекта"),
		errors.New("Нет полномочий на запуск этой задачи"),
	} {
		if coord.IsStartWorkRunPathConflict(nonConflict) {
			t.Fatalf("unexpectedly classified %q as path conflict", nonConflict)
		}
	}
}

func TestCoordinatorSupervisorFastFailureCleansEmptyWorktreeAndTripsBreaker(t *testing.T) {
	f, sup, _ := newSupervisorFixture(t, coordination.WithSupervisorBreaker(2, 2*time.Minute))
	allowTestBinaries(f, "/bin/sh")
	saveShellProfile(t, f, "fast-fail-sh", "Fast Fail SH", "echo 'crash on boot' >&2; exit 2")

	f.createApprovedTask(t, "P1 · fast fail 1", []string{"pkg/b.go"})
	f.createApprovedTask(t, "P1 · fast fail 2", []string{"pkg/c.go"})
	if rec := f.doOperator(t, http.MethodPost, "/api/coordinator/refresh", nil); rec.Code != http.StatusOK {
		t.Fatalf("refresh = %d %s", rec.Code, rec.Body.String())
	}
	cur := f.getStatus(t)
	if len(cur.Dispatches) != 2 {
		t.Fatalf("expected 2 pending dispatches, got %+v", cur.Dispatches)
	}
	ids := []int64{cur.Dispatches[0].ID, cur.Dispatches[1].ID}
	if rec := f.doOperator(t, http.MethodPost, "/api/coordinator/dispatches/approve", coordination.CoordinatorApproveRequest{IDs: ids, ProfileID: "fast-fail-sh"}); rec.Code != http.StatusOK {
		t.Fatalf("approve = %d %s", rec.Code, rec.Body.String())
	}

	repoPath := f.app.repos[f.app.project].Path
	for _, id := range ids {
		d := waitForDispatchTerminal(t, f, id, 15*time.Second)
		if d.Status != coordinator.DispatchFailed {
			t.Fatalf("dispatch %d: expected failed, got %+v", id, d)
		}
		if d.WorktreePath == "" || !strings.HasPrefix(d.Branch, "coord/") {
			t.Fatalf("dispatch %d: expected recorded coord worktree/branch, got wt=%q branch=%q", id, d.WorktreePath, d.Branch)
		}
		if _, err := os.Stat(d.WorktreePath); !os.IsNotExist(err) {
			t.Fatalf("dispatch %d: expected empty coord worktree %q removed, stat err=%v", id, d.WorktreePath, err)
		}
		if gitBranchExists(t, repoPath, d.Branch) {
			t.Fatalf("dispatch %d: expected empty coord branch %q removed", id, d.Branch)
		}
	}

	finalStatus := waitForBreakerPause(t, f, 15*time.Second)
	if !sup.IsBreakerOpen() || !finalStatus.PausedByBreaker || finalStatus.Mode != coordinator.ModePaused {
		t.Fatalf("expected breaker to trip after 2 fast failures, got open=%v mode=%q paused_by_breaker=%v",
			sup.IsBreakerOpen(), finalStatus.Mode, finalStatus.PausedByBreaker)
	}
}

func TestCoordinatorSupervisorFastFailurePreservesDirtyCommittedAndSlowWorktrees(t *testing.T) {
	cases := []struct {
		name, script string
		opts         []CoordinatorSupervisorOption
	}{
		{"DirtyWorktree", "mkdir -p pkg && echo '// uncommitted wip' > pkg/a.go; exit 1", nil},
		{"CommittedWorktree", "mkdir -p pkg && git config user.name test && git config user.email test@example.com && echo '// commit' > pkg/a.go && git add pkg/a.go && git commit -m wip >/dev/null && exit 1", nil},
		{"SlowFailure", "sleep 0.12; exit 1", []CoordinatorSupervisorOption{coordination.WithSupervisorFastFailWindow(50 * time.Millisecond)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, _, _ := newSupervisorFixture(t, tc.opts...)
			allowTestBinaries(f, "/bin/sh")
			saveShellProfile(t, f, "preserve-sh", "Preserve SH", tc.script)
			id := refreshAndApproveSingle(t, f, "P1 · "+tc.name, []string{"pkg/a.go"}, "preserve-sh").ID
			d := waitForDispatchTerminal(t, f, id, 15*time.Second)
			if d.Status != coordinator.DispatchFailed {
				t.Fatalf("expected failed dispatch, got %+v", d)
			}
			if _, err := os.Stat(d.WorktreePath); err != nil {
				t.Fatalf("expected worktree %q preserved, stat err=%v", d.WorktreePath, err)
			}
			if !gitBranchExists(t, f.app.repos[f.app.project].Path, d.Branch) {
				t.Fatalf("expected branch %q preserved", d.Branch)
			}
		})
	}
}

func TestCoordinatorSupervisorSessionCaptureShutdownAndResume(t *testing.T) {
	f, sup, _ := newSupervisorFixture(t)
	fakeAgy := filepath.Join(t.TempDir(), "agy")
	script := `#!/bin/sh
case "$*" in
  *"--conversation conv-agy-e2e-1"*)
    wip=$(cat pkg/a.go)
    printf 'RESUMED_OK cwd=%s wip=%s args=%s\n' "$(pwd)" "$wip" "$*"
    exit 0
    ;;
esac
mkdir -p pkg
printf '// wip-from-run-1' > pkg/a.go
printf '{"type":"step_update","conversation_id":"conv-agy-e2e-1","status":"editing"}\n'
sleep 30
`
	if err := os.WriteFile(fakeAgy, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake agy: %v", err)
	}
	allowTestBinaries(f, fakeAgy)
	saveTestRunnerProfile(t, f, "agy", coordinator.RunnerProfile{
		Label: "Fake Agy", Binary: fakeAgy,
		Args:       []string{"--dangerously-skip-permissions", "--output-format", "stream-json", "-p={{prompt}}"},
		Parser:     coordinator.ParserClaudeJSONL,
		PromptMode: coordinator.PromptModeArg,
	})

	origID := refreshAndApproveSingle(t, f, "P1 · resume session e2e", []string{"pkg/a.go"}, "agy").ID
	var captured coordination.CoordinatorDispatch
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if d, ok := findDispatchByID(f.getStatus(t), origID); ok && d.ProviderSessionID == "conv-agy-e2e-1" {
			captured = d
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if captured.ProviderSessionID != "conv-agy-e2e-1" {
		t.Fatalf("expected provider_session_id captured, got %+v", f.getStatus(t).Dispatches)
	}

	sup.Shutdown(context.Background())
	stopped, ok := findDispatchByID(f.getStatus(t), origID)
	if !ok || stopped.Status != coordinator.DispatchStopped || !stopped.InterruptedByRestart {
		t.Fatalf("expected Shutdown to mark stopped + interrupted_by_restart=true, got %+v", stopped)
	}
	if raw, err := os.ReadFile(filepath.Join(stopped.WorktreePath, "pkg/a.go")); err != nil || string(raw) != "// wip-from-run-1" {
		t.Fatalf("expected preserved worktree WIP after Shutdown, got raw=%q err=%v", string(raw), err)
	}
	agReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("http://%s/api/coordinator/dispatches/%d/resume", f.host, origID), nil)
	agReq.Host = f.host
	agReq.Header.Set("X-VRN-Actor", "agent")
	agRec := httptest.NewRecorder()
	f.handler.ServeHTTP(agRec, agReq)
	if agRec.Code != http.StatusForbidden {
		t.Fatalf("expected agent resume forbidden 403, got %d %s", agRec.Code, agRec.Body.String())
	}
	resRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/dispatches/%d/resume", origID), coordination.CoordinatorResumeRequest{Prompt: "finish"})
	if resRec.Code != http.StatusOK {
		t.Fatalf("POST resume = %d %s", resRec.Code, resRec.Body.String())
	}
	var resumed coordination.CoordinatorDispatch
	if err := json.Unmarshal(resRec.Body.Bytes(), &resumed); err != nil {
		t.Fatalf("decode resumed dispatch: %v", err)
	}
	if resumed.WorktreePath != stopped.WorktreePath || resumed.Branch != stopped.Branch || resumed.ProviderSessionID != "conv-agy-e2e-1" {
		t.Fatalf("expected resume in same worktree/branch/session, got resumed=%+v stopped=%+v", resumed, stopped)
	}
	if done := waitForDispatchTerminal(t, f, resumed.ID, 15*time.Second); done.Status != coordinator.DispatchCompleted {
		t.Fatalf("expected resumed dispatch completed, got %+v", done)
	}
	logs := fetchDispatchLogs(t, f, resumed.ID, 50)
	for _, want := range []string{"RESUMED_OK", "wip=// wip-from-run-1", "--conversation conv-agy-e2e-1", stopped.WorktreePath} {
		if !strings.Contains(logs.Lines, want) {
			t.Fatalf("resumed logs missing %q:\n%s", want, logs.Lines)
		}
	}
}

func TestCoordinatorSupervisorResumeFallbackWithoutSessionID(t *testing.T) {
	f, _, _ := newSupervisorFixture(t)
	allowTestBinaries(f, "/bin/sh")
	saveShellProfile(t, f, "fallback-sh", "Fail Once SH", "mkdir -p pkg && printf '// wip-no-session' > pkg/a.go && exit 1")
	origID := refreshAndApproveSingle(t, f, "P1 · resume fallback e2e", []string{"pkg/a.go"}, "fallback-sh").ID
	failed := waitForDispatchTerminal(t, f, origID, 15*time.Second)
	if failed.Status != coordinator.DispatchFailed || failed.ProviderSessionID != "" {
		t.Fatalf("expected failed dispatch with empty session_id, got %+v", failed)
	}

	saveShellProfile(t, f, "fallback-sh", "Complete Fallback SH", `prompt=$(cat); printf 'FALLBACK_OK cwd=%s wip=%s\n%s\n' "$(pwd)" "$(cat pkg/a.go)" "$prompt"`)
	resRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/dispatches/%d/resume", origID), coordination.CoordinatorResumeRequest{Prompt: "continue without session id"})
	if resRec.Code != http.StatusOK {
		t.Fatalf("POST fallback resume = %d %s", resRec.Code, resRec.Body.String())
	}
	var resumed coordination.CoordinatorDispatch
	_ = json.Unmarshal(resRec.Body.Bytes(), &resumed)
	done := waitForDispatchTerminal(t, f, resumed.ID, 15*time.Second)
	if done.Status != coordinator.DispatchCompleted || done.WorktreePath != failed.WorktreePath || done.Branch != failed.Branch {
		t.Fatalf("expected fallback resume completed in same worktree, got done=%+v failed=%+v", done, failed)
	}
	logs := fetchDispatchLogs(t, f, resumed.ID, 80)
	for _, want := range []string{"FALLBACK_OK", "wip=// wip-no-session", "Allowed paths", "Resume notice:", "continue without session id"} {
		if !strings.Contains(logs.Lines, want) {
			t.Fatalf("fallback resume logs missing %q:\n%s", want, logs.Lines)
		}
	}
	if badRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/dispatches/%d/resume", done.ID), nil); badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 resuming completed dispatch, got %d %s", badRec.Code, badRec.Body.String())
	}
}

func TestCoordinatorSupervisorExitZeroWithoutSubmitRetryCapAndNodeModulesCoW(t *testing.T) {
	f, _, _ := newSupervisorFixture(t, coordination.WithSupervisorBreaker(5, 2*time.Minute))
	allowTestBinaries(f, "/bin/sh")
	saveShellProfile(t, f, "exit0-sh", "Exit 0 SH", "echo 'done without submit'; exit 0")
	repoPath := f.app.repos[f.app.project].Path
	for _, rel := range []string{"web/package.json", "web/node_modules/pkg/index.js"} {
		full := filepath.Join(repoPath, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"add", "web/package.json"}, {"commit", "-m", "add web"}} {
		cmd := exec.Command("git", append([]string{"-C", repoPath, "-c", "user.name=T", "-c", "user.email=t@e.invalid"}, args...)...)
		cmd.Env = runnerGitEnv()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	d1 := refreshAndApproveSingle(t, f, "P1 · exit0 cap", []string{"web/package.json"}, "exit0-sh")
	res1 := waitForDispatchTerminal(t, f, d1.ID, 15*time.Second)
	if res1.Status != coordinator.DispatchFailed || !strings.Contains(res1.ErrorMessage, "exited_without_submit") {
		t.Fatalf("attempt 1: expected failed exited_without_submit, got %+v", res1)
	}
	if _, err := os.Stat(filepath.Join(res1.WorktreePath, "web", "node_modules", "pkg", "index.js")); err != nil {
		t.Fatalf("expected web/node_modules provisioned via CoW/symlink in %s: %v", res1.WorktreePath, err)
	}
	if rec := f.doOperator(t, http.MethodPost, "/api/coordinator/refresh", nil); rec.Code != http.StatusOK {
		t.Fatalf("refresh 2 = %d %s", rec.Code, rec.Body.String())
	}
	var d2 coordination.CoordinatorDispatch
	for _, d := range f.getStatus(t).Dispatches {
		if d.Status == coordinator.DispatchPendingConfirm {
			d2 = d
		}
	}
	if d2.ID == 0 {
		t.Fatalf("expected 2nd pending dispatch before retry cap, got %+v", f.getStatus(t).Dispatches)
	}
	if rec := f.doOperator(t, http.MethodPost, "/api/coordinator/dispatches/approve", coordination.CoordinatorApproveRequest{IDs: []int64{d2.ID}, ProfileID: "exit0-sh"}); rec.Code != http.StatusOK {
		t.Fatalf("approve 2 = %d %s", rec.Code, rec.Body.String())
	}
	if res2 := waitForDispatchTerminal(t, f, d2.ID, 15*time.Second); res2.Status != coordinator.DispatchFailed {
		t.Fatalf("attempt 2: expected failed, got %+v", res2)
	}
	if rec := f.doOperator(t, http.MethodPost, "/api/coordinator/refresh", nil); rec.Code != http.StatusOK {
		t.Fatalf("refresh 3 = %d %s", rec.Code, rec.Body.String())
	}
	for _, d := range f.getStatus(t).Dispatches {
		if d.Status == coordinator.DispatchPendingConfirm || d.Status == coordinator.DispatchRunning {
			t.Fatalf("retry cap 2 violated: unexpected active/pending dispatch %+v", d)
		}
	}
}
