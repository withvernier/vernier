package desk

import (
	"context"
	"fmt"
	"maps"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

type watchedBranch struct{ Task, Branch string }
type branchPair struct{ targetBranch, target, tip string }

// Cache only successful checks of live pairs. Persistent deduplication lives in message.
func (a *App) checkBranches(ctx context.Context, seen map[watchedBranch]branchPair) error {
	repos := a.watchedRepos(ctx, true)
	if len(repos) == 0 {
		clear(seen)
		return nil
	}
	live := make(map[watchedBranch]branchPair)
	for _, r := range repos {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rows, err := dbgen.New(a.db).BranchNoticeListWatched(ctx, dbgen.BranchNoticeListWatchedParams{
			Repo:   r.Key,
			Branch: r.Branch,
		})
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			continue
		}
		target, err := r.Head(ctx, r.Branch)
		if err != nil {
			return err
		}
		for _, row := range rows {
			b := watchedBranch{Task: row.Task, Branch: row.Branch}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			tip, err := r.Head(ctx, b.Branch)
			if err != nil {
				continue
			}
			pair := branchPair{targetBranch: r.Branch, target: target, tip: tip}
			if seen[b] != pair {
				d := r.CheckDivergence(ctx, target, b.Branch, tip)
				if d.Status == gitcheck.DivergenceUnverified {
					continue
				}
				if d.Status == gitcheck.DivergenceConflict {
					if err := a.recordConflictForRepo(ctx, r, b, d); err != nil {
						return err
					}
				}
			}
			live[b] = pair
		}
	}
	clear(seen)
	maps.Copy(seen, live)
	return nil
}

func (a *App) recordConflict(ctx context.Context, b watchedBranch, d gitcheck.Divergence) error {
	r, ok := a.repoForBranch(a.project, d.Target)
	if !ok {
		return nil
	}
	return a.recordConflictForRepo(ctx, r, b, d)
}

func (a *App) recordConflictForRepo(ctx context.Context, r gitcheck.Repository, b watchedBranch, d gitcheck.Divergence) error {
	if d.Status != gitcheck.DivergenceConflict || b.Branch != d.Branch || !r.StillCurrent(ctx, d) {
		return nil
	}
	const account = "git-conflict"
	key := b.Task + "/" + d.TargetSHA + "/" + d.BranchSHA
	return pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		w := work{ctx, tx, a}
		if _, err := q.LockDeskRevForUpdate(ctx); err != nil {
			return err
		}
		state, err := q.BranchNoticeCheckConflictState(ctx, dbgen.BranchNoticeCheckConflictStateParams{
			Repo:       r.Key,
			Branch:     r.Branch,
			TaskID:     b.Task,
			WorkBranch: b.Branch,
			Account:    account,
			ExternalID: key,
		})
		if err != nil || !state.Active || state.Exists {
			return err
		}
		if !r.StillCurrent(ctx, d) {
			return nil
		}
		msg := Command{Task: b.Task, ID: state.Root, Sender: "Git", Title: "Конфликты с целевой веткой",
			Body: fmt.Sprintf("Ветка %s (%.7s) конфликтует с %s (%.7s). Проверьте файлы до сдачи или слияния.\n\n%s", d.Branch, d.BranchSHA, d.Target, d.TargetSHA, formatOverlapPaths(d.Conflicts))}
		if _, _, err = w.receiveID(msg, account, key); err != nil {
			return err
		}
		_, err = q.BumpDeskRev(ctx)
		return err
	})
}
