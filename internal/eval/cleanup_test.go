package eval

import (
	"context"
	"errors"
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
