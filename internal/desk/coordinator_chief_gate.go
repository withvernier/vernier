package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
)

func (e *deskChiefEngine) loadPendingDecisionsForPacket(ctx context.Context, rawState json.RawMessage, ctrlLevel string) []coordinator.ChiefPendingDecision {
	rank := controlLevelRank(ctrlLevel)
	out, err := coordinator.PendingDecisionsFromState(rawState, coordinator.PendingDelegation{
		A1: rank >= controlLevelRank(ControlLevelA1),
		A2: rank >= controlLevelRank(ControlLevelA2),
	})
	if err != nil {
		return nil
	}
	if e.app != nil {
		for _, plan := range e.app.integrations(ctx, rawState) {
			if !plan.CanMerge || len(plan.Warnings) > 0 || len(plan.Conflicts) > 0 || plan.MergeBlocked != "" {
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

func isGateDecisionExecutable(proposedAction json.RawMessage) bool {
	var p coordinator.GateDecisionPayload
	if json.Unmarshal(proposedAction, &p) != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(p.Action)) {
	case coordinator.GateActionAnswerQ:
		return p.LetterID > 0 && strings.TrimSpace(p.Answer) != ""
	case coordinator.GateActionAcceptProp:
		return p.LetterID > 0
	case coordinator.GateActionApprovePlan, coordinator.GateActionApproveSubmit:
		return p.RequestID > 0
	case coordinator.GateActionMergeResult:
		return strings.TrimSpace(p.SHA) != "" || p.RequestID > 0 || strings.TrimSpace(p.TaskKey) != ""
	default:
		return false
	}
}

func (e *deskChiefEngine) routeGateDecisionContour3(
	ctx context.Context, q *dbgen.Queries, card dbgen.CoordinatorActionCard, payload json.RawMessage,
) ([]CoordinatorDispatch, string, error) {
	var req coordinator.GateDecisionPayload
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, "", problem("Некорректный JSON в proposed_action для gate_decision")
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case coordinator.GateActionAnswerQ:
		if req.LetterID <= 0 || strings.TrimSpace(req.Answer) == "" {
			return nil, "", problem("Для gate_decision=answer_question укажите letter_id и answer")
		}
		if _, err := e.applyDeskCmd(ctx, q, Command{Action: "answer", ID: req.LetterID, Answer: strings.TrimSpace(req.Answer)}); err != nil {
			return nil, "", err
		}
		return nil, fmt.Sprintf("ответ %q на A1-вопрос #%d применён оператором", strings.TrimSpace(req.Answer), req.LetterID), nil
	case coordinator.GateActionAcceptProp:
		if req.LetterID <= 0 {
			return nil, "", problem("Для gate_decision=accept_proposal укажите letter_id")
		}
		res, err := e.applyDeskCmd(ctx, q, Command{Action: "take", ID: req.LetterID, Repo: e.app.project})
		if err != nil {
			return nil, "", err
		}
		return nil, fmt.Sprintf("A1-предложение #%d принято в работу оператором (%s)", req.LetterID, res.Task), nil
	case coordinator.GateActionApprovePlan, coordinator.GateActionApproveSubmit:
		if req.RequestID <= 0 {
			return nil, "", problem("Для gate_decision=approve_plan/approve_submit укажите request_id")
		}
		if _, err := e.applyDeskCmd(ctx, q, Command{Action: "approve", ID: req.RequestID, Reason: strings.TrimSpace(req.Reason)}); err != nil {
			return nil, "", err
		}
		return nil, fmt.Sprintf("запрос A2 #%d утверждён оператором", req.RequestID), nil
	case coordinator.GateActionMergeResult:
		return e.routeUnblockMergeResultContour3(ctx, card, unblockConflictPayload{
			Action: "merge_result", TaskKey: req.TaskKey, PartKey: req.PartKey, RequestID: req.RequestID, SHA: req.SHA,
		})
	default:
		return nil, "карточка gate_decision зафиксирована оператором", nil
	}
}
