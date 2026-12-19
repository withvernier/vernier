package coordinator

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestChiefCardContractByMode(t *testing.T) {
	mainPrompt := BuildChiefPrompt([]byte("{}"), false)
	intakePrompt := BuildChiefPrompt([]byte("{}"), true)
	schema := ChiefTurnOutputSchema().Properties["action_cards"].Items
	for _, field := range schema.Required {
		if !strings.Contains(mainPrompt, field) || !strings.Contains(intakePrompt, field) {
			t.Errorf("missing required field %s", field)
		}
	}
	allowed := []string{CardKindTriageIntake, CardKindPlanProposal, CardKindEscalationA3, CardKindEscalationL3}
	for _, value := range schema.Properties["kind"].Enum {
		kind := value.(string)
		if !ValidCardKind(kind) || !strings.Contains(mainPrompt, kind) {
			t.Errorf("missing kind %s", kind)
		}
		want := slices.Contains(allowed, kind)
		if strings.Contains(intakePrompt, kind) != want {
			t.Errorf("incorrect intake instructions for %s", kind)
		}
		raw := fmt.Sprintf(`{"turn_summary":"ok","action_cards":[{"kind":%q,"priority":1,"title":"t","risk_level":"low","dedupe_key":"k"}]}`, kind)
		if _, err := ParseIntakeTurnOutput(raw); (err == nil) != want {
			t.Errorf("intake %s: %v", kind, err)
		}
	}
	if len(chiefKindEnum(true)) != len(allowed) {
		t.Fatal("unexpected set of intake actions")
	}
}

func TestChiefHarnessPayloadNesting(t *testing.T) {
	const base = `{"turn_summary":"ok","action_cards":[{"kind":"harness_improvement","priority":2,"title":"t","risk_level":"low","dedupe_key":"k",%s}]}`
	for _, bad := range []string{`"friction_ids":[12],"body":"test"`, `"proposed_action":{"friction_ids":["invalid"]}`, `"proposed_action":{"body":false}`} {
		if _, err := ParseChiefTurnOutput(fmt.Sprintf(base, bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	prompt := BuildChiefPrompt([]byte("{}"), false)
	for key := range harnessPayloadSchema().Properties {
		if !strings.Contains(prompt, key) {
			t.Errorf("missing harness field %s", key)
		}
	}
	if _, err := ParseChiefTurnOutput(fmt.Sprintf(base, `"proposed_action":{"body":"test","friction_ids":[12]}`)); err != nil {
		t.Fatalf("nested payload rejected: %v", err)
	}
}

func TestChiefMissingCardFieldPath(t *testing.T) {
	const raw = `{"turn_summary":"ok","action_cards":[{"kind":"harness_improvement","title":"t","risk_level":"low","dedupe_key":"k","body":"test","friction_ids":[12]}]}`
	if _, err := ParseChiefTurnOutput(raw); err == nil || !strings.Contains(err.Error(), "action_cards[0].priority") {
		t.Fatalf("missing field path: %v", err)
	}
}
