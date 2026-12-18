package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"vernier/internal/gitcheck"
)

func evalPath(t *testing.T, p string) string {
	t.Helper()
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(r)
	}
	return filepath.Clean(p)
}

type auditReport struct {
	Repo           string                        `json:"repo"`
	TargetBranch   string                        `json:"target_branch"`
	TargetHead     string                        `json:"target_head"`
	RunSource      string                        `json:"run_source"`
	StaleAfter     string                        `json:"stale_after"`
	Prune          bool                          `json:"prune"`
	SafeToPrune    []gitcheck.WorktreeEntry      `json:"safe_to_prune"`
	NeedsAttention []gitcheck.WorktreeEntry      `json:"needs_attention"`
	Active         []gitcheck.WorktreeEntry      `json:"active"`
	MergedRetained []gitcheck.WorktreeEntry      `json:"merged_retained"`
	Protected      []gitcheck.WorktreeEntry      `json:"protected"`
	Pruned         []gitcheck.WorktreeEntry      `json:"pruned"`
	Errors         []gitcheck.WorktreePruneError `json:"errors"`
}

func runWorktreeAudit(t *testing.T, port string, args ...string) auditReport {
	t.Helper()
	var out bytes.Buffer
	if err := run(t.Context(), append([]string{"-port", port, "worktree"}, args...), nil, &out); err != nil {
		t.Fatalf("worktree %v failed: %v", args, err)
	}
	var rep auditReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("invalid json %q: %v", out.String(), err)
	}
	return rep
}

func worktreeAuditDeskPort(t *testing.T, repoDir string) string {
	t.Helper()
	current := state{Project: "fixture", Repos: map[string]struct{ Path, Branch string }{
		"fixture": {Path: repoDir, Branch: "main"},
	}}
	current.Data.Rev = 1
	port, _, _ := serveState(t, func() state { return current })
	return port
}

func TestWorktreeAuditReadOnlyAndPruneThreeWorktrees(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	repoDir := evalPath(t, t.TempDir())
	wtBase := evalPath(t, t.TempDir())

	checkoutGit(t, repoDir, "init", "-b", "main", "--template=")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("base\n"), 0600); err != nil {
		t.Fatal(err)
	}
	checkoutGit(t, repoDir, "add", "README.md")
	checkoutGit(t, repoDir, "commit", "-m", "init")

	// 1. Merged & clean worktree.
	wtClean := filepath.Join(wtBase, "wt-clean")
	checkoutGit(t, repoDir, "worktree", "add", "-b", "feat/clean", wtClean, "main")

	// 2. Dirty worktree with modified tracked file and untracked file.
	wtDirty := filepath.Join(wtBase, "wt-dirty")
	checkoutGit(t, repoDir, "worktree", "add", "-b", "feat/dirty", wtDirty, "main")
	if err := os.WriteFile(filepath.Join(wtDirty, "README.md"), []byte("dirty\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDirty, "draft.txt"), []byte("draft\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// 3. Unmerged worktree with a new commit not on main.
	wtUnmerged := filepath.Join(wtBase, "wt-unmerged")
	checkoutGit(t, repoDir, "worktree", "add", "-b", "feat/unmerged", wtUnmerged, "main")
	if err := os.WriteFile(filepath.Join(wtUnmerged, "feature.txt"), []byte("feat\n"), 0600); err != nil {
		t.Fatal(err)
	}
	checkoutGit(t, wtUnmerged, "add", "feature.txt")
	checkoutGit(t, wtUnmerged, "commit", "-m", "feat commit")

	t.Chdir(repoDir)

	port := worktreeAuditDeskPort(t, repoDir)
	assertWorktreeAuditReadOnly(t, port, repoDir, wtClean, wtDirty, wtUnmerged)

	// Step 3a: unprivileged `vrn-agent worktree audit -prune` MUST fail without removing worktrees.
	var blockedOut bytes.Buffer
	if err := run(t.Context(), []string{"-port", port, "worktree", "audit", "-stale-after", "0s", "-prune"}, nil, &blockedOut); err == nil {
		t.Fatalf("expected vrn-agent worktree audit -prune to fail, got out=%s", blockedOut.String())
	}
	if _, err := os.Stat(wtClean); err != nil {
		t.Fatalf("rejected vrn-agent prune unexpectedly removed wt-clean: %v", err)
	}

	// Step 3b: operator `worktree audit -stale-after 0s -prune` removes ONLY wt-clean and keeps dirty & unmerged intact.
	var pruneOut bytes.Buffer
	if err := runOperator(t.Context(), []string{"-port", port, "worktree", "audit", "-stale-after", "0s", "-prune"}, nil, &pruneOut); err != nil {
		t.Fatalf("operator worktree prune failed: %v", err)
	}
	var repPrune auditReport
	if err := json.Unmarshal(pruneOut.Bytes(), &repPrune); err != nil {
		t.Fatalf("invalid prune json %q: %v", pruneOut.String(), err)
	}
	if !repPrune.Prune || len(repPrune.Errors) != 0 {
		t.Fatalf("unexpected prune report: %+v", repPrune)
	}
	if len(repPrune.Pruned) != 1 || evalPath(t, repPrune.Pruned[0].Path) != evalPath(t, wtClean) {
		t.Fatalf("expected only wt-clean pruned, got %+v", repPrune.Pruned)
	}
	reasons := map[string]string{}
	for _, item := range repPrune.NeedsAttention {
		reasons[evalPath(t, item.Path)] = item.Reason
	}
	if reasons[evalPath(t, wtDirty)] != "dirty" || reasons[evalPath(t, wtUnmerged)] != "unmerged" {
		t.Fatalf("unexpected needs_attention reasons: %+v", reasons)
	}
	if _, err := os.Stat(wtClean); !os.IsNotExist(err) {
		t.Fatalf("expected wt-clean removed from disk, stat err=%v", err)
	}
	if data, err := os.ReadFile(filepath.Join(wtDirty, "README.md")); err != nil || string(data) != "dirty\n" {
		t.Fatalf("wt-dirty must remain intact: %q %v", string(data), err)
	}
	if data, err := os.ReadFile(filepath.Join(wtUnmerged, "feature.txt")); err != nil || string(data) != "feat\n" {
		t.Fatalf("wt-unmerged must remain intact: %q %v", string(data), err)
	}
}

func assertWorktreeAuditReadOnly(t *testing.T, port, repoDir, wtClean, wtDirty, wtUnmerged string) {
	t.Helper()
	beforeTrees := checkoutGit(t, repoDir, "worktree", "list", "--porcelain")
	beforeRefs := checkoutGit(t, repoDir, "show-ref")
	// Step 1: default `worktree audit` (1h threshold, read-only).
	repDefault := runWorktreeAudit(t, port, "audit")
	if repDefault.Prune || repDefault.TargetBranch != "main" || repDefault.RunSource != "available" {
		t.Fatalf("unexpected default audit header: %+v", repDefault)
	}
	if len(repDefault.SafeToPrune) != 0 || len(repDefault.Pruned) != 0 {
		t.Fatalf("fresh worktree must not be SafeToPrune under the default retention: %+v", repDefault)
	}
	if len(repDefault.Active) != 0 || len(repDefault.MergedRetained) != 1 ||
		evalPath(t, repDefault.MergedRetained[0].Path) != evalPath(t, wtClean) {
		t.Fatalf("expected wt-clean in merged_retained: %+v", repDefault)
	}
	retained := repDefault.MergedRetained[0]
	if !retained.Merged || retained.MergeStatus != "merged" || retained.RetentionLeft == "" || retained.Reason != "retention" {
		t.Fatalf("expected merged status and remaining retention: %+v", retained)
	}
	if len(repDefault.NeedsAttention) != 2 {
		t.Fatalf("expected 2 needs_attention, got %+v", repDefault.NeedsAttention)
	}

	// Step 2: read-only `worktree audit -stale-after 0s` classifies wt-clean as SafeToPrune without deleting it.
	repReadOnly := runWorktreeAudit(t, port, "audit", "-stale-after", "0s")
	if repReadOnly.Prune || len(repReadOnly.Pruned) != 0 {
		t.Fatalf("expected read-only audit, got %+v", repReadOnly)
	}
	if len(repReadOnly.SafeToPrune) != 1 || evalPath(t, repReadOnly.SafeToPrune[0].Path) != evalPath(t, wtClean) {
		t.Fatalf("expected only wt-clean in safe_to_prune, got %+v", repReadOnly.SafeToPrune)
	}
	for _, p := range []string{wtClean, wtDirty, wtUnmerged} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("read-only audit deleted %s: %v", p, err)
		}
	}

	if after := checkoutGit(t, repoDir, "worktree", "list", "--porcelain"); after != beforeTrees {
		t.Fatalf("read-only audit changed registered trees: %q, want %q", after, beforeTrees)
	}
	if after := checkoutGit(t, repoDir, "show-ref"); after != beforeRefs {
		t.Fatalf("read-only audit changed refs: %q, want %q", after, beforeRefs)
	}
	if data, err := os.ReadFile(filepath.Join(wtDirty, "draft.txt")); err != nil || string(data) != "draft\n" {
		t.Fatalf("read-only audit changed untracked file: %q, %v", data, err)
	}
}

func TestWorktreeAuditUsageAndCwdProtection(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	repoDir := t.TempDir()
	wtDir := filepath.Join(t.TempDir(), "wt-current")

	checkoutGit(t, repoDir, "init", "-b", "main", "--template=")
	checkoutGit(t, repoDir, "commit", "--allow-empty", "-m", "init")
	checkoutGit(t, repoDir, "worktree", "add", "-b", "feat/current", wtDir, "main")

	t.Chdir(wtDir)
	port := worktreeAuditDeskPort(t, repoDir)
	readOnly := runWorktreeAudit(t, port, "audit", "-stale-after", "0s")
	if len(readOnly.SafeToPrune) != 0 || len(readOnly.Protected) != 1 || readOnly.Protected[0].Reason != "current_dir" {
		t.Fatalf("read-only audit must report the current tree as protected: %+v", readOnly)
	}

	// Running `worktree audit -stale-after 0s -prune` from inside wt-current must NOT remove wt-current.
	var out bytes.Buffer
	if err := runOperator(t.Context(), []string{"-port", port, "worktree", "audit", "-stale-after", "0s", "-prune"}, nil, &out); err != nil {
		t.Fatalf("worktree audit from linked worktree failed: %v", err)
	}
	var rep struct {
		SafeToPrune []gitcheck.WorktreeEntry `json:"safe_to_prune"`
		Active      []gitcheck.WorktreeEntry `json:"active"`
		Pruned      []gitcheck.WorktreeEntry `json:"pruned"`
	}
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if len(rep.SafeToPrune) != 0 || len(rep.Pruned) != 0 {
		t.Fatalf("current worktree must not be pruned: %+v", rep)
	}
	if len(rep.Active) != 1 || rep.Active[0].Reason != "current_dir" {
		t.Fatalf("expected current_dir protection in active, got %+v", rep.Active)
	}
	if _, err := os.Stat(wtDir); err != nil {
		t.Fatalf("current worktree directory was removed: %v", err)
	}

	// Reject invalid subcommands, flags, and positional arguments.
	for _, badArgs := range [][]string{
		{"worktree"},
		{"worktree", "unknown"},
		{"worktree", "audit", "extra"},
		{"worktree", "audit", "-stale-after", "-1h"},
	} {
		out.Reset()
		if err := run(t.Context(), badArgs, nil, &out); err == nil {
			t.Fatalf("expected error for %v, got nil (out=%q)", badArgs, out.String())
		}
	}

	// Non-git directory returns an error.
	t.Chdir(t.TempDir())
	out.Reset()
	if err := run(t.Context(), []string{"worktree", "audit"}, nil, &out); err == nil {
		t.Fatal("expected error outside git repository")
	}
}
