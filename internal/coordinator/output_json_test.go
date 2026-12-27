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

func TestOutputChiefRawMultiObjectRecoveryAndGuards(t *testing.T) {
	const finalGood = `{"turn_summary":"Итог хода готов","silent":true,"action_cards":[]}`
	const draftEmpty = `{"turn_summary":"Проверяю статус","silent":true,"action_cards":[]}`
	const withCard = `{"turn_summary":"Есть карточка","action_cards":[{"kind":"plan_proposal","priority":1,"risk_level":"low","dedupe_key":"k1","title":"План"}]}`

	// 1. Intermediate non-Chief JSON + final valid ChiefTurnOutput -> recovers cleanly.
	out, err := ParseChiefTurnOutput(`{"step":"inspect","ok":true}` + "\n" + finalGood)
	if err != nil || out.TurnSummary != "Итог хода готов" || !out.Silent {
		t.Fatalf("intermediate + final = (%+v, %v)", out, err)
	}
	// 2. Duplicate raw valid ChiefTurnOutput -> recovers cleanly.
	out, err = ParseChiefTurnOutput(withCard + "\n" + withCard)
	if err != nil || out.TurnSummary != "Есть карточка" || len(out.ActionCards) != 1 {
		t.Fatalf("duplicate raw = (%+v, %v)", out, err)
	}
	// 3. Draft empty-cards ChiefTurnOutput + final ChiefTurnOutput with card -> recovers final.
	out, err = ParseChiefTurnOutput(draftEmpty + "\n" + withCard)
	if err != nil || out.TurnSummary != "Есть карточка" || len(out.ActionCards) != 1 {
		t.Fatalf("draft + final = (%+v, %v)", out, err)
	}
	// 4. Trailing non-Chief object after valid ChiefTurnOutput -> MUST stay rejected (format retry path).
	if _, err := ParseChiefTurnOutput(finalGood + ` {"private":"secret"}`); err == nil || err.Error() != "invalid vrn-actions JSON: trailing data" {
		t.Fatalf("valid + trailing garbage err = %v, want trailing data", err)
	}
	// 5. Earlier object with conflicting action_cards -> MUST fail closed (never drop cards silently).
	if _, err := ParseChiefTurnOutput(withCard + "\n" + finalGood); err == nil || err.Error() != "invalid vrn-actions JSON: trailing data" {
		t.Fatalf("conflicting earlier cards err = %v, want trailing data", err)
	}
	// 6. Diagnostic string never leaks payload text or secrets.
	diag := DiagnoseChiefOutputFormat(finalGood + ` {"token":"ghp_supersecretvalue123456"}`)
	if strings.Contains(diag, "supersecret") || strings.Contains(diag, "Итог") || !strings.Contains(diag, "json_objects=2") || !strings.Contains(diag, "fenced=false") {
		t.Fatalf("unexpected diagnostic string: %q", diag)
	}
}
