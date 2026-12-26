package projection

import (
	"reflect"
	"slices"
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
	step = f.assertStep(operator, task, "R2", GroupOther, "", "active_run", "")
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

func TestTaskActionabilityMultipartMergeBlocked(t *testing.T) {
	operator := ActionabilityOwner{Kind: OwnerHuman, ID: "operator"}
	otherOp := ActionabilityOwner{Kind: OwnerHuman, ID: "other-op"}

	t.Run("merge blocked part ahead of completed part", func(t *testing.T) {
		facts := TaskActionabilityFacts{
			TaskID: "task-mb-1",
			State:  "merge_due",
			Parts: []PartActionabilityFacts{
				{Part: "R1", State: "accepted", MergeDue: true, MergeBlocked: true, MergeOwner: operator, DecisionOrigin: "human_direct"},
				{Part: "R2", State: "accepted", MergeDue: false, MergeVerified: true, DecisionOrigin: "delegated_auto"},
			},
		}
		got := ComputeTaskActionability(facts, operator.ID)
		if got.PrimaryPart != "R1" || got.Phase != PhaseBlocked || got.Group != GroupMine ||
			got.Owner != operator || got.PrimaryAction != "" || len(got.AvailableActions) != 0 ||
			got.Reason != ReasonMergeBlocked || got.DecisionOrigin != "human_direct" ||
			got.ActionScope != ScopeDeskOperator {
			t.Fatalf("unexpected operator projection: %+v", got)
		}
		if len(got.SecondaryParts) != 1 || got.SecondaryParts[0].Part != "R2" || got.SecondaryParts[0].Group != GroupPast {
			t.Fatalf("unexpected secondary parts: %+v", got.SecondaryParts)
		}
		if counts := SummarizeActionabilityCounts([]TaskActionability{got}); counts != (ActionabilityCounts{Mine: 1}) {
			t.Fatalf("operator counts = %+v, want Mine=1", counts)
		}

		outsider := ComputeTaskActionability(facts, "outsider")
		if outsider.PrimaryPart != "R1" || outsider.Phase != PhaseBlocked || outsider.Group != GroupOther ||
			outsider.PrimaryAction != "" || outsider.Reason != ReasonMergeBlocked || outsider.ActionScope != ScopeDeskOperator {
			t.Fatalf("unexpected outsider projection: %+v", outsider)
		}
		if counts := SummarizeActionabilityCounts([]TaskActionability{outsider}); counts != (ActionabilityCounts{Other: 1}) {
			t.Fatalf("outsider counts = %+v, want Other=1", counts)
		}
	})

	t.Run("actionable merge_due precedes merge_blocked in same group", func(t *testing.T) {
		facts := TaskActionabilityFacts{
			TaskID: "task-mb-2",
			State:  "merge_due",
			Parts: []PartActionabilityFacts{
				{Part: "R1", State: "accepted", MergeDue: true, MergeBlocked: true, MergeOwner: operator},
				{Part: "R2", State: "accepted", MergeDue: true, MergeBlocked: false, MergeOwner: operator},
			},
		}
		want := ComputeTaskActionability(facts, operator.ID)
		if want.PrimaryPart != "R2" || want.Phase != PhaseMerge || want.Group != GroupMine ||
			want.PrimaryAction != ActionMerge || want.ActionScope != ScopeDeskOperator ||
			!slices.Equal(want.AvailableActions, []ActionabilityAction{ActionMerge}) {
			t.Fatalf("expected actionable R2 ahead of blocked R1: %+v", want)
		}
		if len(want.SecondaryParts) != 1 || want.SecondaryParts[0].Part != "R1" ||
			want.SecondaryParts[0].Group != GroupMine || want.SecondaryParts[0].Phase != PhaseBlocked ||
			want.SecondaryParts[0].Reason != ReasonMergeBlocked || want.SecondaryParts[0].PrimaryAction != "" ||
			want.SecondaryParts[0].ActionScope != ScopeDeskOperator {
			t.Fatalf("unexpected blocked secondary part: %+v", want.SecondaryParts)
		}
		slices.Reverse(facts.Parts)
		if got := ComputeTaskActionability(facts, operator.ID); !reflect.DeepEqual(got, want) {
			t.Fatalf("input order changed merge_blocked fold: %+v", got)
		}
	})

	t.Run("mine merge_blocked precedes other owner merge_due", func(t *testing.T) {
		facts := TaskActionabilityFacts{
			TaskID: "task-mb-3",
			State:  "merge_due",
			Parts: []PartActionabilityFacts{
				{Part: "R1", State: "accepted", MergeDue: true, MergeBlocked: false, MergeOwner: otherOp},
				{Part: "R2", State: "accepted", MergeDue: true, MergeBlocked: true, MergeOwner: operator},
			},
		}
		got := ComputeTaskActionability(facts, operator.ID)
		if got.PrimaryPart != "R2" || got.Group != GroupMine || got.Phase != PhaseBlocked ||
			got.Reason != ReasonMergeBlocked || got.ActionScope != ScopeDeskOperator {
			t.Fatalf("expected operator's blocked merge ahead of other owner's merge_due: %+v", got)
		}
		if len(got.SecondaryParts) != 1 || got.SecondaryParts[0].Part != "R1" || got.SecondaryParts[0].Group != GroupOther {
			t.Fatalf("unexpected secondary parts: %+v", got.SecondaryParts)
		}
	})

	t.Run("open question precedes merge_blocked for operator", func(t *testing.T) {
		facts := TaskActionabilityFacts{
			TaskID:        "task-mb-4",
			State:         "merge_due",
			OpenQuestion:  true,
			QuestionOwner: operator,
			Parts: []PartActionabilityFacts{
				{Part: "R1", State: "accepted", MergeDue: true, MergeBlocked: true, MergeOwner: operator},
			},
		}
		got := ComputeTaskActionability(facts, operator.ID)
		if got.PrimaryPart != "" || got.Phase != PhaseReview || got.Group != GroupMine ||
			got.PrimaryAction != ActionAnswerQuestion || got.ActionScope != ScopeDeskOperator {
			t.Fatalf("expected open question ahead of merge_blocked: %+v", got)
		}
		if len(got.SecondaryParts) != 1 || got.SecondaryParts[0].Part != "R1" ||
			got.SecondaryParts[0].Reason != ReasonMergeBlocked || got.SecondaryParts[0].ActionScope != ScopeDeskOperator {
			t.Fatalf("expected merge_blocked in secondary parts: %+v", got.SecondaryParts)
		}
	})
}
