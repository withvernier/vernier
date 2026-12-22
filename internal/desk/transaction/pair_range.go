package transaction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

func shortPairSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func (w Work) checkPairRangeProvenanceAndBlocked(
	repo gitcheck.Repository,
	run dbgen.PairLockActiveRunRow,
	pairRange gitcheck.PairCommitRange,
	allowedPaths []string,
) error {
	if msg, found, err := w.describeBlockedPairCommit(run.Repo, run.TaskID, pairRange.Commits); err != nil {
		return err
	} else if found {
		return problem(msg)
	}

	div := repo.CheckDivergence(w.Context, "", run.Branch, pairRange.TipSHA)
	if div.Status == gitcheck.DivergenceUnverified {
		return problem("не удалось проверить происхождение ветки: " + div.Reason)
	}
	if div.Status == gitcheck.DivergenceConflict {
		return problem(fmt.Sprintf(
			"конфликт с целевой веткой %s (%s): %s. Синхронизируйте ветку до приёмки",
			repo.Branch, shortPairSHA(div.TargetSHA), strings.Join(div.Conflicts, ", "),
		))
	}

	beforeBase, err := repo.CommitsBeforeBase(w.Context, div.TargetSHA, pairRange.BaseSHA)
	if err != nil {
		return problem(err.Error())
	}
	if len(beforeBase) > 0 {
		if err := w.checkPairCommitsBeforeBase(repo, run, beforeBase); err != nil {
			return err
		}
	}
	effectiveScope := pairRange.TouchedPaths
	if len(effectiveScope) == 0 {
		effectiveScope = allowedPaths
	} else if norm, normErr := gitcheck.NormalizeScope(effectiveScope); normErr == nil && len(norm) > 0 {
		effectiveScope = norm
	}
	if err := w.checkPairPendingOutside(dbgen.New(w.Tx), repo, run.TaskID, run.Part, div.TargetSHA, pairRange.TipSHA, effectiveScope, true); err != nil {
		return err
	}
	if !repo.StillCurrent(w.Context, div) {
		return stale
	}
	return nil
}

func (w Work) checkPairPendingOutside(
	q *dbgen.Queries,
	repo gitcheck.Repository,
	taskID, part, targetSHA, commitSHA string,
	scope []string,
	submitting bool,
) error {
	if len(scope) == 0 {
		return nil
	}
	rows, err := q.CandidateListPendingParts(w.Context, dbgen.CandidateListPendingPartsParams{
		Repo:   repo.Key,
		Branch: repo.Branch,
	})
	if err != nil {
		return err
	}
	if !hasOtherPendingPairRows(rows, taskID, part) {
		return nil
	}
	if targetSHA == "" {
		targetSHA, err = repo.Head(w.Context, repo.Branch)
		if err != nil {
			return problem("не удалось определить вершину целевой ветки " + repo.Branch + ": " + err.Error())
		}
	}
	var derived []string
	if !submitting {
		if rules, rErr := schedule.LoadDerivedRules(w.Context, schedule.Repo{Path: repo.Path, Branch: repo.Branch}, targetSHA); rErr == nil {
			for _, rule := range rules {
				derived = append(derived, rule.Paths...)
			}
		}
	}
	for _, row := range rows {
		if taskID != "" && row.TaskID == taskID && row.Part == part {
			continue
		}
		rowPaths := reviewpolicy.JSONPathsToStrings(row.Paths)
		overlap := schedule.NonDerivedOverlappingPaths(scope, rowPaths, derived)
		if len(overlap) == 0 {
			continue
		}
		outside, err := repo.PendingOutside(w.Context, row.Sha, targetSHA, commitSHA)
		if err != nil {
			return problem(fmt.Sprintf("%s: VRN-%d %s (%.7s): %s", part, RunTaskNumber(row.Number), row.Part, row.Sha, err))
		}
		if !outside {
			continue
		}
		if row.State == "accepted" {
			actual := merge.AcceptedCommitPaths(w.Context, repo, targetSHA, row.Sha, rowPaths)
			overlap = schedule.NonDerivedOverlappingPaths(scope, actual, derived)
			if len(overlap) == 0 {
				continue
			}
		}
		return problem(fmt.Sprintf("%s: пересечение с VRN-%d %s. Коммит %.7s. %s Дождитесь включения результата или уточните область работы.", part, RunTaskNumber(row.Number), row.Part, row.Sha, merge.OverlapReason(overlap)))
	}
	return nil
}

func hasOtherPendingPairRows(rows []dbgen.CandidateListPendingPartsRow, taskID, part string) bool {
	for _, row := range rows {
		if taskID == "" || row.TaskID != taskID || row.Part != part {
			return true
		}
	}
	return false
}

func (w Work) checkPairCommitsBeforeBase(
	repo gitcheck.Repository,
	run dbgen.PairLockActiveRunRow,
	beforeBase []string,
) error {
	rows, err := dbgen.New(w.Tx).CandidateListPendingParts(w.Context, dbgen.CandidateListPendingPartsParams{
		Repo:   repo.Key,
		Branch: repo.Branch,
	})
	if err != nil {
		return err
	}
	accepted := make(map[string]bool, len(rows))
	for _, row := range rows {
		if _, seen := accepted[row.Sha]; !seen || row.State == "review" {
			accepted[row.Sha] = row.State == "accepted"
		}
	}
	for _, id := range beforeBase {
		if accepted[id] {
			continue
		}
		if msg, found, bErr := w.describeBlockedPairCommit(run.Repo, run.TaskID, []string{id}); bErr != nil {
			return bErr
		} else if found {
			return problem(msg)
		}
		return problem(fmt.Sprintf("в истории до базы pair-запуска обнаружен непринятый коммит %s: приёмка остановлена", shortPairSHA(id)))
	}
	return nil
}

func (w Work) describeBlockedPairCommit(repoKey, taskID string, commits []string) (string, bool, error) {
	if len(commits) == 0 {
		return "", false, nil
	}
	row, err := dbgen.New(w.Tx).PairFindBlockedCommit(w.Context, dbgen.PairFindBlockedCommitParams{
		Repo:    repoKey,
		Commits: commits,
		TaskID:  taskID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	taskKey := fmt.Sprintf("VRN-%d", RunTaskNumber(row.Number))
	partLabel := strings.TrimSpace(row.Part)
	if partLabel != "" {
		taskKey += " " + partLabel
	}
	switch row.Status {
	case "return":
		return fmt.Sprintf("в диапазоне найден заблокированный коммит %s (%s, возвращён на доработку): приёмка pair остановлена", shortPairSHA(row.Sha), taskKey), true, nil
	case "review":
		return fmt.Sprintf("в диапазоне найден чужой коммит %s (%s, ожидает проверки): приёмка pair остановлена", shortPairSHA(row.Sha), taskKey), true, nil
	default:
		return fmt.Sprintf("в диапазоне найден чужой коммит %s другой задачи (%s): приёмка pair остановлена", shortPairSHA(row.Sha), taskKey), true, nil
	}
}

func (w Work) recordPairResultRange(requestID int64, repoKey string, pairRange gitcheck.PairCommitRange) error {
	commitsJSON, err := json.Marshal(pairRange.Commits)
	if err != nil {
		return err
	}
	return dbgen.New(w.Tx).PairInsertResultRange(w.Context, dbgen.PairInsertResultRangeParams{
		RequestID: requestID,
		Repo:      repoKey,
		BaseSha:   pairRange.BaseSHA,
		TipSha:    pairRange.TipSHA,
		TreeSha:   pairRange.TreeSHA,
		Commits:   json.RawMessage(commitsJSON),
	})
}

func (a *Services) reverifyPairRangeBeforeMerge(
	ctx context.Context,
	repo gitcheck.Repository,
	root, branch string,
	pairRange gitcheck.PairCommitRange,
) error {
	head, err := repo.WorktreeHead(ctx, root, branch)
	if err != nil {
		return err
	}
	if head != pairRange.TipSHA {
		return fmt.Errorf(
			"вершина ветки %s изменилась перед слиянием: принят %s, сейчас %s",
			branch, shortPairSHA(pairRange.TipSHA), shortPairSHA(head),
		)
	}
	return repo.VerifyPairRangeMatch(ctx, pairRange)
}

func (a *Services) runPairAutoMerge(
	ctx context.Context,
	repo gitcheck.Repository,
	resp *PairFinishResponse,
	runRoot, branch string,
	pairRange gitcheck.PairCommitRange,
) {
	if verifyErr := a.reverifyPairRangeBeforeMerge(ctx, repo, runRoot, branch, pairRange); verifyErr != nil {
		resp.ReadyToMerge = false
		resp.MergeError = verifyErr.Error()
		return
	}
	merged, mergeErr := a.TryPairAutoMerge(ctx, repo, *resp, branch, pairRange.TipSHA)
	if merged {
		resp.Merged = true
		resp.MergeKind = "pair"
		return
	}
	if mergeErr != nil {
		resp.ReadyToMerge = false
		resp.MergeError = mergeErr.Error()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			resp.MergeError = "Время автоматического слияния истекло. Сверьте Git и выполните слияние через Почту."
		}
	}
}
