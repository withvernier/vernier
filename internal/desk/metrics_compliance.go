package desk

import (
	"context"
	"time"

	"vernier/internal/desk/observability"
)

func (a *App) computeComplianceMetrics(ctx context.Context, since time.Time) (observability.ComplianceMetrics, error) {
	a.flushTelemetryEvents(ctx)
	return a.metricsReports().Compliance(ctx, since)
}
