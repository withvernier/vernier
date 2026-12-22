package transaction

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/security"
)

// ErrTaintBlocked preserves the public sentinel used with errors.Is.
var ErrTaintBlocked = deskkit.ErrTaintBlocked

type TaintBlockedError struct {
	Message string
}

func (e TaintBlockedError) Error() string        { return e.Message }
func (e TaintBlockedError) Is(target error) bool { return target == ErrTaintBlocked }
func (e TaintBlockedError) Unwrap() error        { return ErrTaintBlocked }

func runTaintState(row dbgen.TaintGetActiveRunStateRow) security.TaintState {
	return security.TaintState{
		Tainted:    row.Tainted,
		Source:     row.TaintSource,
		TaintedAt:  row.TaintedAt,
		EndorsedAt: row.TaintEndorsedAt,
		EndorsedBy: row.TaintEndorsedBy,
	}
}

func ReadLineageTaintState(ctx context.Context, db dbgen.DBTX, runID int64, taskID string) (security.TaintState, error) {
	q := dbgen.New(db)
	var st security.TaintState
	if strings.TrimSpace(taskID) != "" {
		row, err := q.TaintGetActiveRunStateByTask(ctx, dbgen.TaintGetActiveRunStateByTaskParams{
			ID:     runID,
			TaskID: taskID,
		})
		if err != nil {
			return security.TaintState{Corrupted: true}, err
		}
		st = runTaintState(dbgen.TaintGetActiveRunStateRow(row))
	} else {
		row, err := q.TaintGetActiveRunState(ctx, runID)
		if err != nil {
			return security.TaintState{Corrupted: true}, err
		}
		st = runTaintState(row)
	}
	if st.IsActiveTaint() {
		return st, nil
	}

	// Check lineage (parent_run_id ancestors, child wave workers/spokes, and wave siblings).
	peerRow, peerErr := q.TaintGetActiveLineagePeer(ctx, runID)
	if errors.Is(peerErr, pgx.ErrNoRows) {
		return st, nil
	}
	if peerErr != nil {
		return security.TaintState{Corrupted: true}, peerErr
	}
	peer := security.TaintState{
		Tainted:    peerRow.Tainted,
		Source:     peerRow.TaintSource,
		TaintedAt:  peerRow.TaintedAt,
		EndorsedAt: peerRow.TaintEndorsedAt,
		EndorsedBy: peerRow.TaintEndorsedBy,
	}
	if !peer.IsActiveTaint() {
		return st, nil
	}
	// If the target run was explicitly endorsed by a human AFTER the lineage peer was tainted,
	// that human endorsement covers the prior lineage taint.
	if st.EndorsedAt != nil && st.EndorsedBy != "" && peer.TaintedAt != nil && st.EndorsedAt.After(*peer.TaintedAt) {
		return st, nil
	}
	peer.Source = fmt.Sprintf("lineage(run:%d):%s", peerRow.ID, peer.Source)
	return peer, nil
}

// A command without a run or task has no local scope to check.
func (w Work) CheckRunTaint(runID int64, taskID, action string) error {
	if runID <= 0 && strings.TrimSpace(taskID) == "" {
		return nil
	}
	return w.CheckRunTaintOrAnyActive(runID, taskID, action)
}

func (w Work) CheckRunTaintOrAnyActive(runID int64, taskID, action string) error {
	return checkScopedTaint(w.Context, w.Tx, runID, taskID, action)
}

func (a *Services) CheckAnyActiveRunTaint(ctx context.Context, action string) error {
	return checkScopedTaint(ctx, a.DB, 0, "", action)
}

// Without a run or task, check all active runs using the caller's transaction or pool.
func checkScopedTaint(ctx context.Context, db dbgen.DBTX, runID int64, taskID, action string) error {
	if security.ClassifyAction(action) == security.ToolClassReadOnly {
		return nil
	}
	var st security.TaintState
	var err error
	switch {
	case runID > 0:
		st, err = ReadLineageTaintState(ctx, db, runID, taskID)
	case strings.TrimSpace(taskID) != "":
		row, readErr := dbgen.New(db).TaintGetActiveUnendorsedByTask(ctx, taskID)
		st, err = runTaintState(dbgen.TaintGetActiveRunStateRow(row)), readErr
	default:
		row, readErr := dbgen.New(db).TaintGetAnyActiveUnendorsed(ctx)
		st, err = runTaintState(dbgen.TaintGetActiveRunStateRow(row)), readErr
	}
	// A missing requested run is an error. An empty search for unendorsed runs is clean.
	if errors.Is(err, pgx.ErrNoRows) {
		if runID > 0 {
			return err
		}
		return nil
	}
	if err != nil {
		st = security.TaintState{Corrupted: true}
	}
	if dec := security.Evaluate(st, action); !dec.Allowed {
		return TaintBlockedError{Message: dec.Reason}
	}
	return nil
}

// taintRun marks an active work_run as tainted when untrusted_external content is read,
// and propagates taint upward to active parent_run_id ancestors in the same lineage.
// Re-tainting an already endorsed run resets taint_endorsed_at and taint_endorsed_by.
func (w Work) taintRun(c Command, out *Result) (string, error) {
	if c.Run <= 0 || !deskkit.IsUUID(strings.TrimSpace(c.Task)) {
		return "", problem("Укажите задачу и активный запуск для фиксации taint")
	}
	level := security.TrustLevel(strings.TrimSpace(c.TrustLevel))
	if level == "" {
		level = security.TrustUntrustedExternal
	}
	q := dbgen.New(w.Tx)
	if !level.Taints() {
		id, err := q.TaintVerifyActiveRun(w.Context, dbgen.TaintVerifyActiveRunParams{
			ID:     c.Run,
			TaskID: c.Task,
		})
		if err != nil {
			return "", err
		}
		out.Run = id
		return c.Task, nil
	}
	source := strings.TrimSpace(c.TaintSource)
	if source == "" {
		source = strings.TrimSpace(c.Body)
	}
	if source == "" {
		source = string(security.TrustUntrustedExternal)
	}
	marked, err := q.TaintMarkRun(w.Context, dbgen.TaintMarkRunParams{
		ID:          c.Run,
		TaskID:      c.Task,
		TaintSource: source,
	})
	if err != nil {
		return "", err
	}
	if marked.ParentRunID != nil && *marked.ParentRunID > 0 {
		propagatedSource := fmt.Sprintf("child_run:%d:%s", marked.ID, source)
		if err := q.TaintPropagateToAncestors(w.Context, dbgen.TaintPropagateToAncestorsParams{
			TaintSource: propagatedSource,
			ParentRunID: *marked.ParentRunID,
		}); err != nil {
			return "", err
		}
	}
	out.Run = marked.ID
	return c.Task, nil
}

// endorseRun records explicit human Endorsed confirmation to lift an active taint block.
func (w Work) endorseRun(c Command, out *Result) (string, error) {
	p := deskkit.PrincipalFromContext(w.Context)
	if p.Role != deskkit.RoleUnknown && !p.IsOperator() {
		return "", TaintBlockedError{Message: "IFC taint: подтверждение Endorsed доступно только оператору"}
	}
	if c.Run <= 0 || !deskkit.IsUUID(strings.TrimSpace(c.Task)) {
		return "", problem("Укажите задачу и активный запуск для подтверждения Endorsed")
	}
	if !c.Endorsed {
		return "", TaintBlockedError{Message: "IFC taint: требуется явное подтверждение Endorsed человеком"}
	}
	actor := strings.TrimSpace(p.ActorID)
	if actor == "" {
		actor = strings.TrimSpace(c.EndorsedBy)
	}
	if actor == "" {
		actor = "local"
	}
	if strings.EqualFold(actor, "agent") {
		return "", TaintBlockedError{Message: "IFC taint: подтверждение Endorsed должно быть выполнено человеком, а не агентом"}
	}
	q := dbgen.New(w.Tx)
	id, err := q.TaintEndorseRun(w.Context, dbgen.TaintEndorseRunParams{
		ID:              c.Run,
		TaskID:          c.Task,
		TaintEndorsedBy: actor,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		exists, checkErr := q.TaintActiveRunExists(w.Context, dbgen.TaintActiveRunExistsParams{
			ID:     c.Run,
			TaskID: c.Task,
		})
		if checkErr != nil {
			return "", checkErr
		}
		if exists {
			return "", problem("Запуск не помечен taint")
		}
		return "", pgx.ErrNoRows
	}
	if err != nil {
		return "", err
	}
	out.Run = id
	return c.Task, nil
}

// CheckRunAction evaluates lineage-scoped IFC taint policy for an action against a persisted work_run.
// Read-only actions always succeed; side-effect actions fail-closed if tainted or unreadable.
func (a *Services) CheckRunAction(ctx context.Context, runID int64, taskID, action string) (security.Decision, error) {
	if security.ClassifyAction(action) == security.ToolClassReadOnly {
		return security.Evaluate(security.TaintState{}, action), nil
	}
	st, err := ReadLineageTaintState(ctx, a.DB, runID, taskID)
	if err != nil {
		return security.Evaluate(security.TaintState{Corrupted: true}, action), err
	}
	return security.Evaluate(st, action), nil
}
