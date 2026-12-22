package coord

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
