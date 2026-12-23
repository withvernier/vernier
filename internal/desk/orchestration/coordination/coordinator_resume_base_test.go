package coordination

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

func TestAutoResumeBasePreservesObsoleteCheckout(t *testing.T) {
	dir := t.TempDir()
	runEpisodeGit(t, dir, "init", "-b", "main")
	runEpisodeGit(t, dir, "commit", "--allow-empty", "-m", "base")
	checkout := filepath.Join(dir, ".worktrees", "coord-resume")
	runEpisodeGit(t, dir, "worktree", "add", "-b", "coord/resume", checkout, "main")
	repo := gitcheck.Repository{Key: "example", Path: dir, Branch: "main"}
	prev := dbgen.CoordinatorDispatch{Branch: "coord/resume", WorktreePath: checkout}
	part := schedule.Part{Repo: repo.Key, Branch: repo.Branch}
	writeEpisodeFile(t, checkout, "local.txt", "work in progress")
	if !canReuseCheckout(t.Context(), repo, prev, part, nil) {
		t.Fatal("valid dirty worktree refused")
	}
	before := runEpisodeGit(t, checkout, "rev-parse", "HEAD")
	runEpisodeGit(t, dir, "commit", "--allow-empty", "-m", "main advanced")
	if canReuseCheckout(t.Context(), repo, prev, part, nil) {
		t.Fatal("stale main base was admitted")
	}
	if runEpisodeGit(t, checkout, "rev-parse", "HEAD") != before {
		t.Fatal("resume check moved the saved branch")
	}
	if b, err := os.ReadFile(filepath.Join(checkout, "local.txt")); err != nil || string(b) != "work in progress" {
		t.Fatal("lost uncommitted changes", err)
	}
	runEpisodeGit(t, checkout, "add", "local.txt")
	runEpisodeGit(t, checkout, "commit", "-m", "not yet submitted")
	if canReuseCheckout(t.Context(), repo, prev, part, nil) {
		t.Fatal("unreviewed commit admitted")
	}
	head := runEpisodeGit(t, checkout, "rev-parse", "HEAD")
	part.StackBase = &schedule.StackBase{Part: "R1", SHA: head}
	prev.StackBasePart, prev.StackBaseSha = "R1", head
	rows := []dbgen.CandidateListPendingPartsRow{{State: "accepted", Sha: head}}
	if !canReuseCheckout(t.Context(), repo, prev, part, rows) {
		t.Fatal("accepted compatible stack refused")
	}
	if canReuseCheckout(t.Context(), repo, prev, part, append(rows, dbgen.CandidateListPendingPartsRow{State: "review", Sha: head})) {
		t.Fatal("review must override acceptance")
	}
	prev.StackBaseSha = before
	if canReuseCheckout(t.Context(), repo, prev, part, rows) {
		t.Fatal("changed stack pin admitted")
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if canReuseCheckout(canceled, repo, prev, part, rows) {
		t.Fatal("canceled preflight admitted")
	}
}
