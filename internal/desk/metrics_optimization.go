package desk

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen/metricsdb"
	"vernier/internal/desk/observability"
)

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

func (a *App) flushTelemetryEvents(ctx context.Context) {
	if a == nil || a.db == nil {
		return
	}
	fCtx, cancel := context.WithTimeout(ctx, telemetryFlushReadBudget)
	defer cancel()
	telemetryQueueForPool(a.db).flush(fCtx)
}

func (a *App) droppedTelemetryEvents() int64 {
	if a == nil || a.db == nil {
		return 0
	}
	if v, ok := appTelemetryQueues.Load(a.db); ok {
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
		return "", time.Time{}, problem("Некорректное окно window: используйте формат 24h, 7d, 30d или all")
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n <= 0 {
		return "", time.Time{}, problem("Некорректное значение window")
	}
	switch m[2] {
	case "h":
		if n > 8760 {
			return "", time.Time{}, problem("Окно window не должно превышать 8760h")
		}
		return w, now.UTC().Add(-time.Duration(n) * time.Hour), nil
	case "d":
		if n > 365 {
			return "", time.Time{}, problem("Окно window не должно превышать 365d")
		}
		return w, now.UTC().Add(-time.Duration(n) * 24 * time.Hour), nil
	default:
		return "", time.Time{}, problem("Некорректная единица window")
	}
}

func (a *App) ingestHarnessEvent(req HarnessEventIngestRequest) (HarnessEventIngestResponse, error) {
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if !telemetryKindPattern.MatchString(kind) {
		return HarnessEventIngestResponse{}, problem("Поле kind обязательно и должно соответствовать формату [a-z0-9._:-]")
	}
	if req.RunID < 0 || req.DispatchID < 0 || req.DurationMS < 0 || req.Bytes < 0 {
		return HarnessEventIngestResponse{}, problem("Числовые поля run_id, dispatch_id, duration_ms, bytes не могут быть отрицательными")
	}
	occurredAt := time.Now().UTC()
	if rawTS := strings.TrimSpace(req.OccurredAt); rawTS != "" {
		parsed, err := time.Parse(time.RFC3339Nano, rawTS)
		if err != nil {
			return HarnessEventIngestResponse{}, problem("Поле occurred_at должно быть в формате RFC3339")
		}
		occurredAt = parsed.UTC()
	}
	metaBytes := json.RawMessage(`{}`)
	if req.Meta != nil {
		encoded, err := json.Marshal(req.Meta)
		if err != nil {
			return HarnessEventIngestResponse{}, problem("Поле meta должно быть валидным JSON-объектом")
		}
		if len(encoded) > maxTelemetryMetaBytes {
			return HarnessEventIngestResponse{}, problem("Размер поля meta превышает 4 КиБ")
		}
		metaBytes = encoded
	}
	skillSHA := truncateMetricsField(req.SkillSHA, 64)
	if skillSHA == "" {
		skillSHA = currentSkillSHA()
	}
	projectKey := truncateMetricsField(req.ProjectKey, 128)
	if projectKey == "" && a != nil {
		projectKey = strings.TrimSpace(a.project)
	}
	params := metricsdb.MetricsInsertHarnessEventParams{
		OccurredAt:    occurredAt,
		ProjectKey:    projectKey,
		TaskKey:       truncateMetricsField(req.TaskKey, 64),
		PartKey:       truncateMetricsField(req.PartKey, 32),
		RunID:         req.RunID,
		DispatchID:    req.DispatchID,
		RunnerProfile: truncateMetricsField(req.RunnerProfile, 64),
		SkillSha:      skillSHA,
		Kind:          kind,
		Code:          truncateMetricsField(req.Code, 128),
		Target:        truncateMetricsField(req.Target, 256),
		DurationMs:    req.DurationMS,
		Bytes:         req.Bytes,
		IsFirstError:  req.IsFirstError,
		Column15:      metaBytes,
	}
	queued := false
	if a != nil && a.db != nil {
		queued = telemetryQueueForPool(a.db).enqueue(a.db, params)
	}
	return HarnessEventIngestResponse{
		Accepted:   true,
		Queued:     queued,
		Dropped:    !queued && a != nil && a.db != nil,
		SkillSHA:   skillSHA,
		OccurredAt: occurredAt.Format(time.RFC3339Nano),
	}, nil
}

func (a *App) buildOptimizationMetrics(ctx context.Context, windowRaw string) (observability.OptimizationMetricsResponse, error) {
	now := time.Now().UTC()
	windowLabel, since, err := parseMetricsWindow(windowRaw, now)
	if err != nil {
		return observability.OptimizationMetricsResponse{}, err
	}
	a.flushTelemetryEvents(ctx)
	return a.metricsReports().Optimization(ctx, windowLabel, since, now, currentSkillSHA())
}

// Keep the state query and the merge diagnostic vocabulary in Desk.
func (a *App) metricsReports() observability.Reports {
	if a == nil || a.db == nil {
		return observability.Reports{}
	}
	return observability.NewReports(a.db, a.readMetricsState, reportL4Codes())
}

func (a *App) readMetricsState(ctx context.Context) (json.RawMessage, error) {
	var raw json.RawMessage
	err := a.db.QueryRow(ctx, stateQuery).Scan(&raw)
	return raw, err
}

func reportL4Codes() observability.L4Codes {
	return observability.L4Codes{
		MissingCmd:  l4CodeMissingCmd,
		CheckFailed: l4CodeCheckFailed,
		DirtyEval:   l4CodeDirtyEval,
	}
}

func shortSkillSHA(sha string) string { return observability.ShortSkillSHA(sha) }

func truncateMetricsField(s string, maxLen int) string {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) <= maxLen {
		return trimmed
	}
	return trimmed[:maxLen]
}
