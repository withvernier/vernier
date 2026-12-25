package eval

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestDetachedWorktreeCleanupIsTargeted(t *testing.T) {
	for _, mode := range []string{"success", "failed-add", "canceled-add"} {
		t.Run(mode, func(t *testing.T) {
			repo := newGoFixtureRepo(t)
			sha, _ := repo.commitAll("initial")
			// A missing user checkout is still registered. A global prune would
			// silently discard it on behalf of the evaluator.
			other := t.TempDir()
			repo.git("worktree", "add", "--detach", other, sha)
			if err := os.RemoveAll(other); err != nil {
				t.Fatal(err)
			}
			before := repo.git("worktree", "list", "--porcelain")
			if !strings.Contains(before, "prunable") {
				t.Fatalf("expected a prunable registration: %s", before)
			}

			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			var marker string
			if mode != "success" {
				marker = interruptWorktreeAdd(t, ctx, cancel, mode)
			}
			_, cleanup, err := createDetachedWorktree(ctx, repo.dir, sha, "ctx-eval-base-*")
			cleanup()
			switch mode {
			case "success":
				if err != nil {
					t.Fatal(err)
				}
			case "failed-add":
				if err == nil || !strings.Contains(err.Error(), "simulated add failure") {
					t.Fatalf("lost add failure: %v", err)
				}
			case "canceled-add":
				if _, statErr := os.Stat(marker); statErr != nil {
					t.Fatalf("worktree add never registered: %v (add: %v)", statErr, err)
				}
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("expected cancellation after registration, got %v", err)
				}
			}
			if after := repo.git("worktree", "list", "--porcelain"); after != before {
				t.Fatalf("worktree registrations changed:\nbefore:\n%s\nafter:\n%s", before, after)
			}
			if paths, err := filepath.Glob(filepath.Join(tmp, "ctx-eval-base-*")); err != nil || len(paths) != 0 {
				t.Fatalf("temporary worktree left behind: %v, %v", paths, err)
			}
		})
	}
}

// Reproduce interruption after Git writes its registration and before a usable
// checkout exists. Cancel only once the real Git process has finished.
func interruptWorktreeAdd(t *testing.T, ctx context.Context, cancel context.CancelFunc, mode string) string {
	t.Helper()
	bin := t.TempDir()
	marker := filepath.Join(bin, "registered")
	script := `#!/bin/sh
set -eu
PATH=${PATH#*:}
case " $* " in
  *" worktree add --detach "*)
    git "$@" --lock --reason initializing
    while [ "$1" != "--detach" ]; do shift; done
    mv "$2/.git" "$2/incomplete"
`
	if mode == "failed-add" {
		script += "    echo 'simulated add failure' >&2; exit 1\n"
	} else {
		script += `    : > "${0%/*}/registered"
    exec sleep 30
`
		go cancelWhenReady(ctx, cancel, marker)
	}
	script += "    ;;\nesac\nexec git \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return marker
}

func cancelWhenReady(ctx context.Context, cancel context.CancelFunc, marker string) {
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := os.Stat(marker); err == nil {
				cancel()
				return
			}
		}
	}
}

func TestEvaluateGoTmpDirLifecycleAndCleanup(t *testing.T) {
	repo := newGoFixtureRepo(t)
	repo.write("main.go", "package main\nfunc main() {}\n")
	repo.commitAll("initial")

	for _, mode := range []string{"completion", "timeout", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			tmp := t.TempDir()
			resolvedTmp, err := filepath.EvalSymlinks(tmp)
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("VRN_TMPDIR", "")
			t.Setenv("TMPDIR", tmp)
			t.Setenv("GOTMPDIR", filepath.Join(t.TempDir(), "inherited-gotmp"))

			marker := filepath.Join(t.TempDir(), "gotmpdir.txt")
			pool := newSlotPool(filepath.Join(t.TempDir(), "eval-slots"))
			script := fmt.Sprintf(`set -eu
test -n "$GOTMPDIR"
test -d "$GOTMPDIR"
case "$GOTMPDIR" in "$(pwd)"|"$(pwd)"/*) echo "GOTMPDIR inside worktree" >&2; exit 1;; esac
case " $GOFLAGS " in *" -trimpath "*) ;; *) echo "missing -trimpath in GOFLAGS=$GOFLAGS" >&2; exit 1;; esac
test -n "$GOCACHE"
test -n "$GOMODCACHE"
mkdir -p "$GOTMPDIR/go-build-sample" "$GOTMPDIR/vrn-owner-sample"
: > "$GOTMPDIR/vrn-owner-sample/desk.test"
printf '%%s' "$GOTMPDIR" > %q
`, marker)
			timeout := 30 * time.Second
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			switch mode {
			case "timeout":
				script += "exec sleep 30\n"
				timeout = 250 * time.Millisecond
			case "canceled":
				script += "exec sleep 30\n"
				go cancelWhenReady(ctx, cancel, marker)
			}

			report, evalErr := evaluateWithPool(ctx, Request{
				RepoDir:  repo.dir,
				Ref:      "HEAD",
				Commands: []string{script},
				Timeout:  timeout,
			}, pool)
			switch mode {
			case "completion":
				if evalErr != nil || !report.Passed || report.DirtyAfterEval {
					t.Fatalf("unexpected completion result: err=%v report=%+v", evalErr, report)
				}
			case "timeout":
				if evalErr != nil {
					t.Fatalf("timeout should return failed report, got err=%v", evalErr)
				}
				if report.Passed || len(report.Checks) != 1 || report.Checks[0].FailureKind != FailureTimeout {
					t.Fatalf("expected timeout check failure, got %+v", report)
				}
			case "canceled":
				if evalErr == nil && report.Passed {
					t.Fatalf("expected canceled run not to pass, got %+v", report)
				}
			}

			raw, readErr := os.ReadFile(marker)
			if readErr != nil {
				t.Fatalf("command did not record GOTMPDIR: %v", readErr)
			}
			goTmpDir := strings.TrimSpace(string(raw))
			if !strings.HasPrefix(goTmpDir, resolvedTmp+string(filepath.Separator)) {
				t.Fatalf("GOTMPDIR %q not under temp root %q", goTmpDir, resolvedTmp)
			}
			if _, statErr := os.Stat(goTmpDir); !os.IsNotExist(statErr) {
				t.Fatalf("GOTMPDIR %q leaked after %s: stat err=%v", goTmpDir, mode, statErr)
			}
			if paths, globErr := filepath.Glob(filepath.Join(tmp, evalGoTmpDirPrefix+"*")); globErr != nil || len(paths) != 0 {
				t.Fatalf("leftover eval GOTMPDIR entries after %s: %v, %v", mode, paths, globErr)
			}
			if paths, globErr := filepath.Glob(filepath.Join(tmp, "vrn-owner-*")); globErr != nil || len(paths) != 0 {
				t.Fatalf("leftover vrn-owner-* entries after %s: %v, %v", mode, paths, globErr)
			}
		})
	}
}

func TestEvaluateGoTmpDirRegressionCleanup(t *testing.T) {
	for _, mode := range []string{"completion", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			tmp := t.TempDir()
			resolvedTmp, err := filepath.EvalSymlinks(tmp)
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("VRN_TMPDIR", "")
			t.Setenv("TMPDIR", tmp)
			marker := filepath.Join(t.TempDir(), "reg-gotmpdir.txt")

			repo := newGoFixtureRepo(t)
			repo.write("pkg/val.go", "package pkg\nfunc Val() int { return 1 }\n")
			baseSHA, _ := repo.commitAll("base")

			sleepLine := ""
			timeout := 30 * time.Second
			if mode == "timeout" {
				sleepLine = "\ttime.Sleep(10 * time.Second)\n"
				timeout = 500 * time.Millisecond
			}
			repo.write("pkg/val.go", "package pkg\nfunc Val() int { return 2 }\n")
			repo.write("pkg/val_test.go", fmt.Sprintf(`package pkg

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestVal(t *testing.T) {
	_ = time.Second
	goTmp := os.Getenv("GOTMPDIR")
	if goTmp == "" {
		t.Fatal("GOTMPDIR is empty")
	}
	ownerDir := filepath.Join(goTmp, "vrn-owner-reg")
	if err := os.MkdirAll(ownerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ownerDir, "desk.test"), []byte("bin"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(%q, []byte(goTmp), 0o600); err != nil {
		t.Fatal(err)
	}
%s	if Val() != 2 {
		t.Fatalf("got %%d, want 2", Val())
	}
}
`, marker, sleepLine))
			headSHA, _ := repo.commitAll("head")

			report, evalErr := EvaluateRegression(t.Context(), RegressionRequest{
				RepoDir: repo.dir,
				BaseRef: baseSHA,
				HeadRef: headSHA,
				Package: "./pkg",
				Test:    "TestVal",
				Timeout: timeout,
			})
			if mode == "completion" {
				if evalErr != nil || !report.Passed || report.Verdict != VerdictConfirmed {
					t.Fatalf("expected confirmed regression, err=%v report=%+v", evalErr, report)
				}
				raw, readErr := os.ReadFile(marker)
				if readErr != nil {
					t.Fatalf("regression test did not record GOTMPDIR: %v", readErr)
				}
				goTmpDir := strings.TrimSpace(string(raw))
				if !strings.HasPrefix(goTmpDir, resolvedTmp+string(filepath.Separator)) {
					t.Fatalf("GOTMPDIR %q not under temp root %q", goTmpDir, resolvedTmp)
				}
				if _, statErr := os.Stat(goTmpDir); !os.IsNotExist(statErr) {
					t.Fatalf("regression GOTMPDIR %q leaked: stat err=%v", goTmpDir, statErr)
				}
			} else if evalErr == nil && report.Passed {
				t.Fatalf("expected timeout regression not to pass, got %+v", report)
			}

			if paths, globErr := filepath.Glob(filepath.Join(tmp, evalGoTmpDirPrefix+"*")); globErr != nil || len(paths) != 0 {
				t.Fatalf("leftover regression GOTMPDIR entries after %s: %v, %v", mode, paths, globErr)
			}
			if paths, globErr := filepath.Glob(filepath.Join(tmp, "vrn-owner-*")); globErr != nil || len(paths) != 0 {
				t.Fatalf("leftover regression vrn-owner-* entries after %s: %v, %v", mode, paths, globErr)
			}
		})
	}
}

func TestCleanupProcessGroupGracefulSignals(t *testing.T) {
	if defaultProcessKillGrace < 3*time.Second || defaultProcessKillGrace > 5*time.Second {
		t.Fatalf("defaultProcessKillGrace = %v, want within [3s, 5s]", defaultProcessKillGrace)
	}
	cases := []struct {
		name        string
		aliveUntil  time.Duration
		esrchOnInit bool
		wantErr     error
		wantSigs    []syscall.Signal
		wantElapsed time.Duration
	}{
		{"already_exited", 0, true, os.ErrProcessDone, []syscall.Signal{syscall.SIGINT}, 0},
		{"exits_on_sigint", 60 * time.Millisecond, false, nil, []syscall.Signal{syscall.SIGINT}, 60 * time.Millisecond},
		{"exits_on_sigterm", time.Second + 100*time.Millisecond, false, nil, []syscall.Signal{syscall.SIGINT, syscall.SIGTERM}, time.Second + 100*time.Millisecond},
		{"escalates_to_sigkill", 10 * time.Second, false, nil, []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGKILL}, 4 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Unix(1_700_000_000, 0)
			now := start
			var sigs []syscall.Signal
			k := processGroupKiller{
				grace:        4 * time.Second,
				pollInterval: 20 * time.Millisecond,
				now:          func() time.Time { return now },
				sleep:        func(d time.Duration) { now = now.Add(d) },
				kill: func(_ int, sig syscall.Signal) error {
					if sig != 0 {
						sigs = append(sigs, sig)
						if tc.esrchOnInit {
							return syscall.ESRCH
						}
						return nil
					}
					if now.Sub(start) >= tc.aliveUntil {
						return syscall.ESRCH
					}
					return nil
				},
			}
			err := k.terminate(4242)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("terminate() = %v, want %v", err, tc.wantErr)
			}
			if !slices.Equal(sigs, tc.wantSigs) {
				t.Fatalf("signals = %v, want %v", sigs, tc.wantSigs)
			}
			if got := now.Sub(start); got != tc.wantElapsed {
				t.Fatalf("elapsed = %v, want %v", got, tc.wantElapsed)
			}
		})
	}
}

func TestCleanupProcessGroupGracefulShutdown(t *testing.T) {
	repo := newGoFixtureRepo(t)
	repo.write("main.go", "package main\nfunc main() {}\n")
	repo.commitAll("initial")

	cases := []struct {
		name   string
		script func(cleaned string) string
		want   string
	}{
		{
			name: "sigint_graceful_cleanup",
			script: func(cleaned string) string {
				return fmt.Sprintf("trap 'printf int > %q; exit 0' INT\nwhile :; do sleep 1; done\n", cleaned)
			},
			want: "int",
		},
		{
			name: "sigterm_graceful_cleanup_when_sigint_ignored",
			script: func(cleaned string) string {
				return fmt.Sprintf("trap '' INT\ntrap 'printf term > %q; exit 0' TERM\nwhile :; do sleep 1; done\n", cleaned)
			},
			want: "term",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cleaned := filepath.Join(t.TempDir(), "cleaned")
			pool := newSlotPool(filepath.Join(t.TempDir(), "eval-slots"))
			report, err := evaluateWithPool(t.Context(), Request{
				RepoDir:  repo.dir,
				Ref:      "HEAD",
				Commands: []string{tc.script(cleaned)},
				Timeout:  250 * time.Millisecond,
			}, pool)
			if err != nil {
				t.Fatalf("evaluateWithPool unexpected error: %v", err)
			}
			if report.Passed || len(report.Checks) != 1 || report.Checks[0].FailureKind != FailureTimeout {
				t.Fatalf("expected timeout failure despite exit 0 trap, got %+v", report)
			}
			raw, readErr := os.ReadFile(cleaned)
			if readErr != nil || string(raw) != tc.want {
				t.Fatalf("expected %q cleanup marker, got %q (err=%v)", tc.want, string(raw), readErr)
			}
		})
	}
}

func TestCleanupProcessGroupSIGKILLEscalation(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")
	ready := filepath.Join(dir, "ready")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	script := fmt.Sprintf(`trap '' INT TERM
sh -c 'trap "" INT TERM; echo $$ > %q; : > %q; while :; do sleep 1; done' &
wait
`, pidFile, ready)
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	grace := 400 * time.Millisecond
	configureProcessGroupCancelWithGrace(ctx, cmd, grace)

	cancelAt := make(chan time.Time, 1)
	go func() {
		cancelWhenReady(ctx, func() {
			cancelAt <- time.Now()
			cancel()
		}, ready)
	}()

	if err := cmd.Run(); err == nil {
		t.Fatal("expected canceled stubborn process group to fail")
	}
	var started time.Time
	select {
	case started = <-cancelAt:
	default:
		t.Fatal("ready marker was never created before command exited")
	}
	if waited := time.Since(started); waited < grace-50*time.Millisecond {
		t.Fatalf("process group killed before grace window: waited %v, grace %v", waited, grace)
	}

	raw, readErr := os.ReadFile(pidFile)
	if readErr != nil {
		t.Fatalf("read grandchild pid: %v", readErr)
	}
	pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw)))
	if convErr != nil || pid <= 0 {
		t.Fatalf("invalid grandchild pid %q: %v", string(raw), convErr)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("stubborn grandchild PID %d survived SIGKILL escalation", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestRegressionGracefulSignalCleanup(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("VRN_TMPDIR", "")
	t.Setenv("TMPDIR", tmp)
	markerDir := t.TempDir()
	ready := filepath.Join(markerDir, "ready")
	cleaned := filepath.Join(markerDir, "cleaned")

	repo := newGoFixtureRepo(t)
	repo.write("pkg/val.go", "package pkg\nfunc Val() int { return 1 }\n")
	baseSHA, _ := repo.commitAll("base")

	repo.write("pkg/val.go", "package pkg\nfunc Val() int { return 2 }\n")
	repo.write("pkg/val_test.go", fmt.Sprintf(`package pkg

import (
	"os"
	"os/signal"
	"syscall"
	"testing"
	"time"
)

func TestVal(t *testing.T) {
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	if err := os.WriteFile(%q, []byte("ready"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case sig := <-sigCh:
		_ = os.WriteFile(%q, []byte(sig.String()), 0o600)
		os.Exit(130)
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for signal")
	}
}
`, ready, cleaned))
	headSHA, _ := repo.commitAll("head")

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	go cancelWhenReady(ctx, cancel, ready)

	_, evalErr := EvaluateRegression(ctx, RegressionRequest{
		RepoDir: repo.dir,
		BaseRef: baseSHA,
		HeadRef: headSHA,
		Package: "./pkg",
		Test:    "TestVal",
		Timeout: 30 * time.Second,
	})
	if !errors.Is(evalErr, context.Canceled) {
		t.Fatalf("expected context.Canceled from EvaluateRegression, got %v", evalErr)
	}
	raw, readErr := os.ReadFile(cleaned)
	if readErr != nil || strings.TrimSpace(string(raw)) == "" {
		t.Fatalf("expected graceful signal cleanup marker from regression test, got %q (err=%v)", string(raw), readErr)
	}
	if paths, globErr := filepath.Glob(filepath.Join(tmp, evalGoTmpDirPrefix+"*")); globErr != nil || len(paths) != 0 {
		t.Fatalf("leftover regression GOTMPDIR entries: %v, %v", paths, globErr)
	}
}
