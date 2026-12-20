package coordinator

import (
	"encoding/json"
	"slices"
	"strings"
)

type DispatchBatchPart struct {
	TaskKey string `json:"task_key"`
	PartKey string `json:"part_key"`
}

// DispatchTargets contains only the references used in freshness checks.
type DispatchTargets struct {
	DispatchIDs []int64             `json:"dispatch_ids"`
	IDs         []int64             `json:"ids"`
	Parts       []DispatchBatchPart `json:"parts"`
}

type DispatchBatchPayload struct {
	DispatchTargets
	ProfileID string `json:"profile_id"`
}

// RecoveryTarget identifies the operation independently of runner settings.
type RecoveryTarget struct {
	Action     string `json:"action"`
	DispatchID int64  `json:"dispatch_id"`
}

type UnblockConflictPayload struct {
	Action          string `json:"action"`
	TaskKey         string `json:"task_key"`
	Part            string `json:"part"`
	PartKey         string `json:"part_key"`
	SHA             string `json:"sha"`
	Source          string `json:"source"`
	ReviewRequestID int64  `json:"review_request_id"`
	RequestID       int64  `json:"request_id"`
	Title           string `json:"title"`
	Body            string `json:"body"`
	Reason          string `json:"reason"`
	CleanupWorktree bool   `json:"cleanup_worktree"`
}

type TriageIntakePayload struct {
	Action      string `json:"action"`
	LetterID    int64  `json:"letter_id"`
	IntakeJobID int64  `json:"intake_job_id"`
	IntakeID    int64  `json:"intake_id"`
	SourceRef   string `json:"source_ref"`
	TaskKey     string `json:"task_key"`
	Title       string `json:"title"`
	Body        string `json:"body"`
	Reason      string `json:"reason"`
}

type PlanProposalPayload[Row any] struct {
	Action  string `json:"action"`
	TaskKey string `json:"task_key"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	Replace bool   `json:"replace"`
	Spec    string `json:"spec"`
	Rows    []Row  `json:"rows"`
}

// IsCardActionExecutable is the UI hint for whether accepting a card can
// perform an action. Desk still checks authorization and freshness on execution.
// Decode rows as the caller's type so malformed fields are rejected consistently.
func IsCardActionExecutable[Row any](kind string, proposedAction json.RawMessage, hasValidRows func([]Row) bool) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case CardKindHarnessImprovement:
		var req HarnessImprovementPayload[Row]
		trimmed := strings.TrimSpace(string(proposedAction))
		return trimmed == "" || trimmed == "{}" || json.Unmarshal(proposedAction, &req) == nil
	case CardKindDispatchBatch:
		var req DispatchBatchPayload
		return json.Unmarshal(proposedAction, &req) == nil &&
			(len(req.DispatchIDs) > 0 || len(req.IDs) > 0 || slices.ContainsFunc(req.Parts, func(p DispatchBatchPart) bool {
				return strings.TrimSpace(p.TaskKey) != "" && strings.TrimSpace(p.PartKey) != ""
			}))
	case CardKindRecoveryAction:
		var req RecoveryTarget
		if json.Unmarshal(proposedAction, &req) != nil {
			return false
		}
		act := strings.ToLower(strings.TrimSpace(req.Action))
		return act == "reset_breaker" || ((act == "retry" || act == "resume") && req.DispatchID > 0)
	case CardKindUnblockConflict:
		var req UnblockConflictPayload
		if json.Unmarshal(proposedAction, &req) != nil {
			return false
		}
		act := strings.ToLower(strings.TrimSpace(req.Action))
		return (act == "merge_result" && hasUnblockMergeTarget(req)) || act == "create_replan_proposal" || act == "replan"
	case CardKindTriageIntake:
		var req TriageIntakePayload
		if json.Unmarshal(proposedAction, &req) != nil {
			return false
		}
		act := strings.ToLower(strings.TrimSpace(req.Action))
		return ((act == "link_task" || act == "link") && (strings.TrimSpace(req.TaskKey) != "" || hasIntakeRef(req))) ||
			(act == "dismiss" && hasIntakeRef(req)) || act == "create_proposal" || act == "promote"
	case CardKindPlanProposal:
		var req PlanProposalPayload[Row]
		if json.Unmarshal(proposedAction, &req) != nil {
			return false
		}
		hasRows := hasValidRows(req.Rows)
		hasTitle := strings.TrimSpace(req.Title) != ""
		hasText := hasTitle && strings.TrimSpace(req.Body) != ""
		act := strings.ToLower(strings.TrimSpace(req.Action))
		return (act == "plan" && hasRows) ||
			((act == "receive" || act == "create_proposal") && (hasTitle || hasRows)) ||
			(act == "" && ((hasRows && strings.TrimSpace(req.TaskKey) != "") || hasText))
	case CardKindGateDecision:
		return isGateDecisionExecutable(proposedAction)
	default:
		return false
	}
}

func hasUnblockMergeTarget(req UnblockConflictPayload) bool {
	return req.ReviewRequestID > 0 || req.RequestID > 0 ||
		firstNonEmpty(req.SHA, req.TaskKey, req.Part, req.PartKey, req.Source) != ""
}

func hasIntakeRef(req TriageIntakePayload) bool {
	return req.LetterID > 0 || req.IntakeJobID > 0 || req.IntakeID > 0 || strings.TrimSpace(req.SourceRef) != ""
}

// Only the action fields affect the hint. validateGateDecisionPayload also
// validates gate eligibility before the card can enter the workflow.
func isGateDecisionExecutable(proposedAction json.RawMessage) bool {
	var p GateDecisionPayload
	if json.Unmarshal(proposedAction, &p) != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(p.Action)) {
	case GateActionAnswerQ:
		return p.LetterID > 0 && strings.TrimSpace(p.Answer) != ""
	case GateActionAcceptProp, GateActionApproveCritical:
		return p.LetterID > 0
	case GateActionApprovePlan, GateActionApproveSubmit:
		return p.RequestID > 0
	case GateActionMergeResult:
		return strings.TrimSpace(p.SHA) != "" || p.RequestID > 0 || strings.TrimSpace(p.TaskKey) != ""
	default:
		return false
	}
}
