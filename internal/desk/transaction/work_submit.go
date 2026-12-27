package transaction

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
	"vernier/internal/security"
)

func (w Work) applyPlan(c Command, out *Result) (string, error) {
	if err := w.CheckRunTaint(c.Run, c.Task, "plan"); err != nil {
		return c.Task, err
	}
	id, warnings, err := w.planWithWarnings(c)
	if err == nil {
		err = w.reconcileActiveRunsForPlanRequest(id)
	}
	out.Request, out.Warnings = id, warnings
	return c.Task, err
}

func (w Work) reconcileActiveRunsForPlanRequest(planRequestID int64) error {
	q := dbgen.New(w.Tx)
	if err := q.SubmitSupersedeAffectedActiveRuns(w.Context, planRequestID); err != nil {
		return err
	}
	return q.SubmitCancelPendingHandoffsForEndedRuns(w.Context, planRequestID)
}

func (w Work) reconcileActiveRunsOnApprovedPlans(requestIDs []int64) error {
	q := dbgen.New(w.Tx)
	if err := q.SubmitAdvanceUnaffectedRunsForApprovedPlans(w.Context, requestIDs); err != nil {
		return err
	}
	if err := q.SubmitSupersedeRemainingStaleRunsForApprovedPlans(w.Context, requestIDs); err != nil {
		return err
	}
	if err := q.SubmitSyncPendingHandoffsForApprovedPlans(w.Context, requestIDs); err != nil {
		return err
	}
	return q.SubmitCancelPendingHandoffsForApprovedPlans(w.Context, requestIDs)
}

func (w Work) applySubmit(c Command, out *Result) (string, error) {
	if err := w.checkSubmitWork(c); err != nil {
		return c.Task, err
	}
	if err := w.checkRun(c); err != nil {
		return c.Task, err
	}
	if err := w.checkSubmitPendingAttention(c); err != nil {
		return c.Task, err
	}
	guard, err := w.checkTestGuard(c)
	if err != nil {
		return c.Task, err
	}
	unobs, err := w.checkUnobservedDiff(c)
	if err != nil {
		return c.Task, err
	}
	id, err := w.presentResult(c)
	if err == nil && guard != nil {
		err = w.recordTestGuardAccepted(guard, id)
	}
	if err == nil && unobs != nil {
		err = w.recordUnobservedDiffAccepted(unobs, id)
	}
	if err == nil && c.Run != 0 {
		err = w.endRun(c, id)
	}
	out.Request = id
	if err == nil && (c.Issue != "" || c.JiraBody != "") {
		err = w.attachComment(c, id)
	}
	return c.Task, err
}

func (w Work) applyVerdict(c Command, out *Result) (string, error) {
	task, err := dbgen.New(w.Tx).SubmitGetInboxTaskID(w.Context, c.ID)
	if err != nil {
		return "", err
	}
	body := c.Body
	var diffComments []DiffCommentInput
	if c.Action == "return" && len(c.DiffComments) > 0 {
		body, diffComments, err = w.prepareReturnDiffComments(c.ID, body, c.DiffComments)
		if err != nil {
			return "", err
		}
	}
	if err := w.decideOpenWork(task, c.ID, c.Action, body); err != nil {
		return "", err
	}
	if len(diffComments) > 0 {
		if err := w.saveDiffComments(c.ID, diffComments, c.Sender); err != nil {
			return "", err
		}
	}
	if c.Action == "approve" {
		if err := w.AfterApprove(c.ID); err != nil {
			return "", err
		}
	}
	if c.Publish {
		if c.Action != "approve" {
			return "", problem("Для публикации нужна приемка результата")
		}
		if err := w.CheckRunTaint(c.Run, task, security.ActionPublish); err != nil {
			return "", err
		}
		if err := w.claimComment(c.ID); err != nil {
			return "", err
		}
		out.Request = c.ID
		out.Delivery = "pending"
	}
	return task, nil
}

func (w Work) prepareReturnDiffComments(requestID int64, body string, raw []DiffCommentInput) (string, []DiffCommentInput, error) {
	if len(raw) == 0 {
		return body, nil, nil
	}
	fallbackSHA, err := w.reviewFallbackCommitSHA(requestID)
	if err != nil {
		return "", nil, err
	}
	diffComments, err := normalizeDiffComments(w.Context, raw, fallbackSHA)
	if err != nil {
		return "", nil, err
	}
	if strings.TrimSpace(body) == "" {
		body = formatDiffCommentsSummary(diffComments)
	}
	return body, diffComments, nil
}

func (w Work) reviewFallbackCommitSHA(requestID int64) (string, error) {
	raw, err := dbgen.New(w.Tx).SubmitGetReviewCommits(w.Context, requestID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	return selectDeterministicCommitSHA(raw), nil
}

func (w Work) saveDiffComments(requestID int64, comments []DiffCommentInput, author string) error {
	if len(comments) == 0 {
		return nil
	}
	author = strings.TrimSpace(author)
	if author == "" {
		author = currentActorDisplayName(w.Context)
	}
	if author == "" {
		author = "Вы"
	}
	q := dbgen.New(w.Tx)
	seenPromotedNotes := make(map[int64]bool)
	for _, c := range comments {
		if c.SourceNoteID > 0 {
			if err := w.savePromotedDiffComment(requestID, c, author, seenPromotedNotes); err != nil {
				return err
			}
			continue
		}
		if err := q.SubmitInsertReviewDiffComment(w.Context, dbgen.SubmitInsertReviewDiffCommentParams{
			RequestID:  requestID,
			FilePath:   c.FilePath,
			LineNumber: int32(c.LineNumber),
			LineKey:    c.LineKey,
			CommitSha:  c.CommitSHA,
			Body:       c.Body,
			Author:     author,
		}); err != nil {
			return err
		}
	}
	return nil
}

func insertAndPromoteNote(ctx context.Context, q *dbgen.Queries, projectID, taskID string, requestID, noteID int64, c DiffCommentInput, author string) (dbgen.OperatorHunkNote, int64, error) {
	existing, err := loadHunkNoteForTask(ctx, q, projectID, taskID, noteID, "Заметка не найдена")
	if err != nil {
		return dbgen.OperatorHunkNote{}, 0, err
	}
	if existing.Status == HunkNoteStatusPromoted {
		return dbgen.OperatorHunkNote{}, 0, deskkit.Conflict("Заметка уже продвинута в комментарий ревью")
	}
	commentID, err := q.InsertPromotedReviewDiffComment(ctx, dbgen.InsertPromotedReviewDiffCommentParams{
		RequestID: requestID, FilePath: c.FilePath, LineNumber: int32(c.LineNumber),
		LineKey: c.LineKey, CommitSha: c.CommitSHA, Body: c.Body, Author: author,
	})
	if err != nil {
		return dbgen.OperatorHunkNote{}, 0, err
	}
	promoted, err := q.PromoteOperatorHunkNote(ctx, dbgen.PromoteOperatorHunkNoteParams{
		ID: existing.ID, ProjectID: projectID, PromotedCommentID: &commentID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return dbgen.OperatorHunkNote{}, 0, deskkit.Conflict("Заметка уже продвинута в комментарий ревью")
	}
	return promoted, commentID, err
}

func (w Work) savePromotedDiffComment(requestID int64, c DiffCommentInput, author string, seen map[int64]bool) error {
	if err := requireOperatorHunkNoteAccess(w.Context); err != nil {
		return err
	}
	if seen[c.SourceNoteID] {
		return problem("Одна заметка не может быть продвинута дважды в одном возврате")
	}
	seen[c.SourceNoteID] = true
	q := dbgen.New(w.Tx)
	project := ""
	if w.Services != nil {
		project = w.Services.Project
	}
	if strings.TrimSpace(project) == "" {
		return deskkit.Conflict("Нет активного проекта.")
	}
	proj, err := q.GetProjectIdentity(w.Context, project)
	if errors.Is(err, pgx.ErrNoRows) {
		return deskkit.Conflict("Проект не привязан к репозиторию.")
	}
	if err != nil {
		return err
	}
	sub, err := q.AutonomyGetSubmitContext(w.Context, requestID)
	if errors.Is(err, pgx.ErrNoRows) {
		return deskkit.NotFound("Запрос ревью не найден")
	}
	if err != nil {
		return err
	}
	_, _, err = insertAndPromoteNote(w.Context, q, proj.ProjectID, sub.TaskID, requestID, c.SourceNoteID, c, author)
	return err
}

// PromoteOperatorHunkNoteInput configures explicit operator promotion of a private hunk note.
type PromoteOperatorHunkNoteInput struct {
	TaskRef    string `json:"-"`
	NoteID     int64  `json:"-"`
	RequestID  int64  `json:"request_id,omitempty" required:"false"`
	LineNumber int    `json:"line_number,omitempty" required:"false"`
	LineKey    string `json:"line_key,omitempty" required:"false"`
	CommitSHA  string `json:"commit_sha,omitempty" required:"false"`
	Body       string `json:"body,omitempty" required:"false"`
}

// PromoteOperatorHunkNoteResponse returns the promoted note and newly created review_diff_comment ID.
type PromoteOperatorHunkNoteResponse struct {
	Note              OperatorHunkNote `json:"note"`
	PromotedCommentID int64            `json:"promoted_comment_id"`
	RequestID         int64            `json:"request_id"`
}

// PromoteOperatorHunkNote explicitly promotes a private note into an immutable review_diff_comment.
func (s *Services) PromoteOperatorHunkNote(ctx context.Context, in PromoteOperatorHunkNoteInput) (PromoteOperatorHunkNoteResponse, error) {
	if err := requireOperatorHunkNoteAccess(ctx); err != nil {
		return PromoteOperatorHunkNoteResponse{}, err
	}
	if in.NoteID <= 0 {
		return PromoteOperatorHunkNoteResponse{}, problem("Некорректный идентификатор заметки")
	}
	var resp PromoteOperatorHunkNoteResponse
	err := s.withHunkNotesTx(ctx, in.TaskRef, false, func(q *dbgen.Queries, projectID, taskID string) error {
		existing, err := loadHunkNoteForTask(ctx, q, projectID, taskID, in.NoteID, "Заметка не найдена")
		if err != nil {
			return err
		}
		reqID := in.RequestID
		if reqID <= 0 && existing.RequestID != nil {
			reqID = *existing.RequestID
		}
		if reqID <= 0 {
			return problem("Укажите request_id для публикации замечания")
		}
		sub, err := q.AutonomyGetSubmitContext(ctx, reqID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && sub.TaskID != taskID) {
			return deskkit.NotFound("Запрос ревью не найден")
		}
		if err != nil {
			return err
		}
		body := firstNonEmptyStr(strings.TrimSpace(in.Body), existing.Body)
		lineKey := firstNonEmptyStr(strings.TrimSpace(in.LineKey), existing.LineKey)
		lineNumber := in.LineNumber
		if lineNumber <= 0 {
			lineNumber = parseLineNumberFromKey(lineKey)
		}
		cleaned, err := normalizeDiffComments(ctx, []DiffCommentInput{{
			FilePath: existing.FilePath, LineNumber: lineNumber, LineKey: lineKey,
			CommitSHA: in.CommitSHA, Body: body, SourceNoteID: existing.ID,
		}}, selectDeterministicCommitSHA(sub.Commits))
		if err != nil {
			return err
		}
		author := firstNonEmptyStr(currentActorDisplayName(ctx), "Вы")
		promoted, commentID, err := insertAndPromoteNote(ctx, q, projectID, taskID, reqID, existing.ID, cleaned[0], author)
		if err != nil {
			return err
		}
		dto, err := toOperatorHunkNoteDTO(ctx, q, map[hunkNoteSnapshotKey]*hunkNoteSnapshotState{}, promoted)
		if err != nil {
			return err
		}
		resp = PromoteOperatorHunkNoteResponse{Note: dto, PromotedCommentID: commentID, RequestID: reqID}
		return nil
	})
	return resp, err
}

func parseLineNumberFromKey(lineKey string) int {
	trimmed := strings.TrimSpace(lineKey)
	idx := strings.LastIndex(trimmed, ":")
	if idx < 0 || idx+1 >= len(trimmed) {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(trimmed[idx+1:]))
	if err != nil || n < 1 {
		return 0
	}
	return n
}

func (w Work) resolve(c Command, out *Result) (string, error) {
	q := dbgen.New(w.Tx)
	locked, err := q.SubmitLockPendingLetter(w.Context, c.ID)
	if err != nil {
		return "", err
	}
	title, private := locked.Title, locked.Private
	state := "dismissed"
	id := ""
	if c.Action == "take" {
		state = "accepted"
		if strings.TrimSpace(c.Title) != "" {
			title = strings.TrimSpace(c.Title)
		} else if private {
			return "", problem("Для создания задачи из личного письма укажите явный публичный заголовок")
		}
		id, err = w.create(title, c.Parent, strconv.FormatInt(c.ID, 10), c.Repo, c.Group)
		if err != nil {
			return "", err
		}
	} else if c.Action == "link" {
		id = c.Task
		state = "linked"
		if id == "" {
			return "", problem("Укажите задачу")
		}
	}
	if id != "" {
		if err := q.SubmitLinkThreadToTask(w.Context, dbgen.SubmitLinkThreadToTaskParams{
			TaskID:        id,
			RootMessageID: c.ID,
		}); err != nil {
			return "", err
		}
	}
	if err := q.SubmitUpdateLetterStatus(w.Context, dbgen.SubmitUpdateLetterStatusParams{
		Status: state,
		ID:     c.ID,
	}); err != nil {
		return "", err
	}
	oobStatus := "dismissed"
	switch c.Action {
	case "link":
		oobStatus = "linked"
	case "take":
		oobStatus = "task_created"
	}
	var linkedTask *string
	if id != "" {
		linkedTask = &id
	}
	letterID := c.ID
	if err := q.SubmitUpdateGitOOBCommitStatus(w.Context, dbgen.SubmitUpdateGitOOBCommitStatusParams{
		Status:       oobStatus,
		LinkedTaskID: linkedTask,
		LetterID:     &letterID,
	}); err != nil {
		return "", err
	}
	if c.Action == "take" {
		trusted := false
		prov, err := q.ClaimGetOriginMessageProvenance(w.Context, c.ID)
		if err == nil {
			trusted = prov.Integrity == "trusted" && prov.Confidentiality != "private"
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
		if err := w.applyTakePlanDraft(id, c.ID, private, trusted, c, out); err != nil {
			return "", err
		}
	}
	return id, nil
}

// Store the assessment with the immutable request so reads never depend on the checkout.
func (w Work) saveResultRisk(c Command, request int64, repo gitcheck.Repository) error {
	q := dbgen.New(w.Tx)
	var base string
	var scope []string
	if c.Run > 0 {
		row, err := q.ResultRiskGetRunBaseScope(w.Context, dbgen.ResultRiskGetRunBaseScopeParams{
			ID:     c.Run,
			TaskID: c.Task,
			Part:   c.Part,
		})
		if err != nil {
			return err
		}
		base = row.BaseSha
		scope = reviewpolicy.JSONPathsToStrings(row.Paths)
	}
	var stats gitcheck.DiffStats
	var err error
	if pf := ActionPreflightFromContext(w.Context); pf.matchesDiffStats(c, repo.Key, base) {
		stats, err = pf.diffStats, pf.diffStatsErr
	} else {
		stats, err = repo.DiffStats(w.Context, base, c.SHA)
	}
	if err != nil {
		stats = gitcheck.DiffStats{Paths: scope, Unknown: true}
	}
	policy := reviewpolicy.LoadRepoPolicy(repo.Path)
	body, err := json.Marshal(reviewpolicy.ResultRiskWithPolicy(stats, policy))
	if err != nil {
		return err
	}
	return q.ResultRiskInsert(w.Context, dbgen.ResultRiskInsertParams{
		RequestID: request,
		Profile:   json.RawMessage(body),
	})
}

func submitEligibleForChiefGreenFastPath(in coord.AutonomyGateInput) bool {
	if in.Risk != reviewpolicy.RiskLow || in.Tainted || in.SourceUntrusted ||
		in.HasOpenA1 || in.HasOpenL1 || in.PreflightFailed || in.PreflightWarnings > 0 ||
		len(in.DirtyPaths) > 0 || in.DiffLOC > coord.AutonomyMaxAutoLOC {
		return false
	}
	if slices.ContainsFunc(in.Paths, coord.IsProtectedPerimeterPath) {
		return false
	}
	return boolPtrTrue(in.EvaluatorPassed) &&
		boolPtrTrue(in.TreeSHAMatched) &&
		boolPtrTrue(in.TestGuardPassed) &&
		boolPtrTrue(in.ReflexionPassed) &&
		boolPtrTrue(in.ErosionPassed)
}

func boolPtrTrue(v *bool) bool { return v != nil && *v }

func (w Work) maybeAutoAcceptSubmit(taskID string, c Command, out *Result) {
	if out == nil || out.Request <= 0 || w.Services == nil {
		return
	}
	q := dbgen.New(w.Tx)
	cfg, chiefEnabled, ok := LoadAutonomySettingsWithChief(w.Context, q)
	if !ok || coord.ControlLevelRank(cfg.ControlLevel) < coord.ControlLevelRank(coord.ControlLevelA2) {
		return
	}
	sub, err := q.AutonomyGetSubmitContext(w.Context, out.Request)
	if err != nil {
		return
	}
	in, sha := w.BuildSubmitAutonomyInput(taskID, c, sub)
	if chiefEnabled && !submitEligibleForChiefGreenFastPath(in) {
		return
	}
	dec, _ := evaluateAutonomyGateWithLiveHedwig(w.Context, q, cfg, in, in.Paths)
	RecordAutonomyDecisionLog(w.Context, q, taskID, in.TaskKey, sub.Part, int(sub.PlanRev), out.Request, "A2", sha, "", sub.Branch, cfg.AutonomyMode, in.Risk, dec)
	if !dec.Allowed {
		return
	}
	reason := dec.Reason
	if err := q.AutonomyInsertDecision(w.Context, dbgen.AutonomyInsertDecisionParams{
		RequestID: out.Request, ActorID: AutonomyActorSystem, Verdict: "approve", Reason: &reason,
	}); err != nil {
		return
	}
	_ = w.AfterApprove(out.Request)
	if cfg.ControlLevel == coord.ControlLevelA4 && sub.Repo != "" && sha != "" && w.Services.SchedulePostCommitA4 != nil {
		w.Services.SchedulePostCommitA4(AutoCandidate{
			TaskID: taskID, TaskKey: in.TaskKey, PartKey: sub.Part, PlanVersion: int(sub.PlanRev),
			RequestID: out.Request, CommitSHA: sha, ActorID: AutonomyActorSystem, GateInput: in, Settings: cfg,
		})
	}
}
