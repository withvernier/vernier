package coord

import (
	"context"
	"slices"
	"strings"

	"vernier/internal/coordinator"
	"vernier/internal/gitcheck"
	"vernier/internal/gitcheck/gitcmd"
	"vernier/internal/schedule"
)

// stackDispatchBlocked prevents repeated auto-dispatch of a stacked part when
// its stack base is stale relative to the target branch or dependencies, or
// when a returned part would be re-dispatched onto an unfinished cross-task
// dependency before that dependency becomes merge-ready or merges into main.
func (c Dispatcher) stackDispatchBlocked(
	ctx context.Context,
	sup Supervisor,
	part schedule.Part,
	task schedule.Task,
	taskByKey map[string]schedule.Task,
) bool {
	if coordinator.IsPlanDispatch(part.Part) || part.StackBase == nil {
		return false
	}
	if stackBaseInvalidInTasks(part, task, taskByKey) {
		return true
	}
	if isReturnedStackedPart(part, task) && hasIncompleteCrossTaskStackBase(part, taskByKey) {
		return true
	}
	return stackBaseStaleInRepo(ctx, sup, part, task, taskByKey)
}

func isReturnedStackedPart(part schedule.Part, task schedule.Task) bool {
	if strings.EqualFold(strings.TrimSpace(part.State), "returned") {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(part.State), "accepted") {
		return false
	}
	var latest *schedule.Review
	for i := range task.History {
		r := &task.History[i]
		if !strings.EqualFold(strings.TrimSpace(r.Key), strings.TrimSpace(part.Part)) {
			continue
		}
		if part.Plan > 0 && r.Plan > 0 && r.Plan != part.Plan {
			continue
		}
		if latest == nil || r.ID > latest.ID {
			latest = r
		}
	}
	return latest != nil && strings.EqualFold(strings.TrimSpace(latest.Decision), "return")
}

func stackBaseInvalidInTasks(part schedule.Part, task schedule.Task, taskByKey map[string]schedule.Task) bool {
	ownerTaskKey, ownerPartKey := parseStackBasePartRef(part.Task, part.StackBase.Part)
	if ownerPartKey == "" {
		return false
	}
	ownerTask, ok := lookupTaskByKey(ownerTaskKey, part.Task, task, taskByKey)
	if !ok {
		return false
	}
	ownerPart, found := findTaskPartSpec(ownerTask, ownerPartKey)
	if !found {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(ownerPart.State), "accepted") {
		return true
	}
	baseSHA := strings.TrimSpace(part.StackBase.SHA)
	ownerSHA := strings.TrimSpace(ownerPart.Commits[part.Repo])
	return baseSHA != "" && ownerSHA != "" && ownerSHA != baseSHA
}

func hasIncompleteCrossTaskStackBase(part schedule.Part, taskByKey map[string]schedule.Task) bool {
	if len(taskByKey) == 0 || part.StackBase == nil {
		return false
	}
	selfKey := strings.ToUpper(strings.TrimSpace(part.Task))
	checked := make(map[string]bool)
	checkTask := func(depTask schedule.Task) bool {
		key := strings.ToUpper(strings.TrimSpace(depTask.Key()))
		if key == "" || key == selfKey || checked[key] {
			return false
		}
		checked[key] = true
		return !isCrossTaskStackReady(depTask)
	}
	if ownerTaskKey, _ := parseStackBasePartRef(part.Task, part.StackBase.Part); ownerTaskKey != "" && !strings.EqualFold(ownerTaskKey, selfKey) {
		if depTask, ok := findMapTaskByKey(taskByKey, ownerTaskKey); ok && checkTask(depTask) {
			return true
		}
	}
	parentSHAs := make(map[string]bool, 1+len(part.StackBase.ExtraParents))
	if sha := strings.TrimSpace(part.StackBase.SHA); sha != "" {
		parentSHAs[sha] = true
	}
	for _, sha := range part.StackBase.ExtraParents {
		if trimmed := strings.TrimSpace(sha); trimmed != "" {
			parentSHAs[trimmed] = true
		}
	}
	if len(parentSHAs) == 0 {
		return false
	}
	for _, other := range taskByKey {
		if strings.EqualFold(other.Key(), selfKey) {
			continue
		}
		for _, pt := range other.Parts {
			if sha := strings.TrimSpace(pt.Commits[part.Repo]); sha != "" && parentSHAs[sha] {
				if checkTask(other) {
					return true
				}
			}
		}
	}
	return false
}

func isCrossTaskStackReady(task schedule.Task) bool {
	switch strings.TrimSpace(task.State) {
	case "evidence_complete":
		return true
	case "merge_due":
		return len(task.Parts) == 0 || allCoordTaskPartsAccepted(task)
	case "":
		return len(task.Parts) > 0 && allCoordTaskPartsAccepted(task)
	default:
		return false
	}
}

func allCoordTaskPartsAccepted(task schedule.Task) bool {
	if len(task.Parts) == 0 {
		return false
	}
	for _, pt := range task.Parts {
		if !strings.EqualFold(strings.TrimSpace(pt.State), "accepted") {
			return false
		}
	}
	return true
}

func stackBaseStaleInRepo(
	ctx context.Context,
	sup Supervisor,
	part schedule.Part,
	task schedule.Task,
	taskByKey map[string]schedule.Task,
) bool {
	resolver, ok := sup.(interface {
		ResolveDispatchRepo(string) (gitcheck.Repository, error)
	})
	if !ok || resolver == nil {
		return false
	}
	baseSHA := strings.TrimSpace(part.StackBase.SHA)
	if !isCommitSHA(baseSHA) {
		return false
	}
	repo, err := resolver.ResolveDispatchRepo(part.Repo)
	if err != nil || strings.TrimSpace(repo.Path) == "" {
		return false
	}
	targetBranch := firstNonEmpty(part.Branch, task.Branch, repo.Branch)
	if targetBranch == "" {
		return false
	}
	repo.Branch = targetBranch
	targetHead, err := repo.Head(ctx, targetBranch)
	if err != nil || !isCommitSHA(targetHead) {
		return false
	}
	parents := slices.Concat([]string{baseSHA}, part.StackBase.ExtraParents)
	for _, parent := range parents {
		if !isCommitSHA(parent) {
			return true
		}
		if parent == targetHead {
			continue
		}
		d := repo.CheckDivergence(ctx, targetHead, parent, parent)
		if d.Status == gitcheck.DivergenceConflict || d.Status == gitcheck.DivergenceUnverified {
			return true
		}
	}
	if len(part.Paths) > 0 && !anyParentContains(ctx, repo, targetHead, parents) {
		changed, ok := repoTargetChangedAfterParents(ctx, repo, targetHead, parents)
		if !ok {
			return true
		}
		if len(changed) > 0 {
			snap := schedule.Snapshot{
				Repos: map[string]schedule.Repo{part.Repo: {Path: repo.Path, Branch: targetBranch}},
			}
			snap.LoadRepoDerivedPaths(ctx)
			derived := snap.DerivedPathsFor(part.Repo, targetBranch)
			if len(schedule.NonDerivedOverlappingPaths(part.Paths, changed, derived)) > 0 {
				return true
			}
		}
	}
	return stackBaseMissingRequiredDep(ctx, repo, targetHead, parents, part, task, taskByKey)
}

func stackBaseMissingRequiredDep(
	ctx context.Context,
	repo gitcheck.Repository,
	targetHead string,
	parents []string,
	part schedule.Part,
	task schedule.Task,
	taskByKey map[string]schedule.Task,
) bool {
	for _, rawDep := range part.Depends {
		depTaskKey, depPartKey := parseStackBasePartRef(part.Task, rawDep)
		if depPartKey == "" {
			continue
		}
		depTask, ok := lookupTaskByKey(depTaskKey, part.Task, task, taskByKey)
		if !ok {
			continue
		}
		depPart, found := findTaskPartSpec(depTask, depPartKey)
		if !found {
			continue
		}
		depSHA := strings.TrimSpace(depPart.Commits[part.Repo])
		if !isCommitSHA(depSHA) {
			continue
		}
		if repo.Contains(ctx, depSHA, targetHead) {
			continue
		}
		if !anyParentContains(ctx, repo, depSHA, parents) {
			return true
		}
	}
	return false
}

func anyParentContains(ctx context.Context, repo gitcheck.Repository, ancestor string, parents []string) bool {
	for _, parent := range parents {
		if parent == ancestor || repo.Contains(ctx, ancestor, parent) {
			return true
		}
	}
	return false
}

func repoTargetChangedAfterParents(ctx context.Context, repo gitcheck.Repository, targetHead string, parents []string) ([]string, bool) {
	gitRepo := gitcmd.Repo{Path: repo.Path}
	var common []string
	for i, parent := range parents {
		mb, err := gitRepo.MergeBase(ctx, targetHead, parent)
		if err != nil || mb == "" {
			return nil, false
		}
		if mb == targetHead {
			return nil, true
		}
		changed, err := repo.CommitChangedPaths(ctx, mb, targetHead)
		if err != nil {
			return nil, false
		}
		if i == 0 {
			common = changed
		} else {
			common = intersectSortedPaths(common, changed)
		}
		if len(common) == 0 {
			return nil, true
		}
	}
	return common, true
}

func intersectSortedPaths(a, b []string) []string {
	var out []string
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch strings.Compare(a[i], b[j]) {
		case 0:
			out = append(out, a[i])
			i++
			j++
		case -1:
			i++
		default:
			j++
		}
	}
	return out
}

func parseStackBasePartRef(defaultTaskKey, raw string) (taskKey, partKey string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ""
	}
	if left, right, ok := strings.Cut(trimmed, ":"); ok {
		return strings.TrimSpace(left), strings.TrimSpace(right)
	}
	if strings.HasPrefix(strings.ToUpper(trimmed), "R") {
		return strings.TrimSpace(defaultTaskKey), trimmed
	}
	return trimmed, ""
}

func lookupTaskByKey(wantKey, selfTaskKey string, selfTask schedule.Task, taskByKey map[string]schedule.Task) (schedule.Task, bool) {
	if t, ok := findMapTaskByKey(taskByKey, wantKey); ok {
		return t, true
	}
	if strings.EqualFold(strings.TrimSpace(wantKey), strings.TrimSpace(selfTaskKey)) && len(selfTask.Parts) > 0 {
		return selfTask, true
	}
	return schedule.Task{}, false
}

func findMapTaskByKey(taskByKey map[string]schedule.Task, wantKey string) (schedule.Task, bool) {
	if len(taskByKey) == 0 {
		return schedule.Task{}, false
	}
	if t, ok := taskByKey[wantKey]; ok {
		return t, true
	}
	for k, t := range taskByKey {
		if strings.EqualFold(strings.TrimSpace(k), strings.TrimSpace(wantKey)) {
			return t, true
		}
	}
	return schedule.Task{}, false
}

func findTaskPartSpec(task schedule.Task, partKey string) (schedule.PartSpec, bool) {
	for _, pt := range task.Parts {
		if strings.EqualFold(strings.TrimSpace(pt.Key), strings.TrimSpace(partKey)) {
			return pt, true
		}
	}
	return schedule.PartSpec{}, false
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
