package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/observability"
)

func init() {
	RegisterFeatureAPI("optimization-metrics", registerOptimizationMetricsAPI)
	RegisterFeatureMux("optimization-metrics-otel", registerOptimizationMetricsOtelMux)
	roles := []PrincipalRole{RoleOperator, RoleAgent}
	RegisterRouteACL(RouteACLRule{Method: http.MethodPost, Path: "/api/telemetry/event", AllowedRoles: roles})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: "/api/metrics/optimization", AllowedRoles: roles})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: "/api/metrics/otel", AllowedRoles: roles})
}

type HarnessEventIngestRequest = observability.HarnessEventIngestRequest
type HarnessEventIngestResponse = observability.HarnessEventIngestResponse

type harnessEventIngestInput struct {
	Body HarnessEventIngestRequest
}

type harnessEventIngestOutput struct {
	Body HarnessEventIngestResponse
}

type optimizationMetricsInput struct {
	Window string `query:"window" required:"false" default:"7d" doc:"Aggregation window: 24h, 7d, 30d, or all"`
}

type optimizationMetricsOutput struct {
	Body observability.OptimizationMetricsResponse
}

func registerOptimizationMetricsAPI(api huma.API, a *App) {
	huma.Register(api, huma.Operation{
		OperationID:   "post-telemetry-event",
		Method:        http.MethodPost,
		Path:          "/api/telemetry/event",
		Summary:       "Non-blocking ingest for CLI/hook friction, context volume, and harness telemetry events",
		DefaultStatus: http.StatusAccepted,
		MaxBodyBytes:  maxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(_ context.Context, in *harnessEventIngestInput) (*harnessEventIngestOutput, error) {
		resp, err := a.metrics().Ingest(in.Body)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &harnessEventIngestOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-optimization-metrics",
		Method:      http.MethodGet,
		Path:        "/api/metrics/optimization",
		Summary:     "Read harness & skill optimization metrics (FPY, cycle time, runner economics, friction, path contention, skill_sha)",
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *optimizationMetricsInput) (*optimizationMetricsOutput, error) {
		resp, err := a.metrics().Optimization(ctx, in.Window)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &optimizationMetricsOutput{Body: resp}, nil
	})
}

func registerOptimizationMetricsOtelMux(mux *http.ServeMux, a *App) {
	mux.HandleFunc("GET /api/metrics/otel", a.handleOTelMetricsExport)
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

func (a *App) handleOTelMetricsExport(w http.ResponseWriter, r *http.Request) {
	windowRaw := r.URL.Query().Get("window")
	records, err := a.metrics().OTelRecords(r.Context(), windowRaw)
	if err != nil {
		writeSecurityError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, rec := range records {
		_ = enc.Encode(rec)
	}
}

func (a *App) metrics() *observability.Metrics {
	m := &observability.Metrics{Reports: a.metricsReports(), SkillSHA: currentSkillSHA}
	if a != nil {
		m.DB = a.db
		m.Project = a.project
	}
	return m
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

func init() {
	opOnly := []PrincipalRole{RoleOperator}
	agentRoles := []PrincipalRole{RoleOperator, RoleAgent}
	RegisterFeatureMux("agent-friction", func(mux *http.ServeMux, a *App) {
		handler := &observability.FrictionHandler{
			Metrics:    a.metrics(),
			CheckTaint: a.checkFrictionTaint,
			Publish:    a.publishEvent,
		}
		mux.HandleFunc("POST /api/agent/friction", handler.Submit)
		mux.HandleFunc("GET /api/agent/friction", handler.List)
		mux.HandleFunc("GET /api/coordinator/friction", handler.List)
	})
	RegisterRouteACL(RouteACLRule{Method: http.MethodPost, Path: "/api/agent/friction", AllowedRoles: agentRoles})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: "/api/agent/friction", AllowedRoles: agentRoles})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: "/api/coordinator/friction", AllowedRoles: opOnly})
}

func (a *App) checkFrictionTaint(ctx context.Context, q *dbgen.Queries, runID int64, taskKey string) error {
	var taskID string
	if strings.TrimSpace(taskKey) != "" {
		if resolved, err := resolveChiefTaskID(ctx, q, taskKey); err == nil {
			taskID = resolved
		}
	}
	if runID > 0 {
		st, err := readLineageTaintState(ctx, a.db, runID, taskID)
		if err == nil {
			if st.IsActiveTaint() {
				return taintBlockedError{msg: fmt.Sprintf("IFC taint: отправка отчёта о трении заблокирована для run #%d (источник: %s)", runID, st.Source)}
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return taintBlockedError{msg: "IFC taint: ошибка проверки статуса запуска (fail-closed)"}
		}
	}
	if taskID != "" {
		if coord.HasActiveTaskTaintFailClosed(ctx, q, taskID) {
			return taintBlockedError{msg: fmt.Sprintf("IFC taint: отправка отчёта о трении заблокирована для задачи %s", taskKey)}
		}
		return nil
	}
	if runID == 0 && coord.HasActiveTaintFailClosed(ctx, q) {
		return taintBlockedError{msg: "IFC taint: активен неподтверждённый taint в проекте"}
	}
	return nil
}
