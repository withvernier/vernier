package schedule

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"vernier/internal/gitcheck"
)

type stackCandidate struct {
	part     PartSpec
	sha      string
	order    int
	verified bool
}

type taskStackState struct {
	repo       gitcheck.Repository
	targetHead string
	siblings   []stackCandidate
	effPaths   map[string][]string
	branchHead map[string]string
	contains   map[[2]string]bool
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

func buildTaskStackState(ctx context.Context, s Snapshot, t Task, headCache TargetHeadCache, acceptedByTarget map[pendingTarget]map[string]bool) *taskStackState {
	if t.Repo == "" {
		return nil
	}
	repoPath := s.Repos[t.Repo].Path
	if repoPath == "" {
		return nil
	}
	r := gitcheck.Repository{Key: t.Repo, Path: repoPath, Branch: t.Branch}
	targetHead := ResolveTargetHead(ctx, s, t, headCache)
	siblings := collectUnmergedAcceptedParts(ctx, r, targetHead, t)
	if len(siblings) == 0 {
		return nil
	}
	key := pendingTarget{t.Repo, t.Branch}
	var acceptedMap map[string]bool
	if acceptedByTarget != nil {
		acceptedMap = acceptedByTarget[key]
	}
	if acceptedMap == nil {
		acceptedMap = buildAcceptedCommitMap(s, t)
		if acceptedByTarget != nil {
			acceptedByTarget[key] = acceptedMap
		}
	}
	verifyStackCandidatesWithHead(ctx, r, t.Branch, targetHead, acceptedMap, siblings)
	return &taskStackState{
		repo:       r,
		targetHead: targetHead,
		siblings:   siblings,
		effPaths:   map[string][]string{},
		branchHead: map[string]string{},
		contains:   map[[2]string]bool{},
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
		if cand.part.Key != p.Key {
			siblings = append(siblings, cand)
		}
	}
	if len(siblings) == 0 {
		return nil
	}
	requiredSet, requiredList := collectRequiredStackSiblingsCached(ctx, st, s, t, p, siblings)
	best := selectBestStackCandidate(ctx, st, p, siblings, requiredSet, requiredList)
	if best == nil {
		return buildDiamondStackBase(ctx, st, t, p, requiredList)
	}
	return buildStackBaseOnlineCached(ctx, st, t, p, best.part, true)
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
	if partDependsOn(t, p, other.Key) {
		return 3
	}
	if len(p.Paths) > 0 && len(other.Paths) > 0 && gitcheck.ScopesOverlap(p.Paths, other.Paths) {
		return 2
	}
	if PartOrder(other.Key) < PartOrder(p.Key) {
		return 1
	}
	return 0
}

func buildAcceptedCommitMap(s Snapshot, t Task) map[string]bool {
	accepted := map[string]bool{}
	addTask := func(task Task) {
		if task.Repo != t.Repo || task.Branch != t.Branch {
			return
		}
		for _, part := range task.Parts {
			sha := part.Commits[t.Repo]
			if (part.State != "review" && part.State != "accepted") || sha == "" || !slices.Contains(part.Due, t.Repo) {
				continue
			}
			if _, seen := accepted[sha]; !seen || part.State == "review" {
				accepted[sha] = part.State == "accepted"
			}
		}
	}
	seenCurrent := false
	for _, task := range s.Tasks {
		if task.Verdict != "approve" {
			continue
		}
		if task.Key() == t.Key() {
			seenCurrent = true
		}
		addTask(task)
	}
	if !seenCurrent && (t.Verdict == "" || t.Verdict == "approve") {
		addTask(t)
	}
	return accepted
}

func collectUnmergedAcceptedParts(ctx context.Context, r gitcheck.Repository, targetHead string, t Task) []stackCandidate {
	var siblings []stackCandidate
	for i := range t.Parts {
		other := t.Parts[i]
		if other.State != "accepted" {
			continue
		}
		sha := other.Commits[t.Repo]
		if sha == "" || !slices.Contains(other.Due, t.Repo) {
			continue
		}
		if targetHead != "" {
			if r.Contains(ctx, sha, targetHead) {
				continue
			}
		} else if _, err := r.Verify(ctx, sha); err == nil {
			continue
		}
		siblings = append(siblings, stackCandidate{
			part:  other,
			sha:   sha,
			order: PartOrder(other.Key),
		})
	}
	return siblings
}

func verifyStackCandidatesWithHead(ctx context.Context, r gitcheck.Repository, branch, targetHead string, accepted map[string]bool, siblings []stackCandidate) {
	if targetHead == "" && branch != "" {
		if h, err := r.Head(ctx, branch); err == nil {
			targetHead = h
		}
	}
	for i := range siblings {
		sha := siblings[i].sha
		if targetHead != "" {
			siblings[i].verified = r.VerifyAcceptedLineage(ctx, targetHead, sha, accepted) == nil
		} else if branch == "" {
			siblings[i].verified = accepted[sha] && r.CheckCommit(ctx, sha) == nil
		}
	}
}

func collectRequiredStackSiblingsCached(ctx context.Context, st *taskStackState, s Snapshot, t Task, p PartSpec, siblings []stackCandidate) (map[string]bool, []stackCandidate) {
	deps := transitiveSameTaskDeps(t, p)
	derived := s.derivedPathsForBranch(t.Repo, t.Branch, nil)
	requiredSet := make(map[string]bool, len(siblings))
	var requiredList []stackCandidate
	for _, cand := range siblings {
		needed := deps[strings.ToUpper(cand.part.Key)]
		if !needed && len(p.Paths) > 0 {
			effPaths, ok := st.effPaths[cand.sha]
			if !ok {
				effPaths = effectiveSiblingPaths(ctx, st.repo, t, cand.part, cand.sha)
				st.effPaths[cand.sha] = effPaths
			}
			needed = len(NonDerivedOverlappingPaths(p.Paths, effPaths, derived)) > 0
		}
		if needed {
			requiredSet[cand.part.Key] = true
			requiredList = append(requiredList, cand)
		}
	}
	return requiredSet, requiredList
}

func effectiveSiblingPaths(ctx context.Context, r gitcheck.Repository, t Task, other PartSpec, sha string) []string {
	_, base := PartReviewCheckout(t, other, sha)
	paths, err := r.CommitChangedPaths(ctx, base, sha)
	if err != nil || len(paths) == 0 {
		return other.Paths
	}
	return paths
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
		inReq := requiredSet[cand.part.Key]
		if best == nil || (inReq && !bestInRequired) || (inReq == bestInRequired && cand.order > best.order) {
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
		if !cand.verified || cand.order >= pOrder {
			continue
		}
		if best == nil || cand.order > best.order {
			best = cand
		}
	}
	return best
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
		ok = st.repo.Contains(ctx, ancestor, tip)
		st.contains[key] = ok
	}
	return ok
}

func buildStackBaseOnlineCached(ctx context.Context, st *taskStackState, t Task, p, bestPart PartSpec, useBranchRef bool) *StackBase {
	sha := bestPart.Commits[t.Repo]
	branch, _ := PartReviewCheckout(t, bestPart, sha)
	verifiedBranch := ""
	if branch != "" {
		head, ok := st.branchHead[branch]
		if !ok {
			h, err := st.repo.Head(ctx, branch)
			if err == nil {
				head = h
			}
			st.branchHead[branch] = head
		}
		if head == sha {
			verifiedBranch = branch
		}
	}
	return formatStackBase(t, p, bestPart.Key, sha, verifiedBranch, useBranchRef)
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
	return &StackBase{
		Part:    partKey,
		Branch:  branch,
		SHA:     sha,
		Command: cmd,
		Hint:    hint,
	}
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
	if len(p.Depends) == 0 {
		return visited
	}
	partsByKey := make(map[string]PartSpec, len(t.Parts))
	for _, part := range t.Parts {
		partsByKey[strings.ToUpper(part.Key)] = part
	}
	taskPrefix := strings.ToUpper(t.Key()) + ":"
	selfKey := strings.ToUpper(p.Key)
	queue := []PartSpec{p}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for _, raw := range curr.Depends {
			depKey := parseSameTaskDep(raw, taskPrefix)
			if depKey == "" || depKey == selfKey || visited[depKey] {
				continue
			}
			visited[depKey] = true
			if next, ok := partsByKey[depKey]; ok {
				queue = append(queue, next)
			}
		}
	}
	return visited
}

func parseSameTaskDep(raw, taskPrefix string) string {
	dep := strings.ToUpper(strings.TrimSpace(raw))
	if dep == "" {
		return ""
	}
	if partKeyPattern.MatchString(dep) {
		return dep
	}
	if rest, ok := strings.CutPrefix(dep, taskPrefix); ok && partKeyPattern.MatchString(rest) {
		return rest
	}
	return ""
}

func partDependsOnTransitive(t Task, p PartSpec, otherKey string) bool {
	return transitiveSameTaskDeps(t, p)[strings.ToUpper(otherKey)]
}

type stackBaseChecker struct {
	repo       gitcheck.Repository
	accepted   map[string]bool
	stackBase  *StackBase
	parents    []string
	checked    bool
	targetHead string
	lineageOK  bool
}

func (c *stackBaseChecker) covers(ctx context.Context, sha string) bool {
	if c.stackBase == nil || c.stackBase.SHA == "" || c.repo.Path == "" {
		return false
	}
	if !c.checked {
		c.checked = true
		head, err := c.repo.Head(ctx, c.repo.Branch)
		if err == nil && head != "" {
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
		if c.repo.VerifyAcceptedLineage(ctx, c.targetHead, sha, c.accepted) != nil {
			return false
		}
	}
	return len(c.stackBase.ExtraParents) == 0 || diamondStackClean(ctx, c.repo, c.targetHead, c.stackBase)
}

func checkSameTaskAcceptedPending(
	ctx context.Context,
	g *pendingGroup,
	s Snapshot,
	t Task,
	p PartSpec,
	res pendingResult,
	stackBase *StackBase,
	sbCheck *stackBaseChecker,
	workingCopy WorkingCopyFunc,
	derived []string,
) *Reason {
	o := res.owner
	comparePaths := g.effectivePaths(ctx, s, t, res)
	paths := NonDerivedOverlappingPaths(p.Paths, comparePaths, derived)
	isDep := partDependsOnTransitive(t, p, o.Part)
	if len(paths) == 0 && !isDep {
		return nil
	}
	if s.Repos[t.Repo].Path == "" {
		if stackBase != nil && stackBase.SHA == o.SHA {
			return nil
		}
		return pendingBlockerReason(t, o, paths, res.state, errors.New("не найден локальный путь репозитория"))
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
