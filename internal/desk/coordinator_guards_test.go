package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
)

func TestCoordinatorChiefRejectsBareHexAndFabricatedReferences(t *testing.T) {
	f := newChiefFixture(t)
	taskKey := f.createApprovedTask(t, "P1 · Chief ref guard", []string{"pkg/a.go"})
	statusRec := f.doOperator(t, http.MethodPost, "/api/coordinator/refresh", nil)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("refresh = %d %s", statusRec.Code, statusRec.Body.String())
	}
	var coordStatus CoordinatorStatusResponse
	if err := json.Unmarshal(statusRec.Body.Bytes(), &coordStatus); err != nil || len(coordStatus.Dispatches) == 0 {
		t.Fatalf("expected pending dispatch for %s, got %+v err=%v", taskKey, coordStatus, err)
	}
	dispatchID := coordStatus.Dispatches[0].ID

	// Resolve real HEAD commit SHA from fixture repo.
	out, err := exec.CommandContext(t.Context(), "git", "-C", f.app.chiefEngine().projectWorkDir(), "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("git rev-parse HEAD: %v", err)
	}
	realSHA := strings.TrimSpace(string(out))

	// 1. Bare hex SHA without commit: prefix must fail ValidateActionCard.
	_, err = coordinator.ValidateActionCard(coordinator.ActionCardDraft{
		Kind: coordinator.CardKindEscalationL3, Priority: 0, RiskLevel: coordinator.RiskHigh,
		DedupeKey: "bare-hex", StateDigest: "d1", Title: "Bare hex",
		Rationale: []string{"suspect change " + realSHA[:10]}, Foil: "Alternative: wait",
	}, "d1")
	if err == nil {
		t.Fatal("expected bare hex SHA in rationale to be rejected by ValidateActionCard")
	}

	// 2. persistActionCards rejects fabricated task, dispatch, and commit refs,
	//    while accepting a high-risk card with real DB + Git references.
	f.app.SetCoordinatorChiefExecutor(&stubChiefExecutor{fn: func(context.Context, coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{
			SessionID: "sess-ref-guard",
			Output: chiefVrnActionsOutput("Проверка ссылок", false, []coordinator.ActionCardDraft{
				{
					Kind: coordinator.CardKindEscalationL3, Priority: 0, RiskLevel: coordinator.RiskHigh,
					DedupeKey: "fake:task", Title: "Выдуманная задача",
					Rationale: []string{"VRN-999999 заблокирована"}, Foil: "Альтернатива: проверить БД",
				},
				{
					Kind: coordinator.CardKindEscalationL3, Priority: 0, RiskLevel: coordinator.RiskHigh,
					DedupeKey: "fake:dispatch", Title: "Выдуманный dispatch",
					Rationale: []string{fmt.Sprintf("%s dispatch:999999", taskKey)}, Foil: "Альтернатива: проверить очередь",
				},
				{
					Kind: coordinator.CardKindEscalationL3, Priority: 0, RiskLevel: coordinator.RiskHigh,
					DedupeKey: "fake:commit", Title: "Выдуманный commit",
					Rationale: []string{"commit:deadbeef1234567"}, Foil: "Альтернатива: проверить git log",
				},
				{
					Kind: coordinator.CardKindEscalationL3, Priority: 0, RiskLevel: coordinator.RiskHigh,
					DedupeKey: "real:all", TaskKey: taskKey, Title: "Подтверждённая эскалация",
					Rationale: []string{fmt.Sprintf("%s dispatch:%d commit:%s", taskKey, dispatchID, realSHA[:12])},
					Foil:      "Альтернатива: отложить запуск до ручной проверки",
				},
			}),
		}, nil
	}})

	wakeResp := mustWakeChief(t, f, "проверь ссылки")
	if len(wakeResp.Cards) != 1 || wakeResp.Cards[0].DedupeKey != "real:all" {
		t.Fatalf("expected only real:all card to be persisted, got cards=%+v rejected=%v", wakeResp.Cards, wakeResp.RejectedCards)
	}
	if len(wakeResp.RejectedCards) != 3 {
		t.Fatalf("expected 3 fabricated cards rejected, got %d: %v", len(wakeResp.RejectedCards), wakeResp.RejectedCards)
	}
}

func TestHasActiveTaintFailClosedOnError(t *testing.T) {
	f := newChiefFixture(t)
	q := dbgen.New(f.app.db)

	// Clean DB (pgx.ErrNoRows) -> not blocked.
	if hasActiveTaintFailClosed(t.Context(), q) {
		t.Fatal("expected clean DB to return hasActiveTaintFailClosed=false")
	}
	if taints := activeTaintsFailClosed(t.Context(), q); len(taints) != 0 {
		t.Fatalf("expected empty activeTaintsFailClosed on clean DB, got %v", taints)
	}

	// Cancelled context (non-ErrNoRows DB error) -> fail-closed blocked.
	cancelCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if !hasActiveTaintFailClosed(cancelCtx, q) {
		t.Fatal("expected hasActiveTaintFailClosed=true on DB/context error")
	}
	if !hasActiveTaskTaintFailClosed(cancelCtx, q, "00000000-0000-0000-0000-000000000001") {
		t.Fatal("expected hasActiveTaskTaintFailClosed=true on DB/context error")
	}
	if taints := activeTaintsFailClosed(cancelCtx, q); len(taints) == 0 {
		t.Fatal("expected non-empty activeTaintsFailClosed on DB/context error")
	}
}

func TestRouteRecoveryActionContour3Returns400OnInvalidPayloadOrAction(t *testing.T) {
	f := newChiefFixture(t)

	// 1. Direct unit check on invalid JSON payload -> problem (HTTP 400).
	if err := validateRecoveryActionPayload(json.RawMessage(`{invalid`)); err == nil {
		t.Fatal("expected error on invalid JSON in validateRecoveryActionPayload")
	}
	if err := validateRecoveryActionPayload(json.RawMessage(`{"action":"unknown_op"}`)); err == nil {
		t.Fatal("expected error on unknown action in validateRecoveryActionPayload")
	}

	// 2. End-to-end HTTP check: unknown action in recovery_action card -> 400 Bad Request, card remains pending.
	f.app.SetCoordinatorChiefExecutor(&stubChiefExecutor{fn: func(context.Context, coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{
			SessionID: "sess-recovery-400",
			Output: chiefVrnActionsOutput("Неизвестный recovery_action", false, []coordinator.ActionCardDraft{{
				Kind: coordinator.CardKindRecoveryAction, Priority: 1, RiskLevel: coordinator.RiskMedium,
				DedupeKey: "recovery:unknown", Title: "Неизвестное восстановление",
				Rationale:      []string{"нужно проверить"},
				ProposedAction: json.RawMessage(`{"action":"drop_database"}`),
			}}),
		}, nil
	}})

	wakeResp := mustWakeChief(t, f, "проверь recovery")
	if len(wakeResp.Cards) != 1 {
		t.Fatalf("expected 1 recovery_action card, got %+v (rejected=%v)", wakeResp.Cards, wakeResp.RejectedCards)
	}
	cardID := wakeResp.Cards[0].ID

	rec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", cardID), CoordinatorCardDecideRequest{
		Decision: "accept", ExpectedStateDigest: wakeResp.StateDigest,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected HTTP 400 for unknown recovery_action, got %d body=%s", rec.Code, rec.Body.String())
	}
}
