package coord

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"vernier/internal/gitcheck"
	"vernier/internal/gitcheck/gitcmd"

	"vernier/internal/coordinator"
	"vernier/internal/schedule"
)

func TestCoordinatorWorktreeRejectsSymlinkEscape(t *testing.T) {
	repo := t.TempDir()
	root := filepath.Join(repo, ".worktrees")
	inside := filepath.Join(root, "coord-worker")
	if err := os.MkdirAll(inside, 0700); err != nil {
		t.Fatal(err)
	}
	if !isCoordinatorWorktreeTarget(repo, inside, "coord/worker", "base") {
		t.Fatal("valid target rejected")
	}
	link := filepath.Join(root, "coord-outside")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{link, filepath.Join(inside, "coord-nested"), root} {
		if isCoordinatorWorktreeTarget(repo, bad, "coord/worker", "base") {
			t.Errorf("accepted unsafe target %q", bad)
		}
	}
	if isCoordinatorWorktreeTarget(repo, inside, "main", "base") || isCoordinatorWorktreeTarget(repo, inside, "coord/worker", "") {
		t.Fatal("accepted foreign branch or missing base")
	}
}

func TestResolveDispatchBaseRefAndPendingParamsPreferVerifiedSHA(t *testing.T) {
	sha := strings.Repeat("a", 40)
	if got := ResolveDispatchBaseRef(coordinator.Dispatch{
		StackBaseBranch: "feat/r1",
		StackBaseSHA:    sha,
		BaseRef:         "main",
	}, "main"); got != sha {
		t.Fatalf("ResolveDispatchBaseRef = %q, want verified SHA %q", got, sha)
	}
	if got := ResolveDispatchBaseRef(coordinator.Dispatch{
		StackBaseBranch: "feat/r1",
		BaseRef:         "main",
	}, "main"); got != "feat/r1" {
		t.Fatalf("ResolveDispatchBaseRef fallback = %q, want feat/r1", got)
	}

	d := Dispatcher{}
	row := d.buildPendingDispatchParams(
		schedule.Task{Branch: "main"},
		schedule.Part{
			Task:      "VRN-1",
			Part:      "R2",
			Plan:      1,
			Repo:      "repo",
			Paths:     []string{"pkg/a.go"},
			StackBase: &schedule.StackBase{Part: "R1", Branch: "feat/r1", SHA: sha},
		},
		"codex",
		"refresh",
		10,
	)
	if row.BaseRef != sha || row.StackBaseSha != sha || row.StackBaseBranch != "feat/r1" {
		t.Fatalf("buildPendingDispatchParams with commit SHA = %+v, want BaseRef=%s", row, sha)
	}
}

type stackTestHost struct {
	Supervisor
	repo gitcheck.Repository
}

func (s stackTestHost) ResolveDispatchRepo(string) (gitcheck.Repository, error) { return s.repo, nil }
func (s stackTestHost) GitEnv() []string {
	return []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
}
func (s stackTestHost) ShortSuffix() string            { return "abc123" }
func (s stackTestHost) Cleanup(string, string, string) {}

func TestDispatchStackJoinedWorktree(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	runner := gitcmd.Repo{Path: dir}
	git := func(args ...string) string {
		t.Helper()
		cmd := runner.IsolatedCommand(ctx, append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	git("commit", "--allow-empty", "-m", "root")
	parent := func(branch, file string) string {
		t.Helper()
		git("switch", "-c", branch, "main")
		if err := os.WriteFile(filepath.Join(dir, file), []byte(branch), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", file)
		git("commit", "-m", branch)
		return git("rev-parse", "HEAD")
	}
	a, b := parent("left", "one"), parent("right", "two")
	conflict := parent("conflict", "one")
	git("switch", "main")
	repo := gitcheck.Repository{Key: "repo", Path: dir, Branch: "main"}
	host := stackTestHost{repo: repo}
	p := schedule.Part{Task: "VRN-17", Part: "R3", Plan: 2, Repo: "repo", StackBase: &schedule.StackBase{SHA: a, Part: "R1", ExtraParents: []string{b}}}
	params := (Dispatcher{}).buildPendingDispatchParams(schedule.Task{Branch: "main"}, p, "local", "refresh", 42)
	if err := pinPendingStack(ctx, host, p, &params); err != nil {
		t.Fatal(err)
	}
	if params.BaseRef == a || params.BaseRef != params.StackBaseSha || params.StackBaseBranch != "" {
		t.Fatalf("base was not pinned: %+v", params)
	}
	d := coordinator.Dispatch{BaseRef: params.BaseRef, StackBasePart: params.StackBasePart, StackBaseSHA: params.StackBaseSha}
	if err := CheckLaunchStack(ctx, repo, &d, p.StackBase); err != nil {
		t.Fatal(err)
	}
	retry := coordinator.Dispatch{StackBasePart: "R1", StackBaseSHA: a}
	if err := CheckLaunchStack(ctx, repo, &retry, p.StackBase); err != nil || retry.BaseRef != params.BaseRef {
		t.Fatalf("retry=%+v err=%v", retry, err)
	}
	w := Worktrees{Runtime: host}
	root, branch, sha, err := w.Create(ctx, repo, p.Task, p.Part, "local", ResolveDispatchBaseRef(d, "main"))
	if err != nil {
		t.Fatal(err)
	}
	if sha != params.BaseRef || !repo.Contains(ctx, a, sha) || !repo.Contains(ctx, b, sha) {
		t.Fatalf("missing parents in %s", sha)
	}
	for file, want := range map[string]string{"one": "left", "two": "right"} {
		data, err := os.ReadFile(filepath.Join(root, file))
		if err != nil || string(data) != want {
			t.Fatalf("file=%s data=%q err=%v", file, data, err)
		}
	}
	if _, tip, status, err := w.ValidateResume(ctx, repo, root, branch); err != nil || tip != sha || status != "" {
		t.Fatalf("resume: %s %s %v", tip, status, err)
	}
	if git("branch", "--show-current") != "main" {
		t.Fatal("moved original checkout")
	}
	if err := CheckLaunchStack(ctx, repo, &d, &schedule.StackBase{Part: "R1", SHA: a}); err == nil {
		t.Fatal("accepted changed parent set")
	}
	for _, extra := range [][]string{{a}, {conflict}, {"bad"}, {b, b}} {
		if _, err := MaterializeStack(ctx, repo, &schedule.StackBase{SHA: a, ExtraParents: extra}); err == nil {
			t.Fatalf("invalid parents accepted: %v", extra)
		}
	}
}

func TestDispatchPreLaunchResourceExhaustion(t *testing.T) {
	for _, err := range []error{fmt.Errorf("mkdir: %w", syscall.ENOSPC), errors.New("git: No space left on device")} {
		if preLaunchStatus(err) != coordinator.DispatchStopped {
			t.Fatalf("charged retry for %v", err)
		}
	}
	if preLaunchStatus(errors.New("git: unknown revision")) != coordinator.DispatchFailed {
		t.Fatal("ordinary launch error was hidden")
	}
}
