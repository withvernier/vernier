package transaction_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/transaction"
	"vernier/internal/openspec"
)

func setupIntentPreflightProject(t *testing.T, mode string) (*projectFixture, string) {
	t.Helper()
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]

	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(repo.Path, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	f.git("switch", "main")
	write("openspec/architecture.yaml", `system:
  id: demo
  name: Demo
people:
  - id: dev
    name: Dev
external:
  - id: git
    name: Git
containers:
  - id: srv
    name: Server
components:
  - id: desk-transaction
    name: Desk Transaction
    container: srv
    code: [internal/desk/transaction]
    capabilities: [core]
relations:
  - from: dev
    to: desk-transaction
    label: uses
traces:
  - component: desk-transaction
    file: internal/desk/transaction/plan_preflight.go
    symbol: RunDeskPlanPreflight
    test: internal/desk/transaction/openspec_test.go#TestOpenSpecSubmission
`)
	write(".vernier/policy.yaml", fmt.Sprintf(`version: 1
plan_preflight: %s
plan_coupling:
  - name: api-policy
    when:
      - "internal/desk/transaction/api_*.go"
    suggest:
      - "internal/desk/transaction/router.go"
`, mode))
	write("internal/desk/transaction/plan_preflight.go", "package transaction\n")
	write("internal/desk/transaction/work_plan.go", "package transaction\n")
	write("internal/desk/transaction/api_handler.go", "package transaction\n")
	write("internal/desk/transaction/router.go", "package transaction\n")
	write("internal/desk/transaction/openspec_test.go", "package transaction_test\n")
	f.git("add", ".")
	f.git("commit", "-m", "test: intent preflight fixture")
	f.git("switch", "feat/one")
	f.git("merge", "--ff-only", "main")
	return f, repo.Key
}

func seedIntentPreflightHistory(t *testing.T, f *projectFixture, repoKey string, count int) {
	t.Helper()
	ctx := t.Context()
	pool := f.app.db

	for i := 1; i <= count; i++ {
		var taskID string
		if err := pool.QueryRow(ctx, `INSERT INTO task (id, kind, title, owner_id)
		        VALUES (gen_random_uuid(), 'work', $1, 'user') RETURNING id::text`,
			fmt.Sprintf("Historical task %d", i)).Scan(&taskID); err != nil {
			t.Fatal(err)
		}
		var num int64
		if err := pool.QueryRow(ctx, `INSERT INTO item (task_id, repo, branch) VALUES ($1, $2, 'main') RETURNING number`,
			taskID, repoKey).Scan(&num); err != nil {
			t.Fatal(err)
		}
		taskKey := fmt.Sprintf("VRN-%d", num)

		insertPlan := func(rev int, verdict string, paths []string, checks []string) {
			t.Helper()
			ref := fmt.Sprintf("sha256:hist-%d-%d", i, rev)
			desktest.MustExec(t, ctx, pool, `INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, $2, $3)`,
				taskID, rev, ref)
			desktest.MustExec(t, ctx, pool, `INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1, 'R1', $2, 'Historical work')`,
				taskID, rev)
			desktest.MustExec(t, ctx, pool, `INSERT INTO plan_part (task_id, plan_rev, part, target_branches, required_checks)
			        VALUES ($1, $2, 'R1', jsonb_build_object($3::text, 'main'), $4::text[])`,
				taskID, rev, repoKey, checks)
			desktest.MustExec(t, ctx, pool, `INSERT INTO part_criterion (task_id, plan_rev, part, code, revision) VALUES ($1, $2, 'R1', 'R1', $2)`,
				taskID, rev)
			var reqID int64
			if err := pool.QueryRow(ctx, `INSERT INTO review_request (task_id, plan_rev, reviewer, requested_by, artifact_ref)
			        VALUES ($1, $2, 'user', 'user', $3) RETURNING id`,
				taskID, rev, ref).Scan(&reqID); err != nil {
				t.Fatal(err)
			}
			body, err := json.Marshal([]struct {
				Text  string
				Paths []string
			}{{Text: "Historical work", Paths: paths}})
			if err != nil {
				t.Fatal(err)
			}
			desktest.MustExec(t, ctx, pool, `INSERT INTO submission (request_id, body) VALUES ($1, $2)`, reqID, string(body))
			desktest.MustExec(t, ctx, pool, `INSERT INTO decision (request_id, actor_id, verdict, reason) VALUES ($1, 'user', $2, 'hist')`,
				reqID, verdict)
		}

		// Revision 1 omitted work_plan.go and had no checks; result was returned before revision 2 added work_plan.go.
		insertPlan(1, "approve", []string{"internal/desk/transaction/plan_preflight.go"}, []string{})

		var resReq int64
		if err := pool.QueryRow(ctx, `INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
		        VALUES ($1, 1, 'R1', 'user', 'user', $2, jsonb_build_object($3::text, repeat('b', 40))) RETURNING id`,
			taskID, fmt.Sprintf("sha256:res-%d", i), repoKey).Scan(&resReq); err != nil {
			t.Fatal(err)
		}
		desktest.MustExec(t, ctx, pool, `INSERT INTO submission (request_id, body) VALUES ($1, 'returned work')`, resReq)
		desktest.MustExec(t, ctx, pool, `INSERT INTO decision (request_id, actor_id, verdict, reason) VALUES ($1, 'user', 'return', 'rework')`, resReq)

		insertPlan(2, "approve", []string{"internal/desk/transaction/plan_preflight.go", "internal/desk/transaction/work_plan.go"}, []string{"unit"})

		var runID int64
		if err := pool.QueryRow(ctx, `INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, ended_at, outcome, session_mode)
		        VALUES ($1, 1, 'R1', '/tmp/work', 'feat/hist', repeat('b', 40), now(), 'stopped', 'standard') RETURNING id`,
			taskID).Scan(&runID); err != nil {
			t.Fatal(err)
		}
		desktest.MustExec(t, ctx, pool, `INSERT INTO run_check_outcome (
		            run_id, task_id, plan_rev, part, check_key, source, code_sha, passed, evidence_ref, command, output_excerpt
		        ) VALUES ($1, $2, 1, 'R1', 'unit', 'evaluate', repeat('b', 40), false, 'ref', 'go test', 'fail')`,
			runID, taskID)

		var eventID int64
		if err := pool.QueryRow(ctx, `INSERT INTO harness_event (project_key, task_key, part_key, run_id, kind, target)
		        VALUES ($1, $2, 'R1', $3, 'path_conflict', 'work_plan.go') RETURNING id`,
			repoKey, taskKey, runID).Scan(&eventID); err != nil {
			t.Fatal(err)
		}
		desktest.MustExec(t, ctx, pool, `INSERT INTO agent_friction_report (
		            project_key, task_key, part_key, run_id, category, summary, command_hint,
		            corroboration_status, corroboration_note, corroborating_event_ids
		        ) VALUES ($1, $2, 'R1', $3, 'path_conflict', 'missing companion path', 'plan', 'corroborated', 'matched', to_jsonb($4::bigint[]))`,
			repoKey, taskKey, runID, []int64{eventID})
	}
}

func postActionExpect(t *testing.T, f *projectFixture, cmd Command, wantStatus int) (transaction.Result, string) {
	t.Helper()
	f.read(t)
	cmd.Rev = f.Rev
	rec := postFeature(f.handler, cmd)
	if rec.Code != wantStatus {
		t.Fatalf("%s status = %d, want %d: %s", cmd.Action, rec.Code, wantStatus, rec.Body.String())
	}
	if wantStatus == http.StatusOK {
		res := acceptedAction(t, rec)
		f.read(t)
		return res, rec.Body.String()
	}
	return transaction.Result{}, rec.Body.String()
}

func warningCodes(warnings []openspec.PlanPreflightWarning) []string {
	codes := make([]string, len(warnings))
	for i, w := range warnings {
		codes[i] = w.Code
	}
	return codes
}

func TestIntentPreflightBlockModePlanProposalAndHardBlockers(t *testing.T) {
	f, repoKey := setupIntentPreflightProject(t, "block")
	seedIntentPreflightHistory(t, f, repoKey, 4)

	candidateRows := []Criteria{{
		Text:  "Adjust plan preflight behavior in desk transaction",
		Paths: []string{"internal/desk/transaction/plan_preflight.go"},
	}}

	// 1. Plan submits in block mode with non-blocking Intent Drift advisories.
	task := f.post(t, Command{Action: "create", Repo: repoKey, Title: "Block mode plan with advisories"}, 200)
	planRes, _ := postActionExpect(t, f, Command{
		Action: "plan",
		Task:   task,
		Rows:   candidateRows,
	}, http.StatusOK)
	if planRes.Request <= 0 {
		t.Fatalf("expected submitted plan request id, got %+v", planRes)
	}
	assertHasIntentDriftAdvisories(t, "plan", planRes.Warnings)
	if got := planning.CountBlockingWarnings(planRes.Warnings); got != 0 {
		t.Fatalf("plan advisories counted as blocking: %d (%+v)", got, planRes.Warnings)
	}

	// 2. Proposal submits in block mode with advisories.
	propRes, _ := postActionExpect(t, f, Command{
		Action: "receive",
		Repo:   repoKey,
		Sender: "Агент",
		Title:  "Proposal with intent advisories",
		Body:   "Proposal describing transaction preflight update.",
		Rows:   candidateRows,
	}, http.StatusOK)
	if propRes.Letter <= 0 {
		t.Fatalf("expected proposal letter id, got %+v", propRes)
	}
	assertHasIntentDriftAdvisories(t, "proposal", propRes.Warnings)

	// 3. Covered companion path and covered check suppress those matching advisories.
	coveredTask := f.post(t, Command{Action: "create", Repo: repoKey, Title: "Covered plan"}, 200)
	coveredRes, _ := postActionExpect(t, f, Command{
		Action: "plan",
		Task:   coveredTask,
		Rows: []Criteria{{
			Text:           "Adjust plan preflight with work_plan and tests",
			Paths:          []string{"internal/desk/transaction/plan_preflight.go", "internal/desk/transaction/work_plan.go"},
			RequiredChecks: []string{"go test -race ./internal/desk/transaction/..."},
		}},
	}, http.StatusOK)
	coveredCodes := warningCodes(coveredRes.Warnings)
	if slices.Contains(coveredCodes, planning.IntentDriftCompanionPathCode) || slices.Contains(coveredCodes, planning.IntentDriftCheckGapCode) {
		t.Fatalf("covered path/check should suppress matching advisories, got %+v", coveredRes.Warnings)
	}

	// 4. Existing hard blockers still reject in block mode for both plan and proposal,
	// and never cite informational intent drift codes in the block error.
	blockerRows := []Criteria{{
		Text:  "Trigger policy coupling hard blocker",
		Paths: []string{"internal/desk/transaction/api_handler.go"},
	}}
	blockerTask := f.post(t, Command{Action: "create", Repo: repoKey, Title: "Hard blocker plan"}, 200)
	_, blockerBody := postActionExpect(t, f, Command{Action: "plan", Task: blockerTask, Rows: blockerRows}, http.StatusBadRequest)
	if !strings.Contains(blockerBody, "missing_coupled_paths") ||
		strings.Contains(blockerBody, planning.IntentDriftRiskCode) ||
		strings.Contains(blockerBody, planning.IntentDriftCompanionPathCode) {
		t.Fatalf("unexpected plan hard blocker error: %s", blockerBody)
	}
	_, propBlockerBody := postActionExpect(t, f, Command{
		Action: "receive", Repo: repoKey, Sender: "Агент",
		Title: "Proposal with hard blocker", Body: "Proposal missing coupled router path.", Rows: blockerRows,
	}, http.StatusBadRequest)
	if !strings.Contains(propBlockerBody, "missing_coupled_paths") {
		t.Fatalf("expected proposal missing_coupled_paths hard blocker error, got %s", propBlockerBody)
	}
}

func TestIntentPreflightHistoryTimeoutLeavesTransactionUsable(t *testing.T) {
	f, repoKey := setupIntentPreflightProject(t, "block")
	seedIntentPreflightHistory(t, f, repoKey, 4)

	candidateRows := []Criteria{{
		Text:  "Adjust plan preflight during history timeout",
		Paths: []string{"internal/desk/transaction/plan_preflight.go"},
	}}

	lockTx, err := f.app.db.BeginTx(t.Context(), pgx.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lockTx.Rollback(context.Background()) }()
	if _, err := lockTx.Exec(t.Context(), `LOCK TABLE run_telemetry IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatalf("lock run_telemetry: %v", err)
	}

	degraded := transaction.EvaluateIntentDriftFromPool(t.Context(), f.app.db, transaction.IntentDriftQuery{
		ProjectKey: repoKey,
		RepoKey:    repoKey,
		RepoPath:   f.app.repos[repoKey].Path,
		Rows:       candidateRows,
		Timeout:    60 * time.Millisecond,
	})
	if !degraded.Degraded || len(degraded.Warnings) != 0 {
		t.Fatalf("expected degraded empty evaluation under history timeout, got %+v", degraded)
	}

	timeoutTask := f.post(t, Command{Action: "create", Repo: repoKey, Title: "Plan during history timeout"}, 200)
	timeoutPlan, _ := postActionExpect(t, f, Command{Action: "plan", Task: timeoutTask, Rows: candidateRows}, http.StatusOK)
	if timeoutPlan.Request <= 0 {
		t.Fatalf("plan did not persist after history timeout: %+v", timeoutPlan)
	}

	timeoutProp, _ := postActionExpect(t, f, Command{
		Action: "receive", Repo: repoKey, Sender: "Агент",
		Title: "Proposal during history timeout", Body: "Proposal submitted while history query times out.", Rows: candidateRows,
	}, http.StatusOK)
	if timeoutProp.Letter <= 0 {
		t.Fatalf("proposal did not persist after history timeout: %+v", timeoutProp)
	}

	if err := lockTx.Rollback(t.Context()); err != nil {
		t.Fatalf("release run_telemetry lock: %v", err)
	}
}

func assertHasIntentDriftAdvisories(t *testing.T, label string, warnings []openspec.PlanPreflightWarning) {
	t.Helper()
	codes := warningCodes(warnings)
	for _, want := range []string{
		planning.IntentDriftRiskCode,
		planning.IntentDriftCompanionPathCode,
		planning.IntentDriftCheckGapCode,
	} {
		if !slices.Contains(codes, want) {
			t.Fatalf("%s missing advisory %q, got warnings: %+v", label, want, warnings)
		}
	}
}

func TestIntentPreflightSparseHistoryEmitsNoWarnings(t *testing.T) {
	f, repoKey := setupIntentPreflightProject(t, "block")
	seedIntentPreflightHistory(t, f, repoKey, 2)

	task := f.post(t, Command{Action: "create", Repo: repoKey, Title: "Sparse history plan"}, 200)
	res, _ := postActionExpect(t, f, Command{
		Action: "plan",
		Task:   task,
		Rows: []Criteria{{
			Text:  "Adjust plan preflight with sparse history",
			Paths: []string{"internal/desk/transaction/plan_preflight.go"},
		}},
	}, http.StatusOK)
	if len(res.Warnings) != 0 {
		t.Fatalf("expected no warnings with sparse history (<3 tasks), got %+v", res.Warnings)
	}
}
