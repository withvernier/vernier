package desk

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/riskpath"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

const (
	AutonomyModeStrict         = "strict"
	AutonomyModeSemiAuto       = "semi_auto"
	AutonomyModeGreenAutopilot = "green_autopilot"
	AutonomyActorSystem        = "system:green_autopilot"
	AutonomyAuditSampleReason  = "Выборочный аудит (анти-дрейф)"
	AutonomyMaxAutoLOC         = 350
	AutonomyAuditSampleDefault = 10
	AutonomyAuditSampleMax     = 50
	AutonomyVetoSecondsDefault = 15
	AutonomyVetoSecondsMax     = 60
	autonomyAuditListLimit     = 50
)

var (
	errAutonomyNotFound = errors.New("запись автономии не найдена")
	errAutonomyConflict = errors.New("состояние записи автономии уже изменилось")
	appAutonomyEngines  sync.Map
)

type AutonomySettings struct {
	AutonomyMode     string    `json:"autonomy_mode"`
	AuditSamplePct   int       `json:"audit_sample_pct"`
	MergeVetoSeconds int       `json:"merge_veto_seconds"`
	UpdatedAt        time.Time `json:"updated_at,omitempty"`
}
type AutonomyGateInput struct {
	Stage             string   `json:"stage"`
	ItemKind          string   `json:"item_kind,omitempty"`
	TaskID            string   `json:"task_id"`
	TaskKey           string   `json:"task_key,omitempty"`
	PartKey           string   `json:"part_key,omitempty"`
	PlanVersion       int      `json:"plan_version"`
	RequestID         int64    `json:"request_id,omitempty"`
	Risk              RiskTier `json:"risk"`
	Paths             []string `json:"paths,omitempty"`
	DiffLOC           int      `json:"diff_loc"`
	Tainted           bool     `json:"tainted"`
	HasOpenL1         bool     `json:"has_open_l1,omitempty"`
	PreflightWarnings int      `json:"preflight_warnings"`
	PreflightFailed   bool     `json:"preflight_failed,omitempty"`
	EvaluatorPassed   *bool    `json:"evaluator_passed,omitempty"`
	TreeSHAMatched    *bool    `json:"tree_sha_matched,omitempty"`
	TestGuardPassed   *bool    `json:"test_guard_passed,omitempty"`
	ReflexionPassed   *bool    `json:"reflexion_passed,omitempty"`
	ErosionPassed     *bool    `json:"erosion_passed,omitempty"`
	MergeChecksPassed *bool    `json:"merge_checks_passed,omitempty"`
	DirtyPaths        []string `json:"dirty_paths,omitempty"`
}
type AutonomyGateSnapshot struct {
	AutonomyGateInput
	Mode           string   `json:"autonomy_mode"`
	AuditSamplePct int      `json:"audit_sample_pct"`
	AuditBucket    int      `json:"audit_bucket"`
	AuditSampled   bool     `json:"audit_sampled"`
	Blockers       []string `json:"blockers,omitempty"`
}
type AutonomyDecision struct {
	Allowed      bool                 `json:"allowed"`
	AuditSampled bool                 `json:"audit_sampled"`
	AuditBucket  int                  `json:"audit_bucket"`
	Reason       string               `json:"reason"`
	Blockers     []string             `json:"blockers,omitempty"`
	GateSnapshot AutonomyGateSnapshot `json:"gate_snapshot"`
}
type AutonomyAuditEntry = dbgen.AutonomyAuditLog
type CoordinatorAutonomyStatusResponse struct {
	AutonomySettings
	PendingMerges []AutonomyAuditEntry `json:"pending_merges"`
	RecentMerges  []AutonomyAuditEntry `json:"recent_merges"`
	AuditLog      []AutonomyAuditEntry `json:"audit_log"`
	Rev           int64                `json:"rev"`
}
type CoordinatorAutonomyUpdateRequest struct {
	AutonomyMode     *string `json:"autonomy_mode,omitempty"`
	AuditSamplePct   *int    `json:"audit_sample_pct,omitempty"`
	MergeVetoSeconds *int    `json:"merge_veto_seconds,omitempty"`
}
type CoordinatorAutonomyActionRequest struct {
	ID     int64  `json:"id"`
	Reason string `json:"reason,omitempty"`
}
type deskAutonomy struct {
	app     *App
	mergeMu sync.Mutex
}
type l4AutoCandidate struct {
	TaskID, TaskKey, PartKey, CommitSHA string
	PlanVersion                         int
	RequestID                           int64
	GateInput                           AutonomyGateInput
	Settings                            AutonomySettings
}

func ValidAutonomyMode(mode string) bool {
	return mode == AutonomyModeStrict || mode == AutonomyModeSemiAuto || mode == AutonomyModeGreenAutopilot
}
func IsProtectedPerimeterPath(raw string) bool {
	return riskpath.Protected(raw)
}

func AutonomyAuditBucket(taskID string, planVersion int) int {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", strings.TrimSpace(taskID), planVersion)))
	return int(binary.BigEndian.Uint32(sum[:4]) % 100)
}
func ShouldAutonomyAuditSample(taskID string, planVersion, auditSamplePct, diffLOC int) (bool, int, string) {
	b := AutonomyAuditBucket(taskID, planVersion)
	if diffLOC > AutonomyMaxAutoLOC || (auditSamplePct > 0 && b < auditSamplePct) {
		return true, b, AutonomyAuditSampleReason
	}
	return false, b, ""
}

func EvaluateAutonomyGate(cfg AutonomySettings, in AutonomyGateInput) AutonomyDecision {
	in.Stage, in.ItemKind, in.Paths = strings.ToUpper(strings.TrimSpace(in.Stage)), strings.ToLower(strings.TrimSpace(in.ItemKind)), riskpath.Normalize(in.Paths)
	bucket := AutonomyAuditBucket(in.TaskID, in.PlanVersion)
	snap := AutonomyGateSnapshot{AutonomyGateInput: in, Mode: cfg.AutonomyMode, AuditSamplePct: cfg.AuditSamplePct, AuditBucket: bucket}
	if !ValidAutonomyMode(cfg.AutonomyMode) || cfg.AutonomyMode == AutonomyModeStrict {
		snap.Blockers = []string{"Режим strict: требуется подтверждение оператора"}
		return AutonomyDecision{AuditBucket: bucket, Reason: snap.Blockers[0], Blockers: snap.Blockers, GateSnapshot: snap}
	}
	if blockers := collectAutonomyBlockers(cfg, in); len(blockers) > 0 {
		snap.Blockers = blockers
		return AutonomyDecision{AuditBucket: bucket, Reason: strings.Join(blockers, "; "), Blockers: blockers, GateSnapshot: snap}
	}
	if sampled, b, reason := ShouldAutonomyAuditSample(in.TaskID, in.PlanVersion, cfg.AuditSamplePct, in.DiffLOC); sampled {
		snap.AuditSampled, snap.Blockers = true, []string{reason}
		return AutonomyDecision{AuditSampled: true, AuditBucket: b, Reason: reason, Blockers: snap.Blockers, GateSnapshot: snap}
	}
	return AutonomyDecision{Allowed: true, AuditBucket: bucket, Reason: "Авто-принято (100% зелёные гейты)", GateSnapshot: snap}
}

func collectAutonomyBlockers(cfg AutonomySettings, in AutonomyGateInput) []string {
	var b, perim []string
	add := func(cond bool, msg string) {
		if cond {
			b = append(b, msg)
		}
	}
	add(in.Stage == "L1" || in.ItemKind == "proposal" || in.ItemKind == "ask" || in.ItemKind == "critical", "L1 всегда требует решения оператора")
	add(in.Stage != "L1" && in.Stage != "L2" && in.Stage != "L3" && in.Stage != "L4", "Неизвестная стадия: fail-closed эскалация")
	add(in.Stage == "L4" && cfg.AutonomyMode != AutonomyModeGreenAutopilot, "Авто-слияние L4 доступно только в режиме green_autopilot")
	add(in.HasOpenL1, "Открыт L1-блокер задачи")
	add(in.Risk != RiskLow && in.Risk != RiskMedium, "Риск high или не классифицирован")
	for _, p := range in.Paths {
		if IsProtectedPerimeterPath(p) {
			perim = append(perim, p)
		}
	}
	add(len(perim) > 0, "Затронут защищённый периметр: "+strings.Join(perim, ", "))
	add(in.Tainted, "Активен IFC taint")
	add(in.PreflightFailed || in.PreflightWarnings > 0, "Предупреждения или ошибки Plan Preflight")
	if in.Stage == "L3" || in.Stage == "L4" {
		add(in.EvaluatorPassed == nil || !*in.EvaluatorPassed, "Отсутствует или не пройден Evaluator / ScenarioEvidence")
		add(in.TreeSHAMatched == nil || !*in.TreeSHAMatched, "Отсутствует или не совпадает tree_sha в ScenarioEvidence")
		add(in.TestGuardPassed == nil || !*in.TestGuardPassed, "Отсутствует или не пройден test-guard")
		add(in.ReflexionPassed == nil || !*in.ReflexionPassed, "Отсутствует или не пройдена проверка reflexion")
		add(in.ErosionPassed == nil || !*in.ErosionPassed, "Отсутствует или не пройдена проверка erosion")
	}
	if in.Stage == "L4" {
		add(in.MergeChecksPassed == nil || !*in.MergeChecksPassed, "Отсутствуют или не пройдены merge_checks")
		add(len(in.DirtyPaths) > 0, "Целевая ветка содержит dirtyPaths: "+strings.Join(in.DirtyPaths, ", "))
	}
	return b
}

func (a *App) autonomyEngine() *deskAutonomy {
	if v, ok := appAutonomyEngines.Load(a); ok {
		return v.(*deskAutonomy)
	}
	actual, _ := appAutonomyEngines.LoadOrStore(a, &deskAutonomy{app: a})
	return actual.(*deskAutonomy)
}

func mapAutonomyErr(err error) error {
	if errors.Is(err, errAutonomyNotFound) {
		return huma.Error404NotFound(err.Error())
	}
	if errors.Is(err, errAutonomyConflict) {
		return huma.Error409Conflict(err.Error())
	}
	return mapAPIError(err)
}

func (e *deskAutonomy) status(ctx context.Context) (CoordinatorAutonomyStatusResponse, error) {
	q := dbgen.New(e.app.db)
	eErr := q.CoordinatorEnsureSettings(ctx)
	s, sErr := q.AutonomyGetSettings(ctx)
	pending, pErr := q.AutonomyListPendingVetoes(ctx)
	recent, rErr := q.AutonomyListRecentL4(ctx, autonomyAuditListLimit)
	logs, lErr := q.AutonomyListAuditLog(ctx, autonomyAuditListLimit)
	if err := errors.Join(eErr, sErr, pErr, rErr, lErr); err != nil {
		return CoordinatorAutonomyStatusResponse{}, err
	}
	rev, _ := q.GetDeskRev(ctx)
	return CoordinatorAutonomyStatusResponse{
		AutonomySettings: AutonomySettings{AutonomyMode: s.AutonomyMode, AuditSamplePct: int(s.AuditSamplePct), MergeVetoSeconds: int(s.MergeVetoSeconds), UpdatedAt: s.UpdatedAt},
		PendingMerges:    pending, RecentMerges: recent, AuditLog: logs, Rev: rev,
	}, nil
}

func (e *deskAutonomy) updateSettings(ctx context.Context, req CoordinatorAutonomyUpdateRequest) (CoordinatorAutonomyStatusResponse, error) {
	q := dbgen.New(e.app.db)
	eErr := q.CoordinatorEnsureSettings(ctx)
	cur, gErr := q.AutonomyGetSettings(ctx)
	if err := errors.Join(eErr, gErr); err != nil {
		return CoordinatorAutonomyStatusResponse{}, err
	}
	mode, samplePct, vetoSec := cur.AutonomyMode, int(cur.AuditSamplePct), int(cur.MergeVetoSeconds)
	if req.AutonomyMode != nil {
		if mode = strings.ToLower(strings.TrimSpace(*req.AutonomyMode)); !ValidAutonomyMode(mode) {
			return CoordinatorAutonomyStatusResponse{}, problem("Недопустимый autonomy_mode (strict, semi_auto, green_autopilot)")
		}
	}
	if req.AuditSamplePct != nil {
		if samplePct = *req.AuditSamplePct; samplePct < 0 || samplePct > AutonomyAuditSampleMax {
			return CoordinatorAutonomyStatusResponse{}, problem("audit_sample_pct должен быть от 0 до 50")
		}
	}
	if req.MergeVetoSeconds != nil {
		if vetoSec = *req.MergeVetoSeconds; vetoSec < 0 || vetoSec > AutonomyVetoSecondsMax {
			return CoordinatorAutonomyStatusResponse{}, problem("merge_veto_seconds должен быть от 0 до 60")
		}
	}
	if _, err := q.AutonomyUpdateSettings(ctx, dbgen.AutonomyUpdateSettingsParams{AutonomyMode: mode, AuditSamplePct: int32(samplePct), MergeVetoSeconds: int32(vetoSec)}); err != nil {
		return CoordinatorAutonomyStatusResponse{}, err
	}
	snapJSON, _ := json.Marshal(map[string]any{"prev_mode": cur.AutonomyMode, "autonomy_mode": mode, "audit_sample_pct": samplePct, "merge_veto_seconds": vetoSec})
	_, _ = q.AutonomyInsertAuditLog(ctx, dbgen.AutonomyInsertAuditLogParams{Stage: "config", Action: "config_change", ActorID: "operator", AutonomyMode: mode, Status: "recorded", GateSnapshot: snapJSON, Reason: fmt.Sprintf("Режим %s (audit=%d%%, veto=%ds)", mode, samplePct, vetoSec)})
	res, err := e.status(ctx)
	if err == nil {
		e.app.publishEvent(StreamEvent{Rev: res.Rev, Kind: "autonomy", Private: true})
	}
	return res, err
}

func (w work) buildSubmitAutonomyInput(taskID string, c Command, sub dbgen.AutonomyGetSubmitContextRow) (AutonomyGateInput, string) {
	q := dbgen.New(w.Tx)
	var commits map[string]string
	_ = json.Unmarshal(sub.Commits, &commits)
	sha := strings.TrimSpace(commits[sub.Repo])
	if sha == "" {
		sha = strings.TrimSpace(c.SHA)
	}
	var paths []string
	var baseSHA string
	var diffLOC int
	if c.Run > 0 {
		if row, err := q.ResultRiskGetRunBaseScope(w.Context, dbgen.ResultRiskGetRunBaseScopeParams{ID: c.Run, TaskID: sub.TaskID, Part: sub.Part}); err == nil {
			baseSHA, paths = row.BaseSha, append(paths, jsonPathsToStrings(row.Paths)...)
		}
	}
	if repo, ok := w.app.repos[sub.Repo]; ok && sha != "" {
		if stats, err := repo.DiffStats(w.Context, baseSHA, sha); err == nil {
			paths, diffLOC = append(paths, stats.Paths...), stats.Lines+stats.BuiltLines
		}
	}
	riskTier := RiskHigh
	var rp RiskProfile
	if len(sub.RiskProfile) > 0 && json.Unmarshal(sub.RiskProfile, &rp) == nil {
		rec := reconcileCachedResultRisk(rp, paths, w.app.loadActivePolicy())
		riskTier, diffLOC, paths = rec.Tier, max(diffLOC, rec.ChangedLines), append(append(paths, rec.BuiltPaths...), rec.UnmeasuredPaths...)
	} else if sub.Repo == "" {
		riskTier = RiskMedium
	}
	hasL1, _ := q.AutonomyHasOpenL1Blocker(w.Context, taskID)
	tainted, _ := q.AutonomyHasTaskTaint(w.Context, dbgen.AutonomyHasTaskTaintParams{TaskID: taskID, RunID: c.Run})
	evalOK, treeOK := w.checkSubmitEvaluatorGate(sub, sha)
	reqID := sub.ID
	tgRow, tgErr := q.AutonomyGetTestGuardOutcome(w.Context, &reqID)
	tgOK := tgErr == nil && tgRow.Passed && tgRow.WaivedByLetter == nil
	refOK, eroOK := w.checkSubmitArchGates(c.Run, sub.Repo, sha)
	return AutonomyGateInput{
		Stage: "L3", ItemKind: "submit", TaskID: taskID, TaskKey: fmt.Sprintf("VRN-%d", sub.Number), PartKey: sub.Part, PlanVersion: int(sub.PlanRev), RequestID: sub.ID,
		Risk: riskTier, Paths: riskpath.Normalize(paths), DiffLOC: diffLOC, Tainted: tainted, HasOpenL1: hasL1,
		EvaluatorPassed: &evalOK, TreeSHAMatched: &treeOK, TestGuardPassed: &tgOK, ReflexionPassed: &refOK, ErosionPassed: &eroOK,
	}, sha
}

func (w work) checkSubmitEvaluatorGate(sub dbgen.AutonomyGetSubmitContextRow, sha string) (bool, bool) {
	rows, err := dbgen.New(w.Tx).AutonomyListScenarioEvidence(w.Context, sub.ID)
	if err != nil || len(rows) == 0 {
		return false, false
	}
	var commitTree string
	if repo, ok := w.app.repos[sub.Repo]; ok && sha != "" {
		if commitTree, err = repo.CommitTreeSHA(w.Context, sha); err != nil || commitTree == "" {
			return false, false
		}
	}
	passed := make(map[string]bool, len(rows))
	for _, ev := range rows {
		if ev.Status != openspec.EvidencePassed || (sha != "" && ev.CodeSha != sha) || (commitTree != "" && ev.TreeSha != commitTree) {
			return false, false
		}
		passed[ev.Scenario] = true
	}
	return !slices.ContainsFunc(sub.RequiredChecks, func(req string) bool { return !passed[req] }), true
}

func (w work) checkSubmitArchGates(runID int64, repoKey, sha string) (refOK, eroOK bool) {
	repo, ok := w.app.repos[repoKey]
	if !ok || sha == "" {
		return false, false
	}
	treeFS, err := repo.SourceTreeFS(w.Context, sha)
	if err != nil {
		return false, false
	}
	eroRep, eroErr := openspec.CheckErosionFS(treeFS, openspec.DefaultErosionBudget())
	eroOK = eroErr == nil && eroRep.OK
	var arch openspec.Architecture
	files, dErr := repo.Documents(w.Context, sha, openspec.IsDocument, "openspec/architecture.yaml")
	if dErr != nil {
		return false, eroOK
	}
	if len(files) > 0 {
		lib, lErr := openspec.ReadLibrary(files)
		if lErr != nil {
			return false, eroOK
		}
		arch = lib.Architecture
	}
	refRep, refErr := openspec.CheckReflexionFS(treeFS, arch)
	refOK = refErr == nil && refRep.OK
	if runID > 0 {
		if outcomes, oErr := dbgen.New(w.Tx).AutonomyListRunCheckOutcomes(w.Context, runID); oErr == nil {
			for _, o := range outcomes {
				k := strings.ToLower(o.CheckKey)
				refOK, eroOK = refOK && (o.Passed || !strings.Contains(k, "reflexion")), eroOK && (o.Passed || !strings.Contains(k, "erosion"))
			}
		}
	}
	return refOK, eroOK
}
func (e *deskAutonomy) loadMergePlan(ctx context.Context, sha string) (json.RawMessage, int64, gitcheck.Integration, bool, error) {
	var state json.RawMessage
	if err := e.app.db.QueryRow(ctx, stateQuery).Scan(&state); err != nil {
		return nil, 0, gitcheck.Integration{}, false, err
	}
	var meta struct{ Rev int64 }
	_ = json.Unmarshal(state, &meta)
	for _, p := range e.app.integrations(ctx, state) {
		if p.SHA == sha || slices.Contains(p.Commits, sha) {
			return state, meta.Rev, p, true, nil
		}
	}
	return state, meta.Rev, gitcheck.Integration{}, false, nil
}
func (e *deskAutonomy) schedulePostCommitL4(cand l4AutoCandidate) {
	a := e.app
	if a == nil || a.db == nil || a.warmupCtx == nil {
		return
	}
	a.warmupMu.Lock()
	if a.warmupCtx.Err() != nil {
		a.warmupMu.Unlock()
		return
	}
	a.warmupWG.Add(1)
	a.warmupMu.Unlock()
	go func() {
		defer a.warmupWG.Done()
		ctx, q := a.warmupCtx, dbgen.New(a.db)
		for range 40 {
			if decided, err := q.AutonomyHasDecision(ctx, cand.RequestID); err == nil && decided {
				break
			}
			if !sleepCtx(ctx, 15*time.Millisecond) {
				return
			}
		}
		if entry, queued := e.queueL4AutoMerge(ctx, cand); queued && (entry.VetoUntil == nil || sleepCtx(ctx, time.Until(*entry.VetoUntil))) {
			_, _ = e.executePendingAutoMerge(ctx, entry.ID)
		}
	}()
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

func (e *deskAutonomy) queueL4AutoMerge(ctx context.Context, cand l4AutoCandidate) (AutonomyAuditEntry, bool) {
	q := dbgen.New(e.app.db)
	cfg, ok := loadAutonomySettings(ctx, q)
	if !ok || cfg.AutonomyMode != AutonomyModeGreenAutopilot {
		return AutonomyAuditEntry{}, false
	}
	state, _, plan, found, err := e.loadMergePlan(ctx, cand.CommitSHA)
	if err != nil {
		return AutonomyAuditEntry{}, false
	}
	mergeOK, dirtyPaths := false, plan.DirtyPaths
	if found && plan.Dirty && len(dirtyPaths) == 0 {
		dirtyPaths = []string{"<dirty>"}
	}
	if repo, rOK := e.app.repos[e.app.project]; found && rOK && plan.CanMerge && len(plan.Warnings) == 0 && len(plan.Conflicts) == 0 && plan.MergeBlocked == "" {
		_, sErr := integrationSuite(ctx, repo, plan, state)
		mergeOK = sErr == nil
	}
	l4In := cand.GateInput
	l4In.Stage, l4In.ItemKind, l4In.MergeChecksPassed, l4In.DirtyPaths = "L4", "merge", &mergeOK, dirtyPaths
	dec := EvaluateAutonomyGate(cfg, l4In)
	if !dec.Allowed {
		recordAutonomyDecisionLog(ctx, q, cand.TaskID, cand.TaskKey, cand.PartKey, cand.PlanVersion, cand.RequestID, "L4", cand.CommitSHA, plan.Source, plan.Target, cfg.AutonomyMode, l4In.Risk, dec)
		return AutonomyAuditEntry{}, false
	}
	snapJSON, _ := json.Marshal(dec.GateSnapshot)
	vetoUntil := time.Now().Add(time.Duration(cfg.MergeVetoSeconds) * time.Second)
	row, err := q.AutonomyInsertAuditLog(ctx, dbgen.AutonomyInsertAuditLogParams{TaskID: cand.TaskID, TaskKey: cand.TaskKey, PartKey: cand.PartKey, PlanVersion: int32(cand.PlanVersion), RequestID: cand.RequestID, Stage: "L4", Action: "veto_queued", ActorID: AutonomyActorSystem, AutonomyMode: cfg.AutonomyMode, RiskTier: string(l4In.Risk), CommitSha: cand.CommitSHA, SourceBranch: plan.Source, TargetBranch: plan.Target, PreMergeSha: plan.TargetHead, Status: "veto_pending", VetoUntil: &vetoUntil, Reason: fmt.Sprintf("Окно вето %dс перед авто-слиянием", cfg.MergeVetoSeconds), GateSnapshot: snapJSON})
	if err != nil {
		return AutonomyAuditEntry{}, false
	}
	e.publishEvent(ctx, q, cand.TaskID, row.ID)
	return row, true
}

func (e *deskAutonomy) executePendingAutoMerge(ctx context.Context, id int64) (AutonomyAuditEntry, error) {
	e.mergeMu.Lock()
	defer e.mergeMu.Unlock()
	q := dbgen.New(e.app.db)
	row, err := q.AutonomyGetAuditByID(ctx, id)
	if err != nil || row.Status != "veto_pending" {
		return row, err
	}
	if cfg, ok := loadAutonomySettings(ctx, q); !ok || cfg.AutonomyMode != AutonomyModeGreenAutopilot {
		return q.AutonomyMarkVetoed(ctx, dbgen.AutonomyMarkVetoedParams{ID: id, Reason: "Режим автономии снижен во время окна вето"})
	}
	_, rev, plan, found, err := e.loadMergePlan(ctx, row.CommitSha)
	if err != nil {
		return AutonomyAuditEntry{}, err
	}
	if !found || !plan.CanMerge || plan.Dirty || len(plan.DirtyPaths) > 0 || len(plan.Warnings) > 0 || plan.MergeBlocked != "" {
		failed, _ := q.AutonomyMarkFailed(ctx, dbgen.AutonomyMarkFailedParams{ID: id, Reason: "Условия слияния изменились во время окна вето"})
		return failed, nil
	}
	repo, ok := e.app.repoForBranch(e.app.project, plan.Target)
	if !ok {
		return AutonomyAuditEntry{}, problem("Репозиторий не подключён")
	}
	preMergeSHA, _ := repo.Head(ctx, repo.Branch)
	if _, err := e.app.mergeFromMail(ctx, mergeRequest{Rev: rev, Repo: e.app.project, Source: plan.Source, Target: plan.Target, SHA: plan.SHA, TargetHead: plan.TargetHead, SyncHead: plan.SyncHead, UpdateCheckout: plan.UpdateCheckout, Confirm: true}); err != nil {
		log.Printf("autonomy L4 auto-merge %d failed: %v", id, err)
		failed, _ := q.AutonomyMarkFailed(ctx, dbgen.AutonomyMarkFailedParams{ID: id, Reason: err.Error()})
		return failed, err
	}
	mergedSHA, _ := repo.Head(ctx, repo.Branch)
	updated, err := q.AutonomyMarkMerged(ctx, dbgen.AutonomyMarkMergedParams{ID: id, PreMergeSha: preMergeSHA, MergedSha: mergedSHA, Reason: "Авто-слияние (" + AutonomyActorSystem + ")", GateSnapshot: row.GateSnapshot})
	if err == nil {
		e.publishEvent(ctx, q, "", id)
	}
	return updated, err
}
func (e *deskAutonomy) transitionL4(ctx context.Context, id int64, reason string, undo bool) (AutonomyAuditEntry, error) {
	if id <= 0 {
		return AutonomyAuditEntry{}, problem("Укажите id записи авто-слияния")
	}
	e.mergeMu.Lock()
	defer e.mergeMu.Unlock()
	q := dbgen.New(e.app.db)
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
		if cur.Stage != "L4" || cur.Status != "merged" {
			return AutonomyAuditEntry{}, errAutonomyConflict
		}
		revertedSHA, rErr := e.app.revertAutoMerge(ctx, cur.TargetBranch, cur.PreMergeSha, cur.MergedSha)
		if rErr != nil {
			return AutonomyAuditEntry{}, rErr
		}
		if reason == "" {
			reason = "Откат L4 авто-слияния оператором"
		}
		updated, err = q.AutonomyMarkReverted(ctx, dbgen.AutonomyMarkRevertedParams{ID: id, RevertedSha: revertedSHA, Reason: reason})
	}
	if err == nil {
		e.publishEvent(ctx, q, "", id)
	}
	return updated, err
}
func (e *deskAutonomy) publishEvent(ctx context.Context, q *dbgen.Queries, taskID string, reqID int64) {
	rev, _ := q.GetDeskRev(ctx)
	e.app.publishEvent(StreamEvent{Rev: rev, Kind: "autonomy", Task: taskID, Request: reqID, Private: true})
}
func revertAutoMergeGit(ctx context.Context, repo gitcheck.Repository, head, preMergeSHA, mergedSHA string) (string, error) {
	checkout, err := repo.CheckoutTarget(ctx)
	if err != nil {
		return "", err
	}
	runGit := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo.Path}, args...)...)
		cmd.Env = scratchGitEnv("", "", "")
		return cmd.CombinedOutput()
	}
	if head == mergedSHA {
		args := []string{"update-ref", "refs/heads/" + repo.Branch, preMergeSHA, mergedSHA}
		if checkout {
			args = []string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "reset", "--hard", preMergeSHA}
		}
		if out, err := runGit(args...); err != nil {
			return "", fmt.Errorf("не удалось откатить ветку: %s", strings.TrimSpace(string(out)))
		}
		return preMergeSHA, nil
	}
	if !checkout {
		return "", errors.New("целевая ветка не активна для revert")
	}
	pOut, err := runGit("rev-list", "--parents", "-n", "1", mergedSHA)
	if err != nil {
		return "", errors.New("не удалось прочитать родителей коммита для revert")
	}
	args := []string{"-c", "core.hooksPath=/dev/null", "-c", "commit.gpgSign=false", "-c", "user.name=Vernier Desk", "-c", "user.email=vrn-desk@local", "revert", "--no-edit"}
	if len(strings.Fields(string(pOut))) > 2 {
		args = append(args, "-m", "1")
	}
	if out, err := runGit(append(args, mergedSHA)...); err != nil {
		_, _ = runGit("revert", "--abort")
		return "", fmt.Errorf("git revert не выполнен: %s", strings.TrimSpace(string(out)))
	}
	return repo.Head(ctx, repo.Branch)
}
func loadAutonomySettings(ctx context.Context, q *dbgen.Queries) (AutonomySettings, bool) {
	s, err := q.AutonomyGetSettings(ctx)
	if err != nil {
		return AutonomySettings{AutonomyMode: AutonomyModeStrict, AuditSamplePct: AutonomyAuditSampleDefault, MergeVetoSeconds: AutonomyVetoSecondsDefault}, false
	}
	return AutonomySettings{AutonomyMode: s.AutonomyMode, AuditSamplePct: int(s.AuditSamplePct), MergeVetoSeconds: int(s.MergeVetoSeconds), UpdatedAt: s.UpdatedAt}, true
}
func recordAutonomyDecisionLog(ctx context.Context, q *dbgen.Queries, taskID, taskKey, partKey string, planRev int, reqID int64, stage, sha, srcBranch, tgtBranch, mode string, risk RiskTier, dec AutonomyDecision) {
	action := "escalated"
	if dec.Allowed {
		action = "auto_accept"
	} else if dec.AuditSampled {
		action = "audit_sample"
	}
	snapJSON, _ := json.Marshal(dec.GateSnapshot)
	_, _ = q.AutonomyInsertAuditLog(ctx, dbgen.AutonomyInsertAuditLogParams{TaskID: taskID, TaskKey: taskKey, PartKey: partKey, PlanVersion: int32(planRev), RequestID: reqID, Stage: stage, Action: action, ActorID: AutonomyActorSystem, AutonomyMode: mode, RiskTier: string(risk), AuditSampled: dec.AuditSampled, CommitSha: sha, SourceBranch: srcBranch, TargetBranch: tgtBranch, Status: "recorded", Reason: dec.Reason, GateSnapshot: snapJSON})
}
func patchCoordinatorOpenAPI(api huma.API) {
	if oa := api.OpenAPI(); oa != nil && oa.Components != nil && oa.Components.Schemas != nil {
		if s := oa.Components.Schemas.Map()["CoordinatorActionCardView"]; s != nil {
			s.Required = slices.DeleteFunc(s.Required, func(f string) bool { return f == "executable" })
		}
	}
}
