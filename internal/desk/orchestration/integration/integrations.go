package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/project"
	"vernier/internal/gitcheck"
)

type integrationStateView struct {
	Tasks []struct {
		Number              int
		Repo, Branch, State string
		Parts               []struct {
			Request    int64
			State, Key string
			Commits    map[string]string
			Due        []string
		}
		History []struct {
			ID       int64
			Checkout *struct{ Branch string }
		}
	}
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
	pending := map[string]*gitcheck.Candidate{}
	blocked := map[string]string{}
	for _, t := range view.Tasks {
		if t.Repo != repo.Key || t.Branch != repo.Branch {
			continue
		}
		code := fmt.Sprintf("VRN-%d", t.Number)
		for _, p := range t.Parts {
			sha := p.Commits[t.Repo]
			if sha == "" {
				continue
			}
			if t.State != "merge_due" || p.State != "accepted" {
				if t.State != "evidence_complete" {
					why := "проверка задачи ещё не завершена"
					if p.State == "returned" {
						why = "результат вернули на доработку"
					} else if blocked[sha] != "" {
						continue
					}
					blocked[sha] = fmt.Sprintf("%s (%s), %s.", code, p.Key, why)
				}
				continue
			}
			if !slices.Contains(p.Due, t.Repo) {
				continue
			}
			c := pending[sha]
			if c == nil {
				c = &gitcheck.Candidate{}
				pending[sha] = c
			}
			if !slices.Contains(c.Tasks, code) {
				c.Tasks = append(c.Tasks, code)
			}
			for _, r := range t.History {
				if r.ID == p.Request && r.Checkout != nil && !slices.Contains(c.Branches, r.Checkout.Branch) {
					c.Branches = append(c.Branches, r.Checkout.Branch)
				}
			}
		}
	}
	if len(pending) == 0 {
		return nil
	}
	intCtx, intCancel := context.WithTimeout(ctx, 8*time.Second)
	defer intCancel()
	plans := repo.Integrations(intCtx, pending, blocked)
	hasReady := false
	for i := range plans {
		if len(plans[i].Warnings) == 0 && len(plans[i].Conflicts) == 0 {
			hasReady = true
			break
		}
	}
	if hasReady {
		checkoutCtx, checkoutCancel := context.WithTimeout(ctx, 8*time.Second)
		defer checkoutCancel()
		checkout, err := repo.CheckoutTarget(checkoutCtx)
		for i := range plans {
			if len(plans[i].Warnings) > 0 || len(plans[i].Conflicts) > 0 {
				continue
			}
			if err != nil {
				plans[i].MergeBlocked = err.Error()
			} else {
				plans[i].UpdateCheckout = checkout
				if plans[i].MergeMode == gitcheck.MergeModeThreeWay {
					if _, checkErr := IntegrationSuite(checkoutCtx, repo, plans[i], data); checkErr != nil {
						plans[i].MergeBlocked = checkErr.Error()
						continue
					}
				}
				plans[i].CanMerge = true
			}
		}
		batchCtx, batchCancel := context.WithTimeout(ctx, 5*time.Second)
		defer batchCancel()
		repo.AnnotateBatchCompatibility(batchCtx, plans)
	}
	return plans
}
