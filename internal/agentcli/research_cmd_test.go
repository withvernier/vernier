package agentcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"vernier/internal/hook"
	"vernier/internal/security"
)

func newMockResearchDeskServer(t *testing.T, mu *sync.Mutex, recorded *[]string, lastSearchBody *map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		*recorded = append(*recorded, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		if r.Header.Get("X-VRN-Actor") != "agent" || r.Header.Get("X-VRN-Desk") != "1" {
			http.Error(w, "missing agent headers", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/agent/research/search":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			*lastSearchBody = body
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"query": body["query"], "query_hash": "abc123", "cached": false,
				"papers": []map[string]any{{
					"paper_id": "arxiv:2401.12345v1", "source": "arxiv", "doi": "10.1145/3613904.3642596",
					"title": "Information Flow Control for LLM Agents", "abstract": "Sanitized abstract.",
					"ifc": map[string]any{"integrity": "untrusted", "confidentiality": "public", "trust_level": "untrusted_external", "sanitized": true},
				}},
				"ifc": map[string]any{"integrity": "untrusted", "confidentiality": "public", "trust_level": "untrusted_external", "sanitized": true},
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/agent/research/paper/"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"cached": true,
				"paper": map[string]any{
					"paper_id": "arxiv:2401.12345v1", "source": "arxiv", "doi": "10.1145/3613904.3642596",
					"title": "Information Flow Control for LLM Agents", "abstract": "Sanitized abstract.",
					"ifc": map[string]any{"integrity": "untrusted", "confidentiality": "public"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestResearchAgentCLISearchFetchHelpAndValidation(t *testing.T) {
	var mu sync.Mutex
	var recorded []string
	var lastSearchBody map[string]any

	srv := newMockResearchDeskServer(t, &mu, &recorded, &lastSearchBody)
	t.Setenv("VRN_PORT", strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))

	var out bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{
		"agent", "research", "search", "information", "flow", "control",
		"-sources", "arxiv,openalex", "-limit", "3", "-offline",
	}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("research search: %v", err)
	}
	if !strings.Contains(out.String(), `"paper_id":"arxiv:2401.12345v1"`) || !strings.Contains(out.String(), `"integrity":"untrusted"`) {
		t.Fatalf("unexpected research search output: %s", out.String())
	}

	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{
		"agent", "research", "fetch", "doi:10.1145/3613904.3642596", "-offline",
	}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("research fetch: %v", err)
	}
	if !strings.Contains(out.String(), `"cached":true`) {
		t.Fatalf("unexpected research fetch output: %s", out.String())
	}

	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "research", "--help"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("research --help: %v", err)
	}
	if !strings.Contains(out.String(), "vrn agent research search") || !strings.Contains(out.String(), "vrn agent research fetch") {
		t.Fatalf("unexpected research help:\n%s", out.String())
	}

	// Reject invalid subcommands, sources, and limits.
	badCases := [][]string{
		{"agent", "research"},
		{"agent", "research", "delete", "arxiv:2401.12345"},
		{"agent", "research", "search"},
		{"agent", "research", "search", "ifc", "-sources", "google"},
		{"agent", "research", "search", "ifc", "-limit", "99"},
		{"agent", "research", "fetch"},
	}
	for _, args := range badCases {
		if err := RunAgent(t.Context(), "vrn", args, strings.NewReader(""), &out); err == nil {
			t.Errorf("expected error for args %v, got nil", args)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(recorded) != 2 {
		t.Fatalf("expected 2 HTTP calls, got %v", recorded)
	}
	if recorded[0] != "POST /api/agent/research/search" {
		t.Fatalf("call[0] = %q", recorded[0])
	}
	if lastSearchBody["query"] != "information flow control" || lastSearchBody["offline"] != true {
		t.Fatalf("unexpected search body: %+v", lastSearchBody)
	}
	if !strings.HasPrefix(recorded[1], "GET /api/agent/research/paper/") || !strings.Contains(recorded[1], "offline=1") {
		t.Fatalf("call[1] = %q", recorded[1])
	}
}

func TestResearchHookChiefAllowlistAndSecurityTaintReadOnly(t *testing.T) {
	// Chief read-only hook MUST allow `vrn agent research search` and `vrn agent research fetch`.
	allowedCmds := []string{
		`vrn agent research search "information flow control" -sources arxiv,openalex -limit 5`,
		`vrn agent research fetch arxiv:2401.12345`,
		`vrn agent research --help`,
	}
	for _, cmd := range allowedCmds {
		res := hook.EvaluatePreToolPolicy(hook.PolicyInput{
			Phase:           hook.PhaseImplement,
			Command:         cmd,
			CoordinatorRole: hook.CoordinatorRoleChief,
		})
		if !res.Allowed {
			t.Errorf("chief hook blocked %q: rule=%s reason=%s", cmd, res.Rule, res.Reason)
		}
	}
	// Mutating vrn agent commands remain blocked in chief role.
	if res := hook.EvaluatePreToolPolicy(hook.PolicyInput{
		Phase:           hook.PhaseImplement,
		Command:         "vrn agent submit VRN-393 -rev 1 -part R1",
		CoordinatorRole: hook.CoordinatorRoleChief,
	}); res.Allowed {
		t.Errorf("chief hook must block vrn agent submit, got allowed: %+v", res)
	}

	// Security taint policy MUST classify research operations as ToolClassReadOnly (allowed even when tainted).
	tainted := security.TaintState{}.MarkTainted("research:search:abc", security.TrustUntrustedExternal, time.Now().UTC())
	for _, act := range []string{security.ActionResearch, "research search", "research fetch"} {
		if got := security.ClassifyAction(act); got != security.ToolClassReadOnly {
			t.Errorf("ClassifyAction(%q) = %q, want %q", act, got, security.ToolClassReadOnly)
		}
		if dec := security.Evaluate(tainted, act); !dec.Allowed || dec.Class != security.ToolClassReadOnly {
			t.Errorf("Evaluate(tainted, %q) = %+v, want allowed read_only", act, dec)
		}
	}
}
