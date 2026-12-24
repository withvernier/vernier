package projection

import (
	"testing"

	"vernier/internal/desk/desktest"
)

func TestTaskActionabilityMultipart(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, db := suite.Database(t, desktest.Project)
	f := actionabilityFixture{t: t, db: db}
	var version int
	f.queryRow("SELECT current_setting('server_version_num')::integer").Scan(&version)
	if version/10000 != 17 {
		t.Fatalf("server version %d, want PostgreSQL 17", version)
	}

	f.exec("INSERT INTO actor (id, kind) VALUES ('worker', 'agent')")
	task := f.task("local")
	targets := `{"actionability-store":"main"}`
	plan := f.plan(task, 1, "local", targets, nil, `[{},{"Depends":["R1"]}]`, "R1", "R2")
	f.decide(plan, "local", "approve", "human_direct")
	operator := ActionabilityListOptions{Viewer: "local"}

	step := f.assertStep(operator, task, "R1", GroupMine, ActionStart, "part_ready", "")
	if len(step.SecondaryParts) != 1 || step.SecondaryParts[0].Reason != "dependency_due" {
		t.Fatalf("want R2 waiting on R1 acceptance, got %+v", step.SecondaryParts)
	}
	r1 := f.result(task, 1, "R1", "local", `{"actionability-store":"r1"}`)
	f.decide(r1, "local", "approve", "human_direct")
	f.assertStep(operator, task, "R2", GroupMine, ActionStart, "part_ready", "")
	f.run(task, 1, "R2", "worker")

	wantOwner := ActionabilityOwner{Kind: OwnerAgent, ID: "worker"}
	step = f.assertStep(operator, task, "R2", GroupOther, ActionSubmit, "active_run", "")
	if step.Phase != PhaseRunning || step.Owner != wantOwner || len(step.AvailableActions) != 0 {
		t.Fatalf("operator view of R2 = %+v", step)
	}
	if len(step.SecondaryParts) != 1 {
		t.Fatalf("want one secondary part, got %+v", step.SecondaryParts)
	}
	r1Step := step.SecondaryParts[0]
	if r1Step.Part != "R1" || r1Step.Phase != PhaseBlocked || r1Step.Reason != "task_not_ready_to_merge" ||
		!r1Step.Completion.Accepted || r1Step.Completion.MergeVerified || step.Completion.Accepted {
		t.Fatalf("want accepted R1 waiting for merge with task still incomplete, got %+v", step)
	}

	worker := ActionabilityListOptions{Viewer: "worker"}
	step = f.assertStep(worker, task, "R2", GroupMine, ActionSubmit, "active_run", "")
	if step.Phase != PhaseRunning || step.Owner != wantOwner ||
		len(step.AvailableActions) != 1 || step.AvailableActions[0] != ActionSubmit {
		t.Fatalf("run holder view of R2 = %+v", step)
	}

	f.exec(`UPDATE work_run SET ended_at = clock_timestamp(), outcome = 'stopped'
		WHERE task_id = $1 AND plan_rev = 1 AND part = 'R2'`, task)
	f.assertStep(operator, task, "R2", GroupMine, ActionStart, "part_ready", "")
}
