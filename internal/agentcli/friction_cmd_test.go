package agentcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"vernier/skills"
)

func TestFrictionCLISubmitAndList(t *testing.T) {
	var gotMethod, gotPath, gotActor string
	var gotBody map[string]any
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotActor = r.Header.Get("X-VRN-Actor")
		gotQuery = r.URL.Query()
		if r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"accepted":  true,
				"id":        42,
				"task_key":  gotBody["task_key"],
				"category":  gotBody["category"],
				"severity":  gotBody["severity"],
				"skill_sha": "abc123",
				"status":    "open",
			})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"reports": []map[string]any{{"id": 42, "category": "cli_ergonomics", "severity": "med"}},
			"count":   1,
		})
	}))
	defer srv.Close()

	t.Setenv("VRN_PORT", strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))

	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{
		"agent", "friction", "VRN-392",
		"-category", "cli_ergonomics",
		"-severity", "high",
		"-part", "R1",
		"-run", "591",
		"-summary", "check-write requires repeating every path",
		"-suggestion", "accept -paths-file",
		"-cmd", "vrn agent check-write VRN-392",
	}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("RunAgent friction submit failed: %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/api/agent/friction" || gotActor != "agent" {
		t.Fatalf("unexpected request: %s %s actor=%q", gotMethod, gotPath, gotActor)
	}
	if gotBody["task_key"] != "VRN-392" || gotBody["category"] != "cli_ergonomics" || gotBody["severity"] != "high" || gotBody["command_hint"] != "vrn agent check-write VRN-392" {
		t.Fatalf("unexpected body: %#v", gotBody)
	}
	if strings.Contains(out.String(), "corroboration_status") {
		t.Fatalf("agent CLI output must never include corroboration_status: %s", out.String())
	}

	// Category none allows omitting -severity and -summary.
	out.Reset()
	gotBody = nil
	err = RunAgent(t.Context(), "vrn", []string{"agent", "friction", "VRN-392", "-category", "none"}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("RunAgent friction none failed: %v", err)
	}
	if gotBody["category"] != "none" || gotBody["severity"] != "low" {
		t.Fatalf("expected none/low defaults, got %#v", gotBody)
	}

	// Read-only list subcommand.
	out.Reset()
	err = RunAgent(t.Context(), "vrn", []string{"agent", "friction", "list", "-status", "open", "-task", "VRN-392", "-limit", "10"}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("RunAgent friction list failed: %v", err)
	}
	if gotMethod != http.MethodGet || gotPath != "/api/agent/friction" || gotQuery.Get("status") != "open" || gotQuery.Get("task") != "VRN-392" || gotQuery.Get("limit") != "10" {
		t.Fatalf("unexpected list request: %s %s?%s", gotMethod, gotPath, gotQuery.Encode())
	}
}

func TestFrictionCLIValidationAndErrorPropagation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"title":"Forbidden","detail":"IFC taint: отправка отчёта о трении заблокирована"}`))
	}))
	defer srv.Close()
	t.Setenv("VRN_PORT", strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))

	cases := [][]string{
		{"agent", "friction"},
		{"agent", "friction", "VRN-392", "-category", "bogus", "-summary", "x"},
		{"agent", "friction", "VRN-392", "-category", "cli_ergonomics", "-severity", "critical", "-summary", "x"},
		{"agent", "friction", "VRN-392", "-category", "cli_ergonomics"},
		{"agent", "friction", "BADKEY", "-category", "none"},
		{"agent", "friction", "list", "-limit", "500"},
	}
	for _, args := range cases {
		var out bytes.Buffer
		if err := RunAgent(t.Context(), "vrn", args, strings.NewReader(""), &out); err == nil {
			t.Errorf("expected validation error for args %v", args)
		}
	}

	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{"agent", "friction", "VRN-392", "-category", "cli_ergonomics", "-summary", "tainted"}, strings.NewReader(""), &out)
	if err == nil || !strings.Contains(err.Error(), "IFC taint") {
		t.Fatalf("expected IFC taint problem detail, got %v", err)
	}
}

func TestFrictionHelpAndSkillBlamelessDocumentation(t *testing.T) {
	var out bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "friction", "-h"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("friction -h failed: %v", err)
	}
	helpText := out.String()
	for _, token := range []string{"vrn agent friction", "-category", "hook_false_positive", "-category none"} {
		if !strings.Contains(helpText, token) {
			t.Errorf("friction -h missing token %q:\n%s", token, helpText)
		}
	}
	raw, err := skills.ReadFile(skills.SkillPath)
	if err != nil {
		t.Fatalf("read SKILL.md: %v", err)
	}
	skillText := string(raw)
	for _, token := range []string{"vrn agent friction", "-category none", "blameless"} {
		if !strings.Contains(skillText, token) {
			t.Errorf("SKILL.md missing token %q", token)
		}
	}
}
