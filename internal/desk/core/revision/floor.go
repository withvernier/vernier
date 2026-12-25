package revision

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/core/action"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

type Command = action.Command

const stale = deskkit.Stale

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
		return deskkit.ValidateRevFloor(c.Rev, globalRev)
	}
	if globalRev != c.Rev {
		return stale
	}
	return nil
}

func validSingleTaskRevWindow(c Command, locked []string, updated, global int64) bool {
	return !c.Publish && len(c.Decisions) == 0 &&
		len(locked) == 1 && updated > 0 && updated <= c.Rev && c.Rev < global
}

func parseTaskNumber(ref string) (int32, bool) {
	upper := strings.ToUpper(strings.TrimSpace(ref))
	rest, ok := strings.CutPrefix(upper, "VRN-")
	if !ok || rest == "" || rest[0] < '1' || rest[0] > '9' {
		return 0, false
	}
	for i := 1; i < len(rest); i++ {
		if rest[i] < '0' || rest[i] > '9' {
			return 0, false
		}
	}
	num, err := strconv.Atoi(rest)
	if err != nil || num <= 0 || int(int32(num)) != num {
		return 0, false
	}
	return int32(num), true
}

func verifyLockedTaskOwner(callerTask, lockedTask string, lookup func() (string, error)) error {
	if task := strings.TrimSpace(callerTask); task != "" && !strings.EqualFold(task, lockedTask) {
		return stale
	}
	owner, err := lookup()
	if errors.Is(err, pgx.ErrNoRows) {
		return stale
	}
	if err != nil {
		return err
	}
	if !strings.EqualFold(owner, lockedTask) {
		return stale
	}
	return nil
}

func verifyStandalonePendingLetter(ctx context.Context, q *dbgen.Queries, letterID int64) error {
	if q == nil || letterID <= 0 {
		return stale
	}
	if _, err := q.SubmitLockPendingLetter(ctx, letterID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return stale
		}
		return err
	}
	_, err := q.GetMessageTaskID(ctx, letterID)
	if err == nil {
		return stale
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	return nil
}

// checkSingleActionRev extends per-item CAS beyond approve/return to single
// operator actions (answer, decide_critical, close_task, and standalone pending
// dismiss/link) so unrelated desk activity does not cause spurious 409s.
// Standalone take stays on strict globalRev until letter tracks its own revision.
func checkSingleActionRev(ctx context.Context, q *dbgen.Queries, c Command, locked []string, updated, global int64) error {
	switch c.Action {
	case "approve", "return":
		return checkSingleReviewRev(ctx, q, c, locked, updated, global)
	case "answer":
		return checkSingleTaskMessageRev(q, c, locked, updated, global, func() (string, error) {
			return q.GetMessageTaskID(ctx, c.ID)
		})
	case "decide_critical":
		return checkSingleTaskMessageRev(q, c, locked, updated, global, func() (string, error) {
			return q.GetCriticalRequestTaskID(ctx, c.ID)
		})
	case "close_task":
		return checkSingleCloseTaskRev(ctx, q, c, locked, updated, global)
	case "dismiss":
		return checkStandalonePendingDismissRev(ctx, q, c, locked, global)
	case "link":
		return checkStandalonePendingLinkRev(ctx, q, c, locked, updated, global)
	default:
		return stale
	}
}

// A single review may outlive unrelated desk activity. Re-read the pending
// request while holding the item and desk locks. Never trust a caller-provided
// task ID as proof of the request's owner.
func checkSingleReviewRev(ctx context.Context, q *dbgen.Queries, c Command, locked []string, updated, global int64) error {
	if q == nil || (c.Action != "approve" && c.Action != "return") || c.ID <= 0 || !validSingleTaskRevWindow(c, locked, updated, global) {
		return stale
	}
	return verifyLockedTaskOwner(c.Task, locked[0], func() (string, error) {
		return q.SubmitGetInboxTaskID(ctx, c.ID)
	})
}

func checkSingleTaskMessageRev(q *dbgen.Queries, c Command, locked []string, updated, global int64, lookup func() (string, error)) error {
	if q == nil || c.ID <= 0 || !validSingleTaskRevWindow(c, locked, updated, global) {
		return stale
	}
	return verifyLockedTaskOwner(c.Task, locked[0], lookup)
}

func checkSingleCloseTaskRev(ctx context.Context, q *dbgen.Queries, c Command, locked []string, updated, global int64) error {
	if c.Action != "close_task" || !validSingleTaskRevWindow(c, locked, updated, global) {
		return stale
	}
	taskRef := strings.TrimSpace(c.Task)
	if taskRef == "" {
		return stale
	}
	if num, ok := parseTaskNumber(taskRef); ok {
		if q == nil {
			return stale
		}
		return verifyLockedTaskOwner("", locked[0], func() (string, error) {
			return q.SubmitGetTaskIDByNumber(ctx, &num)
		})
	}
	if !strings.EqualFold(taskRef, locked[0]) {
		return stale
	}
	return nil
}

func checkStandalonePendingDismissRev(ctx context.Context, q *dbgen.Queries, c Command, locked []string, global int64) error {
	if c.Action != "dismiss" || c.ID <= 0 || c.Publish || len(c.Decisions) != 0 ||
		strings.TrimSpace(c.Task) != "" || len(locked) != 0 || c.Rev >= global {
		return stale
	}
	if err := deskkit.ValidateRevFloor(c.Rev, global); err != nil {
		return err
	}
	return verifyStandalonePendingLetter(ctx, q, c.ID)
}

func checkStandalonePendingLinkRev(ctx context.Context, q *dbgen.Queries, c Command, locked []string, updated, global int64) error {
	if c.Action != "link" || c.ID <= 0 || !validSingleTaskRevWindow(c, locked, updated, global) {
		return stale
	}
	taskRef := strings.TrimSpace(c.Task)
	if taskRef == "" || !strings.EqualFold(taskRef, locked[0]) {
		return stale
	}
	return verifyStandalonePendingLetter(ctx, q, c.ID)
}

// checkActionRevFloor validates per-task CAS for a locked task row. When
// itemUpdatedRev advanced past c.Rev, start/submit may still proceed if the
// approved plan and target part remain unchanged (sibling-part CAS).
func checkActionRevFloor(ctx context.Context, q *dbgen.Queries, c Command, itemUpdatedRev, globalRev int64) error {
	if err := deskkit.ValidateRevFloor(c.Rev, globalRev); err != nil {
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

// CheckSnapshot checks whether a stale preflight may be retried. Acquire
// repeats the check under lock before any writes are made.
func CheckSnapshot(ctx context.Context, q *dbgen.Queries, c Command) error {
	itemRev, itemErr := q.GetItemRev(ctx, c.Task)
	if itemErr != nil {
		if errors.Is(itemErr, pgx.ErrNoRows) {
			return stale
		}
		return itemErr
	}
	globalRev, gErr := q.GetDeskRev(ctx)
	if gErr != nil {
		return gErr
	}
	if floorErr := checkActionRevFloor(ctx, q, c, itemRev.UpdatedRev, globalRev); floorErr != nil {
		return floorErr
	}
	return nil
}
