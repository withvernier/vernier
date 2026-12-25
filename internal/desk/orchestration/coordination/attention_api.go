package coordination

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

type taskAttentionInput struct {
	ID     string `path:"id" doc:"Task UUID, key, or number"`
	RunID  int64  `query:"run_id" required:"false" doc:"Optional active or assigned work_run ID filter"`
	Status string `query:"status" required:"false" doc:"Optional task_attention status filter"`
}

type taskAttentionEntry struct {
	ID             int64      `json:"id"`
	SourceLetterID int64      `json:"source_letter_id"`
	SourceURI      string     `json:"source_uri"`
	Status         string     `json:"status"`
	AssignedRunID  *int64     `json:"assigned_run_id,omitempty"`
	OutcomeKind    string     `json:"outcome_kind,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
}

type taskAttentionSummary struct {
	Status   string         `json:"status"`
	Total    int            `json:"total"`
	ByStatus map[string]int `json:"by_status"`
}

type taskAttentionResponse struct {
	TaskID  string               `json:"task_id"`
	Entries []taskAttentionEntry `json:"entries"`
	Summary taskAttentionSummary `json:"summary"`
}

type taskAttentionOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         taskAttentionResponse
}

type resolveTaskAttentionRequest struct {
	RunID      int64  `json:"run_id" minimum:"1" doc:"Active work_run ID assigned to this task_attention obligation"`
	Outcome    string `json:"outcome" enum:"answered,incorporated,needs_clarification,requires_replan,blocked" doc:"Worker outcome kind (ADR-0058)"`
	OutcomeRef string `json:"outcome_ref,omitempty" required:"false" doc:"Canonical artifact reference (vernier://self/this/-/letters/{id}, commit:{sha}, review:{id})"`
	Body       string `json:"body,omitempty" required:"false" doc:"Reply, incorporation summary, or explanation text (data-only)"`
	Reason     string `json:"reason,omitempty" required:"false" doc:"Visible reason for blocked, requires_replan, or needs_clarification"`
}

type resolveTaskAttentionResponse struct {
	TaskID         string     `json:"task_id"`
	AttentionID    int64      `json:"attention_id"`
	SourceLetterID int64      `json:"source_letter_id"`
	SourceURI      string     `json:"source_uri"`
	RunID          int64      `json:"run_id"`
	Status         string     `json:"status"`
	Outcome        string     `json:"outcome"`
	OutcomeRef     string     `json:"outcome_ref"`
	ActionCardID   *int64     `json:"action_card_id,omitempty"`
	ReplyLetterID  *int64     `json:"reply_letter_id,omitempty"`
	Idempotent     bool       `json:"idempotent,omitempty"`
	Rev            int64      `json:"rev"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
}

type resolveTaskAttentionInput struct {
	ID          string                      `path:"id" doc:"Task UUID, key, or number"`
	AttentionID int64                       `path:"attention_id" doc:"Task attention obligation ID"`
	Body        resolveTaskAttentionRequest `body:""`
}

type resolveTaskAttentionOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         resolveTaskAttentionResponse
}

var validTaskAttentionStatuses = map[string]bool{
	"pending":          true,
	"claimed":          true,
	"routing":          true,
	"waiting_worker":   true,
	"waiting_approval": true,
	"deferred":         true,
	"replied":          true,
	"completed":        true,
	"escalated":        true,
	"superseded":       true,
}

func (a *Services) registerAttentionAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "get-task-attention",
		Method:      http.MethodGet,
		Path:        "/api/tasks/{id}/attention",
		Summary:     "Read processing status for public task thread messages",
		Errors:      []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError},
	}, func(ctx context.Context, in *taskAttentionInput) (*taskAttentionOutput, error) {
		body, err := a.readTaskAttention(ctx, in.ID, in.RunID, strings.TrimSpace(in.Status))
		if err != nil {
			return nil, err
		}
		return &taskAttentionOutput{CacheControl: "no-store", Body: body}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:  "resolve-task-attention",
		Method:       http.MethodPost,
		Path:         "/api/tasks/{id}/attention/{attention_id}/resolve",
		Summary:      "Record a worker outcome for an assigned task_attention obligation (ADR-0058)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusConflict,
			http.StatusUnprocessableEntity,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *resolveTaskAttentionInput) (*resolveTaskAttentionOutput, error) {
		body, err := a.resolveTaskAttentionOutcome(ctx, in.ID, in.AttentionID, in.Body)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &resolveTaskAttentionOutput{CacheControl: "no-store", Body: body}, nil
	})
}

func (a *Services) readTaskAttention(ctx context.Context, ref string, runID int64, statusFilter string) (taskAttentionResponse, error) {
	if a.DB == nil {
		return taskAttentionResponse{}, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
	}
	if runID < 0 {
		return taskAttentionResponse{}, huma.Error400BadRequest("Некорректный параметр run_id.")
	}
	if statusFilter != "" && !validTaskAttentionStatuses[statusFilter] {
		return taskAttentionResponse{}, huma.Error400BadRequest("Некорректный параметр status.")
	}
	q := dbgen.New(a.DB)
	project, err := q.GetProjectIdentity(ctx, a.Project)
	if err != nil {
		return taskAttentionResponse{}, mapAttentionReadError(err)
	}
	taskID, err := ResolveChiefTaskIDWithPrefix(ctx, q, ref, effectiveTaskPrefix(a))
	if err != nil {
		return taskAttentionResponse{}, mapAttentionReadError(err)
	}
	if taskID == "" {
		return taskAttentionResponse{}, huma.Error404NotFound("Task not found")
	}
	if _, err := q.QuestionGetTaskKind(ctx, taskID); err != nil {
		return taskAttentionResponse{}, mapAttentionReadError(err)
	}

	// Select only status metadata from sources that are still public and
	// linked to this thread. Counts use the same projection as the entries.
	rows, err := q.ListPublicTaskAttention(ctx, dbgen.ListPublicTaskAttentionParams{
		ProjectID:    project.ProjectID,
		TaskID:       taskID,
		RunID:        runID,
		StatusFilter: statusFilter,
	})
	if err != nil {
		return taskAttentionResponse{}, deskkit.MapAPIError(err)
	}
	entries := make([]taskAttentionEntry, len(rows))
	for i, row := range rows {
		entries[i] = taskAttentionEntry{
			ID:             row.ID,
			SourceLetterID: row.SourceLetterID,
			SourceURI:      attentionLetterURI(row.SourceLetterID),
			Status:         row.Status,
			AssignedRunID:  row.AssignedRunID,
			OutcomeKind:    row.OutcomeKind,
			CreatedAt:      row.CreatedAt,
			CompletedAt:    row.CompletedAt,
		}
	}
	return taskAttentionResponse{TaskID: taskID, Entries: entries, Summary: summarizeAttention(entries)}, nil
}

func mapAttentionReadError(err error) error {
	var problem deskkit.Problem
	if errors.Is(err, pgx.ErrNoRows) || errors.As(err, &problem) {
		return huma.Error404NotFound("Task not found")
	}
	return deskkit.MapAPIError(err)
}

func summarizeAttention(entries []taskAttentionEntry) taskAttentionSummary {
	summary := taskAttentionSummary{Total: len(entries), ByStatus: make(map[string]int)}
	for _, entry := range entries {
		summary.ByStatus[entry.Status]++
	}
	switch {
	case summary.Total == 0:
		summary.Status = "empty"
	case summary.ByStatus["escalated"]+summary.ByStatus["waiting_approval"] > 0:
		summary.Status = "needs_operator"
	case summary.ByStatus["claimed"]+summary.ByStatus["routing"]+summary.ByStatus["waiting_worker"] > 0:
		summary.Status = "processing"
	case summary.ByStatus["pending"]+summary.ByStatus["deferred"] > 0:
		summary.Status = "pending"
	default:
		summary.Status = "processed"
	}
	return summary
}
