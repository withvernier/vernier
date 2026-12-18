package agentcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAgentIntakeAndFleetCLICommands(t *testing.T) {
	var seenPaths []string
	var seenActors []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Authorization") != "" {
			http.Error(w, "unexpected bearer token", http.StatusForbidden)
			return
		}
		seenPaths = append(seenPaths, r.URL.RequestURI())
		seenActors = append(seenActors, r.Header.Get("X-VRN-Actor"))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/coordinator/intake":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jobs": []map[string]any{
					{"id": 11, "source_kind": "jira", "integrity": "untrusted", "confidentiality": "public", "status": "completed"},
				},
			})
		case "/api/agent/coordinator/intake/11":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 11, "source_kind": "jira", "integrity": "untrusted", "confidentiality": "public", "status": "completed",
				"intake_brief": map[string]any{"summary": "Public summary", "integrity": "untrusted", "confidentiality": "public"},
			})
		case "/api/agent/coordinator/fleet/status":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"mode": "suggest", "active_count": 1, "ready_count": 0, "stalled_count": 0,
				"dispatches": []map[string]any{{"id": 7, "task_key": "VRN-376", "part_key": "R1", "status": "running"}},
				"waiting":    []any{},
				"runners":    []any{},
			})
		case "/api/agent/coordinator/fleet/logs/7":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"dispatch_id": 7, "task_key": "VRN-376", "part_key": "R1", "status": "running", "lines": "ok line\n",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	cases := []struct {
		args     []string
		wantPath string
		wantBody string
	}{
		{
			args:     []string{"agent", "-port", port, "intake", "list", "-status", "completed", "-limit", "10"},
			wantPath: "/api/agent/coordinator/intake?limit=10&status=completed",
			wantBody: `"confidentiality":"public"`,
		},
		{
			args:     []string{"agent", "-port", port, "intake", "show", "11"},
			wantPath: "/api/agent/coordinator/intake/11",
			wantBody: `"summary":"Public summary"`,
		},
		{
			args:     []string{"agent", "--port=" + port, "--pretty", "fleet", "status"},
			wantPath: "/api/agent/coordinator/fleet/status",
			wantBody: `"task_key": "VRN-376"`,
		},
		{
			args:     []string{"agent", "-port", port, "fleet", "logs", "7", "--tail", "25"},
			wantPath: "/api/agent/coordinator/fleet/logs/7?tail=25",
			wantBody: `"dispatch_id":7`,
		},
	}

	for i, tc := range cases {
		var out bytes.Buffer
		if err := RunAgent(t.Context(), "vrn", tc.args, strings.NewReader(""), &out); err != nil {
			t.Fatalf("case %d (%v) failed: %v", i, tc.args, err)
		}
		if !strings.Contains(out.String(), tc.wantBody) {
			t.Fatalf("case %d: expected %q in output:\n%s", i, tc.wantBody, out.String())
		}
		if seenPaths[i] != tc.wantPath {
			t.Fatalf("case %d: path=%q, want %q", i, seenPaths[i], tc.wantPath)
		}
		if seenActors[i] != "agent" {
			t.Fatalf("case %d: actor=%q, want agent", i, seenActors[i])
		}
	}
}

func TestAgentIntakeAndFleetHelpAndRejectMutations(t *testing.T) {
	for _, cmd := range []string{"intake", "fleet"} {
		var out bytes.Buffer
		if err := RunAgent(t.Context(), "vrn", []string{"agent", cmd, "--help"}, strings.NewReader(""), &out); err != nil {
			t.Fatalf("vrn agent %s --help failed: %v", cmd, err)
		}
		if !strings.Contains(out.String(), "Использование:") || !strings.Contains(out.String(), cmd) {
			t.Fatalf("unexpected help for %s:\n%s", cmd, out.String())
		}
	}

	invalid := [][]string{
		{"agent", "intake"},
		{"agent", "intake", "enqueue"},
		{"agent", "intake", "show", "abc"},
		{"agent", "fleet"},
		{"agent", "fleet", "stop", "1"},
		{"agent", "fleet", "approve", "1"},
		{"agent", "fleet", "logs", "0"},
	}
	for _, args := range invalid {
		var out bytes.Buffer
		if err := RunAgent(t.Context(), "vrn", args, strings.NewReader(""), &out); err == nil {
			t.Fatalf("expected error for %v, got nil", args)
		}
	}
}
