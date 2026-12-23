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

func TestOutputChiefFenceLines(t *testing.T) {
	const payload = `{"turn_summary":"готово","action_cards":[]}`
	const block = "```vrn-actions\n" + payload + "\n```"
	for name, raw := range map[string]string{
		"inline example": "Разбор ```vrn-actions перед ответом\nЛишний текст\n" + block,
		"case and CRLF":  "İтог\r\n  ```VRN-ACTIONS  \r\n" + payload + "\r\n  ```\r\nГотово",
		"exact language": "```vrn-actions-extra\n{}\n```\n" + block,
		"fenced example": "````markdown\n```vrn-actions\n{}\n```\n````\n" + block,
		"long fence":     "````vrn-actions\n" + payload + "\n````",
		"prefer named":   "```json\n{}\n```\n" + block + "\n```json\n{}\n```",
	} {
		t.Run(name, func(t *testing.T) {
			out, err := ParseChiefTurnOutput(raw)
			if err != nil || out.TurnSummary != "готово" {
				t.Fatalf("output=%+v err=%v", out, err)
			}
		})
	}
	for name, raw := range map[string]string{
		"duplicate":          block + "\n" + block,
		"duplicate fallback": strings.ReplaceAll(block+"\n"+block, "vrn-actions", "json"),
		"no fallback after incomplete named block": "```json\n" + payload + "\n```\n```vrn-actions\n" + payload,
		"other fence is not a close":               "```vrn-actions\n" + payload + "\n```go\nexample\n```",
		"second object":                            "```vrn-actions\n" + payload + "\n{}\n```",
		"comment":                                  "```vrn-actions\n" + payload + "\nлишний текст\n```",
		"inline close":                             "```vrn-actions\n" + payload + "```",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseChiefTurnOutput(raw); err == nil {
				t.Fatal("accepted ambiguous or malformed output")
			}
		})
	}
}

func TestOutputChiefPreservesMarkdownInsideJSON(t *testing.T) {
	const summary = "Пояснение ```vrn-actions и ```json, а также ```."
	payload, err := json.Marshal(map[string]any{"turn_summary": summary, "action_cards": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{string(payload), "```vrn-actions\n" + string(payload) + "\n```"} {
		out, err := ParseChiefTurnOutput(raw)
		if err != nil || out.TurnSummary != summary {
			t.Fatalf("output=%+v err=%v", out, err)
		}
	}
}
