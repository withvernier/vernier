package deskclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ErrDetailNotFound is returned when a dedicated single-entity detail endpoint responds with HTTP 404.
var ErrDetailNotFound = errors.New("детальный эндпоинт или сущность не найдены")

// StateQueryOptions controls optional GET /api/state projection query parameters.
type StateQueryOptions struct {
	Mode           string
	ClosedLimit    *int
	IncludeSources *bool
}

// SummaryStateOptions returns query options for slim GET /api/state projection.
func SummaryStateOptions(closedLimit int, includeSources bool) StateQueryOptions {
	return StateQueryOptions{
		Mode:           "summary",
		ClosedLimit:    &closedLimit,
		IncludeSources: &includeSources,
	}
}

// QueryPath returns /api/state with encoded query parameters in deterministic order.
func (o StateQueryOptions) QueryPath() string {
	var parts []string
	if mode := strings.TrimSpace(o.Mode); mode != "" {
		parts = append(parts, "mode="+url.QueryEscape(mode))
	}
	if o.ClosedLimit != nil {
		parts = append(parts, "closed_limit="+strconv.Itoa(*o.ClosedLimit))
	}
	if o.IncludeSources != nil {
		parts = append(parts, "include_sources="+strconv.FormatBool(*o.IncludeSources))
	}
	if len(parts) == 0 {
		return "/api/state"
	}
	return "/api/state?" + strings.Join(parts, "&")
}

// TaskDetail is the response envelope of GET /api/tasks/{id}.
type TaskDetail struct {
	Rev   int64  `json:"rev"`
	Task  Task   `json:"task"`
	Risk  Object `json:"risk,omitempty"`
	Risks Object `json:"risks,omitempty"`
}

// LetterDetail is the response envelope of GET /api/letters/{id}.
type LetterDetail struct {
	Rev    int64  `json:"rev"`
	Letter Letter `json:"letter"`
}

// ReviewDetail is the response envelope of GET /api/reviews/{id}.
type ReviewDetail struct {
	Rev    int64  `json:"rev"`
	TaskID string `json:"task_id"`
	Task   string `json:"task,omitempty"`
	Review Review `json:"review"`
	Risk   Object `json:"risk,omitempty"`
}

// FetchState reads the full backward-compatible GET /api/state snapshot.
func (c *Client) FetchState(ctx context.Context) (State, error) {
	return c.FetchStateWithOptions(ctx, StateQueryOptions{})
}

// FetchStateSummary reads GET /api/state in summary projection mode.
func (c *Client) FetchStateSummary(ctx context.Context, closedLimit int, includeSources bool) (State, error) {
	return c.FetchStateWithOptions(ctx, SummaryStateOptions(closedLimit, includeSources))
}

// ReadSummary reads the default slim snapshot (mode=summary, closed_limit=0, include_sources=false).
func (c *Client) ReadSummary(ctx context.Context) (State, error) {
	return c.FetchStateSummary(ctx, 0, false)
}

// FetchStateWithOptions reads GET /api/state with optional slim projection query parameters.
func (c *Client) FetchStateWithOptions(ctx context.Context, opts StateQueryOptions) (State, error) {
	raw, err := c.fetchJSONBytes(ctx, opts.QueryPath(), false)
	if err != nil {
		return State{}, err
	}
	var s State
	if json.Unmarshal(raw, &s) != nil {
		return State{}, errors.New("не удалось прочитать ответ Vernier")
	}
	if s.Data.Rev < 1 {
		return State{}, errors.New("нет версии снимка Vernier")
	}
	s.DetailSupported = bytes.Contains(raw, []byte(`"binary_stale"`))
	s.FilterCriticalLinks()
	return s, nil
}

// FetchTaskDetail reads full single-task details from GET /api/tasks/{ref}.
func (c *Client) FetchTaskDetail(ctx context.Context, ref string) (TaskDetail, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return TaskDetail{}, ErrDetailNotFound
	}
	raw, err := c.fetchJSONBytes(ctx, "/api/tasks/"+url.PathEscape(trimmed), true)
	if err != nil {
		return TaskDetail{}, err
	}
	var out TaskDetail
	if json.Unmarshal(raw, &out) != nil || out.Rev < 1 || (out.Task.ID == "" && out.Task.Number < 1) {
		return TaskDetail{}, errors.New("не удалось прочитать ответ Vernier")
	}
	return out, nil
}

// FetchLetterDetail reads single-letter details from GET /api/letters/{id}.
func (c *Client) FetchLetterDetail(ctx context.Context, id int64) (LetterDetail, error) {
	if id < 1 {
		return LetterDetail{}, ErrDetailNotFound
	}
	raw, err := c.fetchJSONBytes(ctx, "/api/letters/"+strconv.FormatInt(id, 10), true)
	if err != nil {
		return LetterDetail{}, err
	}
	var out LetterDetail
	if json.Unmarshal(raw, &out) != nil || out.Rev < 1 || out.Letter.ID < 1 {
		return LetterDetail{}, errors.New("не удалось прочитать ответ Vernier")
	}
	return out, nil
}

// FetchReviewDetail reads single-review details from GET /api/reviews/{id}.
func (c *Client) FetchReviewDetail(ctx context.Context, id int64) (ReviewDetail, error) {
	if id < 1 {
		return ReviewDetail{}, ErrDetailNotFound
	}
	raw, err := c.fetchJSONBytes(ctx, "/api/reviews/"+strconv.FormatInt(id, 10), true)
	if err != nil {
		return ReviewDetail{}, err
	}
	var out ReviewDetail
	if json.Unmarshal(raw, &out) != nil || out.Rev < 1 || out.Review.ID < 1 {
		return ReviewDetail{}, errors.New("не удалось прочитать ответ Vernier")
	}
	return out, nil
}

// TaskNeedsSources reports whether any part in t references a pinned Desk source.
func TaskNeedsSources(t Task) bool {
	for _, p := range t.Parts {
		if p.Source > 0 {
			return true
		}
	}
	return false
}

// ReplaceOrAppendTask updates the matching task in s.Data.Tasks or appends it when absent.
func ReplaceOrAppendTask(s *State, t Task) {
	for i := range s.Data.Tasks {
		cur := s.Data.Tasks[i]
		if (t.ID != "" && cur.ID == t.ID) || (t.Number > 0 && cur.Number == t.Number) {
			s.Data.Tasks[i] = t
			return
		}
	}
	s.Data.Tasks = append(s.Data.Tasks, t)
}

// HydrateTask reads summary state and hydrates key via GET /api/tasks/{key} with 404 fallback.
func (c *Client) HydrateTask(ctx context.Context, key string, ensureSources bool) (State, Task, error) {
	s, err := c.ReadSummary(ctx)
	if err != nil {
		return State{}, Task{}, err
	}
	return c.HydrateTaskFromSummary(ctx, s, key, ensureSources)
}

// HydrateTaskFromSummary hydrates key against an already fetched summary snapshot.
func (c *Client) HydrateTaskFromSummary(ctx context.Context, s State, key string, ensureSources bool) (State, Task, error) {
	t, lookupErr := s.Lookup(key)
	if s.DetailSupported {
		detail, err := c.FetchTaskDetail(ctx, key)
		switch {
		case err == nil:
			if detail.Rev > s.Data.Rev {
				s.Data.Rev = detail.Rev
			}
			ReplaceOrAppendTask(&s, detail.Task)
			s.FilterCriticalLinks()
			if hydrated, lerr := s.Lookup(key); lerr == nil {
				t = hydrated
			} else {
				t = detail.Task
			}
			lookupErr = nil
		case errors.Is(err, ErrDetailNotFound):
			fullState, ferr := c.FetchState(ctx)
			if ferr != nil {
				return State{}, Task{}, ferr
			}
			fullTask, lerr := fullState.Lookup(key)
			if lerr != nil {
				return State{}, Task{}, lerr
			}
			return fullState, fullTask, nil
		default:
			return State{}, Task{}, err
		}
	}
	if lookupErr != nil {
		return State{}, Task{}, lookupErr
	}
	if ensureSources && TaskNeedsSources(t) && len(s.Data.Sources) == 0 {
		if withSources, err := c.FetchStateSummary(ctx, 0, true); err == nil {
			s.Data.Sources = withSources.Data.Sources
		}
	}
	return s, t, nil
}

// ReadTaskSummary reads summary state for commands that do not require bulky task artifacts.
// If key is absent (for example, closed), it falls back to GET /api/tasks/{key} and full /api/state.
func (c *Client) ReadTaskSummary(ctx context.Context, key string) (State, Task, error) {
	s, err := c.ReadSummary(ctx)
	if err != nil {
		return State{}, Task{}, err
	}
	if t, lerr := s.Lookup(key); lerr == nil {
		return s, t, nil
	}
	return c.HydrateTaskFromSummary(ctx, s, key, false)
}

func (c *Client) fetchJSONBytes(ctx context.Context, path string, notFoundSentinel bool) ([]byte, error) {
	res, err := c.DoDesk(ctx, http.MethodGet, path, nil, "")
	if err != nil {
		return nil, UnwrapProjectIsolationError(err)
	}
	defer res.Body.Close()
	if notFoundSentinel && res.StatusCode == http.StatusNotFound {
		return nil, ErrDetailNotFound
	}
	if res.StatusCode == http.StatusConflict {
		return nil, ErrStale
	}
	if res.StatusCode >= 500 {
		return nil, fmt.Errorf("%w: HTTP %d", ErrTemporary, res.StatusCode)
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: HTTP %d", path, res.StatusCode)
	}
	const limit = 64 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrTemporary, err)
	}
	if len(raw) > limit {
		return nil, errors.New("не удалось прочитать ответ Vernier")
	}
	return raw, nil
}
