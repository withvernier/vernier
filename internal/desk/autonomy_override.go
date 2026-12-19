package desk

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
	"vernier/internal/desk/merge"
	"vernier/internal/desk/reviewpolicy"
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

func registerCoordinatorAutonomyOverrideRoute(api huma.API, eng *deskAutonomy, errs []int) {
	huma.Register(api, huma.Operation{
		OperationID:      "post-coordinator-autonomy-override",
		Method:           http.MethodPost,
		Path:             "/api/coordinator/autonomy/override",
		Summary:          "Override a delegated A1/A2/A4 decision and update calibration metrics (operator-only)",
		MaxBodyBytes:     maxAPIBodyBytes,
		SkipValidateBody: true,
		Errors:           errs,
	}, func(ctx context.Context, in *coordinatorAutonomyOverrideInput) (*coordinatorAutonomyEntryOutput, error) {
		if !principalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		res, err := eng.overrideDecision(ctx, in.Body)
		return &coordinatorAutonomyEntryOutput{Body: res}, mapAutonomyErr(err)
	})
}

func (e *deskAutonomy) overrideDecision(ctx context.Context, req CoordinatorAutonomyOverrideRequest) (AutonomyAuditEntry, error) {
	if req.ID <= 0 && req.CardID <= 0 {
		return AutonomyAuditEntry{}, problem("Укажите id записи автономии или card_id")
	}
	q := dbgen.New(e.app.db)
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
	if err := checkNoSecrets(ctx, reason, req.Answer); err != nil {
		return AutonomyAuditEntry{}, err
	}

	var overriddenTaskID string
	var overriddenLetterID int64
	if strings.EqualFold(entry.Stage, "A1") && strings.TrimSpace(req.Answer) != "" {
		letterID := resolveAuditLetterID(ctx, q, entry)
		if letterID <= 0 {
			return AutonomyAuditEntry{}, problem("Не удалось определить letter_id вопроса для переопределения ответа A1")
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
			e.app.publishEvent(StreamEvent{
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
		e.app.publishEvent(StreamEvent{Rev: rev, Kind: "answer", Task: overriddenTaskID, Letter: overriddenLetterID})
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

func (e *deskAutonomy) applyOperatorQuestionOverride(ctx context.Context, letterID int64, answer string) (string, error) {
	tx, err := e.app.db.Begin(ctx)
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
		return "", problem("Вариант ответа должен точно совпадать с одним из вариантов вопроса")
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

func revertAutoMergeGit(ctx context.Context, repo gitcheck.Repository, head, preMergeSHA, mergedSHA string) (string, error) {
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

func loadAutonomySettingsWithChief(ctx context.Context, q *dbgen.Queries) (AutonomySettings, bool, bool) {
	s, err := q.AutonomyGetSettings(ctx)
	if err != nil {
		return AutonomySettings{
			ControlLevel:     ControlLevelA0,
			AutonomyMode:     AutonomyModeStrict,
			AuditSamplePct:   AutonomyAuditSampleDefault,
			MergeVetoSeconds: AutonomyVetoSecondsDefault,
		}, false, false
	}
	ctrlLevel, ok := NormalizeControlLevel(s.ControlLevel)
	if !ok {
		ctrlLevel, _ = NormalizeControlLevel(s.AutonomyMode)
	}
	if ctrlLevel == "" {
		ctrlLevel = ControlLevelA0
	}
	return AutonomySettings{
		ControlLevel:     ctrlLevel,
		AutonomyMode:     ControlLevelToLegacyMode(ctrlLevel),
		AuditSamplePct:   int(s.AuditSamplePct),
		MergeVetoSeconds: int(s.MergeVetoSeconds),
		UpdatedAt:        s.UpdatedAt,
	}, s.ChiefEnabled, true
}

func loadAutonomySettings(ctx context.Context, q *dbgen.Queries) (AutonomySettings, bool) {
	cfg, _, ok := loadAutonomySettingsWithChief(ctx, q)
	return cfg, ok
}

func recordAutonomyDecisionLog(ctx context.Context, q *dbgen.Queries, taskID, taskKey, partKey string, planRev int, reqID int64, stage, sha, srcBranch, tgtBranch, mode string, risk reviewpolicy.RiskTier, dec AutonomyDecision) {
	action := "escalated"
	if dec.Allowed {
		action = "auto_accept"
	} else if dec.AuditSampled {
		action = "audit_sample"
	}
	if normStage, ok := NormalizeGateStage(stage); ok {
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

func patchCoordinatorOpenAPI(api huma.API) {
	if oa := api.OpenAPI(); oa != nil && oa.Components != nil && oa.Components.Schemas != nil {
		if s := oa.Components.Schemas.Map()["CoordinatorActionCardView"]; s != nil {
			s.Required = slices.DeleteFunc(s.Required, func(f string) bool { return f == "executable" })
		}
	}
}
