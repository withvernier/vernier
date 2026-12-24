package transaction_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/gitcheck"
)

const historyPrivateText = "private-intent-marker"

func TestIntentHistoryBoundariesAndDeduplication(t *testing.T) {
	f := newIntentHistoryFixture(t)
	task, key := f.task("repo")
	excluded, _ := f.task("repo")
	foreign, _ := f.task("other-repo")

	f.plan(task, "repo", 1, "approve", []string{"old.go", "same.go"}, []string{"sibling.go"})
	first := f.result(task, "repo", 1, "R1", "return")
	f.result(task, "repo", 1, "R2", "approve")
	f.plan(task, "repo", 2, "approve", []string{"same.go", "new.go", "new.go"}, []string{"sibling.go"})
	second := f.result(task, "repo", 2, "R1", "return")
	f.result(task, "repo", 2, "R1", "approve")
	f.plan(excluded, "repo", 1, "return", []string{"excluded.go"})
	f.plan(foreign, "other-repo", 1, "return", []string{"foreign.go"})
	wrongTarget, _ := f.task("repo")
	f.plan(wrongTarget, "other-repo", 1, "approve", []string{"wrong-target.go"})

	oldRun := f.run(task, 1, "R1", "standard", nil)
	run := f.run(task, 2, "R1", "standard", nil)
	retry := f.run(task, 2, "R1", "pair", nil)
	child := f.run(task, 2, "R1", "wave_worker", run)
	sibling := f.run(task, 2, "R2", "standard", nil)
	f.telemetry(oldRun, task, "R1", 2)
	f.telemetry(run, task, "R1", 7)
	f.telemetry(run, key, "R1", 11)
	f.telemetry(retry, key, "R1", 13)
	f.telemetry(run, "ACME-9999", "R1", 99)
	f.telemetry(run, task, "R2", 99)
	f.telemetry(child, task, "R1", 99)
	f.telemetry(sibling, task, "R2", 3)

	f.attempt(first, "old-check", false)
	f.attempt(second, "unit", false)
	f.attempt(second, "unit", false)
	f.attempt(second, "unit", true)
	f.attempt(second, "healthy", true)
	f.exec(`INSERT INTO review_scenario_evidence (request_id, position, scenario, status, run_report)
	        VALUES ($1, 0, 'unit', 'failed', $2), ($1, 1, 'separate-scenario', 'failed', $2),
	               ($1, 2, 'missing-scenario', 'missing', $2)`, second, historyPrivateText)
	f.exec(`INSERT INTO check_attempt (request_id, check_key) VALUES ($1, 'pending')`, second)
	f.eval(run, task, 2, "R1", "unit")
	f.eval(retry, task, 2, "R1", "unit")
	f.eval(retry, task, 2, "R1", "integration")
	f.eval(child, task, 2, "R1", "child-check")
	f.eval(run, task, 1, "R1", "wrong-revision")
	f.eval(run, task, 2, "R2", "wrong-part")
	f.eval(run, foreign, 1, "R1", "wrong-task")

	event := f.event("project", key, "R1", run)
	another := f.event("project", key, "R1", run)
	f.friction("project", key, "R1", run, "corroborated", event, another)

	params := dbgen.IntentHistoryListSamplesParams{
		ProjectKey: "project", Repo: "repo", TaskPrefix: "ACME", ExcludeTaskID: excluded, RowLimit: 20,
	}
	rows := f.read(params)
	want := []dbgen.IntentHistoryListSamplesRow{
		{
			TaskID: task, PlanRev: 2, Part: "R1", PreviousPlanRev: 1, PlanVerdict: "approve",
			PlannedPaths: []string{"new.go", "same.go"}, AddedPaths: []string{"new.go"}, RequiredCheckCount: 2,
			PrimaryRunCount: 2, TelemetryRunCount: 2, TokensIn: 24, TokensOut: 48, DurationMs: 72,
			ResultCount: 2, ResultApprovals: 1, ResultReturns: 1, EvaluatorFailureCount: 3, CorroboratedFrictionCount: 1,
		},
		{
			TaskID: task, PlanRev: 2, Part: "R2", PreviousPlanRev: 1, PlanVerdict: "approve",
			PlannedPaths: []string{"sibling.go"}, AddedPaths: []string{}, RequiredCheckCount: 2,
			PrimaryRunCount: 1, TelemetryRunCount: 1, TokensIn: 3, TokensOut: 6, DurationMs: 9,
		},
		{
			TaskID: task, PlanRev: 1, Part: "R1", PlanVerdict: "approve",
			PlannedPaths: []string{"old.go", "same.go"}, AddedPaths: []string{}, RequiredCheckCount: 2,
			PrimaryRunCount: 1, TelemetryRunCount: 1, TokensIn: 2, TokensOut: 4, DurationMs: 6,
			ResultCount: 1, ResultReturns: 1, EvaluatorFailureCount: 1,
		},
		{
			TaskID: task, PlanRev: 1, Part: "R2", PlanVerdict: "approve",
			PlannedPaths: []string{"sibling.go"}, AddedPaths: []string{}, RequiredCheckCount: 2,
			ResultCount: 1, ResultApprovals: 1,
		},
	}
	assertIntentHistory(t, want, rows)

	params.RowLimit = 1
	assertIntentHistory(t, want[:1], f.read(params))
	params.RowLimit = -1
	assertIntentHistory(t, want[:0], f.read(params))
	params.RowLimit = 20
	params.ProjectKey = "other-project"
	assertIntentHistory(t, want[:0], f.read(params))
}

func TestIntentHistoryLegacyAndPrivateRecords(t *testing.T) {
	f := newIntentHistoryFixture(t)
	task, key := f.task("repo")
	other, otherKey := f.task("other-repo")
	f.plan(task, "repo", 1, "approve", []string{"first.go"})
	f.result(task, "repo", 1, "R1", "return")
	run := f.run(task, 1, "R1", "standard", nil)
	f.plan(task, "repo", 3, "return", []string{"different.go"})
	f.plan(other, "other-repo", 1, "approve", []string{"unrelated.go"})
	foreignRun := f.run(other, 1, "R1", "standard", nil)
	f.telemetry(foreignRun, otherKey, "R1", 100)

	event := f.event("project", key, "R1", run)
	wrongProject := f.event("other-project", key, "R1", run)
	wrongPart := f.event("project", key, "R2", run)
	unlinked := f.event("project", key, "R1", 0)
	f.friction("project", key, "R1", run, "uncorroborated", event)
	f.friction("project", key, "R1", run, "corroborated", wrongProject, wrongPart, unlinked)
	f.friction("project", key, "R1", 0, "corroborated", unlinked)
	f.friction("other-project", key, "R1", run, "corroborated", wrongProject)
	foreignEvent := f.event("project", otherKey, "R1", foreignRun)
	f.friction("project", otherKey, "R1", foreignRun, "corroborated", foreignEvent)
	f.exec(`INSERT INTO context_zones (zone, entity_type, entity_key, title, body)
	        VALUES ('private', 'session', $1, $2, $2)`, key, historyPrivateText)
	letter := f.id(`INSERT INTO message (account, thread_key, external_id)
	               VALUES ('maildir', 'thread', 'private') RETURNING id`)
	f.exec(`INSERT INTO letter (id, sender, title, body, private)
	        VALUES ($1, 'user', $2, $2, true)`, letter, historyPrivateText)
	f.exec(`INSERT INTO message_task (message_id, task_id) VALUES ($1, $2)`, letter, task)

	rows := f.read(dbgen.IntentHistoryListSamplesParams{ProjectKey: "project", Repo: "repo", TaskPrefix: "ACME", RowLimit: 20})
	assertIntentHistory(t, []dbgen.IntentHistoryListSamplesRow{
		{
			TaskID: task, PlanRev: 3, Part: "R1", PlanVerdict: "return",
			PlannedPaths: []string{"different.go"}, AddedPaths: []string{}, RequiredCheckCount: 2,
		},
		{
			TaskID: task, PlanRev: 1, Part: "R1", PlanVerdict: "approve",
			PlannedPaths: []string{"first.go"}, AddedPaths: []string{}, RequiredCheckCount: 2,
			PrimaryRunCount: 1, ResultCount: 1, ResultReturns: 1,
		},
	}, rows)
}

func assertIntentHistory(t *testing.T, want, got []dbgen.IntentHistoryListSamplesRow) {
	t.Helper()
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), historyPrivateText) {
		t.Fatal("history exposed private text")
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("intent history (-want +got):\n%s", diff)
	}
}

type intentHistoryFixture struct {
	t    *testing.T
	pool *pgxpool.Pool
}

func newIntentHistoryFixture(t *testing.T) intentHistoryFixture {
	t.Helper()
	_, pool := pgSuite.Database(t, desktest.Project)
	if _, err := harness.BindProject(t.Context(), t, pool, gitcheck.Repository{Key: "project", Branch: "main"}); err != nil {
		t.Fatal(err)
	}
	return intentHistoryFixture{t: t, pool: pool}
}

func (f intentHistoryFixture) task(repo string) (string, string) {
	f.t.Helper()
	var task string
	if err := f.pool.QueryRow(f.t.Context(), `INSERT INTO task (id, kind, title, owner_id)
	        VALUES (gen_random_uuid(), 'work', $1, 'user') RETURNING id::text`, historyPrivateText).Scan(&task); err != nil {
		f.t.Fatal(err)
	}
	number := f.id(`INSERT INTO item (task_id, repo, branch) VALUES ($1, $2, 'main') RETURNING number`, task, repo)
	return task, fmt.Sprintf("ACME-%d", number)
}

func (f intentHistoryFixture) plan(task, repo string, rev int, verdict string, paths ...[]string) {
	f.t.Helper()
	f.exec(`INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, $2, $3)`, task, rev, historyPrivateText)
	type planRow struct {
		Text  string
		Paths []string
	}
	rows := make([]planRow, 0, len(paths))
	for i, scope := range paths {
		part := fmt.Sprintf("R%d", i+1)
		f.exec(`INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1, $2, $3, $4)`,
			task, part, rev, historyPrivateText)
		f.exec(`INSERT INTO plan_part (task_id, plan_rev, part, target_branches, required_checks)
		        VALUES ($1, $2, $3, jsonb_build_object($4::text, 'main'), ARRAY[$5::text, 'unit', 'unit'])`,
			task, rev, part, repo, historyPrivateText)
		f.exec(`INSERT INTO part_criterion (task_id, plan_rev, part, code, revision) VALUES ($1, $2, $3, $3, $2)`,
			task, rev, part)
		rows = append(rows, planRow{Text: historyPrivateText, Paths: scope})
	}
	req := f.id(`INSERT INTO review_request (task_id, plan_rev, reviewer, requested_by, artifact_ref)
	             VALUES ($1, $2, 'user', 'user', $3) RETURNING id`, task, rev, historyPrivateText)
	body, err := json.Marshal(rows)
	if err != nil {
		f.t.Fatal(err)
	}
	f.exec(`INSERT INTO submission (request_id, body) VALUES ($1, $2)`, req, string(body))
	f.decide(req, verdict)
}

func (f intentHistoryFixture) result(task, repo string, rev int, part, verdict string) int64 {
	f.t.Helper()
	req := f.id(`INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
	             VALUES ($1, $2, $3, 'user', 'user', $4, jsonb_build_object($5::text, repeat('a', 40))) RETURNING id`,
		task, rev, part, historyPrivateText, repo)
	f.exec(`INSERT INTO submission (request_id, body) VALUES ($1, $2)`, req, historyPrivateText)
	f.decide(req, verdict)
	return req
}

func (f intentHistoryFixture) decide(req int64, verdict string) {
	f.t.Helper()
	f.exec(`INSERT INTO decision (request_id, actor_id, verdict, reason) VALUES ($1, 'user', $2, $3)`,
		req, verdict, historyPrivateText)
}

func (f intentHistoryFixture) run(task string, rev int, part, mode string, parent any) int64 {
	f.t.Helper()
	return f.id(`INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, ended_at, outcome, session_mode, parent_run_id)
	             VALUES ($1, $2, $3, $4, 'work', repeat('a', 40), now(), 'stopped', $5, $6) RETURNING id`,
		task, rev, part, historyPrivateText, mode, parent)
}

func (f intentHistoryFixture) telemetry(run int64, task, part string, tokens int64) {
	f.t.Helper()
	f.exec(`INSERT INTO run_telemetry (run_id, task_id, part, model, tokens_in, tokens_out, duration_ms, ledger)
	        VALUES ($1, $2, $3, $4, $5::bigint, $5 * 2, $5 * 3, jsonb_build_object('session', $4::text))`,
		run, task, part, historyPrivateText, tokens)
}

func (f intentHistoryFixture) attempt(request int64, key string, passed bool) {
	f.t.Helper()
	f.exec(`WITH attempt AS (INSERT INTO check_attempt (request_id, check_key) VALUES ($1, $2) RETURNING id)
	        INSERT INTO check_outcome (attempt_id, passed, evidence_ref) SELECT id, $3, $4 FROM attempt`,
		request, key, passed, historyPrivateText)
}

func (f intentHistoryFixture) eval(run int64, task string, rev int, part, key string) {
	f.t.Helper()
	f.exec(`INSERT INTO run_check_outcome (
	            run_id, task_id, plan_rev, part, check_key, source, code_sha, passed, evidence_ref, command, output_excerpt
	        ) VALUES ($1, $2, $3, $4, $5, 'evaluate', repeat('a', 40), false, $6, $6, $6)`,
		run, task, rev, part, key, historyPrivateText)
}

func (f intentHistoryFixture) event(project, task, part string, run int64) int64 {
	f.t.Helper()
	return f.id(`INSERT INTO harness_event (project_key, task_key, part_key, run_id, kind, target)
	             VALUES ($1, $2, $3, $4, 'path_conflict', $5) RETURNING id`,
		project, task, part, run, historyPrivateText)
}

func (f intentHistoryFixture) friction(project, task, part string, run int64, status string, events ...int64) {
	f.t.Helper()
	f.exec(`INSERT INTO agent_friction_report (
	            project_key, task_key, part_key, run_id, category, summary, command_hint,
	            corroboration_status, corroboration_note, corroborating_event_ids
	        ) VALUES ($1, $2, $3, $4, 'path_conflict', $5, $5, $6, $5, to_jsonb($7::bigint[]))`,
		project, task, part, run, historyPrivateText, status, events)
}

func (f intentHistoryFixture) exec(query string, args ...any) {
	f.t.Helper()
	desktest.MustExec(f.t, f.t.Context(), f.pool, query, args...)
}

func (f intentHistoryFixture) id(query string, args ...any) int64 {
	f.t.Helper()
	var id int64
	if err := f.pool.QueryRow(f.t.Context(), query, args...).Scan(&id); err != nil {
		f.t.Fatalf("insert history fixture: %v", err)
	}
	return id
}

func (f intentHistoryFixture) read(params dbgen.IntentHistoryListSamplesParams) []dbgen.IntentHistoryListSamplesRow {
	f.t.Helper()
	rows, err := dbgen.New(f.pool).IntentHistoryListSamples(f.t.Context(), params)
	if err != nil {
		f.t.Fatal(err)
	}
	return rows
}
