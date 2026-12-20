package desk

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/observability"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/orchestration/reports"
)

func registerMetricsFeatureRoutes(reg *RouteRegistry) {
	reg.MustRegisterAPI("optimization-metrics", func(api huma.API, a *App) { reportsFor(a).RegisterMetrics(api) })
	reg.MustRegisterMux("optimization-metrics-otel", func(mux *http.ServeMux, a *App) { mux.HandleFunc("GET /api/metrics/otel", reportsFor(a).ExportOTel) })
	reg.MustRegisterMux("agent-friction", func(mux *http.ServeMux, a *App) {
		metrics := reportsFor(a).Metrics
		handler := &observability.FrictionHandler{
			Metrics:    metrics,
			CheckTaint: (reports.Friction{ResolveTask: coordination.ResolveChiefTaskID, DB: metrics.DB}).CheckTaint,
			Publish:    a.stream.Publish,
		}
		mux.HandleFunc("POST /api/agent/friction", handler.Submit)
		mux.HandleFunc("GET /api/agent/friction", handler.List)
		mux.HandleFunc("GET /api/coordinator/friction", handler.List)
	})
}

type HarnessEventIngestRequest = observability.HarnessEventIngestRequest
type HarnessEventIngestResponse = observability.HarnessEventIngestResponse

func readState(a *App) func(context.Context) (json.RawMessage, error) {
	return func(ctx context.Context) (json.RawMessage, error) {
		var raw json.RawMessage
		err := a.db.QueryRow(ctx, stateQuery).Scan(&raw)
		return raw, err
	}
}

func readSummaryState(a *App) func(context.Context, int, bool) (json.RawMessage, error) {
	return func(ctx context.Context, closedLimit int, includeSources bool) (json.RawMessage, error) {
		var raw json.RawMessage
		err := a.db.QueryRow(ctx, stateSummaryQuery, closedLimit, includeSources).Scan(&raw)
		return raw, err
	}
}

func reportL4Codes() observability.L4Codes {
	return observability.L4Codes{
		MissingCmd:  l4CodeMissingCmd,
		CheckFailed: l4CodeCheckFailed,
		DirtyEval:   l4CodeDirtyEval,
	}
}

func reportsFor(a *App) reports.Service {
	if a == nil {
		return reports.New(nil, "", nil, reportL4Codes(), currentSkillSHA)
	}
	return reports.New(a.db, a.project, readState(a), reportL4Codes(), currentSkillSHA)
}

// Preserve the Desk API for callers of the friction endpoints.
const (
	FrictionStatusOpen     = observability.FrictionStatusOpen
	FrictionStatusTriaged  = observability.FrictionStatusTriaged
	FrictionStatusResolved = observability.FrictionStatusResolved
	FrictionStatusWontFix  = observability.FrictionStatusWontFix
	FrictionCorroborated   = observability.FrictionCorroborated
	FrictionUncorroborated = observability.FrictionUncorroborated
	FrictionContradicted   = observability.FrictionContradicted
)

type FrictionSubmitRequest = observability.FrictionSubmitRequest
type AgentFrictionSubmitResponse = observability.AgentFrictionSubmitResponse
type AgentFrictionReportView = observability.AgentFrictionReportView
type OperatorFrictionReportView = observability.OperatorFrictionReportView
