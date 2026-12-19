package coord

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"vernier/internal/coordinator"
)

func TestExternalMailIntakePreservesConfidentiality(t *testing.T) {
	state := json.RawMessage(`{"letters":[
 {"id":1,"provenance":{"integrity":"trusted"}},
 {"id":2,"private":true,"provenance":{"integrity":"untrusted"}},
 {"id":3,"provenance":{"integrity":"untrusted","confidentiality":"private"}},
 {"id":4,"provenance":{"integrity":"untrusted"}}
 ]}`)
	var calls []CoordinatorIntakeEnqueueRequest
	for id := int64(1); id <= 5; id++ {
		HandleExternalMail(t.Context(), nil, state, id, func(_ context.Context, req CoordinatorIntakeEnqueueRequest) (CoordinatorIntakeJobView, error) {
			calls = append(calls, req)
			return CoordinatorIntakeJobView{}, nil
		})
	}
	if len(calls) != 3 {
		t.Fatalf("requests = %+v", calls)
	}
	for i, want := range []string{"private", "private", "public"} {
		if calls[i].LetterID != int64(i+2) || calls[i].Confidentiality != want {
			t.Errorf("request %d = %+v", i, calls[i])
		}
	}
}

func TestAgentFleetProjectionHidesProviderSessionAndLogPath(t *testing.T) {
	raw, err := json.Marshal(ProjectAgentFleetStatus(CoordinatorStatusResponse{Dispatches: []coordinator.Dispatch{{ID: 1, TaskKey: "VRN-42", ProviderSessionID: "operator-session", LogPath: "operator.log"}}}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "operator") || !strings.Contains(string(raw), "VRN-42") {
		t.Fatalf("agent view = %s", raw)
	}
}
