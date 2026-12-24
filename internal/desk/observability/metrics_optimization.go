package observability

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen/metricsdb"
	"vernier/internal/desk/deskkit"
)

// HarnessEventIngestRequest is the payload for POST /api/telemetry/event.
type HarnessEventIngestRequest struct {
	OccurredAt    string         `json:"occurred_at,omitempty" doc:"Optional RFC3339 timestamp; defaults to server UTC now"`
	ProjectKey    string         `json:"project_key,omitempty" doc:"Optional project key; defaults to current desk project"`
	TaskKey       string         `json:"task_key,omitempty" doc:"Task key such as VRN-388"`
	PartKey       string         `json:"part_key,omitempty" doc:"Plan part key such as R1"`
	RunID         int64          `json:"run_id,omitempty" doc:"Optional work_run id"`
	DispatchID    int64          `json:"dispatch_id,omitempty" doc:"Optional coordinator_dispatch id"`
	RunnerProfile string         `json:"runner_profile,omitempty" doc:"Runner profile identifier (claude, agy, codex)"`
	SkillSHA      string         `json:"skill_sha,omitempty" doc:"SHA-256 of embedded skills/vernier tree; defaults to current"`
	Kind          string         `json:"kind" doc:"Event category: cli_error, cli_retry, hook_block, context_fetch, search_query, eval_run"`
	Code          string         `json:"code,omitempty" doc:"Rule ID or structured error code"`
	Target        string         `json:"target,omitempty" doc:"Target command, hook, or path"`
	DurationMS    int64          `json:"duration_ms,omitempty" doc:"Elapsed duration in milliseconds"`
	Bytes         int64          `json:"bytes,omitempty" doc:"Context/search payload volume in bytes"`
	IsFirstError  bool           `json:"is_first_error,omitempty" doc:"Marks root-cause error in a failure cascade"`
	Meta          map[string]any `json:"meta,omitempty" doc:"Optional structured metadata object (<= 4 KiB)"`
}

// HarnessEventIngestResponse acknowledges non-blocking telemetry event ingest.
type HarnessEventIngestResponse struct {
	Accepted   bool   `json:"accepted"`
	Queued     bool   `json:"queued"`
	Dropped    bool   `json:"dropped,omitempty"`
	SkillSHA   string `json:"skill_sha"`
	OccurredAt string `json:"occurred_at"`
}

// Metrics binds the reporting queries and skill lookup to one Desk project.
type Metrics struct {
	DB       *pgxpool.Pool
	Project  string
	SkillSHA func() string
	Reports  Reports
}

const (
	defaultMetricsWindow     = "7d"
	maxTelemetryQueueSize    = 512
	maxTelemetryDrainBatch   = 32
	maxTelemetryMetaBytes    = 4096
	telemetryWriteTimeout    = 2 * time.Second
	telemetryFlushReadBudget = 500 * time.Millisecond
)

var (
	telemetryKindPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._:-]{0,63}$`)
	metricsWindowPattern = regexp.MustCompile(`^([1-9][0-9]{0,3})([hd])$`)
	appTelemetryQueues   sync.Map // *pgxpool.Pool -> *telemetryIngestQueue
)

type telemetryIngestQueue struct {
	mu       sync.Mutex
	buf      []metricsdb.MetricsInsertHarnessEventParams
	draining bool
	idle     chan struct{}
	dropped  atomic.Int64
}

func telemetryQueueForPool(pool *pgxpool.Pool) *telemetryIngestQueue {
	if pool == nil {
		return nil
	}
	if v, ok := appTelemetryQueues.Load(pool); ok {
		return v.(*telemetryIngestQueue)
	}
	q := &telemetryIngestQueue{}
	actual, _ := appTelemetryQueues.LoadOrStore(pool, q)
	return actual.(*telemetryIngestQueue)
}

func (q *telemetryIngestQueue) enqueue(pool *pgxpool.Pool, params metricsdb.MetricsInsertHarnessEventParams) bool {
	if q == nil || pool == nil {
		return false
	}
	q.mu.Lock()
	if len(q.buf) >= maxTelemetryQueueSize {
		q.mu.Unlock()
		q.dropped.Add(1)
		return false
	}
	q.buf = append(q.buf, params)
	if !q.draining {
		q.draining = true
		q.idle = make(chan struct{})
		go q.drain(pool)
	}
	q.mu.Unlock()
	return true
}

func (q *telemetryIngestQueue) drain(pool *pgxpool.Pool) {
	for {
		q.mu.Lock()
		if len(q.buf) == 0 {
			q.draining = false
			close(q.idle)
			q.mu.Unlock()
			return
		}
		n := min(len(q.buf), maxTelemetryDrainBatch)
		batch := make([]metricsdb.MetricsInsertHarnessEventParams, n)
		copy(batch, q.buf[:n])
		q.buf = q.buf[n:]
		q.mu.Unlock()

		mq := metricsdb.New(pool)
		for _, item := range batch {
			ctx, cancel := context.WithTimeout(context.Background(), telemetryWriteTimeout)
			_, _ = mq.MetricsInsertHarnessEvent(ctx, item)
			cancel()
		}
	}
}

func (q *telemetryIngestQueue) flush(ctx context.Context) {
	if q == nil {
		return
	}
	q.mu.Lock()
	if !q.draining && len(q.buf) == 0 {
		q.mu.Unlock()
		return
	}
	ch := q.idle
	q.mu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-ch:
	case <-ctx.Done():
	}
}

func (a *Metrics) Flush(ctx context.Context) {
	if a == nil || a.DB == nil {
		return
	}
	fCtx, cancel := context.WithTimeout(ctx, telemetryFlushReadBudget)
	defer cancel()
	telemetryQueueForPool(a.DB).flush(fCtx)
}

func (a *Metrics) droppedTelemetryEvents() int64 {
	if a == nil || a.DB == nil {
		return 0
	}
	if v, ok := appTelemetryQueues.Load(a.DB); ok {
		return v.(*telemetryIngestQueue).dropped.Load()
	}
	return 0
}

func parseMetricsWindow(raw string, now time.Time) (string, time.Time, error) {
	w := strings.ToLower(strings.TrimSpace(raw))
	if w == "" {
		w = defaultMetricsWindow
	}
	if w == "all" {
		return "all", time.Unix(0, 0).UTC(), nil
	}
	m := metricsWindowPattern.FindStringSubmatch(w)
	if m == nil {
		return "", time.Time{}, deskkit.Problem("Некорректное окно window: используйте формат 24h, 7d, 30d или all")
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n <= 0 {
		return "", time.Time{}, deskkit.Problem("Некорректное значение window")
	}
	switch m[2] {
	case "h":
		if n > 8760 {
			return "", time.Time{}, deskkit.Problem("Окно window не должно превышать 8760h")
		}
		return w, now.UTC().Add(-time.Duration(n) * time.Hour), nil
	case "d":
		if n > 365 {
			return "", time.Time{}, deskkit.Problem("Окно window не должно превышать 365d")
		}
		return w, now.UTC().Add(-time.Duration(n) * 24 * time.Hour), nil
	default:
		return "", time.Time{}, deskkit.Problem("Некорректная единица window")
	}
}

func (a *Metrics) Ingest(req HarnessEventIngestRequest) (HarnessEventIngestResponse, error) {
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if !telemetryKindPattern.MatchString(kind) {
		return HarnessEventIngestResponse{}, deskkit.Problem("Поле kind обязательно и должно соответствовать формату [a-z0-9._:-]")
	}
	if req.RunID < 0 || req.DispatchID < 0 || req.DurationMS < 0 || req.Bytes < 0 {
		return HarnessEventIngestResponse{}, deskkit.Problem("Числовые поля run_id, dispatch_id, duration_ms, bytes не могут быть отрицательными")
	}
	occurredAt := time.Now().UTC()
	if rawTS := strings.TrimSpace(req.OccurredAt); rawTS != "" {
		parsed, err := time.Parse(time.RFC3339Nano, rawTS)
		if err != nil {
			return HarnessEventIngestResponse{}, deskkit.Problem("Поле occurred_at должно быть в формате RFC3339")
		}
		occurredAt = parsed.UTC()
	}
	metaBytes := json.RawMessage(`{}`)
	if req.Meta != nil {
		encoded, err := json.Marshal(req.Meta)
		if err != nil {
			return HarnessEventIngestResponse{}, deskkit.Problem("Поле meta должно быть валидным JSON-объектом")
		}
		if len(encoded) > maxTelemetryMetaBytes {
			return HarnessEventIngestResponse{}, deskkit.Problem("Размер поля meta превышает 4 КиБ")
		}
		metaBytes = encoded
	}
	skillSHA := TruncateField(req.SkillSHA, 64)
	if skillSHA == "" {
		skillSHA = a.SkillSHA()
	}
	projectKey := TruncateField(req.ProjectKey, 128)
	if projectKey == "" && a != nil {
		projectKey = strings.TrimSpace(a.Project)
	}
	params := metricsdb.MetricsInsertHarnessEventParams{
		OccurredAt:    occurredAt,
		ProjectKey:    projectKey,
		TaskKey:       TruncateField(req.TaskKey, 64),
		PartKey:       TruncateField(req.PartKey, 32),
		RunID:         req.RunID,
		DispatchID:    req.DispatchID,
		RunnerProfile: TruncateField(req.RunnerProfile, 64),
		SkillSha:      skillSHA,
		Kind:          kind,
		Code:          TruncateField(req.Code, 128),
		Target:        TruncateField(req.Target, 256),
		DurationMs:    req.DurationMS,
		Bytes:         req.Bytes,
		IsFirstError:  req.IsFirstError,
		Column15:      metaBytes,
	}
	queued := false
	if a != nil && a.DB != nil {
		queued = telemetryQueueForPool(a.DB).enqueue(a.DB, params)
	}
	return HarnessEventIngestResponse{
		Accepted:   true,
		Queued:     queued,
		Dropped:    !queued && a != nil && a.DB != nil,
		SkillSHA:   skillSHA,
		OccurredAt: occurredAt.Format(time.RFC3339Nano),
	}, nil
}

func (a *Metrics) Optimization(ctx context.Context, windowRaw string) (OptimizationMetricsResponse, error) {
	now := time.Now().UTC()
	windowLabel, since, err := parseMetricsWindow(windowRaw, now)
	if err != nil {
		return OptimizationMetricsResponse{}, err
	}
	a.Flush(ctx)
	resp, err := a.Reports.Optimization(ctx, windowLabel, since, now, a.SkillSHA())
	if err != nil {
		return OptimizationMetricsResponse{}, err
	}
	resp.FrictionSummary.ExternalBySource, err = a.loadExternalFriction(ctx, since, now)
	if err != nil {
		return OptimizationMetricsResponse{}, err
	}
	return resp, nil
}

func TruncateField(s string, maxLen int) string {
	trimmed := strings.TrimSpace(s)
	if maxLen <= 0 {
		return ""
	}
	if len(trimmed) <= maxLen {
		return trimmed
	}
	n := 0
	for n < len(trimmed) {
		_, size := utf8.DecodeRuneInString(trimmed[n:])
		if n+size > maxLen {
			break
		}
		n += size
	}
	return trimmed[:n]
}
