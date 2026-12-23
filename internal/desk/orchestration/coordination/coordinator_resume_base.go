package coordination

import (
	"context"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

// Only a supervisor that owns Git worktrees knows how to validate a saved
// checkout. This check is an optimization, never a substitute for admission
// in the claim transaction and StartWorkRun.
type autoResumeBaseChecker interface {
	checkAutoResumeBase(context.Context, *dbgen.Queries, dbgen.CoordinatorDispatch, schedule.Part) (bool, error)
}

func (s *DeskCoordinatorSupervisor) checkAutoResumeBase(ctx context.Context, q *dbgen.Queries, prev dbgen.CoordinatorDispatch, part schedule.Part) (bool, error) {
	repo, err := s.ResolveDispatchRepo(part.Repo)
	if err != nil {
		return false, err
	}
	if part.Branch != "" && repo.Branch != part.Branch {
		return false, nil
	}
	rows, err := q.CandidateListPendingParts(ctx, dbgen.CandidateListPendingPartsParams{Repo: repo.Key, Branch: repo.Branch})
	if err != nil {
		return false, err
	}
	ok := canReuseCheckout(ctx, repo, prev, part, rows)
	return ok, ctx.Err()
}

// An obsolete base is not a failed agent launch. Decline the resume before
// claiming it so the ordinary dispatcher can create a separate worktree.
// Never reset, move, or delete the original branch or uncommitted changes.
func canReuseCheckout(ctx context.Context, repo gitcheck.Repository, prev dbgen.CoordinatorDispatch, part schedule.Part, rows []dbgen.CandidateListPendingPartsRow) bool {
	if ctx.Err() != nil {
		return false
	}
	_, head, _, err := CoordinatorWorktrees().ValidateResume(ctx, repo, prev.WorktreePath, prev.Branch)
	if err != nil {
		return false
	}
	if part.StackBase != nil {
		saved := MapDispatchRow(prev)
		if coord.CheckLaunchStack(ctx, repo, &saved, part.StackBase) != nil || !repo.Contains(ctx, saved.StackBaseSHA, head) {
			return false
		}
	} else if prev.StackBasePart != "" || prev.StackBaseSha != "" {
		return false
	}
	accepted := make(map[string]bool, len(rows))
	for _, row := range rows {
		// Outstanding review always overrides an acceptance of the same SHA.
		if _, seen := accepted[row.Sha]; !seen || row.State == "review" {
			accepted[row.Sha] = row.State == "accepted"
		}
	}
	_, err = repo.CheckCandidate(ctx, prev.Branch, head, accepted, false)
	return err == nil
}
