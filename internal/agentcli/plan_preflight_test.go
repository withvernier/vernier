package agentcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vernier/internal/openspec"
)

func TestPlanAndProposalForwardPreflightWarnings(t *testing.T) {
	wantWarnings := []openspec.PlanPreflightWarning{
		{
			Code:       "ghost_path_typo",
			Part:       "R1",
			Path:       "internal/desk/work_paln.go",
			Message:    "путь internal/desk/work_paln.go отсутствует в HEAD",
			Candidates: []string{"internal/desk/work_plan.go"},
			Suggestion: "возможно имелось в виду internal/desk/work_plan.go",
		},
		{
			Code:       "missing_coupled_paths",
			Part:       "R1",
			Path:       "internal/desk/api_mail.go",
			Message:    "возможно забыты связанные пути",
			Candidates: []string{"internal/desk/http.go"},
			Suggestion: "добавьте internal/desk/http.go",
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/state":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"rev": 7,
					"tasks": []map[string]any{
						{
							"id":     "t-1",
							"number": 10,
							"kind":   "work",
							"state":  "new",
							"title":  "Demo task",
						},
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/action":
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode action: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if payload["action"] == "plan" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"request":  42,
					"warnings": wantWarnings,
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"letter":   99,
				"warnings": wantWarnings,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	// 1. vrn agent plan returns forwarded warnings (<50ms)
	var planOut bytes.Buffer
	start := time.Now()
	err := RunAgent(t.Context(), "vrn", []string{
		"agent", "-port", port,
		"plan", "VRN-10", "-rev", "7",
		"-row", "Implement feature",
		"-path", "internal/desk/work_paln.go",
	}, strings.NewReader(""), &planOut)
	if err != nil {
		t.Fatalf("vrn agent plan failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("vrn agent plan took %v", elapsed)
	}
	var planResp struct {
		Action   string                          `json:"action"`
		Request  int64                           `json:"request"`
		Warnings []openspec.PlanPreflightWarning `json:"warnings"`
	}
	if err := json.Unmarshal(planOut.Bytes(), &planResp); err != nil {
		t.Fatalf("unmarshal plan output: %v\n%s", err, planOut.String())
	}
	if planResp.Request != 42 || len(planResp.Warnings) != 2 || planResp.Warnings[0].Code != "ghost_path_typo" {
		t.Fatalf("unexpected plan response: %+v", planResp)
	}

	// 2. vrn agent proposal returns forwarded warnings (<50ms)
	var propOut bytes.Buffer
	err = RunAgent(t.Context(), "vrn", []string{
		"agent", "-port", port,
		"proposal", "-rev", "7",
		"-title", "New feature",
		"-body", "Proposal description",
		"-row", "Part one",
		"-path", "internal/desk/api_mail.go",
	}, strings.NewReader(""), &propOut)
	if err != nil {
		t.Fatalf("vrn agent proposal failed: %v", err)
	}
	var propResp struct {
		Action   string                          `json:"action"`
		Letter   int64                           `json:"letter"`
		Warnings []openspec.PlanPreflightWarning `json:"warnings"`
	}
	if err := json.Unmarshal(propOut.Bytes(), &propResp); err != nil {
		t.Fatalf("unmarshal proposal output: %v\n%s", err, propOut.String())
	}
	if propResp.Letter != 99 || len(propResp.Warnings) != 2 || propResp.Warnings[1].Code != "missing_coupled_paths" {
		t.Fatalf("unexpected proposal response: %+v", propResp)
	}
}
