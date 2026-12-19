package desk

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"vernier/internal/desk/observability"
)

const otelNDJSONMediaType = "application/x-ndjson; charset=utf-8"

func (a *App) handleOTelMetricsExport(w http.ResponseWriter, r *http.Request) {
	windowRaw := r.URL.Query().Get("window")
	records, err := a.buildOTelGenAIRecords(r.Context(), windowRaw)
	if err != nil {
		writeSecurityError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	w.Header().Set("Content-Type", otelNDJSONMediaType)
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, rec := range records {
		_ = enc.Encode(rec)
	}
}

func (a *App) buildOTelGenAIRecords(ctx context.Context, windowRaw string) ([]observability.OTelGenAIRecord, error) {
	_, since, err := parseMetricsWindow(windowRaw, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	a.flushTelemetryEvents(ctx)
	if a == nil || a.db == nil {
		return []observability.OTelGenAIRecord{}, nil
	}
	return a.metricsReports().OTel(ctx, since, strings.TrimSpace(a.project), currentSkillSHA())
}
