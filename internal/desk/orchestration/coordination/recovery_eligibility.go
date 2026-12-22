package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/schedule"
)

func effectiveTaskPrefix(app *Services) string {
	if app == nil || app.BranchResolver == nil {
		return schedule.DefaultTaskPrefix
	}
	return app.LoadActivePolicy().EffectiveTaskPrefix()
}

func (c *Engine) LoadScheduleSnapshot(ctx context.Context) (schedule.Snapshot, error) {
	var rawState json.RawMessage
	if err := c.app.DB.QueryRow(ctx, c.app.StateQuery).Scan(&rawState); err != nil {
		return schedule.Snapshot{}, fmt.Errorf("read desk state: %w", err)
	}
	repos := make(map[string]schedule.Repo, len(c.app.Repos))
	for k, r := range c.app.Repos {
		repos[k] = schedule.Repo{Path: r.Path, Branch: r.Branch}
	}
	if activeRepo, ok := c.app.ActiveRepo(); ok && activeRepo.Key != "" {
		repos[activeRepo.Key] = schedule.Repo{Path: activeRepo.Path, Branch: activeRepo.Branch}
	}
	snap, err := schedule.DecodeSnapshotWithPrefix(rawState, repos, effectiveTaskPrefix(c.app))
	if err != nil {
		return schedule.Snapshot{}, err
	}
	if activeBranch := c.app.ActiveBranch(); activeBranch != "" {
		snap.ActiveBranch = activeBranch
		if c.app.Project != "" {
			if repo, ok := snap.Repos[c.app.Project]; ok {
				repo.Branch = activeBranch
				snap.Repos[c.app.Project] = repo
			}
		}
	}
	c.applyTaskPriorities(&snap)
	snap.LoadRepoDerivedPaths(ctx)
	return snap, nil
}

type recoveryEligibility struct {
	snap     schedule.Snapshot
	eligible map[[2]string]schedule.Part
	blocked  map[[2]string]string
	occupied []occupiedPartScope
}

func (c *Engine) loadRecoveryEligibility(ctx context.Context, q *dbgen.Queries) (recoveryEligibility, error) {
	snap, err := c.LoadScheduleSnapshot(ctx)
	if err != nil {
		return recoveryEligibility{}, err
	}
	admission, err := schedule.Assess(ctx, snap, "", schedule.Options{})
	if err != nil {
		return recoveryEligibility{}, err
	}
	active, err := q.CoordinatorListActiveDispatches(ctx)
	if err != nil {
		return recoveryEligibility{}, err
	}
	for _, row := range active {
		if row.Status != coordinator.DispatchPendingConfirm {
			if _, err := deskkit.DecodeRunPaths(row.Paths); err != nil {
				return recoveryEligibility{}, err
			}
		}
	}
	return NewRecoveryEligibility(snap, admission, active), nil
}

func NewRecoveryEligibility(snap schedule.Snapshot, admission schedule.Admission, active []dbgen.CoordinatorDispatch) recoveryEligibility {
	e := recoveryEligibility{
		snap:     snap,
		eligible: make(map[[2]string]schedule.Part, len(admission.Eligible)),
		blocked:  make(map[[2]string]string, len(admission.Waiting)+len(admission.Active)),
		occupied: CollectOccupiedScopes(admission.Active, active),
	}
	for _, part := range admission.Eligible {
		e.eligible[[2]string{part.Task, part.Part}] = part
	}
	for _, part := range admission.Waiting {
		e.blocked[[2]string{part.Task, part.Part}] = part.Reasons[0].Code
	}
	for _, run := range admission.Active {
		e.blocked[[2]string{run.Task, run.Part}] = "part_already_running"
	}
	return e
}

func (e recoveryEligibility) Check(prev dbgen.CoordinatorDispatch) (schedule.Part, string) {
	key := [2]string{prev.TaskKey, prev.PartKey}
	if reason := e.blocked[key]; reason != "" {
		return schedule.Part{}, reason
	}
	part, ok := e.eligible[key]
	if !ok {
		return schedule.Part{}, "part_not_eligible"
	}
	if part.Plan != prev.PlanVersion || (prev.Repo != "" && part.Repo != prev.Repo) {
		return schedule.Part{}, "dispatch_outdated"
	}
	if HasOccupiedScopeConflict(e.occupied, part.Repo, part.Paths, e.snap.DerivedPathsFor(part.Repo, part.Branch)...) {
		return schedule.Part{}, "active_path_conflict"
	}
	return part, ""
}

// checkRecoveryClaim keeps the eligibility snapshot current until the successor is inserted.
func (c *Engine) checkRecoveryClaim(
	ctx context.Context, tx pgx.Tx, q *dbgen.Queries, prev dbgen.CoordinatorDispatch, holder string, rev int64,
) (dbgen.RunGetStartCandidateRow, error) {
	var zero dbgen.RunGetStartCandidateRow
	repoKey := c.app.Project
	if repoKey == "" || (prev.Repo != "" && prev.Repo != repoKey) || prev.TaskID == nil {
		return zero, deskkit.Stale
	}
	if err := q.LockRepoAdvisory(ctx, repoKey); err != nil {
		return zero, err
	}
	now, err := q.LockDeskRevForShare(ctx)
	if err != nil {
		return zero, err
	}
	if now != rev {
		return zero, deskkit.Stale
	}
	cmd := Command{Task: *prev.TaskID, Part: prev.PartKey, Plan: int(prev.PlanVersion), Holder: holder, Root: prev.WorktreePath, Branch: prev.Branch}
	w := c.app.NewWork(ctx, tx)
	if err := w.CheckCritical(cmd.Task, cmd.Part); err != nil {
		return zero, err
	}
	candidate, err := q.RunGetStartCandidate(ctx, dbgen.RunGetStartCandidateParams{TaskID: cmd.Task, Part: cmd.Part})
	if errors.Is(err, pgx.ErrNoRows) {
		return zero, deskkit.Stale
	}
	if err != nil {
		return zero, err
	}
	scope, err := w.CheckStartAdmission(cmd, candidate)
	if err != nil {
		return zero, err
	}
	repo, _ := c.app.RepoForBranch(candidate.Repo, candidate.TargetBranch)
	derived := schedule.RepoDerivedPaths(ctx, schedule.Repo{Path: repo.Path, Branch: repo.Branch})
	if err := w.CheckOverlap(candidate.Repo, cmd.Part, scope, 0, derived...); err != nil {
		return zero, err
	}
	if err := w.CheckStartOccupation(q, cmd, holder); err != nil {
		return zero, err
	}
	if err := checkRecoveryDispatchOccupation(ctx, q, prev, candidate.Repo, scope, derived); err != nil {
		return zero, err
	}
	return candidate, nil
}

func checkRecoveryDispatchOccupation(
	ctx context.Context, q *dbgen.Queries, prev dbgen.CoordinatorDispatch, repo string, scope, derived []string,
) error {
	rows, err := q.CoordinatorListActiveDispatches(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.Status == coordinator.DispatchPendingConfirm {
			continue
		}
		if row.TaskKey == prev.TaskKey && row.PartKey == prev.PartKey {
			return errDispatchAlreadyResumed
		}
		paths, err := deskkit.DecodeRunPaths(row.Paths)
		if err != nil {
			return err
		}
		if HasOccupiedScopeConflict([]occupiedPartScope{{repo: row.Repo, paths: paths}}, repo, scope, derived...) {
			return deskkit.Problem("Пути восстановления заняты активным запуском Координатора")
		}
	}
	return nil
}

func HasOccupiedScopeConflict(occupied []occupiedPartScope, repo string, paths []string, derived ...string) bool {
	for _, occ := range occupied {
		switch {
		case occ.repo == "" || repo == "":
			if len(schedule.NonDerivedOverlappingPaths(paths, occ.paths, nil)) > 0 {
				return true
			}
		case occ.repo == repo:
			if len(schedule.NonDerivedOverlappingPaths(paths, occ.paths, derived)) > 0 {
				return true
			}
		}
	}
	return false
}
