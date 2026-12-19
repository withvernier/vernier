package agentcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"vernier/internal/openspec"
)

func TestMergeChecksListCommand(t *testing.T) {
	var (
		gotMethod string
		gotPath   string
		gotQuery  string
		gotActor  string
		calls     int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotActor = r.Header.Get("X-VRN-Actor")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"repo":                      "local-demo",
			"names":                     []string{"bun --cwd web test", "go test ./internal/desk ./internal/agentcli"},
			"has_wildcard":              true,
			"accept_verified_scenarios": true,
			"commands":                  map[string]string{"unit": "SECRET_MUST_NOT_PASS_THROUGH"},
		})
	}))
	defer srv.Close()

	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{"agent", "-port", port, "merge-checks", "list"}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("merge-checks list failed: %v", err)
	}
	if gotMethod != http.MethodGet || gotPath != "/api/agent/merge-checks" || gotQuery != "" || gotActor != "agent" {
		t.Fatalf("unexpected request: %s %s?%s actor=%q", gotMethod, gotPath, gotQuery, gotActor)
	}
	raw := out.String()
	if strings.Contains(raw, "SECRET_MUST_NOT_PASS_THROUGH") || strings.Contains(raw, `"commands"`) {
		t.Fatalf("CLI output leaked unexpected command field: %s", raw)
	}
	var resp struct {
		Repo                    string   `json:"repo"`
		Names                   []string `json:"names"`
		HasWildcard             bool     `json:"has_wildcard"`
		AcceptVerifiedScenarios bool     `json:"accept_verified_scenarios"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("decode CLI output: %v\n%s", err, raw)
	}
	if resp.Repo != "local-demo" || !resp.HasWildcard || !resp.AcceptVerifiedScenarios ||
		!slices.Equal(resp.Names, []string{"bun --cwd web test", "go test ./internal/desk ./internal/agentcli"}) {
		t.Fatalf("unexpected decoded response: %+v", resp)
	}

	// Explicit -repo query parameter is forwarded.
	out.Reset()
	err = RunAgent(t.Context(), "vrn", []string{"agent", "-port", port, "merge-checks", "list", "-repo", "local-custom"}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("merge-checks list -repo failed: %v", err)
	}
	if gotQuery != "repo=local-custom" {
		t.Fatalf("got query %q, want repo=local-custom", gotQuery)
	}

	// Mutation or missing subcommands are rejected locally without hitting the server.
	callsBefore := calls
	for _, badArgs := range [][]string{
		{"agent", "-port", port, "merge-checks"},
		{"agent", "-port", port, "merge-checks", "add", "unit"},
		{"agent", "-port", port, "merge-checks", "list", "extra"},
	} {
		out.Reset()
		if err := RunAgent(t.Context(), "vrn", badArgs, strings.NewReader(""), &out); err == nil {
			t.Fatalf("expected error for %v, got nil (out=%s)", badArgs, out.String())
		}
	}
	if calls != callsBefore {
		t.Fatalf("rejected commands must not call Desk, got %d extra calls", calls-callsBefore)
	}

	// Help output works without hitting the server.
	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "merge-checks", "-h"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("merge-checks -h failed: %v", err)
	}
	if !strings.Contains(out.String(), "vrn agent merge-checks list") {
		t.Fatalf("unexpected help output: %s", out.String())
	}
}

func TestPlanCommandExposesMergeCheckWarnings(t *testing.T) {
	wantWarning := openspec.PlanPreflightWarning{
		Code:       "merge_check_unavailable",
		Part:       "R1",
		Path:       "VRN_MERGE_CHECKS",
		Message:    "Для сценария «go test ./internal/desk» нужна разрешённая команда L4.",
		Candidates: []string{"go test ./internal/desk ./internal/agentcli"},
		Suggestion: "Возможно, имелось в виду: go test ./internal/desk ./internal/agentcli. Проверьте точное имя сценария через vrn agent merge-checks list.",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/state":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"rev": 5,
					"tasks": []map[string]any{
						{"id": "t-1", "number": 42, "kind": "work", "state": "new", "title": "Plan merge check"},
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/action":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"request":  101,
				"warnings": []openspec.PlanPreflightWarning{wantWarning},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{
		"agent", "-port", port,
		"plan", "VRN-42", "-rev", "5",
		"-row", "Implement feature",
		"-path", "internal/desk/merge/api_checks.go",
		"-check", "go test ./internal/desk",
	}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("plan command failed: %v", err)
	}
	var resp struct {
		Request            int64                           `json:"request"`
		Warnings           []openspec.PlanPreflightWarning `json:"warnings"`
		MergeCheckWarnings []openspec.PlanPreflightWarning `json:"merge_check_warnings"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("decode plan output: %v\n%s", err, out.String())
	}
	if resp.Request != 101 || len(resp.Warnings) != 1 || len(resp.MergeCheckWarnings) != 1 {
		t.Fatalf("unexpected plan output: %+v", resp)
	}
	if !slices.Equal(resp.MergeCheckWarnings[0].Candidates, wantWarning.Candidates) {
		t.Fatalf("candidates lost in plan output: %+v", resp.MergeCheckWarnings[0])
	}
}
