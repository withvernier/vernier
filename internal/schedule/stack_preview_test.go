package schedule

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"vernier/internal/gitcheck"
)

func TestStackPreviewReusesOnlyVerifiedInputs(t *testing.T) {
	ctx := t.Context()
	dir := initTestRepo(t)
	main := gitRun(t, dir, "rev-parse", "main")
	gitRun(t, dir, "checkout", "-b", "left", main)
	left := commitTestFile(t, dir, "left.txt", "left\n")
	gitRun(t, dir, "checkout", "-b", "right", main)
	right := commitTestFile(t, dir, "right.txt", "right\n")
	gitRun(t, dir, "checkout", "main")
	conflict := commitTestFile(t, dir, "left.txt", "conflict\n")
	repo := gitcheck.Repository{Key: "repo", Path: dir, Branch: "main"}
	sb := &StackBase{SHA: right, ExtraParents: []string{left}}
	probes := newStackProbes()
	t.Cleanup(probes.close)
	group := pendingGroup{accepted: map[string]bool{left: true, right: true}, probes: probes}
	if !group.verifyLineage(ctx, repo, main, left) || !probes.diamondStackClean(ctx, repo, main, sb) {
		t.Fatal("valid stack rejected")
	}
	preview := probes.previews[previewKey{right, left}]
	if preview == nil {
		t.Fatal("preview not retained for other children")
	}
	if _, err := probes.checkStackPathDrift(ctx, repo, sb, []string{"left.txt"}, gitcheck.NewPlanDriftCache()); err != nil {
		t.Fatal(err)
	}
	if !probes.diamondStackClean(ctx, repo, main, sb) || probes.previews[previewKey{right, left}] != preview {
		t.Fatal("repeated assessment rebuilt the preview")
	}
	if probes.diamondStackClean(ctx, repo, conflict, sb) || group.verifyLineage(ctx, repo, conflict, left) {
		t.Fatal("moved target inherited a previous success")
	}
	if !probes.diamondStackClean(ctx, repo, main, &StackBase{SHA: left, ExtraParents: []string{right}}) || len(probes.previews) != 2 {
		t.Fatal("ordered parent identities must not alias")
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	if probes.diamondStackClean(canceled, repo, main, sb) || group.verifyLineage(canceled, repo, main, left) {
		t.Fatal("cache hit ignored cancellation")
	}
	probes.close()
	if _, err := os.Stat(preview.repo.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary preview survived cleanup: %v", err)
	}
	if len(probes.verified) != 0 || len(probes.previews) != 0 {
		t.Fatal("assessment retained cached results")
	}
}

func TestStackPreviewAssessmentCleansUpAndRechecksAcceptance(t *testing.T) {
	dir := initTestRepo(t)
	gitRun(t, dir, "checkout", "-b", "left", "main")
	left := commitTestFile(t, dir, "left.txt", "left\n")
	gitRun(t, dir, "checkout", "-b", "right", "main")
	right := commitTestFile(t, dir, "right.txt", "right\n")
	gitRun(t, dir, "checkout", "main")
	scratch := t.TempDir()
	t.Setenv("TMPDIR", scratch)
	task := diamondTestTask(left, right)
	task.Parts = append(task.Parts, PartSpec{Key: "R4", State: "missing", Depends: []string{"R2", "R1"}})
	snap := Snapshot{Tasks: []Task{task}, Repos: map[string]Repo{"repo": {Path: dir}}}
	got, err := Assess(t.Context(), snap, "", Options{})
	if err != nil || len(got.Eligible) != 2 {
		t.Fatalf("children: %+v, %v", got, err)
	}
	snap.Tasks[0].Parts[0].State = "review"
	got, err = Assess(t.Context(), snap, "", Options{})
	if err != nil || len(got.Eligible) != 0 {
		t.Fatalf("changed acceptance: %+v, %v", got, err)
	}
	if dirs, err := filepath.Glob(filepath.Join(scratch, "vrn-stack-preview-*")); err != nil || len(dirs) > 0 {
		t.Fatalf("leaked previews: %v, %v", dirs, err)
	}
}
