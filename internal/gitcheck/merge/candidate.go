package merge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"vernier/internal/gitcheck/gitcmd"
)

// CheckCandidate verifies every incoming parent, even those before the run base.
func (r Engine) CheckCandidate(ctx context.Context, branch, tip string, accepted map[string]bool, submitting bool) (Divergence, error) {
	d := r.CheckDivergence(ctx, "", branch, tip)
	if d.Status == DivergenceUnverified {
		return d, fmt.Errorf("не удалось проверить ветку: %s", d.Reason)
	}
	if !submitting && d.Ahead == 0 && d.Behind > 0 {
		return d, fmt.Errorf("база устарела. Начните работу от текущей вершины %s (%.7s)", r.Branch, d.TargetSHA)
	}
	list, err := r.Run(ctx, "rev-list", "--topo-order", "--max-count=4097", tip, "^"+d.TargetSHA, "--")
	commits := strings.Fields(list)
	if err != nil || len(commits) > 4096 || len(commits) != d.Ahead {
		return d, errors.New("не удалось проверить все входящие коммиты")
	}
	for _, id := range commits {
		if !gitcmd.SHAPattern.MatchString(id) {
			return d, errors.New("не удалось проверить SHA")
		}
		if accepted[id] || submitting && id == tip || r.VerifiedStack(ctx, id, d.TargetSHA, accepted) {
			continue
		}
		if submitting {
			return d, fmt.Errorf("нет приёмки коммита %.7s. Запуск сохранён. Предъявите полное исправление одним коммитом от проверенной базы запуска, сохранив прежние версии", id)
		}
		return d, fmt.Errorf("нет приёмки коммита %.7s. Сохраните прежнюю ветку. Запустите работу на новой ветке от %s или принятой версии, затем перенесите исправление целиком", id, r.Branch)
	}
	if d.Status == DivergenceConflict {
		return d, fmt.Errorf("конфликт с %s (%.7s): %s. Сверьте изменения до сдачи", r.Branch, d.TargetSHA, strings.Join(d.Conflicts, ", "))
	}
	if !r.StillCurrent(ctx, d) {
		return d, errors.New("вершины веток изменились. Повторите проверку")
	}
	return d, nil
}

// StillCurrent rechecks both references after a read-only comparison.
func (r Engine) StillCurrent(ctx context.Context, d Divergence) bool {
	head, e := r.Head(ctx, d.Branch)
	if e != nil || head != d.BranchSHA || d.Target != r.Branch {
		return false
	}
	target, e := r.Head(ctx, r.Branch)
	return e == nil && target == d.TargetSHA
}
