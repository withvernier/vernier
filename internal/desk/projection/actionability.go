package projection

import (
	"cmp"
	"slices"
)

type ActionabilityLifecycle string

const (
	LifecycleOpen       ActionabilityLifecycle = "open"
	LifecycleCancelled  ActionabilityLifecycle = "cancelled"
	LifecycleSuperseded ActionabilityLifecycle = "superseded"
)

type ActionabilityPhase string

const (
	PhasePlan    ActionabilityPhase = "plan"
	PhaseReview  ActionabilityPhase = "review"
	PhaseRunning ActionabilityPhase = "running"
	PhaseRework  ActionabilityPhase = "rework"
	PhaseReady   ActionabilityPhase = "ready"
	PhaseMerge   ActionabilityPhase = "merge"
	PhaseBlocked ActionabilityPhase = "blocked"
	PhaseDone    ActionabilityPhase = "done"
)

type ActionabilityGroup string

const (
	GroupMine  ActionabilityGroup = "mine"
	GroupOther ActionabilityGroup = "other"
	GroupPast  ActionabilityGroup = "past"
)

type ActionabilityOwnerKind string

const (
	OwnerHuman      ActionabilityOwnerKind = "human"
	OwnerAgent      ActionabilityOwnerKind = "agent"
	OwnerSystem     ActionabilityOwnerKind = "system"
	OwnerDependency ActionabilityOwnerKind = "dependency"
	OwnerNone       ActionabilityOwnerKind = "none"
)

type ActionabilityOwner struct {
	Kind ActionabilityOwnerKind `json:"kind"`
	ID   string                 `json:"id,omitempty"`
}

type ActionabilityAction string

const (
	ActionPlan           ActionabilityAction = "plan"
	ActionReviewPlan     ActionabilityAction = "review_plan"
	ActionReviewResult   ActionabilityAction = "review_result"
	ActionReviewCritical ActionabilityAction = "review_critical"
	ActionReturn         ActionabilityAction = "return"
	ActionStart          ActionabilityAction = "start"
	ActionSubmit         ActionabilityAction = "submit"
	ActionRework         ActionabilityAction = "rework"
	ActionRenewCritical  ActionabilityAction = "renew_critical"
	ActionMerge          ActionabilityAction = "merge"
	ActionAnswerQuestion ActionabilityAction = "answer_question"
)

const (
	ReasonMergeBlocked          = "merge_blocked"
	ReasonScheduleDeadlock      = "schedule_deadlock"
	ReasonSchedulePendingResult = "schedule_pending_result"
	ReasonSchedulePathConflict  = "schedule_path_conflict"
)

type ActionabilityScope string

const (
	ScopeDeskOperator ActionabilityScope = "desk_operator"
	ScopeAgentWorker  ActionabilityScope = "agent_worker"
)

// ActionScopeFor maps an actionability action to the execution surface responsible for it.
func ActionScopeFor(action ActionabilityAction) ActionabilityScope {
	switch action {
	case ActionReviewPlan, ActionReviewResult, ActionReviewCritical,
		ActionAnswerQuestion, ActionMerge, ActionReturn, ActionRenewCritical:
		return ScopeDeskOperator
	case ActionPlan, ActionStart, ActionSubmit, ActionRework:
		return ScopeAgentWorker
	default:
		return ""
	}
}

// Actionability describes the next step from the viewer's perspective.
// PrimaryAction is the recommended action available to the viewer.
// AvailableActions lists actions at the step or across a task's current parts.
type Actionability struct {
	Phase            ActionabilityPhase    `json:"phase"`
	Group            ActionabilityGroup    `json:"group"`
	Owner            ActionabilityOwner    `json:"owner"`
	PrimaryAction    ActionabilityAction   `json:"primary_action,omitempty"`
	AvailableActions []ActionabilityAction `json:"available_actions,omitempty"`
	Reason           string                `json:"reason"`
	DecisionOrigin   string                `json:"decision_origin,omitempty"`
	ActionScope      ActionabilityScope    `json:"action_scope,omitempty"`
	BlockedByTask    string                `json:"blocked_by_task,omitempty"`
	BlockedByPart    string                `json:"blocked_by_part,omitempty"`
	BlockedHint      string                `json:"blocked_hint,omitempty"`
}

// ScheduleWaitingBlocker represents a cached scheduler waiting blocker
// that can be overlaid onto ready task actionability items.
type ScheduleWaitingBlocker struct {
	Task          string
	Part          string
	Reason        string
	BlockedByTask string
	BlockedByPart string
	Hint          string
}

// ActionabilityCompletion keeps acceptance, Git proof, and release evidence independent.
type ActionabilityCompletion struct {
	Accepted            bool `json:"accepted"`
	MergeVerified       bool `json:"merge_verified"`
	DeploymentConfirmed bool `json:"deployment_confirmed"`
}

type PartActionability struct {
	Part string `json:"part"`
	Actionability
	Completion ActionabilityCompletion `json:"completion"`
}

type TaskActionability struct {
	TaskID      string                 `json:"task_id"`
	Number      int32                  `json:"number,omitempty"`
	Code        string                 `json:"code,omitempty"`
	Title       string                 `json:"title,omitempty"`
	Lifecycle   ActionabilityLifecycle `json:"lifecycle"`
	PrimaryPart string                 `json:"primary_part,omitempty"`
	Actionability
	SecondaryParts []PartActionability     `json:"secondary_parts,omitempty"`
	Completion     ActionabilityCompletion `json:"completion"`
}

// PartActionabilityFacts describes the current part_progress row and its
// matching inbox, critical gate and active run. Review owners must be resolved
// for the viewer by the caller when an assignment is shared (such as "*").
type PartActionabilityFacts struct {
	Part                   string
	State                  string             // part_progress.state
	Executor               ActionabilityOwner // Active run holder, or assigned executor before start.
	Reviewer               ActionabilityOwner
	CriticalReviewer       ActionabilityOwner
	MergeOwner             ActionabilityOwner
	ActiveRun              bool
	DependencyBlocked      bool
	CriticalStatus         string // critical_gate.status
	ChecksDue              bool
	MergeDue               bool   // This part has outstanding repository proofs.
	MergeReady             bool   // Whole-task work_progress permits merge.
	MergeBlocked           bool   // Live Git state blocks merge even when merge is due and ready.
	MergeVerified          bool   // Observed Git proof, when applicable.
	DeploymentConfirmed    bool   // Independent release evidence, when available.
	DecisionOrigin         string // Origin of the current result decision.
	CriticalDecisionOrigin string // Origin of the current critical decision.
}

// TaskActionabilityFacts describes an item and the current work_progress row.
// Supply only parts and owners from the current plan. An empty lifecycle is
// the open state used by existing rows with no closed_status.
type TaskActionabilityFacts struct {
	TaskID              string
	Number              int32
	Code                string
	Title               string
	Lifecycle           ActionabilityLifecycle
	State               string // work_progress.state
	Planner             ActionabilityOwner
	PlanReviewer        ActionabilityOwner
	PlanDecisionOrigin  string
	OpenQuestion        bool               // Unanswered question on the current plan revision.
	QuestionOwner       ActionabilityOwner // Operator/reviewer expected to answer an open question.
	Parts               []PartActionabilityFacts
	MergeVerified       bool
	DeploymentConfirmed bool
}

// ComputePartActionability projects a part without reading or mutating state.
func ComputePartActionability(facts PartActionabilityFacts, viewer string) PartActionability {
	return PartActionability{
		Part:          facts.Part,
		Actionability: computePartStep(facts, viewer),
		Completion: ActionabilityCompletion{
			Accepted:            facts.State == "accepted",
			MergeVerified:       facts.MergeVerified,
			DeploymentConfirmed: facts.DeploymentConfirmed,
		},
	}
}

func computePartStep(facts PartActionabilityFacts, viewer string) Actionability {
	none := ActionabilityOwner{Kind: OwnerNone}
	system := ActionabilityOwner{Kind: OwnerSystem}
	switch facts.State {
	case "accepted":
		switch {
		case facts.ChecksDue:
			return actionabilityStep(viewer, PhaseBlocked, system, "", "checks_due", facts.DecisionOrigin)
		case facts.MergeDue && facts.MergeReady && facts.MergeBlocked:
			return mergeBlockedStep(viewer, facts.MergeOwner, facts.DecisionOrigin)
		case facts.MergeDue && facts.MergeReady:
			return actionabilityStep(viewer, PhaseMerge, facts.MergeOwner, ActionMerge, "merge_due", facts.DecisionOrigin)
		case facts.MergeDue:
			return actionabilityStep(viewer, PhaseBlocked, ActionabilityOwner{Kind: OwnerDependency}, "", "task_not_ready_to_merge", facts.DecisionOrigin)
		default:
			return actionabilityStep(viewer, PhaseDone, none, "", "evidence_complete", facts.DecisionOrigin)
		}
	case "missing", "returned", "stale", "resubmit", "review":
	default:
		return actionabilityStep(viewer, PhaseBlocked, none, "", "unknown_part_state", "")
	}

	switch facts.CriticalStatus {
	case "", "approved":
	case "pending":
		return actionabilityStep(viewer, PhaseReview, facts.CriticalReviewer, ActionReviewCritical, "critical_review_due", "")
	case "returned":
		return actionabilityStep(viewer, PhaseRework, facts.Executor, ActionRenewCritical, "critical_returned", facts.CriticalDecisionOrigin)
	case "renew":
		return actionabilityStep(viewer, PhaseBlocked, facts.Executor, ActionRenewCritical, "critical_renewal_due", "")
	default:
		return actionabilityStep(viewer, PhaseBlocked, none, "", "critical_unavailable", "")
	}
	if facts.State == "review" {
		return actionabilityStep(viewer, PhaseReview, facts.Reviewer, ActionReviewResult, "result_review_due", "")
	}
	if facts.DependencyBlocked {
		return actionabilityStep(viewer, PhaseBlocked, ActionabilityOwner{Kind: OwnerDependency}, "", "dependency_due", "")
	}
	origin := facts.CriticalDecisionOrigin
	if facts.State == "returned" {
		origin = facts.DecisionOrigin
	}
	if facts.ActiveRun {
		return actionabilityStep(viewer, PhaseRunning, facts.Executor, ActionSubmit, "active_run", origin)
	}
	if facts.State != "missing" {
		return actionabilityStep(viewer, PhaseRework, facts.Executor, ActionRework, "part_rework_due", origin)
	}
	return actionabilityStep(viewer, PhaseReady, facts.Executor, ActionStart, "part_ready", origin)
}

func actionabilityStep(viewer string, phase ActionabilityPhase, owner ActionabilityOwner, action ActionabilityAction, reason, origin string) Actionability {
	if owner.Kind == "" {
		owner = ActionabilityOwner{Kind: OwnerNone}
	}
	step := Actionability{
		Phase: phase, Group: GroupOther, Owner: owner,
		Reason: reason, DecisionOrigin: origin,
	}
	if phase == PhaseDone {
		step.Group = GroupPast
	} else if action != "" && viewer != "" && owner.ID == viewer && (owner.Kind == OwnerHuman || owner.Kind == OwnerAgent) {
		step.Group = GroupMine
		step.PrimaryAction = action
		step.AvailableActions = []ActionabilityAction{action}
		switch action {
		case ActionReviewPlan, ActionReviewResult, ActionReviewCritical:
			step.AvailableActions = append(step.AvailableActions, ActionReturn)
		}
	}
	step.ActionScope = actionScopeForStep(step)
	return step
}

func mergeBlockedStep(viewer string, owner ActionabilityOwner, origin string) Actionability {
	step := actionabilityStep(viewer, PhaseBlocked, owner, "", ReasonMergeBlocked, origin)
	if viewer != "" && step.Owner.ID == viewer && (step.Owner.Kind == OwnerHuman || step.Owner.Kind == OwnerAgent) {
		step.Group = GroupMine
	}
	return step
}

func actionScopeForStep(step Actionability) ActionabilityScope {
	if scope := ActionScopeFor(step.PrimaryAction); scope != "" {
		return scope
	}
	if step.Reason == ReasonMergeBlocked {
		return ScopeDeskOperator
	}
	return ""
}

// ComputeTaskActionability folds current plan parts into one primary step.
// Group wins first (mine > other > past). Within a group, reviews precede
// other transitions, which precede waiting steps. Ties follow R1..Rk order.
func ComputeTaskActionability(facts TaskActionabilityFacts, viewer string) TaskActionability {
	task := TaskActionability{
		TaskID:    facts.TaskID,
		Number:    facts.Number,
		Code:      facts.Code,
		Title:     facts.Title,
		Lifecycle: facts.Lifecycle,
		Completion: ActionabilityCompletion{
			MergeVerified:       facts.MergeVerified,
			DeploymentConfirmed: facts.DeploymentConfirmed,
		},
	}
	if task.Lifecycle == "" {
		task.Lifecycle = LifecycleOpen
	}
	switch facts.State {
	case "checks_due", "merge_due", "evidence_complete":
		task.Completion.Accepted = true
	}
	none := ActionabilityOwner{Kind: OwnerNone}
	switch task.Lifecycle {
	case LifecycleCancelled, LifecycleSuperseded:
		task.Actionability = actionabilityStep(viewer, PhaseDone, none, "", string(task.Lifecycle), "")
		return task
	}

	switch facts.State {
	case "needs_plan":
		task.Actionability = applyOpenQuestionStep(facts, viewer, actionabilityStep(viewer, PhasePlan, facts.Planner, ActionPlan, "plan_due", ""))
	case "plan_return":
		task.Actionability = applyOpenQuestionStep(facts, viewer, actionabilityStep(viewer, PhaseRework, facts.Planner, ActionPlan, "plan_returned", facts.PlanDecisionOrigin))
	case "plan_review":
		task.Actionability = applyOpenQuestionStep(facts, viewer, actionabilityStep(viewer, PhaseReview, facts.PlanReviewer, ActionReviewPlan, "plan_review_due", ""))
	case "results_due", "checks_due", "merge_due", "evidence_complete":
		foldPartActionability(&task, facts, viewer)
	default:
		task.Actionability = actionabilityStep(viewer, PhaseBlocked, none, "", "unknown_task_state", "")
	}
	return task
}

func foldPartActionability(task *TaskActionability, facts TaskActionabilityFacts, viewer string) {
	if len(facts.Parts) == 0 {
		switch facts.State {
		case "evidence_complete":
			task.Actionability = actionabilityStep(viewer, PhaseDone, ActionabilityOwner{Kind: OwnerNone}, "", "evidence_complete", "")
		case "checks_due":
			task.Actionability = applyOpenQuestionStep(facts, viewer, actionabilityStep(viewer, PhaseBlocked, ActionabilityOwner{Kind: OwnerSystem}, "", "checks_due", ""))
		default:
			task.Actionability = applyOpenQuestionStep(facts, viewer, actionabilityStep(viewer, PhaseBlocked, ActionabilityOwner{Kind: OwnerNone}, "", "part_facts_missing", ""))
		}
		return
	}

	parts := make([]PartActionability, 0, len(facts.Parts))
	for _, part := range facts.Parts {
		part.MergeReady = facts.State == "merge_due"
		parts = append(parts, ComputePartActionability(part, viewer))
	}
	slices.SortFunc(parts, func(a, b PartActionability) int {
		if order := cmp.Compare(groupPriority(b.Group), groupPriority(a.Group)); order != 0 {
			return order
		}
		if order := cmp.Compare(stepPriority(b.Actionability), stepPriority(a.Actionability)); order != 0 {
			return order
		}
		// Keys are canonical R followed by a positive decimal index.
		if len(a.Part) != len(b.Part) {
			return cmp.Compare(len(a.Part), len(b.Part))
		}
		return cmp.Compare(a.Part, b.Part)
	})
	var partActions []ActionabilityAction
	for _, part := range parts {
		partActions = append(partActions, part.AvailableActions...)
	}
	if facts.OpenQuestion && facts.State != "evidence_complete" {
		qStep := openQuestionStep(facts, viewer)
		if preferQuestionStep(qStep, parts[0].Actionability) {
			task.PrimaryPart = ""
			task.Actionability = qStep
			task.SecondaryParts = parts
			task.AvailableActions = append(slices.Clone(qStep.AvailableActions), partActions...)
			return
		}
		partActions = append(partActions, qStep.AvailableActions...)
	}
	task.PrimaryPart = parts[0].Part
	task.Actionability = parts[0].Actionability
	task.SecondaryParts = parts[1:]
	// Each part contributes its own actions, even when the keys repeat.
	task.AvailableActions = partActions
}

func openQuestionStep(facts TaskActionabilityFacts, viewer string) Actionability {
	owner := facts.QuestionOwner
	if owner.Kind == "" || owner.Kind == OwnerNone {
		owner = facts.PlanReviewer
	}
	if owner.Kind == "" || owner.Kind == OwnerNone {
		owner = facts.Planner
	}
	return actionabilityStep(viewer, PhaseReview, owner, ActionAnswerQuestion, "question_due", "")
}

func preferQuestionStep(qStep, current Actionability) bool {
	if qGroup, curGroup := groupPriority(qStep.Group), groupPriority(current.Group); qGroup != curGroup {
		return qGroup > curGroup
	}
	return stepPriority(qStep) > stepPriority(current)
}

func applyOpenQuestionStep(facts TaskActionabilityFacts, viewer string, step Actionability) Actionability {
	if !facts.OpenQuestion || facts.State == "evidence_complete" {
		return step
	}
	qStep := openQuestionStep(facts, viewer)
	if preferQuestionStep(qStep, step) {
		qStep.AvailableActions = append(slices.Clone(qStep.AvailableActions), step.AvailableActions...)
		return qStep
	}
	if len(qStep.AvailableActions) > 0 {
		step.AvailableActions = append(slices.Clone(step.AvailableActions), qStep.AvailableActions...)
	}
	return step
}

func groupPriority(group ActionabilityGroup) int {
	switch group {
	case GroupMine:
		return 2
	case GroupOther:
		return 1
	default:
		return 0
	}
}

func stepPriority(step Actionability) int {
	switch step.Phase {
	case PhaseReview:
		return 2
	case PhaseDone:
		return 0
	case PhaseBlocked:
		// A viewer who can renew a critical decision still has a transition.
		if step.Group != GroupMine || step.PrimaryAction == "" {
			return 0
		}
	}
	return 1
}

type ActionabilityCounts struct {
	Mine  int `json:"mine"`
	Other int `json:"other"`
	Past  int `json:"past"`
}

// SummarizeActionabilityCounts counts each projected task once by its folded
// group. Pass the entire matching result set before paginating it.
func SummarizeActionabilityCounts(tasks []TaskActionability) ActionabilityCounts {
	var counts ActionabilityCounts
	for _, task := range tasks {
		switch task.Group {
		case GroupMine:
			counts.Mine++
		case GroupOther:
			counts.Other++
		case GroupPast:
			counts.Past++
		}
	}
	return counts
}

// ApplyScheduleWaitingOverlay overlays cached scheduler waiting blockers onto
// open ready tasks, moving blocked tasks out of GroupMine into GroupOther and
// adjusting aggregate counts by the number of moved tasks.
func ApplyScheduleWaitingOverlay(page TaskActionabilityPage, blockers []ScheduleWaitingBlocker) TaskActionabilityPage {
	if len(page.Tasks) == 0 || len(blockers) == 0 {
		return page
	}
	tasks := slices.Clone(page.Tasks)
	movedFromMine := 0
	for i := range tasks {
		t := &tasks[i]
		if t.Lifecycle != LifecycleOpen || t.Phase != PhaseReady || t.Reason != "part_ready" {
			continue
		}
		best, ok := selectScheduleWaitingBlocker(t.Code, t.PrimaryPart, blockers)
		if !ok {
			continue
		}
		if t.Group == GroupMine {
			t.Group = GroupOther
			movedFromMine++
		}
		t.Phase = PhaseBlocked
		t.Reason = best.Reason
		t.PrimaryAction = ""
		t.AvailableActions = nil
		t.ActionScope = ""
		t.BlockedByTask = best.BlockedByTask
		t.BlockedByPart = best.BlockedByPart
		t.BlockedHint = best.Hint
	}
	page.Tasks = tasks
	if movedFromMine > 0 {
		page.Counts.Mine = max(0, page.Counts.Mine-movedFromMine)
		page.Counts.Other += movedFromMine
	}
	return page
}

func selectScheduleWaitingBlocker(taskCode, primaryPart string, blockers []ScheduleWaitingBlocker) (ScheduleWaitingBlocker, bool) {
	if taskCode == "" {
		return ScheduleWaitingBlocker{}, false
	}
	var best ScheduleWaitingBlocker
	bestPrio := 0
	for _, b := range blockers {
		if b.Task != taskCode {
			continue
		}
		if primaryPart != "" && b.Part != "" && b.Part != primaryPart {
			continue
		}
		prio := scheduleBlockerPriority(b.Reason)
		if prio > bestPrio {
			best = b
			bestPrio = prio
		}
	}
	return best, bestPrio > 0
}

func scheduleBlockerPriority(reason string) int {
	switch reason {
	case ReasonScheduleDeadlock:
		return 3
	case ReasonSchedulePendingResult:
		return 2
	case ReasonSchedulePathConflict:
		return 1
	default:
		return 0
	}
}
