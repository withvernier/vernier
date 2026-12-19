package agentcli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSiblingPartCLIPinsPlan(t *testing.T) {
	repo, a, b, head := initRevGuardGitWorktrees(t)
	t.Chdir(b)
	for _, cmd := range []string{"start", "submit"} {
		tk := &mockTaskState{id: "task-a", number: 101, title: "Task A", updatedRev: 11, repo: "demo", branch: "main", state: "results_due", verdict: "approve", plan: 1, partState: "missing"}
		args := []string{cmd, "VRN-101", "-rev", "10", "-part", "R2", "-holder", "sol-b"}
		if cmd == "start" {
			tk.runs = []binding{{ID: 1, Plan: 1, Part: "R1", Root: a, Branch: "feat/a", Base: head, Holder: "sol-a"}}
		} else {
			tk.partState = "review"
			tk.runs = []binding{{ID: 2, Plan: 1, Part: "R2", Root: b, Branch: "feat/b", Base: head, Holder: "sol-b"}}
			args = append(args, "-run", "2", "-sha", head, "-body", "done")
		}
		m := &perTaskMockDesk{globalRev: 11, repoPath: repo, tasks: []*mockTaskState{tk}}
		snapshot := m.snapshotLocked()
		item := snapshot["data"].(map[string]any)["tasks"].([]any)[0].(map[string]any)
		item["parts"] = append(item["parts"].([]any), map[string]any{"key": "R2", "state": "missing", "version": 1})
		posts := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" {
				posts++
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["plan"] != float64(1) || body["rev"] != float64(10) {
					t.Errorf("missing caller revision or plan: %v, %v", body, err)
				}
				json.NewEncoder(w).Encode(map[string]int{"run": 2, "request": 3})
				return
			}
			json.NewEncoder(w).Encode(snapshot)
		}))
		_, err := runRevGuardAgentJSON(t, strings.TrimPrefix(srv.URL, "http://127.0.0.1:"), args...)
		srv.Close()
		if err != nil || posts != 1 {
			t.Errorf("%s R2 after R1 with same plan: %v, POST count %d want 1", cmd, err, posts)
		}
	}
}
func TestConcurrentWriteReportsCommittedRev(t *testing.T) {
	m := &perTaskMockDesk{globalRev: 10, tasks: []*mockTaskState{{id: "task-a", number: 101, title: "Task A", updatedRev: 9, state: "needs_plan"}}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			m.mu.Lock()
			m.globalRev++
			m.mu.Unlock()
		}
		m.handle(w, r)
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
	out, err := runRevGuardAgentJSON(t, port, "plan", "VRN-101", "-rev", "10", "-row", "work")
	if err != nil {
		t.Fatal(err)
	}
	if got := int64(out["rev"].(float64)); got != m.tasks[0].updatedRev {
		t.Errorf("plan CLI rev=%d actual task rev=%d", got, m.tasks[0].updatedRev)
	}
}
