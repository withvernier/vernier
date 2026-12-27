package coordinator

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
)

const (
	CardKindGateDecision    = "gate_decision"
	CardKindEscalationA3    = "escalation_a3"
	CardStatusAutoExecuted  = "auto_executed"
	CardStatusOverridden    = "overridden"
	maxPacketPendingDecs    = 24
	maxPendingTitleBytes    = 160
	maxPendingReasonBytes   = 240
	GateActionAnswerQ         = "answer_question"
	GateActionAcceptProp      = "accept_proposal"
	GateActionApprovePlan     = "approve_plan"
	GateActionApproveSubmit   = "approve_submit"
	GateActionApproveCritical = "approve_critical"
	GateActionMergeResult     = "merge_result"
)

// ChiefPendingDecision is a bounded, IFC-safe summary of an open A1/A2/A3/A4 decision
// included in CoordinatorTurnPacket without raw private or untrusted bodies.
type ChiefPendingDecision struct {
	Gate              string   `json:"gate"`
	Kind              string   `json:"kind"`
	TaskKey           string   `json:"task_key,omitempty"`
	PartKey           string   `json:"part_key,omitempty"`
	LetterID          int64    `json:"letter_id,omitempty"`
	RequestID         int64    `json:"request_id,omitempty"`
	Title             string   `json:"title"`
	Options           []string `json:"options,omitempty"`
	RecommendedOption string   `json:"recommended_option,omitempty"`
	RecommendReason   string   `json:"recommend_reason,omitempty"`
	RiskTier          string   `json:"risk_tier,omitempty"`
	SHA               string   `json:"sha,omitempty"`
	SourceBranch      string   `json:"source_branch,omitempty"`
	TargetBranch      string   `json:"target_branch,omitempty"`
	MergeBlocked      string   `json:"merge_blocked,omitempty"`
	Integrity         string   `json:"integrity,omitempty"`
	Delegable         bool     `json:"delegable"`
}

// GateDecisionPayload defines proposed_action for gate_decision Action Cards.
type GateDecisionPayload struct {
	Gate                   string `json:"gate"`
	Action                 string `json:"action"`
	LetterID               int64  `json:"letter_id,omitempty"`
	RequestID              int64  `json:"request_id,omitempty"`
	TaskKey                string `json:"task_key,omitempty"`
	PartKey                string `json:"part_key,omitempty"`
	Answer                 string `json:"answer,omitempty"`
	FollowedRecommendation *bool  `json:"followed_recommendation,omitempty"`
	SHA                    string `json:"sha,omitempty"`
	Reason                 string `json:"reason,omitempty"`
}

// IsEscalationA3Kind reports whether kind is escalation_a3 or its legacy alias escalation_l3.
func IsEscalationA3Kind(kind string) bool {
	k := strings.ToLower(strings.TrimSpace(kind))
	return k == CardKindEscalationA3 || k == CardKindEscalationL3
}

var validGateDecisionActions = []string{
	GateActionAnswerQ,
	GateActionAcceptProp,
	GateActionApprovePlan,
	GateActionApproveSubmit,
	GateActionApproveCritical,
	GateActionMergeResult,
}

func validateGateDecisionPayload(raw json.RawMessage) error {
	var p GateDecisionPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return fmt.Errorf("некорректный proposed_action для gate_decision: %w", err)
	}
	gate := strings.ToUpper(strings.TrimSpace(p.Gate))
	switch gate {
	case "L1":
		gate = "A1"
	case "L2":
		gate = "A2"
	case "L3":
		gate = "A3"
	case "L4":
		gate = "A4"
	}
	if gate != "A1" && gate != "A2" && gate != "A3" && gate != "A4" {
		return fmt.Errorf("недопустимый gate %q для gate_decision (разрешены A1, A2, A3, A4)", p.Gate)
	}
	act := strings.ToLower(strings.TrimSpace(p.Action))
	if !slices.Contains(validGateDecisionActions, act) {
		return fmt.Errorf("недопустимый action %q для gate_decision", p.Action)
	}
	if gate == "A3" && act != GateActionApproveCritical {
		return errors.New("для gate=A3 в gate_decision допускается только action=approve_critical")
	}
	if act == GateActionApproveCritical && gate != "A3" {
		return errors.New("для action=approve_critical требуется gate=A3")
	}
	switch act {
	case GateActionAnswerQ:
		if p.LetterID <= 0 || strings.TrimSpace(p.Answer) == "" {
			return errors.New("для gate_decision=answer_question требуются letter_id и answer")
		}
	case GateActionAcceptProp:
		if p.LetterID <= 0 {
			return errors.New("для gate_decision=accept_proposal требуется letter_id")
		}
	case GateActionApprovePlan, GateActionApproveSubmit:
		if p.RequestID <= 0 {
			return errors.New("для gate_decision=approve_plan/approve_submit требуется request_id")
		}
	case GateActionApproveCritical:
		if p.LetterID <= 0 {
			return errors.New("для gate_decision=approve_critical требуется letter_id")
		}
	case GateActionMergeResult:
		if strings.TrimSpace(p.SHA) == "" && p.RequestID <= 0 && strings.TrimSpace(p.TaskKey) == "" {
			return errors.New("для gate_decision=merge_result требуется sha, request_id или task_key")
		}
	}
	return nil
}

func gateDecisionPayloadSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Type:     "object",
		Required: []string{"gate", "action"},
		Properties: map[string]*jsonschema.Schema{
			"gate": {
				Type: "string",
				Enum: []any{"A1", "A2", "A3", "A4"},
			},
			"action": {
				Type: "string",
				Enum: []any{
					GateActionAnswerQ,
					GateActionAcceptProp,
					GateActionApprovePlan,
					GateActionApproveSubmit,
					GateActionApproveCritical,
					GateActionMergeResult,
				},
			},
			"letter_id":               {Type: "integer", Minimum: jsonschema.Ptr(0.0)},
			"request_id":              {Type: "integer", Minimum: jsonschema.Ptr(0.0)},
			"task_key":                {Type: "string"},
			"part_key":                {Type: "string"},
			"answer":                  {Type: "string"},
			"followed_recommendation": {Type: "boolean"},
			"sha":                     {Type: "string"},
			"reason":                  {Type: "string"},
		},
	}
}

func boundPendingDecisions(items []ChiefPendingDecision, allowA3 bool) []ChiefPendingDecision {
	if len(items) == 0 {
		return nil
	}
	limit := min(len(items), maxPacketPendingDecs)
	out := make([]ChiefPendingDecision, 0, limit)
	for _, it := range items[:limit] {
		it.Gate = strings.ToUpper(strings.TrimSpace(it.Gate))
		it.Kind = strings.ToLower(strings.TrimSpace(it.Kind))
		it.Title = truncateUTF8Bytes(strings.TrimSpace(it.Title), maxPendingTitleBytes)
		it.MergeBlocked = truncateUTF8Bytes(strings.TrimSpace(it.MergeBlocked), maxPendingReasonBytes)
		it.Options = slices.Clone(it.Options)
		if strings.EqualFold(strings.TrimSpace(it.Integrity), IntakeIntegrityUntrusted) {
			// IFC ADR-0021: never expose untrusted free-text prose in the main Chief session packet.
			it.RecommendReason = ""
			if !allowA3 {
				it.Delegable = false
			}
		} else {
			it.RecommendReason = truncateUTF8Bytes(strings.TrimSpace(it.RecommendReason), maxPendingReasonBytes)
		}
		out = append(out, it)
	}
	return out
}
