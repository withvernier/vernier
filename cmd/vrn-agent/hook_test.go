package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"vernier/internal/agentcli"
)

func setupHookRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("pkg/demo.go", "package pkg\n\nfunc Demo() {}\n")
	write("pkg/demo_test.go", "package pkg\n\nimport \"testing\"\n\nfunc TestDemo(t *testing.T) {}\n")
	write("openspec/specs/demo-cap/spec.md", `## Requirements

### Requirement: Demo requirement

System SHALL verify demo behavior.

#### Scenario: Demo works

- **WHEN** demo runs
- **THEN** demo passes
- Test: `+"`pkg/demo_test.go#TestDemo`"+`
`)
	write("openspec/architecture.yaml", `system: {id: demo-sys, name: Demo}
people:
  - {id: dev, name: Developer}
external:
  - {id: ext, name: External}
containers:
  - {id: app, name: App}
components:
  - id: core
    name: Core
    container: app
    code: [pkg]
    capabilities: [demo-cap]
relations:
  - {from: dev, to: core, label: Uses}
traces:
  - {component: core, file: pkg/demo.go, symbol: Demo, test: pkg/demo_test.go#TestDemo}
`)
	write("docs/adr/ADR-0001-demo.md", `---
status: accepted
affects_c4: [core]
capabilities: [demo-cap]
---
# ADR-0001: Demo ADR

## Context
Demo.
`)

	checkoutGit(t, root, "init", "--template=", "-b", "feat/hook")
	checkoutGit(t, root, "add", ".")
	checkoutGit(t, root, "commit", "-m", "init")
	head := checkoutGit(t, root, "rev-parse", "HEAD")
	return root, head
}

func invokeHook(port string, args []string, stdin string) (string, error) {
	var out bytes.Buffer
	fullArgs := append([]string{"-port", port, "hook"}, args...)
	err := runOperator(context.Background(), fullArgs, strings.NewReader(stdin), &out)
	return out.String(), err
}

func TestHookRejectsUnsupportedHarness(t *testing.T) {
	root, _ := setupHookRepo(t)
	stateDir := t.TempDir()
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)

	hitDesk := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitDesk = true
		w.WriteHeader(500)
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	for _, badHarness := range []string{"", "unknown", "other"} {
		out, err := invokeHook(port, []string{"-harness", badHarness, "-event", "stop", "-dir", root}, `{}`)
		if err == nil || out != "" {
			t.Fatalf("harness=%q: expected error before checks, got out=%q err=%v", badHarness, out, err)
		}
	}
	if hitDesk {
		t.Fatal("unsupported harness must fail before contacting Desk")
	}
	entries, err := os.ReadDir(stateDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("unsupported harness modified state dir: %v, %v", entries, err)
	}
}

type hookRecordedOutcome struct {
	Rev    int64  `json:"rev"`
	Run    int64  `json:"run"`
	Plan   int    `json:"plan"`
	Task   string `json:"task"`
	Part   string `json:"part"`
	Repo   string `json:"repo"`
	Root   string `json:"root"`
	Branch string `json:"branch"`
	SHA    string `json:"sha"`
	Source string `json:"source"`
	Checks []struct {
		CheckKey      string `json:"check_key"`
		Passed        bool   `json:"passed"`
		ExitCode      int    `json:"exit_code"`
		EvidenceRef   string `json:"evidence_ref"`
		OutputExcerpt string `json:"output_excerpt"`
	} `json:"checks"`
}

type hookRecordedTelemetryEvent struct {
	Kind          string         `json:"kind"`
	Code          string         `json:"code"`
	Target        string         `json:"target"`
	RunnerProfile string         `json:"runner_profile"`
	TaskKey       string         `json:"task_key"`
	PartKey       string         `json:"part_key"`
	RunID         int64          `json:"run_id"`
	Meta          map[string]any `json:"meta"`
}

func TestHookEndToEndAgyAndCodexLifecycle(t *testing.T) {
	root, head := setupHookRepo(t)
	stateDir := t.TempDir()
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)
	t.Setenv("VRN_DISPATCH_ID", "")
	coeditFile := filepath.Join(stateDir, "coedit-e2e.json")

	s := hookLifecycleState(root, head)

	var mu sync.Mutex
	var outcomes []hookRecordedOutcome
	var telemetryEvents []hookRecordedTelemetryEvent
	var blobSnaps, liveSnaps []map[string]any
	allowWrite := true

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/hook/binding":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == "GET" && r.URL.Path == "/api/state":
			mu.Lock()
			json.NewEncoder(w).Encode(s)
			mu.Unlock()
		case r.Method == "POST" && r.URL.Path == "/api/check-write":
			if !allowWrite {
				http.Error(w, "R1: путь вне области изменений", 400)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"allowed": true, "rev": s.Data.Rev, "run": 7, "part": "R1"})
		case r.Method == "POST" && r.URL.Path == "/api/check-outcome":
			var req hookRecordedOutcome
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			mu.Lock()
			outcomes = append(outcomes, req)
			s.Data.Rev++
			newRev := s.Data.Rev
			mu.Unlock()
			allPassed := true
			for _, c := range req.Checks {
				if !c.Passed {
					allPassed = false
				}
			}
			json.NewEncoder(w).Encode(map[string]any{
				"recorded": len(req.Checks),
				"passed":   allPassed,
				"rev":      newRev,
				"run":      req.Run,
				"part":     req.Part,
			})
		case r.Method == "POST" && r.URL.Path == "/api/telemetry/event":
			var ev hookRecordedTelemetryEvent
			if err := json.NewDecoder(r.Body).Decode(&ev); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			mu.Lock()
			telemetryEvents = append(telemetryEvents, ev)
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			json.NewEncoder(w).Encode(map[string]any{"accepted": true, "queued": true})
		case recordHookSnapshotRoute(w, r, &mu, &blobSnaps, &liveSnaps, false):
		default:
			t.Errorf("unexpected Desk request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	// 0. Seed session_start before #review-11 arrives so #review-11 is observed as a new decision on before_turn.
	s.Data.Tasks[0].History = []review{{ID: 10, Plan: 1, Decision: "approve"}}
	if _, err := invokeHook(port, []string{
		"-harness", "agy", "-event", "session_start", "-dir", root, "-task", "VRN-143", "-run", "7",
	}, `{"conversationId":"conv-1"}`); err != nil {
		t.Fatalf("agy session_start: %v", err)
	}
	if _, err := invokeHook(port, []string{
		"-harness", "codex", "-event", "session_start", "-dir", root, "-task", "VRN-143", "-run", "7",
	}, `{"session_id":"codex-1"}`); err != nil {
		t.Fatalf("codex session_start: %v", err)
	}
	mu.Lock()
	s.Data.Rev = 16
	s.Data.Tasks[0].History = append(s.Data.Tasks[0].History, review{ID: 11, Plan: 1, Key: "R1", Decision: "return", Reason: "fix tests"})
	mu.Unlock()

	// 1. post_tool records SHA-256 of agent write to pkg/demo.go and emits strict protojson {}.
	assertHookCoEditAcrossHarnesses(t, port, root, coeditFile, stateDir)

	// 6. Stop-gate with failing check in .vrn/checks.json: records failed check_outcome and blocks stop.
	assertHookStopGateBothHarnesses(t, root, port)

	// Verify Desk received all 4 authoritative Stop-gate check-outcome reports (2 failed, 2 passed).
	mu.Lock()
	defer mu.Unlock()
	if len(outcomes) != 4 {
		t.Fatalf("expected 4 check-outcome posts, got %d", len(outcomes))
	}
	if outcomes[0].Source != "stop_gate" || outcomes[0].SHA != head || outcomes[0].Checks[0].CheckKey != "unit" || outcomes[0].Checks[0].Passed {
		t.Fatalf("expected first outcome to be failed unit check: %+v", outcomes[0])
	}
	if outcomes[1].Checks[0].Passed || !outcomes[1].Checks[1].Passed || outcomes[1].Checks[1].CheckKey != "arch_check" {
		t.Fatalf("expected second outcome failed unit + passed arch_check: %+v", outcomes[1])
	}
	if !outcomes[2].Checks[0].Passed || !outcomes[2].Checks[1].Passed {
		t.Fatalf("expected third outcome all passed: %+v", outcomes[2])
	}
	if !outcomes[3].Checks[0].Passed || !outcomes[3].Checks[1].Passed {
		t.Fatalf("expected fourth outcome all passed: %+v", outcomes[3])
	}
	assertHookTelemetryEvents(t, telemetryEvents)
	assertHookLifecycleSnapshots(t, root, blobSnaps, liveSnaps)
}

func recordHookSnapshotRoute(w http.ResponseWriter, r *http.Request, mu *sync.Mutex, blobs, lives *[]map[string]any, fail bool) bool {
	if r.Method != http.MethodPost || (r.URL.Path != "/api/runs/7/snapshots/blobs" && r.URL.Path != "/api/runs/7/snapshots") {
		return false
	}
	if fail {
		w.WriteHeader(http.StatusInternalServerError)
		return true
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return true
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.HasSuffix(r.URL.Path, "/blobs") {
		*blobs = append(*blobs, body)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": len(*blobs), "run_id": 7, "seq": len(*blobs), "file_path": body["file_path"], "new_blob_oid": body["new_blob_oid"], "origin_kind": body["origin_kind"]})
	} else {
		*lives = append(*lives, body)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": len(*lives), "run_id": 7, "seq": len(*lives), "tree_sha": body["tree_sha"], "trigger_kind": body["trigger_kind"], "actor_kind": body["actor_kind"], "ref": "refs/vernier/live/7"})
	}
	return true
}

func assertHookLifecycleSnapshots(t *testing.T, root string, blobs, lives []map[string]any) {
	t.Helper()
	if len(blobs) != 1 || blobs[0]["file_path"] != "pkg/demo.go" || len(stringField(blobs[0]["new_blob_oid"])) != 40 || blobs[0]["origin_kind"] != "agent_observed" {
		t.Fatalf("unexpected post_tool blob snapshots: %+v", blobs)
	}
	if len(lives) != 4 {
		t.Fatalf("expected 4 Stop-gate live checkpoints, got %d: %+v", len(lives), lives)
	}
	for i, snap := range lives {
		if snap["trigger_kind"] != "eval_check" || snap["actor_kind"] != "agent" || len(stringField(snap["tree_sha"])) != 40 {
			t.Fatalf("unexpected Stop-gate checkpoint[%d]: %+v", i, snap)
		}
	}
	if gotTree := checkoutGit(t, root, "rev-parse", "--verify", "refs/vernier/live/7^{tree}"); gotTree != stringField(lives[len(lives)-1]["tree_sha"]) {
		t.Fatalf("refs/vernier/live/7^{tree} = %q, want %q", gotTree, lives[len(lives)-1]["tree_sha"])
	}
}

func stringField(v any) string {
	s, _ := v.(string)
	return s
}

func assertHookTelemetryEvents(t *testing.T, events []hookRecordedTelemetryEvent) {
	t.Helper()
	var hookBlocks, manualLedgers int
	for _, ev := range events {
		switch ev.Kind {
		case "hook_block":
			hookBlocks++
			if ev.Code != "coedit_conflict" || ev.Target != "pkg/demo.go" || ev.RunID != 7 {
				t.Fatalf("unexpected hook_block telemetry event: %+v", ev)
			}
		case "manual_session_ledger":
			manualLedgers++
			if ev.Target != "stop" || ev.RunID != 7 || ev.Meta["actor_kind"] != "manual" || ev.Meta["ledger"] == nil {
				t.Fatalf("unexpected manual_session_ledger telemetry event: %+v", ev)
			}
		default:
			t.Fatalf("unexpected telemetry event kind %q: %+v", ev.Kind, ev)
		}
	}
	if hookBlocks != 1 || manualLedgers != 4 {
		t.Fatalf("expected 1 hook_block and 4 manual_session_ledger telemetry events, got hook_block=%d manual_session_ledger=%d", hookBlocks, manualLedgers)
	}
}

func hookLifecycleState(root string, head string) state {
	privTrue := true
	privFalse := false
	s := state{
		Project: "local",
		Repos:   map[string]struct{ Path, Branch string }{"local": {Path: root, Branch: "main"}},
	}
	s.Data.Rev = 15
	s.Data.Tasks = []task{{
		ID: "task-uuid-143", Number: 143, Repo: "local", Branch: "main", Plan: 1, Request: 10, Verdict: "approve", State: "results_due",
		Runs: []binding{{ID: 7, Part: "R1", Plan: 1, Root: root, Branch: "feat/hook", Base: head, Holder: "agent"}},
		Parts: []part{{
			Key: "R1", State: "returned", Request: 11, Paths: []string{"pkg/"},
		}},
		History: []review{
			{ID: 10, Plan: 1, Decision: "approve"},
			{ID: 11, Plan: 1, Key: "R1", Decision: "return", Reason: "fix tests"},
		},
	}}
	s.Data.Letters = []letter{
		{ID: 30, Task: "task-uuid-143", Private: &privTrue, Title: "Private secret", Body: "TOP_SECRET_BODY", Status: "pending"},
		{ID: 31, Task: "task-uuid-143", Private: &privFalse, Title: "Public answer", Body: "PUBLIC_BODY_NOT_NEEDED", Status: "answered", Options: []string{"A", "B"}, Answer: "A"},
	}
	return s
}

func assertHookCoEditAcrossHarnesses(t *testing.T, port string, root string, coeditFile string, stateDir string) {
	t.Helper()
	postOut, err := invokeHook(port, []string{
		"-harness", "agy", "-event", "post_tool", "-dir", root, "-coedit-state", coeditFile,
	}, `{"conversationId":"conv-1","toolCall":{"name":"write_file","args":{"Path":"pkg/demo.go"}}}`)
	if err != nil || strings.TrimSpace(postOut) != `{}` {
		t.Fatalf("post_tool failed: out=%q err=%v", postOut, err)
	}

	// 2. Human manually edits pkg/demo.go on disk before next turn.
	if err := os.WriteFile(filepath.Join(root, "pkg", "demo.go"), []byte("package pkg\n\n// human manual edit\nfunc Demo() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. agy before_turn injects decision signal + co-edit warning into protojson injectSteps, without private mail or mutating ack.
	agyTurn, err := invokeHook(port, []string{
		"-harness", "agy", "-event", "before_turn", "-dir", root, "-task", "VRN-143", "-run", "7", "-coedit-state", coeditFile,
	}, `{"conversationId":"conv-1","invocationNum":0}`)
	if err != nil {
		t.Fatalf("agy before_turn: %v", err)
	}
	if strings.Contains(agyTurn, "TOP_SECRET_BODY") || strings.Contains(agyTurn, "msg-30") {
		t.Fatalf("agy before_turn leaked private mail: %s", agyTurn)
	}
	if strings.Contains(agyTurn, `"decision"`) {
		t.Fatalf("agy before_turn must not emit decision field: %s", agyTurn)
	}
	var agyTurnBody struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal([]byte(agyTurn), &agyTurnBody); err != nil {
		t.Fatal(err)
	}
	var agyMsgs []string
	for _, st := range agyTurnBody.InjectSteps {
		agyMsgs = append(agyMsgs, st.SystemMessage.SystemMessage)
	}
	joinedAgy := strings.Join(agyMsgs, "\n")
	if !strings.Contains(joinedAgy, "#review-11") || !strings.Contains(joinedAgy, "pkg/demo.go") {
		t.Fatalf("unexpected agy before_turn payload: %s", agyTurn)
	}

	// 4. codex before_turn injects decision signal + co-edit warning into additionalContext with exit code 0.
	codexTurn, err := invokeHook(port, []string{
		"-harness", "codex", "-event", "before_turn", "-dir", root, "-task", "VRN-143", "-run", "7", "-coedit-state", coeditFile,
	}, `{"session_id":"codex-1"}`)
	if err != nil {
		t.Fatalf("codex before_turn: %v", err)
	}
	if strings.Contains(codexTurn, "TOP_SECRET_BODY") || strings.Contains(codexTurn, "msg-30") {
		t.Fatalf("codex before_turn leaked private mail: %s", codexTurn)
	}
	var codexTurnBody struct {
		Continue           bool `json:"continue"`
		HookSpecificOutput *struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(codexTurn), &codexTurnBody); err != nil {
		t.Fatal(err)
	}
	if !codexTurnBody.Continue || codexTurnBody.HookSpecificOutput == nil ||
		!strings.Contains(codexTurnBody.HookSpecificOutput.AdditionalContext, "#review-11") ||
		!strings.Contains(codexTurnBody.HookSpecificOutput.AdditionalContext, "pkg/demo.go") {
		t.Fatalf("unexpected codex before_turn payload: %s", codexTurn)
	}

	// Verify user inbox cursor was NOT created/mutated by before_turn.
	if _, err := os.Stat(filepath.Join(stateDir, "inbox")); !os.IsNotExist(err) {
		t.Fatalf("before_turn unexpectedly touched inbox cursor dir: %v", err)
	}

	// 5. codex pre_tool blocks overwriting human-edited file with exit code 2.
	preOut, preErr := invokeHook(port, []string{
		"-harness", "codex", "-event", "pre_tool", "-dir", root, "-task", "VRN-143", "-run", "7", "-coedit-state", coeditFile,
	}, `{"tool_name":"write_file","tool_input":{"file_path":"pkg/demo.go"}}`)
	if code, _, ok := agentcli.IsHookExit(preErr); !ok || code != 2 || !strings.Contains(preOut, `"decision":"block"`) {
		t.Fatalf("expected codex pre_tool exit 2 on co-edit conflict, got out=%q err=%v", preOut, preErr)
	}
}

func assertHookStopGateBothHarnesses(t *testing.T, root string, port string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, ".vrn"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".vrn", "checks.json"), []byte(`{
		"checks": [{"id": "unit", "argv": ["sh", "-c", "echo 'FAIL unit'; exit 1"], "required": true}]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// agy stop -> decision: "continue" (exit 0, no injectSteps) + failed check_outcome recorded.
	agyStopFail, err := invokeHook(port, []string{
		"-harness", "agy", "-event", "stop", "-dir", root, "-task", "VRN-143", "-run", "7", "-part", "R1",
	}, `{}`)
	if err != nil {
		t.Fatalf("agy stop fail returned unexpected err: %v", err)
	}
	if strings.Contains(agyStopFail, `"injectSteps"`) {
		t.Fatalf("agy stop fail must not contain injectSteps: %s", agyStopFail)
	}
	var agyStopBody struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(agyStopFail), &agyStopBody); err != nil {
		t.Fatal(err)
	}
	if agyStopBody.Decision != "continue" || !strings.Contains(agyStopBody.Reason, "unit") {
		t.Fatalf("unexpected agy stop continue payload: %+v", agyStopBody)
	}

	// codex stop -> exit code 2 + decision: "block" + failed check_outcome recorded.
	codexStopFail, err := invokeHook(port, []string{
		"-harness", "codex", "-event", "stop", "-dir", root, "-task", "VRN-143", "-run", "7", "-part", "R1",
	}, `{}`)
	if code, stderr, ok := agentcli.IsHookExit(err); !ok || code != 2 || !strings.Contains(stderr, "unit") {
		t.Fatalf("expected codex stop exit 2, got out=%q err=%v", codexStopFail, err)
	}
	if !strings.Contains(codexStopFail, `"decision":"block"`) {
		t.Fatalf("expected block decision in codex stop stdout: %s", codexStopFail)
	}

	// 7. Stop-gate with passing checks + valid OpenSpec C4: records passed check_outcome and allows stop.
	if err := os.WriteFile(filepath.Join(root, ".vrn", "checks.json"), []byte(`{
		"checks": [{"id": "unit", "argv": ["sh", "-c", "echo 'PASS unit'"], "required": true}]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	agyStopPass, err := invokeHook(port, []string{
		"-harness", "agy", "-event", "stop", "-dir", root, "-task", "VRN-143", "-run", "7", "-part", "R1",
	}, `{}`)
	if err != nil || strings.TrimSpace(agyStopPass) != `{}` {
		t.Fatalf("unexpected agy stop pass: out=%q err=%v", agyStopPass, err)
	}

	codexStopPass, err := invokeHook(port, []string{
		"-harness", "codex", "-event", "stop", "-dir", root, "-task", "VRN-143", "-run", "7", "-part", "R1",
	}, `{}`)
	if err != nil || strings.TrimSpace(codexStopPass) != `{"continue":true}` {
		t.Fatalf("unexpected codex stop pass: out=%q err=%v", codexStopPass, err)
	}
}

func TestHookSnapshotsBestEffortAndPostToolTriggers(t *testing.T) {
	root, head := setupHookRepo(t)
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	t.Setenv("VRN_DISPATCH_ID", "")
	if err := os.MkdirAll(filepath.Join(root, ".vrn"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".vrn", "checks.json"), []byte(`{"checks":[{"id":"unit","argv":["sh","-c","exit 0"],"required":true}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	indexBefore, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	s := hookLifecycleState(root, head)
	var mu sync.Mutex
	var blobs, lives []map[string]any
	failSnaps := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		fail := failSnaps
		mu.Unlock()
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/hook/binding":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == "GET" && r.URL.Path == "/api/state":
			_ = json.NewEncoder(w).Encode(s)
		case r.Method == "POST" && r.URL.Path == "/api/check-outcome":
			var req struct{ Checks []any `json:"checks"` }
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(map[string]any{"recorded": len(req.Checks), "passed": true, "rev": s.Data.Rev + 1, "run": 7, "part": "R1"})
		case recordHookSnapshotRoute(w, r, &mu, &blobs, &lives, fail):
		default:
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	if out, err := invokeHook(port, []string{"-harness", "agy", "-event", "post_tool", "-dir", root}, `{"conversationId":"s1","toolCall":{"name":"edit_file","args":{"Path":"pkg/demo.go"}}}`); err != nil || strings.TrimSpace(out) != `{}` {
		t.Fatalf("post_tool edit failed: out=%q err=%v", out, err)
	}
	mu.Lock()
	if len(blobs) != 1 || len(lives) != 0 {
		t.Fatalf("post_tool edit must only record Level-1 blob: blobs=%d lives=%d", len(blobs), len(lives))
	}
	mu.Unlock()
	if out, err := invokeHook(port, []string{"-harness", "agy", "-event", "post_tool", "-dir", root}, `{"conversationId":"s1","toolCall":{"name":"run_command","args":{"CommandLine":"go test ./pkg"}}}`); err != nil || strings.TrimSpace(out) != `{}` {
		t.Fatalf("post_tool test_run failed: out=%q err=%v", out, err)
	}
	mu.Lock()
	if len(lives) != 1 || lives[0]["trigger_kind"] != "test_run" {
		t.Fatalf("expected test_run live checkpoint, got: %+v", lives)
	}
	failSnaps = true
	mu.Unlock()
	if out, err := invokeHook(port, []string{"-harness", "agy", "-event", "post_tool", "-dir", root}, `{"conversationId":"s1","toolCall":{"name":"write_file","args":{"Path":"pkg/demo.go"}}}`); err != nil || strings.TrimSpace(out) != `{}` {
		t.Fatalf("best-effort post_tool must not fail on Desk 500: out=%q err=%v", out, err)
	}
	if out, err := invokeHook(port, []string{"-harness", "agy", "-event", "stop", "-dir", root, "-task", "VRN-143", "-run", "7", "-part", "R1"}, `{}`); err != nil || strings.TrimSpace(out) != `{}` {
		t.Fatalf("best-effort stop snapshot must not block passing stop: out=%q err=%v", out, err)
	}
	if indexAfter, err := os.ReadFile(filepath.Join(root, ".git", "index")); err != nil || !bytes.Equal(indexBefore, indexAfter) {
		t.Fatalf(".git/index must remain untouched by hook snapshots (err=%v)", err)
	}
}
