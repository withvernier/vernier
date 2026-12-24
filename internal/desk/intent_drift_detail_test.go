package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
)

const intentDriftTestPath = "worker/runner.go"
const intentDriftTestHistoryTasks = 4

type intentDriftTestDetail struct {
	ID         string
	Title      string
	State      string
	Plan       int
	Parts      []struct{ Key, State string }
	Advisories json.RawMessage `json:"intent_drift_advisories"`
}

func TestTaskDetailIntentDriftAdvisories(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.project
	taskID := f.post(t, Command{Action: "create", Repo: repo, Title: "Wave preview candidate"}, http.StatusOK)
	rows := []Criteria{
		{Text: "Update runner", Paths: []string{intentDriftTestPath}},
		{Text: "Wire runner", Paths: []string{intentDriftTestPath}},
	}
	plan := presentIntentDriftTestPlan(t, f, taskID, rows)
	f.post(t, Command{Action: "approve", ID: plan}, http.StatusOK)
	desktest.MustExec(t, t.Context(), f.app.db, `
		INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
		VALUES ($1, 1, 'R1', 'user', 'user', 'stale-result', jsonb_build_object($2::text, repeat('a', 40)))`, taskID, repo)
	rows[0].Text = "Update runner with revised requirements"
	f.read(t)
	plan = presentIntentDriftTestPlan(t, f, taskID, rows)
	f.post(t, Command{Action: "approve", ID: plan}, http.StatusOK)

	assertNoTaskIntentDrift(t, readIntentDriftTestDetail(t, f, taskID, false), 2, "results_due")
	seedIntentDriftTestHistory(t, f)

	taskRef := taskID
	for _, task := range f.Tasks {
		if task.ID == taskID {
			taskRef = fmt.Sprintf("VRN-%d", task.Number)
		}
	}
	detail := readIntentDriftTestDetail(t, f, taskRef, false)
	if detail.ID != taskID || detail.Plan != 2 || detail.Title != "Wave preview candidate" ||
		len(detail.Parts) != 2 || detail.Parts[0].State != "stale" || detail.Parts[1].State != "missing" {
		t.Fatalf("unexpected current task detail: %+v", detail)
	}
	assertTaskIntentDriftAdvisories(t, detail, taskID)
	assertNoTaskIntentDrift(t, readIntentDriftTestDetail(t, f, taskRef, true), 2, "results_due")
	assertRestrictedTaskIntentDrift(t, f, taskID)

	t.Run("history unavailable", func(t *testing.T) {
		lock, err := f.app.db.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = lock.Rollback(context.Background()) }()
		if _, err := lock.Exec(t.Context(), `LOCK TABLE run_telemetry IN ACCESS EXCLUSIVE MODE`); err != nil {
			t.Fatal(err)
		}
		assertNoTaskIntentDrift(t, readIntentDriftTestDetail(t, f, taskID, false), 2, "results_due")
	})

	plan = presentIntentDriftTestPlan(t, f, taskID, rows)
	assertNoTaskIntentDrift(t, readIntentDriftTestDetail(t, f, taskID, false), 3, "plan_review")
	f.post(t, Command{Action: "approve", ID: plan}, http.StatusOK)
	f.post(t, Command{Action: "close_task", Task: taskID, Reason: "Cancelled test task"}, http.StatusOK)
	assertNoTaskIntentDrift(t, readIntentDriftTestDetail(t, f, taskID, false), 3, "cancelled")
}

func presentIntentDriftTestPlan(t *testing.T, f *projectFixture, taskID string, rows []Criteria) int64 {
	t.Helper()
	result := acceptedAction(t, postFeature(f.handler, Command{Rev: f.Rev, Action: "plan", Task: taskID, Rows: rows}))
	f.read(t)
	return result.Request
}

func seedIntentDriftTestHistory(t *testing.T, f *projectFixture) {
	t.Helper()
	for i := 1; i <= intentDriftTestHistoryTasks; i++ {
		taskID := f.post(t, Command{Action: "create", Repo: f.app.project, Title: fmt.Sprintf("Historical runner task %d", i)}, http.StatusOK)
		plan := presentIntentDriftTestPlan(t, f, taskID, []Criteria{{Text: "Update runner", Paths: []string{intentDriftTestPath}}})
		f.post(t, Command{Action: "return", ID: plan, Body: "Include the companion path"}, http.StatusOK)
		plan = presentIntentDriftTestPlan(t, f, taskID, []Criteria{{Text: "Update runner and its companion", Paths: []string{intentDriftTestPath, "worker/config.go"}}})
		f.post(t, Command{Action: "approve", ID: plan}, http.StatusOK)
	}
}

func readIntentDriftTestDetail(t *testing.T, f *projectFixture, ref string, agent bool) intentDriftTestDetail {
	t.Helper()
	rec := getDeskJSON(t, f.handler, "/api/tasks/"+ref, agent)
	var detail struct{ Task intentDriftTestDetail }
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &detail) != nil || detail.Task.ID == "" {
		t.Fatalf("GET task detail: HTTP %d: %s", rec.Code, rec.Body.String())
	}
	return detail.Task
}

func assertTaskIntentDriftAdvisories(t *testing.T, detail intentDriftTestDetail, taskID string) {
	t.Helper()
	var advisories []taskIntentDriftAdvisory
	if err := json.Unmarshal(detail.Advisories, &advisories); err != nil {
		t.Fatalf("decode advisories: %v", err)
	}
	wantCodes := map[string]bool{
		planning.IntentDriftCompanionPathCode: true,
		planning.IntentDriftCheckGapCode:      true,
		planning.IntentDriftRiskCode:          true,
	}
	for _, advisory := range advisories {
		if advisory.TaskID != taskID || advisory.PlanRev != 2 || advisory.Part != "R2" ||
			advisory.SampleTasks != intentDriftTestHistoryTasks || advisory.Message == "" || !wantCodes[advisory.Code] {
			t.Fatalf("unexpected advisory: %+v", advisory)
		}
		delete(wantCodes, advisory.Code)
	}
	if len(wantCodes) != 0 {
		t.Fatalf("missing advisory codes: %v", wantCodes)
	}
}

func assertRestrictedTaskIntentDrift(t *testing.T, f *projectFixture, taskID string) {
	t.Helper()
	for _, role := range []string{deskkit.ProjectRoleMember, deskkit.ProjectRoleViewer} {
		ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator, ProjectRole: role})
		_, raw, err := (mailAdapter{app: f.app}).ReadTaskDetail(ctx, taskID, 0)
		if err != nil {
			t.Fatal(err)
		}
		var detail intentDriftTestDetail
		if err := json.Unmarshal(raw, &detail); err != nil {
			t.Fatal(err)
		}
		assertNoTaskIntentDrift(t, detail, 2, "results_due")
	}
}

func assertNoTaskIntentDrift(t *testing.T, detail intentDriftTestDetail, plan int, state string) {
	t.Helper()
	if detail.Title != "Wave preview candidate" || detail.Plan != plan || detail.State != state || len(detail.Advisories) != 0 {
		t.Fatalf("expected plan %d and state %q without advisories, got %+v", plan, state, detail)
	}
}
