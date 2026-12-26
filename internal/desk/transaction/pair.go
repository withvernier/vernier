package transaction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
	"vernier/internal/schedule"
	"vernier/internal/security"
)

func (a *Services) PairStart(ctx context.Context, req PairStartRequest) (PairStartResponse, error) {
	prepared, err := runtime.PreparePairStart(ctx, runtime.PairStartInput{Project: a.Project, Repo: req.Repo, Title: req.Title, Paths: req.Paths, Holder: req.Holder, Root: req.Root, Branch: req.Branch, BaseSHA: req.BaseSHA}, a.ActiveBranch(), a.RepoForBranch, CheckNoSecrets, ParseHolder)
	if err != nil {
		return PairStartResponse{}, err
	}
	repoKey, title, normPaths, holder, root, branch, baseSHA := prepared.RepoKey, prepared.Title, prepared.Paths, prepared.Holder, prepared.Root, prepared.Branch, prepared.BaseSHA
	repo, ok := a.RepoForBranch(repoKey, a.ActiveBranch())
	if !ok {
		return PairStartResponse{}, problem("Репозиторий не подключен")
	}

	txCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	var resp PairStartResponse
	err = pgx.BeginFunc(txCtx, a.DB, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if err := q.LockRepoAdvisory(txCtx, repoKey); err != nil {
			return err
		}
		w := Work{txCtx, tx, a}
		if err := w.checkPairStartScope(q, repo, repoKey, root, branch, baseSHA, normPaths); err != nil {
			return err
		}

		taskID, err := w.create(title, "", "", repoKey, false)
		if err != nil {
			return err
		}
		taskNumPtr, err := q.PairGetTaskNumber(txCtx, taskID)
		if err != nil {
			return err
		}
		taskNum := RunTaskNumber(taskNumPtr)
		planReqID, err := w.plan(Command{
			Task: taskID,
			Rows: []Criteria{{Text: "Pair fast-track: " + title, Paths: normPaths}},
		})
		if err != nil {
			return err
		}
		if err := w.decide(planReqID, "approve", "pair fast-track"); err != nil {
			return err
		}
		runID, err := q.PairInsertRun(txCtx, dbgen.PairInsertRunParams{
			TaskID:  taskID,
			Root:    root,
			Branch:  branch,
			BaseSha: baseSHA,
			Holder:  holder,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return problem("Рабочий каталог или ветка уже заняты активным запуском")
		}
		if err != nil {
			return err
		}
		newRev, err := q.BumpDeskRev(txCtx)
		if err != nil {
			return err
		}
		if _, err := q.BumpItemRev(txCtx, dbgen.BumpItemRevParams{
			TaskID:    taskID,
			GlobalRev: newRev,
		}); err != nil {
			return err
		}
		resp = PairStartResponse{
			Rev:          newRev,
			TaskID:       taskID,
			TaskKey:      fmt.Sprintf("VRN-%d", taskNum),
			RunID:        runID,
			Part:         "R1",
			AllowedPaths: normPaths,
			Branch:       branch,
			Root:         root,
			BaseSHA:      baseSHA,
		}
		return nil
	})
	if err != nil {
		return PairStartResponse{}, err
	}
	a.PublishEvent(StreamEvent{Rev: resp.Rev, Kind: "pair_start", Task: resp.TaskID})
	return resp, nil
}

func (w Work) checkPairStartScope(q *dbgen.Queries, repo gitcheck.Repository, repoKey, root, branch, baseSHA string, paths []string) error {
	if err := w.CheckOverlap(repoKey, "R1", paths, 0, schedule.RepoDerivedPaths(w.Context, schedule.Repo{Path: repo.Path, Branch: repo.Branch})...); err != nil {
		return err
	}
	occ, occErr := q.PairFindActiveOccupation(w.Context, dbgen.PairFindActiveOccupationParams{
		Root:   root,
		Branch: branch,
	})
	if occErr == nil {
		occNum := RunTaskNumber(occ.Number)
		if occ.Root == root {
			return problem(fmt.Sprintf("Рабочий каталог занят активным запуском VRN-%d %s (владелец: %s)", occNum, occ.Part, occ.Holder))
		}
		return problem(fmt.Sprintf("Ветка %s занята активным запуском VRN-%d %s (владелец: %s)", branch, occNum, occ.Part, occ.Holder))
	}
	if !errors.Is(occErr, pgx.ErrNoRows) {
		return occErr
	}
	return w.checkPairPendingOutside(q, repo, "", "R1", "", baseSHA, paths, false)
}

func (a *Services) PairFinish(ctx context.Context, req PairFinishRequest) (PairFinishResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if req.RunID <= 0 {
		return PairFinishResponse{}, problem("Укажите run_id активного pair-запуска")
	}
	summary := strings.TrimSpace(req.Summary)
	if summary == "" {
		summary = "Pair fast-track session"
	}
	if err := CheckNoSecrets(ctx, summary); err != nil {
		return PairFinishResponse{}, err
	}

	var (
		resp      PairFinishResponse
		repo      gitcheck.Repository
		runRoot   string
		branch    string
		pairRange gitcheck.PairCommitRange
	)

	runSnap, err := dbgen.New(a.DB).RunGetActiveParentForWave(ctx, req.RunID)
	if err != nil {
		return PairFinishResponse{}, err
	}

	err = pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if _, err := q.LockItemRevForUpdate(ctx, runSnap.TaskID); err != nil {
			return err
		}
		w := Work{ctx, tx, a}

		run, err := q.PairLockActiveRun(ctx, req.RunID)
		if err != nil {
			return err
		}
		if run.TaskID != runSnap.TaskID {
			return stale
		}
		checkout, err := w.checkPairFinishCheckout(run, req)
		if err != nil {
			return err
		}
		repo, runRoot, branch, pairRange = checkout.repo, run.Root, run.Branch, checkout.pairRange

		reqID, err := w.recordPairFinishResult(run, req, summary, checkout)
		if err != nil {
			return err
		}

		if err := w.endRun(Command{Task: run.TaskID, Run: req.RunID, Holder: run.Holder}, reqID); err != nil {
			return err
		}

		status := "accepted"
		readyToMerge := true
		if len(checkout.escalation.Reasons) > 0 {
			status = "escalated"
			readyToMerge = false
		} else {
			if err := w.decide(reqID, "approve", "pair fast-track accepted"); err != nil {
				return err
			}
			if err := w.AfterApprove(reqID); err != nil {
				return err
			}
		}

		newRev, err := q.BumpDeskRev(ctx)
		if err != nil {
			return err
		}
		if _, err := q.BumpItemRev(ctx, dbgen.BumpItemRevParams{
			TaskID:    run.TaskID,
			GlobalRev: newRev,
		}); err != nil {
			return err
		}
		resp = PairFinishResponse{
			Rev:               newRev,
			Status:            status,
			EscalationReasons: checkout.escalation.Reasons,
			PolicyProfile:     checkout.escalation.PolicyProfile,
			EscalationLevel:   checkout.escalation.Level,
			ReadyToMerge:      readyToMerge,
			RequestID:         reqID,
			TaskID:            run.TaskID,
			TaskKey:           fmt.Sprintf("VRN-%d", RunTaskNumber(run.Number)),
			RunID:             req.RunID,
		}
		return nil
	})
	if err != nil {
		return PairFinishResponse{}, err
	}

	a.PublishEvent(StreamEvent{Rev: resp.Rev, Kind: "pair_finish", Task: resp.TaskID, Request: resp.RequestID})

	if resp.Status == "accepted" && req.AutoMerge {
		a.runPairAutoMerge(ctx, repo, &resp, runRoot, branch, pairRange)
	}
	return resp, nil
}

type pairFinishCheckout struct {
	repo       gitcheck.Repository
	sha        string
	pairRange  gitcheck.PairCommitRange
	testGuard  gitcheck.TestWeakeningReport
	escalation PairEscalationResult
}

func (w Work) checkPairFinishCheckout(run dbgen.PairLockActiveRunRow, req PairFinishRequest) (pairFinishCheckout, error) {
	allowedPaths, err := DecodeRunPaths(run.AllowedPaths)
	if err != nil {
		return pairFinishCheckout{}, err
	}
	if run.SessionMode != "pair" {
		return pairFinishCheckout{}, problem("Запуск не относится к режиму pair")
	}
	if err := w.CheckRunTaint(req.RunID, run.TaskID, security.ActionSubmit); err != nil {
		return pairFinishCheckout{}, err
	}
	repo, ok := w.Services.RepoForBranch(run.Repo, run.TargetBranch)
	if !ok || run.Repo != w.Services.Project {
		return pairFinishCheckout{}, problem("Репозиторий рабочего проекта не подключен")
	}

	checked, err := runtime.CheckPairRangeCheckout(w.Context, repo, run.Root, run.Branch, run.BaseSha, req.SHA, run.Part, allowedPaths)
	if err != nil {
		return pairFinishCheckout{}, problem(err.Error())
	}
	if err := w.checkPairRangeProvenanceAndBlocked(repo, run, checked.Range, allowedPaths); err != nil {
		return pairFinishCheckout{}, err
	}
	diffStats, statsErr := repo.DiffStats(w.Context, run.BaseSha, checked.Range.TipSHA)
	if statsErr == nil {
		diffStats = MergePairDiffStatsPaths(diffStats, checked.Range.TouchedPaths)
	}
	policy := reviewpolicy.LoadRepoPolicy(repo.Path)
	return pairFinishCheckout{
		repo:       repo,
		sha:        checked.Range.TipSHA,
		pairRange:  checked.Range,
		testGuard:  checked.TestGuard,
		escalation: EvaluatePairEscalation(run.Part, checked.TestGuard, diffStats, statsErr, req, policy),
	}, nil
}

func (w Work) recordPairFinishResult(run dbgen.PairLockActiveRunRow, req PairFinishRequest, summary string, checkout pairFinishCheckout) (int64, error) {
	q := dbgen.New(w.Tx)
	sha := checkout.sha
	commitTree := checkout.pairRange.TreeSHA
	if commitTree == "" {
		var err error
		commitTree, err = checkout.repo.CommitTreeSHA(w.Context, sha)
		if err != nil {
			return 0, problem(err.Error())
		}
	}
	exitCode := int32(0)
	if !req.ChecksPassed {
		exitCode = 1
	}
	checkEvidence := fmt.Sprintf("pair-finish:%s", sha[:min(12, len(sha))])
	if err := q.PairInsertCheckOutcome(w.Context, dbgen.PairInsertCheckOutcomeParams{
		RunID:       req.RunID,
		TaskID:      run.TaskID,
		PlanRev:     run.PlanRev,
		Part:        run.Part,
		CodeSha:     sha,
		TreeSha:     commitTree,
		Passed:      req.ChecksPassed,
		ExitCode:    exitCode,
		EvidenceRef: checkEvidence,
	}); err != nil {
		return 0, err
	}

	reqID, err := w.presentResult(Command{
		Task: run.TaskID,
		Part: run.Part,
		Run:  req.RunID,
		SHA:  sha,
		Body: summary,
	})
	if err != nil {
		return 0, err
	}
	if err := w.recordPairResultRange(reqID, run.Repo, checkout.pairRange); err != nil {
		return 0, err
	}
	if err := w.recordPairTestGuard(run.TaskID, int(run.PlanRev), run.Part, req.RunID, reqID, sha, checkout.testGuard); err != nil {
		return 0, err
	}
	checkAttemptID, err := q.HookInsertCheckAttempt(w.Context, dbgen.HookInsertCheckAttemptParams{
		RequestID: reqID,
		CheckKey:  "pair_checks",
	})
	if err != nil {
		return 0, err
	}
	if err := q.HookInsertCheckOutcome(w.Context, dbgen.HookInsertCheckOutcomeParams{
		AttemptID:   checkAttemptID,
		Passed:      req.ChecksPassed,
		EvidenceRef: checkEvidence,
	}); err != nil {
		return 0, err
	}
	return reqID, nil
}

func (w Work) recordPairTestGuard(taskID string, planRev int, part string, runID, requestID int64, sha string, report gitcheck.TestWeakeningReport) error {
	findingsJSON, err := json.Marshal(report.Findings)
	if err != nil {
		return err
	}
	evidenceRef := fmt.Sprintf("test-guard:%s", report.Digest)
	q := dbgen.New(w.Tx)
	if err := q.PairInsertTestGuardOutcome(w.Context, dbgen.PairInsertTestGuardOutcomeParams{
		TaskID:         taskID,
		PlanRev:        int32(planRev),
		Part:           part,
		RunID:          runID,
		RequestID:      requestID,
		CodeSha:        sha,
		FindingsDigest: report.Digest,
		Passed:         report.Passed,
		Findings:       json.RawMessage(findingsJSON),
		EvidenceRef:    evidenceRef,
	}); err != nil {
		return err
	}
	attemptID, err := q.HookInsertCheckAttempt(w.Context, dbgen.HookInsertCheckAttemptParams{
		RequestID: requestID,
		CheckKey:  testWeakeningCheckKey,
	})
	if err != nil {
		return err
	}
	return q.HookInsertCheckOutcome(w.Context, dbgen.HookInsertCheckOutcomeParams{
		AttemptID:   attemptID,
		Passed:      report.Passed,
		EvidenceRef: evidenceRef,
	})
}

func (a *Services) PairAbort(ctx context.Context, req PairAbortRequest) (PairAbortResponse, error) {
	if req.RunID <= 0 {
		return PairAbortResponse{}, problem("Укажите run_id активного pair-запуска")
	}
	txCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	runSnap, err := dbgen.New(a.DB).RunGetActiveParentForWave(txCtx, req.RunID)
	if err != nil {
		return PairAbortResponse{}, err
	}

	var resp PairAbortResponse
	err = pgx.BeginFunc(txCtx, a.DB, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if _, err := q.LockItemRevForUpdate(txCtx, runSnap.TaskID); err != nil {
			return err
		}
		w := Work{txCtx, tx, a}
		run, err := q.PairLockActiveRunForAbort(txCtx, req.RunID)
		if err != nil {
			return err
		}
		if run.TaskID != runSnap.TaskID {
			return stale
		}
		if run.SessionMode != "pair" {
			return problem("Запуск не относится к режиму pair")
		}
		if err := w.endRun(Command{Task: run.TaskID, Run: req.RunID, Holder: run.Holder}, 0); err != nil {
			return err
		}
		newRev, err := q.BumpDeskRev(txCtx)
		if err != nil {
			return err
		}
		if _, err := q.BumpItemRev(txCtx, dbgen.BumpItemRevParams{
			TaskID:    run.TaskID,
			GlobalRev: newRev,
		}); err != nil {
			return err
		}
		resp = PairAbortResponse{
			Rev:     newRev,
			RunID:   req.RunID,
			TaskID:  run.TaskID,
			TaskKey: fmt.Sprintf("VRN-%d", RunTaskNumber(run.Number)),
			Status:  "aborted",
		}
		return nil
	})
	if err != nil {
		return PairAbortResponse{}, err
	}
	a.PublishEvent(StreamEvent{Rev: resp.Rev, Kind: "pair_abort", Task: resp.TaskID})
	return resp, nil
}

type PairPromoteToPlanRequest struct {
	RunID    int64            `json:"run_id"`
	Rows     []Criteria       `json:"rows"`
	Spec     string           `json:"spec,omitempty"`
	OpenSpec *openspec.Bundle `json:"openspec,omitempty"`
	Approve  bool             `json:"approve,omitempty"`
	Reason   string           `json:"reason,omitempty"`
}

type PairPromoteToPlanResponse struct {
	Rev           int64                           `json:"rev"`
	RunID         int64                           `json:"run_id"`
	TaskID        string                          `json:"task_id"`
	TaskKey       string                          `json:"task_key"`
	PlanRev       int                             `json:"plan_rev"`
	PlanRequestID int64                           `json:"plan_request_id"`
	Approved      bool                            `json:"approved"`
	Parts         []string                        `json:"parts"`
	Warnings      []openspec.PlanPreflightWarning `json:"warnings,omitempty"`
}

func clonePromoteRows(rows []Criteria) []Criteria {
	out := make([]Criteria, len(rows))
	for i, row := range rows {
		row.Paths = slices.Clone(row.Paths)
		row.Depends = slices.Clone(row.Depends)
		row.RequiredChecks = slices.Clone(row.RequiredChecks)
		row.Inputs = slices.Clone(row.Inputs)
		out[i] = row
	}
	return out
}

// PairPromoteToPlan crystallizes an active pair session into a multi-part plan
// on the same task without losing plan rev 1 or pair run history.
func (a *Services) PairPromoteToPlan(ctx context.Context, req PairPromoteToPlanRequest) (PairPromoteToPlanResponse, error) {
	if req.RunID <= 0 {
		return PairPromoteToPlanResponse{}, problem("Укажите run_id активного pair-запуска")
	}
	if len(req.Rows) < 1 || len(req.Rows) > 24 {
		return PairPromoteToPlanResponse{}, problem("Нужно от 1 до 24 критериев")
	}
	secretFields := make([]string, 0, len(req.Rows)+2)
	secretFields = append(secretFields, req.Spec, req.Reason)
	for _, row := range req.Rows {
		secretFields = append(secretFields, row.Text)
	}
	if err := CheckNoSecrets(ctx, secretFields...); err != nil {
		return PairPromoteToPlanResponse{}, err
	}

	txCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	runSnap, err := dbgen.New(a.DB).RunGetActiveParentForWave(txCtx, req.RunID)
	if err != nil {
		return PairPromoteToPlanResponse{}, err
	}

	var resp PairPromoteToPlanResponse
	err = pgx.BeginFunc(txCtx, a.DB, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if _, err := q.LockItemRevForUpdate(txCtx, runSnap.TaskID); err != nil {
			return err
		}
		w := Work{txCtx, tx, a}
		run, err := q.PairLockActiveRun(txCtx, req.RunID)
		if err != nil {
			return err
		}
		if run.TaskID != runSnap.TaskID {
			return stale
		}
		if run.SessionMode != "pair" {
			return problem("Запуск не относится к режиму pair")
		}
		if err := w.CheckRunTaint(req.RunID, run.TaskID, "plan"); err != nil {
			return err
		}
		nextCtx, err := q.PlanGetNextRevContext(txCtx, run.TaskID)
		if err != nil {
			return err
		}
		rows := clonePromoteRows(req.Rows)
		planReqID, warnings, err := w.planWithWarnings(Command{
			Task: run.TaskID, Run: req.RunID, Rows: rows,
			Spec: strings.TrimSpace(req.Spec), OpenSpec: req.OpenSpec,
		})
		if err != nil {
			return err
		}
		if err := q.SubmitCancelPendingHandoffs(txCtx, run.TaskID); err != nil {
			return err
		}
		if err := q.SubmitSupersedeActiveRuns(txCtx, run.TaskID); err != nil {
			return err
		}
		if req.Approve {
			reason := strings.TrimSpace(req.Reason)
			if reason == "" {
				reason = "pair promoted to plan"
			}
			if err := w.decide(planReqID, "approve", reason); err != nil {
				return err
			}
			if err := w.AfterApprove(planReqID); err != nil {
				return err
			}
		}
		newRev, err := q.BumpDeskRev(txCtx)
		if err != nil {
			return err
		}
		if _, err := q.BumpItemRev(txCtx, dbgen.BumpItemRevParams{TaskID: run.TaskID, GlobalRev: newRev}); err != nil {
			return err
		}
		parts := make([]string, len(rows))
		for i := range rows {
			parts[i] = "R" + strconv.Itoa(i+1)
		}
		resp = PairPromoteToPlanResponse{
			Rev: newRev, RunID: req.RunID, TaskID: run.TaskID,
			TaskKey: fmt.Sprintf("VRN-%d", RunTaskNumber(run.Number)),
			PlanRev: int(nextCtx.NextRev), PlanRequestID: planReqID,
			Approved: req.Approve, Parts: parts, Warnings: warnings,
		}
		return nil
	})
	if err != nil {
		return PairPromoteToPlanResponse{}, err
	}
	a.PublishEvent(StreamEvent{Rev: resp.Rev, Kind: "pair_promote", Task: resp.TaskID, Request: resp.PlanRequestID})
	return resp, nil
}

type PairStartRequest = runtime.PairStartRequest
type PairStartResponse = runtime.PairStartResponse
type PairFinishRequest = runtime.PairFinishRequest
type PairFinishResponse = runtime.PairFinishResponse
type PairAbortRequest = runtime.PairAbortRequest
type PairAbortResponse = runtime.PairAbortResponse
