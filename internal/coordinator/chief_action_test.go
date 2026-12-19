package coordinator

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestChiefActionExecutable(t *testing.T) {
	type row struct {
		Text  string
		Paths []string
	}
	hasRows := func(rows []row) bool {
		return slices.ContainsFunc(rows, func(r row) bool { return strings.TrimSpace(r.Text) != "" })
	}
	for _, tc := range []struct {
		kind, raw string
		want      bool
	}{
		{" DISPATCH_BATCH ", `{"ids":[0]}`, true},
		{CardKindDispatchBatch, `{"ids":[1],"profile_id":2}`, false},
		{CardKindDispatchBatch, `{"parts":[{"task_key":"a","part_key":" "}]}`, false},
		{CardKindRecoveryAction, `{"action":" RESUME ","dispatch_id":1,"prompt":false}`, true},
		{CardKindRecoveryAction, `{"action":"retry","dispatch_id":-2}`, false},
		{CardKindUnblockConflict, `{"action":"merge_result","source":" feat/a "}`, true},
		{CardKindUnblockConflict, `{"action":"merge_result","part_key":"\t"}`, false},
		{CardKindTriageIntake, `{"action":"link","intake_id":2}`, true},
		{CardKindTriageIntake, `{"action":"dismiss","source_ref":" "}`, false},
		{CardKindPlanProposal, `{"action":"receive","title":"draft"}`, true},
		{CardKindPlanProposal, `{"action":"plan","rows":[{"text":" "},{"text":"step"}]}`, true},
		{CardKindPlanProposal, `{"action":"plan","rows":[{"text":"step","paths":false}]}`, false},
		{CardKindHarnessImprovement, " \t ", true},
		{CardKindHarnessImprovement, `{"rows":[{"paths":1}]}`, false},
		{CardKindEscalationA3, `{"action":"approve_plan","request_id":1}`, false},
		{"unknown", `{}`, false},
	} {
		if got := IsCardActionExecutable(tc.kind, []byte(tc.raw), hasRows); got != tc.want {
			t.Errorf("%s %q: got %t, want %t", tc.kind, tc.raw, got, tc.want)
		}
	}
}

func TestChiefActionGateHintAndValidation(t *testing.T) {
	for _, tc := range []struct {
		raw               string
		executable, valid bool
	}{
		{`{"gate":"A1","action":"answer_question","letter_id":1,"answer":"yes"}`, true, true},
		{`{"gate":"A1","action":"answer_question","letter_id":1,"answer":" "}`, false, false},
		{`{"gate":"A1","action":"accept_proposal","letter_id":1}`, true, true},
		{`{"gate":"A2","action":"approve_plan","request_id":3}`, true, true},
		{`{"gate":"A2","action":"approve_submit"}`, false, false},
		{`{"gate":"A4","action":"merge_result","task_key":"VRN-2"}`, true, true},
		{`{"gate":"A3","action":"approve_plan","request_id":3}`, true, false},
		{`{"action":"merge_result","sha":"abc"}`, true, false},
		{`{"gate":"A4","action":"invalid"}`, false, false},
		{`{`, false, false},
	} {
		raw := json.RawMessage(tc.raw)
		hint := IsCardActionExecutable(CardKindGateDecision, raw, func([]string) bool { t.Fatal("gate_decision inspected plan rows"); return false })
		valid := validateGateDecisionPayload(raw) == nil
		if hint != tc.executable || valid != tc.valid {
			t.Errorf("%s: hint=%t valid=%t, want %t %t", tc.raw, hint, valid, tc.executable, tc.valid)
		}
	}
}
