package projection

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
)

func TestTaskActionabilityStore(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	for name, test := range map[string]func(actionabilityFixture){
		"task identity":       testActionabilityTaskIdentity,
		"pagination":          testActionabilityPagination,
		"current plan":        testActionabilityCurrentPlan,
		"review before start": testActionabilityReviewBeforeStart,
		"dependencies":        testActionabilityDependencies,
		"proof and checks":     testActionabilityProof,
		"open questions":       testActionabilityQuestions,
		"open questions batch": testActionabilityQuestionsBatch,
	} {
		t.Run(name, func(t *testing.T) {
			_, db := suite.Database(t, desktest.Project)
			f := actionabilityFixture{t: t, db: db}
			var version int
			f.queryRow("SELECT current_setting('server_version_num')::integer").Scan(&version)
			if version/10000 != 17 {
				t.Fatalf("server version %d, want PostgreSQL 17", version)
			}
			test(f)
		})
	}
}

func testActionabilityReviewBeforeStart(f actionabilityFixture) {
	f.exec("INSERT INTO actor (id, kind) VALUES ('worker', 'agent')")
	task := f.task("local")
	plan := f.plan(task, 1, "local", "{}", nil, `[{},{},{}]`, "R1", "R2", "R3")
	f.decide(plan, "local", "approve", "human_direct")
	f.result(task, 1, "R3", "local", "{}")
	f.result(task, 1, "R2", "local", "{}")

	review := []ActionabilityAction{ActionReviewResult, ActionReturn}
	for _, tt := range []struct {
		name, viewer string
		group        ActionabilityGroup
		primary      ActionabilityAction
		available    []ActionabilityAction
	}{
		{"local", "local", GroupMine, ActionReviewResult, []ActionabilityAction{ActionReviewResult, ActionReturn, ActionReviewResult, ActionReturn, ActionStart}},
		{"anonymous", "", GroupOther, "", nil},
	} {
		f.t.Run(tt.name, func(t *testing.T) {
			f := actionabilityFixture{t: t, db: f.db}
			step := f.assertStep(ActionabilityListOptions{Viewer: tt.viewer}, task, "R2", tt.group, tt.primary, "result_review_due", "")
			if step.Phase != PhaseReview || step.Owner != (ActionabilityOwner{Kind: OwnerHuman, ID: "local"}) ||
				!slices.Equal(step.AvailableActions, tt.available) {
				t.Fatalf("unexpected task review projection: %+v", step)
			}
			parts := step.SecondaryParts
			if len(parts) != 2 || parts[0].Part != "R3" || parts[0].Phase != PhaseReview ||
				parts[1].Part != "R1" || parts[1].Phase != PhaseReady {
				t.Fatalf("unexpected secondary parts: %+v", parts)
			}
			if tt.viewer == "local" {
				if !slices.Equal(parts[0].AvailableActions, review) || !slices.Equal(parts[1].AvailableActions, []ActionabilityAction{ActionStart}) {
					t.Fatalf("unexpected part actions: %+v", parts)
				}
			} else {
				for _, part := range parts {
					if part.Group != GroupOther || part.PrimaryAction != "" || len(part.AvailableActions) != 0 {
						t.Fatalf("unexpected anonymous part projection: %+v", part)
					}
				}
			}
		})
	}
}

func testActionabilityTaskIdentity(f actionabilityFixture) {
	id := f.task("local")
	var number int32
	f.queryRow("SELECT number FROM item WHERE task_id = $1", id).Scan(&number)
	opts := ActionabilityListOptions{Viewer: "local"}
	task := f.assertStep(opts, id, "", GroupMine, ActionPlan, "plan_due", "")
	if task.Number != number || task.Code != fmt.Sprintf("VRN-%d", number) || task.Title != "Actionability task" {
		f.t.Fatalf("task identity = (%d, %q, %q), want (%d, VRN-%d, Actionability task)", task.Number, task.Code, task.Title, number, number)
	}

	f.exec("UPDATE task SET closed_status = 'cancelled' WHERE id = $1", id)
	opts.Group = GroupPast
	opts.TaskPrefixForRepo = func(repo string) string {
		if repo != "actionability-store" {
			f.t.Fatalf("prefix requested for repo %q, want actionability-store", repo)
		}
		return "app"
	}
	task = f.assertStep(opts, id, "", GroupPast, "", "cancelled", "")
	if task.Number != number || task.Code != fmt.Sprintf("APP-%d", number) || task.Title != "Actionability task" {
		f.t.Fatalf("history task identity = (%d, %q, %q), want (%d, APP-%d, Actionability task)", task.Number, task.Code, task.Title, number, number)
	}
}

func testActionabilityPagination(f actionabilityFixture) {
	open := f.task("local")
	f.exec(`
		WITH closed AS (
		    INSERT INTO task (id, kind, title, owner_id, closed_status)
		    SELECT gen_random_uuid(), 'work', 'Closed task', 'local',
		           CASE WHEN n % 2 = 0 THEN 'cancelled' ELSE 'superseded' END
		    FROM generate_series(1, 50) n
		    RETURNING id
		)
		INSERT INTO item (task_id, repo, updated_rev)
		SELECT id, 'actionability-store', 10 FROM closed
	`)
	opts := ActionabilityListOptions{Viewer: "local", Limit: 50}
	page := f.load(opts)
	assertActionabilityCounts(f.t, page.Counts, ActionabilityCounts{Mine: 1, Past: 50})
	if len(page.Tasks) != 1 || page.Tasks[0].TaskID != open || page.Tasks[0].PrimaryAction != ActionPlan {
		f.t.Fatalf("active page = %+v, want the one open task", page.Tasks)
	}

	history := opts
	history.Group = GroupPast
	page = f.load(history)
	assertActionabilityCounts(f.t, page.Counts, ActionabilityCounts{Mine: 1, Past: 50})
	if len(page.Tasks) != 50 {
		f.t.Fatalf("history has %d tasks, want 50", len(page.Tasks))
	}
	for _, task := range page.Tasks {
		if task.Group != GroupPast || (task.Lifecycle != LifecycleCancelled && task.Lifecycle != LifecycleSuperseded) {
			f.t.Fatalf("unexpected history entry %+v", task)
		}
	}
	all := opts
	all.IncludeClosed = true
	page = f.load(all)
	if len(page.Tasks) != 50 || page.Tasks[0].Group != GroupPast {
		f.t.Fatalf("history should appear in revision order when requested: %+v", page.Tasks)
	}

	f.exec(`
		WITH opened AS (
		    INSERT INTO task (id, kind, title, owner_id)
		    SELECT gen_random_uuid(), 'work', 'Open task', 'local' FROM generate_series(1, 50)
		    RETURNING id
		)
		INSERT INTO item (task_id, repo, updated_rev)
		SELECT id, 'actionability-store', 5 FROM opened
	`)
	other := f.task("other")
	f.exec("UPDATE item SET updated_rev = 20 WHERE task_id = $1", other)
	f.exec(`
		WITH unrelated AS (
		    INSERT INTO task (id, kind, title, owner_id)
		    VALUES (gen_random_uuid(), 'work', 'Different repository', 'local') RETURNING id
		)
		INSERT INTO item (task_id, repo) SELECT id, 'unrelated' FROM unrelated
	`)

	opts.Group, opts.Limit = GroupMine, 0
	page = f.load(opts)
	want := ActionabilityCounts{Mine: 51, Other: 1, Past: 50}
	assertActionabilityCounts(f.t, page.Counts, want)
	if len(page.Tasks) != 50 {
		f.t.Fatalf("first page has %d tasks, want 50", len(page.Tasks))
	}
	for _, task := range page.Tasks {
		if task.Group != GroupMine || task.TaskID == open {
			f.t.Fatalf("unexpected first-page entry %+v", task)
		}
	}
	opts.Offset = 50
	page = f.load(opts)
	assertActionabilityCounts(f.t, page.Counts, want)
	if len(page.Tasks) != 1 || page.Tasks[0].TaskID != open {
		f.t.Fatalf("second page = %+v, want the oldest open task", page.Tasks)
	}
	opts.Offset++
	page = f.load(opts)
	assertActionabilityCounts(f.t, page.Counts, want)
	if len(page.Tasks) != 0 {
		f.t.Fatalf("past-end page = %+v", page.Tasks)
	}
}

func testActionabilityCurrentPlan(f actionabilityFixture) {
	f.exec("INSERT INTO actor (id, kind) VALUES ('reviewer', 'human'), ('worker', 'agent')")
	f.exec("INSERT INTO project_member (project_id, actor_id, role) VALUES ('actionability-store', 'reviewer', 'maintainer')")
	task := f.task("local")
	plan := f.plan(task, 1, "*", "{}", nil, `[{"Depends":[]},{"Depends":["R1"]}]`, "R1", "R2")
	reviewer := ActionabilityListOptions{Viewer: "reviewer"}
	f.assertStep(reviewer, task, "", GroupMine, ActionReviewPlan, "plan_review_due", "")
	f.assertStep(ActionabilityListOptions{Viewer: "outsider"}, task, "", GroupOther, "", "plan_review_due", "")
	f.decide(plan, "reviewer", "return", "human_direct")
	local := ActionabilityListOptions{Viewer: "local"}
	f.assertStep(local, task, "", GroupMine, ActionPlan, "plan_returned", "human_direct")

	plan = f.plan(task, 2, "local", "{}", nil, `[{"Depends":[]},{"Depends":["R1"]},{"Depends":[]}]`, "R1", "R2", "R3")
	f.decide(plan, "local", "approve", "human_direct")
	f.run(task, 2, "R1", "worker")
	f.run(task, 2, "R3", "worker")
	worker := ActionabilityListOptions{Viewer: "worker"}
	entry := f.assertStep(worker, task, "R1", GroupMine, ActionSubmit, "active_run", "")
	if entry.Owner.Kind != OwnerAgent || len(entry.SecondaryParts) != 2 ||
		entry.SecondaryParts[0].Part != "R3" || entry.SecondaryParts[0].Group != GroupMine ||
		entry.SecondaryParts[1].Part != "R2" || entry.SecondaryParts[1].Reason != "dependency_due" {
		f.t.Fatalf("folded task = %+v", entry)
	}
	assertActionabilityCounts(f.t, f.load(worker).Counts, ActionabilityCounts{Mine: 1})

	gate := f.critical(task, 2, "R1")
	f.assertStep(reviewer, task, "R1", GroupMine, ActionReviewCritical, "critical_review_due", "")
	f.exec("INSERT INTO critical_decision (letter_id, actor_id, verdict, reason) VALUES ($1, 'reviewer', 'return', 'revise')", gate)
	f.exec("INSERT INTO critical_decision_origin (letter_id, origin) VALUES ($1, 'human_via_assistant')", gate)
	f.assertStep(worker, task, "R1", GroupMine, ActionRenewCritical, "critical_returned", "human_via_assistant")

	result := f.result(task, 2, "R3", "*", "{}")
	f.assertStep(reviewer, task, "R3", GroupMine, ActionReviewResult, "result_review_due", "")
	f.decide(result, "reviewer", "return", "delegated_auto")
	entry = f.assertStep(worker, task, "R1", GroupMine, ActionRenewCritical, "critical_returned", "human_via_assistant")
	if got := entry.SecondaryParts[0].DecisionOrigin; got != "delegated_auto" {
		f.t.Fatalf("returned result origin = %q", got)
	}

	plan = f.plan(task, 3, "local", "{}", nil, `[{},{}]`, "R1", "R2")
	f.decide(plan, "local", "approve", "human_direct")
	entry = f.assertStep(local, task, "R1", GroupMine, ActionRenewCritical, "critical_renewal_due", "")
	if entry.Owner.ID != "local" || len(entry.SecondaryParts) != 1 || entry.SecondaryParts[0].Part != "R2" ||
		entry.SecondaryParts[0].PrimaryAction != ActionStart {
		f.t.Fatalf("new current plan retained old part or run: %+v", entry)
	}
	assertActionabilityCounts(f.t, f.load(worker).Counts, ActionabilityCounts{Other: 1})
}

func testActionabilityDependencies(f actionabilityFixture) {
	upstream := f.task("local")
	var number int
	f.queryRow("SELECT number FROM item WHERE task_id = $1", upstream).Scan(&number)
	downstream := f.task("local")
	body := fmt.Sprintf(`[{"Depends":["APP-%d:R1"]},{"Depends":["APP-%d"]},{"Depends":["APP-99999999999999999999:R1"]}]`, number, number)
	f.decide(f.plan(downstream, 1, "local", "{}", nil, body, "R1", "R2", "R3"), "local", "approve", "human_direct")
	opts := ActionabilityListOptions{Viewer: "local"}
	f.assertStep(opts, downstream, "R1", GroupOther, "", "dependency_due", "")

	f.decide(f.plan(upstream, 1, "local", "{}", nil, `[{},{}]`, "R1", "R2"), "local", "approve", "human_direct")
	f.decide(f.result(upstream, 1, "R1", "local", "{}"), "local", "approve", "human_direct")
	entry := f.assertStep(opts, downstream, "R1", GroupMine, ActionStart, "part_ready", "")
	if entry.SecondaryParts[0].Reason != "dependency_due" {
		f.t.Fatalf("whole-task dependency should still be blocked: %+v", entry.SecondaryParts)
	}
	f.decide(f.result(upstream, 1, "R2", "local", "{}"), "local", "approve", "human_direct")
	entry = f.assertStep(opts, downstream, "R1", GroupMine, ActionStart, "part_ready", "")
	if entry.SecondaryParts[0].Reason != "part_ready" || entry.SecondaryParts[1].Reason != "dependency_due" {
		f.t.Fatalf("dependencies after upstream completion = %+v", entry.SecondaryParts)
	}
	assertActionabilityCounts(f.t, f.load(opts).Counts, ActionabilityCounts{Mine: 1, Past: 1})
}

func testActionabilityProof(f actionabilityFixture) {
	task := f.task("local")
	plan := f.plan(task, 1, "local", `{"actionability-store":"main"}`, []string{"test"}, `[{}]`, "R1")
	f.decide(plan, "local", "approve", "human_direct")
	result := f.result(task, 1, "R1", "local", `{"actionability-store":"reviewed"}`)
	f.decide(result, "local", "approve", "machine_verified")
	opts := ActionabilityListOptions{Viewer: "local"}
	entry := f.assertStep(opts, task, "R1", GroupOther, "", "checks_due", "machine_verified")
	if entry.Completion != (ActionabilityCompletion{Accepted: true}) {
		f.t.Fatalf("completion with checks due = %+v", entry.Completion)
	}
	var attempt int64
	f.queryRow("INSERT INTO check_attempt (request_id, check_key) VALUES ($1, 'test') RETURNING id", result).Scan(&attempt)
	f.exec("INSERT INTO check_outcome (attempt_id, passed, evidence_ref) VALUES ($1, true, 'test report')", attempt)
	entry = f.assertStep(opts, task, "R1", GroupMine, ActionMerge, "merge_due", "machine_verified")
	if entry.Completion.MergeVerified {
		f.t.Fatal("review acceptance incorrectly implies merge proof")
	}
	f.exec(`
		INSERT INTO git_proof (request_id, repo, branch, reviewed_commit, observed_head, evidence_ref)
		VALUES ($1, 'actionability-store', 'main', 'wrong-commit', 'head', 'git proof')
	`, result)
	f.assertStep(opts, task, "R1", GroupMine, ActionMerge, "merge_due", "machine_verified")
	f.exec(`
		INSERT INTO git_proof (request_id, repo, branch, reviewed_commit, observed_head, evidence_ref)
		VALUES ($1, 'actionability-store', 'main', 'reviewed', 'head', 'git proof')
	`, result)
	assertActionabilityCounts(f.t, f.load(opts).Counts, ActionabilityCounts{Past: 1})
	opts.Group = GroupPast
	entry = f.assertStep(opts, task, "R1", GroupPast, "", "evidence_complete", "machine_verified")
	if entry.Completion != (ActionabilityCompletion{Accepted: true, MergeVerified: true}) {
		f.t.Fatalf("completion with matching Git proof = %+v", entry.Completion)
	}

	proofless := f.task("local")
	plan = f.plan(proofless, 1, "local", "{}", nil, `[{}]`, "R1")
	f.decide(plan, "local", "approve", "human_direct")
	f.decide(f.result(proofless, 1, "R1", "local", "{}"), "local", "approve", "human_direct")
	entry = f.assertStep(opts, proofless, "R1", GroupPast, "", "evidence_complete", "human_direct")
	if entry.Completion != (ActionabilityCompletion{Accepted: true}) {
		f.t.Fatalf("completion without repository obligations = %+v", entry.Completion)
	}
}

func testActionabilityQuestions(f actionabilityFixture) {
	f.exec("INSERT INTO actor (id, kind) VALUES ('reviewer', 'human'), ('worker', 'agent')")
	f.exec("INSERT INTO project_member (project_id, actor_id, role) VALUES ('actionability-store', 'reviewer', 'maintainer')")
	local := ActionabilityListOptions{Viewer: "local"}
	reviewer := ActionabilityListOptions{Viewer: "reviewer"}
	worker := ActionabilityListOptions{Viewer: "worker"}

	// Unplanned task (plan_rev=0) with open question.
	task := f.task("local")
	f.question(task, 0, "q-plan0")
	entry := f.assertStep(local, task, "", GroupMine, ActionAnswerQuestion, "question_due", "")
	if entry.Phase != PhaseReview || !slices.Equal(entry.AvailableActions, []ActionabilityAction{ActionAnswerQuestion, ActionPlan}) {
		f.t.Fatalf("unplanned question step = %+v", entry)
	}
	f.assertStep(reviewer, task, "", GroupMine, ActionAnswerQuestion, "question_due", "")
	f.assertStep(ActionabilityListOptions{Viewer: "outsider"}, task, "", GroupOther, "", "question_due", "")

	// Approving plan v1 makes plan_rev=0 question obsolete; active run on R1 is group=other for local.
	plan := f.plan(task, 1, "local", "{}", nil, `[{}]`, "R1")
	f.decide(plan, "local", "approve", "human_direct")
	f.run(task, 1, "R1", "worker")
	f.assertStep(local, task, "R1", GroupOther, "", "active_run", "")
	assertActionabilityCounts(f.t, f.load(local).Counts, ActionabilityCounts{Other: 1})

	// Open question on current plan_rev=1 promotes task to mine for operator/reviewer while worker keeps active_run.
	q1 := f.question(task, 1, "q-plan1")
	entry = f.assertStep(local, task, "", GroupMine, ActionAnswerQuestion, "question_due", "")
	if entry.Phase != PhaseReview || len(entry.SecondaryParts) != 1 || entry.SecondaryParts[0].Part != "R1" {
		f.t.Fatalf("active run with open question = %+v", entry)
	}
	assertActionabilityCounts(f.t, f.load(local).Counts, ActionabilityCounts{Mine: 1})
	f.assertStep(reviewer, task, "", GroupMine, ActionAnswerQuestion, "question_due", "")
	f.assertStep(worker, task, "R1", GroupMine, ActionSubmit, "active_run", "")

	// Answering the question returns the task to active_run (group=other for local).
	f.exec("UPDATE question SET answer = 'Yes', answered_at = clock_timestamp() WHERE letter_id = $1", q1)
	f.assertStep(local, task, "R1", GroupOther, "", "active_run", "")
	assertActionabilityCounts(f.t, f.load(local).Counts, ActionabilityCounts{Other: 1})

	// Plan v2 with ready part: open question on plan_rev=2 beats part_ready; plan v3 makes it obsolete.
	plan = f.plan(task, 2, "local", "{}", nil, `[{}]`, "R1")
	f.decide(plan, "local", "approve", "human_direct")
	f.question(task, 2, "q-plan2")
	entry = f.assertStep(local, task, "", GroupMine, ActionAnswerQuestion, "question_due", "")
	if !slices.Equal(entry.AvailableActions, []ActionabilityAction{ActionAnswerQuestion, ActionStart}) {
		f.t.Fatalf("question over part_ready actions = %+v", entry.AvailableActions)
	}
	plan = f.plan(task, 3, "local", "{}", nil, `[{}]`, "R1")
	f.decide(plan, "local", "approve", "human_direct")
	f.assertStep(local, task, "R1", GroupMine, ActionStart, "part_ready", "")
}

type actionabilityFixture struct {
	t  *testing.T
	db *pgxpool.Pool
}

func (f actionabilityFixture) load(opts ActionabilityListOptions) TaskActionabilityPage {
	f.t.Helper()
	opts.Repo = "actionability-store"
	page, err := LoadTaskActionability(f.t.Context(), f.db, opts)
	if err != nil {
		f.t.Fatal(err)
	}
	return page
}

func (f actionabilityFixture) assertStep(opts ActionabilityListOptions, id, part string, group ActionabilityGroup, action ActionabilityAction, reason, origin string) TaskActionability {
	f.t.Helper()
	for _, task := range f.load(opts).Tasks {
		if task.TaskID != id {
			continue
		}
		if task.PrimaryPart != part || task.Group != group || task.PrimaryAction != action || task.Reason != reason || task.DecisionOrigin != origin {
			f.t.Fatalf("task step = %+v, want part %q group %q action %q reason %q origin %q", task, part, group, action, reason, origin)
		}
		return task
	}
	f.t.Fatalf("task %s missing from page for %+v", id, opts)
	return TaskActionability{}
}

func assertActionabilityCounts(t *testing.T, got, want ActionabilityCounts) {
	t.Helper()
	if got != want {
		t.Fatalf("counts = %+v, want %+v", got, want)
	}
}

func (f actionabilityFixture) exec(sql string, args ...any) {
	f.t.Helper()
	desktest.MustExec(f.t, f.t.Context(), f.db, sql, args...)
}

type actionabilityFixtureRow struct {
	t    *testing.T
	scan func(...any) error
}

func (r actionabilityFixtureRow) Scan(values ...any) {
	r.t.Helper()
	if err := r.scan(values...); err != nil {
		r.t.Fatal(err)
	}
}

func (f actionabilityFixture) queryRow(sql string, args ...any) actionabilityFixtureRow {
	return actionabilityFixtureRow{t: f.t, scan: f.db.QueryRow(f.t.Context(), sql, args...).Scan}
}

func (f actionabilityFixture) task(owner string) string {
	f.t.Helper()
	var id string
	f.queryRow(`
		WITH inserted AS (
		    INSERT INTO task (id, kind, title, owner_id)
		    VALUES (gen_random_uuid(), 'work', 'Actionability task', $1) RETURNING id
		)
		INSERT INTO item (task_id, repo, branch)
		SELECT id, 'actionability-store', 'main' FROM inserted RETURNING task_id::text
	`, owner).Scan(&id)
	return id
}

func (f actionabilityFixture) plan(task string, rev int, reviewer, targets string, checks []string, body string, parts ...string) int64 {
	f.t.Helper()
	if checks == nil {
		checks = []string{}
	}
	ref := fmt.Sprintf("plan-%d", rev)
	f.exec("INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, $2, $3)", task, rev, ref)
	for _, part := range parts {
		f.exec("INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1, $2, $3, 'criterion')", task, part, rev)
		f.exec(`
			INSERT INTO plan_part (task_id, plan_rev, part, target_branches, required_checks)
			VALUES ($1, $2, $3, $4, $5)
		`, task, rev, part, targets, checks)
		f.exec("INSERT INTO part_criterion (task_id, plan_rev, part, code, revision) VALUES ($1, $2, $3, $3, $2)", task, rev, part)
	}
	var request int64
	f.queryRow(`
		INSERT INTO review_request (task_id, plan_rev, reviewer, requested_by, artifact_ref)
		VALUES ($1, $2, $3, 'local', $4) RETURNING id
	`, task, rev, reviewer, ref).Scan(&request)
	f.exec("INSERT INTO submission (request_id, body) VALUES ($1, $2)", request, body)
	return request
}

func (f actionabilityFixture) result(task string, rev int, part, reviewer, commits string) int64 {
	f.t.Helper()
	var request int64
	f.queryRow(`
		INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
		VALUES ($1, $2, $3, $4, 'worker', 'result', $5) RETURNING id
	`, task, rev, part, reviewer, commits).Scan(&request)
	return request
}

func (f actionabilityFixture) decide(request int64, actor, verdict, origin string) {
	f.t.Helper()
	f.exec("INSERT INTO decision (request_id, actor_id, verdict, reason) VALUES ($1, $2, $3, 'decision')", request, actor, verdict)
	f.exec("INSERT INTO decision_origin (request_id, origin) VALUES ($1, $2)", request, origin)
}

func (f actionabilityFixture) run(task string, rev int, part, holder string) {
	f.t.Helper()
	f.exec(`
		INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, holder)
		VALUES ($1, $2, $3, $3, $3, 'base', $4)
	`, task, rev, part, holder)
}

func (f actionabilityFixture) critical(task string, rev int, part string) int64 {
	f.t.Helper()
	var letter int64
	f.queryRow(`
		INSERT INTO message (account, thread_key, external_id) VALUES ('local', 'critical', 'actionability-critical')
		RETURNING id
	`).Scan(&letter)
	f.exec("INSERT INTO letter (id, sender, title, body, private) VALUES ($1, 'local', 'Critical', 'Review', false)", letter)
	f.exec("INSERT INTO message_task (message_id, task_id) VALUES ($1, $2)", letter, task)
	f.exec(`
		INSERT INTO critical_request (letter_id, task_id, plan_rev, part, baseline, change_text, page_sha256)
		VALUES ($1, $2, $3, $4, 'baseline', 'change', $5)
	`, letter, task, rev, part, strings.Repeat("a", 64))
	return letter
}

func (f actionabilityFixture) question(task string, rev int, external string) int64 {
	f.t.Helper()
	var letter int64
	f.queryRow(`
		INSERT INTO message (account, thread_key, external_id) VALUES ('local', 'question', $1)
		RETURNING id
	`, external).Scan(&letter)
	f.exec("INSERT INTO letter (id, sender, title, body, private) VALUES ($1, 'worker', 'Question', 'Clarify?', false)", letter)
	f.exec("INSERT INTO message_task (message_id, task_id) VALUES ($1, $2)", letter, task)
	f.exec("INSERT INTO question (letter_id, plan_rev, options) VALUES ($1, $2, ARRAY['Yes', 'No'])", letter, rev)
	return letter
}

type countingActionabilityDB struct {
	*pgxpool.Pool
	queryCount    int
	queryRowCount int
}

func (c *countingActionabilityDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	c.queryCount++
	return c.Pool.Query(ctx, sql, args...)
}

func (c *countingActionabilityDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	c.queryRowCount++
	return c.Pool.QueryRow(ctx, sql, args...)
}

func testActionabilityQuestionsBatch(f actionabilityFixture) {
	f.exec("INSERT INTO actor (id, kind) VALUES ('worker', 'agent')")
	tOpen0 := f.task("local")
	qOpen0 := f.question(tOpen0, 0, "batch-q-open0")

	mkActive := func(external, part string, qRev int) (string, int64) {
		id := f.task("local")
		f.decide(f.plan(id, 1, "local", "{}", nil, `[{}]`, part), "local", "approve", "human_direct")
		f.run(id, 1, part, "worker")
		return id, f.question(id, qRev, external)
	}
	tOpen1, qOpen1 := mkActive("batch-q-open1", "R1", 1)
	tOpen2, qOpen2 := mkActive("batch-q-open2", "R2", 1)
	tStale, qStale := mkActive("batch-q-stale", "R3", 0)
	tAnswered, qAnswered := mkActive("batch-q-answered", "R4", 1)
	f.exec("UPDATE question SET answer = 'Yes', answered_at = clock_timestamp() WHERE letter_id = $1", qAnswered)

	counter := &countingActionabilityDB{Pool: f.db}
	page, err := LoadTaskActionability(f.t.Context(), counter, ActionabilityListOptions{
		Viewer: "local",
		Repo:   "actionability-store",
	})
	if err != nil {
		f.t.Fatalf("LoadTaskActionability failed: %v", err)
	}
	if counter.queryRowCount != 0 || counter.queryCount != 3 {
		f.t.Fatalf("query counts = (Query=%d, QueryRow=%d), want (3, 0)", counter.queryCount, counter.queryRowCount)
	}
	wantReasons := map[string]string{
		tOpen0: "question_due", tOpen1: "question_due", tOpen2: "question_due",
		tStale: "active_run", tAnswered: "active_run",
	}
	for _, task := range page.Tasks {
		want, ok := wantReasons[task.TaskID]
		if !ok || task.Reason != want {
			f.t.Fatalf("task %s reason = %q, want %q (ok=%v)", task.TaskID, task.Reason, want, ok)
		}
		delete(wantReasons, task.TaskID)
	}
	if len(wantReasons) != 0 {
		f.t.Fatalf("missing tasks from page: %+v", wantReasons)
	}

	batchCounter := &countingActionabilityDB{Pool: f.db}
	gotIDs, err := dbgen.New(batchCounter).ListOpenQuestionTaskIDsByLetterIDs(
		f.t.Context(), []int64{qOpen0, qOpen1, qOpen2, qStale, qAnswered},
	)
	if err != nil {
		f.t.Fatalf("ListOpenQuestionTaskIDsByLetterIDs failed: %v", err)
	}
	if batchCounter.queryCount != 1 || batchCounter.queryRowCount != 0 {
		f.t.Fatalf("batch query counts = (%d, %d), want (1, 0)", batchCounter.queryCount, batchCounter.queryRowCount)
	}
	wantIDs := []string{tOpen0, tOpen1, tOpen2}
	slices.Sort(wantIDs)
	if !slices.Equal(gotIDs, wantIDs) {
		f.t.Fatalf("batch task IDs = %v, want %v", gotIDs, wantIDs)
	}
	prioRows, err := dbgen.New(f.db).DayListQuestionPriorities(f.t.Context(), false)
	if err != nil {
		f.t.Fatalf("DayListQuestionPriorities failed: %v", err)
	}
	var prioIDs []int64
	for _, r := range prioRows {
		prioIDs = append(prioIDs, r.LetterID)
	}
	if !slices.Equal(prioIDs, []int64{qOpen0, qOpen1, qOpen2}) {
		f.t.Fatalf("DayListQuestionPriorities = %v, want [%d %d %d]", prioIDs, qOpen0, qOpen1, qOpen2)
	}
}
