package coordination

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

type taskAttentionInput struct {
	ID string `path:"id" doc:"Task UUID, key, or number"`
}

type taskAttentionEntry struct {
	ID             int64      `json:"id"`
	SourceLetterID int64      `json:"source_letter_id"`
	SourceURI      string     `json:"source_uri"`
	Status         string     `json:"status"`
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

func (a *Services) registerAttentionAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "get-task-attention",
		Method:      http.MethodGet,
		Path:        "/api/tasks/{id}/attention",
		Summary:     "Read processing status for public task thread messages",
		Errors:      []int{http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError},
	}, func(ctx context.Context, in *taskAttentionInput) (*taskAttentionOutput, error) {
		body, err := a.readTaskAttention(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		return &taskAttentionOutput{CacheControl: "no-store", Body: body}, nil
	})
}

func (a *Services) readTaskAttention(ctx context.Context, ref string) (taskAttentionResponse, error) {
	if a.DB == nil {
		return taskAttentionResponse{}, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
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
		ProjectID: project.ProjectID,
		TaskID:    taskID,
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
