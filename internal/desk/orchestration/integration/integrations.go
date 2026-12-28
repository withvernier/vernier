package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"vernier/internal/desk/project"
	"vernier/internal/gitcheck"
)

type statePairRange struct {
	BaseSHA string   `json:"base_sha"`
	TipSHA  string   `json:"tip_sha"`
	TreeSHA string   `json:"tree_sha"`
	Commits []string `json:"commits"`
}

func (pr *statePairRange) toAcceptedPairRange() *gitcheck.AcceptedPairRange {
	if pr == nil {
		return nil
	}
	return &gitcheck.AcceptedPairRange{
		BaseSHA: pr.BaseSHA,
		TipSHA:  pr.TipSHA,
		TreeSHA: pr.TreeSHA,
		Commits: slices.Clone(pr.Commits),
	}
}

func (pr *statePairRange) toCommitRange() gitcheck.PairCommitRange {
	if pr == nil {
		return gitcheck.PairCommitRange{}
	}
	return gitcheck.PairCommitRange{
		BaseSHA: pr.BaseSHA,
		TipSHA:  pr.TipSHA,
		TreeSHA: pr.TreeSHA,
		Commits: slices.Clone(pr.Commits),
	}
}

type integrationHistoryEntry struct {
	ID        int64
	Key       string
	Decision  string
	Commits   map[string]string
	Checkout  *struct{ Branch string }
	PairRange *statePairRange `json:"pair_range"`
}

type integrationPartView struct {
	Request    int64
	State, Key string
	Commits    map[string]string
	Due        []string
	PairRange  *statePairRange `json:"pair_range"`
}

type integrationTaskView struct {
	Number              int
	Repo, Branch, State string
	Parts               []integrationPartView
	History             []integrationHistoryEntry
}

type integrationStateView struct {
	Tasks []integrationTaskView
}

func (a *Service) ResolveMergeTargetRepo(ctx context.Context, repoKey, target string) (gitcheck.Repository, error) {
	baseRepo, ok := a.Repos[a.Project]
	target = strings.TrimSpace(target)
	if !ok || a.Project == "" || repoKey != a.Project || target == "" {
		return gitcheck.Repository{}, problem("Проверьте проект и целевую ветку.")
	}
	if target != baseRepo.Branch && target != a.ActiveBranch() {
		if err := project.ValidateBranchName(ctx, baseRepo.Path, target); err != nil {
			return gitcheck.Repository{}, problem("Проверьте проект и целевую ветку.")
		}
		exists, err := project.LocalBranchExists(ctx, baseRepo.Path, target)
		if err != nil || !exists {
			return gitcheck.Repository{}, problem("Проверьте проект и целевую ветку.")
		}
	}
	targetRepo := baseRepo
	targetRepo.Branch = target
	return targetRepo, nil
}

// Derive the inbox and the CLI summary from the same immutable task snapshot.
func (a *Service) Integrations(ctx context.Context, data json.RawMessage) []gitcheck.Integration {
	baseRepo, ok := a.Repos[a.Project]
	if !ok || a.Project == "" {
		return nil
	}
	var view integrationStateView
	if json.Unmarshal(data, &view) != nil {
		return nil
	}
	branches := make([]string, 0, 2)
	addBranch := func(b string) {
		b = strings.TrimSpace(b)
		if b != "" && !slices.Contains(branches, b) {
			branches = append(branches, b)
		}
	}
	if activeRepo, activeOK := a.ActiveRepo(); activeOK {
		addBranch(activeRepo.Branch)
	} else {
		addBranch(baseRepo.Branch)
	}
	for _, t := range view.Tasks {
		if t.Repo == baseRepo.Key && t.State == "merge_due" {
			addBranch(t.Branch)
		}
	}
	allPlans := []gitcheck.Integration{}
	for _, branch := range branches {
		targetRepo := baseRepo
		targetRepo.Branch = branch
		allPlans = append(allPlans, a.integrationsForBranch(ctx, targetRepo, view, data)...)
	}
	return allPlans
}

func (a *Service) integrationsForBranch(ctx context.Context, repo gitcheck.Repository, view integrationStateView, data json.RawMessage) []gitcheck.Integration {
	pending, blocked := collectBranchCandidates(repo, view)
	if len(pending) == 0 {
		return nil
	}
	intCtx, intCancel := context.WithTimeout(ctx, mergeIntPlanTimeout)
	defer intCancel()
	plans := repo.Integrations(intCtx, pending, blocked)
	if hasReadyIntegrationPlan(plans) {
		annotateReadyPlans(ctx, repo, plans, data)
	}
	enforceAtomicTaskUnits(ctx, repo, plans, data)
	return plans
}

func collectBranchCandidates(repo gitcheck.Repository, view integrationStateView) (map[string]*gitcheck.Candidate, map[string]string) {
	pending := map[string]*gitcheck.Candidate{}
	blocked := map[string]string{}
	for _, t := range view.Tasks {
		if t.Repo != repo.Key || t.Branch != repo.Branch {
			continue
		}
		code := fmt.Sprintf("VRN-%d", t.Number)
		collectTaskCandidates(t, code, pending, blocked)
		blockReturnedHistoryPairRanges(blocked, t.Repo, code, t.State, t.History)
	}
	return pending, blocked
}

func collectTaskCandidates(t integrationTaskView, code string, pending map[string]*gitcheck.Candidate, blocked map[string]string) {
	for _, p := range t.Parts {
		sha := p.Commits[t.Repo]
		if sha == "" {
			continue
		}
		if t.State != "merge_due" || p.State != "accepted" {
			blockNonReadyPart(blocked, code, t.State, p, sha)
			continue
		}
		if !slices.Contains(p.Due, t.Repo) {
			continue
		}
		addPendingCandidate(pending, code, t.History, p, sha)
	}
}

func blockNonReadyPart(blocked map[string]string, code, taskState string, p integrationPartView, sha string) {
	if taskState == "evidence_complete" {
		return
	}
	why := "проверка задачи ещё не завершена"
	override := false
	if p.State == "returned" {
		why = "результат вернули на доработку"
		override = true
	}
	reason := fmt.Sprintf("%s (%s), %s.", code, p.Key, why)
	if override || blocked[sha] == "" {
		blocked[sha] = reason
	}
	blockPairRangeCommits(blocked, p.PairRange, reason, override)
}

func addPendingCandidate(pending map[string]*gitcheck.Candidate, code string, history []integrationHistoryEntry, p integrationPartView, sha string) {
	c := pending[sha]
	if c == nil {
		c = &gitcheck.Candidate{}
		pending[sha] = c
	}
	if !slices.Contains(c.Tasks, code) {
		c.Tasks = append(c.Tasks, code)
	}
	if p.PairRange != nil && c.AcceptedRange == nil {
		c.AcceptedRange = p.PairRange.toAcceptedPairRange()
	}
	for _, r := range history {
		if r.ID == p.Request && r.Checkout != nil && !slices.Contains(c.Branches, r.Checkout.Branch) {
			c.Branches = append(c.Branches, r.Checkout.Branch)
		}
	}
}

func hasReadyIntegrationPlan(plans []gitcheck.Integration) bool {
	for i := range plans {
		if len(plans[i].Warnings) == 0 && len(plans[i].Conflicts) == 0 {
			return true
		}
	}
	return false
}

func annotateReadyPlans(ctx context.Context, repo gitcheck.Repository, plans []gitcheck.Integration, data json.RawMessage) {
	checkoutCtx, checkoutCancel := context.WithTimeout(ctx, mergeCheckoutTimeout)
	defer checkoutCancel()
	checkout, err := repo.CheckoutTarget(checkoutCtx)
	for i := range plans {
		if len(plans[i].Warnings) > 0 || len(plans[i].Conflicts) > 0 {
			continue
		}
		annotateReadyPlan(checkoutCtx, repo, &plans[i], checkout, err, data)
	}
	batchCtx, batchCancel := context.WithTimeout(ctx, mergeBatchCompatTimeout)
	defer batchCancel()
	repo.AnnotateBatchCompatibility(batchCtx, plans)
}

func annotateReadyPlan(ctx context.Context, repo gitcheck.Repository, plan *gitcheck.Integration, checkout bool, checkoutErr error, data json.RawMessage) {
	if checkoutErr != nil {
		plan.MergeBlocked = checkoutErr.Error()
		return
	}
	plan.UpdateCheckout = checkout
	if plan.MergeMode == gitcheck.MergeModeThreeWay || plan.MergeMode == gitcheck.MergeModeFastForward {
		if _, checkErr := IntegrationSuite(ctx, repo, *plan, data); checkErr != nil {
			plan.MergeBlocked = checkErr.Error()
			return
		}
	}
	plan.CanMerge = true
}

func blockPairRangeCommits(blocked map[string]string, pr *statePairRange, reason string, override bool) {
	if pr == nil {
		return
	}
	for _, commitSHA := range pr.Commits {
		if commitSHA == "" {
			continue
		}
		if override || blocked[commitSHA] == "" {
			blocked[commitSHA] = reason
		}
	}
}

func blockReturnedHistoryPairRanges(blocked map[string]string, repoKey, code, taskState string, history []integrationHistoryEntry) {
	if len(history) == 0 {
		return
	}
	returnedTips := make(map[string]string)
	for _, h := range history {
		if h.Decision != "return" {
			continue
		}
		partKey := firstNonEmptyTrimmed(h.Key, "R1")
		if sha := h.Commits[repoKey]; sha != "" {
			returnedTips[sha] = partKey
		}
		if h.PairRange != nil && h.PairRange.TipSHA != "" {
			returnedTips[h.PairRange.TipSHA] = partKey
		}
	}
	for _, h := range history {
		if h.PairRange == nil {
			continue
		}
		partKey := firstNonEmptyTrimmed(h.Key, "R1")
		if h.Decision == "return" || returnedTips[h.PairRange.TipSHA] != "" {
			reason := fmt.Sprintf("%s (%s), результат вернули на доработку.", code, partKey)
			blockPairRangeCommits(blocked, h.PairRange, reason, true)
			continue
		}
		if h.Decision == "" && taskState != "evidence_complete" {
			reason := fmt.Sprintf("%s (%s), проверка задачи ещё не завершена.", code, partKey)
			blockPairRangeCommits(blocked, h.PairRange, reason, false)
		}
	}
}
