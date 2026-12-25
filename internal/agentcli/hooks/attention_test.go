package hooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/hook"
)

type attentionHookMock struct {
	mu      sync.Mutex
	root    string
	rev     int64
	pending []hook.PendingAttention
	letters []map[string]any
}

func newAttentionHookServer(t *testing.T, st *attentionHookMock) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		defer st.mu.Unlock()
		switch r.URL.Path {
		case "/api/hook/binding":
			item := map[string]any{
				"run_id":            77,
				"task_id":           "task-1209",
				"task_key":          "VRN-1209",
				"task_number":       1209,
				"part":              "R2",
				"plan":              2,
				"phase":             "implement",
				"verdict":           "approve",
				"part_state":        "missing",
				"allowed_paths":     []string{"internal/hook/"},
				"worktree_path":     st.root,
				"branch":            "coord/vrn-1209-r2",
				"base_sha":          strings.Repeat("a", 40),
				"holder":            "worker-r2",
				"pending_attention": st.pending,
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"rev":       st.rev,
				"project":   "demo",
				"repo_root": st.root,
				"binding":   item,
				"bindings":  []any{item},
			})
		case "/api/state":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project": "demo",
				"repos":   map[string]any{"demo": map[string]any{"path": st.root, "branch": "main"}},
				"data": map[string]any{
					"rev": st.rev,
					"tasks": []any{
						map[string]any{
							"id":      "task-1209",
							"number":  1209,
							"verdict": "approve",
							"plan":    2,
							"state":   "results_due",
							"parts":   []any{map[string]any{"key": "R2", "state": "missing", "request": 3080}},
							"runs": []any{
								map[string]any{
									"id":     77,
									"plan":   2,
									"part":   "R2",
									"root":   st.root,
									"branch": "coord/vrn-1209-r2",
									"base":   strings.Repeat("a", 40),
									"holder": "worker-r2",
								},
							},
							"history": []any{
								map[string]any{"id": 3080, "plan": 2, "key": "R2", "decision": "approve", "ref": "sha256:plan2"},
							},
						},
					},
					"letters": st.letters,
				},
			})
		case "/api/check-outcome":
			var req struct {
				Run    int64 `json:"run"`
				Part   string `json:"part"`
				Checks []any `json:"checks"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"recorded": len(req.Checks),
				"passed":   true,
				"rev":      st.rev,
				"run":      req.Run,
				"part":     req.Part,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func runHookEvent(t *testing.T, c deskclient.Client, harness, event, workDir string, payload map[string]any) (string, error) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = Cmd(t.Context(), c, []string{"-harness", harness, "-event", event, "-dir", workDir}, bytes.NewReader(raw), &out)
	return strings.TrimSpace(out.String()), err
}

func newTestAgyAttentionFixture(t *testing.T) (string, string, *attentionHookMock, deskclient.Client) {
	t.Helper()
	root := t.TempDir()
	stateDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)
	t.Setenv("VRN_DISPATCH_ID", "99")

	st := &attentionHookMock{
		root: root,
		rev:  10,
		pending: []hook.PendingAttention{
			{
				AttentionID:    101,
				SourceLetterID: 500,
				SourceURI:      "vernier://self/this/-/letters/500",
				Title:          "Уточнение требования",
				Excerpt:        "Не забудьте Stop-gate",
				Status:         "waiting_worker",
			},
		},
		letters: []map[string]any{
			{"id": 500, "task": "task-1209", "private": false, "title": "Уточнение требования", "body": "Не забудьте Stop-gate", "status": "linked"},
			{"id": 499, "task": "task-1209", "private": false, "title": "Старое письмо", "body": "История", "status": "answered"},
		},
	}
	srv := newAttentionHookServer(t, st)
	return root, stateDir, st, deskclient.Client{Origin: srv.URL, Actor: "agent", HTTP: srv.Client()}
}

func TestAgyAttentionDeliveryOnContinuationTurnAndDedup(t *testing.T) {
	root, _, st, c := newTestAgyAttentionFixture(t)

	// 1. AGY post_tool must NOT consume attention cursor.
	postOut, err := runHookEvent(t, c, "agy", "post_tool", root, map[string]any{
		"conversationId": "conv-agy-1",
		"toolName":       "read_file",
		"toolInput":      map[string]any{"Path": "app.go"},
	})
	if err != nil || postOut != `{}` {
		t.Fatalf("agy post_tool unexpected out=%q err=%v", postOut, err)
	}

	// 2. AGY before_turn on InvocationNum > 0 delivers waiting_worker attention #101.
	turn1, err := runHookEvent(t, c, "agy", "before_turn", root, map[string]any{
		"conversationId": "conv-agy-1",
		"invocationNum":  1,
	})
	if err != nil {
		t.Fatalf("before_turn(1): %v", err)
	}
	if !strings.Contains(turn1, "attention #101") || !strings.Contains(turn1, "vernier://self/this/-/letters/500") || !strings.Contains(turn1, "Уточнение требования") {
		t.Fatalf("expected attention #101 on AGY invocationNum=1, got %s", turn1)
	}

	// 3. Next AGY before_turn (InvocationNum=2) deduplicates #101 and emits {}.
	turn2, err := runHookEvent(t, c, "agy", "before_turn", root, map[string]any{
		"conversationId": "conv-agy-1",
		"invocationNum":  2,
	})
	if err != nil || turn2 != `{}` {
		t.Fatalf("expected {} on deduped invocationNum=2, got %q err=%v", turn2, err)
	}

	// 4. A second human message arrives -> InvocationNum=3 delivers ONLY #102.
	st.mu.Lock()
	st.rev = 11
	st.pending = append(st.pending, hook.PendingAttention{
		AttentionID:    102,
		SourceLetterID: 505,
		SourceURI:      "vernier://self/this/-/letters/505",
		Title:          "Второе уточнение",
		Excerpt:        "Проверьте регрессию",
		Status:         "waiting_worker",
	})
	st.mu.Unlock()

	turn3, err := runHookEvent(t, c, "agy", "before_turn", root, map[string]any{
		"conversationId": "conv-agy-1",
		"invocationNum":  3,
	})
	if err != nil {
		t.Fatalf("before_turn(3): %v", err)
	}
	if !strings.Contains(turn3, "attention #102") || strings.Contains(turn3, "attention #101") {
		t.Fatalf("expected ONLY new attention #102, got %s", turn3)
	}
}

func TestSessionStartPreservesOpenWaitingWorkerAcrossBaselineAndRestart(t *testing.T) {
	root, stateDir, _, c := newTestAgyAttentionFixture(t)

	// 1. SessionStart emits banner without swallowing open waiting_worker into baseline cursor.
	ssOut, err := runHookEvent(t, c, "agy", "session_start", root, map[string]any{
		"conversationId": "conv-ss-1",
	})
	if err != nil {
		t.Fatalf("session_start: %v", err)
	}
	if !strings.Contains(ssOut, "Сессия Vernier: VRN-1209 R2") {
		t.Fatalf("unexpected session_start output: %s", ssOut)
	}

	// Verify hookSignalCursor baselined historical letter-499, but NOT open waiting_worker letter-500.
	sigDir := filepath.Join(stateDir, "hook-signals")
	entries, err := os.ReadDir(sigDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 hookSignalCursor file in %s, got entries=%v err=%v", sigDir, entries, err)
	}
	sigCursor, ok := readHookSignalCursor(filepath.Join(sigDir, entries[0].Name()))
	if !ok {
		t.Fatalf("failed to read hookSignalCursor %s", entries[0].Name())
	}
	if _, swallowed := sigCursor.Items["letter-500"]; swallowed {
		t.Fatalf("SessionStart must NOT baseline open waiting_worker letter-500: %+v", sigCursor.Items)
	}
	if _, baselinedOld := sigCursor.Items["letter-499"]; !baselinedOld {
		t.Fatalf("SessionStart should still baseline historical letter-499: %+v", sigCursor.Items)
	}

	// 2. First turn after SessionStart delivers #101 and marks it delivered.
	turn1, err := runHookEvent(t, c, "agy", "before_turn", root, map[string]any{
		"conversationId": "conv-ss-1",
		"invocationNum":  1,
	})
	if err != nil || !strings.Contains(turn1, "attention #101") {
		t.Fatalf("expected #101 delivered after SessionStart, got out=%q err=%v", turn1, err)
	}

	// 3. Restarting SessionStart on the same session key un-marks still-open waiting_worker obligations.
	if _, err := runHookEvent(t, c, "agy", "session_start", root, map[string]any{
		"conversationId": "conv-ss-1",
	}); err != nil {
		t.Fatalf("second session_start: %v", err)
	}
	turnAfterRestart, err := runHookEvent(t, c, "agy", "before_turn", root, map[string]any{
		"conversationId": "conv-ss-1",
		"invocationNum":  1,
	})
	if err != nil || !strings.Contains(turnAfterRestart, "attention #101") {
		t.Fatalf("expected open waiting_worker preserved across SessionStart restart, got out=%q err=%v", turnAfterRestart, err)
	}
}

func TestCodexAndClaudePostToolAttentionAdditionalContextAndDedup(t *testing.T) {
	for _, harness := range []string{"codex", "claude"} {
		t.Run(harness, func(t *testing.T) {
			root := t.TempDir()
			stateDir := t.TempDir()
			t.Setenv("XDG_STATE_HOME", "")
			t.Setenv("VRN_AGENT_STATE_DIR", stateDir)

			st := &attentionHookMock{
				root: root,
				rev:  20,
				pending: []hook.PendingAttention{
					{
						AttentionID:    201,
						SourceLetterID: 610,
						SourceURI:      "vernier://self/this/-/letters/610",
						Title:          "Правка в post_tool",
						Excerpt:        "Проверьте AdditionalContext",
						Status:         "waiting_worker",
					},
				},
			}
			srv := newAttentionHookServer(t, st)
			c := deskclient.Client{Origin: srv.URL, Actor: "agent", HTTP: srv.Client()}

			// SessionStart does not consume attention #201.
			if _, err := runHookEvent(t, c, harness, "session_start", root, map[string]any{
				"session_id": "sess-" + harness,
			}); err != nil {
				t.Fatalf("session_start: %v", err)
			}

			// First post_tool delivers attention #201 in hookSpecificOutput.additionalContext.
			out1, err := runHookEvent(t, c, harness, "post_tool", root, map[string]any{
				"session_id": "sess-" + harness,
				"tool_name":  "Edit",
				"tool_input": map[string]any{"file_path": "internal/hook/attention.go"},
			})
			if err != nil {
				t.Fatalf("post_tool #1: %v", err)
			}
			if !strings.Contains(out1, `"hookEventName":"PostToolUse"`) || !strings.Contains(out1, "attention #201") || !strings.Contains(out1, "vernier://self/this/-/letters/610") {
				t.Fatalf("%s post_tool #1 expected attention in AdditionalContext, got %s", harness, out1)
			}

			// Second post_tool deduplicates #201.
			out2, err := runHookEvent(t, c, harness, "post_tool", root, map[string]any{
				"session_id": "sess-" + harness,
				"tool_name":  "Edit",
				"tool_input": map[string]any{"file_path": "internal/hook/attention.go"},
			})
			if err != nil {
				t.Fatalf("post_tool #2: %v", err)
			}
			if strings.Contains(out2, "attention #201") {
				t.Fatalf("%s post_tool #2 unexpectedly repeated attention #201: %s", harness, out2)
			}
		})
	}
}

func TestStopGateBlocksOpenWaitingWorkerEvenAfterDeliveryAndClearsOnResolve(t *testing.T) {
	root := t.TempDir()
	stateDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)
	t.Setenv("VRN_DISPATCH_ID", "99")

	// Add a passing .vrn/checks.json so RunStopGate passes locally without invoking vrn arch check on temp dir.
	if err := os.MkdirAll(filepath.Join(root, ".vrn"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".vrn", "checks.json"), []byte(`{"checks":[{"id":"ok","argv":["true"],"required":true}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	st := &attentionHookMock{
		root: root,
		rev:  30,
		pending: []hook.PendingAttention{
			{
				AttentionID:    301,
				SourceLetterID: 710,
				SourceURI:      "vernier://self/this/-/letters/710",
				Title:          "Ответьте перед сдачей",
				Excerpt:        "Нужно учесть замечание",
				Status:         "waiting_worker",
			},
		},
	}
	srv := newAttentionHookServer(t, st)
	c := deskclient.Client{Origin: srv.URL, Actor: "agent", HTTP: srv.Client()}

	// Deliver #301 on before_turn so it is marked delivered in session cursor.
	if out, err := runHookEvent(t, c, "agy", "before_turn", root, map[string]any{
		"conversationId": "conv-stop",
		"invocationNum":  1,
	}); err != nil || !strings.Contains(out, "attention #301") {
		t.Fatalf("expected #301 delivered on before_turn, got out=%q err=%v", out, err)
	}

	// AGY stop still blocks because delivery != resolution.
	agyStop, err := runHookEvent(t, c, "agy", "stop", root, map[string]any{
		"conversationId": "conv-stop",
	})
	if err != nil {
		t.Fatalf("agy stop unexpected err: %v", err)
	}
	if !strings.Contains(agyStop, `"decision":"continue"`) || !strings.Contains(agyStop, "vernier://self/this/-/letters/710") || !strings.Contains(agyStop, "vrn agent context VRN-1209") {
		t.Fatalf("expected AGY stop blocked on unresolved waiting_worker, got %s", agyStop)
	}

	// Codex stop blocks with ExitError code 2 and letter reference.
	codexStop, err := runHookEvent(t, c, "codex", "stop", root, map[string]any{
		"session_id": "conv-stop",
	})
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 2 {
		t.Fatalf("expected codex stop ExitError code 2, got err=%v out=%s", err, codexStop)
	}
	if !strings.Contains(codexStop, `"decision":"block"`) || !strings.Contains(codexStop, "attention #301") {
		t.Fatalf("unexpected codex stop json: %s", codexStop)
	}

	// Claude stop blocks with decision=block and letter reference.
	claudeStop, err := runHookEvent(t, c, "claude", "stop", root, map[string]any{
		"session_id": "conv-stop",
	})
	if err != nil || !strings.Contains(claudeStop, `"decision":"block"`) || !strings.Contains(claudeStop, "vernier://self/this/-/letters/710") {
		t.Fatalf("unexpected claude stop: out=%s err=%v", claudeStop, err)
	}

	// Once worker resolves #301 (pending_attention becomes empty), Stop-gate passes.
	st.mu.Lock()
	st.rev = 31
	st.pending = nil
	st.mu.Unlock()

	clearOut, err := runHookEvent(t, c, "agy", "stop", root, map[string]any{
		"conversationId": "conv-stop",
	})
	if err != nil || strings.Contains(clearOut, "waiting_worker") || strings.Contains(clearOut, "attention #301") {
		t.Fatalf("expected stop attention gate cleared after resolve, got out=%q err=%v", clearOut, err)
	}
}

func TestConcurrentPostToolAttentionDedupRaceFree(t *testing.T) {
	root := t.TempDir()
	stateDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)

	st := &attentionHookMock{
		root: root,
		rev:  40,
		pending: []hook.PendingAttention{
			{
				AttentionID:    401,
				SourceLetterID: 801,
				SourceURI:      "vernier://self/this/-/letters/801",
				Title:          "Параллельный вызов",
				Status:         "waiting_worker",
			},
		},
	}
	srv := newAttentionHookServer(t, st)
	c := deskclient.Client{Origin: srv.URL, Actor: "agent", HTTP: srv.Client()}

	const workers = 6
	results := make([]string, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = runHookEvent(t, c, "codex", "post_tool", root, map[string]any{
				"session_id": "sess-race",
				"tool_name":  "read_file",
				"tool_input": map[string]any{"file_path": "a.go"},
			})
		}(i)
	}
	wg.Wait()

	delivered := 0
	for i := range workers {
		if errs[i] != nil {
			t.Fatalf("worker %d err: %v", i, errs[i])
		}
		if strings.Contains(results[i], "attention #401") {
			delivered++
		}
	}
	if delivered != 1 {
		t.Fatalf("expected attention #401 delivered exactly once under concurrency, got %d (%v)", delivered, results)
	}
}
