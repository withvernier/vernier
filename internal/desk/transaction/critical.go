package transaction

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/reviewpolicy"
)

const MissingConfirmation = deskkit.MissingConfirmation

// A critical request never occupies the plan or result review slot.
func (w Work) requestCritical(c Command, out *Result) (string, error) {
	change := strings.TrimSpace(c.Change)
	if c.Task == "" || c.Plan <= 0 || c.Part == "" || c.ID != 0 || change == "" || c.Body == "" ||
		len([]rune(change)) > 4000 || len([]rune(c.Body)) > 4000 {
		return "", problem("Укажите часть, изменение и последствия до 4000 символов каждое")
	}
	if err := ensureTaskOpenForWork(w.Context, w.Tx, c.Task); err != nil {
		return "", err
	}
	q := dbgen.New(w.Tx)
	base, err := q.CriticalGetRequestBaseline(w.Context, dbgen.CriticalGetRequestBaselineParams{
		TaskID:  c.Task,
		PlanRev: int32(c.Plan),
		Part:    c.Part,
	})
	if err != nil {
		return "", err
	}
	criterion, title, ref := base.Meaning, base.Title, base.ArtifactRef
	subject := "Изменение " + c.Part + " · " + title
	if len([]rune(subject)) > 160 {
		subject = string([]rune(subject)[:157]) + "..."
	}
	task, id, err := w.ReceiveID(Command{Task: c.Task, Title: subject, Sender: "Vernier", Body: c.Body}, "local", "")
	if err != nil {
		return "", err
	}
	page, err := json.Marshal([]any{id, task, c.Plan, ref, c.Part, criterion, change, c.Body})
	if err != nil {
		return "", err
	}
	out.Letter = id
	return task, q.CriticalInsertRequest(w.Context, dbgen.CriticalInsertRequestParams{
		LetterID:   id,
		TaskID:     task,
		PlanRev:    int32(c.Plan),
		Part:       c.Part,
		Baseline:   criterion,
		ChangeText: change,
		PageSha256: fmt.Sprintf("%x", sha256.Sum256(page)),
	})
}

type criticalLetterDetail struct {
	Task     string `json:"task"`
	Private  bool   `json:"private"`
	Imported bool   `json:"imported"`
	Obsolete bool   `json:"obsolete"`
	Critical *struct {
		Part       string `json:"part"`
		Plan       int    `json:"plan"`
		Allowed    bool   `json:"allowed"`
		Verdict    string `json:"verdict"`
		PageSHA256 string `json:"page_sha256"`
	} `json:"critical"`
	Provenance *struct {
		Integrity string `json:"integrity"`
	} `json:"provenance"`
}

func (w Work) loadPendingCriticalDetail(letterID int64) (criticalLetterDetail, bool) {
	row, err := dbgen.New(w.Tx).MailGetLetterDetailJSON(w.Context, letterID)
	if err != nil {
		return criticalLetterDetail{}, false
	}
	var detail criticalLetterDetail
	if json.Unmarshal(row.Letter, &detail) != nil || detail.Private || detail.Obsolete ||
		detail.Critical == nil || !detail.Critical.Allowed || detail.Critical.Verdict != "" {
		return criticalLetterDetail{}, false
	}
	return detail, true
}

func (w Work) maybeAutoApproveCritical(taskID string, c Command, out *Result) {
	if out == nil || out.Letter <= 0 || w.Services == nil {
		return
	}
	detail, valid := w.loadPendingCriticalDetail(out.Letter)
	if !valid {
		return
	}
	q := dbgen.New(w.Tx)
	rev, err := q.GetDeskRev(w.Context)
	if err != nil {
		return
	}
	var decision coord.AutonomyDecision
	var mode string
	var risk reviewpolicy.RiskTier
	evaluated := false
	principal := w.actionPrincipal()
	principal.Principal = deskkit.Principal{Role: deskkit.RoleAgent, ActorID: AutonomyActorSystem}
	principal.AuthorizeDelegation = func(ctx context.Context, tx pgx.Tx, req ActionRequest) (bool, error) {
		var id int
		if err := tx.QueryRow(ctx, "SELECT id FROM coordinator_settings WHERE id = 1 FOR SHARE").Scan(&id); err != nil {
			return false, err
		}
		cfg, chiefEnabled, ok := LoadAutonomySettingsWithChief(ctx, dbgen.New(tx))
		stage, maxRisk, _, _, _, axesOK := coord.EffectiveAutonomyAxes(cfg, time.Now().UTC())
		if !ok || !axesOK || chiefEnabled ||
			coord.AutoStageRank(stage) < coord.AutoStageRank(coord.AutoStageReview) ||
			coord.AutoRiskRank(maxRisk) < coord.AutoRiskRank(coord.AutoRiskAll) {
			return false, nil
		}
		mode = cfg.AutonomyMode
		decision, risk, err = (Work{ctx, tx, w.Services}).evaluateCriticalAutopilot(req, c.Run, cfg, detail)
		evaluated = err == nil
		return decision.Allowed, err
	}
	req := ActionRequest{
		Kind: ActionCriticalReview, Rev: rev, RequestID: out.Letter, TaskID: taskID,
		Plan: int32(detail.Critical.Plan), Part: detail.Critical.Part, Verdict: "approve",
		PageSHA256: detail.Critical.PageSHA256,
	}
	// A failed automatic answer leaves the request pending. Roll back both
	// writes to a savepoint before committing the request.
	err = pgx.BeginFunc(w.Context, w.Tx, func(tx pgx.Tx) error {
		bound, err := AuthorizeAndLockAction(w.Context, tx, req, principal)
		if err != nil {
			return err
		}
		return (Work{w.Context, tx, w.Services}).recordCriticalDecision(bound, decision.Reason)
	})
	if evaluated && (err == nil || (!decision.Allowed && errors.Is(err, ErrActionForbidden))) {
		RecordAutonomyDecisionLog(w.Context, q, taskID, "", req.Part, int(req.Plan), 0, "A3", "", "", "", mode, risk, decision)
	}
}

func (w Work) evaluateCriticalAutopilot(req ActionRequest, runID int64, cfg coord.AutonomySettings, detail criticalLetterDetail) (coord.AutonomyDecision, reviewpolicy.RiskTier, error) {
	q := dbgen.New(w.Tx)
	var allPaths []string
	rows, err := q.AutonomyListTaskPlanPaths(w.Context, req.TaskID)
	if err != nil {
		return coord.AutonomyDecision{}, "", err
	}
	for _, raw := range rows {
		allPaths = append(allPaths, reviewpolicy.JSONPathsToStrings(raw)...)
	}
	risk := reviewpolicy.RiskHigh
	if len(allPaths) > 0 {
		risk = reviewpolicy.AssessRiskWithPolicy(allPaths, 0, w.Services.LoadActivePolicy()).Tier
	}
	tainted, err := q.AutonomyHasTaskTaint(w.Context, dbgen.AutonomyHasTaskTaintParams{TaskID: req.TaskID, RunID: runID})
	if err != nil {
		return coord.AutonomyDecision{}, "", err
	}
	untrusted := detail.Imported || (detail.Provenance != nil && !strings.EqualFold(detail.Provenance.Integrity, "trusted"))
	dec, _ := evaluateAutonomyGateWithLiveHedwig(w.Context, q, cfg, coord.AutonomyGateInput{
		Stage: "A3", ItemKind: "critical", TaskID: req.TaskID, PartKey: req.Part,
		PlanVersion: int(req.Plan), LetterID: req.RequestID, Risk: risk, Paths: allPaths,
		Tainted: tainted, SourceUntrusted: untrusted,
	}, allPaths)
	return dec, risk, nil
}

func (w Work) decideCritical(c Command) (string, error) {
	shortAnswer := c.ID > 0 && c.Answer == "approve" && c.Task == "" && c.Part == "" && c.Plan == 0 &&
		c.Verdict == "" && !c.ConfirmL3 && c.PageSHA256 == "" && !c.Publish && len(c.Decisions) == 0
	if !shortAnswer {
		if c.Task == "" || c.Part == "" || c.Plan <= 0 || c.ID <= 0 ||
			(c.Verdict != "approve" && c.Verdict != "return") || c.Publish || len(c.Decisions) > 0 {
			return "", problem("Выберите решение для одной части")
		}
		if !c.ConfirmL3 {
			return "", MissingConfirmation
		}
		if c.Verdict == "return" && c.Body == "" {
			return "", problem("Укажите, что доработать")
		}
	}
	if shortAnswer {
		detail, ok := w.loadPendingCriticalDetail(c.ID)
		if !ok {
			return "", w.criticalDecisionError(c.ID, ErrActionStale)
		}
		c.Task, c.Part, c.Plan, c.PageSHA256 = detail.Task, detail.Critical.Part, detail.Critical.Plan, detail.Critical.PageSHA256
		c.Verdict = "approve"
		if c.Body == "" {
			c.Body = strings.TrimSpace(c.Reason)
		}
	}
	principal := w.actionPrincipal()
	// The Chief gate still owns its existing A3 authorization until its
	// execution path supplies a transactional delegation check.
	if principal.ActorID == AutonomyActorCoordinator {
		if err := w.ensureCriticalTaskOpen(c.ID); err != nil {
			return "", err
		}
		return c.Task, w.insertCriticalDecision(c, principal.ActorID)
	}
	if int(int32(c.Plan)) != c.Plan {
		return "", ErrActionStale
	}
	bound, err := AuthorizeAndLockAction(w.Context, w.Tx, ActionRequest{
		Kind: ActionCriticalReview, Rev: c.Rev, RequestID: c.ID, TaskID: c.Task,
		Plan: int32(c.Plan), Part: c.Part, Verdict: c.Verdict, PageSHA256: c.PageSHA256,
	}, principal)
	if err != nil {
		return "", w.criticalDecisionError(c.ID, err)
	}
	return bound.TaskID, w.recordCriticalDecision(bound, c.Body)
}

func (w Work) criticalDecisionError(id int64, err error) error {
	if errors.Is(err, ErrActionStale) {
		// A scope mismatch can fail before the gate locks the task. Preserve
		// the command's closed-task response even in that case.
		var status string
		if w.Tx.QueryRow(w.Context, `
			SELECT COALESCE(t.closed_status, '') FROM critical_request c
			JOIN task t ON t.id = c.task_id WHERE c.letter_id = $1
		`, id).Scan(&status) == nil && status != "" {
			return deskkit.BadRequest("Задача закрыта ("+status+")", ErrTaskClosed)
		}
	}
	return decisionActionError(err)
}

func (w Work) recordCriticalDecision(bound ExecutionContext, reason string) error {
	letterID, err := dbgen.New(w.Tx).CriticalInsertDecisionFromGate(w.Context, dbgen.CriticalInsertDecisionFromGateParams{
		ActorID: bound.ActorID, Verdict: bound.Verdict, Reason: reason, LetterID: bound.RequestID,
		TaskID: bound.TaskID, PlanRev: bound.Plan, Part: bound.Part, PageSha256: bound.PageSHA256,
	})
	if err != nil {
		return err
	}
	_, err = w.Tx.Exec(w.Context,
		"INSERT INTO critical_decision_origin (letter_id, origin) VALUES ($1, $2)",
		letterID, bound.DecisionOrigin,
	)
	return err
}

// Recheck on submit even for runs opened before the change was raised.
func (w Work) CheckCritical(task, part string) error {
	if task == "" || part == "" {
		return problem("Укажите задачу и часть")
	}
	status, err := dbgen.New(w.Tx).CriticalGetGateStatus(w.Context, dbgen.CriticalGetGateStatusParams{
		TaskID: task,
		Part:   part,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if status != "approved" {
		return problem("Сначала согласуйте критическое изменение для " + part)
	}
	return nil
}
