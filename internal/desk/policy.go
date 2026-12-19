package desk

import (
	"context"
	"fmt"
	"strings"

	"vernier/internal/desk/project"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
)

func loadPolicyFromGitBranch(ctx context.Context, repoPath, branch string) (reviewpolicy.RiskPolicy, bool) {
	raw, err := project.ReadBranchFile(ctx, repoPath, branch, reviewpolicy.RepoPolicyRelPath)
	if err != nil {
		return reviewpolicy.RiskPolicy{}, false
	}
	policy, parseErr := reviewpolicy.ParsePolicyYAML(raw)
	if parseErr != nil {
		return reviewpolicy.FailClosedPolicy(parseErr), true
	}
	return policy, true
}

func (a *App) loadActivePolicy() reviewpolicy.RiskPolicy {
	if a == nil || a.project == "" {
		return reviewpolicy.DefaultRiskPolicy()
	}
	repo, ok := a.activeRepo()
	if !ok || strings.TrimSpace(repo.Path) == "" {
		return reviewpolicy.DefaultRiskPolicy()
	}
	if policy, found := loadPolicyFromGitBranch(context.Background(), repo.Path, repo.Branch); found {
		return policy
	}
	return reviewpolicy.LoadRepoPolicy(repo.Path)
}

type pairEscalationResult struct {
	Reasons       []string
	PolicyProfile string
	Level         string
}

func evaluatePairEscalation(
	part string,
	tgReport gitcheck.TestWeakeningReport,
	stats gitcheck.DiffStats,
	statsErr error,
	req pairFinishRequest,
	policy reviewpolicy.RiskPolicy,
) pairEscalationResult {
	eff := policy.Effective()
	res := pairEscalationResult{PolicyProfile: eff.Profile}
	addReason := func(level, msg string) {
		res.Reasons = append(res.Reasons, msg)
		res.Level = reviewpolicy.MaxPolicyLevel(res.Level, level)
	}

	if eff.Invalid {
		addReason("A3", fmt.Sprintf("ошибка %s (fail-closed, профиль %s, уровень A3): %s", reviewpolicy.RepoPolicyRelPath, eff.Profile, eff.ParseError))
	}
	if !tgReport.Passed {
		addReason("A2", formatTestGuardError(part, tgReport))
	}
	if statsErr != nil {
		addReason("A2", "не удалось измерить статистику diff: "+statsErr.Error())
	} else {
		reviewpolicy.EvaluatePairDiffEscalation(stats, eff, addReason)
	}
	if !req.ChecksPassed {
		addReason("A2", "проверки не пройдены (checks_passed=false)")
	}
	if req.ReflexionOK != nil && !*req.ReflexionOK {
		addReason("A2", "проверка архитектурного дрейфа (reflexion) не пройдена")
	}
	if req.EscalationOverride {
		addReason("A2", "оператор запросил ручную эскалацию в Почту")
	}
	return res
}
