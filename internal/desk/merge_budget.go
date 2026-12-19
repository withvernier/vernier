package desk

import (
	"context"
	"time"

	"vernier/internal/desk/mergepolicy"
	"vernier/internal/eval"
)

const defaultMergeBudget = 150 * time.Second

// Single and batch merge each materialize one final tree and check one suite.
// Preserve the old outer limit for policies without explicit durations. When a
// budget is supplied, even rules retaining their default need time to finish.
func operationBudget(policy mergepolicy.Policy) time.Duration {
	explicit := policy.ChecksTimeout != 0
	checks := policy.ChecksTimeout.Duration()
	if checks == 0 {
		checks = eval.DefaultTimeout
	}
	total := checks + 30*time.Second
	for _, rule := range policy.DerivedArtifacts {
		d := rule.TimeoutSec.Duration()
		if d == 0 {
			d = derivedCommandTimeout
		} else {
			explicit = true
		}
		total += d
	}
	if !explicit {
		return defaultMergeBudget
	}
	return max(defaultMergeBudget, total)
}

func (a *App) mergeOperationBudget() time.Duration {
	if a == nil || a.project == "" {
		return defaultMergeBudget
	}
	repo, ok := a.repos[a.project]
	if !ok {
		return defaultMergeBudget
	}
	policy, err := loadMergePolicy(repo)
	// This only estimates a deadline. prepareMerge and prepareBatchMerge still
	// load and enforce the complete trusted policy, rejecting invalid input.
	if err != nil {
		return defaultMergeBudget
	}
	return operationBudget(policy)
}

func (a *App) mergeContext(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, a.mergeOperationBudget())
}
