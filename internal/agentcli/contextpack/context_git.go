package contextpack

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"vernier/internal/agentcli/delivery"
	"vernier/internal/agentcli/workflow"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

type FileSnapshot struct {
	Scope string
	Files map[string]string
}

func NewFileSnapshot(scope string, files map[string]string) FileSnapshot {
	return FileSnapshot{Scope: scope, Files: files}
}

// Resolve one immutable target tip for inclusion, active-run divergence, plan comparisons, and Git catalog loading.
func contextGit(ctx context.Context, origin string, s state, t task, checkout object, files map[string]string) (object, FileSnapshot, *openspec.Library, string, string) {
	out := object{"verified": false, "checkout": checkout}
	repo := s.Repos[t.Repo]
	remote := workflow.IsRemoteOrigin(origin)
	cwd := ""
	if remote {
		if root, ok := checkout["root"].(string); ok && strings.TrimSpace(root) != "" {
			cwd = root
		} else {
			cwd, _ = os.Getwd()
		}
	}
	repoPath := workflow.ResolveLocalRepoRootContext(ctx, repo.Path, cwd, remote)
	if s.Project == "" || s.Project != t.Repo || repoPath == "" || t.Branch == "" {
		out["warning"] = "Нет привязки Git. Включение коммитов не проверено."
		if runs := unverifiedRunChecks(t, checkout, "Нет привязки Git. Расхождение веток не проверено."); len(runs) > 0 {
			out["runs"] = runs
		}
		return out, FileSnapshot{}, nil, "", ""
	}
	snap := contextScopeFingerprints(t, checkout, out)
	r := gitcheck.Repository{Key: t.Repo, Path: repoPath, Branch: t.Branch}
	head, err := r.Head(ctx, t.Branch)
	if err != nil {
		out["warning"] = "Целевая ветка недоступна. Включение коммитов не проверено."
		if runs := unverifiedRunChecks(t, checkout, "Целевая ветка недоступна. Расхождение веток не проверено."); len(runs) > 0 {
			out["runs"] = runs
		}
		return out, snap, nil, "", ""
	}
	out["target"], out["head"], out["verified"] = t.Branch, head, true
	var proofs []object
	for _, p := range t.Parts {
		if p.State != "accepted" {
			continue
		}
		sha, ok := p.Commits[t.Repo]
		if !ok {
			continue
		}
		status := "unverified"
		if r.Contains(ctx, sha, head) {
			status = "included"
		} else {
			out["verified"] = false
		}
		proofs = append(proofs, object{"part": p.Key, "sha": sha, "status": status})
	}
	if len(proofs) > 0 {
		out["commits"] = proofs
	}
	if runs := ActiveRuns(t); len(runs) > 0 {
		checks := make([]object, 0, len(runs))
		for _, run := range runs {
			div := r.CheckDivergence(ctx, head, run.Branch, "")
			if div.Status == gitcheck.DivergenceUnverified {
				out["verified"] = false
			}
			checks = append(checks, runDivergenceObject(run, div, checkout))
		}
		out["runs"] = checks
	}
	docs, err := r.Documents(ctx, head, func(path string) bool {
		if openspec.IsDocument(path) {
			return true
		}
		_, ok := files[path]
		return ok
	}, "openspec", "docs/adr")
	if err != nil {
		if len(files) > 0 {
			out["documents_warning"] = "Не удалось сверить документы с Git."
		}
		return out, snap, nil, "", "Не удалось прочитать каталог OpenSpec из Git."
	}
	if len(files) > 0 {
		versions := map[string]string{}
		for path, body := range files {
			current, ok := docs[path]
			switch {
			case !ok:
				versions[path] = "absent"
			case body == current:
				versions[path] = "same"
			default:
				versions[path] = "changed"
			}
		}
		out["documents"] = versions
	}
	catalogDocs := map[string]string{}
	for path, body := range docs {
		if openspec.IsDocument(path) {
			catalogDocs[path] = body
		}
	}
	if _, ok := catalogDocs["openspec/architecture.yaml"]; !ok {
		return out, snap, nil, "", ""
	}
	lib, err := openspec.ReadLibrary(catalogDocs)
	if err != nil {
		return out, snap, nil, "", "Не удалось разобрать каталог OpenSpec из Git."
	}
	return out, snap, &lib, "git:" + ShortRef(head), ""
}

func contextScopeFingerprints(t task, checkout object, out object) FileSnapshot {
	root, paths := activeRunScope(t, checkout)
	if root == "" || len(paths) == 0 {
		return FileSnapshot{}
	}
	normalized, err := gitcheck.NormalizeScope(paths)
	if err != nil || len(normalized) == 0 {
		out["files_warning"] = "Не удалось проверить разрешённые пути активного запуска."
		return FileSnapshot{}
	}
	digests, warnings, err := gitcheck.ScopeFingerprints(root, normalized)
	if err != nil {
		out["files_warning"] = "Не удалось вычислить отпечатки файлов рабочей копии."
		return FileSnapshot{}
	}
	if len(warnings) > 0 {
		out["files_warnings"] = warnings
	}
	return FileSnapshot{
		Scope: delivery.Fingerprint([]any{root, normalized})[:32],
		Files: digests,
	}
}

func activeRunScope(t task, checkout object) (string, []string) {
	if checkout == nil || t.Repo == "" || t.State != "results_due" || t.Verdict != "approve" || t.Plan < 1 {
		return "", nil
	}
	root, _ := checkout["root"].(string)
	branch, _ := checkout["branch"].(string)
	if root == "" || branch == "" {
		return "", nil
	}
	var paths []string
	for _, run := range t.Runs {
		if run.Plan != t.Plan || run.Root != root || run.Branch != branch {
			continue
		}
		for _, p := range t.Parts {
			if p.Key == run.Part && p.Unfinished() {
				paths = append(paths, p.Paths...)
				break
			}
		}
	}
	if len(paths) == 0 {
		return "", nil
	}
	return root, paths
}

func ActiveRuns(t task) []binding {
	var runs []binding
	for _, run := range t.Runs {
		if t.Plan > 0 && run.Plan > 0 && run.Plan != t.Plan {
			continue
		}
		runs = append(runs, run)
	}
	slices.SortFunc(runs, func(a, b binding) int {
		if c := cmp.Compare(a.Part, b.Part); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return runs
}

func unverifiedRunChecks(t task, checkout object, reason string) []object {
	runs := ActiveRuns(t)
	if len(runs) == 0 {
		return nil
	}
	checks := make([]object, 0, len(runs))
	for _, run := range runs {
		div := gitcheck.Divergence{
			Target: t.Branch,
			Branch: run.Branch,
			Status: gitcheck.DivergenceUnverified,
			Reason: reason,
		}
		checks = append(checks, runDivergenceObject(run, div, checkout))
	}
	return checks
}

func runDivergenceObject(run binding, div gitcheck.Divergence, checkout object) object {
	item := object{
		"run":      run.ID,
		"part":     run.Part,
		"target":   div.Target,
		"branch":   div.Branch,
		"status":   div.Status,
		"diverged": div.Diverged,
		"behind":   div.Behind,
		"ahead":    div.Ahead,
	}
	if run.Base != "" {
		item["base_sha"] = run.Base
	}
	if div.TargetSHA != "" {
		item["target_sha"] = div.TargetSHA
	}
	if div.BranchSHA != "" {
		item["branch_sha"] = div.BranchSHA
	}
	if div.MergeBase != "" {
		item["merge_base"] = div.MergeBase
	}
	if len(div.Conflicts) > 0 {
		item["conflicts"] = div.Conflicts
	}
	if checkout != nil && checkout["root"] == run.Root && checkout["branch"] == run.Branch {
		item["current"] = true
	}
	switch div.Status {
	case gitcheck.DivergenceNonFastForward:
		item["warning"] = fmt.Sprintf(
			"Ветка %s (%s) разошлась с целевой веткой %s (%s): fast-forward невозможен, конфликты содержимого не обнаружены. Обновите рабочую ветку до приёмки.",
			div.Branch, div.BranchSHA, div.Target, div.TargetSHA,
		)
		item["action"] = "Обновите рабочую ветку относительно целевой ветки до отправки на приёмку."
	case gitcheck.DivergenceConflict:
		warning := fmt.Sprintf(
			"Ветка %s (%s) конфликтует с целевой веткой %s (%s): подтверждён конфликт содержимого. Обновите рабочую ветку и разрешите конфликты до приёмки.",
			div.Branch, div.BranchSHA, div.Target, div.TargetSHA,
		)
		if len(div.Conflicts) > 0 {
			warning += " Конфликтующие пути: " + strings.Join(div.Conflicts, ", ") + "."
		}
		item["warning"] = warning
		item["action"] = "Обновите рабочую ветку относительно целевой ветки и разрешите конфликты до отправки на приёмку."
	case gitcheck.DivergenceUnverified:
		reason := div.Reason
		if reason == "" {
			reason = "Расхождение веток не проверено."
		}
		item["warning"] = reason
	}
	return item
}

func divergenceWarning(git object) string {
	runs, _ := git["runs"].([]object)
	var fallback string
	for _, run := range runs {
		diverged, _ := run["diverged"].(bool)
		if !diverged {
			continue
		}
		warning, _ := run["warning"].(string)
		if warning == "" {
			continue
		}
		if current, _ := run["current"].(bool); current {
			return warning
		}
		if fallback == "" {
			fallback = warning
		}
	}
	return fallback
}

func effectiveActiveBranch(s state) string {
	if b := strings.TrimSpace(s.ActiveBranch); b != "" {
		return b
	}
	if s.Project != "" {
		if b := strings.TrimSpace(s.Repos[s.Project].Branch); b != "" {
			return b
		}
	}
	return strings.TrimSpace(s.BaseBranch)
}

func attachContextBranchMismatch(step, git object, s state, t task) {
	activeBranch := effectiveActiveBranch(s)
	if activeBranch != "" {
		step["active_branch"] = activeBranch
	}
	taskBranch := strings.TrimSpace(t.Branch)
	if t.Repo == "" || s.Project == "" || t.Repo != s.Project || taskBranch == "" || activeBranch == "" || taskBranch == activeBranch {
		return
	}
	step["task_branch"] = taskBranch
	step["branch_mismatch"] = object{
		"task_branch":   taskBranch,
		"active_branch": activeBranch,
		"warning": fmt.Sprintf(
			"Ветка задачи %s отличается от активной ветки проекта %s. Контекст показан для ветки задачи %s.",
			taskBranch, activeBranch, taskBranch,
		),
	}
	if git != nil {
		git["active_branch"] = activeBranch
		git["branch_mismatch"] = true
	}
}
