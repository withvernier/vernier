package runtime

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Use only short-lived shell fixtures, never a runner found on the host PATH.
func shellSpec(t *testing.T, id, script string) StartSpec {
	t.Helper()
	return StartSpec{
		ID: id, Preset: "agy", TaskID: "test-task", TaskKey: "VRN-42", Part: "R1", RunID: 99,
		Holder: "desk-agy-r1", Worktree: t.TempDir(), Host: "[::1]:9031", DefaultPort: "8791", Grace: 100 * time.Millisecond,
		Presets: Presets{ResolveOverride: func(string, string) (string, []string, error) {
			return "/bin/sh", []string{"-c", script}, nil
		}},
	}
}

func TestManagerExitAndSnapshots(t *testing.T) {
	t.Setenv("CUSTOM_SECRET", "private")
	mgr := NewManager()
	defer mgr.Shutdown(t.Context())
	for _, tc := range []struct {
		id, script, status, log string
		code                    int
	}{
		{"ok", `echo "$VRN_TASK/$VRN_PART/$VRN_RUN/$VRN_PORT/$CUSTOM_SECRET"`, StatusExited, "VRN-42/R1/99/9031/", 0},
		{"bad", `echo failure >&2; exit 7`, StatusFailed, "failure", 7},
	} {
		done := make(chan bool, 1)
		spec := shellSpec(t, tc.id, tc.script)
		launched, err := mgr.Start(spec, func(ctx context.Context, stopped bool) { done <- stopped })
		if err != nil || launched.PID <= 0 || launched.Worktree != spec.Worktree {
			t.Fatalf("launch %q: %+v, %v", tc.id, launched, err)
		}
		select {
		case stopped := <-done:
			if stopped {
				t.Fatal("normal exit marked stopped")
			}
		case <-time.After(15 * time.Second):
			t.Fatal("no exit callback")
		}
		list := mgr.List(" vrn-42 ", "r1 ")
		if len(list) == 0 || list[0].ID != tc.id {
			t.Fatalf("newest session missing: %+v", list)
		}
		got := list[0]
		if got.Status != tc.status || got.ExitCode == nil || *got.ExitCode != tc.code || got.EndedAt == nil || got.LogTail != tc.log || (got.Error != "") != (tc.code != 0) {
			t.Fatalf("terminal snapshot: %+v", got)
		}
		*got.ExitCode = 111
		*got.EndedAt = time.Time{}
		again := mgr.List("test-task", "")[0]
		if *again.ExitCode != tc.code || again.EndedAt.IsZero() {
			t.Fatal("snapshot aliases live state")
		}
		if _, err := mgr.Start(spec, nil); err == nil {
			t.Fatal("replaced existing session")
		}
	}
	if got := mgr.List("", ""); len(got) != 2 || got[1].ID != "ok" || len(mgr.List("other", "")) != 0 || len(mgr.List("", "R2")) != 0 {
		t.Fatalf("unexpected history: %+v", got)
	}
	if _, err := mgr.Stop(t.Context(), "missing"); !errors.Is(err, ErrRunnerNotFound) {
		t.Fatalf("unknown session: %v", err)
	}
}

func TestManagerStopAndShutdown(t *testing.T) {
	mgr := NewManager()
	defer mgr.Shutdown(t.Context())
	// Ignore SIGTERM in both the group leader and its child to exercise escalation.
	spec := shellSpec(t, "long", `trap '' TERM; /bin/sleep 15 & echo ready; wait`)
	done := make(chan bool, 1)
	if _, err := mgr.Start(spec, func(_ context.Context, stopped bool) { done <- stopped }); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for mgr.List("", "")[0].LogTail != "ready" {
		if time.Now().After(deadline) {
			t.Fatal("process group not ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	closed := make(chan struct{})
	go func() { mgr.Shutdown(ctx); close(closed) }()
	got, err := mgr.Stop(ctx, " long ")
	if err != nil || got.Status != StatusStopped || got.ExitCode == nil || *got.ExitCode != -1 {
		t.Fatalf("stop: %+v, %v", got, err)
	}
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal("shutdown timed out")
	}
	select {
	case stopped := <-done:
		if !stopped {
			t.Fatal("exit handler missed stop")
		}
	default:
		t.Fatal("shutdown did not wait for exit handler")
	}
	if !mgr.Closed() {
		t.Fatal("shutdown still admits launches")
	}
	if _, err := mgr.Start(spec, nil); !errors.Is(err, closedError) {
		t.Fatalf("late start: %v", err)
	}
}

func TestManagerFailedLaunchAndConcurrentShutdown(t *testing.T) {
	mgr := NewManager()
	defer mgr.Shutdown(t.Context())
	spec := shellSpec(t, "pending", "exit 0")
	missing := filepath.Join(spec.Worktree, "missing")
	spec.Presets.ResolveOverride = func(string, string) (string, []string, error) { return missing, nil, nil }
	if _, err := mgr.Start(spec, nil); err == nil || !strings.Contains(err.Error(), missing) {
		t.Fatalf("exec error: %v", err)
	}
	if len(mgr.starting) != 0 {
		t.Fatal("failed launch retained reservation")
	}
	// A shutdown between the early check and admission must prevent exec.
	spec.Presets.ResolveOverride = func(string, string) (string, []string, error) {
		mgr.Shutdown(t.Context())
		return missing, nil, nil
	}
	if _, err := mgr.Start(spec, nil); !errors.Is(err, closedError) {
		t.Fatalf("expected refusal before exec: %v", err)
	}
	if got := mgr.List("", ""); len(got) != 0 {
		t.Fatalf("unexpected sessions: %+v", got)
	}
}
