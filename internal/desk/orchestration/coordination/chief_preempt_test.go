package coordination_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
)

func TestPreemptBackgroundTurnOnInteractiveWake(t *testing.T) {
	f := newChiefFixture(t)
	q := dbgen.New(f.app.db)
	_ = q.CoordinatorEnsureSettings(t.Context())
	if _, err := q.CoordinatorChiefUpdateSettings(t.Context(), dbgen.CoordinatorChiefUpdateSettingsParams{
		ChiefEnabled: true, ChiefProfile: "claude", IntakeProfile: "claude",
		CoalesceWindowMs: 3000, MaxTurnsPerSession: 10, InterventionBudgetPct: 50,
	}); err != nil {
		t.Fatalf("update chief settings: %v", err)
	}

	bgStarted := make(chan struct{}, 1)
	bgCancelled := make(chan struct{}, 1)
	exec := &stubChiefExecutor{fn: func(ctx context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		if !strings.Contains(req.Prompt, "срочный вопрос оператора") {
			select {
			case bgStarted <- struct{}{}:
			default:
			}
			<-ctx.Done()
			select {
			case bgCancelled <- struct{}{}:
			default:
			}
			return coordinator.ChiefExecResult{}, ctx.Err()
		}
		return coordinator.ChiefExecResult{
			SessionID: "cli-interactive-1",
			Usage:     coordinator.TokenUsage{InputTokens: 30, OutputTokens: 15},
			Output:    chiefVrnActionsOutput("Быстрый ответ оператору", true, nil),
		}, nil
	}}
	f.app.coordination().SetCoordinatorChiefExecutor(exec)

	eng := f.app.coordination().ChiefEngine()
	eng.Start()
	eng.Coalescer().SetCoalesceWindow(20 * time.Millisecond)
	eng.Coalescer().Push(coordinator.CoalescerEvent{
		Kind: "decision", EntityKey: "VRN-1296", Rev: 1,
	})

	select {
	case <-bgStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("background auto-turn did not start in time")
	}

	wakeStart := time.Now()
	resp, err := eng.Wake(t.Context(), coordination.CoordinatorChiefWakeRequest{
		Instruction: "срочный вопрос оператора",
	})
	if err != nil {
		t.Fatalf("Wake failed: %v", err)
	}
	if time.Since(wakeStart) > 3*time.Second {
		t.Fatalf("Wake took too long (%s), background turn was not preempted", time.Since(wakeStart))
	}
	if resp.Turn.Status != coordinator.TurnStatusCompleted || resp.Turn.TurnSummary != "Быстрый ответ оператору" {
		t.Fatalf("unexpected Wake response: %+v", resp.Turn)
	}

	select {
	case <-bgCancelled:
	case <-time.After(1 * time.Second):
		t.Fatal("background turn context was not cancelled")
	}

	turns, err := q.CoordinatorChiefListTurnsBySession(t.Context(), dbgen.CoordinatorChiefListTurnsBySessionParams{
		SessionID: resp.Session.ID, Limit: 10,
	})
	if err != nil {
		t.Fatalf("list turns: %v", err)
	}
	sawCancelled := false
	for _, tr := range turns {
		if tr.Status == coordinator.TurnStatusCancelled {
			sawCancelled = true
		}
	}
	if !sawCancelled {
		t.Fatalf("expected preempted background turn to be recorded as cancelled, turns=%+v", turns)
	}
}

func TestPreemptInteractiveWakesDoNotCancelEachOther(t *testing.T) {
	f := newChiefFixture(t)
	q := dbgen.New(f.app.db)
	_ = q.CoordinatorEnsureSettings(t.Context())

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var firstCancelled bool
	var mu sync.Mutex

	exec := &stubChiefExecutor{fn: func(ctx context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		if strings.Contains(req.Prompt, "первый интерактивный") {
			close(firstStarted)
			select {
			case <-ctx.Done():
				mu.Lock()
				firstCancelled = true
				mu.Unlock()
				return coordinator.ChiefExecResult{}, ctx.Err()
			case <-releaseFirst:
				return coordinator.ChiefExecResult{
					SessionID: "cli-w1",
					Output:    chiefVrnActionsOutput("Ответ 1", true, nil),
				}, nil
			}
		}
		return coordinator.ChiefExecResult{
			SessionID: "cli-w1",
			Output:    chiefVrnActionsOutput("Ответ 2", true, nil),
		}, nil
	}}
	f.app.coordination().SetCoordinatorChiefExecutor(exec)
	eng := f.app.coordination().ChiefEngine()

	var wg sync.WaitGroup
	var res1, res2 coordination.CoordinatorChiefWakeResponse
	var err1, err2 error
	wg.Add(1)
	go func() {
		defer wg.Done()
		res1, err1 = eng.Wake(t.Context(), coordination.CoordinatorChiefWakeRequest{Instruction: "первый интерактивный"})
	}()

	<-firstStarted
	wg.Add(1)
	go func() {
		defer wg.Done()
		res2, err2 = eng.Wake(t.Context(), coordination.CoordinatorChiefWakeRequest{Instruction: "второй интерактивный"})
	}()

	time.Sleep(80 * time.Millisecond)
	close(releaseFirst)
	wg.Wait()

	mu.Lock()
	cancelled := firstCancelled
	mu.Unlock()
	if cancelled {
		t.Fatal("second interactive Wake must not preempt/cancel the first interactive Wake")
	}
	if err1 != nil || err2 != nil {
		t.Fatalf("unexpected wake errors: err1=%v err2=%v", err1, err2)
	}
	if res1.Turn.TurnSummary != "Ответ 1" || res2.Turn.TurnSummary != "Ответ 2" {
		t.Fatalf("unexpected summaries: %q / %q", res1.Turn.TurnSummary, res2.Turn.TurnSummary)
	}
}

func TestChiefRetryAfterResumeFailureUsesFreshContext(t *testing.T) {
	f := newChiefFixture(t)
	q := dbgen.New(f.app.db)
	_ = q.CoordinatorEnsureSettings(t.Context())
	if _, err := q.CoordinatorChiefUpdateSettings(t.Context(), dbgen.CoordinatorChiefUpdateSettingsParams{
		ChiefEnabled: false, ChiefProfile: "claude", IntakeProfile: "claude",
		CoalesceWindowMs: 3000, MaxTurnsPerSession: 10, InterventionBudgetPct: 50,
	}); err != nil {
		t.Fatalf("update chief settings: %v", err)
	}

	var call int
	var retryCtxErr error
	exec := &stubChiefExecutor{fn: func(ctx context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		call++
		switch call {
		case 1:
			return coordinator.ChiefExecResult{
				SessionID: "stale-cli-sess",
				Output:    chiefVrnActionsOutput("Начальный ход", true, nil),
			}, nil
		case 2:
			// Wait until caller's short deadline expires, then return ResumeFailed=true.
			<-ctx.Done()
			return coordinator.ChiefExecResult{ResumeFailed: true, ExitCode: 1}, errors.New("chief --resume stalled: no first event")
		default:
			retryCtxErr = ctx.Err()
			if req.ResumeSessionID != "" {
				return coordinator.ChiefExecResult{}, errors.New("expected empty ResumeSessionID in clean retry")
			}
			return coordinator.ChiefExecResult{
				SessionID: "fresh-cli-sess",
				Output:    chiefVrnActionsOutput("Чистая сессия ответила", true, nil),
			}, nil
		}
	}}
	f.app.coordination().SetCoordinatorChiefExecutor(exec)
	eng := f.app.coordination().ChiefEngine()

	// Seed an active session with cli_session_id = stale-cli-sess.
	if _, err := eng.Wake(t.Context(), coordination.CoordinatorChiefWakeRequest{Instruction: "seed"}); err != nil {
		t.Fatalf("seed wake: %v", err)
	}

	// Second Wake has a short deadline that expires during the stalled --resume attempt.
	shortCtx, cancel := context.WithTimeout(t.Context(), 1*time.Second)
	defer cancel()
	resp, err := eng.Wake(shortCtx, coordination.CoordinatorChiefWakeRequest{Instruction: "повтор после зависания"})
	if err != nil {
		t.Fatalf("Wake with expired parent deadline on resume failure should recover cleanly, got: %v", err)
	}
	if retryCtxErr != nil {
		t.Fatalf("retryAfterResumeFailure received expired context: %v", retryCtxErr)
	}
	if resp.Session.CliSessionID != "fresh-cli-sess" || resp.Turn.TurnSummary != "Чистая сессия ответила" {
		t.Fatalf("unexpected recovery response: sess=%+v turn=%+v", resp.Session, resp.Turn)
	}
}

func TestChiefEngineDecideCardExported(t *testing.T) {
	f := newChiefFixture(t)
	q := dbgen.New(f.app.db)
	_ = q.CoordinatorEnsureSettings(t.Context())

	exec := &stubChiefExecutor{fn: func(_ context.Context, _ coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{
			SessionID: "cli-card-1",
			Output: chiefVrnActionsOutput("Есть карточка", false, []coordinator.ActionCardDraft{
				{
					Kind:           coordinator.CardKindPlanProposal,
					Priority:       1,
					RiskLevel:      coordinator.RiskLow,
					DedupeKey:      "plan:VRN-1296:card",
					TaskKey:        "VRN-1296",
					Title:          "Тестовая карточка для DecideCard",
					Rationale:      []string{"VRN-1296"},
					ProposedAction: json.RawMessage(`{"action":"draft"}`),
				},
			}),
		}, nil
	}}
	f.app.coordination().SetCoordinatorChiefExecutor(exec)
	eng := f.app.coordination().ChiefEngine()

	wakeResp, err := eng.Wake(t.Context(), coordination.CoordinatorChiefWakeRequest{Instruction: "создай карточку"})
	if err != nil {
		t.Fatalf("Wake: %v", err)
	}
	if len(wakeResp.Cards) != 1 {
		t.Fatalf("expected 1 card, got %d", len(wakeResp.Cards))
	}
	card := wakeResp.Cards[0]

	decided, err := eng.DecideCard(t.Context(), card.ID, coordination.CoordinatorCardDecideRequest{
		Decision:            "reject",
		ExpectedStateDigest: wakeResp.StateDigest,
		Note:                "отклонено через DecideCard",
	})
	if err != nil {
		t.Fatalf("DecideCard: %v", err)
	}
	if decided.Card.Status != coordinator.CardStatusRejected {
		t.Fatalf("card status = %q, want %q", decided.Card.Status, coordinator.CardStatusRejected)
	}
}
