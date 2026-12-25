package mail

import (
	"encoding/json"
	"slices"
	"testing"
)

func buildLettersFilterFixture() json.RawMessage {
	return json.RawMessage(`{
		"rev": 99,
		"tasks": [
			{
				"id": "t-open", "number": 1, "state": "results_due",
				"parts": [{"key": "R1", "depends": ["VRN-2"]}]
			},
			{"id": "t-closed-dep", "number": 2, "state": "evidence_complete", "updated_rev": 5},
			{"id": "t-closed-new", "number": 3, "state": "cancelled", "closed_status": "cancelled", "updated_rev": 30},
			{"id": "t-closed-old", "number": 4, "state": "cancelled", "closed_status": "cancelled", "updated_rev": 10}
		],
		"letters": [
			{"id": 10, "status": "linked", "task": "t-open", "body": "open body"},
			{"id": 11, "status": "accepted", "task": "t-closed-dep", "body": "dep body"},
			{"id": 12, "status": "linked", "task": "t-closed-new", "body": "new closed body"},
			{"id": 13, "status": "linked", "task": "t-closed-old", "body": "old closed body"},
			{"id": 14, "status": "pending", "task": "t-closed-old", "body": "pending on closed body"},
			{"id": 15, "status": "accepted", "task": null, "body": "null task body"},
			{"id": 16, "status": "accepted", "body": "missing task body"},
			{"id": 17, "status": "archived", "task": "", "body": "empty task body"},
			{"id": 18, "status": "linked", "task": "t-unknown", "body": "unknown task body"}
		],
		"sources": []
	}`)
}

func extractLetterIDs(t *testing.T, raw json.RawMessage) []int64 {
	t.Helper()
	var doc struct {
		Letters []map[string]json.RawMessage `json:"letters"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal projected state: %v", err)
	}
	ids := make([]int64, 0, len(doc.Letters))
	for _, letter := range doc.Letters {
		ids = append(ids, jsonInt64Field(letter, "id"))
	}
	return ids
}

func TestProjectStateDataFiltersLettersMatchingSelectedTasks(t *testing.T) {
	raw := buildLettersFilterFixture()

	cases := []struct {
		name    string
		opts    StateOptions
		wantIDs []int64
	}{
		{
			name:    "summary_closed_limit_negative_keeps_all",
			opts:    StateOptions{Mode: StateModeSummary, ClosedLimit: -1, IncludeSources: false},
			wantIDs: []int64{10, 11, 12, 13, 14, 15, 16, 17, 18},
		},
		{
			name:    "summary_closed_limit_zero_filters_omitted_tasks",
			opts:    StateOptions{Mode: StateModeSummary, ClosedLimit: 0, IncludeSources: false},
			wantIDs: []int64{10, 11, 14, 15, 16, 17},
		},
		{
			name:    "summary_closed_limit_one_keeps_top_closed_task_letters",
			opts:    StateOptions{Mode: StateModeSummary, ClosedLimit: 1, IncludeSources: false},
			wantIDs: []int64{10, 11, 12, 14, 15, 16, 17},
		},
		{
			name:    "full_mode_closed_limit_zero_filters_omitted_tasks",
			opts:    StateOptions{Mode: StateModeFull, ClosedLimit: 0, IncludeSources: true},
			wantIDs: []int64{10, 11, 14, 15, 16, 17},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := projectStateData(raw, tc.opts)
			if err != nil {
				t.Fatalf("projectStateData: %v", err)
			}
			gotIDs := extractLetterIDs(t, out)
			if !slices.Equal(gotIDs, tc.wantIDs) {
				t.Fatalf("letter IDs = %v, want %v", gotIDs, tc.wantIDs)
			}
		})
	}
}

func TestProjectStateDataLettersEmptyEncodedAsEmptyArray(t *testing.T) {
	rawAllFiltered := json.RawMessage(`{
		"rev": 10,
		"tasks": [
			{"id": "t-closed", "number": 1, "state": "cancelled", "closed_status": "cancelled"}
		],
		"letters": [
			{"id": 1, "status": "linked", "task": "t-closed", "body": "closed letter"},
			{"id": 2, "status": "accepted", "task": "t-other", "body": "other letter"}
		],
		"sources": []
	}`)

	for _, omitBodies := range []bool{false, true} {
		out, err := projectStateData(rawAllFiltered, StateOptions{
			Mode:             StateModeSummary,
			ClosedLimit:      0,
			IncludeSources:   false,
			OmitLetterBodies: omitBodies,
		})
		if err != nil {
			t.Fatalf("omitBodies=%v: projectStateData: %v", omitBodies, err)
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(out, &doc); err != nil {
			t.Fatalf("omitBodies=%v: unmarshal: %v", omitBodies, err)
		}
		if got := string(doc["letters"]); got != "[]" {
			t.Fatalf("omitBodies=%v: letters raw JSON = %s, want []", omitBodies, got)
		}
	}

	rawAlreadyEmpty := json.RawMessage(`{"rev":11,"tasks":[],"letters":[],"sources":[]}`)
	out, err := projectStateData(rawAlreadyEmpty, StateOptions{
		Mode:             StateModeSummary,
		ClosedLimit:      0,
		IncludeSources:   false,
		OmitLetterBodies: true,
	})
	if err != nil {
		t.Fatalf("already empty projectStateData: %v", err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("already empty unmarshal: %v", err)
	}
	if got := string(doc["letters"]); got != "[]" {
		t.Fatalf("already empty letters raw JSON = %s, want []", got)
	}
}

func TestProjectStateDataLettersFilterWithOmitLetterBodies(t *testing.T) {
	raw := buildLettersFilterFixture()

	optsFilteredOmit := StateOptions{
		Mode:             StateModeSummary,
		ClosedLimit:      0,
		IncludeSources:   false,
		OmitLetterBodies: true,
	}
	out, err := projectStateData(raw, optsFilteredOmit)
	if err != nil {
		t.Fatalf("projectStateData filtered+omit: %v", err)
	}
	wantIDs := []int64{10, 11, 14, 15, 16, 17}
	if gotIDs := extractLetterIDs(t, out); !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("filtered+omit letter IDs = %v, want %v", gotIDs, wantIDs)
	}

	var doc struct {
		Letters []map[string]json.RawMessage `json:"letters"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("unmarshal filtered+omit: %v", err)
	}
	for i, letter := range doc.Letters {
		if _, hasBody := letter["body"]; hasBody {
			t.Fatalf("letter[%d] (id=%d) leaked body field", i, jsonInt64Field(letter, "id"))
		}
	}

	secondPass, err := projectStateData(out, optsFilteredOmit)
	if err != nil {
		t.Fatalf("second pass projectStateData: %v", err)
	}
	if string(secondPass) != string(out) {
		t.Fatalf("filtered+omit projection is not idempotent:\nfirst:  %s\nsecond: %s", out, secondPass)
	}

	// ClosedLimit < 0 with OmitLetterBodies=true keeps all letters while still stripping bodies.
	outAllOmit, err := projectStateData(raw, StateOptions{
		Mode:             StateModeSummary,
		ClosedLimit:      -1,
		IncludeSources:   false,
		OmitLetterBodies: true,
	})
	if err != nil {
		t.Fatalf("projectStateData all+omit: %v", err)
	}
	wantAllIDs := []int64{10, 11, 12, 13, 14, 15, 16, 17, 18}
	if gotIDs := extractLetterIDs(t, outAllOmit); !slices.Equal(gotIDs, wantAllIDs) {
		t.Fatalf("all+omit letter IDs = %v, want %v", gotIDs, wantAllIDs)
	}
	var allDoc struct {
		Letters []map[string]json.RawMessage `json:"letters"`
	}
	if err := json.Unmarshal(outAllOmit, &allDoc); err != nil {
		t.Fatalf("unmarshal all+omit: %v", err)
	}
	for i, letter := range allDoc.Letters {
		if _, hasBody := letter["body"]; hasBody {
			t.Fatalf("all+omit letter[%d] (id=%d) leaked body field", i, jsonInt64Field(letter, "id"))
		}
	}
}

func TestProjectStateDataLettersWithoutTasksField(t *testing.T) {
	raw := json.RawMessage(`{
		"rev": 5,
		"letters": [
			{"id": 1, "status": "pending", "task": "t-1", "body": "keep pending"},
			{"id": 2, "status": "accepted", "task": null, "body": "keep untasked"},
			{"id": 3, "status": "linked", "task": "t-1", "body": "drop linked"}
		]
	}`)
	out, err := projectStateData(raw, StateOptions{
		Mode:           StateModeSummary,
		ClosedLimit:    0,
		IncludeSources: false,
	})
	if err != nil {
		t.Fatalf("projectStateData without tasks: %v", err)
	}
	wantIDs := []int64{1, 2}
	if gotIDs := extractLetterIDs(t, out); !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("without tasks letter IDs = %v, want %v", gotIDs, wantIDs)
	}
}
