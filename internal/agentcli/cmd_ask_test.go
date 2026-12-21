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

func TestAskReasonSpecTestConflict(t *testing.T) {
	var lastAction map[string]any
	var actionPosts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/state":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"rev":10,"tasks":[{"id":"11111111-1111-1111-1111-111111111111","number":561,"title":"Test","kind":"work","state":"results_due","plan":1,"updated_rev":10,"parts":[{"key":"R1","state":"missing"}]}],"letters":[]}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/action":
			actionPosts++
			if err := json.NewDecoder(r.Body).Decode(&lastAction); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"task":"11111111-1111-1111-1111-111111111111","letter":78}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	portStr := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
	runCLI := func(args ...string) (string, error) {
		var out bytes.Buffer
		full := append([]string{"agent", "-port", portStr}, args...)
		err := RunAgent(t.Context(), "vrn", full, strings.NewReader(""), &out)
		return out.String(), err
	}

	// Single-dash -reason spec_test_conflict marks the body deterministically without altering the wire contract.
	if _, err := runCLI("ask", "VRN-561", "-rev", "10", "-title", "Conflict", "-body", "OpenSpec contradicts TestFoo", "-reason", "spec_test_conflict", "-option", "Update spec", "-option", "Keep test"); err != nil {
		t.Fatalf("ask with -reason spec_test_conflict failed: %v", err)
	}
	if got := lastAction["body"]; got != "[spec_test_conflict]\n\nOpenSpec contradicts TestFoo" {
		t.Fatalf("expected tagged body, got %q", got)
	}
	if _, hasReasonField := lastAction["reason"]; hasReasonField {
		t.Fatalf("ask wire payload must stay backwards-compatible without extra reason field, got %+v", lastAction)
	}

	// Double-dash --reason with uppercase/whitespace and already-prefixed body does not duplicate the marker.
	lastAction = nil
	if _, err := runCLI("ask", "VRN-561", "-rev", "10", "-title", "Conflict", "-body", "[spec_test_conflict]\n\nAlready tagged", "--reason", " SPEC_TEST_CONFLICT ", "-option", "Update spec", "-option", "Keep test"); err != nil {
		t.Fatalf("ask with --reason SPEC_TEST_CONFLICT failed: %v", err)
	}
	if got := lastAction["body"]; got != "[spec_test_conflict]\n\nAlready tagged" {
		t.Fatalf("expected idempotent tagged body, got %q", got)
	}

	// Invalid -reason must fail before sending any POST /api/action and list supported values.
	postsBefore := actionPosts
	_, err := runCLI("ask", "VRN-561", "-rev", "10", "-title", "Conflict", "-body", "Details", "-reason", "bogus_reason", "-option", "A", "-option", "B")
	if err == nil {
		t.Fatalf("expected error for invalid -reason")
	}
	if !strings.Contains(err.Error(), "spec_test_conflict") {
		t.Fatalf("expected invalid -reason error to list spec_test_conflict, got %v", err)
	}
	if actionPosts != postsBefore {
		t.Fatalf("invalid -reason must fail before posting /api/action (posts before=%d after=%d)", postsBefore, actionPosts)
	}

	// Help output documents -reason and spec_test_conflict.
	helpOut, err := runCLI("ask", "-h")
	if err != nil {
		t.Fatalf("ask -h failed: %v", err)
	}
	for _, token := range []string{"--reason", "spec_test_conflict"} {
		if !strings.Contains(helpOut, token) {
			t.Errorf("ask -h missing %q:\n%s", token, helpOut)
		}
	}
}

func TestFrictionSpecTestConflictCategory(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/agent/friction" {
			http.NotFound(w, r)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accepted": true,
			"id":       99,
			"category": gotBody["category"],
			"severity": gotBody["severity"],
			"status":   "open",
		})
	}))
	defer srv.Close()

	t.Setenv("VRN_PORT", strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))

	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{
		"agent", "friction", "VRN-561",
		"-category", "spec_test_conflict",
		"-summary", "OpenSpec requirement conflicts with existing unit test assertion",
		"-suggestion", "Clarify canonical contract before changing test",
	}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("friction with -category spec_test_conflict failed: %v", err)
	}
	if gotBody["category"] != "spec_test_conflict" || gotBody["severity"] != "med" || gotBody["task_key"] != "VRN-561" {
		t.Fatalf("unexpected friction payload: %+v", gotBody)
	}

	// spec_test_conflict requires a non-empty -summary.
	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "friction", "VRN-561", "-category", "spec_test_conflict"}, strings.NewReader(""), &out); err == nil {
		t.Fatalf("expected validation error when -summary is omitted for spec_test_conflict")
	}

	// Invalid category error mentions spec_test_conflict.
	out.Reset()
	err = RunAgent(t.Context(), "vrn", []string{"agent", "friction", "VRN-561", "-category", "unknown_cat", "-summary", "x"}, strings.NewReader(""), &out)
	if err == nil || !strings.Contains(err.Error(), "spec_test_conflict") {
		t.Fatalf("expected invalid category error to mention spec_test_conflict, got %v", err)
	}
}
