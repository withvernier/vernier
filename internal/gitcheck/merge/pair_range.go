package merge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/gitcheck/gitcmd"
)

const maxAcceptedPairRangeCommits = 4096

// AcceptedPairRange pins the verified linear commit chain for one accepted pair candidate.
type AcceptedPairRange struct {
	BaseSHA string
	TipSHA  string
	TreeSHA string
	Commits []string
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func (r Engine) checkIncomingCommits(
	ctx context.Context,
	sha string,
	commits []string,
	pending map[string]*Candidate,
	blocked map[string]string,
) error {
	scoped, err := r.expandAcceptedPairRanges(ctx, sha, commits, pending)
	if err != nil {
		return err
	}
	var accepted map[string]bool
	var head string
	var headLoaded bool
	for _, id := range commits {
		if reason := blocked[id]; reason != "" {
			return errors.New(reason)
		}
		if pending[id] != nil || scoped[id] {
			continue
		}
		if accepted == nil {
			accepted = buildAcceptedCommitMap(pending, blocked)
		}
		if !headLoaded {
			if h, err := r.Head(ctx, r.Branch); err == nil {
				head = h
			}
			headLoaded = true
		}
		if head != "" {
			check := r.CheckStack(ctx, id, head, accepted)
			switch check.Status {
			case StackCheckVerified:
				continue
			case StackCheckBlockedParent:
				if stackErr := formatBlockedStackError(id, check.BlockedParents, blocked); stackErr != nil {
					return stackErr
				}
			}
		}
		return errors.New("В ветке есть коммит без подтверждённой приёмки " + shortSHA(id) + ".")
	}
	return nil
}

func buildAcceptedCommitMap(pending map[string]*Candidate, blocked map[string]string) map[string]bool {
	accepted := make(map[string]bool, len(pending)+len(blocked))
	for sha, c := range pending {
		accepted[sha] = c != nil && blocked[sha] == ""
	}
	for sha, reason := range blocked {
		if reason != "" {
			accepted[sha] = false
		}
	}
	return accepted
}

func formatBlockedStackError(stackSHA string, blockedParents []string, blocked map[string]string) error {
	if len(blockedParents) == 0 {
		return nil
	}
	parts := make([]string, 0, len(blockedParents))
	for _, parent := range blockedParents {
		reason := blocked[parent]
		if reason == "" {
			return nil
		}
		parts = append(parts, fmt.Sprintf("родитель %s заблокирован (%s)", shortSHA(parent), reason))
	}
	return fmt.Errorf("Vernier stack v1 %s: %s", shortSHA(stackSHA), strings.Join(parts, "; "))
}

func (r Engine) expandAcceptedPairRanges(
	ctx context.Context,
	sha string,
	commits []string,
	pending map[string]*Candidate,
) (map[string]bool, error) {
	var scoped map[string]bool
	seen := make(map[string]bool)
	expand := func(id string) error {
		if seen[id] {
			return nil
		}
		seen[id] = true
		cand := pending[id]
		if cand == nil || cand.AcceptedRange == nil {
			return nil
		}
		verified, err := r.verifyAcceptedPairRange(ctx, id, cand.AcceptedRange)
		if err != nil {
			return err
		}
		if scoped == nil {
			scoped = verified
			return nil
		}
		for cid := range verified {
			scoped[cid] = true
		}
		return nil
	}
	if err := expand(sha); err != nil {
		return nil, err
	}
	for _, id := range commits {
		if err := expand(id); err != nil {
			return nil, err
		}
	}
	return scoped, nil
}

func (r Engine) verifyAcceptedPairRange(ctx context.Context, sha string, ar *AcceptedPairRange) (map[string]bool, error) {
	if ar == nil {
		return nil, nil
	}
	if !gitcmd.SHAPattern.MatchString(ar.BaseSHA) || !gitcmd.SHAPattern.MatchString(ar.TipSHA) || !gitcmd.SHAPattern.MatchString(ar.TreeSHA) {
		return nil, errors.New("Принятый диапазон pair повреждён: некорректные SHA.")
	}
	if ar.TipSHA != sha {
		return nil, fmt.Errorf("Вершина диапазона pair %s не совпадает с принятым коммитом %s.", shortSHA(ar.TipSHA), shortSHA(sha))
	}
	if ar.BaseSHA == ar.TipSHA {
		return nil, errors.New("Принятый диапазон pair пуст: база совпадает с вершиной.")
	}
	if len(ar.Commits) == 0 || len(ar.Commits) > maxAcceptedPairRangeCommits {
		return nil, errors.New("Принятый диапазон pair не содержит допустимого списка коммитов.")
	}
	for _, c := range ar.Commits {
		if !gitcmd.SHAPattern.MatchString(c) {
			return nil, errors.New("Принятый диапазон pair повреждён: некорректный SHA коммита.")
		}
	}
	if ar.Commits[len(ar.Commits)-1] != ar.TipSHA {
		return nil, errors.New("Последний коммит диапазона pair не совпадает с принятой вершиной.")
	}
	shallow, err := r.Run(ctx, "rev-parse", "--is-shallow-repository")
	if err != nil || shallow != "false" {
		return nil, errors.New("Неполная история локального репозитория (shallow clone): слияние pair-диапазона остановлено.")
	}
	if err := r.CheckCommit(ctx, ar.BaseSHA); err != nil {
		return nil, errors.New("Базовый коммит принятого диапазона pair недоступен: история изменена или неполна.")
	}
	if err := r.CheckCommit(ctx, ar.TipSHA); err != nil {
		return nil, errors.New("Вершина принятого диапазона pair недоступна: история изменена или неполна.")
	}
	treeSHA, err := r.CommitTreeSHA(ctx, ar.TipSHA)
	if err != nil {
		return nil, errors.New("Не удалось проверить tree_sha вершины принятого диапазона pair.")
	}
	if treeSHA != ar.TreeSHA {
		return nil, fmt.Errorf("Изменился tree_sha вершины принятого диапазона pair %s (%s != %s).", shortSHA(ar.TipSHA), shortSHA(treeSHA), shortSHA(ar.TreeSHA))
	}
	linear, err := r.listLinearPairRangeCommits(ctx, ar.BaseSHA, ar.TipSHA)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(linear, ar.Commits) {
		return nil, errors.New("История коммитов принятого диапазона pair не совпадает с зафиксированной при приёмке.")
	}
	scoped := make(map[string]bool, len(ar.Commits))
	for _, id := range ar.Commits {
		scoped[id] = true
	}
	return scoped, nil
}

func (r Engine) listLinearPairRangeCommits(ctx context.Context, base, tip string) ([]string, error) {
	ancestor, err := r.IsAncestor(ctx, base, tip)
	if err != nil {
		return nil, errors.New("Не удалось проверить происхождение вершины принятого диапазона pair.")
	}
	if !ancestor {
		return nil, errors.New("История принятого диапазона pair изменена: вершина не происходит от базового коммита.")
	}
	raw, err := r.Run(ctx, "rev-list", "--reverse", "--parents", "--max-count="+strconv.Itoa(maxAcceptedPairRangeCommits+1), base+".."+tip, "--")
	if err != nil {
		return nil, errors.New("Не удалось прочитать историю коммитов принятого диапазона pair.")
	}
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("В принятом диапазоне pair нет коммитов относительно базы.")
	}
	lines := strings.Split(raw, "\n")
	if len(lines) > maxAcceptedPairRangeCommits {
		return nil, fmt.Errorf("Слишком много коммитов в принятом диапазоне pair (более %d).", maxAcceptedPairRangeCommits)
	}
	parsed := make([][]string, 0, len(lines))
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) == 0 || !gitcmd.SHAPattern.MatchString(fields[0]) {
			return nil, errors.New("Не удалось разобрать историю коммитов принятого диапазона pair.")
		}
		sha := fields[0]
		parents := fields[1:]
		if len(parents) > 1 {
			return nil, fmt.Errorf("В принятом диапазоне pair обнаружен merge-коммит %s: слияние остановлено.", shortSHA(sha))
		}
		if len(parents) == 0 {
			return nil, fmt.Errorf("В принятом диапазоне pair обнаружен коммит %s без родителя: история неполна.", shortSHA(sha))
		}
		parsed = append(parsed, fields)
	}
	commits := make([]string, 0, len(parsed))
	expectedParent := base
	for _, fields := range parsed {
		sha, parent := fields[0], fields[1]
		if !gitcmd.SHAPattern.MatchString(parent) || parent != expectedParent {
			return nil, fmt.Errorf("История принятого диапазона pair не является линейной цепочкой от %s до %s.", shortSHA(base), shortSHA(tip))
		}
		commits = append(commits, sha)
		expectedParent = sha
	}
	if expectedParent != tip {
		return nil, errors.New("Цепочка коммитов принятого диапазона pair не сходится к вершине.")
	}
	return commits, nil
}
