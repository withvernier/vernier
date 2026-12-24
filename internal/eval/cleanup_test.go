package eval

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
