package desk

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
)

type statePendingSnapshot struct {
	Tasks []struct {
		ID           string `json:"id"`
		Number       int    `json:"number"`
		Title        string `json:"title"`
		Repo         string `json:"repo"`
		Plan         int    `json:"plan"`
		ClosedStatus string `json:"closed_status"`
		History      []struct {
			ID         int64             `json:"id"`
			Plan       int               `json:"plan"`
			Key        string            `json:"key"`
			Decision   string            `json:"decision"`
			Commits    map[string]string `json:"commits"`
			ResultRisk *struct {
				Tier string `json:"tier"`
			} `json:"result_risk"`
		} `json:"history"`
	} `json:"tasks"`
	Letters []struct {
		ID                int64    `json:"id"`
		Title             string   `json:"title"`
		Status            string   `json:"status"`
		Private           bool     `json:"private"`
		Obsolete          bool     `json:"obsolete"`
		Imported          bool     `json:"imported"`
		Task              string   `json:"task"`
		Options           []string `json:"options"`
		Answer            string   `json:"answer"`
		RecommendedOption string   `json:"recommended_option"`
		RecommendReason   string   `json:"recommend_reason"`
		Critical          *struct {
			Part    string `json:"part"`
			Verdict string `json:"verdict"`
		} `json:"critical"`
		Provenance *struct {
			Integrity string `json:"integrity"`
		} `json:"provenance"`
	} `json:"letters"`
}

func (e *deskChiefEngine) loadPendingDecisionsForPacket(ctx context.Context, rawState json.RawMessage, ctrlLevel string) []coordinator.ChiefPendingDecision {
	if len(rawState) == 0 {
		return nil
	}
	var snap statePendingSnapshot
	if err := json.Unmarshal(rawState, &snap); err != nil {
		return nil
	}
	taskKeyByID := make(map[string]string, len(snap.Tasks))
	for _, t := range snap.Tasks {
		if t.Number > 0 {
			taskKeyByID[t.ID] = fmt.Sprintf("VRN-%d", t.Number)
		}
	}
	var out []coordinator.ChiefPendingDecision
	for _, l := range snap.Letters {
		if l.Private || l.Obsolete {
			continue
		}
		integrity := "trusted"
		if l.Imported || (l.Provenance != nil && strings.EqualFold(l.Provenance.Integrity, coordinator.IntakeIntegrityUntrusted)) {
			integrity = coordinator.IntakeIntegrityUntrusted
		}
		untrusted := integrity == coordinator.IntakeIntegrityUntrusted
		switch {
		case l.Critical != nil && l.Critical.Verdict == "":
			out = append(out, coordinator.ChiefPendingDecision{
				Gate: "A3", Kind: "critical", TaskKey: taskKeyByID[l.Task], PartKey: l.Critical.Part,
				LetterID: l.ID, Title: l.Title, Integrity: integrity, Delegable: false,
			})
		case len(l.Options) > 0 && l.Answer == "":
			reason := l.RecommendReason
			if untrusted {
				reason = ""
			}
			out = append(out, coordinator.ChiefPendingDecision{
				Gate: "A1", Kind: "ask", TaskKey: taskKeyByID[l.Task], LetterID: l.ID, Title: l.Title,
				Options: slices.Clone(l.Options), RecommendedOption: l.RecommendedOption, RecommendReason: reason,
				Integrity: integrity, Delegable: !untrusted && controlLevelRank(ctrlLevel) >= controlLevelRank(ControlLevelA1),
			})
		case l.Status == "pending" && l.Critical == nil && len(l.Options) == 0:
			out = append(out, coordinator.ChiefPendingDecision{
				Gate: "A1", Kind: "proposal", LetterID: l.ID, Title: l.Title,
				Integrity: integrity, Delegable: !untrusted && controlLevelRank(ctrlLevel) >= controlLevelRank(ControlLevelA1),
			})
		}
	}
	for _, t := range snap.Tasks {
		if t.ClosedStatus != "" {
			continue
		}
		taskKey := taskKeyByID[t.ID]
		for _, r := range t.History {
			if r.Decision != "" || (t.Plan > 0 && r.Plan != t.Plan) {
				continue
			}
			kind, sha, tier := "plan", "", ""
			if r.Key != "" {
				kind = "submit"
				sha = strings.TrimSpace(r.Commits[t.Repo])
			}
			if r.ResultRisk != nil {
				tier = strings.TrimSpace(r.ResultRisk.Tier)
			}
			out = append(out, coordinator.ChiefPendingDecision{
				Gate: "A2", Kind: kind, TaskKey: taskKey, PartKey: r.Key, RequestID: r.ID,
				Title: t.Title, RiskTier: tier, SHA: sha, Integrity: "trusted",
				Delegable: controlLevelRank(ctrlLevel) >= controlLevelRank(ControlLevelA2) && tier != string(RiskHigh),
			})
		}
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
	gateOrder := func(g string) int {
		switch g {
		case "A3":
			return 0
		case "A1":
			return 1
		case "A2":
			return 2
		case "A4":
			return 3
		default:
			return 4
		}
	}
	slices.SortFunc(out, func(a, b coordinator.ChiefPendingDecision) int {
		return cmp.Or(
			cmp.Compare(gateOrder(a.Gate), gateOrder(b.Gate)),
			cmp.Compare(a.LetterID, b.LetterID),
			cmp.Compare(a.RequestID, b.RequestID),
			cmp.Compare(a.SHA, b.SHA),
		)
	})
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
