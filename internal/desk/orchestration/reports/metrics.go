// Package reports coordinates metrics, daily summaries and friction reporting.
package reports

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/observability"
)

type Service struct {
	Metrics *observability.Metrics
}

func New(db *pgxpool.Pool, project string, read func(context.Context) (json.RawMessage, error), codes observability.L4Codes, skill func() string) Service {
	m := &observability.Metrics{DB: db, Project: project, SkillSHA: skill}
	if db != nil {
		m.Reports = observability.NewReports(db, read, codes)
	}
	return Service{Metrics: m}
}

type harnessEventIngestInput struct {
	Body observability.HarnessEventIngestRequest
}

type harnessEventIngestOutput struct {
	Body observability.HarnessEventIngestResponse
}

type optimizationMetricsInput struct {
	Window string `query:"window" required:"false" default:"7d" doc:"Aggregation window: 24h, 7d, 30d, or all"`
}

type optimizationMetricsOutput struct {
	Body observability.OptimizationMetricsResponse
}

func (a Service) RegisterMetrics(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID:   "post-telemetry-event",
		Method:        http.MethodPost,
		Path:          "/api/telemetry/event",
		Summary:       "Non-blocking ingest for CLI/hook friction, context volume, and harness telemetry events",
		DefaultStatus: http.StatusAccepted,
		MaxBodyBytes:  deskkit.MaxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(_ context.Context, in *harnessEventIngestInput) (*harnessEventIngestOutput, error) {
		resp, err := a.Metrics.Ingest(in.Body)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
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
		resp, err := a.Metrics.Optimization(ctx, in.Window)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &optimizationMetricsOutput{Body: resp}, nil
	})
}

func (a Service) ExportOTel(w http.ResponseWriter, r *http.Request) {
	windowRaw := r.URL.Query().Get("window")
	records, err := a.Metrics.OTelRecords(r.Context(), windowRaw)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, err.Error())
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

type daySummaryOutput struct {
	Body observability.DaySummaryResponse
}

func (a Service) RegisterDaySummary(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "get-day-summary",
		Method:      http.MethodGet,
		Path:        "/api/day",
		Summary:     "Read Day Mode summary (A1-A3 priorities, active runs with telemetry, merges, zones)",
		Errors: []int{
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, _ *struct{}) (*daySummaryOutput, error) {
		resp, err := a.Metrics.DaySummary(ctx)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &daySummaryOutput{Body: resp}, nil
	})
}
