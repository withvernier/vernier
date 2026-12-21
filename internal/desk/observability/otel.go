package observability

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/dbgen/metricsdb"
)

const (
	otelGenAISchemaURL = "https://opentelemetry.io/schemas/1.37.0"
	otelExportRowLimit = 5000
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

// OTel merges run spans and harness events into the export timeline.
func (reports Reports) OTel(ctx context.Context, since time.Time, projectKey, curSHA string) ([]OTelGenAIRecord, error) {
	if reports.mq == nil {
		return []OTelGenAIRecord{}, nil
	}
	mq := reports.mq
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

	return otelRecords(telRows, evRows, projectKey, curSHA), nil
}

func otelRecords(telRows []metricsdb.MetricsListRunTelemetryWindowRow, evRows []metricsdb.HarnessEvent, projectKey, curSHA string) []OTelGenAIRecord {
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
	return out
}

func runTelemetryToOTelRecord(r metricsdb.MetricsListRunTelemetryWindowRow, projectKey, defaultSkillSHA string) OTelGenAIRecord {
	skillSHA := firstAttribute(r.SkillSha, defaultSkillSHA)
	provider := inferGenAIProvider(r.RunnerProfile, r.Model)
	status := "ok"
	if strings.EqualFold(r.Status, "failed") || strings.EqualFold(r.Status, "error") {
		status = "error"
	}
	attrs := map[string]any{
		"gen_ai.operation.name":                "invoke_agent",
		"gen_ai.provider.name":                 provider,
		"gen_ai.request.model":                 firstAttribute(r.Model, r.RunnerProfile, "unknown"),
		"gen_ai.agent.name":                    firstAttribute(r.RunnerProfile, r.Model, "unknown"),
		"gen_ai.usage.input_tokens":            r.TokensIn,
		"gen_ai.usage.output_tokens":           r.TokensOut,
		"gen_ai.usage.cache_read.input_tokens": r.CachedTokens,
		"gen_ai.usage.cost_usd":                RoundUSD(r.CostUsd),
		"vernier.task.key":                     r.TaskID,
		"vernier.part.key":                     r.Part,
		"vernier.run.id":                       r.RunID,
		"vernier.dispatch.id":                  r.DispatchID,
		"vernier.skill.sha256":                 skillSHA,
		"vernier.run.status":                   firstAttribute(r.Status, "completed"),
		"vernier.actor.kind":                   firstAttribute(r.ActorKind, "worker"),
		"vernier.telemetry.status":             firstAttribute(r.TelemetryStatus, "unknown"),
	}
	if r.CacheCreationTokens > 0 {
		attrs["gen_ai.usage.cache_creation.input_tokens"] = r.CacheCreationTokens
	}
	if r.ThinkingTokens > 0 {
		attrs["gen_ai.usage.thinking_tokens"] = r.ThinkingTokens
	}
	appendLedgerOTelAttributes(attrs, r.Ledger)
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
	skillSHA := firstAttribute(ev.SkillSha, defaultSkillSHA)
	proj := firstAttribute(ev.ProjectKey, projectKey)
	status := "ok"
	if ev.IsFirstError || strings.Contains(ev.Kind, "error") || strings.Contains(ev.Kind, "fail") || strings.Contains(ev.Kind, "block") {
		status = "error"
	}
	attrs := map[string]any{
		"gen_ai.operation.name":        "harness.event",
		"gen_ai.provider.name":         inferGenAIProvider(ev.RunnerProfile, ""),
		"gen_ai.agent.name":            firstAttribute(ev.RunnerProfile, "cli"),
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

func firstAttribute(values ...string) string {
	for _, value := range values {
		if v := strings.TrimSpace(value); v != "" {
			return v
		}
	}
	return ""
}

type otelLedgerPayload struct {
	SchemaVersion      int    `json:"schema_version"`
	Coverage           string `json:"coverage"`
	ToolCallsTotal     int    `json:"tool_calls_total"`
	ToolErrorsTotal    int    `json:"tool_errors_total"`
	FilesRead          int    `json:"files_read"`
	FilesWritten       int    `json:"files_written"`
	WriteOps           int    `json:"write_ops"`
	BlindEdits         *int   `json:"blind_edits"`
	DeniedActions      int    `json:"denied_actions"`
	TestRuns           int    `json:"test_runs"`
	TestRunsPassed     int    `json:"test_runs_passed"`
	TestRunsFailed     int    `json:"test_runs_failed"`
	EditFailLoops      int    `json:"edit_fail_loops"`
	EditsAfterLastTest int    `json:"edits_after_last_test"`
	MaxSameFileEdits   int    `json:"max_same_file_edits"`
	AutoCompactions    int    `json:"auto_compactions"`
	RotAborted         bool   `json:"rot_aborted"`
	Rot                struct {
		Level            string `json:"level"`
		Code             string `json:"code"`
		IdenticalLoops   int    `json:"identical_loops"`
		StepInputTokens  int64  `json:"step_input_tokens"`
		ContextWindowPct int    `json:"context_window_pct"`
	} `json:"rot"`
}

func appendLedgerOTelAttributes(attrs map[string]any, raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var ledger otelLedgerPayload
	if err := json.Unmarshal(raw, &ledger); err != nil {
		return
	}
	if ledger.SchemaVersion == 0 && ledger.Coverage == "" && ledger.ToolCallsTotal == 0 &&
		ledger.AutoCompactions == 0 && !ledger.RotAborted && ledger.Rot.Level == "" {
		return
	}
	attrs["vernier.ledger.coverage"] = firstAttribute(ledger.Coverage, "none")
	attrs["vernier.ledger.tool_calls_total"] = ledger.ToolCallsTotal
	attrs["vernier.ledger.tool_errors_total"] = ledger.ToolErrorsTotal
	attrs["vernier.ledger.files_read"] = ledger.FilesRead
	attrs["vernier.ledger.files_written"] = ledger.FilesWritten
	attrs["vernier.ledger.write_ops"] = ledger.WriteOps
	if ledger.BlindEdits != nil {
		attrs["vernier.ledger.blind_edits"] = *ledger.BlindEdits
	}
	attrs["vernier.ledger.denied_actions"] = ledger.DeniedActions
	attrs["vernier.ledger.test_runs"] = ledger.TestRuns
	attrs["vernier.ledger.test_runs_passed"] = ledger.TestRunsPassed
	attrs["vernier.ledger.test_runs_failed"] = ledger.TestRunsFailed
	attrs["vernier.ledger.edit_fail_loops"] = ledger.EditFailLoops
	attrs["vernier.ledger.edits_after_last_test"] = ledger.EditsAfterLastTest
	attrs["vernier.ledger.max_same_file_edits"] = ledger.MaxSameFileEdits
	if ledger.AutoCompactions > 0 {
		attrs["vernier.ledger.auto_compactions"] = ledger.AutoCompactions
	}
	attrs["vernier.rot.level"] = firstAttribute(ledger.Rot.Level, "none")
	if code := strings.TrimSpace(ledger.Rot.Code); code != "" {
		attrs["vernier.rot.code"] = code
	}
	if ledger.Rot.IdenticalLoops > 0 {
		attrs["vernier.rot.identical_loops"] = ledger.Rot.IdenticalLoops
	}
	if ledger.Rot.StepInputTokens > 0 {
		attrs["vernier.rot.step_input_tokens"] = ledger.Rot.StepInputTokens
	}
	if ledger.Rot.ContextWindowPct > 0 {
		attrs["vernier.rot.context_window_pct"] = ledger.Rot.ContextWindowPct
	}
	if ledger.RotAborted {
		attrs["vernier.rot.aborted"] = true
	}
}
