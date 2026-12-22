package deskcmd

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
	"vernier/internal/agentcli/deskclient"

	"vernier/internal/agentcli/workflow"
	"vernier/internal/gitcheck"
	"vernier/internal/i18n"
)

const (
	defaultWorktreeStaleAfter      = 1 * time.Hour
	unavailableDeskStaleAfterFloor = 72 * time.Hour
)

func WorktreePruneDeniedError() error {
	return errors.New(i18n.T(deskclient.ResolveCLILocale(""), "cli.error.worktree_prune_operator_only"))
}

func WorktreeAudit(c deskclient.Client, ctx context.Context, staleAfter time.Duration, branch string, prune, allowPrune bool) (object, error) {
	if prune && !allowPrune {
		return nil, errors.New(i18n.T(deskclient.ResolveCLILocale(""), "cli.error.worktree_prune_flag_operator_only"))
	}
	return runWorktreeOp(c, ctx, staleAfter, strings.TrimSpace(branch), prune, false)
}

func WorktreeCommand(c deskclient.Client, ctx context.Context, args []string, allowPrune bool) (object, error) {
	if len(args) == 0 {
		return nil, errors.New(deskclient.UsageText)
	}
	sub := args[0]
	switch sub {
	case "prune":
		if !allowPrune {
			return nil, WorktreePruneDeniedError()
		}
		f := deskclient.Flags("worktree prune")
		staleAfter := f.Duration("stale-after", defaultWorktreeStaleAfter, "")
		branch := f.String("branch", "", "")
		dryRun := f.Bool("dry-run", false, "")
		if f.Parse(args[1:]) != nil || f.NArg() != 0 {
			return nil, errors.New(deskclient.UsageText)
		}
		return runWorktreeOp(c, ctx, *staleAfter, strings.TrimSpace(*branch), !*dryRun, *dryRun)
	case "audit":
		f := deskclient.Flags("worktree audit")
		staleAfter := f.Duration("stale-after", defaultWorktreeStaleAfter, "")
		prune := f.Bool("prune", false, "")
		branch := f.String("branch", "", "")
		if f.Parse(args[1:]) != nil || f.NArg() != 0 {
			return nil, errors.New(deskclient.UsageText)
		}
		return WorktreeAudit(c, ctx, *staleAfter, *branch, *prune, allowPrune)
	default:
		return nil, errors.New(deskclient.UsageText)
	}
}

func runWorktreeOp(c deskclient.Client, ctx context.Context, staleAfter time.Duration, branch string, doPrune, dryRun bool) (object, error) {
	if staleAfter < 0 {
		return nil, errors.New("-stale-after не может быть отрицательным")
	}

	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	targetBranch, err := detectWorktreeTargetBranch(ctx, cwd, branch)
	if err != nil {
		return nil, err
	}
	repo, err := gitcheck.Open(ctx, cwd, targetBranch)
	if err != nil {
		return nil, err
	}

	mainRoot := repo.Path
	entries, listErr := repo.ListWorktrees(ctx)
	if listErr == nil && len(entries) > 0 && entries[0].Path != "" {
		mainRoot = entries[0].Path
	}

	runLookup, activeRoots, desk := worktreeRunLookup(c, ctx, mainRoot)
	protectedPaths := buildProtectedWorktreePaths(entries, runLookup, activeRoots, desk, doPrune)

	effectiveStaleAfter := staleAfter
	if desk == "unavailable" && effectiveStaleAfter < unavailableDeskStaleAfterFloor {
		// Fail-closed: when Desk is unreachable we cannot verify active work_runs,
		// so retain existing user worktrees younger than 72h (missing_dir/prunable can still be cleaned).
		effectiveStaleAfter = unavailableDeskStaleAfterFloor
	}

	if doPrune {
		res, err := repo.PruneSafeWorktrees(ctx, effectiveStaleAfter, protectedPaths)
		if err != nil {
			return nil, err
		}
		return object{
			"repo":            repo.Path,
			"target_branch":   res.TargetBranch,
			"target_head":     res.TargetHead,
			"stale_after":     res.StaleAfter,
			"prune":           true,
			"dry_run":         false,
			"run_source":      desk,
			"safe_to_prune":   res.SafeToPrune,
			"needs_attention": res.NeedsAttention,
			"active":          res.Active,
			"pruned":          res.Pruned,
			"errors":          res.Errors,
		}, nil
	}

	res, err := repo.ClassifyStaleWorktrees(ctx, effectiveStaleAfter, protectedPaths)
	if err != nil {
		return nil, err
	}
	return reportWorktreeAudit(repo.Path, res, runLookup, desk, dryRun), nil
}

func buildProtectedWorktreePaths(entries []gitcheck.WorktreeEntry, runLookup map[[2]string][]auditWorktreeRun, activeRoots map[string]bool, desk string, doPrune bool) map[string]bool {
	if desk != "available" {
		return nil
	}
	protected := make(map[string]bool)
	if doPrune {
		for p := range activeRoots {
			protected[p] = true
		}
		return protected
	}
	for _, wt := range entries {
		if wt.Main || wt.Bare || wt.Path == "" {
			continue
		}
		if len(runLookup[[2]string{workflow.NormalizeHookHintPath(wt.Path), wt.Branch}]) > 0 {
			protected[wt.Path] = true
		}
	}
	return protected
}

type auditWorktreeRun struct {
	Run    int64  `json:"run"`
	Task   string `json:"task"`
	Part   string `json:"part"`
	Holder string `json:"holder"`
}

type AuditWorktreeEntry struct {
	gitcheck.WorktreeEntry
	RunStatus string             `json:"run_status"`
	Runs      []auditWorktreeRun `json:"runs,omitempty"`
}

func reportWorktreeAudit(path string, res gitcheck.WorktreeAuditResult, runLookup map[[2]string][]auditWorktreeRun, desk string, dryRun bool) object {
	active := []AuditWorktreeEntry{}
	retained := []AuditWorktreeEntry{}
	protected := []AuditWorktreeEntry{}
	attention := []AuditWorktreeEntry{}
	safe := []AuditWorktreeEntry{}
	failures := []gitcheck.WorktreePruneError{}
	total := 0

	entryFor := func(wt gitcheck.WorktreeEntry) AuditWorktreeEntry {
		total++
		entry := AuditWorktreeEntry{WorktreeEntry: wt, RunStatus: "unknown"}
		if wt.GitError != "" {
			failures = append(failures, gitcheck.WorktreePruneError{Path: wt.Path, Error: wt.GitError})
		}
		if desk == "available" {
			entry.RunStatus = "inactive"
			entry.Runs = runLookup[[2]string{workflow.NormalizeHookHintPath(wt.Path), wt.Branch}]
			if len(entry.Runs) > 0 {
				entry.RunStatus = "active"
				active = append(active, entry)
			}
		}
		return entry
	}

	for _, wt := range res.SafeToPrune {
		safe = append(safe, entryFor(wt))
	}
	for _, wt := range res.NeedsAttention {
		attention = append(attention, entryFor(wt))
	}
	for _, wt := range res.Active {
		if wt.Reason == "current_dir" || wt.Reason == "active_run" {
			protected = append(protected, entryFor(wt))
		} else {
			wt.Reason = "retention"
			retained = append(retained, entryFor(wt))
		}
	}

	return object{
		"repo":          path,
		"target_branch": res.TargetBranch,
		"target_head":   res.TargetHead,
		"stale_after":   res.StaleAfter,
		"prune":         false,
		"dry_run":       dryRun,
		"run_source":    desk,
		"summary": object{
			"total": total, "active": len(active), "merged_retained": len(retained),
			"protected": len(protected), "needs_attention": len(attention), "safe_to_prune": len(safe),
			"git_errors": len(failures),
		},
		"safe_to_prune":   safe,
		"needs_attention": attention,
		"merged_retained": retained,
		"protected":       protected,
		"active":          active,
		"pruned":          []gitcheck.WorktreeEntry{},
		"errors":          failures,
	}
}

func worktreeRunLookup(c deskclient.Client, ctx context.Context, mainRoot string) (map[[2]string][]auditWorktreeRun, map[string]bool, string) {
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	s, err := c.ReadSummary(readCtx)
	if err != nil {
		return nil, nil, "unavailable"
	}
	expectedRoot := workflow.ResolveLocalRepoRootContext(readCtx, s.Repos[s.Project].Path, mainRoot, workflow.IsRemoteOrigin(c.Origin))
	if mainRoot == "" || expectedRoot == "" || workflow.NormalizeHookHintPath(mainRoot) != workflow.NormalizeHookHintPath(expectedRoot) {
		return nil, nil, "unlinked"
	}

	active, _, _, _ := workflow.CollectScheduleActiveRuns(s.Data.Tasks)
	runs := make(map[[2]string][]auditWorktreeRun)
	roots := make(map[string]bool)
	for _, a := range active {
		if a.Repo != s.Project || a.Root == "" {
			continue
		}
		normRoot := workflow.NormalizeHookHintPath(a.Root)
		roots[normRoot] = true
		key := [2]string{normRoot, a.Branch}
		runs[key] = append(runs[key], auditWorktreeRun{Run: a.Run, Task: a.Task, Part: a.Part, Holder: a.Holder})
	}
	return runs, roots, "available"
}

func detectWorktreeTargetBranch(ctx context.Context, dir, explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	gitRun := func(args ...string) (string, error) {
		runCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		fullArgs := append([]string{
			"-C", dir,
			"-c", "core.hooksPath=/dev/null",
			"-c", "core.fsmonitor=false",
		}, args...)
		cmd := exec.CommandContext(runCtx, "git", fullArgs...)
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"LC_ALL=C",
			"HOME=" + os.Getenv("HOME"),
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_TERMINAL_PROMPT=0",
			"GIT_NO_LAZY_FETCH=1",
			"GIT_NO_REPLACE_OBJECTS=1",
			"GIT_OPTIONAL_LOCKS=0",
		}
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	}
	hasBranch := func(name string) bool {
		if name == "" {
			return false
		}
		_, err := gitRun("rev-parse", "--verify", "refs/heads/"+name+"^{commit}")
		return err == nil
	}

	if _, err := gitRun("rev-parse", "--show-toplevel"); err != nil {
		return "", errors.New("репозиторий не найден")
	}
	if hasBranch("main") {
		return "main", nil
	}
	if ref, err := gitRun("symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if name, ok := strings.CutPrefix(ref, "origin/"); ok && hasBranch(name) {
			return name, nil
		}
	}
	if hasBranch("master") {
		return "master", nil
	}
	if listing, err := gitRun("worktree", "list", "--porcelain", "-z"); err == nil {
		for record := range strings.SplitSeq(listing, "\x00\x00") {
			if record == "" {
				continue
			}
			for _, field := range strings.Split(record, "\x00") {
				if name, ok := strings.CutPrefix(field, "branch refs/heads/"); ok && hasBranch(name) {
					return name, nil
				}
			}
			break
		}
	}
	if current, err := gitRun("symbolic-ref", "--short", "HEAD"); err == nil && hasBranch(current) {
		return current, nil
	}
	return "", errors.New("не удалось определить целевую ветку репозитория")
}
