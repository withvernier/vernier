package coord

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"vernier/internal/coordinator"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
)

func PendingDecisions(ctx context.Context, rawState json.RawMessage, ctrlLevel string, integrations func(context.Context, json.RawMessage) []gitcheck.Integration) []coordinator.ChiefPendingDecision {
	rank := ControlLevelRank(ctrlLevel)
	out, err := coordinator.PendingDecisionsFromState(rawState, coordinator.PendingDelegation{
		A1: rank >= ControlLevelRank(ControlLevelA1),
		A2: rank >= ControlLevelRank(ControlLevelA2),
		A3: rank >= ControlLevelRank(ControlLevelA3),
	})
	if err != nil {
		return nil
	}
	if integrations != nil {
		for _, plan := range integrations(ctx, rawState) {
			if reason := integrationMergeBlockReason(plan); reason != "" {
				out = append(out, coordinator.ChiefPendingDecision{
					Gate: "A4", Kind: "merge_blocked", SHA: plan.SHA, SourceBranch: plan.Source, TargetBranch: plan.Target,
					Title:        fmt.Sprintf("%s -> %s", plan.Source, plan.Target),
					MergeBlocked: reason,
					Integrity:    "trusted", Delegable: false,
				})
				continue
			}
			if !plan.CanMerge {
				continue
			}
			out = append(out, coordinator.ChiefPendingDecision{
				Gate: "A4", Kind: "merge", SHA: plan.SHA, SourceBranch: plan.Source, TargetBranch: plan.Target,
				Title:     fmt.Sprintf("%s -> %s", plan.Source, plan.Target),
				Integrity: "trusted", Delegable: ctrlLevel == ControlLevelA4,
			})
		}
	}
	coordinator.SortPendingDecisions(out)
	return out
}

func integrationMergeBlockReason(plan gitcheck.Integration) string {
	if reason := strings.TrimSpace(plan.MergeBlocked); reason != "" {
		return reason
	}
	if len(plan.Conflicts) > 0 {
		return "conflicts: " + strings.Join(plan.Conflicts, ", ")
	}
	if len(plan.Warnings) > 0 {
		return "warnings: " + strings.Join(plan.Warnings, "; ")
	}
	return ""
}

type GateCommand struct {
	Action         string
	ID             int64
	Answer, Reason string
}

// GateExecutor applies operator-confirmed gate commands and result merges.
type GateExecutor interface {
	ApplyGateCommand(GateCommand) (string, error)
	MergeGateResult(coordinator.UnblockConflictPayload) ([]coordinator.Dispatch, string, error)
}

type GateActions struct {
	Executor GateExecutor
}

func (e GateActions) Execute(payload json.RawMessage) ([]coordinator.Dispatch, string, error) {
	var req coordinator.GateDecisionPayload
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, "", deskkit.Problem("Некорректный JSON в proposed_action для gate_decision")
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case coordinator.GateActionAnswerQ:
		if req.LetterID <= 0 || strings.TrimSpace(req.Answer) == "" {
			return nil, "", deskkit.Problem("Для gate_decision=answer_question укажите letter_id и answer")
		}
		if _, err := e.Executor.ApplyGateCommand(GateCommand{Action: "answer", ID: req.LetterID, Answer: strings.TrimSpace(req.Answer)}); err != nil {
			return nil, "", err
		}
		return nil, fmt.Sprintf("ответ %q на A1-вопрос #%d применён оператором", strings.TrimSpace(req.Answer), req.LetterID), nil
	case coordinator.GateActionAcceptProp:
		if req.LetterID <= 0 {
			return nil, "", deskkit.Problem("Для gate_decision=accept_proposal укажите letter_id")
		}
		res, err := e.Executor.ApplyGateCommand(GateCommand{Action: "take", ID: req.LetterID})
		if err != nil {
			return nil, "", err
		}
		return nil, fmt.Sprintf("A1-предложение #%d принято в работу оператором (%s)", req.LetterID, res), nil
	case coordinator.GateActionApprovePlan, coordinator.GateActionApproveSubmit:
		if req.RequestID <= 0 {
			return nil, "", deskkit.Problem("Для gate_decision=approve_plan/approve_submit укажите request_id")
		}
		if _, err := e.Executor.ApplyGateCommand(GateCommand{Action: "approve", ID: req.RequestID, Reason: strings.TrimSpace(req.Reason)}); err != nil {
			return nil, "", err
		}
		return nil, fmt.Sprintf("запрос A2 #%d утверждён оператором", req.RequestID), nil
	case coordinator.GateActionApproveCritical:
		if req.LetterID <= 0 {
			return nil, "", deskkit.Problem("Для gate_decision=approve_critical укажите letter_id")
		}
		if _, err := e.Executor.ApplyGateCommand(GateCommand{Action: "decide_critical", ID: req.LetterID, Answer: "approve", Reason: strings.TrimSpace(req.Reason)}); err != nil {
			return nil, "", err
		}
		return nil, fmt.Sprintf("критическое изменение A3 #%d утверждено оператором", req.LetterID), nil
	case coordinator.GateActionMergeResult:
		return e.Executor.MergeGateResult(coordinator.UnblockConflictPayload{
			Action: "merge_result", TaskKey: req.TaskKey, PartKey: req.PartKey, RequestID: req.RequestID, SHA: req.SHA,
		})
	default:
		return nil, "карточка gate_decision зафиксирована оператором", nil
	}
}
