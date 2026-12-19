package desk

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
)

// isStandaloneProposalReceive reports whether c creates a brand-new proposal
// letter that is neither attached to an existing task nor replying to a letter.
func isStandaloneProposalReceive(c Command, lockedTasks []string) bool {
	return c.Action == "receive" && strings.TrimSpace(c.Task) == "" && c.ID == 0 && len(lockedTasks) == 0
}

// checkGlobalActionRev enforces revision CAS for non-per-task actions.
// Brand-new standalone proposals use rev-floor (1 <= c.Rev <= globalRev) so
// unrelated parallel waves do not trigger spurious 409 conflicts.
func checkGlobalActionRev(c Command, lockedTasks []string, globalRev int64) error {
	if isStandaloneProposalReceive(c, lockedTasks) {
		return validateMergeRevFloor(c.Rev, globalRev)
	}
	if globalRev != c.Rev {
		return stale
	}
	return nil
}

// A single review may outlive unrelated desk activity. Re-read the pending
// request while holding the item and desk locks. Never trust a caller-provided
// task ID as proof of the request's owner.
func checkSingleReviewRev(ctx context.Context, q *dbgen.Queries, c Command, locked []string, updated, global int64) error {
	if (c.Action != "approve" && c.Action != "return") || c.ID <= 0 || c.Publish || len(c.Decisions) != 0 ||
		len(locked) != 1 || updated <= 0 || updated > c.Rev || c.Rev >= global {
		return stale
	}
	if task := strings.TrimSpace(c.Task); task != "" && task != locked[0] {
		return stale
	}
	owner, err := q.SubmitGetInboxTaskID(ctx, c.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return stale
	}
	if err != nil {
		return err
	}
	if owner != locked[0] {
		return stale
	}
	return nil
}

// checkActionRevFloor validates per-task CAS for a locked task row. When
// itemUpdatedRev advanced past c.Rev, start/submit may still proceed if the
// approved plan and target part remain unchanged (sibling-part CAS).
func checkActionRevFloor(ctx context.Context, q *dbgen.Queries, c Command, itemUpdatedRev, globalRev int64) error {
	if err := validateMergeRevFloor(c.Rev, globalRev); err != nil {
		return err
	}
	if itemUpdatedRev <= c.Rev {
		return nil
	}
	if q == nil || strings.TrimSpace(c.Part) == "" || (c.Action != "start" && c.Action != "submit") {
		return stale
	}
	// A live sibling does not prove what changed since the caller's snapshot.
	// Require a continuous history starting no later than its revision.
	ok, err := q.OnlySiblingPartsChanged(ctx, dbgen.OnlySiblingPartsChangedParams{
		TaskID: c.Task, Part: c.Part, ItemRev: itemUpdatedRev, Rev: c.Rev,
	})
	if err != nil {
		return err
	}
	if !ok {
		return stale
	}
	switch c.Action {
	case "start":
		return checkSiblingStartRevFloor(ctx, q, c)
	case "submit":
		return checkSiblingSubmitRevFloor(ctx, q, c)
	default:
		return stale
	}
}

func checkSiblingStartRevFloor(ctx context.Context, q *dbgen.Queries, c Command) error {
	cand, err := q.RunGetStartCandidate(ctx, dbgen.RunGetStartCandidateParams{
		TaskID: c.Task,
		Part:   c.Part,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return stale
		}
		return err
	}
	if c.Plan > 0 && int(cand.PlanRev) != c.Plan {
		return stale
	}
	if err := rejectOpenCriticalForPart(ctx, q, c.Task, c.Part); err != nil {
		return err
	}
	runs, err := q.HandoffListActiveRunsByTask(ctx, c.Task)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if run.Part == c.Part {
			return stale
		}
	}
	return nil
}

func checkSiblingSubmitRevFloor(ctx context.Context, q *dbgen.Queries, c Command) error {
	if c.Run <= 0 {
		return stale
	}
	binding, err := q.RunGetActiveBinding(ctx, dbgen.RunGetActiveBindingParams{
		ID:     c.Run,
		TaskID: c.Task,
		Part:   c.Part,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return stale
		}
		return err
	}
	if c.Plan > 0 && int(binding.PlanRev) != c.Plan {
		return stale
	}
	return rejectOpenCriticalForPart(ctx, q, c.Task, c.Part)
}

func rejectOpenCriticalForPart(ctx context.Context, q *dbgen.Queries, taskID, part string) error {
	gates, err := q.HandoffListOpenCriticalGates(ctx, taskID)
	if err != nil {
		return err
	}
	for _, g := range gates {
		if g.Part == part {
			return stale
		}
	}
	return nil
}

func (a *App) preflightActionWithRevFloor(ctx context.Context, c Command) (*actionPreflight, error) {
	pf, err := a.preflightAction(ctx, c)
	if err == nil || !errors.Is(err, stale) || c.Rev < 1 {
		return pf, err
	}
	q := dbgen.New(a.db)
	itemRev, itemErr := q.GetItemRev(ctx, c.Task)
	if itemErr != nil {
		if errors.Is(itemErr, pgx.ErrNoRows) {
			return nil, stale
		}
		return nil, itemErr
	}
	globalRev, gErr := q.GetDeskRev(ctx)
	if gErr != nil {
		return nil, gErr
	}
	if floorErr := checkActionRevFloor(ctx, q, c, itemRev.UpdatedRev, globalRev); floorErr != nil {
		return nil, floorErr
	}
	switch c.Action {
	case "start":
		return a.preflightStart(ctx, q, c)
	case "submit":
		return a.preflightSubmit(ctx, q, c)
	default:
		return nil, nil
	}
}
