package schedule

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"vernier/internal/gitcheck"
)

type stackCandidate struct {
	task               Task
	part               PartSpec
	sha                string
	order              int
	verified, sameTask bool
}

func (c stackCandidate) id() string { return c.task.Key() + ":" + c.part.Key }

func (c stackCandidate) label() string {
	if c.sameTask {
		return c.part.Key
	}
	return c.id()
}

type taskStackState struct {
	group        *pendingGroup
	probes       *stackProbes
	repo         gitcheck.Repository
	targetHead   string
	siblings     []stackCandidate
	effPaths     map[string][]string
	branchHead   map[string]string
	contains     map[[2]string]bool
	diamondByKey map[string]stackCandidate
}

// StackBaseForPart returns the accepted, unmerged sibling tips to use as p's
// worktree base, or nil when no stack base is available.
func StackBaseForPart(ctx context.Context, s Snapshot, t Task, p PartSpec) *StackBase {
	if t.Repo == "" {
		return nil
	}
	if s.Repos[t.Repo].Path == "" {
		return offlineStackBaseForPart(t, p)
	}
	st := buildTaskStackState(ctx, s, t, nil, nil)
	return stackBaseForPartWithState(ctx, s, t, p, st)
}

func buildTaskStackState(ctx context.Context, s Snapshot, t Task, headCache TargetHeadCache, group *pendingGroup) *taskStackState {
	if t.Repo == "" || s.Repos[t.Repo].Path == "" {
		return nil
	}
	r := gitcheck.Repository{Key: t.Repo, Path: s.Repos[t.Repo].Path, Branch: t.Branch}
	targetHead := ResolveTargetHead(ctx, s, t, headCache)
	if group != nil && taskInSnapshot(s, t) {
		return group.cachedTaskStackState(ctx, r, targetHead, s, t)
	}
	siblings := collectUnmergedAcceptedParts(ctx, r, targetHead, s, t, nil)
	if len(siblings) == 0 {
		return nil
	}
	if group == nil {
		group = &pendingGroup{accepted: buildAcceptedCommitMap(s, t), diffCache: map[diffCacheKey]diffCacheEntry{}}
	}
	group.verifyStackCandidatesWithHead(ctx, r, t.Branch, targetHead, siblings)
	return &taskStackState{
		group: group, probes: group.probes, repo: r, targetHead: targetHead, siblings: siblings,
		effPaths: map[string][]string{}, branchHead: map[string]string{}, contains: map[[2]string]bool{},
	}
}

func stackBaseForPartWithState(ctx context.Context, s Snapshot, t Task, p PartSpec, st *taskStackState) *StackBase {
	if t.Repo == "" {
		return nil
	}
	if s.Repos[t.Repo].Path == "" {
		return offlineStackBaseForPart(t, p)
	}
	if st == nil || len(st.siblings) == 0 {
		return nil
	}
	siblings := make([]stackCandidate, 0, len(st.siblings))
	for _, cand := range st.siblings {
		if !cand.sameTask || cand.part.Key != p.Key {
			siblings = append(siblings, cand)
		}
	}
	if len(siblings) == 0 {
		return nil
	}
	deps := transitivePartDeps(s, t, p)
	requiredSet, requiredList := collectRequiredStackSiblingsCached(ctx, st, s, t, p, siblings, deps)
	allowed := filterAllowedStackCandidates(t, p, siblings, deps)
	best := selectBestStackCandidate(ctx, st, p, allowed, requiredSet, requiredList)
	if best == nil {
		return ensureFreshStackBaseAgainstTarget(ctx, st, s, t, p, buildAllowedStackBaseDiamond(ctx, st, t, p, requiredList, deps))
	}
	return ensureFreshStackBaseAgainstTarget(ctx, st, s, t, p, buildStackBaseCandidateCached(ctx, st, t, p, best.task, best.part, best.label(), true))
}

func offlineStackBaseForPart(t Task, p PartSpec) *StackBase {
	var bestPart *PartSpec
	bestScore := -1
	bestOrder := -1
	for i := range t.Parts {
		other := t.Parts[i]
		if other.Key == p.Key || other.State != "accepted" {
			continue
		}
		sha := other.Commits[t.Repo]
		if sha == "" || !slices.Contains(other.Due, t.Repo) {
			continue
		}
		score := offlineSiblingScore(t, p, other)
		if score == 0 {
			continue
		}
		ord := PartOrder(other.Key)
		if score > bestScore || (score == bestScore && ord > bestOrder) {
			cp := other
			bestPart = &cp
			bestScore = score
			bestOrder = ord
		}
	}
	if bestPart == nil {
		return nil
	}
	return buildStackBase(t, p, *bestPart)
}

func offlineSiblingScore(t Task, p, other PartSpec) int {
	switch {
	case partDependsOn(t, p, other.Key):
		return 3
	case len(p.Paths) > 0 && len(other.Paths) > 0 && gitcheck.ScopesOverlap(p.Paths, other.Paths):
		return 2
	case PartOrder(other.Key) < PartOrder(p.Key):
		return 1
	default:
		return 0
	}
}

func forEachApprovedBranchTask(s Snapshot, t Task, fn func(Task)) {
	seenCurrent := false
	for _, task := range s.Tasks {
		if task.Verdict != "approve" {
			continue
		}
		if task.Key() == t.Key() {
			seenCurrent = true
		}
		if task.Repo == t.Repo && task.Branch == t.Branch {
			fn(task)
		}
	}
	if !seenCurrent && (t.Verdict == "" || t.Verdict == "approve") {
		fn(t)
	}
}

func buildAcceptedCommitMap(s Snapshot, t Task) map[string]bool {
	accepted := map[string]bool{}
	forEachApprovedBranchTask(s, t, func(task Task) {
		for _, part := range task.Parts {
			sha := part.Commits[t.Repo]
			if (part.State != "review" && part.State != "accepted") || sha == "" || !slices.Contains(part.Due, t.Repo) {
				continue
			}
			if _, seen := accepted[sha]; !seen || part.State == "review" {
				accepted[sha] = part.State == "accepted"
			}
		}
	})
	return accepted
}

func collectUnmergedAcceptedParts(ctx context.Context, r gitcheck.Repository, targetHead string, s Snapshot, t Task, mergedCache map[string]bool) []stackCandidate {
	var siblings []stackCandidate
	if mergedCache == nil {
		mergedCache = map[string]bool{}
	}
	isMerged := func(sha string) bool {
		if merged, ok := mergedCache[sha]; ok {
			return merged
		}
		merged := false
		if targetHead != "" {
			merged = r.Contains(ctx, sha, targetHead)
		} else if _, err := r.Verify(ctx, sha); err == nil {
			merged = true
		}
		if ctx.Err() == nil {
			mergedCache[sha] = merged
		}
		return merged
	}
	prewarmMergedCache(ctx, r, targetHead, s, t, mergedCache)
	forEachApprovedBranchTask(s, t, func(task Task) {
		same := task.Key() == t.Key()
		for i := range task.Parts {
			other := task.Parts[i]
			sha := other.Commits[t.Repo]
			if other.State != "accepted" || sha == "" || !slices.Contains(other.Due, t.Repo) || isMerged(sha) {
				continue
			}
			siblings = append(siblings, stackCandidate{task: task, part: other, sha: sha, order: PartOrder(other.Key), sameTask: same})
		}
	})
	return siblings
}

func (g *pendingGroup) verifyStackCandidatesWithHead(ctx context.Context, r gitcheck.Repository, branch, targetHead string, siblings []stackCandidate) {
	if targetHead == "" && branch != "" {
		if h, err := r.Head(ctx, branch); err == nil {
			targetHead = h
		}
	}
	g.prewarmLineageCache(ctx, r, targetHead, siblings)
	for i := range siblings {
		sha := siblings[i].sha
		if targetHead != "" {
			siblings[i].verified = g.verifyLineageCached(ctx, r, targetHead, sha)
		} else if branch == "" {
			siblings[i].verified = g.accepted[sha] && r.CheckCommit(ctx, sha) == nil
		}
	}
}

func collectRequiredStackSiblingsCached(ctx context.Context, st *taskStackState, s Snapshot, t Task, p PartSpec, siblings []stackCandidate, deps map[string]bool) (map[string]bool, []stackCandidate) {
	derived := s.derivedPathsForBranch(t.Repo, t.Branch, nil)
	requiredSet := make(map[string]bool, len(siblings))
	var requiredList []stackCandidate
	prewarmSiblingDiffCache(ctx, st, p, siblings, deps)
	for _, cand := range siblings {
		candKey := strings.ToUpper(cand.id())
		needed := deps[candKey]
		if !needed && len(p.Paths) > 0 {
			cacheKey := candKey + ":" + cand.sha
			effPaths, ok := st.effPaths[cacheKey]
			if !ok {
				_, base := PartReviewCheckout(cand.task, cand.part, cand.sha)
				effPaths = st.group.cachedCommitPaths(ctx, st.repo, base, cand.sha, cand.part.Paths)
				if ctx.Err() == nil {
					st.effPaths[cacheKey] = effPaths
				}
			}
			needed = len(NonDerivedOverlappingPaths(p.Paths, effPaths, derived)) > 0
		}
		if needed {
			requiredSet[candKey] = true
			requiredList = append(requiredList, cand)
		}
	}
	return requiredSet, requiredList
}

func compareStackCandidates(a, b stackCandidate) int {
	if a.sameTask != b.sameTask {
		if a.sameTask {
			return -1
		}
		return 1
	}
	if a.order != b.order {
		return b.order - a.order
	}
	if cmp := strings.Compare(a.id(), b.id()); cmp != 0 {
		return cmp
	}
	return strings.Compare(a.sha, b.sha)
}

func selectBestStackCandidate(ctx context.Context, st *taskStackState, p PartSpec, siblings []stackCandidate, requiredSet map[string]bool, requiredList []stackCandidate) *stackCandidate {
	if len(requiredList) == 0 {
		return selectLowerOrderCandidate(p, siblings)
	}
	var best *stackCandidate
	bestInRequired := false
	for i := range siblings {
		cand := &siblings[i]
		if !cand.verified || !candidateCoversAll(ctx, st, cand.sha, requiredList) {
			continue
		}
		inReq := requiredSet[strings.ToUpper(cand.id())]
		if best == nil || (inReq && !bestInRequired) || (inReq == bestInRequired && compareStackCandidates(*cand, *best) < 0) {
			best = cand
			bestInRequired = inReq
		}
	}
	return best
}

func selectLowerOrderCandidate(p PartSpec, siblings []stackCandidate) *stackCandidate {
	pOrder := PartOrder(p.Key)
	var best *stackCandidate
	for i := range siblings {
		cand := &siblings[i]
		if !cand.sameTask || !cand.verified || cand.order >= pOrder {
			continue
		}
		if best == nil || cand.order > best.order {
			best = cand
		}
	}
	return best
}

func buildStackBaseDiamond(ctx context.Context, st *taskStackState, t Task, p PartSpec, required []stackCandidate) *StackBase {
	if len(required) < 2 || st.targetHead == "" {
		return nil
	}
	if !slices.ContainsFunc(required, func(c stackCandidate) bool { return !c.sameTask }) {
		return buildDiamondStackBase(ctx, st, t, p, required)
	}
	ordered := slices.Clone(required)
	slices.SortFunc(ordered, compareStackCandidates)
	cands := make([]stackCandidate, 0, len(ordered))
	byKey := make(map[string]stackCandidate, len(ordered))
	deps := make([]string, 0, len(ordered))
	selfKey := strings.ToUpper(p.Key)
	nextNum := 1
	for i, orig := range ordered {
		for fmt.Sprintf("R%d", nextNum) == selfKey {
			nextNum++
		}
		if nextNum > 99 {
			return nil
		}
		synthKey := fmt.Sprintf("R%d", nextNum)
		nextNum++
		c := orig
		c.part.Key = synthKey
		c.order = len(ordered) - i
		cands = append(cands, c)
		byKey[synthKey] = orig
		deps = append(deps, synthKey)
	}
	pCopy := p
	pCopy.Depends = deps
	st.diamondByKey = byKey
	defer func() { st.diamondByKey = nil }()
	return buildDiamondStackBase(ctx, st, t, pCopy, cands)
}

func candidateCoversAll(ctx context.Context, st *taskStackState, candSHA string, required []stackCandidate) bool {
	for _, req := range required {
		if !st.containsCommit(ctx, req.sha, candSHA) {
			return false
		}
	}
	return true
}

func (st *taskStackState) containsCommit(ctx context.Context, ancestor, tip string) bool {
	if ancestor == tip {
		return true
	}
	key := [2]string{ancestor, tip}
	ok, cached := st.contains[key]
	if !cached {
		if ok = st.repo.Contains(ctx, ancestor, tip); ctx.Err() == nil {
			st.contains[key] = ok
		}
	}
	return ok
}

func buildStackBaseOnlineCached(ctx context.Context, st *taskStackState, t Task, p, bestPart PartSpec, useBranchRef bool) *StackBase {
	ownerTask, partLabel := t, bestPart.Key
	if orig, ok := st.diamondByKey[bestPart.Key]; ok {
		ownerTask, bestPart, partLabel = orig.task, orig.part, orig.label()
	}
	return buildStackBaseCandidateCached(ctx, st, t, p, ownerTask, bestPart, partLabel, useBranchRef)
}

func buildStackBaseCandidateCached(ctx context.Context, st *taskStackState, t Task, p PartSpec, ownerTask Task, bestPart PartSpec, partLabel string, useBranchRef bool) *StackBase {
	sha := bestPart.Commits[t.Repo]
	branch, _ := PartReviewCheckout(ownerTask, bestPart, sha)
	verifiedBranch := ""
	if branch != "" {
		head, ok := st.branchHead[branch]
		if !ok {
			if head, _ = st.repo.Head(ctx, branch); ctx.Err() == nil {
				st.branchHead[branch] = head
			}
		}
		if head == sha {
			verifiedBranch = branch
		}
	}
	return formatStackBase(t, p, partLabel, sha, verifiedBranch, useBranchRef)
}

func buildStackBase(t Task, p, bestPart PartSpec) *StackBase {
	sha := bestPart.Commits[t.Repo]
	branch, _ := PartReviewCheckout(t, bestPart, sha)
	return formatStackBase(t, p, bestPart.Key, sha, branch, false)
}

func formatStackBase(t Task, p PartSpec, partKey, sha, branch string, useBranchRef bool) *StackBase {
	ref := sha
	if useBranchRef && branch != "" {
		ref = branch
	}
	if ref == "" {
		ref = branch
	}
	slug := strings.ToLower(t.Key() + "-" + p.Key)
	cmd := fmt.Sprintf("git worktree add -b feat/%s .worktrees/%s %s", slug, slug, ref)
	shortSHA := sha
	if len(shortSHA) > 7 {
		shortSHA = shortSHA[:7]
	}
	hint := fmt.Sprintf("Создайте стекированный worktree для %s от принятой части %s (%s): %s", p.Key, partKey, shortSHA, cmd)
	if branch != "" {
		hint = fmt.Sprintf("Создайте стекированный worktree для %s от принятой части %s (ветка %s, %s): %s", p.Key, partKey, branch, shortSHA, cmd)
	}
	return &StackBase{Part: partKey, Branch: branch, SHA: sha, Command: cmd, Hint: hint}
}

func partDependsOn(t Task, p PartSpec, otherKey string) bool {
	wantTaskPart := strings.ToUpper(t.Key() + ":" + otherKey)
	wantKey := strings.ToUpper(otherKey)
	for _, raw := range p.Depends {
		dep := strings.ToUpper(strings.TrimSpace(raw))
		if dep == wantKey || dep == wantTaskPart {
			return true
		}
	}
	return false
}

func transitiveSameTaskDeps(t Task, p PartSpec) map[string]bool {
	visited := map[string]bool{}
	prefix := strings.ToUpper(t.Key()) + ":"
	for id := range transitivePartDeps(Snapshot{}, t, p) {
		if partKey, ok := strings.CutPrefix(id, prefix); ok {
			visited[partKey] = true
		}
	}
	return visited
}

func transitivePartDeps(s Snapshot, t Task, p PartSpec) map[string]bool {
	visited := map[string]bool{}
	if len(p.Depends) == 0 {
		return visited
	}
	tasksByKey := make(map[string]Task, len(s.Tasks)+1)
	for _, task := range s.Tasks {
		tasksByKey[strings.ToUpper(task.Key())] = task
	}
	tasksByKey[strings.ToUpper(t.Key())] = t
	selfID := strings.ToUpper(t.Key() + ":" + p.Key)
	type node struct {
		task Task
		part PartSpec
	}
	enqueue := func(queue *[]node, target Task, partKey string) {
		id := strings.ToUpper(target.Key() + ":" + partKey)
		if id == selfID || visited[id] {
			return
		}
		visited[id] = true
		for _, pt := range target.Parts {
			if strings.EqualFold(pt.Key, partKey) {
				*queue = append(*queue, node{task: target, part: pt})
				return
			}
		}
	}
	queue := []node{{task: t, part: p}}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for _, raw := range curr.part.Depends {
			dep := strings.ToUpper(strings.TrimSpace(raw))
			switch {
			case partKeyPattern.MatchString(dep):
				enqueue(&queue, curr.task, dep)
			case taskPartKeyPattern.MatchString(dep):
				tKey, pKey, _ := strings.Cut(dep, ":")
				if target, ok := tasksByKey[tKey]; ok {
					enqueue(&queue, target, pKey)
				} else if dep != selfID {
					visited[dep] = true
				}
			case taskKeyPattern.MatchString(dep):
				if target, ok := tasksByKey[dep]; ok {
					for _, pt := range target.Parts {
						enqueue(&queue, target, pt.Key)
					}
				}
			}
		}
	}
	return visited
}

type stackBaseChecker struct {
	repo               gitcheck.Repository
	group              *pendingGroup
	stackBase          *StackBase
	parents            []string
	targetHead         string
	checked, lineageOK bool
}

func (c *stackBaseChecker) covers(ctx context.Context, sha string) bool {
	if c.stackBase == nil || c.stackBase.SHA == "" || c.repo.Path == "" {
		return false
	}
	if !c.checked {
		c.checked = true
		head := ""
		if c.group != nil && c.group.stackCacheReady {
			head = c.group.stackCacheTargetHead
		}
		if head == "" {
			head, _ = c.repo.Head(ctx, c.repo.Branch)
		}
		if head != "" {
			c.targetHead = head
			c.parents = slices.Concat([]string{c.stackBase.SHA}, c.stackBase.ExtraParents)
			c.lineageOK = c.verifyBase(ctx)
		}
	}
	if !c.lineageOK {
		return false
	}
	for _, parent := range c.parents {
		outside, err := c.repo.PendingOutside(ctx, sha, c.targetHead, parent)
		if err == nil && !outside {
			return true
		}
	}
	return false
}

func (c *stackBaseChecker) verifyBase(ctx context.Context) bool {
	for _, sha := range c.parents {
		if !c.group.verifyLineageCached(ctx, c.repo, c.targetHead, sha) {
			return false
		}
	}
	return len(c.stackBase.ExtraParents) == 0 || c.group.probes.diamondStackClean(ctx, c.repo, c.targetHead, c.stackBase)
}

func checkAcceptedPending(ctx context.Context, g *pendingGroup, s Snapshot, t Task, p PartSpec, res pendingResult, deps map[string]bool, stackBase *StackBase, sbCheck *stackBaseChecker, workingCopy WorkingCopyFunc, derived []string) *Reason {
	o := res.owner
	comparePaths := g.effectivePaths(ctx, s, t, res)
	paths := NonDerivedOverlappingPaths(p.Paths, comparePaths, derived)
	isDep := deps[strings.ToUpper(o.Task+":"+o.Part)]
	if len(paths) == 0 && !isDep {
		return nil
	}
	if s.Repos[t.Repo].Path == "" && o.Task == t.Key() && stackBase != nil && stackBase.SHA == o.SHA {
		return nil
	}
	if sbCheck.covers(ctx, o.SHA) {
		return nil
	}
	if g.check == nil {
		g.check = g.probe(ctx, s, t, workingCopy)
	}
	outside, err := g.check(o.SHA)
	if !outside && err == nil {
		return nil
	}
	return pendingBlockerReason(t, o, paths, res.state, err)
}

func pendingBlockerReason(t Task, o Owner, paths []string, state string, err error) *Reason {
	reason := &Reason{Code: "pending_result", Owner: &o, Paths: paths, Status: state, Next: "wait_merge"}
	action := "Дождитесь включения в " + t.Branch + " или проверьте принятую основу."
	if state == "review" {
		reason.Next = "wait_review"
		action = "Дождитесь решения по результату."
	}
	if err != nil {
		reason.Code = "git_unverified"
		reason.Next = "check_git"
		action = "Проверьте основу запуска в Git. " + err.Error()
	}
	if len(paths) > 0 {
		reason.Message = fmt.Sprintf("Пересечение с %s %s (%.7s). Общие пути: %s. %s", o.Task, o.Part, o.SHA, strings.Join(paths, ", "), action)
	} else {
		reason.Message = fmt.Sprintf("Зависимость %s %s (%.7s) не входит в общую принятую основу. %s", o.Task, o.Part, o.SHA, action)
	}
	return reason
}
