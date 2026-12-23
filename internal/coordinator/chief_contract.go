package coordinator

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
)

// The value grants the kind to isolated intake synthesis in addition to the main session.
var chiefCardKinds = map[string]bool{
	CardKindDispatchBatch:      false,
	CardKindPlanProposal:       true,
	CardKindTriageIntake:       true,
	CardKindUnblockConflict:    false,
	CardKindRecoveryAction:     false,
	CardKindEscalationL3:       true,
	CardKindEscalationA3:       true,
	CardKindHarnessImprovement: false,
	CardKindGateDecision:       false,
}

func cardKindAllowed(kind string, ephemeral bool) bool {
	intake, known := chiefCardKinds[kind]
	return known && (!ephemeral || intake)
}

func chiefKindEnum(ephemeral bool) []any {
	var kinds []any
	for _, kind := range slices.Sorted(maps.Keys(chiefCardKinds)) {
		if cardKindAllowed(kind, ephemeral) {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

// HarnessImprovementPayload keeps the proposal row type local to Desk.
type HarnessImprovementPayload[Row any] struct {
	Action      string  `json:"action,omitempty"`
	Title       string  `json:"title,omitempty"`
	Body        string  `json:"body,omitempty"`
	Category    string  `json:"category,omitempty"`
	Target      string  `json:"target,omitempty"`
	FrictionIDs []int64 `json:"friction_ids,omitempty"`
	Rows        []Row   `json:"rows,omitempty"`
}

func harnessPayloadSchema() *jsonschema.Schema {
	schema, err := jsonschema.For[HarnessImprovementPayload[map[string]any]](nil)
	if err != nil {
		panic(err)
	}
	return schema
}

var mainCardInstructions, intakeCardInstructions = chiefCardInstructions(false), chiefCardInstructions(true)

func chiefCardInstructions(ephemeral bool) string {
	card := chiefActionCardSchema()
	var b strings.Builder
	fmt.Fprintf(&b, "Each action card requires %s. Allowed kinds: %v. ", strings.Join(card.Required, ", "), chiefKindEnum(ephemeral))
	p := card.Properties["priority"]
	fmt.Fprintf(&b, "priority: %s %g..%g. risk_level: %v.", p.Type, *p.Minimum, *p.Maximum, card.Properties["risk_level"].Enum)
	if !ephemeral {
		fmt.Fprintf(&b, ` For %s proposing a plan for an existing task, include these card fields with the actual task key in both places: `, CardKindPlanProposal)
		b.WriteString(`{"task_key":"VRN-N","proposed_action":{"action":"plan","task_key":"VRN-N","rows":[{"Text":"Verifiable outcome","Paths":["path/to/file"]}]}}. `)
		b.WriteString(`Give each row nonempty Text and repo-relative Paths. Verify paths against the repository. End directory scopes with a slash (path/to/dir/), otherwise they match only an exact file. Include Depends only for actual dependencies, e.g. "Depends":["R1"] when a later row requires the first.`)
		b.WriteString(` Plan granularity: do not pack large or cross-layer changes into a single monolithic R1; keep each part <= 8 production files within a single layer and risk tier, splitting larger work into R1..Rk (parallel with disjoint Paths or sequential via "Depends":["R1"]), and separate security/SQL, structural refactoring, and i18n/docs into distinct parts.`)
		b.WriteString(` Clarify Gate & Verification: before proposing or approving a plan, ensure each nontrivial part defines a verifiable acceptance criterion, a control case (what must not break), and Out-of-Scope boundaries; if underspecified, clarify first via ask (1-3 concrete questions) instead of guessing silently. Before locking -path, verify real consumers via code impact/refs, and in -check prefer end-to-end verification of the real module chain over isolated mocks.`)
	}
	if cardKindAllowed(CardKindHarnessImprovement, ephemeral) {
		fields := slices.Sorted(maps.Keys(card.Then.Properties["proposed_action"].Properties))
		fmt.Fprintf(&b, " For %s (only when action_recommended is true), nest fields under proposed_action (%s). Include body and friction_ids using only actual report_ids from the relevant friction group.", CardKindHarnessImprovement, strings.Join(fields, ", "))
	}
	if cardKindAllowed(CardKindGateDecision, ephemeral) {
		fmt.Fprintf(&b, " For %s (when deciding items in pending_decisions under safety.control_level), set proposed_action with gate (A1|A2|A3|A4), action (answer_question|accept_proposal|approve_plan|approve_submit|approve_critical|merge_result), letter_id/request_id, answer, followed_recommendation, sha. Emit gate=A3 with action=approve_critical only when safety.control_level is a3 or a4; otherwise escalate A3 via %s.", CardKindGateDecision, CardKindEscalationA3)
	}
	return b.String()
}

// ParseIntakeTurnOutput rejects the entire turn before any out-of-scope card is persisted.
func ParseIntakeTurnOutput(raw string) (ChiefTurnOutput, error) {
	out, err := ParseChiefTurnOutput(raw)
	if err != nil {
		return ChiefTurnOutput{}, err
	}
	for i, card := range out.ActionCards {
		if !cardKindAllowed(card.Kind, true) {
			return ChiefTurnOutput{}, fmt.Errorf("action_cards[%d].kind %q is not allowed in ephemeral intake", i, card.Kind)
		}
	}
	return out, nil
}
