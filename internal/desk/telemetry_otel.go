package desk

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/dbgen/metricsdb"
)

const (
	otelGenAISchemaURL   = "https://opentelemetry.io/schemas/1.37.0"
	otelExportRowLimit   = 5000
	otelNDJSONMediaType  = "application/x-ndjson; charset=utf-8"
)

// OTelGenAIRecord represents a single OpenTelemetry GenAI Semantic Conventions JSONL entry.
type OTelGenAIRecord struct {
	SchemaURL  string         `json:"schema_url"`
	RecordType string         `json:"record_type"`
	Name       string         `json:"name"`
	Timestamp  string         `json:"timestamp"`
	DurationMS int64          `json:"duration_ms,omitempty"`
	Status     string         `json:"status"`
	Resource   map[string]any `json:"resource"`
	Attributes map[string]any `json:"attributes"`
}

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

func (a *App) buildOTelGenAIRecords(ctx context.Context, windowRaw string) ([]OTelGenAIRecord, error) {
	_, since, err := parseMetricsWindow(windowRaw, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	a.flushTelemetryEvents(ctx)
	if a == nil || a.db == nil {
		return []OTelGenAIRecord{}, nil
	}
	mq := metricsdb.New(a.db)
	telRows, err := mq.MetricsListRunTelemetryWindow(ctx, metricsdb.MetricsListRunTelemetryWindowParams{
		Since:    since,
		RowLimit: otelExportRowLimit,
	})
	if err != nil {
		return nil, err
	}
	evRows, err := mq.MetricsListHarnessEventsWindow(ctx, metricsdb.MetricsListHarnessEventsWindowParams{
		Since:    since,
		RowLimit: otelExportRowLimit,
	})
	if err != nil {
		return nil, err
	}

	curSHA := currentSkillSHA()
	projectKey := strings.TrimSpace(a.project)
	type stamped struct {
		ts  time.Time
		rec OTelGenAIRecord
	}
	items := make([]stamped, 0, len(telRows)+len(evRows))
	for _, r := range telRows {
		items = append(items, stamped{
			ts:  r.CreatedAt.UTC(),
			rec: runTelemetryToOTelRecord(r, projectKey, curSHA),
		})
	}
	for _, ev := range evRows {
		items = append(items, stamped{
			ts:  ev.OccurredAt.UTC(),
			rec: harnessEventToOTelRecord(ev, projectKey, curSHA),
		})
	}
	slices.SortFunc(items, func(a, b stamped) int {
		if a.ts.Before(b.ts) {
			return -1
		}
		if a.ts.After(b.ts) {
			return 1
		}
		return strings.Compare(a.rec.Name, b.rec.Name)
	})
	out := make([]OTelGenAIRecord, len(items))
	for i, it := range items {
		out[i] = it.rec
	}
	return out, nil
}

func runTelemetryToOTelRecord(r metricsdb.MetricsListRunTelemetryWindowRow, projectKey, defaultSkillSHA string) OTelGenAIRecord {
	skillSHA := firstNonEmptyString(r.SkillSha, defaultSkillSHA)
	provider := inferGenAIProvider(r.RunnerProfile, r.Model)
	status := "ok"
	if strings.EqualFold(r.Status, "failed") || strings.EqualFold(r.Status, "error") {
		status = "error"
	}
	attrs := map[string]any{
		"gen_ai.operation.name":                  "invoke_agent",
		"gen_ai.provider.name":                   provider,
		"gen_ai.request.model":                   firstNonEmptyString(r.Model, r.RunnerProfile, "unknown"),
		"gen_ai.agent.name":                      firstNonEmptyString(r.RunnerProfile, r.Model, "unknown"),
		"gen_ai.usage.input_tokens":              r.TokensIn,
		"gen_ai.usage.output_tokens":             r.TokensOut,
		"gen_ai.usage.cache_read.input_tokens":   r.CachedTokens,
		"gen_ai.usage.cost_usd":                  roundUSD(r.CostUsd),
		"vernier.task.key":                       r.TaskID,
		"vernier.part.key":                       r.Part,
		"vernier.run.id":                         r.RunID,
		"vernier.dispatch.id":                    r.DispatchID,
		"vernier.skill.sha256":                   skillSHA,
		"vernier.run.status":                     firstNonEmptyString(r.Status, "completed"),
	}
	if r.CacheCreationTokens > 0 {
		attrs["gen_ai.usage.cache_creation.input_tokens"] = r.CacheCreationTokens
	}
	return OTelGenAIRecord{
		SchemaURL:  otelGenAISchemaURL,
		RecordType: "span",
		Name:       "gen_ai.invoke_agent",
		Timestamp:  r.CreatedAt.UTC().Format(time.RFC3339Nano),
		DurationMS: r.DurationMs,
		Status:     status,
		Resource: map[string]any{
			"service.name":         "vernier",
			"vernier.project":      projectKey,
			"vernier.skill.sha256": skillSHA,
		},
		Attributes: attrs,
	}
}

func harnessEventToOTelRecord(ev metricsdb.HarnessEvent, projectKey, defaultSkillSHA string) OTelGenAIRecord {
	skillSHA := firstNonEmptyString(ev.SkillSha, defaultSkillSHA)
	proj := firstNonEmptyString(ev.ProjectKey, projectKey)
	status := "ok"
	if ev.IsFirstError || strings.Contains(ev.Kind, "error") || strings.Contains(ev.Kind, "fail") || strings.Contains(ev.Kind, "block") {
		status = "error"
	}
	attrs := map[string]any{
		"gen_ai.operation.name":        "harness.event",
		"gen_ai.provider.name":         inferGenAIProvider(ev.RunnerProfile, ""),
		"gen_ai.agent.name":            firstNonEmptyString(ev.RunnerProfile, "cli"),
		"vernier.event.kind":           ev.Kind,
		"vernier.event.code":           ev.Code,
		"vernier.event.target":         ev.Target,
		"vernier.event.bytes":          ev.Bytes,
		"vernier.event.is_first_error": ev.IsFirstError,
		"vernier.task.key":             ev.TaskKey,
		"vernier.part.key":             ev.PartKey,
		"vernier.run.id":               ev.RunID,
		"vernier.dispatch.id":          ev.DispatchID,
		"vernier.skill.sha256":         skillSHA,
	}
	return OTelGenAIRecord{
		SchemaURL:  otelGenAISchemaURL,
		RecordType: "event",
		Name:       "vernier.harness." + ev.Kind,
		Timestamp:  ev.OccurredAt.UTC().Format(time.RFC3339Nano),
		DurationMS: ev.DurationMs,
		Status:     status,
		Resource: map[string]any{
			"service.name":         "vernier",
			"vernier.project":      proj,
			"vernier.skill.sha256": skillSHA,
		},
		Attributes: attrs,
	}
}

func inferGenAIProvider(profile, model string) string {
	combined := strings.ToLower(strings.TrimSpace(profile + " " + model))
	switch {
	case strings.Contains(combined, "claude") || strings.Contains(combined, "anthropic"):
		return "anthropic"
	case strings.Contains(combined, "codex") || strings.Contains(combined, "gpt") || strings.Contains(combined, "openai"):
		return "openai"
	case strings.Contains(combined, "agy") || strings.Contains(combined, "gemini") || strings.Contains(combined, "google"):
		return "google"
	default:
		if p := strings.ToLower(strings.TrimSpace(profile)); p != "" {
			return p
		}
		return "unknown"
	}
}
