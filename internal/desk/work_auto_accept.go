package desk

import (
	"fmt"
	"vernier/internal/desk/dbgen"
	"vernier/internal/openspec"
)

func countBlockingPreflightWarnings(warnings []openspec.PlanPreflightWarning) int {
	n := 0
	for _, w := range warnings {
		if w.Code != sharedCheckScenarioCode {
			n++
		}
	}
	return n
}

func (w work) maybeAutoAcceptPlan(taskID string, c Command, out *actionResult) {
	if out == nil || out.Request <= 0 || w.app == nil {
		return
	}
	q := dbgen.New(w.Tx)
	cfg, ok := loadAutonomySettings(w.Context, q)
	if !ok || cfg.AutonomyMode == AutonomyModeStrict {
		return
	}
	planCtx, err := q.AutonomyGetPlanContext(w.Context, out.Request)
	if err != nil {
		return
	}
	var allPaths []string
	for _, r := range c.Rows {
		allPaths = append(allPaths, r.Paths...)
	}
	risk := AssessRiskWithPolicy(allPaths, 0, w.app.loadActivePolicy())
	hasL1, _ := q.AutonomyHasOpenL1Blocker(w.Context, taskID)
	tainted, _ := q.AutonomyHasTaskTaint(w.Context, dbgen.AutonomyHasTaskTaintParams{TaskID: taskID, RunID: c.Run})
	taskKey := fmt.Sprintf("VRN-%d", planCtx.Number)
	dec := EvaluateAutonomyGate(cfg, AutonomyGateInput{
		Stage: "L2", ItemKind: "plan", TaskID: taskID, TaskKey: taskKey,
		PlanVersion: int(planCtx.PlanRev), RequestID: out.Request,
		Risk: risk.Tier, Paths: allPaths, Tainted: tainted, HasOpenL1: hasL1,
		PreflightWarnings: countBlockingPreflightWarnings(out.Warnings),
	})
	recordAutonomyDecisionLog(w.Context, q, taskID, taskKey, "", int(planCtx.PlanRev), out.Request, "L2", "", "", planCtx.Branch, cfg.AutonomyMode, risk.Tier, dec)
	if !dec.Allowed {
		return
	}
	reason := dec.Reason
	if err := q.AutonomyInsertDecision(w.Context, dbgen.AutonomyInsertDecisionParams{
		RequestID: out.Request, ActorID: AutonomyActorSystem, Verdict: "approve", Reason: &reason,
	}); err != nil {
		return
	}
	_ = w.afterApprove(out.Request)
}

func (w work) maybeAutoAcceptSubmit(taskID string, c Command, out *actionResult) {
	if out == nil || out.Request <= 0 || w.app == nil {
		return
	}
	q := dbgen.New(w.Tx)
	cfg, ok := loadAutonomySettings(w.Context, q)
	if !ok || cfg.AutonomyMode == AutonomyModeStrict {
		return
	}
	sub, err := q.AutonomyGetSubmitContext(w.Context, out.Request)
	if err != nil {
		return
	}
	in, sha := w.buildSubmitAutonomyInput(taskID, c, sub)
	dec := EvaluateAutonomyGate(cfg, in)
	recordAutonomyDecisionLog(w.Context, q, taskID, in.TaskKey, sub.Part, int(sub.PlanRev), out.Request, "L3", sha, "", sub.Branch, cfg.AutonomyMode, in.Risk, dec)
	if !dec.Allowed {
		return
	}
	reason := dec.Reason
	if err := q.AutonomyInsertDecision(w.Context, dbgen.AutonomyInsertDecisionParams{
		RequestID: out.Request, ActorID: AutonomyActorSystem, Verdict: "approve", Reason: &reason,
	}); err != nil {
		return
	}
	_ = w.afterApprove(out.Request)
	if cfg.AutonomyMode == AutonomyModeGreenAutopilot && sub.Repo != "" && sha != "" {
		w.app.autonomyEngine().schedulePostCommitL4(l4AutoCandidate{
			TaskID: taskID, TaskKey: in.TaskKey, PartKey: sub.Part, PlanVersion: int(sub.PlanRev),
			RequestID: out.Request, CommitSHA: sha, GateInput: in, Settings: cfg,
		})
	}
}
