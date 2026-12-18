package agentcli

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"vernier/internal/hook"
	"vernier/internal/security"
)

func startJournalTestDesk(t *testing.T, handler http.HandlerFunc) (int, func()) {
	t.Helper()
	srv := httptest.NewServer(handler)
	_, portStr, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		srv.Close()
		t.Fatalf("split host port: %v", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		srv.Close()
		t.Fatalf("parse port: %v", err)
	}
	return port, srv.Close
}

func TestJournalAgentCLIListShowSearchAndRejectMutations(t *testing.T) {
	var lastReqPath, lastActor string
	port, closeSrv := startJournalTestDesk(t, func(w http.ResponseWriter, r *http.Request) {
		lastReqPath = r.URL.RequestURI()
		lastActor = r.Header.Get("X-VRN-Actor")
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/coordinator/journal":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"entries": []map[string]any{
					{"id": 7, "entry_date": "2026-12-17", "kind": "operator_note", "title": "Урок PG17", "body_markdown": "Текст", "confidentiality": "public", "pinned": true},
				},
				"total": 1,
			})
		case "/api/agent/coordinator/journal/7":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 7, "entry_date": "2026-12-17", "kind": "operator_note", "title": "Урок PG17", "body_markdown": "Текст", "confidentiality": "public", "pinned": true,
			})
		default:
			http.NotFound(w, r)
		}
	})
	defer closeSrv()

	cases := []struct {
		name     string
		args     []string
		wantPath string
	}{
		{
			name:     "list with pinned kind and limit",
			args:     []string{"agent", "-port", strconv.Itoa(port), "journal", "list", "-pinned", "-kind", "operator_note", "-limit", "10"},
			wantPath: "/api/agent/coordinator/journal?kind=operator_note&limit=10&pinned=true",
		},
		{
			name:     "show by id",
			args:     []string{"agent", "-port", strconv.Itoa(port), "journal", "show", "7"},
			wantPath: "/api/agent/coordinator/journal/7",
		},
		{
			name:     "search positional query and flags",
			args:     []string{"agent", "-port", strconv.Itoa(port), "journal", "search", "VRN-398", "-pinned", "-limit", "5"},
			wantPath: "/api/agent/coordinator/journal?limit=5&pinned=true&q=VRN-398",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := RunAgent(t.Context(), "vrn", tc.args, strings.NewReader(""), &out); err != nil {
				t.Fatalf("RunAgent %v failed: %v", tc.args, err)
			}
			if lastReqPath != tc.wantPath {
				t.Fatalf("request path = %q, want %q", lastReqPath, tc.wantPath)
			}
			if lastActor != "agent" {
				t.Fatalf("X-VRN-Actor = %q, want agent", lastActor)
			}
		})
	}

	// Mutating / non-read-only subcommands must fail.
	for _, bad := range [][]string{
		{"agent", "-port", strconv.Itoa(port), "journal", "export"},
		{"agent", "-port", strconv.Itoa(port), "journal", "delete", "7"},
	} {
		var out bytes.Buffer
		if err := RunAgent(t.Context(), "vrn", bad, strings.NewReader(""), &out); err == nil {
			t.Fatalf("expected error for non-read-only command %v", bad)
		}
	}
}

func TestJournalOperatorExportMarkdownJSONAndFile(t *testing.T) {
	var seenPath, seenActor string
	port, closeSrv := startJournalTestDesk(t, func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.RequestURI()
		seenActor = r.Header.Get("X-VRN-Actor")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"entries": []map[string]any{
				{
					"id": 12, "entry_date": "2026-12-17", "kind": "daily_digest",
					"title": "Итог смены", "body_markdown": "Влита VRN-398 без откатов.",
					"refs_json": []string{"VRN-398"}, "skill_sha": "abcdef1234567890",
					"confidentiality": "public", "pinned": true, "created_at": "2026-12-17T20:00:00Z",
				},
			},
			"total": 1,
		})
	})
	defer closeSrv()

	var mdOut bytes.Buffer
	if err := RunOperatorJournalExport(t.Context(), port, []string{"-from", "2026-12-16", "-to", "2026-12-17", "-pinned"}, &mdOut); err != nil {
		t.Fatalf("RunOperatorJournalExport md failed: %v", err)
	}
	if seenActor != "operator" {
		t.Fatalf("expected operator actor, got %q", seenActor)
	}
	if seenPath != "/api/coordinator/journal?from=2026-12-16&limit=200&pinned=true&to=2026-12-17" {
		t.Fatalf("unexpected export query path: %q", seenPath)
	}
	if !strings.Contains(mdOut.String(), "## 2026-12-17") || !strings.Contains(mdOut.String(), "[PINNED]") || !strings.Contains(mdOut.String(), "VRN-398") {
		t.Fatalf("unexpected markdown export:\n%s", mdOut.String())
	}

	outFile := filepath.Join(t.TempDir(), "journal-export.json")
	var statusOut bytes.Buffer
	if err := RunOperatorJournalExport(t.Context(), port, []string{"-format", "json", "-out", outFile}, &statusOut); err != nil {
		t.Fatalf("RunOperatorJournalExport json file failed: %v", err)
	}
	info, err := os.Stat(outFile)
	if err != nil {
		t.Fatalf("stat exported file: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("exported file perm = %o, want 0600", perm)
	}
	raw, _ := os.ReadFile(outFile)
	if !strings.Contains(string(raw), `"Итог смены"`) {
		t.Fatalf("exported JSON missing entry:\n%s", string(raw))
	}
}

func TestJournalHookChiefAllowlistAndSecurityTaintClassification(t *testing.T) {
	// security.ClassifyAction must classify journal read-only ops as read_only and export/write as side_effect.
	for _, ro := range []string{"journal", "journal list", "journal show", "journal search"} {
		if got := security.ClassifyAction(ro); got != security.ToolClassReadOnly {
			t.Errorf("ClassifyAction(%q) = %s, want read_only", ro, got)
		}
	}
	for _, se := range []string{"journal export", "journal write", "journal delete"} {
		if got := security.ClassifyAction(se); got != security.ToolClassSideEffect {
			t.Errorf("ClassifyAction(%q) = %s, want side_effect", se, got)
		}
	}

	// Hook policy for Chief Coordinator must allow vrn agent journal list|show|search and deny mutations.
	for _, cmd := range []string{
		"vrn agent journal list -pinned -limit 10",
		"vrn agent journal show 7",
		"vrn agent journal search VRN-398",
	} {
		res := hook.EvaluatePreToolPolicy(hook.PolicyInput{
			Phase:           hook.PhaseImplement,
			Command:         cmd,
			CoordinatorRole: hook.CoordinatorRoleChief,
		})
		if !res.Allowed {
			t.Errorf("chief hook denied read-only %q: rule=%s reason=%s", cmd, res.Rule, res.Reason)
		}
	}
	for _, blocked := range []string{
		"vrn agent journal export",
		"vrn agent journal delete 7",
		"vrn journal export",
	} {
		res := hook.EvaluatePreToolPolicy(hook.PolicyInput{
			Phase:           hook.PhaseImplement,
			Command:         blocked,
			CoordinatorRole: hook.CoordinatorRoleChief,
		})
		if res.Allowed {
			t.Errorf("chief hook allowed forbidden %q: rule=%s", blocked, res.Rule)
		}
	}
}
