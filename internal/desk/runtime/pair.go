package runtime

import (
	"context"
	"fmt"
	"strings"

	"vernier/internal/gitcheck"
)

// CheckPairCheckout verifies the pinned base, allowed paths and test integrity.
// The caller holds the run lock and validates authorization before calling it.
func CheckPairCheckout(ctx context.Context, repo gitcheck.Repository, root, branch, base, requested, part string, allowed []string) (string, gitcheck.TestWeakeningReport, error) {
	var empty gitcheck.TestWeakeningReport
	head, err := repo.WorktreeHead(ctx, root, branch)
	if err != nil {
		return "", empty, err
	}
	sha := strings.TrimSpace(requested)
	if sha == "" {
		sha = head
	} else if sha != head {
		return "", empty, fmt.Errorf("Указанный SHA не совпадает с HEAD рабочего дерева")
	}
	if !repo.Contains(ctx, base, sha) {
		return "", empty, fmt.Errorf("HEAD не содержит исходный коммит pair-запуска")
	}
	if err := repo.CheckDiff(ctx, base, sha, allowed); err != nil {
		return "", empty, fmt.Errorf("%s: %w", part, err)
	}
	report, err := repo.CheckTestWeakening(ctx, base, sha)
	if err != nil {
		return "", empty, fmt.Errorf("Проверка ослабления тестов не выполнена: %w", err)
	}
	return sha, report, nil
}
