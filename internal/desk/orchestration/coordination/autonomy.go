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
type pendingAutoMergeVeto struct {
	Commits    []string
	PlanSHA    string
	TargetHead string
	Candidate  transaction.AutoCandidate
}
type Autonomy struct {
	app          *Services
	mergeMu      sync.Mutex
	vetoMu       sync.Mutex
	activeVetoes map[int64]pendingAutoMergeVeto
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
	eng := &Autonomy{app: a, activeVetoes: make(map[int64]pendingAutoMergeVeto)}
	if a.autonomy.CompareAndSwap(nil, eng) && a.DB != nil && a.WarmupCtx != nil && a.RunBackground != nil {
		a.RunBackground(func(ctx context.Context) {
			_, _ = eng.ReconcilePendingAutoMergeVetoes(ctx)
		})
	}
	return a.autonomy.Load()
}

func (e *Autonomy) trackPendingVeto(id int64, v pendingAutoMergeVeto) {
	if id <= 0 {
		return
	}
	e.vetoMu.Lock()
	if e.activeVetoes == nil {
		e.activeVetoes = make(map[int64]pendingAutoMergeVeto)
	}
	e.activeVetoes[id] = v
	e.vetoMu.Unlock()
}

func (e *Autonomy) untrackPendingVeto(id int64) {
	e.vetoMu.Lock()
	delete(e.activeVetoes, id)
	e.vetoMu.Unlock()
}

func (e *Autonomy) getPendingVeto(id int64) (pendingAutoMergeVeto, bool) {
	e.vetoMu.Lock()
	v, ok := e.activeVetoes[id]
	e.vetoMu.Unlock()
	return v, ok
}

func (e *Autonomy) hasActiveVeto(id int64) bool {
	_, ok := e.getPendingVeto(id)
	return ok
}

// ReconcilePendingAutoMergeVetoes transitions orphaned veto_pending rows (without an active in-memory timer)
// to operator review so restarts never leave A4 auto-merges stuck in veto_pending.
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
		if e.hasActiveVeto(row.ID) {
			continue
		}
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
	_, _ = e.ReconcilePendingAutoMergeVetoes(ctx)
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
				if !sleepCtx(ctx, 15*time.Millisecond) {
					return
				}
			}
		}
		if entry, queued := e.queueA4AutoMerge(ctx, cand); queued {
			defer e.untrackPendingVeto(entry.ID)
			if entry.VetoUntil == nil || sleepCtx(ctx, time.Until(*entry.VetoUntil)) {
				_, _ = e.executePendingAutoMerge(ctx, entry.ID)
			}
		}
	})
}
func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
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
	plannedCommits := collectPlanCommitSHAs(plan, cand.CommitSHA)
	dec.GateSnapshot.PlannedCommits = plannedCommits
	dec.GateSnapshot.PlannedHeadSHA = strings.TrimSpace(plan.SHA)
	dec.GateSnapshot.PlannedTargetHead = strings.TrimSpace(plan.TargetHead)
	snapJSON, _ := json.Marshal(dec.GateSnapshot)
	vetoUntil := time.Now().Add(time.Duration(cfg.MergeVetoSeconds) * time.Second)
	e.mergeMu.Lock()
	row, err := q.AutonomyInsertAuditLog(ctx, dbgen.AutonomyInsertAuditLogParams{
		TaskID: cand.TaskID, TaskKey: cand.TaskKey, PartKey: cand.PartKey, PlanVersion: int32(cand.PlanVersion), RequestID: cand.RequestID,
		Stage: "A4", Action: "veto_queued", ActorID: actorID, AutonomyMode: cfg.AutonomyMode, RiskTier: string(a4In.Risk),
		CommitSha: cand.CommitSHA, SourceBranch: plan.Source, TargetBranch: plan.Target, PreMergeSha: plan.TargetHead,
		Status: "veto_pending", VetoUntil: &vetoUntil, Reason: fmt.Sprintf("Окно вето %d с перед A4 автослиянием", cfg.MergeVetoSeconds),
		GateSnapshot: snapJSON, CardID: cand.CardID,
	})
	if err == nil {
		e.trackPendingVeto(row.ID, pendingAutoMergeVeto{
			Commits:    plannedCommits,
			PlanSHA:    strings.TrimSpace(plan.SHA),
			TargetHead: strings.TrimSpace(plan.TargetHead),
			Candidate:  cand,
		})
	}
	e.mergeMu.Unlock()
	if err != nil {
		return AutonomyAuditEntry{}, false
	}
	e.publishEvent(ctx, q, cand.TaskID, row.ID)
	return row, true
}

func (e *Autonomy) executePendingAutoMerge(ctx context.Context, id int64) (AutonomyAuditEntry, error) {
	var rescheduleCand *transaction.AutoCandidate
	updated, err := e.executePendingAutoMergeLocked(ctx, id, &rescheduleCand)
	if rescheduleCand != nil {
		if nextEntry, queued := e.queueA4AutoMerge(ctx, *rescheduleCand); queued {
			e.scheduleQueuedA4Execution(nextEntry)
		}
	}
	return updated, err
}

func (e *Autonomy) executePendingAutoMergeLocked(ctx context.Context, id int64, rescheduleOut **transaction.AutoCandidate) (AutonomyAuditEntry, error) {
	e.mergeMu.Lock()
	defer e.mergeMu.Unlock()
	q := dbgen.New(e.app.DB)
	row, err := q.AutonomyGetAuditByID(ctx, id)
	if err != nil || row.Status != "veto_pending" {
		e.untrackPendingVeto(id)
		return row, err
	}
	cfg, _, ok := transaction.LoadAutonomySettingsWithChief(ctx, q)
	stage, _, targetMode, _, leaseExpired, axesOK := coord.EffectiveAutonomyAxes(cfg, time.Now().UTC())
	if !ok || !axesOK || stage != coord.AutoStageMerge {
		e.untrackPendingVeto(id)
		reason := "Уровень контроля снижен во время окна вето"
		if leaseExpired {
			reason = "Срок аренды автономности истёк во время окна вето"
		}
		return q.AutonomyMarkVetoed(ctx, dbgen.AutonomyMarkVetoedParams{ID: id, Reason: reason})
	}
	_, rev, plan, found, err := e.loadMergePlan(ctx, row.CommitSha)
	if err != nil {
		e.untrackPendingVeto(id)
		return AutonomyAuditEntry{}, err
	}
	if !found || !plan.CanMerge || plan.Dirty || len(plan.DirtyPaths) > 0 || len(plan.Warnings) > 0 || plan.MergeBlocked != "" {
		e.untrackPendingVeto(id)
		failed, _ := q.AutonomyMarkFailed(ctx, dbgen.AutonomyMarkFailedParams{ID: id, Reason: "Условия слияния изменились во время окна вето"})
		return failed, nil
	}
	if blocker := coord.CheckA4MergeTarget(targetMode, plan.Target, e.resolveBaseBranch(ctx, q)); blocker != "" {
		e.untrackPendingVeto(id)
		vetoed, vErr := q.AutonomyMarkVetoed(ctx, dbgen.AutonomyMarkVetoedParams{ID: id, Reason: blocker})
		if vErr == nil {
			e.publishEvent(ctx, q, "", id)
		}
		return vetoed, vErr
	}
	tracked, hasTracked := e.getPendingVeto(id)
	plannedCommits, plannedSHA, plannedTargetHead := resolvePlannedVetoScope(tracked, hasTracked, row)
	if vetoPlanDrifted(plannedCommits, plannedSHA, plannedTargetHead, collectPlanCommitSHAs(plan, plan.SHA), plan) {
		e.untrackPendingVeto(id)
		vetoed, vErr := q.AutonomyMarkVetoed(ctx, dbgen.AutonomyMarkVetoedParams{
			ID: id, Reason: "Состав коммитов изменился во время окна вето: текущее автослияние отменено",
		})
		if vErr == nil {
			e.publishEvent(ctx, q, "", id)
			if cfg.MergeVetoSeconds > 0 && hasTracked && strings.TrimSpace(plan.SHA) != "" {
				nextCand := transaction.AutoCandidate{
					CardID:    tracked.Candidate.CardID,
					CommitSHA: strings.TrimSpace(plan.SHA),
					ActorID:   tracked.Candidate.ActorID,
					GateInput: AutonomyGateInput{CoordinatorActor: tracked.Candidate.GateInput.CoordinatorActor},
					Settings:  cfg,
				}
				*rescheduleOut = &nextCand
			}
		}
		return vetoed, vErr
	}
	var snap AutonomyGateSnapshot
	if len(row.GateSnapshot) > 0 && json.Unmarshal(row.GateSnapshot, &snap) == nil {
		if dec, _ := transaction.EvaluateAutonomyGateWithLiveHedwig(ctx, q, cfg, snap.AutonomyGateInput, snap.Paths); !dec.Allowed {
			e.untrackPendingVeto(id)
			vetoed, vErr := q.AutonomyMarkVetoed(ctx, dbgen.AutonomyMarkVetoedParams{ID: id, Reason: dec.Reason})
			if vErr == nil {
				e.publishEvent(ctx, q, "", id)
			}
			return vetoed, vErr
		}
	}
	repo, ok := e.app.RepoForBranch(e.app.Project, plan.Target)
	if !ok {
		e.untrackPendingVeto(id)
		return AutonomyAuditEntry{}, deskkit.Problem("Репозиторий не подключён")
	}
	preMergeSHA, _ := repo.Head(ctx, repo.Branch)
	mergeRes, err := e.app.MergeFromMail(ctx, MergeRequest{Rev: rev, Repo: e.app.Project, Source: plan.Source, Target: plan.Target, SHA: plan.SHA, TargetHead: plan.TargetHead, SyncHead: plan.SyncHead, UpdateCheckout: plan.UpdateCheckout, Confirm: true, CleanupWorktree: true})
	if err != nil {
		e.untrackPendingVeto(id)
		log.Printf("autonomy A4 auto-merge %d failed: %v", id, err)
		failed, _ := q.AutonomyMarkFailed(ctx, dbgen.AutonomyMarkFailedParams{ID: id, Reason: err.Error()})
		return failed, err
	}
	mergedSHA := strings.TrimSpace(mergeRes.MergedSHA)
	if mergedSHA == "" {
		mergedSHA, _ = repo.Head(ctx, repo.Branch)
	}
	actor := row.ActorID
	if strings.TrimSpace(actor) == "" {
		actor = AutonomyActorSystem
	}
	e.untrackPendingVeto(id)
	updated, err := q.AutonomyMarkMerged(ctx, dbgen.AutonomyMarkMergedParams{ID: id, PreMergeSha: preMergeSHA, MergedSha: mergedSHA, Reason: "Автослияние (" + actor + ")", GateSnapshot: row.GateSnapshot})
	if err == nil {
		e.publishEvent(ctx, q, "", id)
	}
	return updated, err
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
		if err == nil {
			e.untrackPendingVeto(id)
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
