package projection

import (
	"encoding/json"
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
		scope                  ActionabilityScope
	}{
		{"unplanned", "needs_plan", "worker", PhasePlan, GroupMine, agent, ActionPlan, []ActionabilityAction{ActionPlan}, "plan_due", "", ScopeAgentWorker},
		{"plan returned", "plan_return", "worker", PhaseRework, GroupMine, agent, ActionPlan, []ActionabilityAction{ActionPlan}, "plan_returned", "human_direct", ScopeAgentWorker},
		{"assigned reviewer", "plan_review", "operator", PhaseReview, GroupMine, human, ActionReviewPlan, []ActionabilityAction{ActionReviewPlan, ActionReturn}, "plan_review_due", "", ScopeDeskOperator},
		{"other reviewer", "plan_review", "worker", PhaseReview, GroupOther, human, "", nil, "plan_review_due", "", ""},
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
				ActionScope: tt.scope,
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
		scope                  ActionabilityScope
	}{
		{"ready to start", "worker", PartActionabilityFacts{State: "missing", Executor: agent}, PhaseReady, GroupMine, agent, ActionStart, []ActionabilityAction{ActionStart}, "part_ready", "", ScopeAgentWorker},
		{"unassigned", "", PartActionabilityFacts{State: "missing"}, PhaseReady, GroupOther, none, "", nil, "part_ready", "", ""},
		{"active run", "worker", PartActionabilityFacts{State: "missing", Executor: agent, ActiveRun: true}, PhaseRunning, GroupMine, agent, ActionSubmit, []ActionabilityAction{ActionSubmit}, "active_run", "", ScopeAgentWorker},
		{"another agent's run", "operator", PartActionabilityFacts{State: "missing", Executor: agent, ActiveRun: true}, PhaseRunning, GroupOther, agent, "", nil, "active_run", "", ""},
		{"dependency blocked", "worker", PartActionabilityFacts{State: "missing", Executor: agent, ActiveRun: true, DependencyBlocked: true}, PhaseBlocked, GroupOther, dependency, "", nil, "dependency_due", "", ""},
		{"returned result", "worker", PartActionabilityFacts{State: "returned", Executor: agent, DecisionOrigin: "human_via_assistant"}, PhaseRework, GroupMine, agent, ActionRework, []ActionabilityAction{ActionRework}, "part_rework_due", "human_via_assistant", ScopeAgentWorker},
		{"stale result", "worker", PartActionabilityFacts{State: "stale", Executor: agent, DecisionOrigin: "human_direct"}, PhaseRework, GroupMine, agent, ActionRework, []ActionabilityAction{ActionRework}, "part_rework_due", "", ScopeAgentWorker},
		{"resubmission", "worker", PartActionabilityFacts{State: "resubmit", Executor: agent}, PhaseRework, GroupMine, agent, ActionRework, []ActionabilityAction{ActionRework}, "part_rework_due", "", ScopeAgentWorker},
		{"result review", "operator", PartActionabilityFacts{State: "review", Reviewer: human, ActiveRun: true}, PhaseReview, GroupMine, human, ActionReviewResult, []ActionabilityAction{ActionReviewResult, ActionReturn}, "result_review_due", "", ScopeDeskOperator},
		{"critical review", "operator", PartActionabilityFacts{State: "missing", Executor: agent, ActiveRun: true, CriticalStatus: "pending", CriticalReviewer: human}, PhaseReview, GroupMine, human, ActionReviewCritical, []ActionabilityAction{ActionReviewCritical, ActionReturn}, "critical_review_due", "", ScopeDeskOperator},
		{"critical review by another actor", "worker", PartActionabilityFacts{State: "missing", Executor: agent, ActiveRun: true, CriticalStatus: "pending", CriticalReviewer: human}, PhaseReview, GroupOther, human, "", nil, "critical_review_due", "", ""},
		{"critical approval", "worker", PartActionabilityFacts{State: "missing", Executor: agent, CriticalStatus: "approved", CriticalDecisionOrigin: "delegated_auto"}, PhaseReady, GroupMine, agent, ActionStart, []ActionabilityAction{ActionStart}, "part_ready", "delegated_auto", ScopeAgentWorker},
		{"critical return blocks run", "worker", PartActionabilityFacts{State: "missing", Executor: agent, CriticalStatus: "returned", ActiveRun: true, CriticalDecisionOrigin: "human_direct"}, PhaseRework, GroupMine, agent, ActionRenewCritical, []ActionabilityAction{ActionRenewCritical}, "critical_returned", "human_direct", ScopeDeskOperator},
		{"critical decision obsolete", "worker", PartActionabilityFacts{State: "missing", Executor: agent, CriticalStatus: "renew", CriticalDecisionOrigin: "human_direct"}, PhaseBlocked, GroupMine, agent, ActionRenewCritical, []ActionabilityAction{ActionRenewCritical}, "critical_renewal_due", "", ScopeDeskOperator},
		{"critical decision unauthorized", "worker", PartActionabilityFacts{State: "missing", Executor: agent, CriticalStatus: "unauthorized"}, PhaseBlocked, GroupOther, none, "", nil, "critical_unavailable", "", ""},
		{"accepted waiting for checks", "operator", PartActionabilityFacts{State: "accepted", ChecksDue: true, MergeDue: true, MergeReady: true, MergeBlocked: true, MergeOwner: human, DecisionOrigin: "delegated_auto"}, PhaseBlocked, GroupOther, system, "", nil, "checks_due", "delegated_auto", ""},
		{"accepted waiting for another part", "operator", PartActionabilityFacts{State: "accepted", MergeDue: true, MergeBlocked: true, MergeOwner: human}, PhaseBlocked, GroupOther, dependency, "", nil, "task_not_ready_to_merge", "", ""},
		{"merge blocked mine", "operator", PartActionabilityFacts{State: "accepted", MergeDue: true, MergeReady: true, MergeBlocked: true, MergeOwner: human, DecisionOrigin: "human_direct"}, PhaseBlocked, GroupMine, human, "", nil, ReasonMergeBlocked, "human_direct", ScopeDeskOperator},
		{"merge blocked other viewer", "outsider", PartActionabilityFacts{State: "accepted", MergeDue: true, MergeReady: true, MergeBlocked: true, MergeOwner: human, DecisionOrigin: "human_direct"}, PhaseBlocked, GroupOther, human, "", nil, ReasonMergeBlocked, "human_direct", ScopeDeskOperator},
		{"merge blocked system owner", "operator", PartActionabilityFacts{State: "accepted", MergeDue: true, MergeReady: true, MergeBlocked: true, MergeOwner: ActionabilityOwner{Kind: OwnerSystem, ID: "operator"}}, PhaseBlocked, GroupOther, ActionabilityOwner{Kind: OwnerSystem, ID: "operator"}, "", nil, ReasonMergeBlocked, "", ScopeDeskOperator},
		{"merge mine", "operator", PartActionabilityFacts{State: "accepted", MergeDue: true, MergeReady: true, MergeOwner: human, DecisionOrigin: "human_direct"}, PhaseMerge, GroupMine, human, ActionMerge, []ActionabilityAction{ActionMerge}, "merge_due", "human_direct", ScopeDeskOperator},
		{"system merge", "operator", PartActionabilityFacts{State: "accepted", MergeDue: true, MergeReady: true, MergeOwner: ActionabilityOwner{Kind: OwnerSystem, ID: "operator"}}, PhaseMerge, GroupOther, ActionabilityOwner{Kind: OwnerSystem, ID: "operator"}, "", nil, "merge_due", "", ""},
		{"evidence complete", "operator", PartActionabilityFacts{State: "accepted", MergeBlocked: true, DecisionOrigin: "delegated_auto", CriticalDecisionOrigin: "human_direct"}, PhaseDone, GroupPast, none, "", nil, "evidence_complete", "delegated_auto", ""},
		{"unrecognized state", "worker", PartActionabilityFacts{State: "future", Executor: agent, ActiveRun: true}, PhaseBlocked, GroupOther, none, "", nil, "unknown_part_state", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.facts.Part = "R1"
			got := ComputePartActionability(tt.facts, tt.viewer)
			assertActionability(t, got.Actionability, Actionability{
				Phase: tt.phase, Group: tt.group, Owner: tt.owner, PrimaryAction: tt.action,
				AvailableActions: tt.available, Reason: tt.reason, DecisionOrigin: tt.decisionOrigin,
				ActionScope: tt.scope,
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
		ActionScope: ScopeDeskOperator,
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
		ActionScope: ScopeDeskOperator,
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
		ActionScope: ScopeDeskOperator,
	})

	// Unplanned task with open question prioritizes question_due over plan_due.
	planFacts := TaskActionabilityFacts{
		TaskID: "task-q4", State: "needs_plan", Planner: human, OpenQuestion: true,
	}
	got = ComputeTaskActionability(planFacts, human.ID)
	assertActionability(t, got.Actionability, Actionability{
		Phase: PhaseReview, Group: GroupMine, Owner: human, PrimaryAction: ActionAnswerQuestion,
		AvailableActions: []ActionabilityAction{ActionAnswerQuestion, ActionPlan}, Reason: "question_due",
		ActionScope: ScopeDeskOperator,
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

func TestActionScopeFor(t *testing.T) {
	tests := []struct {
		action ActionabilityAction
		want   ActionabilityScope
	}{
		{ActionReviewPlan, ScopeDeskOperator},
		{ActionReviewResult, ScopeDeskOperator},
		{ActionReviewCritical, ScopeDeskOperator},
		{ActionAnswerQuestion, ScopeDeskOperator},
		{ActionMerge, ScopeDeskOperator},
		{ActionReturn, ScopeDeskOperator},
		{ActionRenewCritical, ScopeDeskOperator},
		{ActionPlan, ScopeAgentWorker},
		{ActionStart, ScopeAgentWorker},
		{ActionSubmit, ScopeAgentWorker},
		{ActionRework, ScopeAgentWorker},
		{"", ""},
		{ActionabilityAction("unknown"), ""},
	}
	for _, tt := range tests {
		if got := ActionScopeFor(tt.action); got != tt.want {
			t.Errorf("ActionScopeFor(%q) = %q, want %q", tt.action, got, tt.want)
		}
	}
}

func TestTaskActionabilityActionScopeJSON(t *testing.T) {
	human := ActionabilityOwner{Kind: OwnerHuman, ID: "operator"}
	agent := ActionabilityOwner{Kind: OwnerAgent, ID: "worker"}
	tests := []struct {
		name      string
		facts     TaskActionabilityFacts
		viewer    string
		wantScope string
		present   bool
	}{
		{"plan_due", TaskActionabilityFacts{TaskID: "t1", State: "needs_plan", Planner: agent}, "worker", "agent_worker", true},
		{"plan_returned", TaskActionabilityFacts{TaskID: "t2", State: "plan_return", Planner: agent}, "worker", "agent_worker", true},
		{"plan_review_due", TaskActionabilityFacts{TaskID: "t3", State: "plan_review", PlanReviewer: human}, "operator", "desk_operator", true},
		{"plan_review_other", TaskActionabilityFacts{TaskID: "t4", State: "plan_review", PlanReviewer: human}, "worker", "", false},
		{"part_ready", TaskActionabilityFacts{TaskID: "t5", State: "results_due", Parts: []PartActionabilityFacts{{Part: "R1", State: "missing", Executor: agent}}}, "worker", "agent_worker", true},
		{"active_run", TaskActionabilityFacts{TaskID: "t6", State: "results_due", Parts: []PartActionabilityFacts{{Part: "R1", State: "missing", ActiveRun: true, Executor: agent}}}, "worker", "agent_worker", true},
		{"part_rework_due", TaskActionabilityFacts{TaskID: "t7", State: "results_due", Parts: []PartActionabilityFacts{{Part: "R1", State: "returned", Executor: agent}}}, "worker", "agent_worker", true},
		{"result_review_due", TaskActionabilityFacts{TaskID: "t8", State: "results_due", Parts: []PartActionabilityFacts{{Part: "R1", State: "review", Reviewer: human}}}, "operator", "desk_operator", true},
		{"critical_review_due", TaskActionabilityFacts{TaskID: "t9", State: "results_due", Parts: []PartActionabilityFacts{{Part: "R1", State: "missing", CriticalStatus: "pending", CriticalReviewer: human}}}, "operator", "desk_operator", true},
		{"critical_returned", TaskActionabilityFacts{TaskID: "t10", State: "results_due", Parts: []PartActionabilityFacts{{Part: "R1", State: "missing", CriticalStatus: "returned", Executor: agent}}}, "worker", "desk_operator", true},
		{"critical_renewal_due", TaskActionabilityFacts{TaskID: "t11", State: "results_due", Parts: []PartActionabilityFacts{{Part: "R1", State: "missing", CriticalStatus: "renew", Executor: agent}}}, "worker", "desk_operator", true},
		{"question_due", TaskActionabilityFacts{TaskID: "t12", State: "needs_plan", Planner: human, OpenQuestion: true}, "operator", "desk_operator", true},
		{"merge_due", TaskActionabilityFacts{TaskID: "t13", State: "merge_due", Parts: []PartActionabilityFacts{{Part: "R1", State: "accepted", MergeDue: true, MergeOwner: human}}}, "operator", "desk_operator", true},
		{"merge_blocked_mine", TaskActionabilityFacts{TaskID: "t14", State: "merge_due", Parts: []PartActionabilityFacts{{Part: "R1", State: "accepted", MergeDue: true, MergeBlocked: true, MergeOwner: human}}}, "operator", "desk_operator", true},
		{"merge_blocked_other", TaskActionabilityFacts{TaskID: "t15", State: "merge_due", Parts: []PartActionabilityFacts{{Part: "R1", State: "accepted", MergeDue: true, MergeBlocked: true, MergeOwner: human}}}, "outsider", "desk_operator", true},
		{"checks_due", TaskActionabilityFacts{TaskID: "t16", State: "checks_due", Parts: []PartActionabilityFacts{{Part: "R1", State: "accepted", ChecksDue: true}}}, "operator", "", false},
		{"dependency_due", TaskActionabilityFacts{TaskID: "t17", State: "results_due", Parts: []PartActionabilityFacts{{Part: "R1", State: "missing", DependencyBlocked: true, Executor: agent}}}, "worker", "", false},
		{"evidence_complete", TaskActionabilityFacts{TaskID: "t18", State: "evidence_complete", Parts: []PartActionabilityFacts{{Part: "R1", State: "accepted"}}}, "operator", "", false},
		{"cancelled", TaskActionabilityFacts{TaskID: "t19", Lifecycle: LifecycleCancelled, State: "results_due"}, "operator", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ComputeTaskActionability(tt.facts, tt.viewer)
			raw, err := json.Marshal(got)
			if err != nil {
				t.Fatalf("json.Marshal failed: %v", err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("json.Unmarshal failed: %v", err)
			}
			val, ok := decoded["action_scope"]
			if ok != tt.present {
				t.Fatalf("json action_scope present=%v (val=%v), want present=%v; json=%s", ok, val, tt.present, raw)
			}
			if tt.present && val != tt.wantScope {
				t.Fatalf("json action_scope = %v, want %q; json=%s", val, tt.wantScope, raw)
			}
		})
	}
}

func assertActionability(t *testing.T, got, want Actionability) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("actionability = %+v, want %+v", got, want)
	}
}

func TestApplyScheduleWaitingOverlay(t *testing.T) {
	t.Parallel()

	agent := ActionabilityOwner{Kind: OwnerAgent, ID: "worker"}
	human := ActionabilityOwner{Kind: OwnerHuman, ID: "operator"}

	page := TaskActionabilityPage{
		Counts: ActionabilityCounts{Mine: 2, Other: 6, Past: 1},
		Tasks: []TaskActionability{
			{
				TaskID: "t-deadlock", Code: "VRN-101", Lifecycle: LifecycleOpen, PrimaryPart: "R2",
				Actionability: Actionability{
					Phase: PhaseReady, Group: GroupOther, Owner: agent,
					PrimaryAction: ActionStart, AvailableActions: []ActionabilityAction{ActionStart},
					Reason: "part_ready", ActionScope: ScopeAgentWorker,
				},
			},
			{
				TaskID: "t-pending", Code: "VRN-102", Lifecycle: LifecycleOpen, PrimaryPart: "R1",
				Actionability: Actionability{Phase: PhaseReady, Group: GroupOther, Owner: agent, Reason: "part_ready"},
			},
			{
				TaskID: "t-conflict", Code: "VRN-103", Lifecycle: LifecycleOpen, PrimaryPart: "R1",
				Actionability: Actionability{Phase: PhaseReady, Group: GroupOther, Owner: agent, Reason: "part_ready"},
			},
			{
				TaskID: "t-running", Code: "VRN-104", Lifecycle: LifecycleOpen, PrimaryPart: "R1",
				Actionability: Actionability{Phase: PhaseRunning, Group: GroupMine, Owner: agent, PrimaryAction: ActionSubmit, Reason: "active_run", ActionScope: ScopeAgentWorker},
			},
			{
				TaskID: "t-review", Code: "VRN-105", Lifecycle: LifecycleOpen, PrimaryPart: "R1",
				Actionability: Actionability{Phase: PhaseReview, Group: GroupMine, Owner: human, PrimaryAction: ActionReviewResult, Reason: "result_review_due", ActionScope: ScopeDeskOperator},
			},
			{
				TaskID: "t-merge", Code: "VRN-106", Lifecycle: LifecycleOpen, PrimaryPart: "R1",
				Actionability: Actionability{Phase: PhaseMerge, Group: GroupOther, Owner: human, Reason: "merge_due"},
			},
			{
				TaskID: "t-rework", Code: "VRN-107", Lifecycle: LifecycleOpen, PrimaryPart: "R1",
				Actionability: Actionability{Phase: PhaseRework, Group: GroupOther, Owner: agent, Reason: "part_rework_due"},
			},
			{
				TaskID: "t-blocked", Code: "VRN-108", Lifecycle: LifecycleOpen, PrimaryPart: "R1",
				Actionability: Actionability{Phase: PhaseBlocked, Group: GroupOther, Owner: ActionabilityOwner{Kind: OwnerDependency}, Reason: "dependency_due"},
			},
			{
				TaskID: "t-done", Code: "VRN-109", Lifecycle: LifecycleCancelled, PrimaryPart: "",
				Actionability: Actionability{Phase: PhaseDone, Group: GroupPast, Owner: ActionabilityOwner{Kind: OwnerNone}, Reason: "cancelled"},
			},
		},
	}

	blockers := []ScheduleWaitingBlocker{
		// VRN-101 has both path_conflict and deadlock on R2; deadlock must win.
		{Task: "VRN-101", Part: "R2", Reason: ReasonSchedulePathConflict, BlockedByTask: "VRN-999", BlockedByPart: "R1", Hint: "conflict hint"},
		{Task: "VRN-101", Part: "R2", Reason: ReasonScheduleDeadlock, BlockedByTask: "VRN-200", BlockedByPart: "R1", Hint: "deadlock hint"},
		// Mismatched part on VRN-102 must be ignored in favor of matching R1 blocker.
		{Task: "VRN-102", Part: "R9", Reason: ReasonScheduleDeadlock, BlockedByTask: "VRN-888", BlockedByPart: "R1", Hint: "wrong part"},
		{Task: "VRN-102", Part: "R1", Reason: ReasonSchedulePendingResult, BlockedByTask: "VRN-201", BlockedByPart: "R1", Hint: "pending hint"},
		// Empty blocker part matches any ready primary part.
		{Task: "VRN-103", Part: "", Reason: ReasonSchedulePathConflict, BlockedByTask: "VRN-202", BlockedByPart: "R3", Hint: "path conflict hint"},
		// Blockers for non-ready tasks must be ignored.
		{Task: "VRN-104", Part: "R1", Reason: ReasonScheduleDeadlock, BlockedByTask: "VRN-200", BlockedByPart: "R1", Hint: "ignored"},
		{Task: "VRN-105", Part: "R1", Reason: ReasonScheduleDeadlock, BlockedByTask: "VRN-200", BlockedByPart: "R1", Hint: "ignored"},
		{Task: "VRN-106", Part: "R1", Reason: ReasonScheduleDeadlock, BlockedByTask: "VRN-200", BlockedByPart: "R1", Hint: "ignored"},
		{Task: "VRN-107", Part: "R1", Reason: ReasonScheduleDeadlock, BlockedByTask: "VRN-200", BlockedByPart: "R1", Hint: "ignored"},
		{Task: "VRN-108", Part: "R1", Reason: ReasonScheduleDeadlock, BlockedByTask: "VRN-200", BlockedByPart: "R1", Hint: "ignored"},
		{Task: "VRN-109", Part: "", Reason: ReasonScheduleDeadlock, BlockedByTask: "VRN-200", BlockedByPart: "R1", Hint: "ignored"},
	}

	got := ApplyScheduleWaitingOverlay(page, blockers)

	// Input page must not be mutated and counts must remain unchanged.
	if page.Tasks[0].Phase != PhaseReady || page.Tasks[0].Reason != "part_ready" {
		t.Fatalf("input page was mutated: %+v", page.Tasks[0])
	}
	if got.Counts != page.Counts {
		t.Fatalf("counts changed from %+v to %+v", page.Counts, got.Counts)
	}

	byCode := make(map[string]TaskActionability, len(got.Tasks))
	for _, task := range got.Tasks {
		byCode[task.Code] = task
	}

	assertActionability(t, byCode["VRN-101"].Actionability, Actionability{
		Phase: PhaseBlocked, Group: GroupOther, Owner: agent,
		Reason: ReasonScheduleDeadlock, BlockedByTask: "VRN-200", BlockedByPart: "R1", BlockedHint: "deadlock hint",
	})
	assertActionability(t, byCode["VRN-102"].Actionability, Actionability{
		Phase: PhaseBlocked, Group: GroupOther, Owner: agent,
		Reason: ReasonSchedulePendingResult, BlockedByTask: "VRN-201", BlockedByPart: "R1", BlockedHint: "pending hint",
	})
	assertActionability(t, byCode["VRN-103"].Actionability, Actionability{
		Phase: PhaseBlocked, Group: GroupOther, Owner: agent,
		Reason: ReasonSchedulePathConflict, BlockedByTask: "VRN-202", BlockedByPart: "R3", BlockedHint: "path conflict hint",
	})

	for idx, code := range []string{"VRN-104", "VRN-105", "VRN-106", "VRN-107", "VRN-108", "VRN-109"} {
		if !reflect.DeepEqual(byCode[code], page.Tasks[idx+3]) {
			t.Fatalf("non-ready task %s was modified: got=%+v want=%+v", code, byCode[code], page.Tasks[idx+3])
		}
	}

	raw, err := json.Marshal(byCode["VRN-101"])
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}
	if decoded["blocked_by_task"] != "VRN-200" || decoded["blocked_by_part"] != "R1" || decoded["blocked_hint"] != "deadlock hint" {
		t.Fatalf("unexpected JSON overlay fields: %s", raw)
	}
}

func TestActionabilityScheduleWaitingOverlayMovesMineToOther(t *testing.T) {
	t.Parallel()

	agent := ActionabilityOwner{Kind: OwnerAgent, ID: "worker"}
	human := ActionabilityOwner{Kind: OwnerHuman, ID: "operator"}

	minePage := TaskActionabilityPage{
		Counts: ActionabilityCounts{Mine: 5, Other: 2, Past: 1},
		Tasks: []TaskActionability{
			{
				TaskID: "t-mine-blocked", Code: "VRN-301", Lifecycle: LifecycleOpen, PrimaryPart: "R1",
				Actionability: Actionability{
					Phase: PhaseReady, Group: GroupMine, Owner: agent,
					PrimaryAction: ActionStart, AvailableActions: []ActionabilityAction{ActionStart},
					Reason: "part_ready", ActionScope: ScopeAgentWorker,
				},
			},
			{
				TaskID: "t-mine-review", Code: "VRN-302", Lifecycle: LifecycleOpen, PrimaryPart: "R1",
				Actionability: Actionability{
					Phase: PhaseReview, Group: GroupMine, Owner: human,
					PrimaryAction: ActionReviewResult, AvailableActions: []ActionabilityAction{ActionReviewResult, ActionReturn},
					Reason: "result_review_due", ActionScope: ScopeDeskOperator,
				},
			},
		},
	}
	mineBlockers := []ScheduleWaitingBlocker{
		{Task: "VRN-301", Part: "R1", Reason: ReasonSchedulePendingResult, BlockedByTask: "VRN-400", BlockedByPart: "R1", Hint: "waiting merge"},
	}

	updated := ApplyScheduleWaitingOverlay(minePage, mineBlockers)
	if minePage.Tasks[0].Group != GroupMine {
		t.Fatalf("input mine page was mutated: %+v", minePage.Tasks[0])
	}
	assertActionability(t, updated.Tasks[0].Actionability, Actionability{
		Phase: PhaseBlocked, Group: GroupOther, Owner: agent,
		Reason: ReasonSchedulePendingResult, BlockedByTask: "VRN-400", BlockedByPart: "R1", BlockedHint: "waiting merge",
	})
	if !reflect.DeepEqual(updated.Tasks[1], minePage.Tasks[1]) {
		t.Fatalf("unblocked mine task was modified: got=%+v want=%+v", updated.Tasks[1], minePage.Tasks[1])
	}
	if want := (ActionabilityCounts{Mine: 4, Other: 3, Past: 1}); updated.Counts != want {
		t.Fatalf("counts = %+v, want %+v", updated.Counts, want)
	}
}
