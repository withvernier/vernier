package coordinator

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestOutputEnvelopeAndBlockPriority(t *testing.T) {
	const actions = `{"turn_summary":"act","action_cards":[]}`
	const digest = `{"title":"report","body_markdown":"summary"}`
	raw := "intro\n```json\n{}\n```\n```VRN-ACTIONS\n" + actions + "\n```\n```vrn-journal\n" + digest + "\n```"
	envelope, err := json.Marshal(map[string]string{"result": raw})
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{raw, string(envelope)} {
		if out, err := ParseChiefTurnOutput(text); err != nil || out.TurnSummary != "act" {
			t.Fatalf("actions = %+v, %v", out, err)
		}
		if out, err := ParseJournalDigestOutput(text); err != nil || out.Title != "report" {
			t.Fatalf("journal = %+v, %v", out, err)
		}
		var row struct{}
		if err := decodeStrictIntake(text, &row, "ChunkExtract"); err == nil {
			t.Fatal("intake accepted surrounding prose")
		}
	}
	if out, err := ParseJournalDigestOutput("```json\n" + digest + "\n```"); err != nil || out.Title != "report" {
		t.Fatalf("json fallback = %+v, %v", out, err)
	}
}

func TestOutputRejectsTrailingDataAndUnknownFields(t *testing.T) {
	const extra = `{} {}`
	if _, err := ParseChiefTurnOutput(extra); err == nil || err.Error() != "invalid vrn-actions JSON: trailing data" {
		t.Fatalf("actions: %v", err)
	}
	if _, err := ParseJournalDigestOutput(extra); err == nil || err.Error() != "некорректный JSON vrn-journal: лишние данные" {
		t.Fatalf("journal: %v", err)
	}
	var note ChiefJournalNote
	if err := note.UnmarshalJSON([]byte(extra)); err == nil || err.Error() != "trailing data in journal_note" {
		t.Fatalf("journal note: %v", err)
	}
	for _, raw := range []string{extra, `{"unknown":true}`} {
		_, err := ParseStrictChunkExtract(raw, 0, 10)
		var validation *IntakeValidationError
		if !errors.As(err, &validation) || !strings.HasPrefix(validation.Reason, "нарушение JSON Schema ChunkExtract: ") {
			t.Fatalf("intake %q: %v", raw, err)
		}
	}
	if _, err := ParseJournalDigestOutput(`{"title":"x","body_markdown":"y","unknown":true}`); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("journal: %v", err)
	}
}

func TestOutputKeepsLargeIDsDuringRationaleNormalization(t *testing.T) {
	const raw = `{"turn_summary":"ok","action_cards":[{"kind":"plan_proposal","priority":1,"risk_level":"low","dedupe_key":"test","title":"task","rationale":"reason","proposed_action":{"id":9007199254740993}}]}`
	out, err := ParseChiefTurnOutput(raw)
	if err != nil || len(out.ActionCards) != 1 || string(out.ActionCards[0].ProposedAction) != `{"id":9007199254740993}` {
		t.Fatalf("actions = %+v, %v", out, err)
	}
}
