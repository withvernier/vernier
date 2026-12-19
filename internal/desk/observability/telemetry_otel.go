package observability

import (
	"context"
	"strings"
	"time"
)

func (a *Metrics) OTelRecords(ctx context.Context, windowRaw string) ([]OTelGenAIRecord, error) {
	_, since, err := parseMetricsWindow(windowRaw, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	a.Flush(ctx)
	if a == nil || a.DB == nil {
		return []OTelGenAIRecord{}, nil
	}
	return a.Reports.OTel(ctx, since, strings.TrimSpace(a.Project), a.SkillSHA())
}
