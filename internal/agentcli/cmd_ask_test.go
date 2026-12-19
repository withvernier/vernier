package agentcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestAskRecommendFlagsValidationAndPayload(t *testing.T) {
	var lastAction map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/state":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"rev":10,"tasks":[{"id":"11111111-1111-1111-1111-111111111111","number":561,"title":"Test","kind":"work","state":"results_due","plan":1,"updated_rev":10,"parts":[{"key":"R1","state":"missing"}]}],"letters":[]}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/action":
			if err := json.NewDecoder(r.Body).Decode(&lastAction); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"task":"11111111-1111-1111-1111-111111111111","letter":77}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	portStr := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
	if _, err := strconv.Atoi(portStr); err != nil {
		t.Fatalf("unexpected test server URL %q: %v", srv.URL, err)
	}

	runCLI := func(args ...string) (string, error) {
		var out bytes.Buffer
		full := append([]string{"agent", "-port", portStr}, args...)
		err := RunAgent(t.Context(), "vrn", full, strings.NewReader(""), &out)
		return out.String(), err
	}

	// Valid --recommend and --recommend-reason.
	if _, err := runCLI("ask", "VRN-561", "-rev", "10", "-title", "Format", "-body", "Choose format", "-option", "CSV", "-option", "JSON", "--recommend", "JSON", "--recommend-reason", "Structured schema is safer"); err != nil {
		t.Fatalf("valid ask with --recommend failed: %v", err)
	}
	if lastAction["recommended_option"] != "JSON" || lastAction["recommend_reason"] != "Structured schema is safer" {
		t.Fatalf("expected recommended_option and recommend_reason in payload, got %+v", lastAction)
	}

	// Single-dash -recommend also works.
	lastAction = nil
	if _, err := runCLI("ask", "VRN-561", "-rev", "10", "-title", "Format", "-body", "Choose format", "-option", "CSV", "-option", "JSON", "-recommend", "CSV", "-recommend-reason", "Compact output"); err != nil {
		t.Fatalf("valid ask with -recommend failed: %v", err)
	}
	if lastAction["recommended_option"] != "CSV" || lastAction["recommend_reason"] != "Compact output" {
		t.Fatalf("unexpected -recommend payload: %+v", lastAction)
	}

	// Invalid cases must fail before posting.
	badCases := [][]string{
		{"ask", "VRN-561", "-rev", "10", "-title", "T", "-body", "B", "-option", "CSV", "-option", "JSON", "-recommend", "XML"},
		{"ask", "VRN-561", "-rev", "10", "-title", "T", "-body", "B", "-option", "CSV", "-option", "JSON", "-recommend-reason", "Reason without option"},
		{"ask", "VRN-561", "-rev", "10", "-title", "T", "-body", "B", "-option", "CSV", "-option", "JSON", "-recommend", "CSV", "-recommend-reason", "line1\nline2"},
		{"ask", "VRN-561", "-rev", "10", "-title", "T", "-body", "B", "-option", "CSV", "-option", "JSON", "-recommend", "CSV", "-recommend-reason", strings.Repeat("a", 241)},
	}
	for _, tc := range badCases {
		if _, err := runCLI(tc...); err == nil {
			t.Fatalf("expected error for invalid ask args %v", tc)
		}
	}
}
