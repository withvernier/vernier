package coordination_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
)

func TestCoordinatorChiefHistoryOperatorOnlyForbidden(t *testing.T) {
	f := newChiefFixture(t)
	routes := []string{
		"/api/coordinator/chief/turns",
		"/api/coordinator/chief/turns?session_id=1&limit=10",
		"/api/coordinator/chief/sessions",
		"/api/coordinator/chief/sessions?limit=5",
	}
	for _, path := range routes {
		agentRec := doDeskIntakeReq(t, f.handler, http.MethodGet, path, "agent", "", nil)
		if agentRec.Code != http.StatusForbidden {
			t.Errorf("agent GET %s = %d, want 403 (body=%s)", path, agentRec.Code, agentRec.Body.String())
		}
		connRec := doDeskIntakeReq(t, f.handler, http.MethodGet, path, "", f.app.ConnectorToken(), nil)
		if connRec.Code != http.StatusForbidden {
			t.Errorf("connector GET %s = %d, want 403 (body=%s)", path, connRec.Code, connRec.Body.String())
		}
		anonRec := doDeskIntakeReq(t, f.handler, http.MethodGet, path, "", "", nil)
		if anonRec.Code != http.StatusForbidden {
			t.Errorf("unknown GET %s = %d, want 403 (body=%s)", path, anonRec.Code, anonRec.Body.String())
		}
	}
}

func assertEmptyChiefHistory(t *testing.T, f *coordTestFixture) {
	t.Helper()
	emptyTurnsRec := f.doOperator(t, http.MethodGet, "/api/coordinator/chief/turns", nil)
	if emptyTurnsRec.Code != http.StatusOK {
		t.Fatalf("empty turns = %d %s", emptyTurnsRec.Code, emptyTurnsRec.Body.String())
	}
	if !strings.Contains(emptyTurnsRec.Body.String(), `"turns":[]`) || !strings.Contains(emptyTurnsRec.Body.String(), `"cards":[]`) {
		t.Fatalf("expected non-null empty arrays in turns response: %s", emptyTurnsRec.Body.String())
	}
	emptySessRec := f.doOperator(t, http.MethodGet, "/api/coordinator/chief/sessions", nil)
	if emptySessRec.Code != http.StatusOK {
		t.Fatalf("empty sessions = %d %s", emptySessRec.Code, emptySessRec.Body.String())
	}
	if !strings.Contains(emptySessRec.Body.String(), `"sessions":[]`) || !strings.Contains(emptySessRec.Body.String(), `"active_session_id":0`) {
		t.Fatalf("expected non-null empty sessions & active_session_id=0: %s", emptySessRec.Body.String())
	}
}

func newHistoryRoundTripExecutor() *stubChiefExecutor {
	call := 0
	return &stubChiefExecutor{fn: func(_ context.Context, _ coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		call++
		switch call {
		case 1:
			return coordinator.ChiefExecResult{
				SessionID: "cli-hist-1", Usage: coordinator.TokenUsage{InputTokens: 100, OutputTokens: 30},
				Output: chiefVrnActionsOutput("Ответ на первый вопрос", false, []coordinator.ActionCardDraft{{
					Kind: coordinator.CardKindPlanProposal, Priority: 1, RiskLevel: coordinator.RiskMedium,
					DedupeKey: "hist:plan:1", TaskKey: "VRN-456", Title: "План для сессии 1",
					Rationale: []string{"VRN-456"}, ProposedAction: json.RawMessage(`{"action":"draft"}`),
				}}),
			}, nil
		case 2:
			return coordinator.ChiefExecResult{
				SessionID: "cli-hist-1", Usage: coordinator.TokenUsage{InputTokens: 80, OutputTokens: 20},
				Output: chiefVrnActionsOutput("Ответ на второй вопрос (свёртка)", true, nil),
			}, nil
		default:
			return coordinator.ChiefExecResult{
				SessionID: "cli-hist-2", Usage: coordinator.TokenUsage{InputTokens: 60, OutputTokens: 15},
				Output: chiefVrnActionsOutput("Ответ в новой сессии", false, []coordinator.ActionCardDraft{{
					Kind: coordinator.CardKindPlanProposal, Priority: 1, RiskLevel: coordinator.RiskLow,
					DedupeKey: "hist:plan:2", TaskKey: "VRN-456", Title: "План для сессии 2",
					Rationale: []string{"VRN-456"}, ProposedAction: json.RawMessage(`{"action":"draft"}`),
				}}),
			}, nil
		}
	}}
}

func mustGetChiefTurns(t *testing.T, f *coordTestFixture, path string) coordination.CoordinatorChiefTurnsResponse {
	t.Helper()
	rec := f.doOperator(t, http.MethodGet, path, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body.String())
	}
	var resp coordination.CoordinatorChiefTurnsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return resp
}

func mustGetChiefSessions(t *testing.T, f *coordTestFixture, path string) coordination.CoordinatorChiefSessionsResponse {
	t.Helper()
	rec := f.doOperator(t, http.MethodGet, path, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body.String())
	}
	var resp coordination.CoordinatorChiefSessionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return resp
}

func TestCoordinatorChiefHistoryTurnsAndSessionsRoundTrip(t *testing.T) {
	f := newChiefFixture(t)
	q := dbgen.New(f.app.db)
	_ = q.CoordinatorEnsureSettings(t.Context())
	if _, err := q.CoordinatorChiefUpdateSettings(t.Context(), dbgen.CoordinatorChiefUpdateSettingsParams{
		ChiefEnabled: false, ChiefProfile: "claude", IntakeProfile: "claude",
		CoalesceWindowMs: 3000, MaxTurnsPerSession: 2, InterventionBudgetPct: 50,
	}); err != nil {
		t.Fatalf("update chief settings: %v", err)
	}
	assertEmptyChiefHistory(t, f)
	f.app.coordination().SetCoordinatorChiefExecutor(newHistoryRoundTripExecutor())

	instr1 := "  Первый запрос оператора по VRN-456  "
	instr2 := "Второй запрос, после которого сессия свернётся"
	instr3 := "Третий запрос в новой активной сессии"
	w1 := mustWakeChief(t, f, instr1)
	w2 := mustWakeChief(t, f, instr2)
	w3 := mustWakeChief(t, f, instr3)

	if w1.Turn.OperatorInstruction != strings.TrimSpace(instr1) {
		t.Fatalf("wake #1 operator_instruction = %q, want %q", w1.Turn.OperatorInstruction, strings.TrimSpace(instr1))
	}
	if w2.Session.Status != coordinator.SessionStatusCompacted || w3.Session.ID == w1.Session.ID {
		t.Fatalf("expected compaction between session 1 (%+v) and session 2 (%+v)", w2.Session, w3.Session)
	}

	statusRec := f.doOperator(t, http.MethodGet, "/api/coordinator/chief/status", nil)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("status = %d %s", statusRec.Code, statusRec.Body.String())
	}
	var statusResp coordination.CoordinatorChiefStatusResponse
	if err := json.Unmarshal(statusRec.Body.Bytes(), &statusResp); err != nil {
		t.Fatal(err)
	}
	if statusResp.LatestTurn == nil || statusResp.LatestTurn.OperatorInstruction != instr3 {
		t.Fatalf("status latest_turn.operator_instruction = %+v, want %q", statusResp.LatestTurn, instr3)
	}

	sessResp := mustGetChiefSessions(t, f, "/api/coordinator/chief/sessions")
	if sessResp.ActiveSessionID != w3.Session.ID || len(sessResp.Sessions) != 2 ||
		sessResp.Sessions[0].ID != w3.Session.ID || sessResp.Sessions[1].ID != w1.Session.ID ||
		sessResp.Sessions[1].Status != coordinator.SessionStatusCompacted {
		t.Fatalf("unexpected sessions response: %+v", sessResp)
	}

	activeTurns := mustGetChiefTurns(t, f, "/api/coordinator/chief/turns")
	if activeTurns.Session == nil || activeTurns.Session.ID != w3.Session.ID || len(activeTurns.Turns) != 1 ||
		activeTurns.Turns[0].OperatorInstruction != instr3 || len(activeTurns.Cards) != 1 ||
		activeTurns.Cards[0].TurnID != w3.Turn.ID || activeTurns.StateDigest == "" {
		t.Fatalf("unexpected active session turns: %+v", activeTurns)
	}

	s1Turns := mustGetChiefTurns(t, f, fmt.Sprintf("/api/coordinator/chief/turns?session_id=%d", w1.Session.ID))
	if s1Turns.Session == nil || s1Turns.Session.ID != w1.Session.ID || len(s1Turns.Turns) != 2 ||
		s1Turns.Turns[0].ID >= s1Turns.Turns[1].ID ||
		s1Turns.Turns[0].OperatorInstruction != strings.TrimSpace(instr1) ||
		s1Turns.Turns[1].OperatorInstruction != instr2 ||
		len(s1Turns.Cards) != 1 || s1Turns.Cards[0].TurnID != w1.Turn.ID || s1Turns.Cards[0].Title != "План для сессии 1" {
		t.Fatalf("unexpected session 1 chronological turns/cards: %+v", s1Turns)
	}

	if missingRec := f.doOperator(t, http.MethodGet, "/api/coordinator/chief/turns?session_id=999999", nil); missingRec.Code != http.StatusNotFound {
		t.Fatalf("unknown session_id = %d, want 404 (body=%s)", missingRec.Code, missingRec.Body.String())
	}

	if resetRec := f.doOperator(t, http.MethodPost, "/api/coordinator/chief/session/reset", coordination.CoordinatorChiefResetRequest{Reason: "пауза"}); resetRec.Code != http.StatusOK {
		t.Fatalf("reset = %d %s", resetRec.Code, resetRec.Body.String())
	}
	fallbackTurns := mustGetChiefTurns(t, f, "/api/coordinator/chief/turns")
	if fallbackTurns.Session == nil || fallbackTurns.Session.ID != w3.Session.ID {
		t.Fatalf("expected fallback to latest session %d, got %+v", w3.Session.ID, fallbackTurns.Session)
	}
	if sessAfterReset := mustGetChiefSessions(t, f, "/api/coordinator/chief/sessions"); sessAfterReset.ActiveSessionID != 0 {
		t.Fatalf("expected active_session_id=0 after reset, got %d", sessAfterReset.ActiveSessionID)
	}
}

func TestCoordinatorChiefWakeIncludeIntakeFalseAndLongInstruction(t *testing.T) {
	f := newChiefFixture(t)
	f.app.coordination().SetCoordinatorIntakeExecutor(stubDeskIntakeExec{fn: func(_ context.Context, _ coordinator.RunnerProfile, _ string) (string, error) {
		raw, _ := json.Marshal(coordinator.ChunkExtract{
			ChunkIndex: 0, SuggestedTaskKey: "VRN-456", Intent: "clarification",
			Claims: []coordinator.IntakeClaim{{Statement: "Новое публичное входящее сообщение", QuoteSpan: coordinator.QuoteSpan{Start: 0, End: 10}, Polarity: "asserts"}},
		})
		return string(raw), nil
	}})

	enqRec := f.doOperator(t, http.MethodPost, "/api/coordinator/intake/enqueue", coordination.CoordinatorIntakeEnqueueRequest{
		SourceKind: "eml", SourceRef: "eml:history-test", Body: "Публичное сообщение для проверки include_intake", Confidentiality: "public", Sync: true,
	})
	if enqRec.Code != http.StatusAccepted {
		t.Fatalf("enqueue intake = %d %s", enqRec.Code, enqRec.Body.String())
	}

	exec := &stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		if req.Ephemeral {
			return coordinator.ChiefExecResult{Output: chiefVrnActionsOutput("Синтез intake выполнен", true, nil)}, nil
		}
		return coordinator.ChiefExecResult{
			SessionID: "cli-intake-flag",
			Output:    chiefVrnActionsOutput("Основной ход выполнен", true, nil),
		}, nil
	}}
	f.app.coordination().SetCoordinatorChiefExecutor(exec)

	// 1. Explicit include_intake: false skips ephemeral intake turn and preserves a ~4000-byte UTF-8 instruction.
	longInstr := strings.Repeat("Подробная директива оператора по VRN-456. ", 55) // ~4125 UTF-8 bytes (>1024, <=8192)
	longInstrTrimmed := strings.TrimSpace(longInstr)
	if len(longInstrTrimmed) <= 1024 || len(longInstrTrimmed) > coordinator.MaxChiefOperatorInstructionBytes {
		t.Fatalf("unexpected longInstr byte length: %d", len(longInstrTrimmed))
	}
	recNoIntake := f.doOperator(t, http.MethodPost, "/api/coordinator/chief/wake", map[string]any{
		"instruction":    longInstr,
		"include_intake": false,
	})
	if recNoIntake.Code != http.StatusOK {
		t.Fatalf("wake(include_intake=false) = %d %s", recNoIntake.Code, recNoIntake.Body.String())
	}
	var respNoIntake coordination.CoordinatorChiefWakeResponse
	if err := json.Unmarshal(recNoIntake.Body.Bytes(), &respNoIntake); err != nil {
		t.Fatal(err)
	}
	if respNoIntake.EphemeralTurn != nil {
		t.Fatalf("expected ephemeral turn skipped when include_intake=false, got %+v", respNoIntake.EphemeralTurn)
	}
	if respNoIntake.Turn.OperatorInstruction != longInstrTrimmed {
		t.Fatalf("operator_instruction mismatch: got %d bytes, want %d bytes", len(respNoIntake.Turn.OperatorInstruction), len(longInstrTrimmed))
	}
	reqs := exec.snapshotReqs()
	if len(reqs) != 1 || reqs[0].Ephemeral || !strings.Contains(reqs[0].Prompt, longInstrTrimmed) {
		t.Fatalf("expected 1 main turn with full >1024-byte prompt, got %d reqs", len(reqs))
	}

	// 2. Omitted include_intake defaults to true (runs ephemeral intake), and >8192-byte instruction truncates cleanly on UTF-8 boundary.
	oversizedInstr := strings.Repeat("Кириллическая инструкция оператора! ", 150) // ~9450 UTF-8 bytes > 8192
	recDefaultIntake := f.doOperator(t, http.MethodPost, "/api/coordinator/chief/wake", map[string]any{
		"instruction": oversizedInstr,
	})
	if recDefaultIntake.Code != http.StatusOK {
		t.Fatalf("wake(default include_intake) = %d %s", recDefaultIntake.Code, recDefaultIntake.Body.String())
	}
	var respDefaultIntake coordination.CoordinatorChiefWakeResponse
	if err := json.Unmarshal(recDefaultIntake.Body.Bytes(), &respDefaultIntake); err != nil {
		t.Fatal(err)
	}
	if respDefaultIntake.EphemeralTurn == nil {
		t.Fatal("expected ephemeral intake turn to run when include_intake is omitted")
	}
	gotTrunc := respDefaultIntake.Turn.OperatorInstruction
	if len(gotTrunc) == 0 || len(gotTrunc) > coordinator.MaxChiefOperatorInstructionBytes || !utf8.ValidString(gotTrunc) {
		t.Fatalf("expected valid UTF-8 truncated instruction <= %d bytes, got len=%d valid=%v", coordinator.MaxChiefOperatorInstructionBytes, len(gotTrunc), utf8.ValidString(gotTrunc))
	}
	if len(exec.snapshotReqs()) != 3 {
		t.Fatalf("expected 3 total executor calls (1 main + 1 main + 1 ephemeral), got %d", len(exec.snapshotReqs()))
	}
}
