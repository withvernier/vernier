package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
	"vernier/internal/security"
)

func (a *App) pairStart(ctx context.Context, req pairStartRequest) (pairStartResponse, error) {
	prepared, err := runtime.PreparePairStart(ctx, runtime.PairStartInput{Project: a.project, Repo: req.Repo, Title: req.Title, Paths: req.Paths, Holder: req.Holder, Root: req.Root, Branch: req.Branch, BaseSHA: req.BaseSHA}, a.activeBranch(), a.repoForBranch, checkNoSecrets, parseHolder)
	if err != nil {
		return pairStartResponse{}, err
	}
	repoKey, title, normPaths, holder, root, branch, baseSHA := prepared.RepoKey, prepared.Title, prepared.Paths, prepared.Holder, prepared.Root, prepared.Branch, prepared.BaseSHA

	txCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	var resp pairStartResponse
	err = pgx.BeginFunc(txCtx, a.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if err := q.LockRepoAdvisory(txCtx, repoKey); err != nil {
			return err
		}
		w := work{txCtx, tx, a}
		if err := w.checkPairStartScope(q, repoKey, root, branch, normPaths); err != nil {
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
		taskNum := runTaskNumber(taskNumPtr)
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
		resp = pairStartResponse{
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
		return pairStartResponse{}, err
	}
	a.publishEvent(StreamEvent{Rev: resp.Rev, Kind: "pair_start", Task: resp.TaskID})
	return resp, nil
}

func (w work) checkPairStartScope(q *dbgen.Queries, repoKey, root, branch string, paths []string) error {
	if err := w.checkOverlap(repoKey, "R1", paths, 0); err != nil {
		return err
	}
	occ, occErr := q.PairFindActiveOccupation(w.Context, dbgen.PairFindActiveOccupationParams{
		Root:   root,
		Branch: branch,
	})
	if occErr == nil {
		occNum := runTaskNumber(occ.Number)
		if occ.Root == root {
			return problem(fmt.Sprintf("Рабочий каталог занят активным запуском VRN-%d %s (владелец: %s)", occNum, occ.Part, occ.Holder))
		}
		return problem(fmt.Sprintf("Ветка %s занята активным запуском VRN-%d %s (владелец: %s)", branch, occNum, occ.Part, occ.Holder))
	}
	if !errors.Is(occErr, pgx.ErrNoRows) {
		return occErr
	}
	return nil
}

func (a *App) pairFinish(ctx context.Context, req pairFinishRequest) (pairFinishResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if req.RunID <= 0 {
		return pairFinishResponse{}, problem("Укажите run_id активного pair-запуска")
	}
	summary := strings.TrimSpace(req.Summary)
	if summary == "" {
		summary = "Pair fast-track session"
	}
	if err := checkNoSecrets(ctx, summary); err != nil {
		return pairFinishResponse{}, err
	}

	var (
		resp     pairFinishResponse
		repo     gitcheck.Repository
		branch   string
		finalSHA string
	)

	runSnap, err := dbgen.New(a.db).RunGetActiveParentForWave(ctx, req.RunID)
	if err != nil {
		return pairFinishResponse{}, err
	}

	err = pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if _, err := q.LockItemRevForUpdate(ctx, runSnap.TaskID); err != nil {
			return err
		}
		w := work{ctx, tx, a}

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
		repo, branch, finalSHA = checkout.repo, run.Branch, checkout.sha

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
			if err := w.afterApprove(reqID); err != nil {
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
		resp = pairFinishResponse{
			Rev:               newRev,
			Status:            status,
			EscalationReasons: checkout.escalation.Reasons,
			PolicyProfile:     checkout.escalation.PolicyProfile,
			EscalationLevel:   checkout.escalation.Level,
			ReadyToMerge:      readyToMerge,
			RequestID:         reqID,
			TaskID:            run.TaskID,
			TaskKey:           fmt.Sprintf("VRN-%d", runTaskNumber(run.Number)),
			RunID:             req.RunID,
		}
		return nil
	})
	if err != nil {
		return pairFinishResponse{}, err
	}

	a.publishEvent(StreamEvent{Rev: resp.Rev, Kind: "pair_finish", Task: resp.TaskID, Request: resp.RequestID})

	if resp.Status == "accepted" && req.AutoMerge {
		merged, mergeErr := a.tryPairAutoMerge(ctx, repo, resp, branch, finalSHA)
		if merged {
			resp.Merged = true
			resp.MergeKind = "pair"
		} else if mergeErr != nil {
			resp.ReadyToMerge = false
			resp.MergeError = mergeErr.Error()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				resp.MergeError = "Время автоматического слияния истекло. Сверьте Git и выполните слияние через Почту."
			}
		}
	}
	return resp, nil
}

type pairFinishCheckout struct {
	repo       gitcheck.Repository
	sha        string
	testGuard  gitcheck.TestWeakeningReport
	escalation pairEscalationResult
}

func (w work) checkPairFinishCheckout(run dbgen.PairLockActiveRunRow, req pairFinishRequest) (pairFinishCheckout, error) {
	allowedPaths, err := decodeRunPaths(run.AllowedPaths)
	if err != nil {
		return pairFinishCheckout{}, err
	}
	if run.SessionMode != "pair" {
		return pairFinishCheckout{}, problem("Запуск не относится к режиму pair")
	}
	if err := w.checkRunTaint(req.RunID, run.TaskID, security.ActionSubmit); err != nil {
		return pairFinishCheckout{}, err
	}
	repo, ok := w.app.repoForBranch(run.Repo, run.TargetBranch)
	if !ok || run.Repo != w.app.project {
		return pairFinishCheckout{}, problem("Репозиторий рабочего проекта не подключен")
	}

	sha, tgReport, err := runtime.CheckPairCheckout(w.Context, repo, run.Root, run.Branch, run.BaseSha, req.SHA, run.Part, allowedPaths)
	if err != nil {
		return pairFinishCheckout{}, problem(err.Error())
	}
	diffStats, statsErr := repo.DiffStats(w.Context, run.BaseSha, sha)
	policy := reviewpolicy.LoadRepoPolicy(repo.Path)
	return pairFinishCheckout{
		repo:       repo,
		sha:        sha,
		testGuard:  tgReport,
		escalation: evaluatePairEscalation(run.Part, tgReport, diffStats, statsErr, req, policy),
	}, nil
}

func (w work) recordPairFinishResult(run dbgen.PairLockActiveRunRow, req pairFinishRequest, summary string, checkout pairFinishCheckout) (int64, error) {
	q := dbgen.New(w.Tx)
	sha := checkout.sha
	commitTree, err := checkout.repo.CommitTreeSHA(w.Context, sha)
	if err != nil {
		return 0, problem(err.Error())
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

func (w work) recordPairTestGuard(taskID string, planRev int, part string, runID, requestID int64, sha string, report gitcheck.TestWeakeningReport) error {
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

func (a *App) pairAbort(ctx context.Context, req pairAbortRequest) (pairAbortResponse, error) {
	if req.RunID <= 0 {
		return pairAbortResponse{}, problem("Укажите run_id активного pair-запуска")
	}
	txCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	runSnap, err := dbgen.New(a.db).RunGetActiveParentForWave(txCtx, req.RunID)
	if err != nil {
		return pairAbortResponse{}, err
	}

	var resp pairAbortResponse
	err = pgx.BeginFunc(txCtx, a.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if _, err := q.LockItemRevForUpdate(txCtx, runSnap.TaskID); err != nil {
			return err
		}
		w := work{txCtx, tx, a}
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
		resp = pairAbortResponse{
			Rev:     newRev,
			RunID:   req.RunID,
			TaskID:  run.TaskID,
			TaskKey: fmt.Sprintf("VRN-%d", runTaskNumber(run.Number)),
			Status:  "aborted",
		}
		return nil
	})
	if err != nil {
		return pairAbortResponse{}, err
	}
	a.publishEvent(StreamEvent{Rev: resp.Rev, Kind: "pair_abort", Task: resp.TaskID})
	return resp, nil
}

type pairStartRequest = runtime.PairStartRequest
type pairStartResponse = runtime.PairStartResponse
type pairFinishRequest = runtime.PairFinishRequest
type pairFinishResponse = runtime.PairFinishResponse
type pairAbortRequest = runtime.PairAbortRequest
type pairAbortResponse = runtime.PairAbortResponse

func (a *App) tryPairAutoMerge(ctx context.Context, repo gitcheck.Repository, finish pairFinishResponse, branch, sha string) (bool, error) {
	if resolved, ok := a.repoForBranch(repo.Key, repo.Branch); ok {
		repo = resolved
	}
	data, snap, err := a.mergeSnapshot(ctx, finish.Rev)
	if err != nil {
		return false, err
	}
	var matched *gitcheck.Integration
	for _, plan := range a.integrations(ctx, data) {
		if plan.Repo != repo.Key || plan.SHA != sha || plan.Source != branch || !plan.CanMerge || len(plan.Warnings) != 0 || plan.MergeBlocked != "" {
			continue
		}
		if repo.Branch != "" && plan.Target != "" && plan.Target != repo.Branch {
			continue
		}
		p := plan
		matched = &p
		break
	}
	if matched == nil {
		return false, errors.New("автоматическое fast-forward слияние недоступно; выполните слияние через Почту")
	}
	if matched.MergeMode == gitcheck.MergeModeThreeWay {
		return false, errors.New("целевая ветка разошлась (требуется 3-way merge в Почте)")
	}
	repo.Branch = firstNonEmptyTrimmed(matched.Target, repo.Branch)
	prep, err := pinMergePlan(snap, finish.Rev, *matched)
	if err != nil {
		return false, err
	}
	if !slices.Contains(prep.expectedReqs, finish.RequestID) {
		return false, stale
	}
	prep.suite, prep.ffProof, err = verifyFastForwardSuite(ctx, repo, *matched, data)
	if err != nil {
		return false, err
	}

	unlock, err := lockRepoMerge(ctx, repo.Path)
	if err != nil {
		return false, err
	}
	defer unlock()
	input := mergeRequest{
		Rev: finish.Rev, Target: matched.Target, Source: branch, SHA: sha,
		TargetHead: matched.TargetHead, SyncHead: matched.SyncHead, UpdateCheckout: matched.UpdateCheckout,
	}
	receipt, err := a.applyPendingMerge(ctx, repo, input, prep)
	if err != nil {
		return false, err
	}
	if err := dbgen.New(a.db).PairInsertMergeLog(ctx, dbgen.PairInsertMergeLogParams{
		Repo:       repo.Key,
		Branch:     repo.Branch,
		AppliedSha: firstNonEmptyTrimmed(receipt.plan.SyncHead, receipt.plan.SHA),
		SourceSha:  sha,
		TaskID:     finish.TaskID,
		RequestID:  finish.RequestID,
	}); err != nil {
		return false, err
	}
	_ = a.observeGit(ctx)
	return true, nil
}
