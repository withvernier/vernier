package integration_test

import (
	"os"
	"path/filepath"
	"testing"

	"vernier/internal/desk/orchestration/integration"
)

func TestMergeBatchTargetAdvance(t *testing.T) {
	t.Run("skips_already_merged_branch_and_merges_remaining_onto_new_main", func(t *testing.T) {
		f := newMergeFixture(t)
		git := f.git
		repo := f.app.repos[f.app.project]
		h0 := git("rev-parse", "main")

		_, shaA, _ := f.acceptOnWorktree(t, "advance A", "feat/adv-a", "adv_a.txt", "branch-a\n", h0)
		_, shaB, _ := f.acceptOnWorktree(t, "advance B", "feat/adv-b", "adv_b.txt", "branch-b\n", h0)
		staleRev := f.Rev

		// Simulate background A4 merging A into main while operator confirmed [A, B] against stale H0.
		git("switch", "main")
		git("merge", "--no-ff", "-m", "merge feat/adv-a into main", "feat/adv-a")
		h1 := git("rev-parse", "main")
		git("switch", "feat/one")

		t.Setenv("VRN_MERGE_CHECKS", `{"*":"test -f adv_a.txt && test -f adv_b.txt"}`)
		resp, err := f.app.mergeService().MergeBatchFromMail(t.Context(), integration.MergeBatchRequest{
			Rev:        staleRev,
			Repo:       f.app.project,
			Target:     "main",
			TargetHead: h0,
			Confirm:    true,
			Sources:    []string{"feat/adv-a", "feat/adv-b"},
		})
		if err != nil {
			t.Fatalf("MergeBatchFromMail with stale TargetHead after A merged failed: %v", err)
		}
		if !resp.Merged || !resp.Verified || resp.Mode != "batch" || resp.MergedCount != 1 || resp.RequestCount != 1 {
			t.Fatalf("unexpected response: %+v", resp)
		}
		if len(resp.MergedItems) != 1 || resp.MergedItems[0].Source != "feat/adv-b" || resp.MergedItems[0].SHA != shaB {
			t.Fatalf("unexpected MergedItems: %+v", resp.MergedItems)
		}

		newMain := git("rev-parse", "main")
		if newMain == h0 || newMain == h1 || resp.TargetHead != newMain {
			t.Fatalf("expected main to advance past H1=%s, got main=%s resp.TargetHead=%s", h1, newMain, resp.TargetHead)
		}
		if !repo.Contains(t.Context(), shaA, newMain) || !repo.Contains(t.Context(), shaB, newMain) {
			t.Fatalf("expected main %s to contain both A (%s) and B (%s)", newMain, shaA, shaB)
		}
		f.read(t)
		for _, task := range f.Tasks {
			if task.State != "evidence_complete" {
				t.Fatalf("task %s state = %q, want evidence_complete", task.ID, task.State)
			}
		}
	})

	t.Run("all_requested_branches_already_merged_returns_clean_verified_response", assertBatchTargetAdvanceAllAlreadyMerged)
	t.Run("fail_closed_when_main_advances_with_conflict_against_remaining_branch", assertBatchTargetAdvanceConflictFailClosed)
	t.Run("fail_closed_when_remaining_branch_sha_changed_after_target_advance", assertBatchTargetAdvanceChangedSHAFailClosed)
}

func assertBatchTargetAdvanceAllAlreadyMerged(t *testing.T) {
	t.Helper()
	f := newMergeFixture(t)
	git := f.git
	h0 := git("rev-parse", "main")

	_, _, _ = f.acceptOnWorktree(t, "all merged A", "feat/all-a", "all_a.txt", "a\n", h0)
	_, _, _ = f.acceptOnWorktree(t, "all merged B", "feat/all-b", "all_b.txt", "b\n", h0)
	staleRev := f.Rev

	git("switch", "main")
	git("merge", "--no-ff", "-m", "merge feat/all-a into main", "feat/all-a")
	git("merge", "--no-ff", "-m", "merge feat/all-b into main", "feat/all-b")
	h2 := git("rev-parse", "main")
	git("switch", "feat/one")

	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)
	resp, err := f.app.mergeService().MergeBatchFromMail(t.Context(), integration.MergeBatchRequest{
		Rev:        staleRev,
		Repo:       f.app.project,
		Target:     "main",
		TargetHead: h0,
		Confirm:    true,
		Sources:    []string{"feat/all-a", "feat/all-b"},
	})
	if err != nil {
		t.Fatalf("MergeBatchFromMail when all branches already merged failed: %v", err)
	}
	if !resp.Merged || !resp.Verified || resp.TargetHead != h2 || resp.MergedCount != 0 || resp.RequestCount != 0 {
		t.Fatalf("unexpected already-merged response: %+v (want TargetHead=%s)", resp, h2)
	}
	if git("rev-parse", "main") != h2 {
		t.Fatalf("main moved unexpectedly from %s to %s", h2, git("rev-parse", "main"))
	}
	f.read(t)
	for _, task := range f.Tasks {
		if task.State != "evidence_complete" {
			t.Fatalf("task %s state = %q, want evidence_complete", task.ID, task.State)
		}
	}
}

func assertBatchTargetAdvanceConflictFailClosed(t *testing.T) {
	t.Helper()
	f := newMergeFixture(t)
	git := f.git
	repo := f.app.repos[f.app.project]

	git("switch", "main")
	if err := os.WriteFile(filepath.Join(repo.Path, "shared.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "shared.txt")
	git("commit", "-m", "seed shared.txt")
	h0 := git("rev-parse", "main")
	git("switch", "feat/one")
	f.read(t)

	_, _, _ = f.acceptOnWorktree(t, "conflict A", "feat/ca", "ca.txt", "a\n", h0)
	taskB, _, _ := f.acceptOnWorktree(t, "conflict B", "feat/cb", "shared.txt", "from-branch-b\n", h0)
	staleRev := f.Rev

	// Advance main by merging A AND committing a conflicting edit to shared.txt.
	git("switch", "main")
	git("merge", "--no-ff", "-m", "merge feat/ca into main", "feat/ca")
	if err := os.WriteFile(filepath.Join(repo.Path, "shared.txt"), []byte("from-main-conflict\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "shared.txt")
	git("commit", "-m", "conflicting main change on shared.txt")
	conflictHead := git("rev-parse", "main")
	git("switch", "feat/one")

	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)
	_, err := f.app.mergeService().MergeBatchFromMail(t.Context(), integration.MergeBatchRequest{
		Rev:        staleRev,
		Repo:       f.app.project,
		Target:     "main",
		TargetHead: h0,
		Confirm:    true,
		Sources:    []string{"feat/ca", "feat/cb"},
	})
	if err == nil {
		t.Fatal("expected fail-closed error when main advanced with conflict against B, got nil")
	}
	if got := git("rev-parse", "main"); got != conflictHead {
		t.Fatalf("main mutated on conflicting target advance: got %s, want %s", got, conflictHead)
	}
	f.read(t)
	for _, task := range f.Tasks {
		if task.ID == taskB && task.State != "merge_due" {
			t.Fatalf("conflicting task B (%s) state = %q, want merge_due", task.ID, task.State)
		}
	}
}

func assertBatchTargetAdvanceChangedSHAFailClosed(t *testing.T) {
	t.Helper()
	f := newMergeFixture(t)
	git := f.git
	h0 := git("rev-parse", "main")

	_, shaA, _ := f.acceptOnWorktree(t, "sha-check A", "feat/sa", "sa.txt", "a\n", h0)
	_, shaB, wtB := f.acceptOnWorktree(t, "sha-check B", "feat/sb", "sb.txt", "b\n", h0)
	staleRev := f.Rev

	git("switch", "main")
	git("merge", "--no-ff", "-m", "merge feat/sa into main", "feat/sa")
	h1 := git("rev-parse", "main")
	git("switch", "feat/one")

	// Mutate branch B tip after review so SHA no longer matches shaB.
	writeWorktreeCommit(t, wtB, "sb_extra.txt", "unreviewed\n", "unreviewed commit on B")

	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)
	rec := postMergeBatch(t, f, batchPayload(staleRev, f.app.project, h0, []map[string]any{
		{"source": "feat/sa", "sha": shaA},
		{"source": "feat/sb", "sha": shaB},
	}))
	if rec.Code == 200 {
		t.Fatalf("expected fail-closed rejection when remaining branch SHA changed, got HTTP 200: %s", rec.Body.String())
	}
	if got := git("rev-parse", "main"); got != h1 {
		t.Fatalf("main moved from %s to %s on changed branch SHA", h1, got)
	}
}
