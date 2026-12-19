package coordinator

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
)

type invalidChiefSchemaCase struct {
	name     string
	raw      string
	wantHint string
}

func assertInvalidChiefSchemaCases(t *testing.T, cases []invalidChiefSchemaCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateChiefTurnOutputJSON([]byte(tc.raw))
			if err == nil {
				t.Fatalf("expected schema error for %s, got nil", tc.name)
			}
			if !strings.Contains(err.Error(), tc.wantHint) {
				t.Fatalf("error %q does not mention %q", err.Error(), tc.wantHint)
			}
			if _, parseErr := ParseChiefTurnOutput(tc.raw); parseErr == nil {
				t.Fatalf("ParseChiefTurnOutput accepted invalid payload %s", tc.name)
			}
		})
	}
}

func buildAllValidKindsJSON(t *testing.T) string {
	t.Helper()
	allKinds := []string{
		CardKindDispatchBatch,
		CardKindPlanProposal,
		CardKindTriageIntake,
		CardKindUnblockConflict,
		CardKindRecoveryAction,
		CardKindEscalationL3,
		CardKindHarnessImprovement,
	}
	risks := []string{RiskLow, RiskMedium, RiskHigh}
	cards := make([]map[string]any, 0, len(allKinds))
	for i, kind := range allKinds {
		cards = append(cards, map[string]any{
			"kind":               kind,
			"priority":           i % 4,
			"risk_level":         risks[i%len(risks)],
			"dedupe_key":         fmt.Sprintf("card:%s:%d", kind, i),
			"state_digest":       "sha256:abc123",
			"task_key":           "VRN-451",
			"part_key":           "R1",
			"title":              "Card " + kind,
			"summary":            "Summary for " + kind,
			"rationale":          []string{"VRN-451"},
			"proposed_action":    map[string]any{"action": "noop"},
			"foil":               "Alternative option",
			"expires_in_seconds": 300,
		})
	}
	raw, err := json.Marshal(map[string]any{
		"turn_summary": "All valid card kinds",
		"silent":       false,
		"action_cards": cards,
	})
	if err != nil {
		t.Fatalf("marshal all kinds: %v", err)
	}
	return string(raw)
}

func TestChiefTurnOutputSchemaValidPayloads(t *testing.T) {
	t.Parallel()

	note600Runes := strings.Repeat("я", MaxChiefJournalNoteRunes)
	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "all valid kinds and optional fields",
			raw:  buildAllValidKindsJSON(t),
		},
		{
			name: "silent true with empty array",
			raw:  `{"turn_summary":"Система работает штатно","silent":true,"action_cards":[]}`,
		},
		{
			name: "silent true with null action_cards",
			raw:  `{"turn_summary":"Тихий ход","silent":true,"action_cards":null}`,
		},
		{
			name: "minimal card without optional fields",
			raw: `{"turn_summary":"Минимальная карточка","action_cards":[{` +
				`"kind":"plan_proposal","priority":2,"risk_level":"low","dedupe_key":"plan:1","title":"План"` +
				`}]}`,
		},
		{
			name: "card with null rationale",
			raw: `{"turn_summary":"Карточка без rationale","action_cards":[{` +
				`"kind":"dispatch_batch","priority":1,"risk_level":"medium","dedupe_key":"d:1","title":"Запуск","rationale":null` +
				`}]}`,
		},
		{
			name: "card with string rationale",
			raw: `{"turn_summary":"Карточка со строковым rationale","action_cards":[{` +
				`"kind":"plan_proposal","priority":1,"risk_level":"low","dedupe_key":"k1","title":"Ok","rationale":"VRN-451"` +
				`}]}`,
		},
		{
			name: "journal_note null",
			raw:  `{"turn_summary":"ok","silent":true,"action_cards":[],"journal_note":null}`,
		},
		{
			name: "journal_note string exactly 600 cyrillic runes",
			raw:  fmt.Sprintf(`{"turn_summary":"ok","silent":true,"action_cards":[],"journal_note":%q}`, note600Runes),
		},
		{
			name: "journal_note object with body_markdown and refs",
			raw: `{"turn_summary":"ok","silent":true,"action_cards":[],"journal_note":{` +
				`"title":"Наблюдение","body_markdown":"Волна VRN-451 стабильна","refs":["VRN-451"],"pinned":true` +
				`}}`,
		},
		{
			name: "journal_note object with body alias and null refs",
			raw:  `{"turn_summary":"ok","silent":true,"action_cards":[],"journal_note":{"body":"Заметка","refs":null}}`,
		},
		{
			name: "journal_note object with text alias",
			raw:  `{"turn_summary":"ok","silent":true,"action_cards":[],"journal_note":{"text":"Краткая заметка"}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateChiefTurnOutputJSON([]byte(tc.raw)); err != nil {
				t.Fatalf("ValidateChiefTurnOutputJSON unexpected error: %v", err)
			}
			fenced := "```vrn-actions\n" + tc.raw + "\n```"
			if _, err := ParseChiefTurnOutput(fenced); err != nil {
				t.Fatalf("ParseChiefTurnOutput unexpected error: %v", err)
			}
		})
	}
}

func TestChiefTurnOutputSchemaInvalidRootAndJournal(t *testing.T) {
	t.Parallel()

	tooManyCards := make([]map[string]any, MaxChiefCardsPerTurn+1)
	for i := range tooManyCards {
		tooManyCards[i] = map[string]any{
			"kind":       CardKindPlanProposal,
			"priority":   2,
			"risk_level": RiskLow,
			"dedupe_key": fmt.Sprintf("k:%d", i),
			"title":      fmt.Sprintf("Card %d", i),
		}
	}
	tooManyRaw, err := json.Marshal(map[string]any{
		"turn_summary": "Too many cards",
		"action_cards": tooManyCards,
	})
	if err != nil {
		t.Fatalf("marshal tooManyCards: %v", err)
	}
	note601Runes := strings.Repeat("я", MaxChiefJournalNoteRunes+1)

	assertInvalidChiefSchemaCases(t, []invalidChiefSchemaCase{
		{
			name:     "extra unknown root field",
			raw:      `{"turn_summary":"ok","action_cards":[],"confidence":0.9}`,
			wantHint: "confidence",
		},
		{
			name:     "missing turn_summary",
			raw:      `{"silent":true,"action_cards":[]}`,
			wantHint: "turn_summary",
		},
		{
			name:     "empty turn_summary",
			raw:      `{"turn_summary":"","silent":true,"action_cards":[]}`,
			wantHint: "turn_summary",
		},
		{
			name:     "whitespace-only turn_summary",
			raw:      `{"turn_summary":"   \t\n ","silent":true,"action_cards":[]}`,
			wantHint: "turn_summary",
		},
		{
			name:     "missing action_cards",
			raw:      `{"turn_summary":"ok","silent":true}`,
			wantHint: "action_cards",
		},
		{
			name:     "wrong type silent string",
			raw:      `{"turn_summary":"ok","silent":"yes","action_cards":[]}`,
			wantHint: "silent",
		},
		{
			name:     "wrong type action_cards object",
			raw:      `{"turn_summary":"ok","action_cards":{}}`,
			wantHint: "action_cards",
		},
		{
			name:     "too many action_cards",
			raw:      string(tooManyRaw),
			wantHint: "action_cards",
		},
		{
			name:     "extra unknown journal_note object field",
			raw:      `{"turn_summary":"ok","silent":true,"action_cards":[],"journal_note":{"body_markdown":"hi","unknown_key":1}}`,
			wantHint: "journal_note",
		},
		{
			name:     "journal_note string exceeds 600 runes",
			raw:      fmt.Sprintf(`{"turn_summary":"ok","silent":true,"action_cards":[],"journal_note":%q}`, note601Runes),
			wantHint: "journal_note",
		},
		{
			name:     "journal_note object body_markdown exceeds 600 runes",
			raw:      fmt.Sprintf(`{"turn_summary":"ok","silent":true,"action_cards":[],"journal_note":{"body_markdown":%q}}`, note601Runes),
			wantHint: "journal_note",
		},
		{
			name:     "journal_note wrong type number",
			raw:      `{"turn_summary":"ok","silent":true,"action_cards":[],"journal_note":42}`,
			wantHint: "journal_note",
		},
		{
			name:     "trailing JSON data",
			raw:      `{"turn_summary":"ok","silent":true,"action_cards":[]}{"extra":1}`,
			wantHint: "trailing data",
		},
	})
}

func TestChiefTurnOutputSchemaInvalidActionCards(t *testing.T) {
	t.Parallel()

	longTitle := strings.Repeat("a", MaxChiefCardTitleBytes+1)
	assertInvalidChiefSchemaCases(t, []invalidChiefSchemaCase{
		{
			name:     "unknown kind",
			raw:      `{"turn_summary":"ok","action_cards":[{"kind":"run_shell","priority":1,"risk_level":"low","dedupe_key":"k1","title":"Bad"}]}`,
			wantHint: "kind",
		},
		{
			name:     "uppercase kind rejected",
			raw:      `{"turn_summary":"ok","action_cards":[{"kind":"DISPATCH_BATCH","priority":1,"risk_level":"low","dedupe_key":"k1","title":"Bad"}]}`,
			wantHint: "kind",
		},
		{
			name:     "invalid risk_level value",
			raw:      `{"turn_summary":"ok","action_cards":[{"kind":"plan_proposal","priority":1,"risk_level":"critical","dedupe_key":"k1","title":"Bad"}]}`,
			wantHint: "risk_level",
		},
		{
			name:     "empty risk_level rejected",
			raw:      `{"turn_summary":"ok","action_cards":[{"kind":"plan_proposal","priority":1,"risk_level":"","dedupe_key":"k1","title":"Bad"}]}`,
			wantHint: "risk_level",
		},
		{
			name:     "extra unknown card field",
			raw:      `{"turn_summary":"ok","action_cards":[{"kind":"plan_proposal","priority":1,"risk_level":"low","dedupe_key":"k1","title":"Ok","extra_flag":true}]}`,
			wantHint: "extra_flag",
		},
		{
			name:     "missing required card dedupe_key",
			raw:      `{"turn_summary":"ok","action_cards":[{"kind":"plan_proposal","priority":1,"risk_level":"low","title":"Ok"}]}`,
			wantHint: "dedupe_key",
		},
		{
			name:     "whitespace-only card title",
			raw:      `{"turn_summary":"ok","action_cards":[{"kind":"plan_proposal","priority":1,"risk_level":"low","dedupe_key":"k1","title":"   "}]}`,
			wantHint: "title",
		},
		{
			name:     "title exceeds max length",
			raw:      fmt.Sprintf(`{"turn_summary":"ok","action_cards":[{"kind":"plan_proposal","priority":1,"risk_level":"low","dedupe_key":"k1","title":%q}]}`, longTitle),
			wantHint: "title",
		},
		{
			name:     "wrong type priority float",
			raw:      `{"turn_summary":"ok","action_cards":[{"kind":"plan_proposal","priority":1.5,"risk_level":"low","dedupe_key":"k1","title":"Ok"}]}`,
			wantHint: "priority",
		},
		{
			name:     "priority out of range high",
			raw:      `{"turn_summary":"ok","action_cards":[{"kind":"plan_proposal","priority":4,"risk_level":"low","dedupe_key":"k1","title":"Ok"}]}`,
			wantHint: "priority",
		},
		{
			name:     "priority out of range negative",
			raw:      `{"turn_summary":"ok","action_cards":[{"kind":"plan_proposal","priority":-1,"risk_level":"low","dedupe_key":"k1","title":"Ok"}]}`,
			wantHint: "priority",
		},
		{
			name:     "wrong type rationale number",
			raw:      `{"turn_summary":"ok","action_cards":[{"kind":"plan_proposal","priority":1,"risk_level":"low","dedupe_key":"k1","title":"Ok","rationale":123}]}`,
			wantHint: "rationale",
		},
		{
			name:     "wrong type rationale object",
			raw:      `{"turn_summary":"ok","action_cards":[{"kind":"plan_proposal","priority":1,"risk_level":"low","dedupe_key":"k1","title":"Ok","rationale":{"a":1}}]}`,
			wantHint: "rationale",
		},
		{
			name:     "wrong type rationale item number",
			raw:      `{"turn_summary":"ok","action_cards":[{"kind":"plan_proposal","priority":1,"risk_level":"low","dedupe_key":"k1","title":"Ok","rationale":[123]}]}`,
			wantHint: "rationale",
		},
		{
			name:     "wrong type proposed_action array",
			raw:      `{"turn_summary":"ok","action_cards":[{"kind":"plan_proposal","priority":1,"risk_level":"low","dedupe_key":"k1","title":"Ok","proposed_action":["bad"]}]}`,
			wantHint: "proposed_action",
		},
		{
			name:     "wrong type expires_in_seconds negative",
			raw:      `{"turn_summary":"ok","action_cards":[{"kind":"plan_proposal","priority":1,"risk_level":"low","dedupe_key":"k1","title":"Ok","expires_in_seconds":-5}]}`,
			wantHint: "expires_in_seconds",
		},
	})
}

func TestChiefTurnOutputSchemaConcurrentInit(t *testing.T) {
	t.Parallel()

	payload := []byte(`{"turn_summary":"concurrent check","silent":true,"action_cards":[]}`)
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- ValidateChiefTurnOutputJSON(payload)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent ValidateChiefTurnOutputJSON failed: %v", err)
		}
	}
}

func TestChiefTurnOutputStringRationaleNormalization(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		raw           string
		wantRationale []string
	}{
		{
			name: "short task reference string",
			raw: `{"turn_summary":"ok","action_cards":[{` +
				`"kind":"plan_proposal","priority":1,"risk_level":"low","dedupe_key":"k1","title":"Ok","rationale":"VRN-451"` +
				`}]}`,
			wantRationale: []string{"VRN-451"},
		},
		{
			name: "real world multi-sentence string rationale with whitespace",
			raw: `{"turn_summary":"Escalation needed","action_cards":[{` +
				`"kind":"escalation_l3","priority":0,"risk_level":"high","dedupe_key":"esc:528",` +
				`"title":"Unblock VRN-528","foil":"Wait for next wave","expires_in_seconds":600,` +
				`"rationale":"  VRN-528: LLM emitted rationale as a plain string instead of array  "` +
				`}]}`,
			wantRationale: []string{"VRN-528: LLM emitted rationale as a plain string instead of array"},
		},
		{
			name: "empty string rationale normalizes to empty slice",
			raw: `{"turn_summary":"ok","action_cards":[{` +
				`"kind":"plan_proposal","priority":2,"risk_level":"low","dedupe_key":"k2","title":"Ok","rationale":""` +
				`}]}`,
			wantRationale: []string{},
		},
		{
			name: "whitespace-only string rationale normalizes to empty slice",
			raw: `{"turn_summary":"ok","action_cards":[{` +
				`"kind":"plan_proposal","priority":2,"risk_level":"low","dedupe_key":"k3","title":"Ok","rationale":" \t\n "` +
				`}]}`,
			wantRationale: []string{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateChiefTurnOutputJSON([]byte(tc.raw)); err != nil {
				t.Fatalf("ValidateChiefTurnOutputJSON unexpected error: %v", err)
			}
			out, err := ParseChiefTurnOutput("```vrn-actions\n" + tc.raw + "\n```")
			if err != nil {
				t.Fatalf("ParseChiefTurnOutput unexpected error: %v", err)
			}
			if len(out.ActionCards) != 1 {
				t.Fatalf("expected 1 action card, got %d", len(out.ActionCards))
			}
			got := out.ActionCards[0].Rationale
			if got == nil {
				t.Fatalf("expected non-nil rationale slice, got nil")
			}
			if diff := cmp.Diff(tc.wantRationale, got); diff != "" {
				t.Fatalf("rationale (-want +got):\n%s", diff)
			}
		})
	}

	unchanged := []byte(`{"turn_summary":"ok","action_cards":[{"kind":"plan_proposal","priority":1,"risk_level":"low","dedupe_key":"k4","title":"Ok","rationale":["VRN-451"]}]}`)
	gotBytes, err := ValidateAndNormalizeChiefTurnOutputJSON(unchanged)
	if err != nil {
		t.Fatalf("ValidateAndNormalizeChiefTurnOutputJSON array rationale: %v", err)
	}
	if !bytes.Equal(gotBytes, unchanged) {
		t.Fatalf("expected original payload without re-encoding, got %s", string(gotBytes))
	}

	withBigInt := []byte(`{"turn_summary":"ok","action_cards":[{"kind":"plan_proposal","priority":1,"risk_level":"low","dedupe_key":"k5","title":"Ok","rationale":"VRN-528","proposed_action":{"big_id":9007199254740993}}]}`)
	normBytes, err := ValidateAndNormalizeChiefTurnOutputJSON(withBigInt)
	if err != nil {
		t.Fatalf("ValidateAndNormalizeChiefTurnOutputJSON big int: %v", err)
	}
	if !strings.Contains(string(normBytes), `"big_id":9007199254740993`) {
		t.Fatalf("expected large integer preserved verbatim, got %s", string(normBytes))
	}
	if !strings.Contains(BuildChiefPrompt([]byte(`{}`), false), `in "rationale" (JSON array of strings`) {
		t.Fatalf("BuildChiefPrompt should specify JSON array of strings format for rationale")
	}
}
