package transaction

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/riskpath"
	"vernier/internal/gitcheck"
	"vernier/internal/gitcheck/gitcmd"
	"vernier/internal/openspec"
)

const AutonomyActorCoordinator = "coordinator:chief"
const AutonomyActorSystem = "system:green_autopilot"
const AutonomyAuditSampleDefault = 10
const AutonomyVetoSecondsDefault = 15

type AutoCandidate struct {
	TaskID, TaskKey, PartKey, CommitSHA, ActorID string
	PlanVersion                                  int
	RequestID, CardID                            int64
	GateInput                                    coord.AutonomyGateInput
	Settings                                     coord.AutonomySettings
}

func (w Work) BuildSubmitAutonomyInput(taskID string, c Command, sub dbgen.AutonomyGetSubmitContextRow) (coord.AutonomyGateInput, string) {
	q := dbgen.New(w.Tx)
	var commits map[string]string
	_ = json.Unmarshal(sub.Commits, &commits)
	sha := strings.TrimSpace(commits[sub.Repo])
	if sha == "" {
		sha = strings.TrimSpace(c.SHA)
	}
	runID, baseSHA, paths := w.resolveSubmitRunScope(q, c.Run, sub)
	var diffLOC int
	if repo, ok := w.Services.Repos[sub.Repo]; ok && sha != "" {
		if baseSHA == "" {
			baseSHA = resolveFallbackBaseSHA(w.Context, repo, sub.Branch, sha)
		}
		if stats, err := repo.DiffStats(w.Context, baseSHA, sha); err == nil {
			paths, diffLOC = append(paths, stats.Paths...), stats.Lines+stats.BuiltLines
		}
	}
	riskTier := reviewpolicy.RiskHigh
	var rp reviewpolicy.RiskProfile
	if len(sub.RiskProfile) > 0 && json.Unmarshal(sub.RiskProfile, &rp) == nil {
		rec := reviewpolicy.ReconcileCachedResultRisk(rp, paths, w.Services.LoadActivePolicy())
		riskTier, diffLOC, paths = rec.Tier, max(diffLOC, rec.ChangedLines), append(append(paths, rec.BuiltPaths...), rec.UnmeasuredPaths...)
	} else if sub.Repo == "" {
		riskTier = reviewpolicy.RiskMedium
	}
	hasA1, _ := q.AutonomyHasOpenA1Blocker(w.Context, taskID)
	tainted, _ := q.AutonomyHasTaskTaint(w.Context, dbgen.AutonomyHasTaskTaintParams{TaskID: taskID, RunID: runID})
	evalOK, treeOK := w.checkSubmitEvaluatorGate(runID, sub, sha)
	reqID := sub.ID
	tgRow, tgErr := q.AutonomyGetTestGuardOutcome(w.Context, &reqID)
	tgOK := tgErr == nil && tgRow.Passed && tgRow.WaivedByLetter == nil
	refOK, eroOK := w.checkSubmitArchGates(runID, sub.Repo, sha)
	return coord.AutonomyGateInput{
		Stage: "A2", ItemKind: "submit", TaskID: taskID, TaskKey: fmt.Sprintf("VRN-%d", sub.Number), PartKey: sub.Part, PlanVersion: int(sub.PlanRev), RequestID: sub.ID,
		Risk: riskTier, Paths: riskpath.Normalize(paths), DiffLOC: diffLOC, Tainted: tainted, HasOpenA1: hasA1, HasOpenL1: hasA1,
		EvaluatorPassed: &evalOK, TreeSHAMatched: &treeOK, TestGuardPassed: &tgOK, ReflexionPassed: &refOK, ErosionPassed: &eroOK,
	}, sha
}

func (w Work) resolveSubmitRunScope(
	q *dbgen.Queries, runID int64, sub dbgen.AutonomyGetSubmitContextRow,
) (int64, string, []string) {
	var baseSHA string
	var paths []string
	if runID > 0 {
		if row, err := q.ResultRiskGetRunBaseScope(w.Context, dbgen.ResultRiskGetRunBaseScopeParams{
			ID: runID, TaskID: sub.TaskID, Part: sub.Part,
		}); err == nil {
			baseSHA = strings.TrimSpace(row.BaseSha)
			paths = append(paths, reviewpolicy.JSONPathsToStrings(row.Paths)...)
		}
	}
	if (runID <= 0 || baseSHA == "") && sub.ID > 0 {
		if row, err := q.AutonomyGetRunByRequest(w.Context, sub.ID); err == nil {
			if runID <= 0 {
				runID = row.ID
			}
			if baseSHA == "" {
				baseSHA = strings.TrimSpace(row.BaseSha)
			}
			paths = append(paths, reviewpolicy.JSONPathsToStrings(row.Paths)...)
		}
	}
	if len(paths) == 0 && sub.TaskID != "" && sub.Part != "" {
		if rawPaths, err := q.AutonomyGetPartScopePaths(w.Context, dbgen.AutonomyGetPartScopePathsParams{
			TaskID: sub.TaskID, PlanRev: sub.PlanRev, Part: sub.Part,
		}); err == nil {
			paths = append(paths, reviewpolicy.JSONPathsToStrings(rawPaths)...)
		}
	}
	return runID, baseSHA, paths
}

func resolveFallbackBaseSHA(ctx context.Context, repo gitcheck.Repository, targetBranch, sha string) string {
	target := strings.TrimSpace(targetBranch)
	if target == "" {
		target = strings.TrimSpace(repo.Branch)
	}
	cmdRepo := gitcmd.Repo{Key: repo.Key, Path: repo.Path, Branch: target}
	if target != "" {
		if targetHead, err := repo.Head(ctx, target); err == nil && strings.TrimSpace(targetHead) != "" {
			if mb, err := cmdRepo.MergeBase(ctx, strings.TrimSpace(targetHead), sha); err == nil && mb != "" && mb != sha {
				return mb
			}
		}
	}
	if parent, err := cmdRepo.Run(ctx, "rev-parse", "--verify", sha+"^"); err == nil {
		if trimmed := strings.TrimSpace(parent); gitcmd.SHAPattern.MatchString(trimmed) {
			return trimmed
		}
	}
	return ""
}

func (w Work) checkSubmitEvaluatorGate(runID int64, sub dbgen.AutonomyGetSubmitContextRow, sha string) (bool, bool) {
	var commitTree string
	if sha != "" {
		repo, ok := w.Services.Repos[sub.Repo]
		if !ok {
			return false, false
		}
		var treeErr error
		if commitTree, treeErr = repo.CommitTreeSHA(w.Context, sha); treeErr != nil || commitTree == "" {
			return false, false
		}
	}
	q := dbgen.New(w.Tx)
	rows, err := q.AutonomyListScenarioEvidence(w.Context, sub.ID)
	if err != nil || hasUnpassedRequiredEvidence(rows) {
		return false, false
	}
	if len(rows) > 0 {
		passed := make(map[string]bool, len(rows))
		for _, ev := range rows {
			if ev.Status != openspec.EvidencePassed || (sha != "" && ev.CodeSha != sha) || (commitTree != "" && ev.TreeSha != commitTree) {
				return false, false
			}
			passed[ev.Scenario] = true
		}
		return !slices.ContainsFunc(sub.RequiredChecks, func(req string) bool { return !passed[req] }), true
	}
	if len(sub.RequiredChecks) > 0 || runID <= 0 {
		return false, false
	}
	outcomes, oErr := q.AutonomyListRunCheckOutcomes(w.Context, runID)
	if oErr != nil {
		return false, false
	}
	evalCount := 0
	for _, o := range outcomes {
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(o.CheckKey)), "eval-") {
			continue
		}
		evalCount++
		if !o.Passed || (sha != "" && o.CodeSha != sha) || o.TreeSha == "" || (commitTree != "" && o.TreeSha != commitTree) {
			return false, false
		}
	}
	if evalCount > 0 {
		return true, true
	}
	return false, false
}

func hasUnpassedRequiredEvidence(rows []dbgen.AutonomyListScenarioEvidenceRow) bool {
	return slices.ContainsFunc(rows, func(ev dbgen.AutonomyListScenarioEvidenceRow) bool {
		return ev.Required && ev.Status != openspec.EvidencePassed
	})
}

func (w Work) checkSubmitArchGates(runID int64, repoKey, sha string) (refOK, eroOK bool) {
	repo, ok := w.Services.Repos[repoKey]
	if !ok || sha == "" {
		return false, false
	}
	treeFS, err := repo.SourceTreeFS(w.Context, sha)
	if err != nil {
		return false, false
	}
	policy := w.Services.LoadActivePolicy()
	budget, _, err := policy.Erosion.Resolve()
	if err != nil || policy.Invalid {
		return false, false
	}
	ignore, ignoreErr := repo.Documents(w.Context, sha, func(path string) bool {
		return path == openspec.CtxIgnoreFile
	}, openspec.CtxIgnoreFile)
	if ignoreErr == nil {
		erosionFS := treeFS
		if contents, ok := ignore[openspec.CtxIgnoreFile]; ok {
			erosionFS = submitErosionFS{FS: treeFS, ctxIgnore: contents}
		}
		eroRep, eroErr := openspec.CheckErosionFS(erosionFS, budget)
		eroOK = eroErr == nil && eroRep.OK
	}
	var arch openspec.Architecture
	files, dErr := repo.Documents(w.Context, sha, openspec.IsDocument, "openspec/architecture.yaml", "openspec/specs")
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

// submitErosionFS supplies the committed contents for the source snapshot's .ctxignore entry.
type submitErosionFS struct {
	fs.FS
	ctxIgnore string
}

func (f submitErosionFS) ReadFile(name string) ([]byte, error) {
	if name == openspec.CtxIgnoreFile {
		return []byte(f.ctxIgnore), nil
	}
	return fs.ReadFile(f.FS, name)
}

func LoadAutonomySettingsWithChief(ctx context.Context, q *dbgen.Queries) (coord.AutonomySettings, bool, bool) {
	s, err := q.AutonomyGetSettings(ctx)
	if err != nil {
		return coord.AutonomySettings{
			ControlLevel:     coord.ControlLevelA0,
			AutonomyMode:     coord.AutonomyModeStrict,
			AutoStage:        coord.AutoStageManual,
			MaxAutoRisk:      coord.AutoRiskLow,
			MergeTargetMode:  coord.MergeTargetMain,
			HedwigPolicy:     coord.HedwigPolicyPause,
			AuditSamplePct:   AutonomyAuditSampleDefault,
			MergeVetoSeconds: AutonomyVetoSecondsDefault,
		}, false, false
	}
	ctrlLevel, ok := coord.NormalizeControlLevel(s.ControlLevel)
	if !ok {
		ctrlLevel, _ = coord.NormalizeControlLevel(s.AutonomyMode)
	}
	if ctrlLevel == "" {
		ctrlLevel = coord.ControlLevelA0
	}
	stage, risk, _ := coord.ControlLevelToAxes(ctrlLevel)
	if norm, valid := coord.NormalizeAutoStage(s.AutoStage); valid {
		stage = norm
	}
	if norm, valid := coord.NormalizeAutoRisk(s.MaxAutoRisk); valid {
		risk = norm
	}
	targetMode := coord.MergeTargetMain
	if norm, valid := coord.NormalizeMergeTargetMode(s.MergeTargetMode); valid {
		targetMode = norm
	}
	hedwigPolicy := coord.HedwigPolicyPause
	if norm, valid := coord.NormalizeHedwigPolicy(s.HedwigPolicy); valid {
		hedwigPolicy = norm
	}
	return coord.AutonomySettings{
		ControlLevel:     ctrlLevel,
		AutonomyMode:     coord.ControlLevelToLegacyMode(ctrlLevel),
		AutoStage:        stage,
		MaxAutoRisk:      risk,
		MergeTargetMode:  targetMode,
		HedwigPolicy:     hedwigPolicy,
		LeaseUntil:       s.LeaseUntil,
		AuditSamplePct:   int(s.AuditSamplePct),
		MergeVetoSeconds: int(s.MergeVetoSeconds),
		UpdatedAt:        s.UpdatedAt,
	}, s.ChiefEnabled, true
}

// EvaluateAutonomyGateWithLiveHedwig evaluates the autonomy gate using live shift agent reliability signals.
func EvaluateAutonomyGateWithLiveHedwig(
	ctx context.Context,
	q *dbgen.Queries,
	cfg coord.AutonomySettings,
	in coord.AutonomyGateInput,
	touchedPaths []string,
) (coord.AutonomyDecision, coord.AgentReliabilityCheck) {
	level := cfg.ControlLevel
	if strings.TrimSpace(level) == "" {
		level = cfg.AutonomyMode
	}
	sig := loadLiveHedwigSignals(ctx, q, level, time.Now().UTC())
	return coord.EvaluateAutonomyGateWithHedwig(cfg, in, sig, touchedPaths)
}

func evaluateAutonomyGateWithLiveHedwig(
	ctx context.Context,
	q *dbgen.Queries,
	cfg coord.AutonomySettings,
	in coord.AutonomyGateInput,
	touchedPaths []string,
) (coord.AutonomyDecision, coord.AgentReliabilityCheck) {
	return EvaluateAutonomyGateWithLiveHedwig(ctx, q, cfg, in, touchedPaths)
}

func RecordAutonomyDecisionLog(ctx context.Context, q *dbgen.Queries, taskID, taskKey, partKey string, planRev int, reqID int64, stage, sha, srcBranch, tgtBranch, mode string, risk reviewpolicy.RiskTier, dec coord.AutonomyDecision) {
	action := "escalated"
	if dec.Allowed {
		action = "auto_accept"
	} else if dec.AuditSampled {
		action = "audit_sample"
	}
	if normStage, ok := deskkit.NormalizeGateStage(stage); ok {
		stage = normStage
	}
	snapJSON, _ := json.Marshal(dec.GateSnapshot)
	_, _ = q.AutonomyInsertAuditLog(ctx, dbgen.AutonomyInsertAuditLogParams{
		TaskID: taskID, TaskKey: taskKey, PartKey: partKey, PlanVersion: int32(planRev), RequestID: reqID,
		Stage: stage, Action: action, ActorID: AutonomyActorSystem, AutonomyMode: mode, RiskTier: string(risk),
		AuditSampled: dec.AuditSampled, CommitSha: sha, SourceBranch: srcBranch, TargetBranch: tgtBranch,
		Status: "recorded", Reason: dec.Reason, GateSnapshot: snapJSON,
	})
}
