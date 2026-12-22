package mail

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/riskpath"
)

// StateDetailSource reads full single-record details for dedicated detail endpoints.
type StateDetailSource interface {
	ReadTaskDetail(ctx context.Context, taskID string, taskNumber int32) (int64, json.RawMessage, error)
	ReadLetterDetail(ctx context.Context, letterID int64) (int64, json.RawMessage, error)
	ReadReviewDetail(ctx context.Context, reviewID int64) (int64, string, int32, json.RawMessage, error)
}

type detailIDInput struct {
	ID string `path:"id" doc:"Entity identifier (UUID, VRN-N key, or numeric ID)"`
}

// TaskDetailResponse is returned by GET /api/tasks/{id}.
type TaskDetailResponse struct {
	Rev   int64                               `json:"rev"`
	Task  json.RawMessage                     `json:"task"`
	Risk  *reviewpolicy.RiskProfile           `json:"risk,omitempty"`
	Risks map[string]reviewpolicy.RiskProfile `json:"risks,omitempty"`
}

// LetterDetailResponse is returned by GET /api/letters/{id}.
type LetterDetailResponse struct {
	Rev    int64           `json:"rev"`
	Letter json.RawMessage `json:"letter"`
}

// ReviewDetailResponse is returned by GET /api/reviews/{id}.
type ReviewDetailResponse struct {
	Rev    int64                     `json:"rev"`
	TaskID string                    `json:"task_id"`
	Task   string                    `json:"task,omitempty"`
	Review json.RawMessage           `json:"review"`
	Risk   *reviewpolicy.RiskProfile `json:"risk,omitempty"`
}

type taskDetailOutput struct {
	Body TaskDetailResponse
}

type letterDetailOutput struct {
	Body LetterDetailResponse
}

type reviewDetailOutput struct {
	Body ReviewDetailResponse
}

func (a API[Record]) registerDetailAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "get-task-detail",
		Method:      http.MethodGet,
		Path:        "/api/tasks/{id}",
		Summary:     "Read full single task detail with history, openspec, evidence reports, and risks",
		Errors:      []int{http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError},
	}, func(ctx context.Context, in *detailIDInput) (*taskDetailOutput, error) {
		resp, err := a.readTaskDetail(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		return &taskDetailOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-letter-detail",
		Method:      http.MethodGet,
		Path:        "/api/letters/{id}",
		Summary:     "Read single letter detail with agent security filtering parity",
		Errors:      []int{http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError},
	}, func(ctx context.Context, in *detailIDInput) (*letterDetailOutput, error) {
		resp, err := a.readLetterDetail(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		return &letterDetailOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-review-detail",
		Method:      http.MethodGet,
		Path:        "/api/reviews/{id}",
		Summary:     "Read single review request detail with openspec, evidence reports, and diff comments",
		Errors:      []int{http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError},
	}, func(ctx context.Context, in *detailIDInput) (*reviewDetailOutput, error) {
		resp, err := a.readReviewDetail(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		return &reviewDetailOutput{Body: resp}, nil
	})
}

func (a API[Record]) riskPolicy() reviewpolicy.RiskPolicy {
	if a.State.Source == nil {
		return reviewpolicy.DefaultRiskPolicy()
	}
	return a.State.Source.RiskPolicy()
}

func (a API[Record]) effectiveTaskPrefix() string {
	return a.riskPolicy().EffectiveTaskPrefix()
}

func (a API[Record]) readTaskDetail(ctx context.Context, rawID string) (TaskDetailResponse, error) {
	if a.Detail == nil {
		return TaskDetailResponse{}, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
	}
	taskID, taskNumber, ok := parseTaskDetailIDWithPrefix(rawID, a.effectiveTaskPrefix())
	if !ok {
		return TaskDetailResponse{}, huma.Error404NotFound("Задача не найдена")
	}
	rev, taskRaw, err := a.Detail.ReadTaskDetail(ctx, taskID, taskNumber)
	if errors.Is(err, pgx.ErrNoRows) {
		return TaskDetailResponse{}, huma.Error404NotFound("Задача не найдена")
	}
	if err != nil {
		return TaskDetailResponse{}, deskkit.MapAPIError(err)
	}
	taskRaw, err = a.enrichSingleTask(ctx, taskRaw)
	if err != nil {
		return TaskDetailResponse{}, deskkit.MapAPIError(err)
	}
	risks := reviewpolicy.ComputeSingleTaskRisksWithPolicy(taskRaw, a.riskPolicy())
	var taskRisk *reviewpolicy.RiskProfile
	var idHolder struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(taskRaw, &idHolder) == nil && idHolder.ID != "" {
		if prof, exists := risks["task:"+idHolder.ID]; exists {
			copyProf := prof
			taskRisk = &copyProf
		}
	}
	return TaskDetailResponse{
		Rev:   rev,
		Task:  taskRaw,
		Risk:  taskRisk,
		Risks: risks,
	}, nil
}

func (a API[Record]) enrichSingleTask(ctx context.Context, taskRaw json.RawMessage) (json.RawMessage, error) {
	wrapped, err := json.Marshal(struct {
		Tasks []json.RawMessage `json:"tasks"`
	}{Tasks: []json.RawMessage{taskRaw}})
	if err != nil {
		return nil, err
	}
	raw := json.RawMessage(wrapped)
	if !deskkit.PrincipalFromContext(ctx).CanReviewOrMerge() {
		raw, err = a.State.Enricher.FilterAgent(raw)
		if err != nil {
			return nil, err
		}
	}
	raw, err = a.State.Enricher.AnnotatePriorities(raw)
	if err != nil {
		return nil, err
	}
	meta := a.State.Source.Metadata(ctx)
	raw, err = a.State.Enricher.AnnotateMergeWarnings(raw, meta.Repos)
	if err != nil {
		return nil, err
	}
	raw, err = applyTaskPrefixToStateData(raw, a.effectiveTaskPrefix())
	if err != nil {
		return nil, err
	}
	var unwrapped struct {
		Tasks []json.RawMessage `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &unwrapped); err != nil || len(unwrapped.Tasks) == 0 {
		return taskRaw, nil
	}
	return unwrapped.Tasks[0], nil
}

func (a API[Record]) readLetterDetail(ctx context.Context, rawID string) (LetterDetailResponse, error) {
	if a.Detail == nil {
		return LetterDetailResponse{}, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
	}
	letterID, err := strconv.ParseInt(strings.TrimSpace(rawID), 10, 64)
	if err != nil || letterID <= 0 {
		return LetterDetailResponse{}, huma.Error404NotFound("Письмо не найдено")
	}
	rev, letterRaw, err := a.Detail.ReadLetterDetail(ctx, letterID)
	if errors.Is(err, pgx.ErrNoRows) {
		return LetterDetailResponse{}, huma.Error404NotFound("Письмо не найдено")
	}
	if err != nil {
		return LetterDetailResponse{}, deskkit.MapAPIError(err)
	}
	if !deskkit.PrincipalFromContext(ctx).CanReviewOrMerge() {
		filtered, visible, filterErr := a.filterSingleLetterForAgent(letterRaw)
		if filterErr != nil {
			return LetterDetailResponse{}, deskkit.MapAPIError(filterErr)
		}
		if !visible {
			return LetterDetailResponse{}, huma.Error404NotFound("Письмо не найдено")
		}
		letterRaw = filtered
	}
	return LetterDetailResponse{Rev: rev, Letter: letterRaw}, nil
}

func (a API[Record]) filterSingleLetterForAgent(letterRaw json.RawMessage) (json.RawMessage, bool, error) {
	wrapped, err := json.Marshal(struct {
		Letters []json.RawMessage `json:"letters"`
	}{Letters: []json.RawMessage{letterRaw}})
	if err != nil {
		return nil, false, err
	}
	filteredRaw, err := a.State.Enricher.FilterAgent(wrapped)
	if err != nil {
		return nil, false, err
	}
	var unwrapped struct {
		Letters []json.RawMessage `json:"letters"`
	}
	if err := json.Unmarshal(filteredRaw, &unwrapped); err != nil {
		return nil, false, err
	}
	if len(unwrapped.Letters) == 0 {
		return nil, false, nil
	}
	return unwrapped.Letters[0], true, nil
}

func (a API[Record]) readReviewDetail(ctx context.Context, rawID string) (ReviewDetailResponse, error) {
	if a.Detail == nil {
		return ReviewDetailResponse{}, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
	}
	reviewID, err := strconv.ParseInt(strings.TrimSpace(rawID), 10, 64)
	if err != nil || reviewID <= 0 {
		return ReviewDetailResponse{}, huma.Error404NotFound("Запрос на ревью не найден")
	}
	rev, taskID, taskNum, reviewRaw, err := a.Detail.ReadReviewDetail(ctx, reviewID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ReviewDetailResponse{}, huma.Error404NotFound("Запрос на ревью не найден")
	}
	if err != nil {
		return ReviewDetailResponse{}, deskkit.MapAPIError(err)
	}
	taskKey := ""
	if taskNum > 0 {
		taskKey = riskpath.FormatTaskKey(a.effectiveTaskPrefix(), int64(taskNum))
	}
	var reviewRisk *reviewpolicy.RiskProfile
	syntheticTask, marshalErr := json.Marshal(struct {
		ID      string            `json:"id"`
		History []json.RawMessage `json:"history"`
	}{ID: taskID, History: []json.RawMessage{reviewRaw}})
	if marshalErr == nil {
		risks := reviewpolicy.ComputeSingleTaskRisksWithPolicy(syntheticTask, a.riskPolicy())
		if prof, exists := risks["review:"+strconv.FormatInt(reviewID, 10)]; exists {
			copyProf := prof
			reviewRisk = &copyProf
		}
	}
	return ReviewDetailResponse{
		Rev:    rev,
		TaskID: taskID,
		Task:   taskKey,
		Review: reviewRaw,
		Risk:   reviewRisk,
	}, nil
}

func parseTaskDetailID(raw string) (string, int32, bool) {
	return parseTaskDetailIDWithPrefix(raw, riskpath.DefaultTaskPrefix)
}

func parseTaskDetailIDWithPrefix(raw, projectPrefix string) (string, int32, bool) {
	ref := strings.TrimSpace(raw)
	if ref == "" {
		return "", 0, false
	}
	if deskkit.IsUUID(ref) {
		return ref, 0, true
	}
	prefix := riskpath.NormalizeTaskPrefix(projectPrefix)
	if n, ok := riskpath.ParseTaskKey(prefix, ref); ok {
		if n > 0 && n <= math.MaxInt32 {
			return "", int32(n), true
		}
		return "", 0, false
	}
	if strings.ContainsRune(ref, '-') {
		return "", 0, false
	}
	if ref[0] >= '1' && ref[0] <= '9' {
		if n, err := strconv.ParseInt(ref, 10, 32); err == nil && n > 0 {
			return "", int32(n), true
		}
	}
	return "", 0, false
}
