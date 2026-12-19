package observability

import (
	"context"
	"net/http"
)

const prometheusContentType = "text/plain; version=0.0.4; charset=utf-8"

func (a *Metrics) HandlePrometheus(w http.ResponseWriter, r *http.Request) {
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

func (a *Metrics) renderPrometheusMetrics(ctx context.Context) ([]byte, error) {
	a.Flush(ctx)

	snapshot, err := a.Reports.Prometheus(ctx, a.SkillSHA())
	if err != nil {
		return nil, err
	}
	snapshot.Dropped = a.droppedTelemetryEvents()
	return snapshot.Render(), nil
}
