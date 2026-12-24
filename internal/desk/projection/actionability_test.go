package projection

import (
	"reflect"
	"slices"
	"strconv"
	"testing"
)

func TestTaskActionabilityPlan(t *testing.T) {
	human := ActionabilityOwner{Kind: OwnerHuman, ID: "operator"}
	agent := ActionabilityOwner{Kind: OwnerAgent, ID: "worker"}
	tests := []struct {
		name, state, viewer    string
		phase                  ActionabilityPhase
		group                  ActionabilityGroup
		owner                  ActionabilityOwner
		action                 ActionabilityAction
		available              []ActionabilityAction
		reason, decisionOrigin string
	}{
		{"unplanned", "needs_plan", "worker", PhasePlan, GroupMine, agent, ActionPlan, []ActionabilityAction{ActionPlan}, "plan_due", ""},
		{"plan returned", "plan_return", "worker", PhaseRework, GroupMine, agent, ActionPlan, []ActionabilityAction{ActionPlan}, "plan_returned", "human_direct"},
		{"assigned reviewer", "plan_review", "operator", PhaseReview, GroupMine, human, ActionReviewPlan, []ActionabilityAction{ActionReviewPlan, ActionReturn}, "plan_review_due", ""},
		{"other reviewer", "plan_review", "worker", PhaseReview, GroupOther, human, "", nil, "plan_review_due", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			facts := TaskActionabilityFacts{
				TaskID: "task-1", State: tt.state, Planner: agent, PlanReviewer: human,
				PlanDecisionOrigin: "human_direct",
				Parts:              []PartActionabilityFacts{{Part: "R1", State: "review", Reviewer: agent}},
			}
			got := ComputeTaskActionability(facts, tt.viewer)
			assertActionability(t, got.Actionability, Actionability{
				Phase: tt.phase, Group: tt.group, Owner: tt.owner, PrimaryAction: tt.action,
				AvailableActions: tt.available, Reason: tt.reason, DecisionOrigin: tt.decisionOrigin,
			})
			if got.TaskID != facts.TaskID || got.Lifecycle != LifecycleOpen || got.PrimaryPart != "" || len(got.SecondaryParts) != 0 {
				t.Fatalf("unexpected plan projection: %+v", got)
			}
		})
	}
}

func TestTaskActionabilityPart(t *testing.T) {
	human := ActionabilityOwner{Kind: OwnerHuman, ID: "operator"}
	agent := ActionabilityOwner{Kind: OwnerAgent, ID: "worker"}
	none := ActionabilityOwner{Kind: OwnerNone}
	system := ActionabilityOwner{Kind: OwnerSystem}
	dependency := ActionabilityOwner{Kind: OwnerDependency}
	tests := []struct {
		name, viewer           string
		facts                  PartActionabilityFacts
		phase                  ActionabilityPhase
		group                  ActionabilityGroup
		owner                  ActionabilityOwner
		action                 ActionabilityAction
		available              []ActionabilityAction
		reason, decisionOrigin string
	}{
		{"ready to start", "worker", PartActionabilityFacts{State: "missing", Executor: agent}, PhaseReady, GroupMine, agent, ActionStart, []ActionabilityAction{ActionStart}, "part_ready", ""},
		{"unassigned", "", PartActionabilityFacts{State: "missing"}, PhaseReady, GroupOther, none, "", nil, "part_ready", ""},
		{"active run", "worker", PartActionabilityFacts{State: "missing", Executor: agent, ActiveRun: true}, PhaseRunning, GroupMine, agent, ActionSubmit, []ActionabilityAction{ActionSubmit}, "active_run", ""},
		{"another agent's run", "operator", PartActionabilityFacts{State: "missing", Executor: agent, ActiveRun: true}, PhaseRunning, GroupOther, agent, "", nil, "active_run", ""},
		{"dependency blocked", "worker", PartActionabilityFacts{State: "missing", Executor: agent, ActiveRun: true, DependencyBlocked: true}, PhaseBlocked, GroupOther, dependency, "", nil, "dependency_due", ""},
		{"returned result", "worker", PartActionabilityFacts{State: "returned", Executor: agent, DecisionOrigin: "human_via_assistant"}, PhaseRework, GroupMine, agent, ActionRework, []ActionabilityAction{ActionRework}, "part_rework_due", "human_via_assistant"},
		{"stale result", "worker", PartActionabilityFacts{State: "stale", Executor: agent, DecisionOrigin: "human_direct"}, PhaseRework, GroupMine, agent, ActionRework, []ActionabilityAction{ActionRework}, "part_rework_due", ""},
		{"resubmission", "worker", PartActionabilityFacts{State: "resubmit", Executor: agent}, PhaseRework, GroupMine, agent, ActionRework, []ActionabilityAction{ActionRework}, "part_rework_due", ""},
		{"result review", "operator", PartActionabilityFacts{State: "review", Reviewer: human, ActiveRun: true}, PhaseReview, GroupMine, human, ActionReviewResult, []ActionabilityAction{ActionReviewResult, ActionReturn}, "result_review_due", ""},
		{"critical review", "operator", PartActionabilityFacts{State: "missing", Executor: agent, ActiveRun: true, CriticalStatus: "pending", CriticalReviewer: human}, PhaseReview, GroupMine, human, ActionReviewCritical, []ActionabilityAction{ActionReviewCritical, ActionReturn}, "critical_review_due", ""},
		{"critical review by another actor", "worker", PartActionabilityFacts{State: "missing", Executor: agent, ActiveRun: true, CriticalStatus: "pending", CriticalReviewer: human}, PhaseReview, GroupOther, human, "", nil, "critical_review_due", ""},
		{"critical approval", "worker", PartActionabilityFacts{State: "missing", Executor: agent, CriticalStatus: "approved", CriticalDecisionOrigin: "delegated_auto"}, PhaseReady, GroupMine, agent, ActionStart, []ActionabilityAction{ActionStart}, "part_ready", "delegated_auto"},
		{"critical return blocks run", "worker", PartActionabilityFacts{State: "missing", Executor: agent, CriticalStatus: "returned", ActiveRun: true, CriticalDecisionOrigin: "human_direct"}, PhaseRework, GroupMine, agent, ActionRenewCritical, []ActionabilityAction{ActionRenewCritical}, "critical_returned", "human_direct"},
		{"critical decision obsolete", "worker", PartActionabilityFacts{State: "missing", Executor: agent, CriticalStatus: "renew", CriticalDecisionOrigin: "human_direct"}, PhaseBlocked, GroupMine, agent, ActionRenewCritical, []ActionabilityAction{ActionRenewCritical}, "critical_renewal_due", ""},
		{"critical decision unauthorized", "worker", PartActionabilityFacts{State: "missing", Executor: agent, CriticalStatus: "unauthorized"}, PhaseBlocked, GroupOther, none, "", nil, "critical_unavailable", ""},
		{"accepted waiting for checks", "operator", PartActionabilityFacts{State: "accepted", ChecksDue: true, MergeDue: true, MergeReady: true, MergeOwner: human, DecisionOrigin: "delegated_auto"}, PhaseBlocked, GroupOther, system, "", nil, "checks_due", "delegated_auto"},
		{"accepted waiting for another part", "operator", PartActionabilityFacts{State: "accepted", MergeDue: true, MergeOwner: human}, PhaseBlocked, GroupOther, dependency, "", nil, "task_not_ready_to_merge", ""},
		{"merge mine", "operator", PartActionabilityFacts{State: "accepted", MergeDue: true, MergeReady: true, MergeOwner: human, DecisionOrigin: "human_direct"}, PhaseMerge, GroupMine, human, ActionMerge, []ActionabilityAction{ActionMerge}, "merge_due", "human_direct"},
		{"system merge", "operator", PartActionabilityFacts{State: "accepted", MergeDue: true, MergeReady: true, MergeOwner: ActionabilityOwner{Kind: OwnerSystem, ID: "operator"}}, PhaseMerge, GroupOther, ActionabilityOwner{Kind: OwnerSystem, ID: "operator"}, "", nil, "merge_due", ""},
		{"evidence complete", "operator", PartActionabilityFacts{State: "accepted", DecisionOrigin: "delegated_auto", CriticalDecisionOrigin: "human_direct"}, PhaseDone, GroupPast, none, "", nil, "evidence_complete", "delegated_auto"},
		{"unrecognized state", "worker", PartActionabilityFacts{State: "future", Executor: agent, ActiveRun: true}, PhaseBlocked, GroupOther, none, "", nil, "unknown_part_state", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.facts.Part = "R1"
			got := ComputePartActionability(tt.facts, tt.viewer)
			assertActionability(t, got.Actionability, Actionability{
				Phase: tt.phase, Group: tt.group, Owner: tt.owner, PrimaryAction: tt.action,
				AvailableActions: tt.available, Reason: tt.reason, DecisionOrigin: tt.decisionOrigin,
			})
			if got.Part != "R1" || got.Completion.Accepted != (tt.facts.State == "accepted") {
				t.Fatalf("unexpected part projection: %+v", got)
			}
		})
	}
}

func TestTaskActionabilityFold(t *testing.T) {
	human := ActionabilityOwner{Kind: OwnerHuman, ID: "operator"}
	agent := ActionabilityOwner{Kind: OwnerAgent, ID: "worker"}
	facts := TaskActionabilityFacts{TaskID: "task-1", State: "results_due", Parts: []PartActionabilityFacts{
		{Part: "R10", State: "review", Reviewer: human},
		{Part: "R3", State: "missing", ActiveRun: true, Executor: agent},
		{Part: "R1", State: "accepted", DecisionOrigin: "delegated_auto"},
		{Part: "R2", State: "review", Reviewer: human},
	}}
	original := slices.Clone(facts.Parts)
	want := ComputeTaskActionability(facts, human.ID)
	if want.PrimaryPart != "R2" || want.Group != GroupMine || want.PrimaryAction != ActionReviewResult {
		t.Fatalf("want R2 review as primary, got %+v", want)
	}
	secondaries := want.SecondaryParts
	if len(secondaries) != 3 || secondaries[0].Part != "R10" || secondaries[0].Group != GroupMine ||
		secondaries[1].Part != "R3" || secondaries[1].Group != GroupOther ||
		secondaries[2].Part != "R1" || secondaries[2].DecisionOrigin != "delegated_auto" {
		t.Fatalf("unexpected secondary parts: %+v", secondaries)
	}
	if !slices.Equal(facts.Parts, original) {
		t.Fatalf("input parts were mutated: %+v", facts.Parts)
	}
	slices.Reverse(facts.Parts)
	if got := ComputeTaskActionability(facts, human.ID); !reflect.DeepEqual(got, want) {
		t.Fatalf("input order changed the projection: %+v", got)
	}
	if got := ComputeTaskActionability(facts, "outsider"); got.PrimaryPart != "R2" || got.Group != GroupOther || got.PrimaryAction != "" || len(got.AvailableActions) != 0 {
		t.Fatalf("want other ahead of past for outsider, got %+v", got)
	}
	if got := ComputeTaskActionability(facts, agent.ID); got.PrimaryPart != "R3" || got.Group != GroupMine || got.PrimaryAction != ActionSubmit {
		t.Fatalf("want run ahead of reviews for its holder, got %+v", got)
	}
	facts.State = "evidence_complete"
	facts.Parts = []PartActionabilityFacts{{Part: "R2", State: "accepted"}, {Part: "R1", State: "accepted"}}
	if got := ComputeTaskActionability(facts, human.ID); got.PrimaryPart != "R1" || got.Group != GroupPast || !got.Completion.Accepted {
		t.Fatalf("want done task with R1 primary, got %+v", got)
	}
}

func TestTaskActionabilityClosed(t *testing.T) {
	human := ActionabilityOwner{Kind: OwnerHuman, ID: "operator"}
	for _, lifecycle := range []ActionabilityLifecycle{LifecycleCancelled, LifecycleSuperseded} {
		t.Run(string(lifecycle), func(t *testing.T) {
			facts := TaskActionabilityFacts{
				Lifecycle: lifecycle, State: "results_due",
				Parts: []PartActionabilityFacts{{Part: "R1", State: "review", Reviewer: human}},
			}
			got := ComputeTaskActionability(facts, human.ID)
			assertActionability(t, got.Actionability, Actionability{
				Phase: PhaseDone, Group: GroupPast, Owner: ActionabilityOwner{Kind: OwnerNone}, Reason: string(lifecycle),
			})
			if got.Lifecycle != lifecycle || got.PrimaryPart != "" || len(got.SecondaryParts) != 0 || got.Completion.Accepted {
				t.Fatalf("closed task exposed open work: %+v", got)
			}
		})
	}
}

func TestTaskActionabilityCompletion(t *testing.T) {
	human := ActionabilityOwner{Kind: OwnerHuman, ID: "operator"}
	facts := TaskActionabilityFacts{
		State: "checks_due",
		Parts: []PartActionabilityFacts{
			{Part: "R1", State: "accepted", MergeDue: true, MergeOwner: human, DecisionOrigin: "delegated_auto"},
			{Part: "R2", State: "accepted", ChecksDue: true},
		},
	}
	got := ComputeTaskActionability(facts, human.ID)
	if got.Phase != PhaseBlocked || got.Group != GroupOther || got.Completion != (ActionabilityCompletion{Accepted: true}) {
		t.Fatalf("accepted task still waiting on checks: %+v", got)
	}
	facts.State = "merge_due"
	facts.Parts[1].ChecksDue = false
	got = ComputeTaskActionability(facts, human.ID)
	if got.Phase != PhaseMerge || got.Group != GroupMine || got.DecisionOrigin != "delegated_auto" ||
		got.Completion != (ActionabilityCompletion{Accepted: true}) {
		t.Fatalf("accepted task still waiting on merge: %+v", got)
	}
	facts.State = "evidence_complete"
	facts.Parts[0].MergeDue = false
	facts.Parts[0].MergeVerified = true
	facts.MergeVerified = true
	got = ComputeTaskActionability(facts, human.ID)
	if got.Phase != PhaseDone || got.Group != GroupPast ||
		got.Completion != (ActionabilityCompletion{Accepted: true, MergeVerified: true}) {
		t.Fatalf("merge proof must leave deployment unconfirmed: %+v", got)
	}
	part := ComputePartActionability(facts.Parts[0], human.ID)
	if part.Completion != got.Completion {
		t.Fatalf("unexpected part merge proof: %+v", part.Completion)
	}
	facts.DeploymentConfirmed = true
	facts.Parts[0].DeploymentConfirmed = true
	got = ComputeTaskActionability(facts, human.ID)
	part = ComputePartActionability(facts.Parts[0], human.ID)
	want := ActionabilityCompletion{Accepted: true, MergeVerified: true, DeploymentConfirmed: true}
	if got.Completion != want || part.Completion != want {
		t.Fatalf("release evidence must be reflected explicitly, task=%+v part=%+v", got.Completion, part.Completion)
	}
}

func TestTaskActionabilityIncompleteFacts(t *testing.T) {
	tests := []struct {
		state  string
		phase  ActionabilityPhase
		group  ActionabilityGroup
		reason string
	}{
		{"evidence_complete", PhaseDone, GroupPast, "evidence_complete"},
		{"checks_due", PhaseBlocked, GroupOther, "checks_due"},
		{"merge_due", PhaseBlocked, GroupOther, "part_facts_missing"},
		{"results_due", PhaseBlocked, GroupOther, "part_facts_missing"},
		{"future", PhaseBlocked, GroupOther, "unknown_task_state"},
	}
	for _, tt := range tests {
		t.Run(tt.state, func(t *testing.T) {
			got := ComputeTaskActionability(TaskActionabilityFacts{State: tt.state}, "operator")
			if got.Phase != tt.phase || got.Group != tt.group || got.Reason != tt.reason || got.PrimaryAction != "" {
				t.Fatalf("unexpected task without parts: %+v", got)
			}
		})
	}
}

func TestTaskActionabilityCounts(t *testing.T) {
	if got := SummarizeActionabilityCounts(nil); got != (ActionabilityCounts{}) {
		t.Fatalf("empty counts = %+v", got)
	}
	human := ActionabilityOwner{Kind: OwnerHuman, ID: "operator"}
	open := TaskActionabilityFacts{State: "results_due", Parts: []PartActionabilityFacts{
		{Part: "R1", State: "review", Reviewer: human},
		{Part: "R2", State: "review", Reviewer: human},
	}}
	closed := open
	closed.Lifecycle = LifecycleCancelled
	tasks := []TaskActionability{
		ComputeTaskActionability(open, human.ID),
		ComputeTaskActionability(open, "outsider"),
	}
	for i := 0; i < 50; i++ {
		closed.TaskID = "closed-" + strconv.Itoa(i)
		tasks = append(tasks, ComputeTaskActionability(closed, human.ID))
	}
	if got := SummarizeActionabilityCounts(tasks); got != (ActionabilityCounts{Mine: 1, Other: 1, Past: 50}) {
		t.Fatalf("mixed counts = %+v", got)
	}
	tasks = tasks[:0]
	for i := 0; i < 51; i++ {
		open.TaskID = "open-" + strconv.Itoa(i)
		tasks = append(tasks, ComputeTaskActionability(open, human.ID))
	}
	if got := SummarizeActionabilityCounts(tasks); got != (ActionabilityCounts{Mine: 51}) {
		t.Fatalf("unpaginated counts = %+v", got)
	}
}

func TestTaskActionabilityOpenQuestion(t *testing.T) {
	human := ActionabilityOwner{Kind: OwnerHuman, ID: "operator"}
	agent := ActionabilityOwner{Kind: OwnerAgent, ID: "worker"}

	// Active run held by agent + open question for operator.
	activeRunFacts := TaskActionabilityFacts{
		TaskID: "task-q1", State: "results_due", Planner: human, PlanReviewer: human,
		OpenQuestion: true, QuestionOwner: human,
		Parts: []PartActionabilityFacts{{Part: "R1", State: "missing", ActiveRun: true, Executor: agent}},
	}
	got := ComputeTaskActionability(activeRunFacts, human.ID)
	assertActionability(t, got.Actionability, Actionability{
		Phase: PhaseReview, Group: GroupMine, Owner: human, PrimaryAction: ActionAnswerQuestion,
		AvailableActions: []ActionabilityAction{ActionAnswerQuestion}, Reason: "question_due",
	})
	if got.PrimaryPart != "" || len(got.SecondaryParts) != 1 || got.SecondaryParts[0].Part != "R1" {
		t.Fatalf("expected task-level question with R1 in secondary parts: %+v", got)
	}
	if w := ComputeTaskActionability(activeRunFacts, agent.ID); w.PrimaryPart != "R1" || w.Group != GroupMine || w.PrimaryAction != ActionSubmit || w.Reason != "active_run" {
		t.Fatalf("active run holder should keep active_run as primary: %+v", w)
	}
	if o := ComputeTaskActionability(activeRunFacts, "outsider"); o.PrimaryPart != "" || o.Group != GroupOther || o.Phase != PhaseReview || o.PrimaryAction != "" || o.Reason != "question_due" {
		t.Fatalf("outsider should see question_due as group=other: %+v", o)
	}

	// Ready part owned by operator + open question: question_due precedes part_ready.
	readyFacts := TaskActionabilityFacts{
		TaskID: "task-q2", State: "results_due", Planner: human, PlanReviewer: human,
		OpenQuestion: true,
		Parts:        []PartActionabilityFacts{{Part: "R1", State: "missing", Executor: human}},
	}
	got = ComputeTaskActionability(readyFacts, human.ID)
	assertActionability(t, got.Actionability, Actionability{
		Phase: PhaseReview, Group: GroupMine, Owner: human, PrimaryAction: ActionAnswerQuestion,
		AvailableActions: []ActionabilityAction{ActionAnswerQuestion, ActionStart}, Reason: "question_due",
	})
	if got.PrimaryPart != "" || len(got.SecondaryParts) != 1 || got.SecondaryParts[0].Reason != "part_ready" {
		t.Fatalf("expected question_due ahead of part_ready: %+v", got)
	}

	// Existing review in same group stays primary while keeping answer_question available.
	reviewFacts := TaskActionabilityFacts{
		TaskID: "task-q3", State: "results_due", Planner: human, PlanReviewer: human,
		OpenQuestion: true, QuestionOwner: human,
		Parts: []PartActionabilityFacts{{Part: "R1", State: "review", Reviewer: human}},
	}
	got = ComputeTaskActionability(reviewFacts, human.ID)
	assertActionability(t, got.Actionability, Actionability{
		Phase: PhaseReview, Group: GroupMine, Owner: human, PrimaryAction: ActionReviewResult,
		AvailableActions: []ActionabilityAction{ActionReviewResult, ActionReturn, ActionAnswerQuestion}, Reason: "result_review_due",
	})

	// Unplanned task with open question prioritizes question_due over plan_due.
	planFacts := TaskActionabilityFacts{
		TaskID: "task-q4", State: "needs_plan", Planner: human, OpenQuestion: true,
	}
	got = ComputeTaskActionability(planFacts, human.ID)
	assertActionability(t, got.Actionability, Actionability{
		Phase: PhaseReview, Group: GroupMine, Owner: human, PrimaryAction: ActionAnswerQuestion,
		AvailableActions: []ActionabilityAction{ActionAnswerQuestion, ActionPlan}, Reason: "question_due",
	})

	// Completed or closed tasks are not reopened by an open question.
	doneFacts := TaskActionabilityFacts{
		TaskID: "task-q5", State: "evidence_complete", Planner: human, OpenQuestion: true,
		Parts: []PartActionabilityFacts{{Part: "R1", State: "accepted"}},
	}
	if d := ComputeTaskActionability(doneFacts, human.ID); d.Phase != PhaseDone || d.Group != GroupPast || d.Reason != "evidence_complete" {
		t.Fatalf("completed task must stay done: %+v", d)
	}
	doneFacts.Lifecycle = LifecycleCancelled
	doneFacts.State = "results_due"
	if c := ComputeTaskActionability(doneFacts, human.ID); c.Phase != PhaseDone || c.Group != GroupPast || c.Reason != "cancelled" {
		t.Fatalf("closed task must stay cancelled: %+v", c)
	}
}

func assertActionability(t *testing.T, got, want Actionability) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("actionability = %+v, want %+v", got, want)
	}
}
