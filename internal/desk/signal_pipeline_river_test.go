package desk

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/knowledge"
)

func TestSignalPipelineRiverMode(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_COORDINATOR_CONFIG_DIR", t.TempDir())
	app := openSharedProjectApp(t, newTempDeskDir(t, "signal-river-"), initTestGitRepo(t), "main")
	f := newSignalPipelineFixture(t, app.db)

	f.deliver(t, knowledge.SignalV1Observe, "manual", "", knowledge.SignalV1Accepted)
	if processed, err := f.pipeline.ProcessPending(t.Context(), 1); err != nil || processed != 1 {
		t.Fatalf("synchronous propagation processed %d events, error %v, want 1 event", processed, err)
	}
	f.assertOutbox(t, "manual", "processed", 1, false)

	f.deliver(t, knowledge.SignalV1Observe, "backlog", "manual", knowledge.SignalV1Accepted)
	f.assertOutbox(t, "backlog", "pending", 0, false)
	app.StartCoordinator()
	waitRiverRuntimeSchema(t, app.db)
	waitSignalRiverJob(t, f, "backlog", "completed")
	f.assertOutbox(t, "backlog", "processed", 1, false)

	f.deliver(t, knowledge.SignalV1Withdraw, "live", "backlog", knowledge.SignalV1WithdrawalRecorded)
	waitSignalRiverJob(t, f, "live", "completed")
	f.assertOutbox(t, "live", "processed", 1, false)
}

// ProcessPending synchronously attempts up to limit events in tests that do
// not start River. A failed event stays pending and blocks later events for
// its item. Other items can still advance.
func (p *SignalPipeline) ProcessPending(ctx context.Context, limit int) (int, error) {
	var after int64
	var processed int
	var failures error
	for range limit {
		var event signalPropagation
		err := event.scan(p.db.QueryRow(ctx, `SELECT `+signalPropagationColumns+`, o.revision_num `+signalPropagationFrom+`
			WHERE o.status = 'pending' AND o.revision_num > $1 AND `+signalPropagationReady+`
			ORDER BY o.revision_num LIMIT 1`, after), &after)
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			return processed, errors.Join(failures, err)
		}
		changed, err := p.processSignalPropagation(ctx, event)
		failures = errors.Join(failures, err)
		if changed {
			processed++
		}
	}
	return processed, failures
}
