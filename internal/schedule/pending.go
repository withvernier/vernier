package schedule

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"vernier/internal/gitcheck"
)

type pendingResult struct {
	owner  Owner
	paths  []string
	state  string
	branch string
	base   string
}

type diffCacheEntry struct {
	paths []string
	ok    bool
}

type pendingTarget struct{ repo, branch string }

// PendingIndex indexes unmerged review/accepted results grouped by repository and target branch.
type PendingIndex map[pendingTarget]*pendingGroup

type pendingGroup struct {
	results   []pendingResult
	accepted  map[string]bool
	diffCache map[string]diffCacheEntry
	check     func(string) (bool, error)
}

// NewPendingIndex constructs a pending-result lookup table from tasks.
func NewPendingIndex(tasks []Task) PendingIndex {
	idx := PendingIndex{}
	for _, t := range tasks {
		if t.Repo == "" || t.Verdict != "approve" {
			continue
		}
		key := pendingTarget{t.Repo, t.Branch}
		for _, p := range t.Parts {
			sha := p.Commits[t.Repo]
			if (p.State != "review" && p.State != "accepted") || sha == "" || !slices.Contains(p.Due, t.Repo) {
				continue
			}
			g := idx[key]
			if g == nil {
				g = &pendingGroup{
					accepted:  map[string]bool{},
					diffCache: map[string]diffCacheEntry{},
				}
				idx[key] = g
			}
			if _, seen := g.accepted[sha]; !seen || p.State == "review" {
				g.accepted[sha] = p.State == "accepted"
			}
			branch, base := PartReviewCheckout(t, p, sha)
			owner := Owner{Kind: "pending_result", Task: t.Key(), Part: p.Key, SHA: sha, Branch: branch}
			g.results = append(g.results, pendingResult{
				owner:  owner,
				paths:  p.Paths,
				state:  p.State,
				branch: branch,
				base:   base,
			})
		}
	}
	return idx
}

// PartReviewCheckout locates the submitted checkout branch and base for a task part.
func PartReviewCheckout(t Task, p PartSpec, sha string) (branch, base string) {
	for i := len(t.History) - 1; i >= 0; i-- {
		r := t.History[i]
		if r.Key != p.Key || r.Checkout == nil {
			continue
		}
		if p.Request > 0 && r.ID == p.Request {
			return strings.TrimSpace(r.Checkout.Branch), strings.TrimSpace(r.Checkout.Base)
		}
		if sha != "" && r.Commits[t.Repo] == sha {
			return strings.TrimSpace(r.Checkout.Branch), strings.TrimSpace(r.Checkout.Base)
		}
	}
	return "", ""
}

func (g *pendingGroup) effectivePaths(ctx context.Context, s Snapshot, t Task, res pendingResult) []string {
	if res.state != "accepted" {
		return res.paths
	}
	if entry, ok := g.diffCache[res.owner.SHA]; ok {
		if entry.ok {
			return entry.paths
		}
		return res.paths
	}
	repoPath := s.Repos[t.Repo].Path
	if repoPath == "" {
		g.diffCache[res.owner.SHA] = diffCacheEntry{ok: false}
		return res.paths
	}
	r := gitcheck.Repository{Key: t.Repo, Path: repoPath, Branch: t.Branch}
	paths, err := r.CommitChangedPaths(ctx, res.base, res.owner.SHA)
	if err != nil {
		g.diffCache[res.owner.SHA] = diffCacheEntry{ok: false}
		return res.paths
	}
	g.diffCache[res.owner.SHA] = diffCacheEntry{paths: paths, ok: true}
	return paths
}

func (g *pendingGroup) probe(ctx context.Context, s Snapshot, t Task, workingCopy WorkingCopyFunc) func(string) (bool, error) {
	r := gitcheck.Repository{Key: t.Repo, Path: s.Repos[t.Repo].Path, Branch: t.Branch}
	var branch, head string
	var err error
	if workingCopy != nil {
		branch, head, err = workingCopy(ctx, s, t)
	} else {
		branch = t.Branch
		if r.Path == "" {
			err = errors.New("не найден локальный путь репозитория")
		} else {
			head, err = r.Head(ctx, t.Branch)
		}
	}
	var d gitcheck.Divergence
	if err == nil {
		if branch == "" || head == "" {
			err = errors.New("требуется локальная ветка с коммитом")
		} else {
			d, err = r.CheckCandidate(ctx, branch, head, g.accepted, false)
		}
	}
	cache := map[string]bool{}
	return func(sha string) (bool, error) {
		if err != nil {
			return false, err
		}
		if outside, ok := cache[sha]; ok {
			return outside, nil
		}
		outside, e := r.PendingOutside(ctx, sha, d.TargetSHA, d.BranchSHA)
		if e != nil {
			return false, e
		}
		if !r.StillCurrent(ctx, d) {
			return false, errors.New("ветки изменились во время проверки")
		}
		cache[sha] = outside
		return outside, nil
	}
}

// Blocker returns a scheduling blocker when part p overlaps an unmerged pending result.
func (idx PendingIndex) Blocker(ctx context.Context, s Snapshot, t Task, p PartSpec, workingCopy WorkingCopyFunc, derived ...string) *Reason {
	g := idx[pendingTarget{t.Repo, t.Branch}]
	if g == nil || len(p.Paths) == 0 {
		return nil
	}
	for _, res := range g.results {
		o := res.owner
		if o.Task == t.Key() && o.Part == p.Key {
			continue
		}
		if o.Task == t.Key() && res.state == "accepted" {
			continue
		}
		comparePaths := g.effectivePaths(ctx, s, t, res)
		paths := NonDerivedOverlappingPaths(p.Paths, comparePaths, derived)
		if len(paths) == 0 {
			continue
		}
		if g.check == nil {
			g.check = g.probe(ctx, s, t, workingCopy)
		}
		outside, err := g.check(o.SHA)
		if !outside && err == nil {
			continue
		}
		reason := &Reason{Code: "pending_result", Owner: &o, Paths: paths, Status: res.state, Next: "wait_merge"}
		action := "Дождитесь включения в " + t.Branch + " или проверьте принятую основу."
		if res.state == "review" {
			reason.Next = "wait_review"
			action = "Дождитесь решения по результату."
		}
		if err != nil {
			reason.Code = "git_unverified"
			reason.Next = "check_git"
			action = "Проверьте основу запуска в Git. " + err.Error()
		}
		reason.Message = fmt.Sprintf("Пересечение с %s %s (%.7s). Общие пути: %s. %s", o.Task, o.Part, o.SHA, strings.Join(paths, ", "), action)
		return reason
	}
	return nil
}

// StackBaseForPart returns the accepted, unmerged sibling part of the same task
// that part p should stack its worktree on, or nil if p should branch from target.
func StackBaseForPart(ctx context.Context, s Snapshot, t Task, p PartSpec) *StackBase {
	if t.Repo == "" {
		return nil
	}
	repoPath := s.Repos[t.Repo].Path
	var r gitcheck.Repository
	if repoPath != "" {
		r = gitcheck.Repository{Key: t.Repo, Path: repoPath, Branch: t.Branch}
	}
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
		if repoPath != "" {
			if _, err := r.Verify(ctx, sha); err == nil {
				continue
			}
		}
		score := 0
		if partDependsOn(t, p, other.Key) {
			score = 3
		} else if len(p.Paths) > 0 && len(other.Paths) > 0 && gitcheck.ScopesOverlap(p.Paths, other.Paths) {
			score = 2
		} else if PartOrder(other.Key) < PartOrder(p.Key) {
			score = 1
		}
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
	sha := bestPart.Commits[t.Repo]
	branch, _ := PartReviewCheckout(t, *bestPart, sha)
	ref := branch
	if ref == "" {
		ref = sha
	}
	slug := strings.ToLower(t.Key() + "-" + p.Key)
	cmd := fmt.Sprintf("git worktree add -b feat/%s .worktrees/%s %s", slug, slug, ref)
	shortSHA := sha
	if len(shortSHA) > 7 {
		shortSHA = shortSHA[:7]
	}
	hint := fmt.Sprintf("Создайте стекированный worktree для %s от принятой части %s (%s): %s", p.Key, bestPart.Key, shortSHA, cmd)
	if branch != "" {
		hint = fmt.Sprintf("Создайте стекированный worktree для %s от принятой части %s (ветка %s, %s): %s", p.Key, bestPart.Key, branch, shortSHA, cmd)
	}
	return &StackBase{
		Part:    bestPart.Key,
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

func lookupPart(t Task, key string) PartSpec {
	for _, p := range t.Parts {
		if p.Key == key {
			return p
		}
	}
	return PartSpec{Key: key}
}

func lookupPartPaths(byKey map[string]Task, taskRef, partKeyStr string) []string {
	t, ok := byKey[taskRef]
	if !ok {
		return nil
	}
	for _, p := range t.Parts {
		if p.Key == partKeyStr {
			return p.Paths
		}
	}
	return nil
}

// TargetHeadCache caches target branch HEAD SHAs within one scheduling pass.
type TargetHeadCache map[pendingTarget]string

// ResolveTargetHead reads and caches the target branch HEAD SHA for a task.
func ResolveTargetHead(ctx context.Context, s Snapshot, t Task, cache TargetHeadCache) string {
	repoPath := s.Repos[t.Repo].Path
	if t.Repo == "" || repoPath == "" {
		return ""
	}
	key := pendingTarget{t.Repo, t.Branch}
	if cache != nil {
		if head, ok := cache[key]; ok {
			return head
		}
	}
	r := gitcheck.Repository{Key: t.Repo, Path: repoPath, Branch: t.Branch}
	head, err := r.Head(ctx, t.Branch)
	if err != nil {
		head = ""
	}
	if cache != nil {
		cache[key] = head
	}
	return head
}

// CheckPartPathDrift verifies that declared part paths have not drifted (deleted/renamed) on base HEAD.
func CheckPartPathDrift(ctx context.Context, s Snapshot, t Task, p PartSpec, stackBase *StackBase, headCache TargetHeadCache) *Reason {
	if t.Repo == "" || len(p.Paths) == 0 {
		return nil
	}
	repoPath := s.Repos[t.Repo].Path
	if repoPath == "" {
		return nil
	}
	r := gitcheck.Repository{Key: t.Repo, Path: repoPath, Branch: t.Branch}
	targetHead := ""
	if stackBase != nil && stackBase.SHA != "" && r.CheckCommit(ctx, stackBase.SHA) == nil {
		targetHead = stackBase.SHA
	}
	if targetHead == "" {
		targetHead = ResolveTargetHead(ctx, s, t, headCache)
	}
	if targetHead == "" {
		return nil
	}
	drifts, err := r.CheckPlanPathDrift(ctx, "", targetHead, p.Paths)
	if err != nil || len(drifts) == 0 {
		return nil
	}
	paths := make([]string, 0, len(drifts))
	for _, d := range drifts {
		paths = append(paths, d.Path)
	}
	return &Reason{
		Code:    "plan_path_drift",
		Message: FormatPathDriftMessage(t, p, s.Rev, drifts),
		Paths:   paths,
		Drifts:  drifts,
		Next:    "replan",
	}
}

// FormatPathDriftList formats renamed and deleted path drifts for user messages.
func FormatPathDriftList(drifts []gitcheck.PathDrift) string {
	items := make([]string, 0, len(drifts))
	for _, d := range drifts {
		if d.Kind == "renamed" && d.NewPath != "" {
			items = append(items, fmt.Sprintf("%s -> %s", d.Path, d.NewPath))
		} else {
			items = append(items, fmt.Sprintf("%s (удалён)", d.Path))
		}
	}
	return strings.Join(items, ", ")
}

// FormatPathDriftMessage formats the actionable replan message for a drifted part.
func FormatPathDriftMessage(t Task, p PartSpec, rev int64, drifts []gitcheck.PathDrift) string {
	return fmt.Sprintf("дрейф путей плана %s %s (%s); обновите пути через vrn agent plan %s -rev %d -impact %s ...",
		t.Key(), p.Key, FormatPathDriftList(drifts), t.Key(), rev, p.Key)
}

// BuildUnblock generates human-readable and structured unblock hints for a waiting part.
func BuildUnblock(s Snapshot, t Task, p PartSpec, reasons []Reason, byKey map[string]Task, stackBase *StackBase) (string, *UnblockHint) {
	text := BuildUnblockHint(s, t, p, reasons, byKey)
	for _, r := range reasons {
		if r.Code == "plan_path_drift" {
			driftHint := FormatPathDriftMessage(t, p, s.Rev, r.Drifts)
			if text == "" {
				text = driftHint
			} else if !strings.Contains(text, driftHint) {
				text += "; " + driftHint
			}
		}
	}
	if len(reasons) == 0 {
		return text, nil
	}
	planCmd := fmt.Sprintf("vrn agent plan %s -rev %d -impact %s ...", t.Key(), s.Rev, p.Key)
	primary := reasons[0]
	for _, r := range reasons {
		if r.Code == "plan_path_drift" {
			primary = r
			break
		}
	}
	return text, buildStructuredUnblock(s, t, p, primary, text, planCmd, byKey, stackBase)
}

func buildStructuredUnblock(s Snapshot, t Task, p PartSpec, primary Reason, text, planCmd string, byKey map[string]Task, stackBase *StackBase) *UnblockHint {
	switch primary.Code {
	case "plan_path_drift":
		return &UnblockHint{
			Action:  "replan_path_drift",
			Target:  t.Key() + ":" + p.Key,
			Command: planCmd,
			Hint:    FormatPathDriftMessage(t, p, s.Rev, primary.Drifts),
		}
	case "pending_result":
		target, cmd := "", ""
		if primary.Owner != nil {
			target = primary.Owner.Task + ":" + primary.Owner.Part
			cmd = "vrn agent show " + primary.Owner.Task
		}
		if primary.Status == "accepted" {
			if stackBase != nil && primary.Owner != nil && primary.Owner.Task == t.Key() {
				return &UnblockHint{Action: "stack_on_branch", Target: stackBase.Part, Command: stackBase.Command, Hint: stackBase.Hint}
			}
			return &UnblockHint{Action: "merge_accepted", Target: target, Command: cmd, Hint: text}
		}
		return &UnblockHint{Action: "wait_review", Target: target, Command: cmd, Hint: text}
	case "path_conflict":
		target, cmd := t.Key()+":"+p.Key, planCmd
		if primary.Owner != nil && primary.Owner.Kind == "compatible_part" {
			ownerPaths := lookupPartPaths(byKey, primary.Owner.Task, primary.Owner.Part)
			hasDir := func(x string) bool {
				return strings.HasSuffix(x, "/") && (len(primary.Paths) == 0 || gitcheck.ScopesOverlap([]string{x}, primary.Paths))
			}
			hasMyDir := slices.ContainsFunc(p.Paths, hasDir)
			hasOwnerDir := slices.ContainsFunc(ownerPaths, hasDir)
			if !hasMyDir && hasOwnerDir {
				target = primary.Owner.Task + ":" + primary.Owner.Part
				cmd = fmt.Sprintf("vrn agent plan %s -rev %d -impact %s ...", primary.Owner.Task, s.Rev, primary.Owner.Part)
			}
		}
		return &UnblockHint{Action: "narrow_scope", Target: target, Command: cmd, Hint: text}
	case "critical_l3":
		cmd, target := "", t.Key()+":"+p.Key
		if primary.Letter > 0 {
			target = fmt.Sprintf("msg-%d", primary.Letter)
			cmd = fmt.Sprintf("vrn agent wait -letter %d -timeout 2m", primary.Letter)
		}
		return &UnblockHint{Action: "wait_review", Target: target, Command: cmd, Hint: text}
	default:
		if stackBase != nil && primary.Code == "dependency" {
			return &UnblockHint{Action: "stack_on_branch", Target: stackBase.Part, Command: stackBase.Command, Hint: stackBase.Hint}
		}
		return &UnblockHint{Action: "wait_review", Target: t.Key() + ":" + p.Key, Hint: text}
	}
}

// BuildUnblockHint builds a concise text hint from blocking reasons.
func BuildUnblockHint(s Snapshot, t Task, p PartSpec, reasons []Reason, byKey map[string]Task) string {
	var hints []string
	for _, r := range reasons {
		var h string
		switch r.Code {
		case "path_conflict", "pending_result":
			h = pathOverlapUnblockHint(s, t, p, r, byKey)
		case "openspec_not_ready":
			h = fmt.Sprintf("сначала примите части с файлами OpenSpec (%s): %s", strings.Join(r.Providers, ", "), strings.Join(r.Files, ", "))
		case "dependency":
			h = fmt.Sprintf("сначала примите зависимость %s (статус: %s)", strings.Join(r.Depends, ", "), r.Status)
		case "critical_l3":
			if r.Letter > 0 {
				h = fmt.Sprintf("дождитесь решения L3: vrn agent wait -letter %d -timeout 2m", r.Letter)
			} else {
				h = "дождитесь решения L3 по критическому изменению"
			}
		case "holder_busy":
			if r.Owner != nil {
				h = fmt.Sprintf("дождитесь завершения %s %s исполнителя %s или укажите свободный -holder", r.Owner.Task, r.Owner.Part, r.Holder)
			}
		case "git_unverified":
			h = fmt.Sprintf("проверьте ветку и основу запуска в Git: vrn agent next %s", t.Key())
		}
		if h != "" && !slices.Contains(hints, h) {
			hints = append(hints, h)
		}
	}
	return strings.Join(hints, "; ")
}

func pathOverlapUnblockHint(s Snapshot, t Task, p PartSpec, r Reason, byKey map[string]Task) string {
	if r.Owner == nil {
		return ""
	}
	ownerRef := fmt.Sprintf("%s %s", r.Owner.Task, r.Owner.Part)
	ownerPaths := lookupPartPaths(byKey, r.Owner.Task, r.Owner.Part)
	if len(ownerPaths) == 0 {
		ownerPaths = r.Paths
	}
	details := gitcheck.OverlapDetails(p.Paths, ownerPaths)
	var myBroadDirs, ownerBroadDirs, myFiles, ownerFiles []string
	addUnique := func(dst *[]string, v string) {
		if v != "" && !slices.Contains(*dst, v) {
			*dst = append(*dst, v)
		}
	}
	for _, d := range details {
		if len(r.Paths) > 0 && !gitcheck.ScopesOverlap([]string{d.Path}, r.Paths) {
			continue
		}
		if strings.HasSuffix(d.Left, "/") {
			addUnique(&myBroadDirs, d.Left)
		} else {
			addUnique(&myFiles, d.Left)
		}
		if strings.HasSuffix(d.Right, "/") {
			addUnique(&ownerBroadDirs, d.Right)
		} else {
			addUnique(&ownerFiles, d.Right)
		}
	}
	planCmd := fmt.Sprintf("vrn agent plan %s -rev %d -impact %s ...", t.Key(), s.Rev, p.Key)
	switch {
	case len(myBroadDirs) > 0 && len(ownerFiles) > 0:
		return fmt.Sprintf("сузьте каталог %s в %s %s до точных файлов (исключив %s, занято %s): %s",
			strings.Join(myBroadDirs, ", "), t.Key(), p.Key, strings.Join(ownerFiles, ", "), ownerRef, planCmd)
	case len(myBroadDirs) > 0:
		return fmt.Sprintf("сузьте каталог %s в %s %s до точных файлов без пересечения с %s (%s): %s",
			strings.Join(myBroadDirs, ", "), t.Key(), p.Key, ownerRef, strings.Join(ownerBroadDirs, ", "), planCmd)
	case len(ownerBroadDirs) > 0 && r.Owner.Kind == "compatible_part":
		ownerPlanCmd := fmt.Sprintf("vrn agent plan %s -rev %d -impact %s ...", r.Owner.Task, s.Rev, r.Owner.Part)
		return fmt.Sprintf("сузьте широкий каталог %s в ещё не запущенной %s (исключив %s): %s",
			strings.Join(ownerBroadDirs, ", "), ownerRef, strings.Join(myFiles, ", "), ownerPlanCmd)
	case len(ownerBroadDirs) > 0:
		return fmt.Sprintf("путь %s перекрыт широким каталогом %s в %s; дождитесь завершения или сузьте область после освобождения",
			strings.Join(myFiles, ", "), strings.Join(ownerBroadDirs, ", "), ownerRef)
	case r.Owner.Kind == "active_run":
		return fmt.Sprintf("общий файл %s занят активным запуском %s (владелец: %s); дождитесь завершения или уберите его из %s %s (%s)",
			strings.Join(r.Paths, ", "), ownerRef, r.Owner.Holder, t.Key(), p.Key, planCmd)
	case r.Owner.Kind == "pending_result":
		return fmt.Sprintf("общий файл %s занят ожидающим результатом %s; дождитесь слияния или исключите его из %s %s (%s)",
			strings.Join(r.Paths, ", "), ownerRef, t.Key(), p.Key, planCmd)
	default:
		return fmt.Sprintf("общий файл %s с выбранной %s; выполняйте последовательно или разделите файлы в плане (%s)",
			strings.Join(r.Paths, ", "), ownerRef, planCmd)
	}
}
