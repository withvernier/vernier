package runtime

import (
	"context"
	"fmt"
	"strings"

	"vernier/internal/gitcheck"
)

// PairCheckoutResult holds the verified linear commit range and aggregate test-guard report.
type PairCheckoutResult struct {
	Range     gitcheck.PairCommitRange
	TestGuard gitcheck.TestWeakeningReport
}

func shortPairSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// CheckPairRangeCheckout verifies the worktree binding, tip stability, complete linear
// commit history base..tip, per-commit allowed paths, and aggregate test integrity.
func CheckPairRangeCheckout(
	ctx context.Context,
	repo gitcheck.Repository,
	root, branch, base, requested, part string,
	allowed []string,
) (PairCheckoutResult, error) {
	var out PairCheckoutResult
	head, err := repo.WorktreeHead(ctx, root, branch)
	if err != nil {
		return out, err
	}
	sha := strings.TrimSpace(requested)
	if sha == "" {
		sha = head
	} else if sha != head {
		return out, fmt.Errorf(
			"вершина ветки %s изменилась: ожидался коммит %s, сейчас HEAD %s. Проверьте диапазон и повторите приёмку",
			branch, shortPairSHA(sha), shortPairSHA(head),
		)
	}
	pairRange, err := repo.InspectPairRange(ctx, base, sha, allowed)
	if err != nil {
		return out, fmt.Errorf("%s: %w", part, err)
	}
	recheckHead, err := repo.WorktreeHead(ctx, root, branch)
	if err != nil {
		return out, err
	}
	if recheckHead != sha {
		return out, fmt.Errorf(
			"вершина ветки %s изменилась во время проверки: ожидался %s, сейчас %s",
			branch, shortPairSHA(sha), shortPairSHA(recheckHead),
		)
	}
	report, err := repo.CheckTestWeakening(ctx, base, sha)
	if err != nil {
		return out, fmt.Errorf("проверка ослабления тестов не выполнена: %w", err)
	}
	out.Range = pairRange
	out.TestGuard = report
	return out, nil
}
