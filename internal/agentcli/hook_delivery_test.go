package agentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/agentcli/ops"
	"vernier/internal/hook"
)

func TestHookSessionStartSkillDriftNotice(t *testing.T) {
	workDir := t.TempDir()
	home := t.TempDir()
	stateDir := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)

	origHomeFn := hookUserHomeDir
	hookUserHomeDir = func() (string, error) { return home, nil }
	t.Cleanup(func() { hookUserHomeDir = origHomeFn })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/state":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project": "demo",
				"data":    map[string]any{"rev": 1, "tasks": []any{}, "letters": []any{}},
				"repos":   map[string]any{},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := client{origin: srv.URL, actor: "agent", http: srv.Client()}

	runSessionStart := func(harness string) string {
		t.Helper()
		var out bytes.Buffer
		err := cli.hookCmd(context.Background(), []string{
			"-harness", harness, "-event", "session_start", "-dir", workDir,
		}, strings.NewReader(`{}`), &out)
		if err != nil {
			t.Fatalf("session_start (%s) unexpected error: %v", harness, err)
		}
		return out.String()
	}

	// 1. Missing SKILL.md -> silent and non-blocking.
	for _, h := range []string{"agy", "codex"} {
		if out := runSessionStart(h); strings.Contains(out, sessionStartSkillDriftNotice) {
			t.Fatalf("session_start (%s) must stay silent when SKILL.md is absent, got: %s", h, out)
		}
	}

	// 2. Installed and up-to-date SKILL.md -> silent.
	if _, err := ops.RunSetup(home, false, false, false, false); err != nil {
		t.Fatalf("ops.RunSetup failed: %v", err)
	}
	for _, h := range []string{"agy", "codex"} {
		if out := runSessionStart(h); strings.Contains(out, sessionStartSkillDriftNotice) {
			t.Fatalf("session_start (%s) must stay silent when SKILL.md is up to date, got: %s", h, out)
		}
	}

	// 3. Stale SKILL.md -> emits non-blocking drift notice for both agy and codex.
	for _, rel := range []string{
		".gemini/config/skills/vernier/SKILL.md",
		".codex/skills/vernier/SKILL.md",
	} {
		if err := os.WriteFile(filepath.Join(home, filepath.FromSlash(rel)), []byte("# stale skill\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	agyOut := runSessionStart("agy")
	if !strings.Contains(agyOut, sessionStartSkillDriftNotice) || !strings.Contains(agyOut, `"systemMessage"`) || strings.Contains(agyOut, `"decision"`) {
		t.Fatalf("expected agy SessionStart strict protojson drift notice without decision, got: %s", agyOut)
	}

	codexOut := runSessionStart("codex")
	if !strings.Contains(codexOut, sessionStartSkillDriftNotice) || !strings.Contains(codexOut, `"continue":true`) {
		t.Fatalf("expected codex SessionStart drift notice + continue, got: %s", codexOut)
	}

	// 4. Even if vrn-desk is offline, SessionStart still emits local drift notice without failing.
	srv.Close()
	offlineOut := runSessionStart("agy")
	if !strings.Contains(offlineOut, sessionStartSkillDriftNotice) {
		t.Fatalf("expected offline SessionStart to still emit local drift notice, got: %s", offlineOut)
	}
}

func assertAutomaticHookTrajectoryState(t *testing.T, runHook func(args []string, stdin string) (string, error), workDir string) {
	t.Helper()
	for i := 1; i <= 4; i++ {
		out, err := runHook([]string{
			"-harness", "codex", "-event", "post_tool", "-dir", workDir,
		}, `{"session_id":"sess-auto","tool_name":"write_file","tool_input":{"file_path":"app.go"}}`)
		if err != nil {
			t.Fatalf("codex auto post_tool #%d unexpected err: %v", i, err)
		}
		if i == 4 && !strings.Contains(out, hook.DiagnosticEditThrashing) {
			t.Fatalf("codex auto post_tool #4 expected %q diagnostic, got: %q", hook.DiagnosticEditThrashing, out)
		}
	}

	// Confirm the repo working directory contains ONLY app.go (no trajectory/coedit state leaked into workDir).
	entries, err := os.ReadDir(workDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "app.go" {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("hookCmd leaked state files into workDir: %v", names)
	}
}

func TestHookBeforeTurnSuppressesHistoricalAndDeliversOnlyNew(t *testing.T) {
	unboundDir := t.TempDir()
	boundDir := t.TempDir()
	stateDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)
	rev := int64(10)
	activeReq := int64(11)
	history := []map[string]any{
		{"id": 11, "plan": 1, "key": "R1", "decision": "approve", "ref": "sha256:old11"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/state" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"project": "demo",
			"repos":   map[string]any{"demo": map[string]any{"path": unboundDir, "branch": "main"}},
			"data": map[string]any{
				"rev": rev,
				"tasks": []any{
					map[string]any{
						"id":      "task-102",
						"number":  102,
						"verdict": "approve",
						"plan":    1,
						"state":   "done",
						"parts": []any{
							map[string]any{"key": "R1", "state": "accepted", "request": 12},
						},
						"history": []any{
							map[string]any{"id": 12, "plan": 1, "key": "R1", "decision": "approve", "ref": "sha256:old12"},
						},
					},
					map[string]any{
						"id":      "task-42",
						"number":  42,
						"verdict": "approve",
						"plan":    1,
						"state":   "results_due",
						"parts": []any{
							map[string]any{"key": "R1", "state": "accepted", "request": activeReq},
						},
						"runs": []any{
							map[string]any{
								"id":     7,
								"plan":   1,
								"part":   "R1",
								"root":   boundDir,
								"branch": "feat/ctx-42",
								"base":   strings.Repeat("a", 40),
								"holder": "agent",
							},
						},
						"history": history,
					},
				},
				"letters": []any{},
			},
		})
	}))
	defer srv.Close()
	cli := client{origin: srv.URL, actor: "agent", http: srv.Client()}
	runHook := func(event, dir, convID string) string {
		t.Helper()
		var out bytes.Buffer
		payload, _ := json.Marshal(map[string]any{
			"conversationId": convID,
			"invocationNum":  0,
		})
		if err := cli.hookCmd(context.Background(), []string{
			"-harness", "agy", "-event", event, "-dir", dir,
		}, bytes.NewReader(payload), &out); err != nil {
			t.Fatalf("%s (%s) unexpected err: %v", event, convID, err)
		}
		return strings.TrimSpace(out.String())
	}
	if out := runHook("before_turn", unboundDir, "conv-unbound"); out != `{}` {
		t.Fatalf("expected unbound before_turn to emit {}, got %q", out)
	}
	if out := runHook("before_turn", unboundDir, "conv-unbound"); out != `{}` {
		t.Fatalf("expected second unbound before_turn to emit {}, got %q", out)
	}
	if out := runHook("before_turn", boundDir, "conv-bound-1"); out != `{}` {
		t.Fatalf("expected first bound before_turn to seed cursor and emit {}, got %q", out)
	}
	if out := runHook("before_turn", boundDir, "conv-bound-1"); out != `{}` {
		t.Fatalf("expected repeated bound before_turn with no changes to emit {}, got %q", out)
	}
	rev = 11
	activeReq = 25
	history = append(history, map[string]any{"id": 25, "plan": 1, "key": "R1", "decision": "approve", "ref": "sha256:new25"})
	out := runHook("before_turn", boundDir, "conv-bound-1")
	if !strings.Contains(out, "review #25") || strings.Contains(out, "review #11") || strings.Contains(out, "review #12") {
		t.Fatalf("expected only new review #25, got %q", out)
	}
	if out := runHook("before_turn", boundDir, "conv-bound-1"); out != `{}` {
		t.Fatalf("expected already-delivered review #25 not to repeat, got %q", out)
	}
	ssOut := runHook("session_start", boundDir, "conv-bound-2")
	if !strings.Contains(ssOut, "Сессия Vernier: VRN-42 R1") || strings.Contains(ssOut, "review #11") || strings.Contains(ssOut, "review #25") {
		t.Fatalf("expected concise session_start banner without historical reviews, got %q", ssOut)
	}
	if out := runHook("before_turn", boundDir, "conv-bound-2"); out != `{}` {
		t.Fatalf("expected before_turn right after session_start to emit {}, got %q", out)
	}
	rev = 12
	activeReq = 26
	history = append(history, map[string]any{"id": 26, "plan": 1, "key": "R1", "decision": "return", "ref": "sha256:new26"})
	out2 := runHook("before_turn", boundDir, "conv-bound-2")
	if !strings.Contains(out2, "review #26") || strings.Contains(out2, "review #25") {
		t.Fatalf("expected only new review #26 after session_start, got %q", out2)
	}
}
