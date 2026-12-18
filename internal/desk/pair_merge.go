package desk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

func (a *App) tryPairAutoMerge(ctx context.Context, repo gitcheck.Repository, taskID string, reqID int64, branch, sha string) (bool, error) {
	mCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	if resolved, ok := a.repoForBranch(repo.Key, repo.Branch); ok {
		repo = resolved
	}
	unlock, err := lockRepoMerge(mCtx, repo.Path)
	if err != nil {
		return false, err
	}
	defer unlock()

	var data json.RawMessage
	if err := a.db.QueryRow(mCtx, stateQuery).Scan(&data); err != nil {
		return false, err
	}
	var matched *gitcheck.Integration
	for _, plan := range a.integrations(mCtx, data) {
		if plan.SHA != sha || plan.Source != branch || !plan.CanMerge || len(plan.Warnings) != 0 || plan.MergeBlocked != "" {
			continue
		}
		if repo.Branch != "" && plan.Target != "" && plan.Target != repo.Branch {
			continue
		}
		p := plan
		matched = &p
		break
	}
	if matched == nil {
		return false, errors.New("автоматическое fast-forward слияние недоступно; выполните слияние через Почту")
	}
	if matched.MergeMode == gitcheck.MergeModeThreeWay {
		return false, errors.New("целевая ветка разошлась (требуется 3-way merge в Почте)")
	}
	targetBranch := strings.TrimSpace(matched.Target)
	if targetBranch != "" {
		repo.Branch = targetBranch
	} else {
		targetBranch = repo.Branch
	}
	if err := repo.Integrate(mCtx, *matched); err != nil {
		return false, err
	}
	appliedSHA, err := repo.Head(mCtx, targetBranch)
	if err != nil || appliedSHA == "" {
		appliedSHA = sha
	}
	if err := dbgen.New(a.db).PairInsertMergeLog(mCtx, dbgen.PairInsertMergeLogParams{
		Repo:       repo.Key,
		Branch:     targetBranch,
		AppliedSha: appliedSHA,
		SourceSha:  sha,
		TaskID:     taskID,
		RequestID:  reqID,
	}); err != nil {
		return false, err
	}
	_ = a.observeGit(mCtx)
	return true, nil
}
