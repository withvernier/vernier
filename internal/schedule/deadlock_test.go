package schedule

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPendingResultDeadlockTwoTasks(t *testing.T) {
	t.Parallel()

	waiting := []Waiting{
		{
			Task: "VRN-1213",
			Part: "R2",
			Reasons: []Reason{
				{
					Code:    "pending_result",
					Message: "общий файл internal/desk/api.go занят ожидающим результатом VRN-1223 R1",
					Paths:   []string{"internal/desk/api.go"},
					Status:  "accepted",
					Owner:   &Owner{Kind: "pending_result", Task: "VRN-1223", Part: "R1", SHA: "sha-1223"},
				},
			},
			UnblockHint: "старая подсказка",
		},
		{
			Task: "VRN-1223",
			Part: "R2",
			Reasons: []Reason{
				{
					Code:    "pending_result",
					Message: "общий файл internal/schedule/schedule.go занят ожидающим результатом VRN-1213 R1",
					Paths:   []string{"internal/schedule/schedule.go"},
					Status:  "accepted",
					Owner:   &Owner{Kind: "pending_result", Task: "VRN-1213", Part: "R1", SHA: "sha-1213"},
				},
			},
			UnblockHint: "старая подсказка",
		},
	}

	AnnotatePendingResultDeadlocks(waiting)

	wantLabel := "VRN-1213 ↔ VRN-1223"
	wantMsg := "Циклическая блокировка ожидающих результатов: " + wantLabel
	wantHint := "Циклическая блокировка ожидающих результатов (" + wantLabel + "): вынесите или исключите конфликтующую часть из одного из планов, чтобы разблокировать слияние."

	for i, tc := range []struct {
		wantOwnerTask string
		wantOwnerPart string
		wantPaths     []string
	}{
		{"VRN-1223", "R1", []string{"internal/desk/api.go"}},
		{"VRN-1213", "R1", []string{"internal/schedule/schedule.go"}},
	} {
		w := waiting[i]
		if len(w.Reasons) != 2 {
			t.Fatalf("waiting[%d] reasons len = %d, want 2: %+v", i, len(w.Reasons), w.Reasons)
		}
		got := w.Reasons[0]
		if got.Code != ReasonPendingResultDeadlock || got.Status != "deadlock" || got.Next != "break_cycle" || got.Message != wantMsg {
			t.Fatalf("waiting[%d] deadlock reason = %+v, want code=%q status=deadlock next=break_cycle msg=%q", i, got, ReasonPendingResultDeadlock, wantMsg)
		}
		if got.Owner == nil || got.Owner.Task != tc.wantOwnerTask || got.Owner.Part != tc.wantOwnerPart {
			t.Fatalf("waiting[%d] deadlock owner = %+v, want %s:%s", i, got.Owner, tc.wantOwnerTask, tc.wantOwnerPart)
		}
		if !slices.Equal(got.Paths, tc.wantPaths) {
			t.Fatalf("waiting[%d] deadlock paths = %v, want %v", i, got.Paths, tc.wantPaths)
		}
		if w.UnblockHint != wantHint {
			t.Fatalf("waiting[%d] UnblockHint = %q, want %q", i, w.UnblockHint, wantHint)
		}
		if w.Unblock == nil || w.Unblock.Action != "break_cycle" || w.Unblock.Hint != wantHint {
			t.Fatalf("waiting[%d] Unblock = %+v", i, w.Unblock)
		}
		if !strings.HasPrefix(w.Reason, wantMsg) {
			t.Fatalf("waiting[%d] Reason = %q, want prefix %q", i, w.Reason, wantMsg)
		}
	}

	// Idempotency: calling again must not duplicate the deadlock reason.
	AnnotatePendingResultDeadlocks(waiting)
	for i, w := range waiting {
		if len(w.Reasons) != 2 {
			t.Fatalf("second AnnotatePendingResultDeadlocks duplicated reason on waiting[%d]: %+v", i, w.Reasons)
		}
	}
}

func TestPendingResultDeadlockAssessIntegration(t *testing.T) {
	repo := initTestRepo(t)
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	for _, name := range []string{"a.go", "b.go"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte("package keep\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("add", "a.go", "b.go")
	run("commit", "-m", "add a and b")
	mainSHA := run("rev-parse", "HEAD")

	run("checkout", "-b", "feat/t1-r1", mainSHA)
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package keep\n// t1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "a.go")
	run("commit", "-m", "t1 r1")
	sha1 := run("rev-parse", "HEAD")

	run("checkout", "-b", "feat/t2-r1", mainSHA)
	if err := os.WriteFile(filepath.Join(repo, "b.go"), []byte("package keep\n// t2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "b.go")
	run("commit", "-m", "t2 r1")
	sha2 := run("rev-parse", "HEAD")
	run("checkout", "main")

	snap := Snapshot{
		Rev:   12,
		Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}},
		Tasks: []Task{
			{
				ID: "t1", Number: 1213, Title: "Task 1213", Kind: "work", Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{
					{Key: "R1", State: "accepted", Paths: []string{"a.go"}, Commits: map[string]string{"repo": sha1}, Due: []string{"repo"}},
					{Key: "R2", State: "missing", Paths: []string{"b.go"}},
				},
				History: []Review{{ID: 1, Plan: 1, Key: "R1", Commits: map[string]string{"repo": sha1}, Checkout: &Checkout{Branch: "feat/t1-r1", Base: mainSHA}}},
			},
			{
				ID: "t2", Number: 1223, Title: "Task 1223", Kind: "work", Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{
					{Key: "R1", State: "accepted", Paths: []string{"b.go"}, Commits: map[string]string{"repo": sha2}, Due: []string{"repo"}},
					{Key: "R2", State: "missing", Paths: []string{"a.go"}},
				},
				History: []Review{{ID: 2, Plan: 1, Key: "R1", Commits: map[string]string{"repo": sha2}, Checkout: &Checkout{Branch: "feat/t2-r1", Base: mainSHA}}},
			},
		},
	}

	report := Build(t.Context(), snap, "", Options{})
	if len(report.Waiting) != 2 {
		t.Fatalf("expected 2 waiting parts, got %+v", report.Waiting)
	}
	for _, w := range report.Waiting {
		if len(w.Reasons) == 0 || w.Reasons[0].Code != ReasonPendingResultDeadlock {
			t.Fatalf("expected %s first for %s %s, got %+v", ReasonPendingResultDeadlock, w.Task, w.Part, w.Reasons)
		}
		if !strings.Contains(w.UnblockHint, "VRN-1213 ↔ VRN-1223") {
			t.Fatalf("expected cycle label in UnblockHint for %s %s, got %q", w.Task, w.Part, w.UnblockHint)
		}
	}
}

func TestPendingResultDeadlockThreeTasks(t *testing.T) {
	t.Parallel()

	waiting := []Waiting{
		{
			Task: "VRN-30",
			Part: "R2",
			Reasons: []Reason{
				{Code: "pending_result", Paths: []string{"a.go"}, Owner: &Owner{Kind: "pending_result", Task: "VRN-10", Part: "R1"}},
			},
		},
		{
			Task: "VRN-10",
			Part: "R2",
			Reasons: []Reason{
				{Code: "pending_result", Paths: []string{"b.go"}, Owner: &Owner{Kind: "pending_result", Task: "VRN-20", Part: "R1"}},
			},
		},
		{
			Task: "VRN-20",
			Part: "R2",
			Reasons: []Reason{
				{Code: "pending_result", Paths: []string{"c.go"}, Owner: &Owner{Kind: "pending_result", Task: "VRN-30", Part: "R1"}},
			},
		},
		// Non-cycle task pointing into the cycle must NOT be annotated as deadlock.
		{
			Task: "VRN-40",
			Part: "R1",
			Reasons: []Reason{
				{Code: "pending_result", Paths: []string{"a.go"}, Owner: &Owner{Kind: "pending_result", Task: "VRN-10", Part: "R1"}},
			},
		},
		// Another part of a cycle task without a pending_result edge into the cycle must NOT be annotated.
		{
			Task: "VRN-10",
			Part: "R3",
			Reasons: []Reason{
				{Code: "dependency", Message: "зависимость R2 не принята"},
			},
		},
	}

	AnnotatePendingResultDeadlocks(waiting)

	wantLabel := "VRN-10 ↔ VRN-20 ↔ VRN-30"
	for i := 0; i < 3; i++ {
		w := waiting[i]
		if len(w.Reasons) != 2 || w.Reasons[0].Code != ReasonPendingResultDeadlock {
			t.Fatalf("waiting[%d] (%s %s) missing deadlock reason: %+v", i, w.Task, w.Part, w.Reasons)
		}
		if !strings.Contains(w.Reasons[0].Message, wantLabel) {
			t.Fatalf("waiting[%d] message = %q, want %q", i, w.Reasons[0].Message, wantLabel)
		}
		if !strings.Contains(w.UnblockHint, wantLabel) {
			t.Fatalf("waiting[%d] hint = %q, want %q", i, w.UnblockHint, wantLabel)
		}
	}
	if hasReasonCode(waiting[3].Reasons, ReasonPendingResultDeadlock) {
		t.Fatalf("external waiter VRN-40 must not be marked as deadlock: %+v", waiting[3].Reasons)
	}
	if hasReasonCode(waiting[4].Reasons, ReasonPendingResultDeadlock) {
		t.Fatalf("unrelated dependency part VRN-10 R3 must not be marked as deadlock: %+v", waiting[4].Reasons)
	}
}

func TestPendingResultDeadlockAcyclicNoFalsePositive(t *testing.T) {
	t.Parallel()

	waiting := []Waiting{
		{
			Task: "VRN-1",
			Part: "R2",
			Reasons: []Reason{
				{Code: "pending_result", Paths: []string{"x.go"}, Owner: &Owner{Kind: "pending_result", Task: "VRN-2", Part: "R1"}},
				{Code: "pending_result", Paths: []string{"y.go"}, Owner: &Owner{Kind: "pending_result", Task: "VRN-3", Part: "R1"}},
			},
			UnblockHint: "orig-1",
		},
		{
			Task: "VRN-2",
			Part: "R2",
			Reasons: []Reason{
				{Code: "pending_result", Paths: []string{"z.go"}, Owner: &Owner{Kind: "pending_result", Task: "VRN-4", Part: "R1"}},
			},
			UnblockHint: "orig-2",
		},
		{
			Task: "VRN-3",
			Part: "R2",
			Reasons: []Reason{
				{Code: "pending_result", Paths: []string{"z.go"}, Owner: &Owner{Kind: "pending_result", Task: "VRN-4", Part: "R1"}},
			},
			UnblockHint: "orig-3",
		},
	}

	AnnotatePendingResultDeadlocks(waiting)

	for i, w := range waiting {
		if hasReasonCode(w.Reasons, ReasonPendingResultDeadlock) {
			t.Fatalf("acyclic waiting[%d] (%s) falsely annotated as deadlock: %+v", i, w.Task, w.Reasons)
		}
	}
	if waiting[0].UnblockHint != "orig-1" || waiting[1].UnblockHint != "orig-2" || waiting[2].UnblockHint != "orig-3" {
		t.Fatalf("acyclic hints were unexpectedly modified: %+v", waiting)
	}
}

func TestPendingResultDeadlockSameTaskNoFalsePositive(t *testing.T) {
	t.Parallel()

	waiting := []Waiting{
		{
			Task: "VRN-50",
			Part: "R2",
			Reasons: []Reason{
				{Code: "pending_result", Paths: []string{"same.go"}, Owner: &Owner{Kind: "pending_result", Task: "VRN-50", Part: "R1"}},
			},
			UnblockHint: "same-task-hint",
		},
		{
			Task: "VRN-50",
			Part: "R3",
			Reasons: []Reason{
				{Code: "pending_result", Paths: []string{"same.go"}, Owner: &Owner{Kind: "pending_result", Task: "VRN-50", Part: "R2"}},
			},
			UnblockHint: "same-task-hint-2",
		},
	}

	AnnotatePendingResultDeadlocks(waiting)

	for i, w := range waiting {
		if hasReasonCode(w.Reasons, ReasonPendingResultDeadlock) {
			t.Fatalf("same-task waiting[%d] falsely annotated as deadlock: %+v", i, w.Reasons)
		}
	}
	if waiting[0].UnblockHint != "same-task-hint" || waiting[1].UnblockHint != "same-task-hint-2" {
		t.Fatalf("same-task hints were unexpectedly modified: %+v", waiting)
	}
}
