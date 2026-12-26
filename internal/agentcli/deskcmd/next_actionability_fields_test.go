package deskcmd

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"vernier/internal/desk/projection"
)

func TestNextActionabilityFieldsJSONRoundTrip(t *testing.T) {
	raw := `{
		"task_id": "task-1242",
		"number": 1242,
		"code": "VRN-1242",
		"title": "Parity fields",
		"lifecycle": "open",
		"primary_part": "R2",
		"phase": "blocked",
		"group": "other",
		"owner": {"kind": "agent", "id": "agent-1"},
		"reason": "schedule_path_conflict",
		"action_scope": "agent_worker",
		"blocked_by_task": "VRN-1200",
		"blocked_by_part": "R1",
		"blocked_hint": "waiting for overlapping path internal/agentcli/deskcmd/next_actionability.go",
		"secondary_parts": [
			{
				"part": "R3",
				"phase": "review",
				"group": "mine",
				"owner": {"kind": "human", "id": "operator-1"},
				"primary_action": "review_result",
				"available_actions": ["review_result", "return"],
				"reason": "result_review_due",
				"action_scope": "desk_operator",
				"completion": {"accepted": false, "merge_verified": false, "deployment_confirmed": false}
			},
			{
				"part": "R4",
				"phase": "blocked",
				"group": "other",
				"owner": {"kind": "agent", "id": "agent-2"},
				"reason": "schedule_pending_result",
				"blocked_by_task": "VRN-1201",
				"blocked_by_part": "R2",
				"blocked_hint": "pending review on prerequisite task",
				"completion": {"accepted": false, "merge_verified": false, "deployment_confirmed": false}
			},
			{
				"part": "R1",
				"phase": "done",
				"group": "past",
				"owner": {"kind": "none"},
				"reason": "evidence_complete",
				"completion": {"accepted": true, "merge_verified": true, "deployment_confirmed": false}
			}
		],
		"completion": {"accepted": false, "merge_verified": false, "deployment_confirmed": false}
	}`

	var got nextTaskActionability
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal nextTaskActionability: %v", err)
	}

	if got.ActionScope != "agent_worker" ||
		got.BlockedByTask != "VRN-1200" ||
		got.BlockedByPart != "R1" ||
		got.BlockedHint != "waiting for overlapping path internal/agentcli/deskcmd/next_actionability.go" {
		t.Fatalf("unexpected primary step fields: %+v", got.nextActionabilityStep)
	}

	if len(got.SecondaryParts) != 3 {
		t.Fatalf("len(SecondaryParts) = %d, want 3", len(got.SecondaryParts))
	}
	if got.SecondaryParts[0].ActionScope != "desk_operator" ||
		got.SecondaryParts[0].BlockedByTask != "" ||
		got.SecondaryParts[0].BlockedByPart != "" ||
		got.SecondaryParts[0].BlockedHint != "" {
		t.Fatalf("unexpected R3 secondary fields: %+v", got.SecondaryParts[0].nextActionabilityStep)
	}
	if got.SecondaryParts[1].ActionScope != "" ||
		got.SecondaryParts[1].BlockedByTask != "VRN-1201" ||
		got.SecondaryParts[1].BlockedByPart != "R2" ||
		got.SecondaryParts[1].BlockedHint != "pending review on prerequisite task" {
		t.Fatalf("unexpected R4 secondary fields: %+v", got.SecondaryParts[1].nextActionabilityStep)
	}

	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal nextTaskActionability: %v", err)
	}

	var obj map[string]any
	if err := json.Unmarshal(encoded, &obj); err != nil {
		t.Fatalf("unmarshal encoded JSON: %v", err)
	}
	assertJSONFieldValue(t, obj, "action_scope", "agent_worker")
	assertJSONFieldValue(t, obj, "blocked_by_task", "VRN-1200")
	assertJSONFieldValue(t, obj, "blocked_by_part", "R1")
	assertJSONFieldValue(t, obj, "blocked_hint", "waiting for overlapping path internal/agentcli/deskcmd/next_actionability.go")

	secRaw, ok := obj["secondary_parts"].([]any)
	if !ok || len(secRaw) != 3 {
		t.Fatalf("unexpected encoded secondary_parts: %#v", obj["secondary_parts"])
	}
	r3 := secRaw[0].(map[string]any)
	assertJSONFieldValue(t, r3, "action_scope", "desk_operator")
	assertJSONFieldsOmitted(t, r3, "blocked_by_task", "blocked_by_part", "blocked_hint")

	r4 := secRaw[1].(map[string]any)
	assertJSONFieldsOmitted(t, r4, "action_scope")
	assertJSONFieldValue(t, r4, "blocked_by_task", "VRN-1201")
	assertJSONFieldValue(t, r4, "blocked_by_part", "R2")
	assertJSONFieldValue(t, r4, "blocked_hint", "pending review on prerequisite task")

	r1 := secRaw[2].(map[string]any)
	assertJSONFieldsOmitted(t, r1, "action_scope", "blocked_by_task", "blocked_by_part", "blocked_hint")
}

func TestNextActionabilityFieldsJSONOmitEmpty(t *testing.T) {
	step := nextTaskActionability{
		TaskID:    "task-empty",
		Lifecycle: "open",
		nextActionabilityStep: nextActionabilityStep{
			Phase:  "done",
			Group:  "past",
			Owner:  nextActionabilityOwner{Kind: "none"},
			Reason: "evidence_complete",
		},
		SecondaryParts: []nextPartActionability{{
			Part: "R1",
			nextActionabilityStep: nextActionabilityStep{
				Phase:  "done",
				Group:  "past",
				Owner:  nextActionabilityOwner{Kind: "none"},
				Reason: "evidence_complete",
			},
		}},
	}
	encoded, err := json.Marshal(step)
	if err != nil {
		t.Fatalf("marshal empty optional fields: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal(encoded, &obj); err != nil {
		t.Fatalf("unmarshal encoded JSON: %v", err)
	}
	assertJSONFieldsOmitted(t, obj, "action_scope", "blocked_by_task", "blocked_by_part", "blocked_hint")

	secRaw, ok := obj["secondary_parts"].([]any)
	if !ok || len(secRaw) != 1 {
		t.Fatalf("unexpected encoded secondary_parts: %#v", obj["secondary_parts"])
	}
	assertJSONFieldsOmitted(t, secRaw[0].(map[string]any), "action_scope", "blocked_by_task", "blocked_by_part", "blocked_hint")
}

func TestNextActionabilityFieldsProjectionParity(t *testing.T) {
	want := projection.TaskActionability{
		TaskID:      "task-parity",
		Number:      1242,
		Code:        "VRN-1242",
		Title:       "Sync actionability mirror",
		Lifecycle:   projection.LifecycleOpen,
		PrimaryPart: "R1",
		Actionability: projection.Actionability{
			Phase:            projection.PhaseReview,
			Group:            projection.GroupMine,
			Owner:            projection.ActionabilityOwner{Kind: projection.OwnerHuman, ID: "operator-1"},
			PrimaryAction:    projection.ActionReviewResult,
			AvailableActions: []projection.ActionabilityAction{projection.ActionReviewResult, projection.ActionReturn},
			Reason:           "result_review_due",
			DecisionOrigin:   "operator",
			ActionScope:      projection.ScopeDeskOperator,
			BlockedByTask:    "VRN-1200",
			BlockedByPart:    "R2",
			BlockedHint:      "hint",
		},
		SecondaryParts: []projection.PartActionability{
			{
				Part: "R2",
				Actionability: projection.Actionability{
					Phase:         projection.PhaseBlocked,
					Group:         projection.GroupOther,
					Owner:         projection.ActionabilityOwner{Kind: projection.OwnerAgent, ID: "worker-1"},
					Reason:        projection.ReasonSchedulePathConflict,
					ActionScope:   projection.ScopeAgentWorker,
					BlockedByTask: "VRN-1205",
					BlockedByPart: "R1",
					BlockedHint:   "path overlap",
				},
			},
		},
	}

	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal projection.TaskActionability: %v", err)
	}
	var mirror nextTaskActionability
	if err := json.Unmarshal(raw, &mirror); err != nil {
		t.Fatalf("unmarshal into nextTaskActionability: %v", err)
	}
	reencoded, err := json.Marshal(mirror)
	if err != nil {
		t.Fatalf("marshal nextTaskActionability: %v", err)
	}
	var roundTripped projection.TaskActionability
	if err := json.Unmarshal(reencoded, &roundTripped); err != nil {
		t.Fatalf("unmarshal back into projection.TaskActionability: %v", err)
	}
	if !reflect.DeepEqual(roundTripped, want) {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", roundTripped, want)
	}
}

func TestNextActionabilityFieldsPreservedByNextCommand(t *testing.T) {
	baseState := state{TaskPrefix: "VRN"}
	baseState.Data.Rev = 100
	tk := task{
		ID: "task-sched", Number: 1242, Kind: "work", Title: "Blocked by schedule",
		Repo: "repo-a", Branch: "main", Plan: 1, Request: 5, Verdict: "approve", State: "results_due",
		Parts: []part{
			{Key: "R1", State: "missing", Paths: []string{"a.go"}},
			{Key: "R2", State: "review", Request: 12, Paths: []string{"b.go"}},
		},
	}

	srv := newActionabilityTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(object{
			"items": []object{{
				"task_id":         "task-sched",
				"number":          1242,
				"code":            "VRN-1242",
				"lifecycle":       "open",
				"primary_part":    "R1",
				"group":           "other",
				"phase":           "blocked",
				"reason":          projection.ReasonSchedulePathConflict,
				"owner":           object{"kind": "agent", "id": "worker-1"},
				"blocked_by_task": "VRN-1241",
				"blocked_by_part": "R1",
				"blocked_hint":    "path overlap on a.go",
				"secondary_parts": []object{{
					"part":              "R2",
					"group":             "mine",
					"phase":             "review",
					"primary_action":    "review_result",
					"available_actions": []string{"review_result", "return"},
					"reason":            "result_review_due",
					"action_scope":      "desk_operator",
					"owner":             object{"kind": "human", "id": "op-1"},
				}},
			}},
			"counts": object{"mine": 0, "other": 1, "past": 0},
			"rev":    101,
		})
	})
	defer srv.Close()

	out, err := nextWithOptions(testActionabilityClient(srv.URL), t.Context(), baseState, tk, false)
	if err != nil {
		t.Fatalf("nextWithOptions: %v", err)
	}
	if out["next"] != "inspect" || out["rev"] != int64(101) {
		t.Fatalf("got next=%v rev=%v, want inspect/101", out["next"], out["rev"])
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal next output: %v", err)
	}
	var decoded struct {
		Actionability projection.TaskActionability `json:"actionability"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal next output: %v", err)
	}
	act := decoded.Actionability
	if act.BlockedByTask != "VRN-1241" || act.BlockedByPart != "R1" || act.BlockedHint != "path overlap on a.go" {
		t.Fatalf("lost schedule blocker fields in next output: %+v", act)
	}
	if len(act.SecondaryParts) != 1 || act.SecondaryParts[0].ActionScope != projection.ScopeDeskOperator {
		t.Fatalf("lost secondary action_scope in next output: %+v", act.SecondaryParts)
	}
}

func assertJSONFieldValue(t *testing.T, obj map[string]any, key, want string) {
	t.Helper()
	got, exists := obj[key]
	if !exists {
		t.Fatalf("expected JSON key %q to be present in %v", key, obj)
	}
	if got != want {
		t.Fatalf("JSON key %q = %#v, want %q", key, got, want)
	}
}

func assertJSONFieldsOmitted(t *testing.T, obj map[string]any, keys ...string) {
	t.Helper()
	for _, key := range keys {
		if val, exists := obj[key]; exists {
			t.Fatalf("expected JSON key %q to be omitted, got %#v", key, val)
		}
	}
}
