package coordination_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
)

func TestCoordinatorChiefRejectsBareHexAndFabricatedReferences(t *testing.T) {
	f := newChiefFixture(t)
	taskKey := f.createApprovedTask(t, "P1 · Chief ref guard", []string{"pkg/a.go"})
	statusRec := f.doOperator(t, http.MethodPost, "/api/coordinator/refresh", nil)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("refresh = %d %s", statusRec.Code, statusRec.Body.String())
	}
	var coordStatus coordination.CoordinatorStatusResponse
	if err := json.Unmarshal(statusRec.Body.Bytes(), &coordStatus); err != nil || len(coordStatus.Dispatches) == 0 {
		t.Fatalf("expected pending dispatch for %s, got %+v err=%v", taskKey, coordStatus, err)
	}
	dispatchID := coordStatus.Dispatches[0].ID

	// Resolve real HEAD commit SHA from fixture repo.
	out, err := exec.CommandContext(t.Context(), "git", "-C", f.app.coordination().ChiefEngine().ProjectWorkDir(), "rev-parse", "HEAD").Output()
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
	f.app.coordination().SetCoordinatorChiefExecutor(&stubChiefExecutor{fn: func(context.Context, coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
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
	if coord.HasActiveTaintFailClosed(t.Context(), q) {
		t.Fatal("expected clean DB to return hasActiveTaintFailClosed=false")
	}
	if taints := coord.ActiveTaintsFailClosed(t.Context(), q); len(taints) != 0 {
		t.Fatalf("expected empty activeTaintsFailClosed on clean DB, got %v", taints)
	}

	// Cancelled context (non-ErrNoRows DB error) -> fail-closed blocked.
	cancelCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if !coord.HasActiveTaintFailClosed(cancelCtx, q) {
		t.Fatal("expected hasActiveTaintFailClosed=true on DB/context error")
	}
	if !coord.HasActiveTaskTaintFailClosed(cancelCtx, q, "00000000-0000-0000-0000-000000000001") {
		t.Fatal("expected hasActiveTaskTaintFailClosed=true on DB/context error")
	}
	if taints := coord.ActiveTaintsFailClosed(cancelCtx, q); len(taints) == 0 {
		t.Fatal("expected non-empty activeTaintsFailClosed on DB/context error")
	}
}

func TestRouteRecoveryActionContour3Returns400OnInvalidPayloadOrAction(t *testing.T) {
	f := newChiefFixture(t)

	// 1. Direct unit check on invalid JSON payload -> problem (HTTP 400).
	if err := coord.ValidateRecoveryActionPayload(json.RawMessage(`{invalid`)); err == nil {
		t.Fatal("expected error on invalid JSON in validateRecoveryActionPayload")
	}
	if err := coord.ValidateRecoveryActionPayload(json.RawMessage(`{"action":"unknown_op"}`)); err == nil {
		t.Fatal("expected error on unknown action in validateRecoveryActionPayload")
	}

	// 2. End-to-end HTTP check: unknown action in recovery_action card -> 400 Bad Request, card remains pending.
	f.app.coordination().SetCoordinatorChiefExecutor(&stubChiefExecutor{fn: func(context.Context, coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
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

	rec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", cardID), coordination.CoordinatorCardDecideRequest{
		Decision: "accept", ExpectedStateDigest: wakeResp.StateDigest,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected HTTP 400 for unknown recovery_action, got %d body=%s", rec.Code, rec.Body.String())
	}
}

const approveDispatchesPath = "/api/coordinator/dispatches/approve"

func pendingPair(t *testing.T, maxParallel int) (*coordTestFixture, []int64) {
	t.Helper()
	f := newCoordinatorFixture(t)
	f.createApprovedTask(t, "P1 · task A", []string{"pkg/a.go"})
	f.createApprovedTask(t, "P1 · task B", []string{"pkg/b.go"})
	status, err := f.app.coordination().CoordinatorEngine().UpdateMode(t.Context(), coordination.CoordinatorModeRequest{Mode: coordinator.ModeSuggest, MaxParallel: &maxParallel})
	if err != nil || status.ReadyCount != 2 || status.ActiveCount != 0 {
		t.Fatalf("expected two pending dispatches: %+v, %v", status, err)
	}
	return f, []int64{status.Dispatches[0].ID, status.Dispatches[1].ID}
}

func TestCoordinatorApproveBatchRejectsBeforeLaunch(t *testing.T) {
	for _, tc := range []struct {
		name        string
		limit, code int
	}{
		{"over capacity", 1, http.StatusBadRequest},
		{"missing id", 2, http.StatusNotFound},
		{"duplicate id", 2, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, ids := pendingPair(t, tc.limit)
			switch tc.name {
			case "missing id":
				ids[1] = -1
			case "duplicate id":
				ids[1] = ids[0]
			}
			rec := f.doOperator(t, http.MethodPost, approveDispatchesPath, coordination.CoordinatorApproveRequest{IDs: ids, ProfileID: "codex"})
			after := f.getStatus(t)
			if rec.Code != tc.code || f.sup.startedCount() != 0 || after.ActiveCount != 0 || after.ReadyCount != 2 {
				t.Fatalf("HTTP %d %s, started=%d active=%d ready=%d", rec.Code, rec.Body.String(), f.sup.startedCount(), after.ActiveCount, after.ReadyCount)
			}
		})
	}
}

type mixedLaunchSupervisor struct {
	*stubCoordinatorSupervisor
	q      *dbgen.Queries
	failID int64
}

func (s mixedLaunchSupervisor) StartDispatch(ctx context.Context, d coordination.CoordinatorDispatch, _ coordinator.RunnerProfile) error {
	if d.ID == s.failID {
		return errors.New("runner unavailable")
	}
	_, err := s.q.CoordinatorMarkDispatchRunning(ctx, dbgen.CoordinatorMarkDispatchRunningParams{ID: d.ID})
	return err
}

func TestCoordinatorApproveBatchReturnsActualOutcomes(t *testing.T) {
	f, ids := pendingPair(t, 2)
	f.app.coordination().SetCoordinatorSupervisor(mixedLaunchSupervisor{f.sup, dbgen.New(f.app.db), ids[1]})
	var result coordination.CoordinatorDispatchesResponse
	f.mustOperatorJSON(t, http.MethodPost, approveDispatchesPath, coordination.CoordinatorApproveRequest{IDs: ids, ProfileID: "codex"}, &result)
	rows := result.Dispatches
	if len(rows) != 2 || rows[0].ID != ids[0] || rows[0].Status != coordinator.DispatchRunning ||
		rows[1].ID != ids[1] || rows[1].Status != coordinator.DispatchFailed || rows[1].ErrorMessage != "runner unavailable" {
		t.Fatalf("missing launch outcomes: %+v", rows)
	}
}

func TestCoordinatorApproveBatchConcurrentLastSlot(t *testing.T) {
	f, ids := pendingPair(t, 1)
	c := f.app.coordination().CoordinatorEngine()
	results := make(chan error, len(ids))
	for _, id := range ids {
		go func() {
			_, err := c.ApproveDispatches(t.Context(), []int64{id}, "codex")
			results <- err
		}()
	}
	a, b := <-results, <-results
	if (a == nil) == (b == nil) || f.sup.startedCount() != 1 {
		t.Fatalf("expected one launch, got %d (errors %v, %v)", f.sup.startedCount(), a, b)
	}
}

type cancelLaunchSupervisor struct {
	*stubCoordinatorSupervisor
	cancel context.CancelFunc
}

func (s cancelLaunchSupervisor) StartDispatch(ctx context.Context, d coordination.CoordinatorDispatch, p coordinator.RunnerProfile) error {
	s.cancel()
	return s.stubCoordinatorSupervisor.StartDispatch(ctx, d, p)
}

func TestCoordinatorApproveBatchCancellationReleasesUnusedSlots(t *testing.T) {
	f, ids := pendingPair(t, 2)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.app.coordination().SetCoordinatorSupervisor(cancelLaunchSupervisor{f.sup, cancel})
	rows, err := f.app.coordination().CoordinatorEngine().ApproveDispatches(ctx, ids, "codex")
	if err != nil || len(rows) != 2 || rows[0].Status != coordinator.DispatchQueued ||
		rows[1].Status != coordinator.DispatchFailed || f.sup.startedCount() != 1 || f.getStatus(t).ActiveCount != 1 {
		t.Fatalf("unreported start or stranded reservation: %+v, %v", rows, err)
	}
}
