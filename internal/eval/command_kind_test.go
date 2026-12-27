package eval

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCommandsSkipWebNodeModules(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		cmds []string
		want bool
	}{
		{
			name: "git_diff_check",
			cmds: []string{"git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check HEAD HEAD --"},
			want: true,
		},
		{
			name: "go_test_and_vet",
			cmds: []string{"go vet ./...", "CGO_ENABLED=0 go test -race ./internal/eval/..."},
			want: true,
		},
		{
			name: "go_with_C_dir",
			cmds: []string{"go -C plugins/github test -race ./..."},
			want: true,
		},
		{
			name: "golangci_lint_and_vrn",
			cmds: []string{"golangci-lint run ./internal/eval/...", "vrn agent spec validate && vrn agent arch check -reflexion -strict"},
			want: true,
		},
		{
			name: "empty_commands_fail_closed",
			cmds: nil,
			want: false,
		},
		{
			name: "bun_test_needs_web",
			cmds: []string{"bun test"},
			want: false,
		},
		{
			name: "mixed_go_and_bun_fail_closed",
			cmds: []string{"go test ./...", "bun run typecheck"},
			want: false,
		},
		{
			name: "go_run_fail_closed",
			cmds: []string{"go run scripts/gen_openapi.go"},
			want: false,
		},
		{
			name: "go_test_exec_fail_closed",
			cmds: []string{"go test -exec sh ./..."},
			want: false,
		},
		{
			name: "go_test_toolexec_fail_closed",
			cmds: []string{"go test -toolexec=wrapper ./..."},
			want: false,
		},
		{
			name: "shell_test_command_fail_closed",
			cmds: []string{"test -d web/node_modules"},
			want: false,
		},
		{
			name: "subshell_and_command_subst_fail_closed",
			cmds: []string{"go test $(echo ./...)"},
			want: false,
		},
		{
			name: "redirection_fail_closed",
			cmds: []string{"go vet ./... > out.txt"},
			want: false,
		},
		{
			name: "make_fail_closed",
			cmds: []string{"make test-go"},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := commandsSkipWebNodeModules(tc.cmds); got != tc.want {
				t.Fatalf("commandsSkipWebNodeModules(%q) = %v, want %v", tc.cmds, got, tc.want)
			}
		})
	}
}

func TestEvaluateSkipsWebNodeModulesForGoAndGitCommands(t *testing.T) {
	f := newGoFixtureRepo(t)
	f.write("web/bun.lock", "lock-v1\n")
	f.commitAll("add web lockfile")
	f.write("web/node_modules/pkg/marker", "original")
	pool := newSlotPool(t.TempDir())

	// Default mode (isolated copy when web/bun.lock exists): pure git diff --check
	// skips web/node_modules cloning in both prepareSlotNodeModules and bootstrapPlan.prepare.
	gitReport, err := evaluateWithPool(t.Context(), Request{
		RepoDir:  f.dir,
		Ref:      "HEAD",
		Commands: []string{"git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check HEAD HEAD --"},
		Timeout:  30 * time.Second,
	}, pool)
	if err != nil {
		t.Fatalf("Evaluate(git diff --check) error: %v", err)
	}
	if !gitReport.Passed || gitReport.DirtyAfterEval {
		t.Fatalf("expected clean pass for git diff --check, got %+v", gitReport)
	}
	slots, err := filepath.Glob(filepath.Join(pool.baseDir, "*", "slot-*"))
	if err != nil || len(slots) == 0 {
		t.Fatalf("expected at least one slot dir, got %v err=%v", slots, err)
	}
	if _, statErr := os.Lstat(filepath.Join(slots[0], "web", "node_modules")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected no web/node_modules in slot after non-JS command, statErr=%v", statErr)
	}

	// Unrecognized shell command fails closed and still receives isolated web/node_modules.
	webReport, err := evaluateWithPool(t.Context(), Request{
		RepoDir:  f.dir,
		Ref:      "HEAD",
		Commands: []string{`test ! -L web/node_modules && test -d web/node_modules && test "$(cat web/node_modules/pkg/marker)" = original`},
		Timeout:  30 * time.Second,
	}, pool)
	if err != nil {
		t.Fatalf("Evaluate(shell web check) error: %v", err)
	}
	if !webReport.Passed || webReport.DirtyAfterEval {
		t.Fatalf("expected shell check to receive isolated web/node_modules, got %+v", webReport)
	}

	// Remote/no-symlink mode: even when bun fails, non-JS commands bypass prepareSlotNodeModules.
	t.Setenv("VRN_NO_SHARED_NODE_MODULES_SYMLINK", "1")
	fakeSlotBun(t, "exit 42")
	remoteGitReport, err := evaluateWithPool(t.Context(), Request{
		RepoDir:  f.dir,
		Ref:      "HEAD",
		Commands: []string{"git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check HEAD HEAD --"},
		Timeout:  30 * time.Second,
	}, pool)
	if err != nil {
		t.Fatalf("Evaluate(remote git diff --check) error: %v", err)
	}
	if !remoteGitReport.Passed || remoteGitReport.DirtyAfterEval {
		t.Fatalf("expected clean pass bypassing prepareSlotNodeModules, got %+v", remoteGitReport)
	}
}

func TestEvaluateFailFastStopsOnFirstFailure(t *testing.T) {
	repoDir, _, _ := initEvalTestRepo(t)
	pool := newSlotPool(t.TempDir())

	fastReport, err := evaluateWithPool(t.Context(), Request{
		RepoDir:  repoDir,
		Ref:      "HEAD",
		Commands: []string{"false", "echo should-not-run"},
		FailFast: true,
		Timeout:  30 * time.Second,
	}, pool)
	if err != nil {
		t.Fatalf("Evaluate(FailFast=true) error: %v", err)
	}
	if fastReport.Passed || len(fastReport.Checks) != 1 || fastReport.Checks[0].Passed {
		t.Fatalf("expected FailFast=true to stop after 1 failed check, got %+v", fastReport)
	}

	fullReport, err := evaluateWithPool(t.Context(), Request{
		RepoDir:  repoDir,
		Ref:      "HEAD",
		Commands: []string{"false", "echo second-ran"},
		FailFast: false,
		Timeout:  30 * time.Second,
	}, pool)
	if err != nil {
		t.Fatalf("Evaluate(FailFast=false) error: %v", err)
	}
	if fullReport.Passed || len(fullReport.Checks) != 2 || !fullReport.Checks[1].Passed {
		t.Fatalf("expected FailFast=false to run both checks, got %+v", fullReport)
	}
}
