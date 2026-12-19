package coord

import (
	"context"
	"sync"
	"testing"
	"vernier/internal/coordinator"
)

func TestChiefStreamReplayCancelAndConcurrency(t *testing.T) {
	h := NewChiefTurnStreamHub()
	ctx, cancel := context.WithCancel(context.Background())
	h.BeginTurn(7, 3, " profile ", cancel)
	id, replay, ch, unsub := h.Subscribe(7)
	if id != 7 || len(replay) != 1 || replay[0].Type != "turn_start" || replay[0].ProfileID != "profile" {
		t.Fatalf("initial: %d %+v", id, replay)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 90; j++ {
				h.ObserveEvent(7, coordinator.ParsedEvent{Kind: coordinator.EventDelta, Delta: "text"})
			}
		}()
	}
	wg.Wait()
	h.mu.Lock()
	rec := h.turns[7]
	if len(rec.replay) > chiefStreamMaxReplayEvents || rec.replayBytes > chiefStreamMaxReplayBytes {
		t.Errorf("replay exceeded bounds: %d %d", len(rec.replay), rec.replayBytes)
	}
	h.mu.Unlock()
	select {
	case <-ch:
	default:
		t.Fatal("subscriber received no events")
	}
	if ok, id := h.CancelTurn(7); !ok || id != 7 {
		t.Fatalf("cancel %t %d", ok, id)
	}
	if ctx.Err() != context.Canceled {
		t.Fatal("context was not cancelled")
	}
	h.FinishTurn(7, "cancelled", "", "")
	if ok, _ := h.CancelTurn(7); ok {
		t.Fatal("finished turn cancelled again")
	}
	_, replay, _, unsub2 := h.Subscribe(7)
	defer unsub2()
	if len(replay) == 0 || replay[len(replay)-1].Type != "turn_end" {
		t.Fatalf("missing end: %+v", replay)
	}
	unsub()
	unsub()
}
