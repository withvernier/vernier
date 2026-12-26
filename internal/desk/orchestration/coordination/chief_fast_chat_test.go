package coordination_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
)

func seedFastChatSessionWithTurn(t *testing.T, f *coordTestFixture, cliSessionID string) dbgen.CoordinatorSession {
	t.Helper()
	q := dbgen.New(f.app.db)
	ctx := t.Context()
	_ = q.CoordinatorEnsureSettings(ctx)
	if _, err := q.CoordinatorChiefUpdateSettings(ctx, dbgen.CoordinatorChiefUpdateSettingsParams{
		ChiefEnabled: false, ChiefProfile: "agy", IntakeProfile: "claude",
		CoalesceWindowMs: 3000, MaxTurnsPerSession: 10, InterventionBudgetPct: 50,
	}); err != nil {
		t.Fatalf("update chief settings: %v", err)
	}
	sess, err := q.CoordinatorChiefCreateSession(ctx, dbgen.CoordinatorChiefCreateSessionParams{
		ProjectKey:   f.app.coordination().ChiefEngine().ProjectKey(),
		ProfileID:    "agy",
		CliSessionID: cliSessionID,
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	turn, err := q.CoordinatorChiefInsertTurn(ctx, dbgen.CoordinatorChiefInsertTurnParams{
		SessionID:           sess.ID,
		TriggerBatchID:      "seed-prev-turn",
		TriggerKinds:        []byte(`["operator_message"]`),
		TriggerRev:          1,
		InputDigest:         "seed-digest",
		PacketBytes:         128,
		OperatorInstruction: "какая задача в работе?",
	})
	if err != nil {
		t.Fatalf("insert prior turn: %v", err)
	}
	if _, err := q.CoordinatorChiefFinishTurn(ctx, dbgen.CoordinatorChiefFinishTurnParams{
		ID:          turn.ID,
		Status:      coordinator.TurnStatusCompleted,
		TurnSummary: "Сейчас активна VRN-1298 R2.",
	}); err != nil {
		t.Fatalf("finish prior turn: %v", err)
	}
	return sess
}

func TestChiefFastChatRoutesConversationalQuestionWithAgyFast(t *testing.T) {
	f := newChiefFixture(t)
	sess := seedFastChatSessionWithTurn(t, f, "main-resume-cli-sess")

	f.app.coordination().CoordinatorEngine().SetRunnerProfile("agy-fast", coordinator.RunnerProfile{
		Label: "Antigravity Fast", Binary: "agy", Args: []string{"-m", "flash", "-p={{prompt}}"},
		Parser: coordinator.ParserClaudeJSONL, PromptMode: coordinator.PromptModeArg,
	})

	exec := &stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{
			SessionID: "ephemeral-fast-sess-must-not-stick",
			Usage:     coordinator.TokenUsage{Model: "flash", InputTokens: 120, OutputTokens: 35},
			Output:    "Я могу показывать состояние очереди, объяснять блокировки и готовить карточки действий.",
		}, nil
	}}
	f.app.coordination().SetCoordinatorChiefExecutor(exec)

	eng := f.app.coordination().ChiefEngine()
	for _, tc := range []struct {
		name string
		req  coordination.CoordinatorChiefWakeRequest
	}{
		{name: "web ui question", req: coordination.CoordinatorChiefWakeRequest{Instruction: "что ты умеешь?"}},
		{name: "telegram force wake", req: coordination.CoordinatorChiefWakeRequest{Instruction: "что ты умеешь?", IncludeIntake: false, Force: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := eng.Wake(t.Context(), tc.req)
			if err != nil {
				t.Fatalf("Wake(%s) failed: %v", tc.name, err)
			}
			if resp.Turn.Status != coordinator.TurnStatusCompleted {
				t.Fatalf("turn status = %q, want completed", resp.Turn.Status)
			}
			if !strings.Contains(resp.Turn.TurnSummary, "Я могу показывать состояние очереди") {
				t.Fatalf("unexpected TurnSummary = %q", resp.Turn.TurnSummary)
			}
			if !resp.Silent || len(resp.Cards) != 0 || resp.EphemeralTurn != nil {
				t.Fatalf("expected silent fast chat with no cards/intake, got silent=%v cards=%d eph=%v", resp.Silent, len(resp.Cards), resp.EphemeralTurn)
			}
			if resp.Session.CliSessionID != "main-resume-cli-sess" {
				t.Fatalf("fast chat mutated session cli_session_id = %q, want main-resume-cli-sess", resp.Session.CliSessionID)
			}
		})
	}

	reqs := exec.snapshotReqs()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 fast chat calls, got %d", len(reqs))
	}
	for i, req := range reqs {
		if !req.Ephemeral {
			t.Fatalf("req[%d].Ephemeral = false, want true", i)
		}
		if req.ResumeSessionID != "" {
			t.Fatalf("req[%d].ResumeSessionID = %q, want empty", i, req.ResumeSessionID)
		}
		if req.Timeout != coordinator.DefaultChiefFastChatTimeout {
			t.Fatalf("req[%d].Timeout = %s, want %s", i, req.Timeout, coordinator.DefaultChiefFastChatTimeout)
		}
		if req.ProfileID != "agy-fast" {
			t.Fatalf("req[%d].ProfileID = %q, want agy-fast", i, req.ProfileID)
		}
		if !strings.Contains(req.Prompt, "Fast Chat mode") || !strings.Contains(req.Prompt, "Сейчас активна VRN-1298 R2.") {
			t.Fatalf("req[%d].Prompt missing Fast Chat prompt or recent turns:\n%s", i, req.Prompt)
		}
	}

	dbSess, err := dbgen.New(f.app.db).CoordinatorChiefGetActiveSession(t.Context(), eng.ProjectKey())
	if err != nil {
		t.Fatalf("get active session: %v", err)
	}
	if dbSess.ID != sess.ID || dbSess.CliSessionID != "main-resume-cli-sess" {
		t.Fatalf("persisted session cli_session_id changed: got %+v", dbSess)
	}

	var telCount int
	if err := f.app.db.QueryRow(t.Context(),
		`SELECT COUNT(*) FROM ctx_next.run_telemetry WHERE actor_kind = 'chief' AND runner_profile = 'agy-fast' AND status = 'completed'`,
	).Scan(&telCount); err != nil {
		t.Fatalf("query chief fast chat telemetry: %v", err)
	}
	if telCount != 2 {
		t.Fatalf("chief fast chat telemetry count = %d, want 2", telCount)
	}
}

func TestChiefFastChatUnwrapsVrnActionsReply(t *testing.T) {
	f := newChiefFixture(t)
	_ = seedFastChatSessionWithTurn(t, f, "main-cli-unwrap")

	exec := &stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		if !req.Ephemeral {
			return coordinator.ChiefExecResult{}, errors.New("expected ephemeral fast chat request")
		}
		return coordinator.ChiefExecResult{
			Output: chiefVrnActionsOutput("В работе одна задача без блокеров.", true, nil),
		}, nil
	}}
	f.app.coordination().SetCoordinatorChiefExecutor(exec)

	resp, err := f.app.coordination().ChiefEngine().Wake(t.Context(), coordination.CoordinatorChiefWakeRequest{
		Instruction: "что сейчас в работе?",
	})
	if err != nil {
		t.Fatalf("Wake: %v", err)
	}
	if resp.Turn.TurnSummary != "В работе одна задача без блокеров." {
		t.Fatalf("TurnSummary = %q, want extracted summary without vrn-actions wrapper", resp.Turn.TurnSummary)
	}
}

func TestChiefFastChatBypassesForActionDirectivesAndPinnedProfile(t *testing.T) {
	f := newChiefFixture(t)
	_ = seedFastChatSessionWithTurn(t, f, "main-cli-directive")

	exec := &stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{
			SessionID: "main-cli-directive",
			Output: chiefVrnActionsOutput("Карточка создана", false, []coordinator.ActionCardDraft{{
				Kind:           coordinator.CardKindPlanProposal,
				Priority:       1,
				RiskLevel:      coordinator.RiskLow,
				DedupeKey:      "plan:VRN-1298:fast-bypass",
				TaskKey:        "VRN-1298",
				Title:          "Запустить волну VRN-1298",
				Rationale:      []string{"VRN-1298"},
				ProposedAction: json.RawMessage(`{"action":"draft"}`),
			}}),
		}, nil
	}}
	f.app.coordination().SetCoordinatorChiefExecutor(exec)
	eng := f.app.coordination().ChiefEngine()

	resp, err := eng.Wake(t.Context(), coordination.CoordinatorChiefWakeRequest{
		Instruction: "запусти волну и создай карточки",
	})
	if err != nil {
		t.Fatalf("Wake action directive: %v", err)
	}
	if len(resp.Cards) != 1 || resp.Silent {
		t.Fatalf("expected 1 action card from main turn, got cards=%d silent=%v", len(resp.Cards), resp.Silent)
	}

	if _, err := eng.Wake(t.Context(), coordination.CoordinatorChiefWakeRequest{
		Instruction: "что ты умеешь?",
		ProfileID:   "claude",
	}); err != nil {
		t.Fatalf("Wake pinned profile: %v", err)
	}

	if _, err := eng.Wake(t.Context(), coordination.CoordinatorChiefWakeRequest{
		Instruction:   "что ты умеешь?",
		IncludeIntake: true,
	}); err != nil {
		t.Fatalf("Wake include_intake: %v", err)
	}

	reqs := exec.snapshotReqs()
	if len(reqs) != 3 {
		t.Fatalf("expected 3 main-turn requests, got %d", len(reqs))
	}
	for i, req := range reqs {
		if req.Ephemeral {
			t.Fatalf("req[%d].Ephemeral = true, want false (main turn)", i)
		}
		if req.ResumeSessionID != "main-cli-directive" {
			t.Fatalf("req[%d].ResumeSessionID = %q, want main-cli-directive", i, req.ResumeSessionID)
		}
	}
}

func TestChiefFastChatFallsBackToMainTurnOnFailure(t *testing.T) {
	cases := []struct {
		name      string
		fastRes   coordinator.ChiefExecResult
		fastErr   error
		wantState string
	}{
		{
			name:      "executor error",
			fastRes:   coordinator.ChiefExecResult{ExitCode: 1},
			fastErr:   errors.New("agy-fast unavailable"),
			wantState: coordinator.TurnStatusFailed,
		},
		{
			name:      "empty reply",
			fastRes:   coordinator.ChiefExecResult{Output: "   \n\t "},
			fastErr:   nil,
			wantState: coordinator.TurnStatusFailed,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newChiefFixture(t)
			sess := seedFastChatSessionWithTurn(t, f, "main-cli-fallback")
			f.app.coordination().CoordinatorEngine().SetRunnerProfile("agy-fast", coordinator.RunnerProfile{
				Label: "Antigravity Fast", Binary: "agy", Args: []string{"-m", "flash", "-p={{prompt}}"},
				Parser: coordinator.ParserClaudeJSONL, PromptMode: coordinator.PromptModeArg,
			})

			call := 0
			exec := &stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
				call++
				if call == 1 {
					return tc.fastRes, tc.fastErr
				}
				return coordinator.ChiefExecResult{
					SessionID: "main-cli-fallback",
					Output:    chiefVrnActionsOutput("Ответ через основной контур", true, nil),
				}, nil
			}}
			f.app.coordination().SetCoordinatorChiefExecutor(exec)

			resp, err := f.app.coordination().ChiefEngine().Wake(t.Context(), coordination.CoordinatorChiefWakeRequest{
				Instruction: "почему висит VRN-1288?",
			})
			if err != nil {
				t.Fatalf("Wake fallback failed: %v", err)
			}
			if resp.Turn.Status != coordinator.TurnStatusCompleted || resp.Turn.TurnSummary != "Ответ через основной контур" {
				t.Fatalf("unexpected fallback response: %+v", resp.Turn)
			}

			reqs := exec.snapshotReqs()
			if len(reqs) != 2 {
				t.Fatalf("expected 2 executor calls (fast + main fallback), got %d", len(reqs))
			}
			if !reqs[0].Ephemeral || reqs[0].ResumeSessionID != "" || reqs[0].ProfileID != "agy-fast" {
				t.Fatalf("unexpected fast request: %+v", reqs[0])
			}
			if reqs[1].Ephemeral || reqs[1].ResumeSessionID != "main-cli-fallback" {
				t.Fatalf("unexpected fallback main request: %+v", reqs[1])
			}

			turns, err := dbgen.New(f.app.db).CoordinatorChiefListTurnsBySession(t.Context(), dbgen.CoordinatorChiefListTurnsBySessionParams{
				SessionID: sess.ID, Limit: 10,
			})
			if err != nil {
				t.Fatalf("list turns: %v", err)
			}
			var sawFailedFast bool
			for _, tr := range turns {
				if tr.Status == tc.wantState && tr.ID != resp.Turn.ID {
					sawFailedFast = true
				}
			}
			if !sawFailedFast {
				t.Fatalf("expected failed fast turn recorded before fallback, turns=%+v", turns)
			}
		})
	}
}

func TestChiefFastChatDoesNotFallbackOnCancellation(t *testing.T) {
	f := newChiefFixture(t)
	_ = seedFastChatSessionWithTurn(t, f, "main-cli-cancel")

	started := make(chan struct{})
	exec := &stubChiefExecutor{fn: func(ctx context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		close(started)
		<-ctx.Done()
		return coordinator.ChiefExecResult{}, ctx.Err()
	}}
	f.app.coordination().SetCoordinatorChiefExecutor(exec)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		<-started
		time.Sleep(15 * time.Millisecond)
		cancel()
	}()

	_, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{
		Instruction: "что сейчас в работе?",
	})
	if err == nil {
		t.Fatal("expected error when fast chat turn is cancelled")
	}
	if got := len(exec.snapshotReqs()); got != 1 {
		t.Fatalf("cancelled fast chat must not fall back to main turn; executor calls = %d, want 1", got)
	}
}
