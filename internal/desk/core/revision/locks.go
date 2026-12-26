// Package revision locks task rows and advances revisions inside the caller's transaction.
package revision

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

func PerTask(c Command) bool {
	if !deskkit.IsUUID(strings.TrimSpace(c.Task)) {
		return false
	}
	switch c.Action {
	case "start", "submit", "stop", "plan", "ask", "critical",
		"consult", "handoff_offer", "handoff_accept", "handoff_decline", "handoff_cancel",
		"receive", "record_input_check", "sync_input_checks", "taint_run", "endorse_run",
		"hold_enter", "hold_release":
		return true
	default:
		return false
	}
}

// Locked binds the affected rows and revision writes to the transaction
// that acquired the locks. It cannot be reused with a pool or a different tx.
type Locked struct {
	q                  *dbgen.Queries
	action, task, part string
	perTask            bool
	standaloneProposal bool
	tasks              []string
}

func Acquire(ctx context.Context, tx pgx.Tx, c Command, preLockTasks []string, repo string) (*Locked, error) {
	q := dbgen.New(tx)
	perTask := PerTask(c)
	tasks, err := acquireRows(ctx, q, c, perTask, preLockTasks, repo)
	if err != nil {
		return nil, err
	}
	return &Locked{
		q:                  q,
		action:             c.Action,
		task:               c.Task,
		part:               c.Part,
		perTask:            perTask,
		standaloneProposal: isStandaloneProposalReceive(c, tasks),
		tasks:              tasks,
	}, nil
}

func acquireRows(ctx context.Context, q *dbgen.Queries, c Command, perTask bool, preLockTasks []string, repo string) ([]string, error) {
	if perTask {
		if c.Action == "start" {
			if repo != "" {
				if err := q.LockRepoAdvisory(ctx, repo); err != nil {
					return nil, err
				}
			}
		}
		itemRev, err := q.LockItemRevForUpdate(ctx, c.Task)
		if err != nil {
			return nil, err
		}
		globalRev, err := q.GetDeskRev(ctx)
		if err != nil {
			return nil, err
		}
		if err := checkActionRevFloor(ctx, q, c, itemRev.UpdatedRev, globalRev); err != nil {
			return nil, err
		}
		return []string{c.Task}, nil
	}
	resolvedPreLock, err := resolveMissingPreLockTasks(ctx, q, c, preLockTasks)
	if err != nil {
		return nil, err
	}
	var lockedItemRev int64
	lockedTasks := make([]string, 0, len(resolvedPreLock))
	for _, taskID := range resolvedPreLock {
		if item, err := q.LockItemRevForUpdate(ctx, taskID); err == nil {
			lockedItemRev = item.UpdatedRev
			lockedTasks = append(lockedTasks, taskID)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	rev, err := q.LockDeskRevForUpdate(ctx)
	if err != nil {
		return nil, err
	}
	if err := checkGlobalActionRev(c, lockedTasks, rev); err != nil {
		if err := checkSingleActionRev(ctx, q, c, lockedTasks, lockedItemRev, rev); err != nil {
			return nil, err
		}
	}
	return lockedTasks, nil
}

func resolveMissingPreLockTasks(ctx context.Context, q *dbgen.Queries, c Command, preLockTasks []string) ([]string, error) {
	if len(preLockTasks) > 0 || q == nil {
		return preLockTasks, nil
	}
	var (
		owner string
		err   error
	)
	switch c.Action {
	case "decide_critical":
		if c.ID <= 0 || strings.TrimSpace(c.Task) != "" {
			return preLockTasks, nil
		}
		owner, err = q.GetCriticalRequestTaskID(ctx, c.ID)
	case "answer":
		if c.ID <= 0 || strings.TrimSpace(c.Task) != "" {
			return preLockTasks, nil
		}
		owner, err = q.GetMessageTaskID(ctx, c.ID)
	case "close_task", "hold_enter", "hold_release":
		taskRef := strings.TrimSpace(c.Task)
		if deskkit.IsUUID(taskRef) {
			return []string{taskRef}, nil
		}
		if num, ok := parseTaskNumber(taskRef); ok {
			owner, err = q.SubmitGetTaskIDByNumber(ctx, &num)
		} else if c.Action != "close_task" && c.Run > 0 {
			var row dbgen.RunGetActiveParentForWaveRow
			row, err = q.RunGetActiveParentForWave(ctx, c.Run)
			owner = row.TaskID
		} else {
			return preLockTasks, nil
		}
	case "link":
		if taskRef := strings.TrimSpace(c.Task); deskkit.IsUUID(taskRef) {
			return []string{taskRef}, nil
		}
		return preLockTasks, nil
	default:
		return preLockTasks, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return preLockTasks, nil
	}
	if err != nil {
		return nil, err
	}
	if owner = strings.TrimSpace(owner); deskkit.IsUUID(owner) {
		return []string{owner}, nil
	}
	return preLockTasks, nil
}

func (l *Locked) allowsNewTask() bool {
	return l.action == "create" || l.action == "take" || l.standaloneProposal
}

func (l *Locked) bumpChangedItems(ctx context.Context, resultTask string, changedTasks []string, nextRev int64) error {
	lockedSet := make(map[string]bool, len(l.tasks))
	for _, taskID := range l.tasks {
		if deskkit.IsUUID(taskID) {
			lockedSet[taskID] = true
		}
	}
	seen := make(map[string]bool, len(l.tasks)+len(changedTasks)+1)
	toBump := make([]string, 0, len(l.tasks)+len(changedTasks)+1)
	add := func(taskID string) error {
		taskID = strings.TrimSpace(taskID)
		if !deskkit.IsUUID(taskID) || seen[taskID] {
			return nil
		}
		if !lockedSet[taskID] && !l.allowsNewTask() {
			return stale
		}
		seen[taskID] = true
		toBump = append(toBump, taskID)
		return nil
	}
	if l.perTask || l.action == "request_sync" {
		for _, taskID := range l.tasks {
			if err := add(taskID); err != nil {
				return err
			}
		}
	}
	for _, taskID := range changedTasks {
		if err := add(taskID); err != nil {
			return err
		}
	}
	if err := add(resultTask); err != nil {
		return err
	}
	slices.Sort(toBump)
	for _, taskID := range toBump {
		if _, err := l.q.BumpItemRev(ctx, dbgen.BumpItemRevParams{
			TaskID:    taskID,
			GlobalRev: nextRev,
		}); err != nil {
			return err
		}
	}
	return nil
}

// Advance records all affected task and part revisions before commit.
func (l *Locked) Advance(ctx context.Context, resultTask string, changedTasks []string) (int64, error) {
	nextRev, err := l.q.BumpDeskRev(ctx)
	if err != nil {
		return 0, err
	}
	if l.perTask && (l.action == "start" || l.action == "submit") && l.part != "" {
		if err := l.q.RecordPartRevision(ctx, dbgen.RecordPartRevisionParams{
			TaskID: l.task, Part: l.part, NextRev: nextRev,
		}); err != nil {
			return 0, err
		}
	}
	if err := l.bumpChangedItems(ctx, resultTask, changedTasks, nextRev); err != nil {
		return 0, err
	}
	return nextRev, nil
}
