package agentcli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestCheckTaskRevCases(t *testing.T) {
	mkState := func(globalRev int64) state {
		var s state
		s.Data.Rev = globalRev
		return s
	}
	cases := []struct {
		name      string
		globalRev int64
		taskRev   int64
		passedRev int64
		wantStale bool
	}{
		{"zero passed rev rejected", 10, 8, 0, true},
		{"negative passed rev rejected", 10, 8, -1, true},
		{"future passed rev rejected", 10, 8, 11, true},
		{"same global rev with task updated_rev", 10, 8, 10, false},
		{"older global rev still >= task updated_rev", 15, 8, 10, false},
		{"passed rev equal to task updated_rev", 15, 10, 10, false},
		{"passed rev older than task updated_rev", 15, 11, 10, true},
		{"legacy snapshot without updated_rev exact match", 12, 0, 12, false},
		{"legacy snapshot without updated_rev stale", 12, 0, 11, true},
		{"legacy snapshot without updated_rev future", 12, 0, 13, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkTaskRev(mkState(tc.globalRev), task{UpdatedRev: tc.taskRev}, tc.passedRev)
			if tc.wantStale {
				if !errors.Is(err, stale) {
					t.Fatalf("checkTaskRev(%d, %d, %d) = %v, want stale", tc.globalRev, tc.taskRev, tc.passedRev, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("checkTaskRev(%d, %d, %d) = %v, want nil", tc.globalRev, tc.taskRev, tc.passedRev, err)
			}
		})
	}
}

func TestEffectiveWriteRev(t *testing.T) {
	var s state
	s.Data.Rev = 20
	if got := effectiveWriteRev(s, 15); got != 20 {
		t.Fatalf("effectiveWriteRev(20, 15) = %d, want 20", got)
	}
	if got := effectiveWriteRev(s, 20); got != 20 {
		t.Fatalf("effectiveWriteRev(20, 20) = %d, want 20", got)
	}
}

type perTaskMockDesk struct {
	mu           sync.Mutex
	globalRev    int64
	tasks        []*mockTaskState
	repoPath     string
	nextRunID    int64
	nextReqID    int64
	nextLetterID int64
	nextHandoff  int64
	posted       []map[string]any
}

type mockTaskState struct {
	id          string
	number      int64
	title       string
	updatedRev  int64
	repo        string
	branch      string
	state       string
	verdict     string
	plan        int64
	partState   string
	runs        []binding
	handoffs    []handoff
	inputChecks []inputCheck
}

func (m *perTaskMockDesk) findTask(id string) *mockTaskState {
	for _, t := range m.tasks {
		if t.id == id {
			return t
		}
	}
	return nil
}

func (m *perTaskMockDesk) snapshotLocked() map[string]any {
	tasks := make([]any, 0, len(m.tasks))
	for _, tk := range m.tasks {
		partObj := map[string]any{"key": "R1", "state": tk.partState, "version": 1}
		runs := tk.runs
		if runs == nil {
			runs = []binding{}
		}
		tasks = append(tasks, map[string]any{
			"id":           tk.id,
			"number":       tk.number,
			"title":        tk.title,
			"kind":         "work",
			"repo":         tk.repo,
			"branch":       tk.branch,
			"state":        tk.state,
			"verdict":      tk.verdict,
			"plan":         tk.plan,
			"updated_rev":  tk.updatedRev,
			"parts":        []any{partObj},
			"runs":         runs,
			"handoffs":     tk.handoffs,
			"input_checks": tk.inputChecks,
		})
	}
	repos := map[string]any{}
	if m.repoPath != "" {
		repos["demo"] = map[string]any{"path": m.repoPath, "branch": "main"}
	}
	return map[string]any{
		"project": "demo",
		"repos":   repos,
		"merges":  []any{},
		"data": map[string]any{
			"rev":     m.globalRev,
			"tasks":   tasks,
			"letters": []any{},
			"sources": []any{},
		},
	}
}

func (m *perTaskMockDesk) handle(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.Method == http.MethodGet && r.URL.Path == "/api/state" {
		_ = json.NewEncoder(w).Encode(m.snapshotLocked())
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != "/api/action" {
		http.NotFound(w, r)
		return
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	m.posted = append(m.posted, body)
	action, _ := body["action"].(string)
	taskID, _ := body["task"].(string)
	passedRev := int64(body["rev"].(float64))

	if taskID == "" {
		if passedRev < 1 || passedRev > m.globalRev {
			w.WriteHeader(http.StatusConflict)
			return
		}
		m.globalRev++
		m.nextLetterID++
		_ = json.NewEncoder(w).Encode(map[string]any{"rev": m.globalRev, "letter": m.nextLetterID})
		return
	}
	tk := m.findTask(taskID)
	if tk == nil || passedRev < 1 || tk.updatedRev > passedRev || passedRev > m.globalRev {
		w.WriteHeader(http.StatusConflict)
		return
	}
	m.globalRev++
	tk.updatedRev = m.globalRev
	switch action {
	case "start":
		m.nextRunID++
		partStr, _ := body["part"].(string)
		rootStr, _ := body["root"].(string)
		branchStr, _ := body["branch"].(string)
		shaStr, _ := body["sha"].(string)
		holderStr, _ := body["holder"].(string)
		tk.runs = append(tk.runs, binding{
			ID: m.nextRunID, Plan: tk.plan, Part: partStr,
			Root: rootStr, Branch: branchStr, Base: shaStr, Holder: holderStr,
		})
		_ = json.NewEncoder(w).Encode(map[string]any{"rev": m.globalRev, "run": m.nextRunID, "task": tk.id})
	case "stop":
		runID := int64(body["run"].(float64))
		tk.runs = nil
		_ = json.NewEncoder(w).Encode(map[string]any{"rev": m.globalRev, "run": runID, "task": tk.id})
	case "submit", "plan":
		m.nextReqID++
		if action == "submit" {
			tk.runs = nil
			tk.partState = "review"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"rev": m.globalRev, "request": m.nextReqID, "task": tk.id})
	case "handoff_offer":
		m.nextHandoff++
		runID := int64(body["run"].(float64))
		partStr, _ := body["part"].(string)
		toStr, _ := body["recipient"].(string)
		fromStr, _ := body["holder"].(string)
		tk.handoffs = append(tk.handoffs, handoff{ID: m.nextHandoff, Run: runID, Plan: tk.plan, Part: partStr, From: fromStr, To: toStr, Status: "pending"})
		_ = json.NewEncoder(w).Encode(map[string]any{"rev": m.globalRev, "run": runID, "handoff": m.nextHandoff})
	case "handoff_accept":
		m.nextRunID++
		hid := int64(body["handoff"].(float64))
		tk.handoffs = nil
		_ = json.NewEncoder(w).Encode(map[string]any{"rev": m.globalRev, "run": m.nextRunID, "handoff": hid})
	case "handoff_decline", "handoff_cancel":
		hid := int64(body["handoff"].(float64))
		tk.handoffs = nil
		_ = json.NewEncoder(w).Encode(map[string]any{"rev": m.globalRev, "run": 55, "handoff": hid})
	case "record_input_check":
		cid := int64(body["id"].(float64))
		_ = json.NewEncoder(w).Encode(map[string]any{"rev": m.globalRev, "check": cid})
	default:
		m.nextLetterID++
		_ = json.NewEncoder(w).Encode(map[string]any{"rev": m.globalRev, "letter": m.nextLetterID, "task": tk.id})
	}
}

func initRevGuardGitWorktrees(t *testing.T) (repoRoot, wtA, wtB, head string) {
	t.Helper()
	base := t.TempDir()
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	repoRoot = filepath.Join(realBase, "repo")
	if err := os.MkdirAll(repoRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(dir string, args ...string) string {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null",
		}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit(repoRoot, "init", "--template=", "-b", "main")
	runGit(repoRoot, "commit", "--allow-empty", "-m", "init")
	head = runGit(repoRoot, "rev-parse", "HEAD")
	wtA = filepath.Join(realBase, "wt-a")
	wtB = filepath.Join(realBase, "wt-b")
	runGit(repoRoot, "worktree", "add", "-b", "feat/a", wtA, "main")
	runGit(repoRoot, "worktree", "add", "-b", "feat/b", wtB, "main")
	return repoRoot, wtA, wtB, head
}

func runRevGuardAgentJSON(t *testing.T, port string, args ...string) (map[string]any, error) {
	t.Helper()
	var out bytes.Buffer
	full := append([]string{"agent", "-port", port}, args...)
	err := RunAgent(t.Context(), "vrn", full, strings.NewReader(""), &out)
	if err != nil {
		return nil, err
	}
	var parsed map[string]any
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid json output %q: %v", out.String(), err)
	}
	return parsed, nil
}

func TestParallelIndependentTasksStartAndSubmitWithoutFalse409(t *testing.T) {
	repoRoot, wtA, wtB, head := initRevGuardGitWorktrees(t)
	mock := &perTaskMockDesk{
		globalRev: 10,
		repoPath:  repoRoot,
		tasks: []*mockTaskState{
			{id: "task-a", number: 101, title: "Task A", updatedRev: 8, repo: "demo", branch: "main", state: "results_due", verdict: "approve", plan: 1, partState: "missing"},
			{id: "task-b", number: 102, title: "Task B", updatedRev: 9, repo: "demo", branch: "main", state: "results_due", verdict: "approve", plan: 1, partState: "missing"},
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(mock.handle))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	// Both tasks read the SAME initial snapshot rev=10.
	t.Chdir(wtA)
	resA, err := runRevGuardAgentJSON(t, port, "start", "VRN-101", "-rev", "10", "-part", "R1", "-holder", "sol-a")
	if err != nil {
		t.Fatalf("start VRN-101 failed: %v", err)
	}
	runA := int64(resA["run"].(float64))
	if gotRev := int64(resA["rev"].(float64)); gotRev != 11 {
		t.Fatalf("start VRN-101 rev = %d, want 11", gotRev)
	}

	// Global rev is now 11, but VRN-102 updated_rev is still 9 -> starting VRN-102 with rev=10 MUST succeed!
	t.Chdir(wtB)
	resB, err := runRevGuardAgentJSON(t, port, "start", "VRN-102", "-rev", "10", "-part", "R1", "-holder", "sol-b")
	if err != nil {
		t.Fatalf("start VRN-102 with shared rev=10 failed: %v", err)
	}
	runB := int64(resB["run"].(float64))
	if gotRev := int64(resB["rev"].(float64)); gotRev != 12 {
		t.Fatalf("start VRN-102 rev = %d, want 12 (bumped global rev)", gotRev)
	}

	// Verify VRN-102 sent original rev=10 to server so server keeps final CAS authority.
	if got := int64(mock.posted[1]["rev"].(float64)); got != 10 {
		t.Fatalf("POST start VRN-102 sent rev=%d, want 10", got)
	}

	// Both tasks now submit using the SAME shared rev=12 -> zero false 409!
	t.Chdir(wtA)
	if _, err := runRevGuardAgentJSON(t, port, "submit", "VRN-101", "-rev", "12", "-part", "R1", "-run", fmt.Sprint(runA), "-sha", head, "-holder", "sol-a", "-body", "done A"); err != nil {
		t.Fatalf("submit VRN-101 failed: %v", err)
	}
	t.Chdir(wtB)
	if _, err := runRevGuardAgentJSON(t, port, "submit", "VRN-102", "-rev", "12", "-part", "R1", "-run", fmt.Sprint(runB), "-sha", head, "-holder", "sol-b", "-body", "done B"); err != nil {
		t.Fatalf("submit VRN-102 with shared rev=12 failed: %v", err)
	}

	// Calling start/submit/ask/plan on VRN-101 with old rev=10 (< updated_rev=13) MUST fail locally with stale before POST!
	postsBefore := len(mock.posted)
	if _, err := runRevGuardAgentJSON(t, port, "ask", "VRN-101", "-rev", "10", "-title", "Q", "-body", "B", "-option", "A", "-option", "B"); !errors.Is(err, stale) {
		t.Fatalf("ask with stale task rev = %v, want stale", err)
	}
	if _, err := runRevGuardAgentJSON(t, port, "plan", "VRN-101", "-rev", "10", "-row", "New"); !errors.Is(err, stale) {
		t.Fatalf("plan with stale task rev = %v, want stale", err)
	}
	if len(mock.posted) != postsBefore {
		t.Fatalf("stale task rev should fail locally before POST, got %d extra POSTs", len(mock.posted)-postsBefore)
	}
}

func TestPerTaskRevForStopAskPlanProgressCriticalAndGlobalProposal(t *testing.T) {
	mock := &perTaskMockDesk{
		globalRev: 25,
		tasks: []*mockTaskState{
			{
				id: "task-a", number: 201, title: "Task A", updatedRev: 18,
				state: "results_due", verdict: "approve", plan: 1, partState: "missing",
				runs: []binding{{ID: 55, Plan: 1, Part: "R1", Root: "/tmp/wt", Branch: "feat/x", Holder: "sol"}},
			},
			{id: "task-b", number: 202, title: "Task B", updatedRev: 25, state: "needs_plan"},
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(mock.handle))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	// Global rev is 25 (bumped by Task B), Task A updated_rev is 18 -> rev=20 is fresh for Task A!
	if _, err := runRevGuardAgentJSON(t, port, "ask", "VRN-201", "-rev", "20", "-title", "Scope", "-body", "Choose", "-option", "One", "-option", "Two"); err != nil {
		t.Fatalf("ask VRN-201 with rev=20 (< global 25, >= updated_rev 18) failed: %v", err)
	}
	// Task A updated_rev is now 26, global rev is 26; bump global rev via Task B so Task A stays at 26 while global=27.
	if _, err := runRevGuardAgentJSON(t, port, "plan", "VRN-202", "-rev", "26", "-row", "Criterion B"); err != nil {
		t.Fatalf("plan VRN-202 failed: %v", err)
	}
	if _, err := runRevGuardAgentJSON(t, port, "progress", "VRN-201", "-rev", "26", "-body", "Update A"); err != nil {
		t.Fatalf("progress VRN-201 with rev=26 (< global 27) failed: %v", err)
	}
	// Task A is now 28; bump Task B to move global to 29.
	if _, err := runRevGuardAgentJSON(t, port, "ask", "VRN-202", "-rev", "28", "-title", "Q", "-body", "B", "-option", "A", "-option", "B"); err != nil {
		t.Fatalf("ask VRN-202 failed: %v", err)
	}
	if _, err := runRevGuardAgentJSON(t, port, "critical", "VRN-201", "-rev", "28", "-part", "R1", "-change", "API break", "-body", "Impact"); err != nil {
		t.Fatalf("critical VRN-201 with rev=28 (< global 29) failed: %v", err)
	}
	// Task A is now 30; bump Task B to move global to 31.
	if _, err := runRevGuardAgentJSON(t, port, "progress", "VRN-202", "-rev", "30", "-body", "Note B"); err != nil {
		t.Fatalf("progress VRN-202 failed: %v", err)
	}
	if _, err := runRevGuardAgentJSON(t, port, "stop", "VRN-201", "-rev", "30", "-run", "55", "-holder", "sol"); err != nil {
		t.Fatalf("stop VRN-201 with rev=30 (< global 31) failed: %v", err)
	}

	// Standalone proposal uses rev-floor (1 <= rev <= globalRev) and rejects future rev locally.
	propOut, err := runRevGuardAgentJSON(t, port, "proposal", "-rev", "30", "-title", "New idea", "-body", "Details")
	if err != nil {
		t.Fatalf("proposal with older global rev=30 (<= 32) failed: %v", err)
	}
	if gotRev := int64(propOut["rev"].(float64)); gotRev != 33 {
		t.Fatalf("proposal rev = %d, want 33", gotRev)
	}
	if _, err := runRevGuardAgentJSON(t, port, "proposal", "-rev", "99", "-title", "Future", "-body", "Must fail"); !errors.Is(err, stale) {
		t.Fatalf("proposal with future rev = %v, want stale", err)
	}

	// Show and brief expose updated_rev on task objects.
	shown, err := runRevGuardAgentJSON(t, port, "show", "VRN-201")
	if err != nil {
		t.Fatalf("show VRN-201 failed: %v", err)
	}
	if got := int64(shown["updated_rev"].(float64)); got != 32 {
		t.Fatalf("show VRN-201 updated_rev = %d, want 32", got)
	}
}

func TestStaleServerRacePropagatesConflictWithoutRetry(t *testing.T) {
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/state" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project": "demo",
				"data": map[string]any{
					"rev": 20,
					"tasks": []any{
						map[string]any{"id": "task-a", "number": 301, "title": "Race", "kind": "work", "state": "needs_plan", "updated_rev": 15},
					},
					"letters": []any{},
				},
			})
			return
		}
		posts++
		// Simulate server seeing concurrent task mutation (itemRev.UpdatedRev > c.Rev).
		w.WriteHeader(http.StatusConflict)
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	_, err := runRevGuardAgentJSON(t, port, "plan", "VRN-301", "-rev", "18", "-row", "Work")
	if !errors.Is(err, stale) {
		t.Fatalf("expected stale on server 409 race, got %v", err)
	}
	if posts != 1 {
		t.Fatalf("expected exactly 1 POST attempt (no retry), got %d", posts)
	}
}

func TestHandoffConsultAndRecheckRevFloor(t *testing.T) {
	repoRoot, wtA, _, head := initRevGuardGitWorktrees(t)
	digest := strings.Repeat("a", 64)
	mock := &perTaskMockDesk{
		globalRev: 40,
		repoPath:  repoRoot,
		tasks: []*mockTaskState{
			{
				id: "task-h", number: 401, title: "Handoff & Recheck", updatedRev: 30,
				repo: "demo", branch: "main", state: "results_due", verdict: "approve", plan: 1, partState: "missing",
				runs:        []binding{{ID: 71, Plan: 1, Part: "R1", Root: wtA, Branch: "feat/a", Base: head, Holder: "alice"}},
				inputChecks: []inputCheck{{ID: 91, Plan: 1, Part: "R1", Digest: digest, Status: "pending", IsLatest: true}},
			},
			{id: "task-other", number: 402, title: "Other", updatedRev: 40, state: "needs_plan"},
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(mock.handle))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	// 1. consult succeeds with rev=35 (< global 40, >= updated_rev 30) and reports bumped global rev.
	consultRes, err := runRevGuardAgentJSON(t, port, "consult", "VRN-401", "-rev", "35", "-body", "Question?")
	if err != nil {
		t.Fatalf("consult with rev=35 failed: %v", err)
	}
	if got := int64(consultRes["rev"].(float64)); got != 41 {
		t.Fatalf("consult rev = %d, want 41", got)
	}

	// Bump global via task-other -> global=42 while VRN-401 updated_rev=41.
	if _, err := runRevGuardAgentJSON(t, port, "progress", "VRN-402", "-rev", "41", "-body", "Other progress"); err != nil {
		t.Fatalf("progress VRN-402 failed: %v", err)
	}

	// 2. handoff offer succeeds with rev=41 (< global 42) and rejects stale rev=39 (< updated_rev 41) locally.
	t.Chdir(wtA)
	postsBefore := len(mock.posted)
	if _, err := runRevGuardAgentJSON(t, port, "handoff", "offer", "VRN-401", "-rev", "39", "-run", "71", "-part", "R1", "-to", "bob"); !errors.Is(err, stale) {
		t.Fatalf("stale handoff offer = %v, want stale", err)
	}
	if len(mock.posted) != postsBefore {
		t.Fatal("stale handoff offer must fail locally before POST")
	}
	offerRes, err := runRevGuardAgentJSON(t, port, "handoff", "offer", "VRN-401", "-rev", "41", "-run", "71", "-part", "R1", "-to", "bob")
	if err != nil {
		t.Fatalf("handoff offer with rev=41 (< global 42) failed: %v", err)
	}
	if got := int64(offerRes["rev"].(float64)); got != 43 {
		t.Fatalf("handoff offer rev = %d, want 43", got)
	}
	hid := int64(offerRes["handoff"].(float64))

	// Bump global via task-other -> global=44 while VRN-401 updated_rev=43.
	if _, err := runRevGuardAgentJSON(t, port, "progress", "VRN-402", "-rev", "43", "-body", "Other progress 2"); err != nil {
		t.Fatalf("progress VRN-402 failed: %v", err)
	}

	// 3. handoff decline + re-offer + handoff accept succeed with rev < globalRev.
	decRes, err := runRevGuardAgentJSON(t, port, "handoff", "decline", "VRN-401", "-rev", "43", "-handoff", fmt.Sprint(hid), "-holder", "bob")
	if err != nil {
		t.Fatalf("handoff decline with rev=43 (< global 44) failed: %v", err)
	}
	if got := int64(decRes["rev"].(float64)); got != 45 {
		t.Fatalf("handoff decline rev = %d, want 45", got)
	}
	offer2, err := runRevGuardAgentJSON(t, port, "handoff", "offer", "VRN-401", "-rev", "45", "-run", "71", "-part", "R1", "-to", "bob")
	if err != nil {
		t.Fatalf("second handoff offer failed: %v", err)
	}
	hid2 := int64(offer2["handoff"].(float64))
	if _, err := runRevGuardAgentJSON(t, port, "progress", "VRN-402", "-rev", "46", "-body", "Other progress 3"); err != nil {
		t.Fatalf("progress VRN-402 failed: %v", err)
	}
	accRes, err := runRevGuardAgentJSON(t, port, "handoff", "accept", "VRN-401", "-rev", "46", "-handoff", fmt.Sprint(hid2), "-holder", "bob", "-accept")
	if err != nil {
		t.Fatalf("handoff accept with rev=46 (< global 47) failed: %v", err)
	}
	if got := int64(accRes["rev"].(float64)); got != 48 {
		t.Fatalf("handoff accept rev = %d, want 48", got)
	}

	// Bump global via task-other -> global=49 while VRN-401 updated_rev=48.
	if _, err := runRevGuardAgentJSON(t, port, "progress", "VRN-402", "-rev", "48", "-body", "Other progress 4"); err != nil {
		t.Fatalf("progress VRN-402 failed: %v", err)
	}

	// 4. check (recheck) succeeds with rev=48 (< global 49) and rejects stale rev=47 locally.
	postsBefore = len(mock.posted)
	if _, err := runRevGuardAgentJSON(t, port, "check", "VRN-401", "-rev", "47", "-check", "91", "-pass"); !errors.Is(err, stale) {
		t.Fatalf("stale check = %v, want stale", err)
	}
	if len(mock.posted) != postsBefore {
		t.Fatal("stale check must fail locally before POST")
	}
	chkRes, err := runRevGuardAgentJSON(t, port, "check", "VRN-401", "-rev", "48", "-check", "91", "-pass")
	if err != nil {
		t.Fatalf("check with rev=48 (< global 49) failed: %v", err)
	}
	if got := int64(chkRes["rev"].(float64)); got != 50 {
		t.Fatalf("check rev = %d, want 50", got)
	}
}
