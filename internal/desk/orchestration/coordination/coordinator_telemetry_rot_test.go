package coordination

import (
	"sync/atomic"
	"testing"

	"vernier/internal/coordinator"
)

func TestHandleDispatchEventSkipsRotActionOnDoneEvent(t *testing.T) {
	t.Parallel()
	sup := &DeskCoordinatorSupervisor{}
	ledger := coordinator.NewRunLedgerAccumulator(coordinator.RunLedgerOptions{
		Parser:              coordinator.ParserCodexJSONL,
		ContextWindowTokens: 200_000,
		ExistsFn:            func(string) bool { return false },
	})
	// Preload a single-step context pressure state (95%) without progress so EvaluateRot returns abort.
	ledger.Observe(coordinator.ParsedEvent{
		Kind:  coordinator.EventProgress,
		Usage: &coordinator.TokenUsage{MessageID: "step-1", InputTokens: 195_000},
	})
	dt := &dispatchTelemetry{
		dispatchID:   42,
		profileID:    "codex",
		defaultModel: "codex",
		acc:          coordinator.NewUsageAccumulator(coordinator.ParserCodexJSONL),
	}
	ad := &ActiveDispatch{
		ledger:    ledger,
		telemetry: dt,
	}
	var recorded atomic.Bool

	// A terminal turn.completed event (Done=true) must not trigger thrashing abort or compaction.
	sup.HandleDispatchEvent(ad, 42, "", &recorded, coordinator.ParsedEvent{
		Kind: coordinator.EventResult,
		Done: true,
		Usage: &coordinator.TokenUsage{
			InputTokens:  5_000_000,
			CachedTokens: 4_900_000,
			OutputTokens: 10_000,
		},
	})
	if ad.rotAborted || ad.compactPending || dt.rotAborted.Load() {
		t.Fatalf("done event must not trigger rot abort/compaction: rotAborted=%v compactPending=%v", ad.rotAborted, ad.compactPending)
	}

	// Non-done active event with high step context pressure still triggers rot handling.
	sup.HandleDispatchEvent(ad, 42, "", &recorded, coordinator.ParsedEvent{
		Kind: coordinator.EventProgress,
	})
	if !ad.rotAborted || !dt.rotAborted.Load() {
		t.Fatalf("active non-done event at 95%% context pressure without progress must trigger rot abort")
	}
}
