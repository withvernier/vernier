package desk

import (
	"context"
	"net/http"
	"time"

	"vernier/internal/desk/dbgen/metricsdb"
	"vernier/internal/desk/observability"
)

const prometheusContentType = "text/plain; version=0.0.4; charset=utf-8"

func (a *App) handlePrometheusMetrics(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		http.Error(w, "cross-site /metrics access forbidden", http.StatusForbidden)
		return
	}
	body, err := a.renderPrometheusMetrics(r.Context())
	if err != nil {
		http.Error(w, "metrics render failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", prometheusContentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func (a *App) renderPrometheusMetrics(ctx context.Context) ([]byte, error) {
	a.flushTelemetryEvents(ctx)

	snapshot := observability.PrometheusSnapshot{SkillSHA: shortSkillSHA(currentSkillSHA())}
	if a != nil && a.db != nil {
		mq := metricsdb.New(a.db)
		since7d := time.Now().UTC().Add(-7 * 24 * time.Hour)
		var err error
		if snapshot.Dispatches, err = mq.MetricsPromDispatchesTotal(ctx); err != nil {
			return nil, err
		}
		if snapshot.Active, err = mq.MetricsPromDispatchesActive(ctx); err != nil {
			return nil, err
		}
		if snapshot.Tokens, err = mq.MetricsPromTokensTotal(ctx); err != nil {
			return nil, err
		}
		if snapshot.Friction, err = mq.MetricsPromFrictionTotal(ctx); err != nil {
			return nil, err
		}
		fpy, err := loadFirstPassYield(ctx, mq, since7d)
		if err != nil {
			return nil, err
		}
		cycle, err := loadCycleTimeBreakdown(ctx, mq, since7d)
		if err != nil {
			return nil, err
		}
		snapshot.FirstPassYieldPct = fpy.FirstPassYieldPct
		snapshot.QueueMS = cycle.Queue.AvgMS
		snapshot.AgentMS = cycle.Agent.AvgMS
		snapshot.EvalMS = cycle.Eval.AvgMS
		snapshot.HumanMS = cycle.Human.AvgMS
	}
	snapshot.Dropped = a.droppedTelemetryEvents()
	return snapshot.Render(), nil
}
