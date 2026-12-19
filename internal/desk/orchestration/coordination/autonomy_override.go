package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

type CoordinatorAutonomyOverrideRequest struct {
	ID     int64  `json:"id,omitempty"`
	CardID int64  `json:"card_id,omitempty"`
	Answer string `json:"answer,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type coordinatorAutonomyOverrideInput struct {
	Body CoordinatorAutonomyOverrideRequest
}

func registerCoordinatorAutonomyOverrideRoute(api huma.API, eng *Autonomy, errs []int) {
	huma.Register(api, huma.Operation{
		OperationID:      "post-coordinator-autonomy-override",
		Method:           http.MethodPost,
		Path:             "/api/coordinator/autonomy/override",
		Summary:          "Override a delegated A1/A2/A4 decision and update calibration metrics (operator-only)",
		MaxBodyBytes:     deskkit.MaxAPIBodyBytes,
		SkipValidateBody: true,
		Errors:           errs,
	}, func(ctx context.Context, in *coordinatorAutonomyOverrideInput) (*coordinatorAutonomyEntryOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		res, err := eng.overrideDecision(ctx, in.Body)
		return &coordinatorAutonomyEntryOutput{Body: res}, mapAutonomyErr(err)
	})
}

func (e *Autonomy) overrideDecision(ctx context.Context, req CoordinatorAutonomyOverrideRequest) (AutonomyAuditEntry, error) {
	if req.ID <= 0 && req.CardID <= 0 {
		return AutonomyAuditEntry{}, deskkit.Problem("Укажите id записи автономии или card_id")
	}
	q := dbgen.New(e.app.DB)
	entry, err := loadAuditEntryForOverride(ctx, q, req.ID, req.CardID)
	if err != nil {
		return AutonomyAuditEntry{}, err
	}
	if entry.Stage == "config" || entry.OverriddenAt != nil || entry.Status == "overridden" {
		return AutonomyAuditEntry{}, errAutonomyConflict
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "Переопределено оператором"
	}
	if err := transaction.CheckNoSecrets(ctx, reason, req.Answer); err != nil {
		return AutonomyAuditEntry{}, err
	}

	var overriddenTaskID string
	var overriddenLetterID int64
	if strings.EqualFold(entry.Stage, "A1") && strings.TrimSpace(req.Answer) != "" {
		letterID := resolveAuditLetterID(ctx, q, entry)
		if letterID <= 0 {
			return AutonomyAuditEntry{}, deskkit.Problem("Не удалось определить letter_id вопроса для переопределения ответа A1")
		}
		taskID, aErr := e.applyOperatorQuestionOverride(ctx, letterID, strings.TrimSpace(req.Answer))
		if aErr != nil {
			return AutonomyAuditEntry{}, aErr
		}
		overriddenTaskID, overriddenLetterID = taskID, letterID
	}

	updated, err := q.AutonomyMarkOverridden(ctx, dbgen.AutonomyMarkOverriddenParams{
		ID:             entry.ID,
		OverrideReason: reason,
		OverrideActor:  "operator",
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return AutonomyAuditEntry{}, errAutonomyConflict
	}
	if err != nil {
		return AutonomyAuditEntry{}, err
	}

	cardID := entry.CardID
	if cardID <= 0 {
		cardID = req.CardID
	}
	if cardID > 0 {
		if card, cErr := q.CoordinatorCardMarkOverridden(ctx, dbgen.CoordinatorCardMarkOverriddenParams{
			ID:           cardID,
			DecidedBy:    "operator",
			DecisionNote: reason,
		}); cErr == nil {
			rev, _ := q.GetDeskRev(ctx)
			e.app.PublishEvent(StreamEvent{
				Rev:     rev,
				Kind:    "coordinator_card",
				Task:    card.TaskKey,
				Request: card.ID,
				Private: card.Confidentiality == coordinator.IntakeConfidentialityPrivate,
			})
		}
	}
	if overriddenLetterID > 0 {
		rev, _ := q.GetDeskRev(ctx)
		e.app.PublishEvent(StreamEvent{Rev: rev, Kind: "answer", Task: overriddenTaskID, Letter: overriddenLetterID})
	}
	taskRef := overriddenTaskID
	if taskRef == "" && updated.TaskID != nil {
		taskRef = *updated.TaskID
	}
	e.publishEvent(ctx, q, taskRef, updated.ID)
	return updated, nil
}

func loadAuditEntryForOverride(ctx context.Context, q *dbgen.Queries, id, cardID int64) (AutonomyAuditEntry, error) {
	var (
		row AutonomyAuditEntry
		err error
	)
	if id > 0 {
		row, err = q.AutonomyGetAuditByID(ctx, id)
	} else {
		row, err = q.AutonomyGetAuditByCardID(ctx, cardID)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return AutonomyAuditEntry{}, errAutonomyNotFound
	}
	return row, err
}

func resolveAuditLetterID(ctx context.Context, q *dbgen.Queries, entry AutonomyAuditEntry) int64 {
	var snap struct {
		LetterID int64 `json:"letter_id"`
	}
	if len(entry.GateSnapshot) > 0 && json.Unmarshal(entry.GateSnapshot, &snap) == nil && snap.LetterID > 0 {
		return snap.LetterID
	}
	if entry.CardID > 0 {
		if card, err := q.CoordinatorCardGetByID(ctx, entry.CardID); err == nil {
			var p coordinator.GateDecisionPayload
			if json.Unmarshal(card.ProposedAction, &p) == nil && p.LetterID > 0 {
				return p.LetterID
			}
		}
	}
	return 0
}

func (e *Autonomy) applyOperatorQuestionOverride(ctx context.Context, letterID int64, answer string) (string, error) {
	tx, err := e.app.DB.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	q := dbgen.New(tx)
	qCtx, err := q.AutonomyGetQuestionContext(ctx, letterID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errAutonomyNotFound
	}
	if err != nil {
		return "", err
	}
	if !slices.Contains(qCtx.Options, answer) {
		return "", deskkit.Problem("Вариант ответа должен точно совпадать с одним из вариантов вопроса")
	}
	taskID, err := q.QuestionOverrideAnswer(ctx, dbgen.QuestionOverrideAnswerParams{
		Answer:     answer,
		AnsweredBy: "operator",
		LetterID:   letterID,
	})
	if err != nil {
		return "", err
	}
	if _, err := q.BumpDeskRev(ctx); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return taskID, nil
}

func RevertAutoMergeGit(ctx context.Context, repo gitcheck.Repository, head, preMergeSHA, mergedSHA string) (string, error) {
	checkout, err := repo.CheckoutTarget(ctx)
	if err != nil {
		return "", err
	}
	runGit := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo.Path}, args...)...)
		cmd.Env = merge.ScratchGitEnv("", "", "")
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
	cfg, _, ok := transaction.LoadAutonomySettingsWithChief(ctx, q)
	return cfg, ok
}

func patchCoordinatorOpenAPI(api huma.API) {
	if oa := api.OpenAPI(); oa != nil && oa.Components != nil && oa.Components.Schemas != nil {
		if s := oa.Components.Schemas.Map()["CoordinatorActionCardView"]; s != nil {
			s.Required = slices.DeleteFunc(s.Required, func(f string) bool { return f == "executable" })
		}
	}
}
