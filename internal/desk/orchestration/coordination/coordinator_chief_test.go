package coordination_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmaxmax/go-sse"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/orchestration/coordination"
)

type stubChiefExecutor struct {
	mu   sync.Mutex
	reqs []coordinator.ChiefExecRequest
	fn   func(ctx context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error)
}

func (s *stubChiefExecutor) ExecuteTurn(ctx context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
	s.mu.Lock()
	s.reqs = append(s.reqs, req)
	fn := s.fn
	s.mu.Unlock()
	return fn(ctx, req)
}

func (s *stubChiefExecutor) snapshotReqs() []coordinator.ChiefExecRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]coordinator.ChiefExecRequest, len(s.reqs))
	copy(out, s.reqs)
	return out
}

func chiefVrnActionsOutput(summary string, silent bool, cards []coordinator.ActionCardDraft) string {
	raw, _ := json.Marshal(coordinator.ChiefTurnOutput{TurnSummary: summary, Silent: silent, ActionCards: cards})
	return "Анализ хода.\n```vrn-actions\n" + string(raw) + "\n```\n"
}

func newChiefFixture(t *testing.T) *coordTestFixture {
	t.Helper()
	f := newCoordinatorFixture(t)
	t.Cleanup(func() {
		f.app.coordination().StopCoordinatorChief()
		f.app.coordination().StopCoordinatorIntake()
		f.app.coordination().StopCoordinator()
	})
	return f
}

func TestCoordinatorChiefOperatorOnlyForbidden(t *testing.T) {
	f := newChiefFixture(t)
	routes := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/coordinator/chief/status", nil},
		{http.MethodPost, "/api/coordinator/chief/wake", map[string]any{"instruction": "check"}},
		{http.MethodPost, "/api/coordinator/chief/session/reset", map[string]any{"reason": "reset"}},
		{http.MethodGet, "/api/coordinator/cards", nil},
		{http.MethodPost, "/api/coordinator/cards/1/decide", map[string]any{"decision": "accept", "expected_state_digest": "abc"}},
		{http.MethodGet, "/api/coordinator/intake", nil},
		{http.MethodPost, "/api/coordinator/intake/enqueue", map[string]any{"source_kind": "eml", "source_ref": "x", "body": "hello"}},
	}
	for _, r := range routes {
		agentRec := doDeskIntakeReq(t, f.handler, r.method, r.path, "agent", "", r.body)
		if agentRec.Code != http.StatusForbidden {
			t.Errorf("agent %s %s = %d, want 403 (body=%s)", r.method, r.path, agentRec.Code, agentRec.Body.String())
		}
		connRec := doDeskIntakeReq(t, f.handler, r.method, r.path, "", f.app.ConnectorToken(), r.body)
		if connRec.Code != http.StatusForbidden {
			t.Errorf("connector %s %s = %d, want 403 (body=%s)", r.method, r.path, connRec.Code, connRec.Body.String())
		}
	}
}

func TestCoordinatorChiefPerTurnResumeCompactionAndFallback(t *testing.T) {
	f := newChiefFixture(t)
	q := dbgen.New(f.app.db)
	_ = q.CoordinatorEnsureSettings(t.Context())
	if _, err := q.CoordinatorChiefUpdateSettings(t.Context(), dbgen.CoordinatorChiefUpdateSettingsParams{
		ChiefEnabled: false, ChiefProfile: "claude", IntakeProfile: "claude",
		CoalesceWindowMs: 3000, MaxTurnsPerSession: 2, InterventionBudgetPct: 50,
	}); err != nil {
		t.Fatalf("update chief settings: %v", err)
	}

	call := 0
	exec := &stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		call++
		switch call {
		case 1:
			// Turn 1: return 3 valid cards + 2 invalid cards (40% rejected stays below the 50% context-rot threshold).
			return coordinator.ChiefExecResult{
				SessionID: "cli-sess-1", Usage: coordinator.TokenUsage{InputTokens: 100, OutputTokens: 40},
				Output: chiefVrnActionsOutput("Ход 1 выполнен", false, []coordinator.ActionCardDraft{
					{Kind: coordinator.CardKindPlanProposal, Priority: 1, RiskLevel: coordinator.RiskMedium, DedupeKey: "plan:VRN-377", TaskKey: "VRN-377", Title: "Уточнить план", Rationale: []string{"VRN-377"}, ProposedAction: json.RawMessage(`{"action":"draft"}`)},
					{Kind: coordinator.CardKindPlanProposal, Priority: 2, RiskLevel: coordinator.RiskLow, DedupeKey: "plan:VRN-377:check", TaskKey: "VRN-377", Title: "Проверить тесты", Rationale: []string{"VRN-377"}, ProposedAction: json.RawMessage(`{"action":"draft"}`)},
					{Kind: coordinator.CardKindPlanProposal, Priority: 3, RiskLevel: coordinator.RiskLow, DedupeKey: "plan:VRN-377:docs", TaskKey: "VRN-377", Title: "Обновить документацию", Rationale: []string{"VRN-377"}, ProposedAction: json.RawMessage(`{"action":"draft"}`)},
					{Kind: coordinator.CardKindEscalationL3, Priority: 0, RiskLevel: coordinator.RiskHigh, DedupeKey: "bad:no-foil", Title: "Без foil", Rationale: []string{"VRN-377"}},
					{Kind: coordinator.CardKindPlanProposal, Priority: 2, RiskLevel: coordinator.RiskLow, DedupeKey: "bad:conf", Title: "95% confidence", Rationale: []string{"VRN-377"}},
				}),
			}, nil
		case 2:
			// Turn 2: resumes cli-sess-1 -> triggers automatic compaction at max_turns_per_session=2.
			return coordinator.ChiefExecResult{
				SessionID: "cli-sess-1", Usage: coordinator.TokenUsage{InputTokens: 90, OutputTokens: 30},
				Output: chiefVrnActionsOutput("Ход 2 завершён", true, nil),
			}, nil
		case 3:
			// Turn 3: fresh session after compaction receives session_handoff and sets cli-sess-2.
			return coordinator.ChiefExecResult{
				SessionID: "cli-sess-2", Usage: coordinator.TokenUsage{InputTokens: 80, OutputTokens: 20},
				Output: chiefVrnActionsOutput("Новая сессия после compaction", true, nil),
			}, nil
		case 4:
			// Turn 4a: simulate --resume failure on cli-sess-2 -> engine must fall back cleanly.
			return coordinator.ChiefExecResult{ResumeFailed: true, ExitCode: 1}, errors.New("resume expired")
		default:
			// Turn 4b: clean fallback session with empty ResumeSessionID.
			return coordinator.ChiefExecResult{
				SessionID: "cli-sess-3", Usage: coordinator.TokenUsage{InputTokens: 50, OutputTokens: 15},
				Output: chiefVrnActionsOutput("Успешный fallback", true, nil),
			}, nil
		}
	}}
	f.app.coordination().SetCoordinatorChiefExecutor(exec)

	// Turn 1: fresh session, valid card persisted, invalid cards rejected.
	r1 := f.doOperator(t, http.MethodPost, "/api/coordinator/chief/wake", coordination.CoordinatorChiefWakeRequest{Instruction: "проверь очередь"})
	if r1.Code != http.StatusOK {
		t.Fatalf("wake #1 = %d %s", r1.Code, r1.Body.String())
	}
	var w1 coordination.CoordinatorChiefWakeResponse
	_ = json.Unmarshal(r1.Body.Bytes(), &w1)
	if w1.Session.CliSessionID != "cli-sess-1" || w1.Session.TurnCount != 1 || len(w1.Cards) != 3 || len(w1.RejectedCards) != 2 {
		t.Fatalf("unexpected wake #1: %+v", w1)
	}

	// Turn 2: resumes cli-sess-1 and compacts at max_turns=2.
	r2 := f.doOperator(t, http.MethodPost, "/api/coordinator/chief/wake", coordination.CoordinatorChiefWakeRequest{Instruction: "продолжай"})
	if r2.Code != http.StatusOK {
		t.Fatalf("wake #2 = %d %s", r2.Code, r2.Body.String())
	}
	var w2 coordination.CoordinatorChiefWakeResponse
	_ = json.Unmarshal(r2.Body.Bytes(), &w2)
	if w2.Session.Status != coordinator.SessionStatusCompacted || w2.Session.CompactionSummary == "" || !w2.Silent {
		t.Fatalf("expected compacted silent session on wake #2: %+v", w2)
	}

	// Turn 3: fresh session with handoff summary from compaction.
	r3 := f.doOperator(t, http.MethodPost, "/api/coordinator/chief/wake", coordination.CoordinatorChiefWakeRequest{Instruction: "новый цикл"})
	if r3.Code != http.StatusOK {
		t.Fatalf("wake #3 = %d %s", r3.Code, r3.Body.String())
	}
	var w3 coordination.CoordinatorChiefWakeResponse
	_ = json.Unmarshal(r3.Body.Bytes(), &w3)
	if w3.Session.ID == w1.Session.ID || w3.Session.CliSessionID != "cli-sess-2" {
		t.Fatalf("expected new session with cli-sess-2, got %+v", w3.Session)
	}

	// Turn 4: resume failure triggers fallback to cli-sess-3.
	r4 := f.doOperator(t, http.MethodPost, "/api/coordinator/chief/wake", coordination.CoordinatorChiefWakeRequest{Instruction: "resume test"})
	if r4.Code != http.StatusOK {
		t.Fatalf("wake #4 fallback = %d %s", r4.Code, r4.Body.String())
	}
	var w4 coordination.CoordinatorChiefWakeResponse
	_ = json.Unmarshal(r4.Body.Bytes(), &w4)
	if w4.Session.CliSessionID != "cli-sess-3" {
		t.Fatalf("expected fallback session cli-sess-3, got %+v", w4.Session)
	}

	reqs := exec.snapshotReqs()
	if len(reqs) != 5 || reqs[0].ResumeSessionID != "" || reqs[1].ResumeSessionID != "cli-sess-1" ||
		reqs[2].ResumeSessionID != "" || !strings.Contains(reqs[2].Prompt, "session_handoff") ||
		reqs[3].ResumeSessionID != "cli-sess-2" || reqs[4].ResumeSessionID != "" {
		t.Fatalf("unexpected resume sequence: %+v", reqs)
	}

	// Manual session reset closes active session.
	resetRec := f.doOperator(t, http.MethodPost, "/api/coordinator/chief/session/reset", coordination.CoordinatorChiefResetRequest{Reason: "ручной сброс"})
	if resetRec.Code != http.StatusOK {
		t.Fatalf("session reset = %d %s", resetRec.Code, resetRec.Body.String())
	}
	var st coordination.CoordinatorChiefStatusResponse
	_ = json.Unmarshal(resetRec.Body.Bytes(), &st)
	if st.Session != nil || st.PendingCards != 3 {
		t.Fatalf("expected nil active session & 3 pending cards after reset, got %+v", st)
	}
}

func TestCoordinatorChiefEphemeralIntakeSynthesisUntainted(t *testing.T) {
	f := newChiefFixture(t)
	f.app.coordination().SetCoordinatorIntakeExecutor(stubDeskIntakeExec{fn: func(_ context.Context, prof coordinator.RunnerProfile, prompt string) (string, error) {
		if err := coordinator.ValidateZeroToolProfile(prof); err != nil {
			return "", err
		}
		summary := "Публичный отчёт о баге в API"
		if strings.Contains(prompt, "PRIVATE_PAYLOAD") {
			summary = "ПРИВАТНАЯ ЗАМЕТКА PRIVATE_PAYLOAD"
		}
		raw, _ := json.Marshal(coordinator.ChunkExtract{
			ChunkIndex: 0, SuggestedTaskKey: "VRN-377", Intent: "bug_report",
			Claims: []coordinator.IntakeClaim{{Statement: summary, QuoteSpan: coordinator.QuoteSpan{Start: 0, End: 10}, Polarity: "asserts"}},
		})
		return string(raw), nil
	}})

	// Enqueue one private and one public intake job.
	for _, tc := range []struct{ ref, conf, body string }{
		{"eml:priv", "private", "PRIVATE_PAYLOAD секретные детали"},
		{"eml:pub", "public", "Публичное сообщение о проблеме API"},
	} {
		rec := f.doOperator(t, http.MethodPost, "/api/coordinator/intake/enqueue", coordination.CoordinatorIntakeEnqueueRequest{
			SourceKind: "eml", SourceRef: tc.ref, Body: tc.body, Confidentiality: tc.conf, Sync: true,
		})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("enqueue %s = %d %s", tc.ref, rec.Code, rec.Body.String())
		}
	}

	exec := &stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		if req.Ephemeral {
			if req.ResumeSessionID != "" {
				return coordinator.ChiefExecResult{}, errors.New("ephemeral intake turn must not resume main session")
			}
			if strings.Contains(req.Prompt, "PRIVATE_PAYLOAD") || !strings.Contains(req.Prompt, "eml:pub") {
				return coordinator.ChiefExecResult{}, errors.New("ephemeral prompt IFC violation")
			}
			return coordinator.ChiefExecResult{
				SessionID: "should-never-stick",
				Output: chiefVrnActionsOutput("Синтез публичного intake", false, []coordinator.ActionCardDraft{{
					Kind: coordinator.CardKindTriageIntake, Priority: 2, RiskLevel: coordinator.RiskMedium,
					DedupeKey: "intake:eml:pub", TaskKey: "VRN-377", Title: "Разобрать публичный intake",
					Rationale: []string{"VRN-377 intake:eml:pub"}, ProposedAction: json.RawMessage(`{"source_ref":"eml:pub"}`),
				}}),
			}, nil
		}
		if strings.Contains(req.Prompt, "intake_briefs") || strings.Contains(req.Prompt, "PRIVATE_PAYLOAD") {
			return coordinator.ChiefExecResult{}, errors.New("main Chief session received IntakeBrief or private data")
		}
		return coordinator.ChiefExecResult{
			SessionID: "main-untainted-sess",
			Output:    chiefVrnActionsOutput("Основной ход без taint", true, nil),
		}, nil
	}}
	f.app.coordination().SetCoordinatorChiefExecutor(exec)

	rec := f.doOperator(t, http.MethodPost, "/api/coordinator/chief/wake", coordination.CoordinatorChiefWakeRequest{Instruction: "проверь состояние", IncludeIntake: true})
	if rec.Code != http.StatusOK {
		t.Fatalf("wake = %d %s", rec.Code, rec.Body.String())
	}
	var resp coordination.CoordinatorChiefWakeResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Session.CliSessionID != "main-untainted-sess" || resp.Session.TurnCount != 1 {
		t.Fatalf("main session tainted or mutated by ephemeral turn: %+v", resp.Session)
	}
	if resp.EphemeralTurn == nil || len(resp.Cards) != 1 || resp.Cards[0].Kind != coordinator.CardKindTriageIntake {
		t.Fatalf("expected ephemeral turn + 1 triage_intake card, got %+v", resp)
	}
	reqs := exec.snapshotReqs()
	if len(reqs) != 2 || reqs[0].Ephemeral || !reqs[1].Ephemeral {
		t.Fatalf("expected [main, ephemeral] turns, got %d reqs", len(reqs))
	}
}

func TestCoordinatorChiefCardDecideDigest409Contour3AndSSE(t *testing.T) {
	f := newChiefFixture(t)
	taskKey := f.createApprovedTask(t, "P1 · Chief Contour 3 dispatch", []string{"pkg/a.go"})
	statusRec := f.doOperator(t, http.MethodPost, "/api/coordinator/refresh", nil)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("refresh = %d %s", statusRec.Code, statusRec.Body.String())
	}
	var coordStatus coordination.CoordinatorStatusResponse
	_ = json.Unmarshal(statusRec.Body.Bytes(), &coordStatus)
	if len(coordStatus.Dispatches) == 0 {
		t.Fatalf("expected pending dispatch for %s", taskKey)
	}
	dispatchID := coordStatus.Dispatches[0].ID

	// Subscribe to operator SSE stream to verify coordinator_turn and coordinator_card delivery.
	sseCh := make(chan StreamEvent, 32)
	sseCtx, cancelSSE := context.WithCancel(t.Context())
	defer cancelSSE()
	go func() {
		_ = f.app.stream.Ensure().Subscribe(sseCtx, sse.Subscription{Client: &coordination.CoordinatorSSEAdapter{Events: sseCh}, Topics: []string{sseTopicOperator}})
	}()

	f.app.coordination().SetCoordinatorChiefExecutor(newContour3CardExecutor(taskKey, dispatchID))

	wakeResp := mustWakeChief(t, f, "подготовь карточки")
	if len(wakeResp.Cards) != 3 {
		t.Fatalf("expected 3 cards, got %d (rejected=%v)", len(wakeResp.Cards), wakeResp.RejectedCards)
	}
	dispatchCard, _, planCard := wakeResp.Cards[0], wakeResp.Cards[1], wakeResp.Cards[2]

	// 1. Edit plan card with override_payload -> status=edited & updated proposed_action.
	editRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", planCard.ID), coordination.CoordinatorCardDecideRequest{
		Decision: "edit", ExpectedStateDigest: wakeResp.StateDigest,
		OverridePayload: json.RawMessage(`{"paths":["pkg/a.go","pkg/b.go"]}`), Note: "расширили границы",
	})
	if editRec.Code != http.StatusOK || !strings.Contains(editRec.Body.String(), `"status":"edited"`) {
		t.Fatalf("edit plan card = %d %s", editRec.Code, editRec.Body.String())
	}

	// 2. Wrong expected_state_digest returns 409 Conflict without starting workers.
	badRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", dispatchCard.ID), coordination.CoordinatorCardDecideRequest{
		Decision: "accept", ExpectedStateDigest: "stale-digest",
	})
	if badRec.Code != http.StatusConflict || f.sup.startedCount() != 0 {
		t.Fatalf("expected 409 & 0 started workers, got code=%d started=%d body=%s", badRec.Code, f.sup.startedCount(), badRec.Body.String())
	}

	// 3. Tripping FailFastBreaker changes state_digest -> stale card returns 409 and becomes expired.
	q := dbgen.New(f.app.db)
	_, _ = q.CoordinatorSetPausedByBreaker(t.Context(), "test breaker tripped")
	staleRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", dispatchCard.ID), coordination.CoordinatorCardDecideRequest{
		Decision: "accept", ExpectedStateDigest: dispatchCard.StateDigest,
	})
	if staleRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 after breaker changed state_digest, got %d %s", staleRec.Code, staleRec.Body.String())
	}
	if exp, _ := q.CoordinatorCardGetByID(t.Context(), dispatchCard.ID); exp.Status != coordinator.CardStatusExpired {
		t.Fatalf("expected stale card marked expired, got %q", exp.Status)
	}

	// 4. Re-wake while breaker tripped -> Contour 3 blocks dispatch_batch (409), then reset_breaker clears it.
	wb := mustWakeChief(t, f, "обнови карточки")
	blkRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", findCardByKind(t, wb.Cards, coordinator.CardKindDispatchBatch).ID), coordination.CoordinatorCardDecideRequest{
		Decision: "accept", ExpectedStateDigest: wb.StateDigest,
	})
	if blkRec.Code != http.StatusConflict || f.sup.startedCount() != 0 {
		t.Fatalf("expected Contour 3 breaker 409, got %d started=%d", blkRec.Code, f.sup.startedCount())
	}
	rstRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", findCardByKind(t, wb.Cards, coordinator.CardKindRecoveryAction).ID), coordination.CoordinatorCardDecideRequest{
		Decision: "accept", ExpectedStateDigest: wb.StateDigest,
	})
	if rstRec.Code != http.StatusOK {
		t.Fatalf("recovery_action reset_breaker = %d %s", rstRec.Code, rstRec.Body.String())
	}

	// 5. Re-wake after breaker reset -> Intervention Budget defers low-risk P2 plan_proposal while allowing dispatch_batch;
	//    accept dispatch_batch starts worker via Contour 3 MWIS + Supervisor; reject recovery_action card.
	wr := mustWakeChief(t, f, "запуск готов")
	if wr.DeferredCount < 1 {
		t.Fatalf("expected low-risk P2 card to be deferred by Intervention Budget, got deferred=%d", wr.DeferredCount)
	}
	okRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", findCardByKind(t, wr.Cards, coordinator.CardKindDispatchBatch).ID), coordination.CoordinatorCardDecideRequest{
		Decision: "accept", ExpectedStateDigest: wr.StateDigest, Note: "одобрено",
	})
	if okRec.Code != http.StatusOK || f.sup.startedCount() != 1 {
		t.Fatalf("accept dispatch_batch = %d started=%d body=%s", okRec.Code, f.sup.startedCount(), okRec.Body.String())
	}
	if rejRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", findCardByKind(t, wr.Cards, coordinator.CardKindRecoveryAction).ID), coordination.CoordinatorCardDecideRequest{Decision: "reject", Note: "не нужно"}); rejRec.Code != http.StatusOK {
		t.Fatalf("reject recovery card = %d %s", rejRec.Code, rejRec.Body.String())
	}
	if listRec := f.doOperator(t, http.MethodGet, "/api/coordinator/cards?status=accepted", nil); listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), "dispatch_batch") {
		t.Fatalf("GET /api/coordinator/cards?status=accepted = %d %s", listRec.Code, listRec.Body.String())
	}
	assertSeenChiefSSE(t, sseCh)
}

func newContour3CardExecutor(taskKey string, dispatchID int64) *stubChiefExecutor {
	return &stubChiefExecutor{fn: func(_ context.Context, _ coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{
			SessionID: "sess-c3",
			Output: chiefVrnActionsOutput("Карточки для Контура 3", false, []coordinator.ActionCardDraft{
				{
					Kind: coordinator.CardKindDispatchBatch, Priority: 1, RiskLevel: coordinator.RiskMedium,
					DedupeKey: fmt.Sprintf("dispatch:%s:R1", taskKey), TaskKey: taskKey, PartKey: "R1",
					Title: "Запустить R1 через MWIS", Rationale: []string{fmt.Sprintf("%s dispatch:%d", taskKey, dispatchID)},
					ProposedAction: json.RawMessage(fmt.Sprintf(`{"dispatch_ids":[%d],"profile_id":"claude"}`, dispatchID)),
				},
				{
					Kind: coordinator.CardKindRecoveryAction, Priority: 0, RiskLevel: coordinator.RiskHigh,
					DedupeKey: "recovery:breaker", Title: "Сбросить FailFastBreaker",
					Rationale:      []string{fmt.Sprintf("%s dispatch:%d", taskKey, dispatchID)},
					Foil:           "Оставить на паузе: очередь остановится до ручного сброса",
					ProposedAction: json.RawMessage(`{"action":"reset_breaker"}`),
				},
				{
					Kind: coordinator.CardKindPlanProposal, Priority: 2, RiskLevel: coordinator.RiskLow,
					DedupeKey: "plan:edit-reject", TaskKey: taskKey, Title: "Черновик плана",
					Rationale: []string{taskKey}, ProposedAction: json.RawMessage(`{"paths":["pkg/a.go"]}`),
				},
			}),
		}, nil
	}}
}

func mustWakeChief(t *testing.T, f *coordTestFixture, instr string) coordination.CoordinatorChiefWakeResponse {
	t.Helper()
	rec := f.doOperator(t, http.MethodPost, "/api/coordinator/chief/wake", coordination.CoordinatorChiefWakeRequest{Instruction: instr})
	if rec.Code != http.StatusOK {
		t.Fatalf("wake(%q) = %d %s", instr, rec.Code, rec.Body.String())
	}
	var resp coordination.CoordinatorChiefWakeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func findCardByKind(t *testing.T, cards []coordination.CoordinatorActionCardView, kind string) coordination.CoordinatorActionCardView {
	t.Helper()
	for _, c := range cards {
		if c.Kind == kind {
			return c
		}
	}
	t.Fatalf("card with kind=%q not found in %+v", kind, cards)
	return coordination.CoordinatorActionCardView{}
}

func assertSeenChiefSSE(t *testing.T, sseCh <-chan StreamEvent) {
	t.Helper()
	seenTurn, seenCard := false, false
	deadline := time.After(500 * time.Millisecond)
	for !(seenTurn && seenCard) {
		select {
		case ev := <-sseCh:
			if ev.Kind == "coordinator_turn" {
				seenTurn = true
			} else if ev.Kind == "coordinator_card" {
				seenCard = true
			}
		case <-deadline:
			t.Fatalf("missing SSE events: seenTurn=%v seenCard=%v", seenTurn, seenCard)
		}
	}
}

func startWriteTimeoutTestServer(t *testing.T, handler http.Handler, writeTimeout time.Duration) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler, WriteTimeout: writeTimeout}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(l) }()
	t.Cleanup(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		<-done
	})
	return l.Addr().String()
}

func postJSONWithAuth(t *testing.T, client *http.Client, url, bearer string, payload any) (int, []byte) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST %s failed (WriteTimeout regression): %v", url, err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read body for POST %s: %v", url, err)
	}
	return res.StatusCode, body
}

func TestCoordinatorChiefWakeExtendsWriteTimeout(t *testing.T) {
	f := newChiefFixture(t)
	f.app.coordination().SetCoordinatorChiefExecutor(&stubChiefExecutor{fn: func(ctx context.Context, _ coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		select {
		case <-time.After(300 * time.Millisecond):
		case <-ctx.Done():
			return coordinator.ChiefExecResult{}, ctx.Err()
		}
		return coordinator.ChiefExecResult{
			SessionID: "slow-chief-sess",
			Output:    chiefVrnActionsOutput("Долгий ход завершён", true, nil),
		}, nil
	}})
	f.app.coordination().SetCoordinatorIntakeExecutor(stubDeskIntakeExec{fn: func(ctx context.Context, _ coordinator.RunnerProfile, _ string) (string, error) {
		select {
		case <-time.After(300 * time.Millisecond):
		case <-ctx.Done():
			return "", ctx.Err()
		}
		raw, _ := json.Marshal(coordinator.ChunkExtract{
			ChunkIndex: 0, SuggestedTaskKey: "VRN-400", Intent: "bug_report",
			Claims: []coordinator.IntakeClaim{{Statement: "Медленный синхронный intake", QuoteSpan: coordinator.QuoteSpan{Start: 0, End: 10}, Polarity: "asserts"}},
		})
		return string(raw), nil
	}})

	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := l.Addr().String()
	srv := &http.Server{Handler: f.app.Handler(host), WriteTimeout: 120 * time.Millisecond}
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve(l) }()
	t.Cleanup(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		<-serveDone
	})

	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}
	token := f.app.OperatorToken()

	wakeCode, wakeBody := postJSONWithAuth(t, client, "http://"+host+"/api/coordinator/chief/wake", token, coordination.CoordinatorChiefWakeRequest{Instruction: "медленный ход"})
	if wakeCode != http.StatusOK {
		t.Fatalf("POST /api/coordinator/chief/wake = %d %s", wakeCode, string(wakeBody))
	}
	var wakeResp coordination.CoordinatorChiefWakeResponse
	if err := json.Unmarshal(wakeBody, &wakeResp); err != nil || wakeResp.Session.CliSessionID != "slow-chief-sess" {
		t.Fatalf("unexpected wake response: err=%v resp=%+v body=%s", err, wakeResp, string(wakeBody))
	}

	enqCode, enqBody := postJSONWithAuth(t, client, "http://"+host+"/api/coordinator/intake/enqueue", token, coordination.CoordinatorIntakeEnqueueRequest{
		SourceKind: "eml", SourceRef: "eml:slow", Body: "Тело синхронного intake", Confidentiality: "public", Sync: true,
	})
	if enqCode != http.StatusAccepted {
		t.Fatalf("POST /api/coordinator/intake/enqueue = %d %s", enqCode, string(enqBody))
	}
	var intakeResp coordination.CoordinatorIntakeJobView
	if err := json.Unmarshal(enqBody, &intakeResp); err != nil || intakeResp.Status != coordinator.IntakeStatusCompleted {
		t.Fatalf("unexpected intake response: err=%v resp=%+v body=%s", err, intakeResp, string(enqBody))
	}

	mwHost := startWriteTimeoutTestServer(t, longRunningWriteDeadlineMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})), 120*time.Millisecond)
	mwCode, mwBody := postJSONWithAuth(t, client, "http://"+mwHost+"/api/coordinator/intake", "", map[string]any{})
	if mwCode != http.StatusOK || strings.TrimSpace(string(mwBody)) != `{"ok":true}` {
		t.Fatalf("POST /api/coordinator/intake = %d %s, want 200 {\"ok\":true}", mwCode, string(mwBody))
	}
	if isLongRunningWriteRoute(http.MethodGet, "/api/coordinator/chief/wake") ||
		isLongRunningWriteRoute(http.MethodPost, "/api/coordinator/status") {
		t.Fatal("non-long-running routes must not extend WriteDeadline")
	}
}

func TestCoordinatorCustomTaskPrefixScheduleAndActiveRuns(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	f.git("switch", "main")
	head := desktest.WriteAndCommit(t, repo.Path, ".vernier/policy.yaml", "version: 1\nproject:\n  task_prefix: APP\n", "policy")
	t1 := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "APP provider"}, 200)
	f.post(t, Command{Action: "plan", Task: t1, Rows: []Criteria{{Text: "R1", Paths: []string{"a.go"}}, {Text: "R2", Paths: []string{"b.go"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	k1 := fmt.Sprintf("APP-%d", f.Tasks[0].Number)
	f.git("switch", "-C", "feat/r1", "main")
	run := criticalAccept(t, &f.client, Command{Action: "start", Task: t1, Part: "R1", Root: repo.Path, Branch: "feat/r1", SHA: head, Holder: "alice"})
	if st, err := f.app.coordination().CoordinatorEngine().Status(t.Context()); err != nil || len(st.ManualRuns) != 1 || st.ManualRuns[0].TaskKey != k1 {
		t.Fatalf("Status manual runs = %+v, err = %v", st.ManualRuns, err)
	}
	sha := desktest.WriteAndCommit(t, repo.Path, "a.go", "package p\n", "r1")
	f.post(t, Command{Action: "submit", Task: t1, Part: "R1", Root: repo.Path, Branch: "feat/r1", Run: run.Run, SHA: sha, Body: "done"}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Parts[0].Request}, 200)
	t2 := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "APP consumer"}, 200)
	f.post(t, Command{Action: "plan", Task: t2, Rows: []Criteria{{Text: "R1", Paths: []string{"c.go"}, Depends: []string{k1 + ":R1"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[1].Request}, 200)
	k2 := fmt.Sprintf("APP-%d", f.Tasks[1].Number)
	snap, coordRep, err := f.app.coordination().CoordinatorEngine().BuildScheduleSnapshot(t.Context())
	if err != nil || snap.TaskPrefix != "APP" || len(coordRep.Compatible) != 2 || len(coordRep.Waiting) != 0 {
		t.Fatalf("Coordinator snapshot/report = prefix=%q compat=%+v waiting=%+v err=%v", snap.TaskPrefix, coordRep.Compatible, coordRep.Waiting, err)
	}
	if chiefRep, err := f.app.coordination().ChiefEngine().ComputeScheduleReport(t.Context()); err != nil || len(chiefRep.Compatible) != 2 || len(chiefRep.Waiting) != 0 || chiefRep.Compatible[0].Task != k1 || chiefRep.Compatible[1].Task != k2 {
		t.Fatalf("Chief report = compat=%+v waiting=%+v err=%v", chiefRep.Compatible, chiefRep.Waiting, err)
	}
}
