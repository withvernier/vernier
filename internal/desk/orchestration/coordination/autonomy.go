package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/pgops"
	"vernier/internal/desk/riskpath"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

const (
	AutonomyModeStrict         = coord.AutonomyModeStrict
	AutonomyModeSemiAuto       = coord.AutonomyModeSemiAuto
	AutonomyModeGreenAutopilot = coord.AutonomyModeGreenAutopilot
	AutonomyActorSystem        = "system:green_autopilot"
	AutonomyAuditSampleReason  = coord.AutonomyAuditSampleReason
	AutonomyMaxAutoLOC         = coord.AutonomyMaxAutoLOC
	AutonomyAuditSampleDefault = 10
	AutonomyAuditSampleMax     = 50
	AutonomyVetoSecondsDefault = 15
	AutonomyVetoSecondsMax     = 60
	autonomyAuditListLimit     = 50
)

var (
	errAutonomyNotFound = errors.New("запись автономии не найдена")
	errAutonomyConflict = errors.New("состояние записи автономии уже изменилось")
)

type AutonomySettings = coord.AutonomySettings
type AutonomyGateInput = coord.AutonomyGateInput
type AutonomyGateSnapshot = coord.AutonomyGateSnapshot
type AutonomyDecision = coord.AutonomyDecision
type AutonomyAuditEntry = dbgen.AutonomyAuditLog
type CoordinatorAutonomyStatusResponse struct {
	AutonomySettings
	Calibration   AutonomyCalibrationStats `json:"calibration"`
	Hedwig        *HedwigLiveSummary       `json:"hedwig,omitempty"`
	PendingMerges []AutonomyAuditEntry     `json:"pending_merges"`
	RecentMerges  []AutonomyAuditEntry     `json:"recent_merges"`
	AuditLog      []AutonomyAuditEntry     `json:"audit_log"`
	Rev           int64                    `json:"rev"`
}
type CoordinatorAutonomyUpdateRequest struct {
	ControlLevel     *string    `json:"control_level,omitempty"`
	AutonomyMode     *string    `json:"autonomy_mode,omitempty"`
	AutoStage        *string    `json:"auto_stage,omitempty"`
	MaxAutoRisk      *string    `json:"max_auto_risk,omitempty"`
	MergeTargetMode  *string    `json:"merge_target_mode,omitempty"`
	HedwigPolicy     *string    `json:"hedwig_policy,omitempty"`
	LeaseUntil       *time.Time `json:"lease_until,omitempty"`
	ClearLease       bool       `json:"clear_lease,omitempty"`
	AuditSamplePct   *int       `json:"audit_sample_pct,omitempty"`
	MergeVetoSeconds *int       `json:"merge_veto_seconds,omitempty"`
}
type CoordinatorAutonomyActionRequest struct {
	ID     int64  `json:"id"`
	Reason string `json:"reason,omitempty"`
}
type Autonomy struct {
	app        *Services
	mergeMu    sync.Mutex
	riverMu    sync.Mutex
	riverQueue *pgops.RiverQueue
}

func ValidAutonomyMode(mode string) bool {
	return ValidControlLevel(mode)
}
func IsProtectedPerimeterPath(raw string) bool {
	return riskpath.Protected(raw)
}

func AutonomyAuditBucket(taskID string, planVersion int) int {
	return coord.AutonomyAuditBucket(taskID, planVersion)
}
func ShouldAutonomyAuditSample(taskID string, planVersion, auditSamplePct, diffLOC int) (bool, int, string) {
	return coord.ShouldAutonomyAuditSample(taskID, planVersion, auditSamplePct, diffLOC)
}

func (a *Services) AutonomyEngine() *Autonomy {
	if engine := a.autonomy.Load(); engine != nil {
		return engine
	}
	eng := &Autonomy{app: a}
	a.autonomy.CompareAndSwap(nil, eng)
	return a.autonomy.Load()
}

// ReconcilePendingAutoMergeVetoes transitions pending A4 veto rows to operator
// review during explicit fail-closed rollback after stopping River workers.
func (e *Autonomy) ReconcilePendingAutoMergeVetoes(ctx context.Context) (int, error) {
	if e == nil || e.app == nil || e.app.DB == nil {
		return 0, nil
	}
	e.mergeMu.Lock()
	defer e.mergeMu.Unlock()
	q := dbgen.New(e.app.DB)
	pending, err := q.AutonomyListPendingVetoes(ctx)
	if err != nil {
		return 0, err
	}
	reconciled := 0
	for _, row := range pending {
		updated, mErr := q.AutonomyMarkVetoed(ctx, dbgen.AutonomyMarkVetoedParams{
			ID:     row.ID,
			Reason: "Перезапуск Desk прервал окно вето: требуется подтверждение оператора",
		})
		if mErr != nil {
			continue
		}
		reconciled++
		taskRef := ""
		if updated.TaskID != nil {
			taskRef = *updated.TaskID
		}
		e.publishEvent(ctx, q, taskRef, updated.ID)
	}
	return reconciled, nil
}

func mapAutonomyErr(err error) error {
	if errors.Is(err, errAutonomyNotFound) {
		return deskkit.MapAPIError(deskkit.NotFound(err.Error(), err))
	}
	if errors.Is(err, errAutonomyConflict) {
		return deskkit.MapAPIError(deskkit.Conflict(err.Error(), err))
	}
	return deskkit.MapAPIError(err)
}

func (e *Autonomy) status(ctx context.Context) (CoordinatorAutonomyStatusResponse, error) {
	q := dbgen.New(e.app.DB)
	eErr := q.CoordinatorEnsureSettings(ctx)
	s, sErr := q.AutonomyGetSettings(ctx)
	pending, pErr := q.AutonomyListPendingVetoes(ctx)
	recent, rErr := q.AutonomyListRecentA4(ctx, autonomyAuditListLimit)
	logs, lErr := q.AutonomyListAuditLog(ctx, autonomyAuditListLimit)
	calCounts, cErr := q.AutonomyCalibrationCounts(ctx)
	if err := errors.Join(eErr, sErr, pErr, rErr, lErr, cErr); err != nil {
		return CoordinatorAutonomyStatusResponse{}, err
	}
	ctrlLevel, ok := NormalizeControlLevel(s.ControlLevel)
	if !ok {
		ctrlLevel, _ = NormalizeControlLevel(s.AutonomyMode)
	}
	if ctrlLevel == "" {
		ctrlLevel = ControlLevelA0
	}
	rev, _ := q.GetDeskRev(ctx)
	cal := computeAutonomyCalibration(ctrlLevel, calCounts)
	hedwig := loadHedwigLiveSummary(ctx, q, ctrlLevel, cal, time.Now().UTC())
	return CoordinatorAutonomyStatusResponse{
		AutonomySettings: autonomySettingsFromRow(s),
		Calibration:      cal,
		Hedwig:           &hedwig,
		PendingMerges:    pending, RecentMerges: recent, AuditLog: logs, Rev: rev,
	}, nil
}

func (e *Autonomy) updateSettings(ctx context.Context, req CoordinatorAutonomyUpdateRequest) (CoordinatorAutonomyStatusResponse, error) {
	q := dbgen.New(e.app.DB)
	eErr := q.CoordinatorEnsureSettings(ctx)
	cur, gErr := q.AutonomyGetSettings(ctx)
	if err := errors.Join(eErr, gErr); err != nil {
		return CoordinatorAutonomyStatusResponse{}, err
	}
	params, err := resolveAutonomyUpdateParams(cur, req)
	if err != nil {
		return CoordinatorAutonomyStatusResponse{}, err
	}
	if _, err := q.AutonomyUpdateSettings(ctx, params); err != nil {
		return CoordinatorAutonomyStatusResponse{}, err
	}
	snapJSON, _ := json.Marshal(map[string]any{
		"prev_control_level": cur.ControlLevel,
		"control_level":      params.ControlLevel,
		"prev_mode":          cur.AutonomyMode,
		"autonomy_mode":      params.AutonomyMode,
		"auto_stage":         params.AutoStage,
		"max_auto_risk":      params.MaxAutoRisk,
		"merge_target_mode":  params.MergeTargetMode,
		"hedwig_policy":      params.HedwigPolicy,
		"lease_until":        params.LeaseUntil,
		"audit_sample_pct":   params.AuditSamplePct,
		"merge_veto_seconds": params.MergeVetoSeconds,
	})
	_, _ = q.AutonomyInsertAuditLog(ctx, dbgen.AutonomyInsertAuditLogParams{
		Stage: "config", Action: "config_change", ActorID: autonomyActorForPrincipal(ctx), AutonomyMode: params.AutonomyMode, Status: "recorded",
		GateSnapshot: snapJSON, Reason: fmt.Sprintf("Уровень контроля %s / %s (stage=%s, risk=%s, hedwig=%s, audit=%d%%, veto=%ds)", strings.ToUpper(params.ControlLevel), params.AutonomyMode, params.AutoStage, params.MaxAutoRisk, params.HedwigPolicy, params.AuditSamplePct, params.MergeVetoSeconds),
	})
	res, err := e.status(ctx)
	if err == nil {
		e.app.PublishEvent(StreamEvent{Rev: res.Rev, Kind: "autonomy", Private: true})
	}
	return res, err
}

func (e *Autonomy) loadMergePlan(ctx context.Context, sha string) (json.RawMessage, int64, gitcheck.Integration, bool, error) {
	var state json.RawMessage
	if err := e.app.DB.QueryRow(ctx, e.app.StateQuery).Scan(&state); err != nil {
		return nil, 0, gitcheck.Integration{}, false, err
	}
	var meta struct{ Rev int64 }
	_ = json.Unmarshal(state, &meta)
	for _, p := range e.app.Integrations(ctx, state) {
		if p.SHA == sha || slices.Contains(p.Commits, sha) {
			return state, meta.Rev, p, true, nil
		}
	}
	return state, meta.Rev, gitcheck.Integration{}, false, nil
}
func (e *Autonomy) SchedulePostCommitA4(cand transaction.AutoCandidate) {
	a := e.app
	if a == nil || a.DB == nil || a.WarmupCtx == nil {
		return
	}
	a.RunBackground(func(ctx context.Context) {
		q := dbgen.New(a.DB)
		if cand.RequestID > 0 {
			for range 40 {
				if decided, err := q.AutonomyHasDecision(ctx, cand.RequestID); err == nil && decided {
					break
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(15 * time.Millisecond):
				}
			}
		}
		_, _ = e.queueA4AutoMerge(ctx, cand)
	})
}

func (e *Autonomy) queueA4AutoMerge(ctx context.Context, cand transaction.AutoCandidate) (AutonomyAuditEntry, bool) {
	q := dbgen.New(e.app.DB)
	cfg, _, ok := transaction.LoadAutonomySettingsWithChief(ctx, q)
	stage, _, targetMode, _, _, axesOK := coord.EffectiveAutonomyAxes(cfg, time.Now().UTC())
	if !ok || !axesOK || stage != coord.AutoStageMerge {
		return AutonomyAuditEntry{}, false
	}
	state, _, plan, found, err := e.loadMergePlan(ctx, cand.CommitSHA)
	if err != nil {
		return AutonomyAuditEntry{}, false
	}
	baseBranch := e.resolveBaseBranch(ctx, q)
	targetBlocker := ""
	var stackRes stackGateResolution
	a4In := cand.GateInput
	if found {
		targetBlocker = coord.CheckA4MergeTarget(targetMode, plan.Target, baseBranch)
		stackRes = e.resolveStackGateInput(ctx, plan, cand)
		cand = stackRes.Candidate
		a4In = stackRes.Input
	}
	mergeOK, dirtyPaths := false, plan.DirtyPaths
	if found && plan.Dirty && len(dirtyPaths) == 0 {
		dirtyPaths = []string{"<dirty>"}
	}
	if repo, rOK := e.repoForTargetBranch(plan.Target); found && rOK && targetBlocker == "" && len(stackRes.Blockers) == 0 && plan.CanMerge && len(plan.Warnings) == 0 && len(plan.Conflicts) == 0 && plan.MergeBlocked == "" {
		sErr := e.app.IntegrationSuite(ctx, repo, plan, state)
		mergeOK = sErr == nil
	}
	actorID := strings.TrimSpace(cand.ActorID)
	if actorID == "" {
		actorID = AutonomyActorSystem
	}
	a4In.Stage, a4In.ItemKind, a4In.MergeChecksPassed, a4In.DirtyPaths = "A4", "merge", &mergeOK, dirtyPaths
	dec, _ := transaction.EvaluateAutonomyGateWithLiveHedwig(ctx, q, cfg, a4In, a4In.Paths)
	if found {
		dec = coord.ApplyMergeTargetBlocker(dec, targetMode, plan.Target, baseBranch)
	}
	dec = applyStackBlockers(dec, stackRes.Blockers)
	if !dec.Allowed {
		transaction.RecordAutonomyDecisionLog(ctx, q, cand.TaskID, cand.TaskKey, cand.PartKey, cand.PlanVersion, cand.RequestID, "A4", cand.CommitSHA, plan.Source, plan.Target, cfg.AutonomyMode, a4In.Risk, dec)
		return AutonomyAuditEntry{}, false
	}
	riverQueue, qErr := ensureInsertOnlyRiverQueue(ctx, e.app.DB, &e.riverMu, &e.riverQueue)
	if qErr != nil {
		log.Printf("autonomy A4 river queue init failed: %v", qErr)
		return AutonomyAuditEntry{}, false
	}
	ensureHostRiverWorkers(e.app)
	dec.GateSnapshot.PlannedCommits = collectPlanCommitSHAs(plan, cand.CommitSHA)
	dec.GateSnapshot.PlannedHeadSHA = strings.TrimSpace(plan.SHA)
	dec.GateSnapshot.PlannedTargetHead = strings.TrimSpace(plan.TargetHead)
	snapJSON, _ := json.Marshal(dec.GateSnapshot)
	vetoUntil := time.Now().UTC().Add(time.Duration(cfg.MergeVetoSeconds) * time.Second)
	var scheduledAt *time.Time
	if cfg.MergeVetoSeconds > 0 {
		scheduledAt = &vetoUntil
	}
	var row AutonomyAuditEntry
	err = pgx.BeginFunc(ctx, e.app.DB, func(tx pgx.Tx) error {
		qTx := dbgen.New(tx)
		project, pErr := qTx.GetProjectIdentity(ctx, e.app.Project)
		if pErr != nil {
			return pErr
		}
		inserted, iErr := qTx.AutonomyInsertAuditLog(ctx, dbgen.AutonomyInsertAuditLogParams{
			TaskID: cand.TaskID, TaskKey: cand.TaskKey, PartKey: cand.PartKey, PlanVersion: int32(cand.PlanVersion), RequestID: cand.RequestID,
			Stage: "A4", Action: "veto_queued", ActorID: actorID, AutonomyMode: cfg.AutonomyMode, RiskTier: string(a4In.Risk),
			CommitSha: cand.CommitSHA, SourceBranch: plan.Source, TargetBranch: plan.Target, PreMergeSha: plan.TargetHead,
			Status: "veto_pending", VetoUntil: &vetoUntil, Reason: fmt.Sprintf("Окно вето %d с перед A4 автослиянием", cfg.MergeVetoSeconds),
			GateSnapshot: snapJSON, CardID: cand.CardID,
		})
		if iErr != nil {
			return iErr
		}
		if _, jErr := EnqueueA4VetoJobTx(ctx, tx, riverQueue, A4VetoJobArgs{
			ProjectID: project.ProjectID,
			AuditID:   inserted.ID,
		}, scheduledAt); jErr != nil {
			return jErr
		}
		row = inserted
		return nil
	})
	if err != nil {
		log.Printf("autonomy A4 veto enqueue tx failed: %v", err)
		return AutonomyAuditEntry{}, false
	}
	e.publishEvent(ctx, q, cand.TaskID, row.ID)
	return row, true
}
func (e *Autonomy) transitionA4(ctx context.Context, id int64, reason string, undo bool) (AutonomyAuditEntry, error) {
	if id <= 0 {
		return AutonomyAuditEntry{}, deskkit.Problem("Укажите id записи автослияния")
	}
	e.mergeMu.Lock()
	defer e.mergeMu.Unlock()
	q := dbgen.New(e.app.DB)
	cur, err := q.AutonomyGetAuditByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return AutonomyAuditEntry{}, errAutonomyNotFound
	}
	if err != nil {
		return AutonomyAuditEntry{}, err
	}
	reason = strings.TrimSpace(reason)
	var updated AutonomyAuditEntry
	if !undo {
		if reason == "" {
			reason = "Остановлено оператором в окне вето"
		}
		if updated, err = q.AutonomyMarkVetoed(ctx, dbgen.AutonomyMarkVetoedParams{ID: id, Reason: reason}); errors.Is(err, pgx.ErrNoRows) {
			return AutonomyAuditEntry{}, errAutonomyConflict
		}
	} else {
		if (cur.Stage != "A4" && cur.Stage != "L4") || cur.Status != "merged" {
			return AutonomyAuditEntry{}, errAutonomyConflict
		}
		revertedSHA, rErr := e.app.RevertAutoMerge(ctx, cur.TargetBranch, cur.PreMergeSha, cur.MergedSha)
		if rErr != nil {
			return AutonomyAuditEntry{}, rErr
		}
		if reason == "" {
			reason = "Откат A4 автослияния оператором"
		}
		updated, err = q.AutonomyMarkReverted(ctx, dbgen.AutonomyMarkRevertedParams{ID: id, RevertedSha: revertedSHA, Reason: reason})
	}
	if err == nil {
		e.publishEvent(ctx, q, "", id)
	}
	return updated, err
}
func (e *Autonomy) publishEvent(ctx context.Context, q *dbgen.Queries, taskID string, reqID int64) {
	rev, _ := q.GetDeskRev(ctx)
	e.app.PublishEvent(StreamEvent{Rev: rev, Kind: "autonomy", Task: taskID, Request: reqID, Private: true})
}

const (
	ControlLevelA0           = coord.ControlLevelA0
	ControlLevelA1           = coord.ControlLevelA1
	ControlLevelA2           = coord.ControlLevelA2
	ControlLevelA3           = coord.ControlLevelA3
	ControlLevelA4           = coord.ControlLevelA4
	AutonomyActorCoordinator = "coordinator:chief"
)

type AutonomyCalibrationStats = coord.AutonomyCalibrationStats

// NormalizeControlLevel normalizes control levels and legacy modes.
func NormalizeControlLevel(raw string) (string, bool) { return coord.NormalizeControlLevel(raw) }
func ValidControlLevel(level string) bool             { return coord.ValidControlLevel(level) }
func ControlLevelToLegacyMode(level string) string    { return coord.ControlLevelToLegacyMode(level) }
func NormalizeGateStage(raw string) (string, bool)    { return deskkit.NormalizeGateStage(raw) }

func EvaluateControlGate(cfg AutonomySettings, in AutonomyGateInput) AutonomyDecision {
	return EvaluateAutonomyGate(cfg, in)
}
func EvaluateAutonomyGate(cfg AutonomySettings, in AutonomyGateInput) AutonomyDecision {
	return coord.EvaluateAutonomyGate(cfg, in)
}

func computeAutonomyCalibration(level string, counts dbgen.AutonomyCalibrationCountsRow) AutonomyCalibrationStats {
	return coord.ComputeAutonomyCalibration(level, counts)
}
func (e *Autonomy) BelongsTo(a *Services) bool { return e.app == a }
