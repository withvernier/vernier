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
// its stack base is stale relative to the target branch or dependencies,
// contains an accepted part of an unfinished unrelated foreign task
// (state != "merge_due") without an explicit dependency (Depends), or when a
// returned part would be re-dispatched onto an unfinished cross-task dependency
// before that dependency becomes merge-ready or merges into main.
func (c Dispatcher) stackDispatchBlocked(
	ctx context.Context, sup Supervisor, part schedule.Part, task schedule.Task, taskByKey map[string]schedule.Task,
) bool {
	if coordinator.IsPlanDispatch(part.Part) || part.StackBase == nil {
		return false
	}
	if stackBaseInvalidInTasks(part, task, taskByKey) || hasDisallowedCrossTaskStackBase(ctx, sup, part, task, taskByKey) {
		return true
	}
	if isReturnedStackedPart(part, task) && hasIncompleteCrossTaskStackBase(ctx, sup, part, task, taskByKey) {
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

func hasDisallowedCrossTaskStackBase(
	ctx context.Context, sup Supervisor, part schedule.Part, task schedule.Task, taskByKey map[string]schedule.Task,
) bool {
	if len(taskByKey) == 0 || part.StackBase == nil {
		return false
	}
	repo, targetHead := resolveStackGateRepoTargetHead(ctx, sup, part, task)
	_, ok := sanitizeStackBaseWithHead(ctx, repo, targetHead, part, task, taskByKey, part.StackBase, false)
	return !ok
}

func sanitizeStackBaseForPart(
	ctx context.Context, repo gitcheck.Repository, part schedule.Part, task schedule.Task,
	taskByKey map[string]schedule.Task, sb *schedule.StackBase,
) (*schedule.StackBase, bool) {
	if sb == nil {
		return nil, false
	}
	if part.Repo == "" {
		part.Repo = firstNonEmpty(task.Repo, repo.Key)
	}
	if part.Task == "" {
		part.Task = task.Key()
	}
	if len(taskByKey) == 0 {
		return sb, true
	}
	targetHead := resolveRepoTargetHead(ctx, repo, part, task)
	return sanitizeStackBaseWithHead(ctx, repo, targetHead, part, task, taskByKey, sb, true)
}

func sanitizeStackBaseWithHead(
	ctx context.Context, repo gitcheck.Repository, targetHead string, part schedule.Part, task schedule.Task,
	taskByKey map[string]schedule.Task, sb *schedule.StackBase, dropDisallowedExtras bool,
) (*schedule.StackBase, bool) {
	part.Task = firstNonEmpty(part.Task, task.Key())
	deps := collectAllowedCrossTaskPartDeps(part, task, taskByKey)
	if stackParentCarriesDisallowedForeignPart(ctx, repo, targetHead, sb.Part, sb.SHA, part, deps, taskByKey) {
		return nil, false
	}
	if len(sb.ExtraParents) == 0 {
		return sb, true
	}
	var kept []string
	dropped := false
	for _, extra := range sb.ExtraParents {
		if stackParentCarriesDisallowedForeignPart(ctx, repo, targetHead, "", extra, part, deps, taskByKey) {
			if !dropDisallowedExtras {
				return nil, false
			}
			dropped = true
			continue
		}
		kept = append(kept, extra)
	}
	if !dropped {
		return sb, true
	}
	out := *sb
	out.ExtraParents = kept
	return &out, true
}

func stackParentCarriesDisallowedForeignPart(
	ctx context.Context, repo gitcheck.Repository, targetHead, parentPartRef, parentSHA string,
	part schedule.Part, allowedDeps map[string]bool, taskByKey map[string]schedule.Task,
) bool {
	selfKey := strings.ToUpper(strings.TrimSpace(part.Task))
	if ownerTaskKey, ownerPartKey := parseStackBasePartRef(part.Task, parentPartRef); ownerTaskKey != "" && !strings.EqualFold(ownerTaskKey, selfKey) {
		if depTask, ok := findMapTaskByKey(taskByKey, ownerTaskKey); ok && !isCrossTaskStackReady(depTask) {
			if allowedDeps == nil || !crossTaskPartExplicitlyAllowed(depTask, ownerPartKey, allowedDeps) {
				return true
			}
		}
	}
	sha := strings.TrimSpace(parentSHA)
	if sha == "" {
		return false
	}
	canCheckGit := strings.TrimSpace(repo.Path) != "" && isCommitSHA(sha)
	for _, other := range taskByKey {
		otherKey := strings.ToUpper(strings.TrimSpace(other.Key()))
		if otherKey == "" || otherKey == selfKey || isCrossTaskStackReady(other) {
			continue
		}
		if foreignTaskMatchedByParent(ctx, repo, targetHead, sha, canCheckGit, part.Repo, other, allowedDeps) {
			return true
		}
	}
	return false
}

func foreignTaskMatchedByParent(
	ctx context.Context, repo gitcheck.Repository, targetHead, parentSHA string,
	canCheckGit bool, repoKey string, other schedule.Task, allowedDeps map[string]bool,
) bool {
	for _, pt := range other.Parts {
		ptSHA := strings.TrimSpace(pt.Commits[repoKey])
		if ptSHA == "" || (allowedDeps != nil && crossTaskPartExplicitlyAllowed(other, pt.Key, allowedDeps)) {
			continue
		}
		if canCheckGit && isCommitSHA(targetHead) && isCommitSHA(ptSHA) && repo.Contains(ctx, ptSHA, targetHead) {
			continue
		}
		if ptSHA == parentSHA || (canCheckGit && isCommitSHA(ptSHA) && repo.Contains(ctx, ptSHA, parentSHA)) {
			return true
		}
	}
	return false
}

func crossTaskPartExplicitlyAllowed(other schedule.Task, partKey string, allowedDeps map[string]bool) bool {
	taskKey := strings.ToUpper(strings.TrimSpace(other.Key()))
	if taskKey == "" {
		return false
	}
	if allowedDeps[taskKey] {
		return true
	}
	trimmedPart := strings.ToUpper(strings.TrimSpace(partKey))
	return trimmedPart != "" && allowedDeps[taskKey+":"+trimmedPart]
}

type depQueueItem struct {
	taskKey string
	depends []string
}

func collectAllowedCrossTaskPartDeps(part schedule.Part, selfTask schedule.Task, taskByKey map[string]schedule.Task) map[string]bool {
	allowed := make(map[string]bool)
	selfKey := strings.ToUpper(strings.TrimSpace(firstNonEmpty(part.Task, selfTask.Key())))
	if len(selfTask.Parts) == 0 && selfKey != "" {
		if found, ok := findMapTaskByKey(taskByKey, selfKey); ok {
			selfTask = found
		}
	}
	seedDepends := slices.Clone(part.Depends)
	if selfSpec, ok := findTaskPartSpec(selfTask, part.Part); ok && len(selfSpec.Depends) > 0 {
		seedDepends = append(seedDepends, selfSpec.Depends...)
	}
	visited := map[string]bool{}
	if selfKey != "" && strings.TrimSpace(part.Part) != "" {
		visited[selfKey+":"+strings.ToUpper(strings.TrimSpace(part.Part))] = true
	}
	queue := []depQueueItem{{taskKey: selfKey, depends: seedDepends}}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for _, raw := range curr.depends {
			expandAllowedCrossTaskDep(curr.taskKey, raw, selfKey, selfTask, taskByKey, allowed, visited, &queue)
		}
	}
	return allowed
}

func expandAllowedCrossTaskDep(
	currTaskKey, rawDep, selfKey string, selfTask schedule.Task, taskByKey map[string]schedule.Task,
	allowed, visited map[string]bool, queue *[]depQueueItem,
) {
	depTaskKey, depPartKey := parseStackBasePartRef(currTaskKey, rawDep)
	tKey := strings.ToUpper(strings.TrimSpace(depTaskKey))
	pKey := strings.ToUpper(strings.TrimSpace(depPartKey))
	if tKey == "" {
		return
	}
	if pKey == "" {
		if tKey != selfKey {
			allowed[tKey] = true
		}
		depTask, ok := lookupTaskByKey(tKey, selfKey, selfTask, taskByKey)
		if !ok {
			return
		}
		for _, pt := range depTask.Parts {
			id := tKey + ":" + strings.ToUpper(strings.TrimSpace(pt.Key))
			if tKey != selfKey {
				allowed[id] = true
			}
			if !visited[id] {
				visited[id] = true
				*queue = append(*queue, depQueueItem{taskKey: tKey, depends: pt.Depends})
			}
		}
		return
	}
	id := tKey + ":" + pKey
	if tKey != selfKey {
		allowed[id] = true
	}
	if visited[id] {
		return
	}
	visited[id] = true
	if depTask, ok := lookupTaskByKey(tKey, selfKey, selfTask, taskByKey); ok {
		if depPart, found := findTaskPartSpec(depTask, pKey); found && len(depPart.Depends) > 0 {
			*queue = append(*queue, depQueueItem{taskKey: tKey, depends: depPart.Depends})
		}
	}
}

func resolveStackGateRepoTargetHead(ctx context.Context, sup Supervisor, part schedule.Part, task schedule.Task) (gitcheck.Repository, string) {
	resolver, ok := sup.(interface {
		ResolveDispatchRepo(string) (gitcheck.Repository, error)
	})
	if !ok || resolver == nil {
		return gitcheck.Repository{}, ""
	}
	repo, err := resolver.ResolveDispatchRepo(part.Repo)
	if err != nil || strings.TrimSpace(repo.Path) == "" {
		return gitcheck.Repository{}, ""
	}
	if targetBranch := firstNonEmpty(part.Branch, task.Branch, repo.Branch); targetBranch != "" {
		repo.Branch = targetBranch
	}
	return repo, resolveRepoTargetHead(ctx, repo, part, task)
}

func resolveRepoTargetHead(ctx context.Context, repo gitcheck.Repository, part schedule.Part, task schedule.Task) string {
	if strings.TrimSpace(repo.Path) == "" {
		return ""
	}
	targetBranch := firstNonEmpty(part.Branch, task.Branch, repo.Branch)
	if targetBranch == "" {
		return ""
	}
	head, err := repo.Head(ctx, targetBranch)
	if err != nil || !isCommitSHA(head) {
		return ""
	}
	return head
}

func hasIncompleteCrossTaskStackBase(
	ctx context.Context, sup Supervisor, part schedule.Part, task schedule.Task, taskByKey map[string]schedule.Task,
) bool {
	if len(taskByKey) == 0 || part.StackBase == nil {
		return false
	}
	repo, targetHead := resolveStackGateRepoTargetHead(ctx, sup, part, task)
	if stackParentCarriesDisallowedForeignPart(ctx, repo, targetHead, part.StackBase.Part, part.StackBase.SHA, part, nil, taskByKey) {
		return true
	}
	for _, sha := range part.StackBase.ExtraParents {
		if stackParentCarriesDisallowedForeignPart(ctx, repo, targetHead, "", sha, part, nil, taskByKey) {
			return true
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
