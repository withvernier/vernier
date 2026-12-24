package observability

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
)

// WaveEconomicsReworkReport contains project-level workflow aggregates.
type WaveEconomicsReworkReport struct {
	Project         string             `json:"project"`
	Cutoff          time.Time          `json:"cutoff"`
	ReworkTime      *float64           `json:"rework_time"`
	DecisionLatency *float64           `json:"decision_latency"`
	ReworkCoverage  WaveTimingCoverage `json:"rework_coverage"`
	GateCoverage    WaveTimingCoverage `json:"decision_latency_coverage"`
}

type WaveTimingCoverage struct {
	State      string `json:"state"`
	Measured   int    `json:"measured"`
	Unresolved int    `json:"unresolved"`
	Unknown    int    `json:"unknown"`
}

// WaveEconomicsRework returns agent-seconds clipped to the window and total
// artifact gate-seconds for part submissions presented in the window. Gate
// seconds end at the first committed decision or task closure. Both values use
// the same database snapshot and expose only project-level sums and counts.
// Runner time uses the available lifecycle bounds and can include unrecorded
// waits within those bounds.
func (reports Reports) WaveEconomicsRework(ctx context.Context, project string, since, cutoff time.Time) (WaveEconomicsReworkReport, error) {
	project = strings.TrimSpace(project)
	if project == "" || since.IsZero() || !since.Before(cutoff) {
		return WaveEconomicsReworkReport{}, fmt.Errorf("wave economics rework requires a project and a nonempty reporting window")
	}
	report := WaveEconomicsReworkReport{Project: project, Cutoff: cutoff}
	var attempts int
	r, g := &report.ReworkCoverage, &report.GateCoverage
	if reports.db != nil {
		// LoadWaveEconomicsRework in dbgen scans nullable double-precision sums
		// into int64 fields; capture the real *float64 values at the row boundary.
		adapter := &waveReworkDB{DBTX: reports.db}
		row, err := dbgen.New(adapter).LoadWaveEconomicsRework(ctx, dbgen.LoadWaveEconomicsReworkParams{
			Project: project,
			Cutoff:  cutoff,
			Since:   since,
		})
		if err != nil {
			return WaveEconomicsReworkReport{}, fmt.Errorf("load wave economics rework: %w", err)
		}
		report.ReworkTime = adapter.reworkSeconds
		report.DecisionLatency = adapter.gateSeconds
		attempts = int(row.ReworkAttempts)
		r.Measured = int(row.ReworkMeasured)
		r.Unresolved = int(row.ReworkUnresolved)
		r.Unknown = int(row.ReworkUnknown)
		g.Measured = int(row.GateMeasured)
		g.Unresolved = int(row.GateUnresolved)
		g.Unknown = int(row.GateUnknown)
	}
	r.State = waveTimingState(attempts, *r)
	g.State = waveTimingState(g.Measured+g.Unresolved+g.Unknown, *g)
	if r.State == "complete" && report.ReworkTime == nil {
		zero := 0.0
		report.ReworkTime = &zero
	}
	return report, nil
}

type waveReworkDB struct {
	dbgen.DBTX
	reworkSeconds *float64
	gateSeconds   *float64
}

func (d *waveReworkDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return &waveReworkRow{
		row:           d.DBTX.QueryRow(ctx, sql, args...),
		reworkSeconds: &d.reworkSeconds,
		gateSeconds:   &d.gateSeconds,
	}
}

type waveReworkRow struct {
	row           pgx.Row
	reworkSeconds **float64
	gateSeconds   **float64
}

func (r *waveReworkRow) Scan(dest ...any) error {
	if len(dest) >= 6 {
		dest[0] = r.reworkSeconds
		dest[5] = r.gateSeconds
	}
	return r.row.Scan(dest...)
}

func waveTimingState(total int, coverage WaveTimingCoverage) string {
	switch {
	case total == 0:
		return "no_data"
	case coverage.Unresolved > 0 || coverage.Unknown > 0:
		return "partial"
	default:
		return "complete"
	}
}
