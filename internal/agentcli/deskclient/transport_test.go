package deskclient

import (
	"encoding/json"
	"testing"
)

func TestReviewAndPartFactSheetPropagation(t *testing.T) {
	sheetJSON := json.RawMessage(`{"base_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","head_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","summary":{"files_changed":1}}`)

	var st State
	st.Project = "demo"
	st.Data.Rev = 5
	st.Data.Tasks = []Task{{
		ID:      "task-1",
		Number:  42,
		Plan:    1,
		Verdict: "approve",
		Parts: []Part{{
			Key:       "R1",
			State:     "review",
			Request:   101,
			FactSheet: sheetJSON,
		}},
		History: []Review{
			{
				ID:        101,
				Plan:      1,
				Key:       "R1",
				Body:      "Implemented R1",
				FactSheet: sheetJSON,
			},
			{
				ID:        102,
				Plan:      1,
				Key:       "R2",
				Body:      "No sheet",
				FactSheet: json.RawMessage(`null`),
			},
		},
	}}

	c := Client{Origin: "http://127.0.0.1:4193"}

	// Review with non-empty fact_sheet exposes it even when scenario evidence is empty.
	out, err := c.Review(st, 101)
	if err != nil {
		t.Fatalf("Review(101): %v", err)
	}
	gotSheet, ok := out["fact_sheet"].(json.RawMessage)
	if !ok || string(gotSheet) != string(sheetJSON) {
		t.Fatalf("expected fact_sheet %s, got %#v", string(sheetJSON), out["fact_sheet"])
	}

	// Review with null/empty fact_sheet omits the key.
	outNull, err := c.Review(st, 102)
	if err != nil {
		t.Fatalf("Review(102): %v", err)
	}
	if _, exists := outNull["fact_sheet"]; exists {
		t.Fatalf("expected fact_sheet omitted for null value, got %#v", outNull["fact_sheet"])
	}

	// Round-trip JSON for Part and Review preserves fact_sheet for vrn agent show output.
	rawPart, err := json.Marshal(st.Data.Tasks[0].Parts[0])
	if err != nil {
		t.Fatalf("marshal part: %v", err)
	}
	var decodedPart Part
	if err := json.Unmarshal(rawPart, &decodedPart); err != nil {
		t.Fatalf("unmarshal part: %v", err)
	}
	if string(decodedPart.FactSheet) != string(sheetJSON) {
		t.Fatalf("part fact_sheet round-trip mismatch: got %s want %s", decodedPart.FactSheet, sheetJSON)
	}
}
