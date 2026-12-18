package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen/metricsdb"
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

func (a *App) buildOptimizationMetrics(ctx context.Context, windowRaw string) (OptimizationMetricsResponse, error) {
	now := time.Now().UTC()
	windowLabel, since, err := parseMetricsWindow(windowRaw, now)
	if err != nil {
		return OptimizationMetricsResponse{}, err
	}
	a.flushTelemetryEvents(ctx)
	curSHA := currentSkillSHA()
	resp := OptimizationMetricsResponse{
		Window:            windowLabel,
		From:              since.Format(time.RFC3339),
		To:                now.Format(time.RFC3339),
		CurrentSkillSHA:   curSHA,
		GeneratedAt:       now.Format(time.RFC3339),
		RunnerEconomics:   []RunnerEconomicsRow{},
		TopFriction:       []FrictionRow{},
		TopPathContention: []PathContentionRow{},
		SkillVersions:     []SkillVersionRow{},
	}
	if a == nil || a.db == nil {
		return resp, nil
	}
	mq := metricsdb.New(a.db)
	if resp.FirstPassYield, err = loadFirstPassYield(ctx, mq, since); err != nil {
		return OptimizationMetricsResponse{}, err
	}
	if resp.CycleTime, err = loadCycleTimeBreakdown(ctx, mq, since); err != nil {
		return OptimizationMetricsResponse{}, err
	}
	if resp.RunnerEconomics, err = loadRunnerEconomics(ctx, mq, since); err != nil {
		return OptimizationMetricsResponse{}, err
	}
	if resp.FrictionSummary, resp.TopFriction, err = loadFrictionStats(ctx, mq, since); err != nil {
		return OptimizationMetricsResponse{}, err
	}
	if resp.TopPathContention, err = loadPathContention(ctx, mq, since); err != nil {
		return OptimizationMetricsResponse{}, err
	}
	if resp.SkillVersions, err = loadSkillVersionComparison(ctx, mq, since, curSHA); err != nil {
		return OptimizationMetricsResponse{}, err
	}
	if resp.ReturnCodes, resp.StageLatencies, err = a.loadDeskReturnAndStageStats(ctx, since); err != nil {
		return OptimizationMetricsResponse{}, err
	}
	return resp, nil
}

func loadFirstPassYield(ctx context.Context, mq *metricsdb.Queries, since time.Time) (FirstPassYieldStats, error) {
	fpy, err := mq.MetricsFirstPassYieldWindow(ctx, since)
	if err != nil {
		return FirstPassYieldStats{}, err
	}
	disp, err := mq.MetricsDispatchSummaryWindow(ctx, since)
	if err != nil {
		return FirstPassYieldStats{}, err
	}
	out := FirstPassYieldStats{
		TotalPartsDecided:  fpy.TotalPartsDecided,
		FirstPassApproved:  fpy.FirstPassApproved,
		ReturnedFirstPass:  fpy.ReturnedFirstPass,
		FirstPassYieldPct:  pctRatio(fpy.FirstPassApproved, fpy.TotalPartsDecided),
		DispatchesTotal:    disp.Total,
		DispatchesComplete: disp.Completed,
		DispatchesFailed:   disp.Failed,
		DispatchesActive:   disp.Active,
		DispatchSuccessPct: pctRatio(disp.Completed, disp.Completed+disp.Failed),
	}
	return out, nil
}

func loadCycleTimeBreakdown(ctx context.Context, mq *metricsdb.Queries, since time.Time) (CycleTimeBreakdown, error) {
	qRow, err := mq.MetricsCycleTimeQueueWindow(ctx, since)
	if err != nil {
		return CycleTimeBreakdown{}, err
	}
	aRow, err := mq.MetricsCycleTimeAgentWindow(ctx, since)
	if err != nil {
		return CycleTimeBreakdown{}, err
	}
	eRow, err := mq.MetricsCycleTimeEvalWindow(ctx, since)
	if err != nil {
		return CycleTimeBreakdown{}, err
	}
	hRow, err := mq.MetricsCycleTimeHumanWindow(ctx, since)
	if err != nil {
		return CycleTimeBreakdown{}, err
	}
	out := CycleTimeBreakdown{
		Queue: CycleTimePhaseStats{Samples: qRow.Samples, AvgMS: qRow.AvgMs, P50MS: qRow.P50Ms, P95MS: qRow.P95Ms},
		Agent: CycleTimePhaseStats{Samples: aRow.Samples, AvgMS: aRow.AvgMs, P50MS: aRow.P50Ms, P95MS: aRow.P95Ms},
		Eval:  CycleTimePhaseStats{Samples: eRow.Samples, AvgMS: eRow.AvgMs, P50MS: eRow.P50Ms, P95MS: eRow.P95Ms},
		Human: CycleTimePhaseStats{Samples: hRow.Samples, AvgMS: hRow.AvgMs, P50MS: hRow.P50Ms, P95MS: hRow.P95Ms},
	}
	out.TotalAvgMS = out.Queue.AvgMS + out.Agent.AvgMS + out.Eval.AvgMS + out.Human.AvgMS
	return out, nil
}

func loadRunnerEconomics(ctx context.Context, mq *metricsdb.Queries, since time.Time) ([]RunnerEconomicsRow, error) {
	telRows, err := mq.MetricsTelemetryByProfileWindow(ctx, since)
	if err != nil {
		return nil, err
	}
	dispRows, err := mq.MetricsDispatchesByProfileWindow(ctx, since)
	if err != nil {
		return nil, err
	}
	byProfile := make(map[string]*RunnerEconomicsRow)
	ensure := func(name string) *RunnerEconomicsRow {
		if r, ok := byProfile[name]; ok {
			return r
		}
		r := &RunnerEconomicsRow{RunnerProfile: name}
		byProfile[name] = r
		return r
	}
	for _, t := range telRows {
		r := ensure(t.RunnerProfile)
		r.Runs = t.Runs
		r.TokensIn = t.TokensIn
		r.TokensOut = t.TokensOut
		r.CachedTokens = t.CachedTokens
		r.CostUSD = roundUSD(t.CostUsd)
		r.AvgDurationMS = t.AvgDurationMs
	}
	for _, d := range dispRows {
		r := ensure(d.RunnerProfile)
		if r.Runs == 0 {
			r.Runs = d.Total
		}
		r.Completed = d.Completed
		r.Failed = d.Failed
	}
	out := make([]RunnerEconomicsRow, 0, len(byProfile))
	for _, r := range byProfile {
		denom := max(r.TokensIn, r.CachedTokens)
		r.CacheHitRatioPct = pctRatio(r.CachedTokens, denom)
		if r.Completed > 0 && r.CostUSD > 0 {
			r.CostPerCompletedUSD = roundUSD(r.CostUSD / float64(r.Completed))
		}
		out = append(out, *r)
	}
	slices.SortFunc(out, func(a, b RunnerEconomicsRow) int {
		if a.CostUSD != b.CostUSD {
			if a.CostUSD > b.CostUSD {
				return -1
			}
			return 1
		}
		if a.Runs != b.Runs {
			if a.Runs > b.Runs {
				return -1
			}
			return 1
		}
		return strings.Compare(a.RunnerProfile, b.RunnerProfile)
	})
	return out, nil
}

func loadFrictionStats(ctx context.Context, mq *metricsdb.Queries, since time.Time) (FrictionSummary, []FrictionRow, error) {
	sumRow, err := mq.MetricsFrictionSummaryWindow(ctx, since)
	if err != nil {
		return FrictionSummary{}, nil, err
	}
	topRows, err := mq.MetricsTopFrictionWindow(ctx, since)
	if err != nil {
		return FrictionSummary{}, nil, err
	}
	summary := FrictionSummary{
		TotalEvents:       sumRow.TotalEvents,
		FirstErrorEvents:  sumRow.FirstErrorEvents,
		ContextBytesTotal: sumRow.ContextBytesTotal,
	}
	top := make([]FrictionRow, 0, len(topRows))
	for _, r := range topRows {
		top = append(top, FrictionRow{
			Kind:             r.Kind,
			Code:             r.Code,
			Target:           r.Target,
			Events:           r.Events,
			FirstErrorEvents: r.FirstErrorEvents,
			AvgDurationMS:    r.AvgDurationMs,
			TotalBytes:       r.TotalBytes,
		})
	}
	return summary, top, nil
}

func loadPathContention(ctx context.Context, mq *metricsdb.Queries, since time.Time) ([]PathContentionRow, error) {
	rows, err := mq.MetricsTopPathContentionWindow(ctx, since)
	if err != nil {
		return nil, err
	}
	out := make([]PathContentionRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, PathContentionRow{
			Path:             r.Path,
			Dispatches:       r.Dispatches,
			Tasks:            r.Tasks,
			FailedDispatches: r.FailedDispatches,
		})
	}
	return out, nil
}

func loadSkillVersionComparison(ctx context.Context, mq *metricsdb.Queries, since time.Time, curSHA string) ([]SkillVersionRow, error) {
	dispRows, err := mq.MetricsSkillVersionDispatchesWindow(ctx, since)
	if err != nil {
		return nil, err
	}
	telRows, err := mq.MetricsSkillVersionTelemetryWindow(ctx, since)
	if err != nil {
		return nil, err
	}
	frRows, err := mq.MetricsSkillVersionFrictionWindow(ctx, since)
	if err != nil {
		return nil, err
	}
	type acc struct {
		row      SkillVersionRow
		lastSeen time.Time
	}
	bySHA := make(map[string]*acc)
	ensure := func(sha string, ts time.Time) *acc {
		entry, ok := bySHA[sha]
		if !ok {
			entry = &acc{
				row: SkillVersionRow{
					SkillSHA:      sha,
					SkillSHAShort: shortSkillSHA(sha),
					IsCurrent:     curSHA != "" && sha == curSHA,
				},
			}
			bySHA[sha] = entry
		}
		if ts.After(entry.lastSeen) {
			entry.lastSeen = ts
		}
		return entry
	}
	for _, d := range dispRows {
		e := ensure(d.SkillSha, d.LastSeenAt)
		e.row.Dispatches = d.Dispatches
		e.row.Completed = d.Completed
		e.row.Failed = d.Failed
	}
	for _, t := range telRows {
		e := ensure(t.SkillSha, t.LastSeenAt)
		e.row.Runs = t.Runs
		e.row.TokensIn = t.TokensIn
		e.row.TokensOut = t.TokensOut
		e.row.CachedTokens = t.CachedTokens
		e.row.CostUSD = roundUSD(t.CostUsd)
		e.row.AvgDurationMS = t.AvgDurationMs
	}
	for _, f := range frRows {
		e := ensure(f.SkillSha, f.LastSeenAt)
		e.row.FrictionEvents = f.FrictionEvents
		e.row.FirstErrorEvents = f.FirstErrorEvents
	}
	out := make([]SkillVersionRow, 0, len(bySHA))
	for _, e := range bySHA {
		e.row.SuccessRatePct = pctRatio(e.row.Completed, e.row.Completed+e.row.Failed)
		if !e.lastSeen.IsZero() {
			e.row.LastSeenAt = e.lastSeen.UTC().Format(time.RFC3339)
		}
		out = append(out, e.row)
	}
	slices.SortFunc(out, func(a, b SkillVersionRow) int {
		if a.IsCurrent != b.IsCurrent {
			if a.IsCurrent {
				return -1
			}
			return 1
		}
		if a.LastSeenAt != b.LastSeenAt {
			return strings.Compare(b.LastSeenAt, a.LastSeenAt)
		}
		return strings.Compare(a.SkillSHA, b.SkillSHA)
	})
	return out, nil
}

func shortSkillSHA(sha string) string {
	s := strings.TrimSpace(sha)
	if len(s) <= 12 {
		return s
	}
	return s[:12]
}

func truncateMetricsField(s string, maxLen int) string {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) <= maxLen {
		return trimmed
	}
	return trimmed[:maxLen]
}

func pctRatio(num, denom int64) float64 {
	if denom <= 0 || num <= 0 {
		return 0
	}
	v := (float64(num) / float64(denom)) * 100.0
	if v > 100 {
		v = 100
	}
	return math.Round(v*100) / 100
}

func formatMetricFloat(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "0"
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func formatMetricSeconds(ms int64) string {
	if ms <= 0 {
		return "0"
	}
	return fmt.Sprintf("%.6f", float64(ms)/1000.0)
}
