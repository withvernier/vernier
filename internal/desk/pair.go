package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
	"vernier/internal/security"
)

func (a *App) pairStart(ctx context.Context, req pairStartRequest) (pairStartResponse, error) {
	if a.project == "" {
		return pairStartResponse{}, problem("Режим pair доступен только для подключённого рабочего проекта")
	}
	repoKey := strings.TrimSpace(req.Repo)
	if repoKey == "" {
		repoKey = a.project
	}
	if repoKey != a.project {
		return pairStartResponse{}, problem("Репозиторий не совпадает с подключённым рабочим проектом")
	}
	repo, ok := a.repoForBranch(repoKey, a.activeBranch())
	if !ok {
		return pairStartResponse{}, problem("Репозиторий не подключен")
	}

	title, normPaths, err := validatePairStartScope(ctx, req.Title, req.Paths)
	if err != nil {
		return pairStartResponse{}, err
	}

	holderRaw := strings.TrimSpace(req.Holder)
	if holderRaw == "" {
		holderRaw = "operator"
	}
	holder, err := parseHolder(holderRaw, false)
	if err != nil {
		return pairStartResponse{}, err
	}

	root := strings.TrimSpace(req.Root)
	branch := strings.TrimSpace(req.Branch)
	sha, err := repo.WorktreeHead(ctx, root, branch)
	if err != nil {
		return pairStartResponse{}, problem(err.Error())
	}
	baseSHA := strings.TrimSpace(req.BaseSHA)
	if baseSHA != "" && baseSHA != sha {
		return pairStartResponse{}, problem("base_sha не совпадает с HEAD рабочего дерева")
	}
	baseSHA = sha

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

func validatePairStartScope(ctx context.Context, rawTitle string, paths []string) (string, []string, error) {
	title := strings.TrimSpace(rawTitle)
	if title == "" || len([]rune(title)) > 160 {
		return "", nil, problem("Укажите название задачи до 160 символов")
	}
	if err := checkNoSecrets(ctx, title); err != nil {
		return "", nil, err
	}
	if len(paths) == 0 {
		return "", nil, problem("Укажите хотя бы один разрешённый путь (paths)")
	}
	normPaths, err := gitcheck.NormalizeScope(paths)
	if err != nil {
		return "", nil, problem(err.Error())
	}
	return title, normPaths, nil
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

	head, err := repo.WorktreeHead(w.Context, run.Root, run.Branch)
	if err != nil {
		return pairFinishCheckout{}, problem(err.Error())
	}
	sha := strings.TrimSpace(req.SHA)
	if sha == "" {
		sha = head
	} else if sha != head {
		return pairFinishCheckout{}, problem("Указанный SHA не совпадает с HEAD рабочего дерева")
	}
	if !repo.Contains(w.Context, run.BaseSha, sha) {
		return pairFinishCheckout{}, problem("HEAD не содержит исходный коммит pair-запуска")
	}
	if err := repo.CheckDiff(w.Context, run.BaseSha, sha, allowedPaths); err != nil {
		return pairFinishCheckout{}, problem(run.Part + ": " + err.Error())
	}
	tgReport, err := repo.CheckTestWeakening(w.Context, run.BaseSha, sha)
	if err != nil {
		return pairFinishCheckout{}, problem("Проверка ослабления тестов не выполнена: " + err.Error())
	}
	diffStats, statsErr := repo.DiffStats(w.Context, run.BaseSha, sha)
	policy := LoadRepoPolicy(repo.Path)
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

type pairStartInput struct{ Body pairStartRequest }
type pairStartOutput struct{ Body pairStartResponse }
type pairFinishInput struct{ Body pairFinishRequest }
type pairFinishOutput struct{ Body pairFinishResponse }
type pairAbortInput struct{ Body pairAbortRequest }
type pairAbortOutput struct{ Body pairAbortResponse }

func (a *App) registerPairAPI(api huma.API) {
	errs := []int{http.StatusBadRequest, http.StatusForbidden, http.StatusConflict, http.StatusInternalServerError}
	huma.Register(api, huma.Operation{
		OperationID: "post-pair-start", Method: http.MethodPost, Path: "/api/pair/start",
		Summary: "Start an operator-only pair fast-track session", MaxBodyBytes: maxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *pairStartInput) (*pairStartOutput, error) {
		if !principalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Режим pair доступен только оператору.")
		}
		resp, err := a.pairStart(ctx, in.Body)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &pairStartOutput{Body: resp}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "post-pair-finish", Method: http.MethodPost, Path: "/api/pair/finish",
		Summary: "Finish an operator-only pair fast-track session", MaxBodyBytes: maxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *pairFinishInput) (*pairFinishOutput, error) {
		if !principalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Режим pair доступен только оператору.")
		}
		resp, err := a.pairFinish(ctx, in.Body)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &pairFinishOutput{Body: resp}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "post-pair-abort", Method: http.MethodPost, Path: "/api/pair/abort",
		Summary: "Abort an active operator-only pair session", MaxBodyBytes: maxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *pairAbortInput) (*pairAbortOutput, error) {
		if !principalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Режим pair доступен только оператору.")
		}
		resp, err := a.pairAbort(ctx, in.Body)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &pairAbortOutput{Body: resp}, nil
	})
}
