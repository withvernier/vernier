package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type briefReadyPayload struct {
	Mode    string `json:"mode"`
	Rev     int64  `json:"rev"`
	Project string `json:"project"`
	Holder  string `json:"holder"`
	Ready   []struct {
		Task  string   `json:"task"`
		Part  string   `json:"part"`
		Title string   `json:"title"`
		Paths []string `json:"paths"`
	} `json:"ready"`
	Active []struct {
		Task   string   `json:"task"`
		Part   string   `json:"part"`
		Run    int64    `json:"run"`
		Holder string   `json:"holder"`
		Branch string   `json:"branch"`
		Paths  []string `json:"paths"`
	} `json:"active"`
	Blocked []struct {
		Task          string   `json:"task"`
		Part          string   `json:"part"`
		Title         string   `json:"title"`
		Codes         []string `json:"codes"`
		ConflictPaths []string `json:"conflict_paths"`
		BlockedBy     []string `json:"blocked_by"`
		UnblockHint   string   `json:"unblock_hint"`
	} `json:"blocked"`
	Counts struct {
		Ready            int `json:"ready"`
		Active           int `json:"active"`
		Blocked          int `json:"blocked"`
		PendingDecisions int `json:"pending_decisions"`
		PendingMerges    int `json:"pending_merges"`
	} `json:"counts"`
}

func decodeBriefReady(t *testing.T, raw string) briefReadyPayload {
	t.Helper()
	var out briefReadyPayload
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("decode brief --ready: %v\n%s", err, raw)
	}
	return out
}

func TestBriefReadyCompactAndBackwardsCompat(t *testing.T) {
	pub := false
	current := state{Project: "proj"}
	current.Data.Rev = 301
	current.Data.Letters = []letter{
		{ID: 44, Private: &pub, Status: "pending", Title: "Pending proposal"},
	}
	current.Data.Tasks = []task{
		{
			ID: "a", Number: 101, Title: "Active task", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 11, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"internal/desk/work_submit.go"}}},
			Runs:  []binding{{ID: 7, Plan: 1, Part: "R1", Root: "/wt/a", Branch: "feat/a", Base: "aaa", Holder: "alice"}},
		},
		{
			ID: "b", Number: 102, Title: "Broad dir task", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 12, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"internal/desk/", "docs/agent.md"}}},
		},
		{
			ID: "c", Number: 103, Title: "Independent task", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 13, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"cmd/vrn-agent/main.go"}}},
		},
	}

	port, gets, posts := serveState(t, func() state { return current })

	fullRaw := mustInvoke(t, port, "brief --full")
	readyRaw := mustInvoke(t, port, "brief --ready")
	if gets.Load() != 2 || posts.Load() != 0 {
		t.Fatalf("expected 2 GETs and 0 POSTs, got gets=%d posts=%d", gets.Load(), posts.Load())
	}

	// Full brief remains backwards compatible and includes unblock_hint on schedule.waiting.
	var fullMap map[string]any
	if err := json.Unmarshal([]byte(fullRaw), &fullMap); err != nil {
		t.Fatalf("unmarshal full brief: %v", err)
	}
	for _, key := range []string{"rev", "project", "tasks", "mail", "decisions", "merges", "participation", "schedule"} {
		if _, ok := fullMap[key]; !ok {
			t.Fatalf("full brief missing legacy key %q", key)
		}
	}
	fullSched := decodeBrief(t, fullRaw)
	if len(fullSched.Schedule.Waiting) != 1 || !strings.Contains(fullSched.Schedule.Waiting[0].UnblockHint, "internal/desk/") {
		t.Fatalf("expected unblock_hint on full brief waiting item, got %+v", fullSched.Schedule.Waiting)
	}

	// Ready mode is compact and omits verbose top-level sections.
	var readyMap map[string]any
	if err := json.Unmarshal([]byte(readyRaw), &readyMap); err != nil {
		t.Fatalf("unmarshal ready brief: %v", err)
	}
	for _, omitted := range []string{"tasks", "mail", "decisions", "merges", "participation", "schedule"} {
		if _, exists := readyMap[omitted]; exists {
			t.Fatalf("brief --ready must omit verbose key %q", omitted)
		}
	}
	if len(readyRaw) >= len(fullRaw) {
		t.Fatalf("expected brief --ready (%d bytes) to be smaller than full brief (%d bytes)", len(readyRaw), len(fullRaw))
	}

	ready := decodeBriefReady(t, readyRaw)
	if ready.Mode != "ready" || ready.Rev != 301 || ready.Project != "proj" {
		t.Fatalf("unexpected ready header: %+v", ready)
	}
	if len(ready.Ready) != 1 || ready.Ready[0].Task != "VRN-103" || ready.Ready[0].Part != "R1" {
		t.Fatalf("unexpected ready list: %+v", ready.Ready)
	}
	if len(ready.Active) != 1 || ready.Active[0].Task != "VRN-101" || ready.Active[0].Holder != "alice" {
		t.Fatalf("unexpected active list: %+v", ready.Active)
	}
	if len(ready.Blocked) != 1 || ready.Blocked[0].Task != "VRN-102" ||
		!slices.Equal(ready.Blocked[0].Codes, []string{"path_conflict"}) ||
		!slices.Equal(ready.Blocked[0].ConflictPaths, []string{"internal/desk/work_submit.go"}) ||
		!strings.Contains(ready.Blocked[0].UnblockHint, "internal/desk/") ||
		!strings.Contains(ready.Blocked[0].UnblockHint, "internal/desk/work_submit.go") ||
		!strings.Contains(ready.Blocked[0].UnblockHint, "vrn agent plan VRN-102 -rev 301 -impact R1") {
		t.Fatalf("unexpected blocked item: %+v", ready.Blocked)
	}
	if ready.Counts.Ready != 1 || ready.Counts.Active != 1 || ready.Counts.Blocked != 1 || ready.Counts.PendingDecisions != 1 {
		t.Fatalf("unexpected counts: %+v", ready.Counts)
	}

	// Single-dash -ready and combined flag orders with -holder work identically.
	for _, cmdLine := range []string{
		"brief --ready -holder alice",
		"brief -ready -holder alice",
		"brief -holder alice --ready",
	} {
		out := decodeBriefReady(t, mustInvoke(t, port, cmdLine))
		if out.Holder != "alice" || len(out.Ready) != 0 || len(out.Blocked) != 2 {
			t.Fatalf("%q: unexpected holder-filtered ready output: %+v", cmdLine, out)
		}
	}
}

func TestUnblockHintPathNarrowingCases(t *testing.T) {
	pub := false
	current := state{Project: "proj"}
	current.Data.Rev = 410
	current.Data.Letters = []letter{
		{ID: 55, Task: "t-l3", Private: &pub, Critical: &criticalLetter{Part: "R1", Plan: 1, Allowed: true}},
	}
	current.Data.Tasks = []task{
		// Compatible broad-dir task blocks exact-file task VRN-202.
		{
			ID: "t-comp-broad", Number: 201, Title: "Broad compatible", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 21, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"internal/desk/"}}},
		},
		{
			ID: "t-exact", Number: 202, Title: "Exact file waiting on compatible broad", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 22, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"internal/desk/merge.go"}}},
		},
		// Active broad-dir task blocks exact-file task VRN-204.
		{
			ID: "t-act-broad", Number: 203, Title: "Active broad", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 23, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"web/src/"}}},
			Runs:  []binding{{ID: 8, Plan: 1, Part: "R1", Root: "/wt/web", Branch: "feat/web", Base: "bbb", Holder: "bob"}},
		},
		{
			ID: "t-act-file", Number: 204, Title: "Exact file waiting on active broad", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 24, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"web/src/App.tsx"}}},
		},
		// Exact file-to-file collision with active run.
		{
			ID: "t-file-act", Number: 205, Title: "Active exact file", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 25, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"docs/agent.md"}}},
			Runs:  []binding{{ID: 9, Plan: 1, Part: "R1", Root: "/wt/doc", Branch: "feat/doc", Base: "ccc", Holder: "carol"}},
		},
		{
			ID: "t-file-wait", Number: 206, Title: "Waiting exact file", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 26, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"docs/agent.md"}}},
		},
		// L3 critical blocker.
		{
			ID: "t-l3", Number: 207, Title: "Critical L3 task", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 27, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"pkg/l3.go"}, Critical: &criticalRef{Letter: 55, Status: "pending"}}},
		},
	}

	port, _, _ := serveState(t, func() state { return current })
	ready := decodeBriefReady(t, mustInvoke(t, port, "brief --ready"))

	byTask := map[string]string{}
	for _, b := range ready.Blocked {
		byTask[b.Task] = b.UnblockHint
	}

	// VRN-202: owner VRN-201 is compatible_part with broad dir -> hint targets VRN-201 plan narrowing.
	if h := byTask["VRN-202"]; !strings.Contains(h, "VRN-201 R1") || !strings.Contains(h, "internal/desk/") || !strings.Contains(h, "vrn agent plan VRN-201 -rev 410 -impact R1") {
		t.Fatalf("VRN-202 unexpected unblock_hint: %q", h)
	}
	// VRN-204: owner VRN-203 is active_run with broad dir -> hint mentions active broad dir web/src/.
	if h := byTask["VRN-204"]; !strings.Contains(h, "web/src/") || !strings.Contains(h, "VRN-203 R1") {
		t.Fatalf("VRN-204 unexpected unblock_hint: %q", h)
	}
	// VRN-206: exact file collision with active run carol -> hint cites docs/agent.md and carol.
	if h := byTask["VRN-206"]; !strings.Contains(h, "docs/agent.md") || !strings.Contains(h, "carol") {
		t.Fatalf("VRN-206 unexpected unblock_hint: %q", h)
	}
	// VRN-207: L3 critical -> hint includes wait -letter 55.
	if h := byTask["VRN-207"]; !strings.Contains(h, "wait -letter 55") {
		t.Fatalf("VRN-207 unexpected unblock_hint: %q", h)
	}
}

func TestPlanBroadDirectoryWarnings(t *testing.T) {
	repoDir := t.TempDir()
	// Create a broad depth-2 directory with 6 files and a small scoped depth-3 change dir with 2 files.
	broadDir := filepath.Join(repoDir, "internal", "desk")
	smallDir := filepath.Join(repoDir, "openspec", "changes", "my-change")
	if err := os.MkdirAll(broadDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(smallDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.go", "b.go", "c.go", "d.go", "e.go", "f.go"} {
		if err := os.WriteFile(filepath.Join(broadDir, name), []byte("package desk\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"proposal.md", "tasks.md"} {
		if err := os.WriteFile(filepath.Join(smallDir, name), []byte("# doc\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	current := state{
		Project: "proj",
		Repos:   map[string]struct{ Path, Branch string }{"proj": {Path: repoDir, Branch: "main"}},
	}
	current.Data.Rev = 88
	current.Data.Tasks = []task{
		{
			ID: "other", Number: 101, Title: "Other open task", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 10, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"internal/desk/a.go"}}},
		},
		{
			ID: "target", Number: 102, Title: "Planned task", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 11, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"cmd/vrn-agent/main.go"}}},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/state":
			_ = json.NewEncoder(w).Encode(current)
		case r.Method == http.MethodPost && r.URL.Path == "/api/action":
			_, _ = w.Write([]byte(`{"request":77}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	// 1. Exact file + small depth-3 OpenSpec change dir -> no warnings.
	cleanOut := mustInvoke(t, port, "plan VRN-102 -rev 88 -row Exact -path internal/desk/b.go -path openspec/changes/my-change/")
	var cleanResp map[string]any
	if err := json.Unmarshal([]byte(cleanOut), &cleanResp); err != nil {
		t.Fatalf("decode clean plan resp: %v", err)
	}
	if _, hasWarn := cleanResp["warnings"]; hasWarn {
		t.Fatalf("expected no warnings for exact file and small change dir, got %s", cleanOut)
	}

	// 2. Depth-1 dir and overlapping depth-2 dir -> non-blocking warnings with overlap details.
	warnOut := mustInvoke(t, port, "plan VRN-102 -rev 88 -row Broad -path internal/ -path internal/desk/")
	var warnResp struct {
		Request  int64 `json:"request"`
		Warnings []struct {
			Code       string   `json:"code"`
			Part       string   `json:"part"`
			Path       string   `json:"path"`
			Message    string   `json:"message"`
			FileCount  int      `json:"file_count"`
			Overlaps   []string `json:"overlaps"`
			Suggestion string   `json:"suggestion"`
		} `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(warnOut), &warnResp); err != nil {
		t.Fatalf("decode warn plan resp: %v", err)
	}
	if warnResp.Request != 77 || len(warnResp.Warnings) != 2 {
		t.Fatalf("expected request 77 and 2 warnings, got %+v", warnResp)
	}
	if warnResp.Warnings[0].Code != "broad_directory_path" || warnResp.Warnings[0].Path != "internal/" ||
		!slices.Contains(warnResp.Warnings[0].Overlaps, "VRN-101:R1") {
		t.Fatalf("unexpected first warning: %+v", warnResp.Warnings[0])
	}
	if warnResp.Warnings[1].Path != "internal/desk/" || warnResp.Warnings[1].FileCount != 6 ||
		!slices.Contains(warnResp.Warnings[1].Overlaps, "VRN-101:R1") {
		t.Fatalf("unexpected second warning: %+v", warnResp.Warnings[1])
	}

	// 3. Help outputs document --ready and plan broad-directory warnings.
	var helpBuf bytes.Buffer
	if err := runWithProgram(context.Background(), "vrn", []string{"agent", "brief", "-h"}, strings.NewReader(""), &helpBuf); err != nil {
		t.Fatalf("brief -h failed: %v", err)
	}
	if !strings.Contains(helpBuf.String(), "--ready") {
		t.Fatalf("brief -h missing --ready:\n%s", helpBuf.String())
	}
	helpBuf.Reset()
	if err := runWithProgram(context.Background(), "vrn", []string{"agent", "plan", "-h"}, strings.NewReader(""), &helpBuf); err != nil {
		t.Fatalf("plan -h failed: %v", err)
	}
	if !strings.Contains(helpBuf.String(), "warnings") {
		t.Fatalf("plan -h missing warnings note:\n%s", helpBuf.String())
	}
}
