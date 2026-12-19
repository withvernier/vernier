package observability

import (
	"context"
	"time"
)

func (a *Metrics) Compliance(ctx context.Context, since time.Time) (ComplianceMetrics, error) {
	a.Flush(ctx)
	return a.Reports.Compliance(ctx, since)
}
