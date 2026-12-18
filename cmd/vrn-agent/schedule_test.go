package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"vernier/internal/openspec"
)

type briefSchedulePayload struct {
	Rev      int64          `json:"rev"`
	Schedule scheduleReport `json:"schedule"`
}

func decodeBrief(t *testing.T, raw string) briefSchedulePayload {
	t.Helper()
	var out briefSchedulePayload
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("decode brief: %v\n%s", err, raw)
	}
	return out
}

func serveState(t *testing.T, getState func() state) (port string, gets, posts *atomic.Int32) {
	t.Helper()
	gets = &atomic.Int32{}
	posts = &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/state":
			gets.Add(1)
			json.NewEncoder(w).Encode(getState())
		case r.Method == http.MethodPost:
			posts.Add(1)
			t.Errorf("unexpected write request during brief: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://127.0.0.1:"), gets, posts
}

func TestBriefScheduleSharedFileAndIndependent(t *testing.T) {
	current := state{Project: "proj"}
	current.Data.Rev = 205
	current.Data.Tasks = []task{
		{
			ID: "a", Number: 101, Title: "Task A", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 11, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"internal/shared.go", "internal/a.go"}}},
		},
		{
			ID: "b", Number: 102, Title: "Task B", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 12, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"internal/shared.go", "internal/b.go"}}},
		},
		{
			ID: "c", Number: 103, Title: "Task C", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 13, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"cmd/c.go"}}},
		},
	}

	port, gets, posts := serveState(t, func() state { return current })

	raw, err := invoke(port, "brief --schedule")
	if err != nil {
		t.Fatalf("brief: %v", err)
	}
	if gets.Load() != 1 || posts.Load() != 0 {
		t.Fatalf("brief must be strictly read-only: gets=%d posts=%d", gets.Load(), posts.Load())
	}
	got := decodeBrief(t, raw)
	if got.Rev != 205 {
		t.Fatalf("rev changed: got %d, want 205", got.Rev)
	}
	if len(got.Schedule.Compatible) != 2 ||
		got.Schedule.Compatible[0].Task != "VRN-101" || got.Schedule.Compatible[0].Part != "R1" ||
		got.Schedule.Compatible[1].Task != "VRN-103" || got.Schedule.Compatible[1].Part != "R1" {
		t.Fatalf("expected compatible [VRN-101 R1, VRN-103 R1], got %+v", got.Schedule.Compatible)
	}
	if len(got.Schedule.Waiting) != 1 {
		t.Fatalf("expected 1 waiting part (B), got %+v", got.Schedule.Waiting)
	}
	waitB := got.Schedule.Waiting[0]
	if waitB.Task != "VRN-102" || waitB.Part != "R1" || len(waitB.Reasons) != 1 {
		t.Fatalf("unexpected waiting B: %+v", waitB)
	}
	reason := waitB.Reasons[0]
	if reason.Code != "path_conflict" || !slices.Equal(reason.Paths, []string{"internal/shared.go"}) ||
		reason.Owner == nil || reason.Owner.Kind != "compatible_part" ||
		reason.Owner.Task != "VRN-101" || reason.Owner.Part != "R1" {
		t.Fatalf("unexpected conflict reason for B: %+v", reason)
	}

	// Now A is running as active run held by alice: C stays compatible, B cites shared file + holder alice.
	current.Data.Tasks[0].Runs = []binding{{ID: 7, Plan: 1, Part: "R1", Root: "/wt/a", Branch: "feat/a", Base: "aaa", Holder: "alice"}}
	raw, err = invoke(port, "brief --schedule")
	if err != nil {
		t.Fatalf("brief with active run: %v", err)
	}
	if posts.Load() != 0 {
		t.Fatalf("brief must never POST, got %d", posts.Load())
	}
	got = decodeBrief(t, raw)
	if len(got.Schedule.Active) != 1 || got.Schedule.Active[0].Holder != "alice" || got.Schedule.Active[0].Task != "VRN-101" {
		t.Fatalf("expected active run for VRN-101 by alice, got %+v", got.Schedule.Active)
	}
	if len(got.Schedule.Compatible) != 1 || got.Schedule.Compatible[0].Task != "VRN-103" {
		t.Fatalf("expected only VRN-103 compatible, got %+v", got.Schedule.Compatible)
	}
	if len(got.Schedule.Waiting) != 1 || got.Schedule.Waiting[0].Task != "VRN-102" {
		t.Fatalf("expected VRN-102 waiting, got %+v", got.Schedule.Waiting)
	}
	reason = got.Schedule.Waiting[0].Reasons[0]
	if reason.Code != "path_conflict" || !slices.Equal(reason.Paths, []string{"internal/shared.go"}) ||
		reason.Owner == nil || reason.Owner.Kind != "active_run" ||
		reason.Owner.Task != "VRN-101" || reason.Owner.Part != "R1" ||
		reason.Owner.Holder != "alice" || reason.Owner.Run != 7 ||
		!strings.Contains(got.Schedule.Waiting[0].Reason, "internal/shared.go") ||
		!strings.Contains(got.Schedule.Waiting[0].Reason, "alice") {
		t.Fatalf("expected active-run overlap citing file and holder alice, got %+v", got.Schedule.Waiting[0])
	}
}

func TestBriefScheduleRecalculatesAfterRelease(t *testing.T) {
	current := state{Project: "proj"}
	current.Data.Rev = 50
	current.Data.Tasks = []task{
		{
			ID: "a", Number: 101, Title: "Task A", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 21, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"shared/common.go"}}},
			Runs:  []binding{{ID: 10, Plan: 1, Part: "R1", Root: "/wt/a", Branch: "feat/a", Base: "aaa", Holder: "alice"}},
		},
		{
			ID: "b", Number: 102, Title: "Task B", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 22, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"shared/"}}},
		},
	}

	port, _, posts := serveState(t, func() state { return current })

	before := decodeBrief(t, mustInvoke(t, port, "brief --schedule"))
	if len(before.Schedule.Compatible) != 0 || len(before.Schedule.Waiting) != 1 || before.Schedule.Waiting[0].Task != "VRN-102" {
		t.Fatalf("expected VRN-102 waiting while VRN-101 active, got %+v", before.Schedule)
	}

	// Release path: active run on A is submitted (no longer in Runs, part moved to review).
	current.Data.Rev = 51
	current.Data.Tasks[0].Runs = nil
	current.Data.Tasks[0].Parts[0].State = "review"

	after := decodeBrief(t, mustInvoke(t, port, "brief --schedule"))
	if posts.Load() != 0 {
		t.Fatalf("brief performed writes: %d", posts.Load())
	}
	if len(after.Schedule.Active) != 0 || len(after.Schedule.Waiting) != 0 ||
		len(after.Schedule.Compatible) != 1 || after.Schedule.Compatible[0].Task != "VRN-102" {
		t.Fatalf("expected VRN-102 promoted to compatible after release, got %+v", after.Schedule)
	}
}

func TestBriefScheduleOpenSpecReadinessR2Only(t *testing.T) {
	bundle := &openspec.Bundle{
		Change: "demo-change",
		Files: []openspec.File{
			{Path: "docs/adr/ADR-0002-demo.md", Body: "# ADR-0002"},
			{Path: "openspec/architecture.yaml", Body: "system: demo"},
			{Path: "openspec/changes/demo-change/proposal.md", Body: "# Proposal"},
			{Path: "openspec/changes/demo-change/specs/worktree-git/spec.md", Body: "## ADDED Requirements"},
		},
	}
	current := state{Project: "proj"}
	current.Data.Rev = 77
	current.Data.Tasks = []task{
		{
			ID: "spec-task", Number: 128, Title: "Spec task", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 31, Verdict: "approve",
			Parts: []part{
				{Key: "R1", State: "missing", Paths: []string{"internal/desk/run.go"}},
				{Key: "R2", State: "missing", Paths: []string{"openspec/changes/demo-change/", "cmd/vrn-agent/schedule.go"}},
			},
			History: []review{
				{ID: 31, Plan: 1, Decision: "approve", OpenSpec: bundle},
			},
		},
	}

	port, _, posts := serveState(t, func() state { return current })

	got := decodeBrief(t, mustInvoke(t, port, "brief --schedule"))
	if posts.Load() != 0 {
		t.Fatalf("brief performed writes: %d", posts.Load())
	}
	// R2 covers the pinned OpenSpec change files -> R2 is compatible; R1 waits with openspec_not_ready citing R2.
	if len(got.Schedule.Compatible) != 1 || got.Schedule.Compatible[0].Part != "R2" {
		t.Fatalf("expected R2 compatible, got %+v", got.Schedule.Compatible)
	}
	if len(got.Schedule.Waiting) != 1 || got.Schedule.Waiting[0].Part != "R1" {
		t.Fatalf("expected R1 waiting on OpenSpec readiness, got %+v", got.Schedule.Waiting)
	}
	reason := got.Schedule.Waiting[0].Reasons[0]
	wantFiles := []string{
		"openspec/changes/demo-change/proposal.md",
		"openspec/changes/demo-change/specs/worktree-git/spec.md",
	}
	if reason.Code != "openspec_not_ready" || !slices.Equal(reason.Providers, []string{"R2"}) ||
		!slices.Equal(reason.Files, wantFiles) || !strings.Contains(reason.Message, "R2") {
		t.Fatalf("unexpected OpenSpec wait reason: %+v", reason)
	}

	// Once R2 is accepted, R1 is no longer blocked by OpenSpec readiness.
	current.Data.Tasks[0].Parts[1].State = "accepted"
	got = decodeBrief(t, mustInvoke(t, port, "brief --schedule"))
	if len(got.Schedule.Waiting) != 0 || len(got.Schedule.Compatible) != 1 || got.Schedule.Compatible[0].Part != "R1" {
		t.Fatalf("expected R1 unblocked after R2 accepted, got %+v", got.Schedule)
	}
}

func TestBriefScheduleIdleDirectoryDoesNotBlock(t *testing.T) {
	// Create a real Git repository and an idle worktree with dirty files, but NO active work_run in Desk.
	repoDir := t.TempDir()
	checkoutGit(t, repoDir, "init", "-b", "main", "--template=")
	checkoutGit(t, repoDir, "commit", "--allow-empty", "-m", "base")
	idleWT := filepath.Join(t.TempDir(), "idle-wt")
	checkoutGit(t, repoDir, "worktree", "add", "-b", "feat/idle", idleWT, "main")
	if err := os.WriteFile(filepath.Join(idleWT, "scratch.txt"), []byte("uncommitted"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(idleWT)

	current := state{
		Project: "proj",
		Repos:   map[string]struct{ Path, Branch string }{"proj": {Path: repoDir, Branch: "main"}},
	}
	current.Data.Rev = 88
	current.Data.Tasks = []task{
		{
			ID: "a", Number: 101, Title: "Task A", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 41, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"a.go"}}},
		},
		{
			ID: "b", Number: 102, Title: "Task B", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 42, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"b.go"}}},
		},
	}

	port, _, posts := serveState(t, func() state { return current })

	// Idle worktree without active work_run must NOT occupy alice or block any part.
	got := decodeBrief(t, mustInvoke(t, port, "brief --schedule -holder alice"))
	if posts.Load() != 0 {
		t.Fatalf("brief performed writes: %d", posts.Load())
	}
	if len(got.Schedule.Active) != 0 || len(got.Schedule.BusyHolders) != 0 ||
		len(got.Schedule.Waiting) != 0 || len(got.Schedule.Compatible) != 2 {
		t.Fatalf("idle directory wrongly blocked schedule: %+v", got.Schedule)
	}

	// Only an active work_run occupies alice; bob remains free for VRN-102 R1.
	current.Data.Tasks[0].Runs = []binding{{ID: 9, Plan: 1, Part: "R1", Root: idleWT, Branch: "feat/idle", Base: "aaa", Holder: "alice"}}
	aliceView := decodeBrief(t, mustInvoke(t, port, "brief --schedule -holder alice"))
	if len(aliceView.Schedule.BusyHolders) != 1 || aliceView.Schedule.BusyHolders[0].Holder != "alice" ||
		len(aliceView.Schedule.Compatible) != 0 || len(aliceView.Schedule.Waiting) != 1 ||
		aliceView.Schedule.Waiting[0].Reasons[0].Code != "holder_busy" {
		t.Fatalf("expected holder_busy for alice, got %+v", aliceView.Schedule)
	}
	bobView := decodeBrief(t, mustInvoke(t, port, "brief --schedule -holder bob"))
	if len(bobView.Schedule.Compatible) != 1 || bobView.Schedule.Compatible[0].Task != "VRN-102" || len(bobView.Schedule.Waiting) != 0 {
		t.Fatalf("expected bob unblocked for VRN-102, got %+v", bobView.Schedule)
	}
}

func TestBriefScheduleDependenciesL3AndNonCode(t *testing.T) {
	pub := false
	current := state{Project: "proj"}
	current.Data.Rev = 91
	current.Data.Letters = []letter{
		{ID: 17, Task: "t1", Private: &pub, Critical: &criticalLetter{Part: "R3", Plan: 1, Allowed: true}},
	}
	current.Data.Tasks = []task{
		{
			ID: "t1", Number: 101, Title: "Code task", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 51, Verdict: "approve",
			Parts: []part{
				{Key: "R1", State: "missing", Paths: []string{"one.go"}},
				{Key: "R2", State: "missing", Paths: []string{"two.go"}, Depends: []string{"R1"}},
				{Key: "R3", State: "missing", Paths: []string{"three.go"}, Critical: &criticalRef{Letter: 17, Status: "pending"}},
			},
		},
		{
			ID: "t2", Number: 102, Title: "Dependent code task", Kind: "work", Repo: "proj", Branch: "main",
			State: "results_due", Plan: 1, Request: 52, Verdict: "approve",
			Parts: []part{
				{Key: "R1", State: "missing", Paths: []string{"four.go"}, Depends: []string{"VRN-101:R1"}},
			},
		},
		{
			ID: "t3", Number: 103, Title: "Study note A", Kind: "work",
			State: "results_due", Plan: 1, Request: 53, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing"}},
		},
		{
			ID: "t4", Number: 104, Title: "Study note B", Kind: "work",
			State: "results_due", Plan: 1, Request: 54, Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing"}},
		},
	}

	port, _, _ := serveState(t, func() state { return current })
	got := decodeBrief(t, mustInvoke(t, port, "brief --schedule"))

	// Compatible: VRN-101 R1 + non-code VRN-103 R1 + non-code VRN-104 R1 (no false Git conflicts).
	if len(got.Schedule.Compatible) != 3 ||
		got.Schedule.Compatible[0].Task != "VRN-101" ||
		got.Schedule.Compatible[1].Task != "VRN-103" ||
		got.Schedule.Compatible[2].Task != "VRN-104" {
		t.Fatalf("unexpected compatible parts: %+v", got.Schedule.Compatible)
	}
	if len(got.Schedule.Waiting) != 3 {
		t.Fatalf("expected 3 waiting parts (R2 dep, R3 L3, VRN-102 dep), got %+v", got.Schedule.Waiting)
	}
	if got.Schedule.Waiting[0].Part != "R2" || got.Schedule.Waiting[0].Reasons[0].Code != "dependency" {
		t.Fatalf("expected R2 waiting on dependency, got %+v", got.Schedule.Waiting[0])
	}
	if got.Schedule.Waiting[1].Part != "R3" || got.Schedule.Waiting[1].Reasons[0].Code != "critical_l3" || got.Schedule.Waiting[1].Reasons[0].Letter != 17 {
		t.Fatalf("expected R3 waiting on critical_l3, got %+v", got.Schedule.Waiting[1])
	}
	if got.Schedule.Waiting[2].Task != "VRN-102" || got.Schedule.Waiting[2].Reasons[0].Code != "dependency" {
		t.Fatalf("expected VRN-102 waiting on cross-task dependency, got %+v", got.Schedule.Waiting[2])
	}
}

func TestPlanDependsFlagValidation(t *testing.T) {
	port := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		var cmd struct {
			Action string `json:"action"`
			Rows   []row  `json:"rows"`
		}
		if err := json.NewDecoder(r.Body).Decode(&cmd); err != nil {
			t.Error(err)
		}
		if cmd.Action != "plan" || len(cmd.Rows) != 2 || !slices.Equal(cmd.Rows[1].Depends, []string{"R1", "VRN-103:R1"}) {
			t.Errorf("unexpected plan payload: %+v", cmd)
		}
		w.Write([]byte(`{"request":19}`))
	})
	if _, err := invoke(port, "plan VRN-102 -rev 12 -depends R1 -row first"); err == nil {
		t.Fatal("expected rejection for -depends before -row")
	}
	if _, err := invoke(port, "plan VRN-102 -rev 12 -row first -depends invalid"); err == nil {
		t.Fatal("expected rejection for invalid -depends")
	}
	got, err := invoke(port, "plan VRN-102 -rev 12 -row first -row second -depends R1 -depends vrn-103:r1")
	if err != nil || !strings.Contains(got, "#review-19") {
		t.Fatalf("plan -depends failed: %s %v", got, err)
	}
}

func mustInvoke(t *testing.T, port, line string) string {
	t.Helper()
	got, err := invoke(port, line)
	if err != nil {
		t.Fatalf("%s: %v", line, err)
	}
	return got
}
