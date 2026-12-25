package runners

import (
	"context"
	"errors"
	"log"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/core/action"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	deskruntime "vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

func TestShutdownBeforeLaunchClosesOnlyOwnedManager(t *testing.T) {
	var first, second Manager
	first.Shutdown(t.Context())
	if !first.processManager().Closed() {
		t.Fatal("shutdown before first launch left the manager open")
	}
	if second.processManager().Closed() {
		t.Fatal("another application manager was closed")
	}
	second.Shutdown(t.Context())
}

func TestConcurrentFirstUseAndShutdown(t *testing.T) {
	var m Manager
	var wg sync.WaitGroup
	ctx := t.Context()
	for i := range 8 {
		wg.Go(func() {
			if i%2 == 0 {
				m.Shutdown(ctx)
				return
			}
			m.processManager().List("", "")
		})
	}
	wg.Wait()
	if !m.processManager().Closed() {
		t.Fatal("a late first use reopened a stopped manager")
	}
}

func TestParseRunnerTaskKeySupportsCustomPrefix(t *testing.T) {
	for _, tc := range []struct {
		key     string
		wantNum int
		wantOK  bool
	}{
		{"VRN-42", 42, true},
		{"PROJ-7", 7, true},
		{"AB12-999", 999, true},
		{"VRN-0", 0, false},
		{"NOHYPHEN", 0, false},
		{"VRN-abc", 0, false},
	} {
		num, ok := parseRunnerTaskKey(tc.key)
		if ok != tc.wantOK || num != tc.wantNum {
			t.Errorf("parseRunnerTaskKey(%q) = (%d, %v), want (%d, %v)", tc.key, num, ok, tc.wantNum, tc.wantOK)
		}
	}
}

func TestCreateRunnerWorktreeSupportsStackBaseAndFallback(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		cmd.Env = deskruntime.RunnerGitEnv()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	git("-c", "user.name=T", "-c", "user.email=t@example.invalid", "commit", "--allow-empty", "-m", "main base")
	mainHead := git("rev-parse", "HEAD")
	git("checkout", "-b", "feat/r1")
	git("-c", "user.name=T", "-c", "user.email=t@example.invalid", "commit", "--allow-empty", "-m", "r1 accepted")
	r1SHA := git("rev-parse", "HEAD")
	git("checkout", "main")

	repo := gitcheck.Repository{Key: "repo", Path: root, Branch: "main"}
	wt1, br1, sha1, err := deskruntime.CreateRunnerWorktree(t.Context(), repo, "PROJ-7", "R2", "codex", r1SHA)
	if err != nil {
		t.Fatalf("stacked CreateRunnerWorktree: %v", err)
	}
	t.Cleanup(func() { deskruntime.CleanupRunnerWorktree(root, wt1, br1) })
	if sha1 != r1SHA {
		t.Fatalf("stacked baseSHA = %q, want %q", sha1, r1SHA)
	}

	wt2, br2, sha2, err := deskruntime.CreateRunnerWorktree(t.Context(), repo, "PROJ-7", "R3", "codex", "")
	if err != nil {
		t.Fatalf("fallback CreateRunnerWorktree: %v", err)
	}
	t.Cleanup(func() { deskruntime.CleanupRunnerWorktree(root, wt2, br2) })
	if sha2 != mainHead {
		t.Fatalf("fallback baseSHA = %q, want %q", sha2, mainHead)
	}
}

func TestAppendPendingPeerTasksExcludesSelfAndGroupsPeers(t *testing.T) {
	n2 := int32(2)
	tasks := appendPendingPeerTasks(
		[]schedule.Task{{ID: "self", Number: 1}},
		"self",
		"repo",
		"main",
		[]dbgen.CandidateListPendingPartsRow{
			{TaskID: "self", Part: "R1", State: "accepted", Sha: "aaaa"},
			{TaskID: "peer", Number: &n2, Part: "R1", State: "review", Sha: "bbbb"},
			{TaskID: "peer", Number: &n2, Part: "R2", State: "accepted", Sha: "cccc"},
		},
	)
	if len(tasks) != 2 || tasks[1].ID != "peer" || len(tasks[1].Parts) != 2 {
		t.Fatalf("unexpected peer tasks: %+v", tasks)
	}
}

type runnerLogSink struct {
	mu      sync.Mutex
	entries []string
}

func (s *runnerLogSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	for line := range strings.SplitSeq(strings.TrimSuffix(string(p), "\n"), "\n") {
		if line != "" {
			s.entries = append(s.entries, line)
		}
	}
	s.mu.Unlock()
	return len(p), nil
}

func (s *runnerLogSink) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]string(nil), s.entries...)
	s.entries = nil
	return out
}

func captureRunnerStdLog(t *testing.T) *runnerLogSink {
	t.Helper()
	sink := &runnerLogSink{}
	origOut := log.Writer()
	origFlags := log.Flags()
	log.SetOutput(sink)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(origOut)
		log.SetFlags(origFlags)
	})
	return sink
}

func TestStopRunnerWorkRunWithContextLogsFailures(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, pool := suite.Database(t, desktest.Project)
	sink := captureRunnerStdLog(t)

	t.Run("success and already closed do not log", func(t *testing.T) {
		svc := &Service{
			DB:     pool,
			Change: func(context.Context, action.Command) (int64, error) { return 1, nil },
		}
		svc.stopRunnerWorkRunWithContext(t.Context(), nil, "task-ok", 10, "agent")
		if got := sink.take(); len(got) != 0 {
			t.Fatalf("unexpected logs on success: %v", got)
		}

		svc.Change = func(context.Context, action.Command) (int64, error) { return 0, pgx.ErrNoRows }
		svc.stopRunnerWorkRunWithContext(t.Context(), nil, "task-closed", 11, "agent")
		if got := sink.take(); len(got) != 0 {
			t.Fatalf("unexpected logs on pgx.ErrNoRows: %v", got)
		}
	})

	t.Run("non-stale change error is logged", func(t *testing.T) {
		svc := &Service{
			DB:     pool,
			Change: func(context.Context, action.Command) (int64, error) { return 0, errors.New("holder mismatch") },
		}
		svc.stopRunnerWorkRunWithContext(t.Context(), nil, "task-err", 12, "agent")
		got := sink.take()
		if len(got) != 1 || !strings.Contains(got[0], "runners.stop_work_run(task=task-err run=12") || !strings.Contains(got[0], "holder mismatch") {
			t.Fatalf("unexpected error logs: %v", got)
		}
	})

	t.Run("stale retries exhausted is logged", func(t *testing.T) {
		attempts := 0
		svc := &Service{
			DB: pool,
			Change: func(context.Context, action.Command) (int64, error) {
				attempts++
				return 0, deskkit.Stale
			},
		}
		svc.stopRunnerWorkRunWithContext(t.Context(), nil, "task-stale", 13, "agent")
		if attempts != 5 {
			t.Fatalf("attempts = %d, want 5", attempts)
		}
		got := sink.take()
		if len(got) != 1 || !strings.Contains(got[0], "runners.stop_work_run.retries_exhausted(task=task-stale run=13 attempts=5)") {
			t.Fatalf("unexpected retry exhaustion logs: %v", got)
		}
	})

	t.Run("canceled parent context is logged", func(t *testing.T) {
		canceledCtx, cancel := context.WithCancel(t.Context())
		cancel()
		called := false
		svc := &Service{
			DB: pool,
			Change: func(context.Context, action.Command) (int64, error) {
				called = true
				return 0, nil
			},
		}
		svc.stopRunnerWorkRunWithContext(canceledCtx, nil, "task-cancel", 14, "agent")
		if called {
			t.Fatal("Change should not be called when context is already canceled")
		}
		got := sink.take()
		if len(got) != 1 || !strings.Contains(got[0], "runners.stop_work_run(task=task-cancel run=14") || !strings.Contains(got[0], context.Canceled.Error()) {
			t.Fatalf("unexpected canceled context logs: %v", got)
		}
	})

	t.Run("get desk rev failure is logged", func(t *testing.T) {
		_, closedPool := suite.Database(t, desktest.Project)
		closedPool.Close()
		svc := &Service{
			DB:     closedPool,
			Change: func(context.Context, action.Command) (int64, error) { return 0, nil },
		}
		svc.stopRunnerWorkRunWithContext(t.Context(), nil, "task-rev", 15, "agent")
		got := sink.take()
		if len(got) != 1 || !strings.Contains(got[0], "runners.stop_work_run.get_desk_rev(task=task-rev run=15") {
			t.Fatalf("unexpected get_desk_rev error logs: %v", got)
		}
	})
}
