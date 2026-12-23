package coordination_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/transaction"
)

func TestCoordinatorSupervisorPlanDispatch(t *testing.T) {
	tests := []struct {
		name, status, errorPrefix string
		outcome                   Command
		armed                     bool
		exitCode                  int
	}{
		{
			name: "plan proposed", status: coordinator.DispatchCompleted, armed: true,
			outcome: Command{Action: "plan", Rows: []Criteria{{Text: "Implement change", Paths: []string{"pkg/a.go"}}}},
		},
		{
			name: "question opened", status: coordinator.DispatchCompleted,
			outcome: Command{Action: "ask", Title: "Choose output", Body: "Which output format is required?", Options: []string{"CSV", "JSON"}},
		},
		{
			name: "no outcome", status: coordinator.DispatchFailed, errorPrefix: "exited_without_plan:",
		},
		{
			name: "process failed", status: coordinator.DispatchFailed, exitCode: 7,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testCoordinatorPlanDispatch(t, tt.outcome, tt.armed, tt.exitCode, tt.status, tt.errorPrefix)
		})
	}
}

func testCoordinatorPlanDispatch(t *testing.T, outcome Command, armed bool, exitCode int, status, errorPrefix string) {
	t.Helper()
	f, _, _ := newSupervisorFixture(t)
	allowTestBinaries(f, "/bin/sh")
	repoDir := f.app.repos[f.app.project].Path
	before := planGitWorktrees(t, repoDir)
	release := filepath.Join(t.TempDir(), "release")
	saveShellProfile(t, f, "plan-sh", "Planning runner", fmt.Sprintf(
		"cat\nprintf 'CWD=%%s PART=%%s RUN=%%s\\n' \"$(pwd -P)\" \"$VRN_PART\" \"$VRN_RUN\"\n"+
			"while [ ! -f %q ]; do sleep 0.02; done\nexit %d\n", release, exitCode))

	const title = "Task to plan"
	var task transaction.Result
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{
		Action: "create", Title: title, Body: "Task description", Repo: f.app.project, Rev: f.currentRev(t),
	}, &task)
	d := startTestPlanDispatch(t, f, task.Task, armed)
	logs := waitForPlanPrompt(t, f, d.ID)
	cwd, err := filepath.EvalSymlinks(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Plan task " + d.TaskKey, "strictly read-only", "Task title: " + title, "vrn agent plan " + d.TaskKey,
		"CWD=" + cwd + " PART=PLAN RUN=0",
	} {
		if !strings.Contains(logs, want) {
			t.Fatalf("planning worker logs missing %q:\n%s", want, logs)
		}
	}
	running, ok := findDispatchByID(f.getStatus(t), d.ID)
	if !ok || running.Status != coordinator.DispatchRunning || running.WorkRunID != 0 || running.WorktreePath != "" || running.Branch != "" {
		t.Fatalf("unexpected running planning dispatch: %+v", running)
	}

	if outcome.Action != "" {
		outcome.Task, outcome.Rev = task.Task, f.currentRev(t)
		postPlanningOutcome(t, f, outcome)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	done := waitForDispatchTerminal(t, f, d.ID, 10*time.Second)
	if done.Status != status || done.ExitCode == nil || *done.ExitCode != exitCode {
		t.Fatalf("expected status %q and exit %d, got %+v", status, exitCode, done)
	}
	if errorPrefix != "" && !strings.HasPrefix(done.ErrorMessage, errorPrefix) {
		t.Fatalf("expected dispatch error starting with %q, got %q", errorPrefix, done.ErrorMessage)
	}
	if status == coordinator.DispatchCompleted && done.ErrorMessage != "" {
		t.Fatalf("completed planning dispatch has error %q", done.ErrorMessage)
	}
	if after := planGitWorktrees(t, repoDir); after != before {
		t.Fatalf("planning changed registered worktrees or branches\nbefore:\n%s\nafter:\n%s", before, after)
	}
	var runs int
	if err := f.app.db.QueryRow(t.Context(), "SELECT count(*) FROM work_run WHERE task_id = $1", task.Task).Scan(&runs); err != nil || runs != 0 {
		t.Fatalf("expected no work runs for planning, got %d: %v", runs, err)
	}
	if outcome.Action != "" {
		f.mustOperatorJSON(t, http.MethodPost, "/api/coordinator/refresh", nil, nil)
		for _, other := range f.getStatus(t).Dispatches {
			if other.TaskID == task.Task && coordinator.IsPlanDispatch(other.PartKey) && other.ID != d.ID {
				t.Fatalf("planning was queued again after %s: %+v", outcome.Action, other)
			}
		}
	}
}

func postPlanningOutcome(t *testing.T, f *coordTestFixture, outcome Command) {
	t.Helper()
	body, err := json.Marshal(outcome)
	if err != nil {
		t.Fatal(err)
	}
	origin := "http://" + f.host
	req := httptest.NewRequest(http.MethodPost, origin+"/api/action", bytes.NewReader(body))
	req.Header.Set("Origin", origin)
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("X-VRN-Actor", "agent")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("planning agent %s = %d %s", outcome.Action, rec.Code, rec.Body.String())
	}
}

func startTestPlanDispatch(t *testing.T, f *coordTestFixture, taskID string, armed bool) coordination.CoordinatorDispatch {
	t.Helper()
	f.mustOperatorJSON(t, http.MethodPost, "/api/coordinator/refresh", nil, nil)
	d := findTestPlanDispatch(t, f, taskID)
	if d.Status != coordinator.DispatchPendingConfirm || d.PlanVersion != 0 {
		t.Fatalf("unexpected pending planning dispatch: %+v", d)
	}
	f.mustOperatorJSON(t, http.MethodPost, "/api/coordinator/refresh", nil, nil)
	if again := findTestPlanDispatch(t, f, taskID); again.ID != d.ID {
		t.Fatalf("refresh replaced planning dispatch %d with %d", d.ID, again.ID)
	}
	if armed {
		profile := "plan-sh"
		f.mustOperatorJSON(t, http.MethodPost, "/api/coordinator/mode", coordination.CoordinatorModeRequest{
			Mode: coordinator.ModeArmed, DefaultProfile: &profile,
		}, nil)
	} else {
		f.mustOperatorJSON(t, http.MethodPost, "/api/coordinator/dispatches/approve", coordination.CoordinatorApproveRequest{
			IDs: []int64{d.ID}, ProfileID: "plan-sh",
		}, nil)
	}
	return d
}

func findTestPlanDispatch(t *testing.T, f *coordTestFixture, taskID string) coordination.CoordinatorDispatch {
	t.Helper()
	for _, d := range f.getStatus(t).Dispatches {
		if d.TaskID == taskID && coordinator.IsPlanDispatch(d.PartKey) {
			return d
		}
	}
	t.Fatalf("no planning dispatch for %s", taskID)
	return coordination.CoordinatorDispatch{}
}

func waitForPlanPrompt(t *testing.T, f *coordTestFixture, id int64) string {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		logs := fetchDispatchLogs(t, f, id, 100).Lines
		if strings.Contains(logs, "CWD=") {
			return logs
		}
	}
	t.Fatalf("planning worker did not report its working directory: %+v", f.getStatus(t).Dispatches)
	return ""
}

func planGitWorktrees(t *testing.T, repoDir string) string {
	t.Helper()
	var state strings.Builder
	for _, args := range [][]string{{"worktree", "list", "--porcelain"}, {"for-each-ref", "--format=%(refname)", "refs/heads"}} {
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", repoDir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		state.Write(out)
	}
	return state.String()
}
