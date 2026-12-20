package coordination_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/transaction"
	"vernier/internal/schedule"
	"vernier/internal/security"
)

func wakeSingleChiefCard(t *testing.T, f *coordTestFixture, draft coordinator.ActionCardDraft) coordination.CoordinatorActionCardView {
	t.Helper()
	f.app.coordination().SetCoordinatorChiefExecutor(&stubChiefExecutor{fn: func(context.Context, coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{
			SessionID: "sess-fresh-" + draft.DedupeKey,
			Output:    chiefVrnActionsOutput("card "+draft.DedupeKey, false, []coordinator.ActionCardDraft{draft}),
		}, nil
	}})
	resp := mustWakeChief(t, f, "card "+draft.DedupeKey)
	if len(resp.Cards) != 1 {
		t.Fatalf("expected 1 card for %s, got %+v rejected=%v deferred=%d", draft.DedupeKey, resp.Cards, resp.RejectedCards, resp.DeferredCount)
	}
	return resp.Cards[0]
}

func assertDecideConflictExpired(t *testing.T, f *coordTestFixture, q *dbgen.Queries, card coordination.CoordinatorActionCardView, wantStatus string) {
	t.Helper()
	rec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", card.ID), coordination.CoordinatorCardDecideRequest{
		Decision: "accept", ExpectedStateDigest: card.StateDigest,
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for %s (#%d), got %d %s", card.Kind, card.ID, rec.Code, rec.Body.String())
	}
	row, err := q.CoordinatorCardGetByID(t.Context(), card.ID)
	if err != nil {
		t.Fatalf("get card #%d: %v", card.ID, err)
	}
	if row.Status != wantStatus {
		t.Fatalf("card %s (#%d) status=%q, want %q", card.Kind, card.ID, row.Status, wantStatus)
	}
}

func TestCoordinatorChiefCanonicalDigestStabilizesWaitingAndIgnoresRev(t *testing.T) {
	settings := dbgen.CoordinatorSetting{Mode: coordinator.ModeSuggest, PausedByBreaker: false, WaveUsed: 1}
	dispatches := []dbgen.CoordinatorDispatch{
		{ID: 10, TaskKey: "VRN-10", PartKey: "R1", PlanVersion: 1, Status: coordinator.DispatchPendingConfirm},
		{ID: 20, TaskKey: "VRN-20", PartKey: "R1", PlanVersion: 2, Status: coordinator.DispatchRunning},
	}
	reportA := schedule.Report{
		Compatible: []schedule.Part{
			{Task: "VRN-10", Part: "R1", Plan: 1, Paths: []string{"pkg/b.go", "pkg/a.go"}},
		},
		Waiting: []schedule.Waiting{
			{
				Task: "VRN-30", Part: "R1", Plan: 1,
				Reason:      "Пересечение с VRN-20 R1; rev 100 transient git text",
				UnblockHint: "vrn agent plan VRN-30 -rev 100 -impact R1 ...",
				Unblock:     &schedule.UnblockHint{Action: "narrow_scope", Command: "vrn agent plan VRN-30 -rev 100", Hint: "hint A"},
				Reasons: []schedule.Reason{
					{Code: "pending_result", Message: "Пересечение с VRN-20 R1. Проверьте основу в Git."},
					{Code: "path_conflict", Message: "путь занят (rev 100)"},
				},
			},
			{
				Task: "VRN-25", Part: "R2", Plan: 3,
				Reason:  "зависимость R1 не принята",
				Reasons: []schedule.Reason{{Code: "dependency", Message: "зависимость R1 не принята"}},
			},
		},
	}
	reportB := schedule.Report{
		Compatible: []schedule.Part{
			{Task: "VRN-10", Part: "R1", Plan: 1, Paths: []string{"pkg/a.go", "pkg/b.go"}},
		},
		Waiting: []schedule.Waiting{
			{
				Task: "VRN-25", Part: "R2", Plan: 3,
				Reason:      "completely different prose about dependency R1",
				UnblockHint: "different unblock hint text -rev 999",
				Reasons:     []schedule.Reason{{Code: "dependency", Message: "other prose"}},
			},
			{
				Task: "VRN-30", Part: "R1", Plan: 1,
				Reason:      "Совершенно другой текст причины ожидания -rev 999",
				UnblockHint: "vrn agent plan VRN-30 -rev 999 -impact R1 ...",
				Unblock:     &schedule.UnblockHint{Action: "narrow_scope", Command: "vrn agent plan VRN-30 -rev 999", Hint: "hint B"},
				Reasons: []schedule.Reason{
					{Code: "path_conflict", Message: "другой текст конфликта"},
					{Code: "pending_result", Message: "другой текст git ошибки"},
					{Code: "path_conflict", Message: "дублирующийся код"},
				},
			},
		},
	}

	dA := coord.CanonicalStateDigest(settings, dispatches, reportA, nil)
	dB := coord.CanonicalStateDigest(settings, []dbgen.CoordinatorDispatch{dispatches[1], dispatches[0]}, reportB, nil)
	if dA != dB {
		t.Fatalf("digest must ignore prose, UnblockHint, and ordering:\nA=%s\nB=%s", dA, dB)
	}

	reportChangedCode := reportB
	reportChangedCode.Waiting = append([]schedule.Waiting(nil), reportB.Waiting...)
	reportChangedCode.Waiting[0].Reasons = []schedule.Reason{{Code: "critical_l3", Message: "l3"}}
	if dCode := coord.CanonicalStateDigest(settings, dispatches, reportChangedCode, nil); dCode == dA {
		t.Fatal("expected canonical digest to change when waiting reason code changes")
	}
	if dBreaker := coord.CanonicalStateDigest(dbgen.CoordinatorSetting{Mode: coordinator.ModePaused, PausedByBreaker: true, WaveUsed: 1}, dispatches, reportA, nil); dBreaker == dA {
		t.Fatal("expected canonical digest to change when breaker trips")
	}
	if dTaint := coord.CanonicalStateDigest(settings, dispatches, reportA, []string{"mail:untrusted"}); dTaint == dA {
		t.Fatal("expected canonical digest to change when taint is active")
	}
}

func TestCoordinatorChiefCardFreshnessSurvivesUnrelatedChurnAndReasonText(t *testing.T) {
	f := newChiefFixture(t)
	q := dbgen.New(f.app.db)
	taskAID := f.createApprovedTask(t, "P1 · Target task A", []string{"pkg/a.go"})
	taskBID := f.createApprovedTask(t, "P1 · Unrelated task B", []string{"pkg/b.go"})
	_ = f.createApprovedTask(t, "P2 · Waiting task overlapping B", []string{"pkg/b.go"})

	statusRec := f.doOperator(t, http.MethodPost, "/api/coordinator/refresh", nil)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("refresh = %d %s", statusRec.Code, statusRec.Body.String())
	}
	var coordStatus coordination.CoordinatorStatusResponse
	if err := json.Unmarshal(statusRec.Body.Bytes(), &coordStatus); err != nil {
		t.Fatal(err)
	}
	var dispatchA, dispatchB int64
	var taskA string
	for _, d := range coordStatus.Dispatches {
		switch d.TaskID {
		case taskAID:
			dispatchA = d.ID
			taskA = d.TaskKey
		case taskBID:
			dispatchB = d.ID
		}
	}
	if dispatchA == 0 || dispatchB == 0 || taskA == "" {
		t.Fatalf("expected pending dispatches for %s and %s, got %+v", taskAID, taskBID, coordStatus.Dispatches)
	}

	f.app.coordination().SetCoordinatorChiefExecutor(&stubChiefExecutor{fn: func(context.Context, coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{
			SessionID: "sess-fresh-churn",
			Output: chiefVrnActionsOutput("Карточки для проверки freshness", false, []coordinator.ActionCardDraft{
				{
					Kind: coordinator.CardKindDispatchBatch, Priority: 1, RiskLevel: coordinator.RiskMedium,
					DedupeKey: "dispatch:" + taskA + ":R1", TaskKey: taskA, PartKey: "R1",
					Title: "Запустить " + taskA, Rationale: []string{fmt.Sprintf("%s dispatch:%d", taskA, dispatchA)},
					ProposedAction: json.RawMessage(fmt.Sprintf(`{"dispatch_ids":[%d],"profile_id":"claude"}`, dispatchA)),
				},
				{
					Kind: coordinator.CardKindPlanProposal, Priority: 1, RiskLevel: coordinator.RiskMedium,
					DedupeKey: "plan:" + taskA, TaskKey: taskA, Title: "План " + taskA,
					Rationale: []string{taskA}, ProposedAction: json.RawMessage(`{"note":"plan"}`),
				},
				{
					Kind: coordinator.CardKindUnblockConflict, Priority: 1, RiskLevel: coordinator.RiskMedium,
					DedupeKey: "unblock:" + taskA, TaskKey: taskA, Title: "Разблокировать конфликт",
					Rationale: []string{taskA}, ProposedAction: json.RawMessage(`{"action":"narrow_scope"}`),
				},
				{
					Kind: coordinator.CardKindTriageIntake, Priority: 1, RiskLevel: coordinator.RiskMedium,
					DedupeKey: "triage:" + taskA, TaskKey: taskA, Title: "Разобрать intake",
					Rationale: []string{taskA}, ProposedAction: json.RawMessage(`{"source_ref":"eml:1"}`),
				},
				{
					Kind: coordinator.CardKindEscalationL3, Priority: 0, RiskLevel: coordinator.RiskHigh,
					DedupeKey: "esc:" + taskA, TaskKey: taskA, Title: "Эскалация L3",
					Rationale:      []string{fmt.Sprintf("%s dispatch:%d", taskA, dispatchA)},
					Foil:           "Альтернатива: отложить до ревью",
					ProposedAction: json.RawMessage(`{"note":"escalate"}`),
				},
			}),
		}, nil
	}})

	wakeResp := mustWakeChief(t, f, "подготовь карточки")
	if len(wakeResp.Cards) != 5 {
		t.Fatalf("expected 5 cards, got %d (rejected=%v deferred=%d)", len(wakeResp.Cards), wakeResp.RejectedCards, wakeResp.DeferredCount)
	}
	revBefore := f.currentRev(t)

	// Unrelated rev churn + unrelated active dispatch start & finish + waiting Reason text change.
	_ = f.createApprovedTask(t, "P2 · Unrelated task C", []string{"pkg/c.go"})
	appB := f.doOperator(t, http.MethodPost, "/api/coordinator/dispatches/approve", coordination.CoordinatorApproveRequest{
		IDs: []int64{dispatchB}, ProfileID: "claude",
	})
	if appB.Code != http.StatusOK {
		t.Fatalf("approve unrelated dispatchB = %d %s", appB.Code, appB.Body.String())
	}
	exitZero := int32(0)
	if _, err := q.CoordinatorFinishDispatch(t.Context(), dbgen.CoordinatorFinishDispatchParams{
		ID: dispatchB, Status: coordinator.DispatchCompleted, ExitCode: &exitZero,
	}); err != nil {
		t.Fatalf("finish unrelated dispatchB: %v", err)
	}
	if revAfter := f.currentRev(t); revAfter <= revBefore {
		t.Fatalf("expected rev to advance during churn: before=%d after=%d", revBefore, revAfter)
	}

	for _, card := range wakeResp.Cards {
		rec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", card.ID), coordination.CoordinatorCardDecideRequest{
			Decision: "accept", ExpectedStateDigest: card.StateDigest, Note: "valid after churn",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("accept %s (#%d) failed after unrelated churn: code=%d body=%s", card.Kind, card.ID, rec.Code, rec.Body.String())
		}
	}
	if f.sup.startedCount() < 2 {
		t.Fatalf("expected both unrelated dispatchB and target dispatchA started, got %d", f.sup.startedCount())
	}
}

func TestCoordinatorChiefCardFreshnessFailsClosedOnBreakerPausedAndMismatch(t *testing.T) {
	f := newChiefFixture(t)
	q := dbgen.New(f.app.db)
	taskA := f.createApprovedTask(t, "P1 · Safety breaker task", []string{"pkg/a.go"})
	_ = f.doOperator(t, http.MethodPost, "/api/coordinator/refresh", nil)
	st := f.getStatus(t)
	if len(st.Dispatches) == 0 {
		t.Fatal("expected pending dispatch")
	}
	dispatchPayload := json.RawMessage(fmt.Sprintf(`{"dispatch_ids":[%d],"profile_id":"claude"}`, st.Dispatches[0].ID))

	// 1. Mismatched expected_state_digest != card.StateDigest -> 409 and card stays pending.
	cardMismatch := wakeSingleChiefCard(t, f, coordinator.ActionCardDraft{
		Kind: coordinator.CardKindPlanProposal, Priority: 1, RiskLevel: coordinator.RiskMedium,
		DedupeKey: "safety:mismatch", TaskKey: taskA, Title: "Mismatch card",
		Rationale: []string{taskA}, ProposedAction: json.RawMessage(`{"step":"1"}`),
	})
	misRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", cardMismatch.ID), coordination.CoordinatorCardDecideRequest{
		Decision: "accept", ExpectedStateDigest: "wrong-digest-value",
	})
	if misRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on mismatched expected_state_digest, got %d %s", misRec.Code, misRec.Body.String())
	}
	if row, _ := q.CoordinatorCardGetByID(t.Context(), cardMismatch.ID); row.Status != coordinator.CardStatusPending {
		t.Fatalf("mismatched expected_state_digest must not expire card, got status=%q", row.Status)
	}

	// 2. FailFastBreaker tripping -> blocks worker-dispatching cards (409 + expired), allows non-dispatch cards.
	cardBreakerDispatch := wakeSingleChiefCard(t, f, coordinator.ActionCardDraft{
		Kind: coordinator.CardKindDispatchBatch, Priority: 1, RiskLevel: coordinator.RiskMedium,
		DedupeKey: "safety:breaker:dispatch", TaskKey: taskA, PartKey: "R1", Title: "Breaker dispatch",
		Rationale: []string{taskA}, ProposedAction: dispatchPayload,
	})
	cardBreakerPlan := wakeSingleChiefCard(t, f, coordinator.ActionCardDraft{
		Kind: coordinator.CardKindPlanProposal, Priority: 1, RiskLevel: coordinator.RiskMedium,
		DedupeKey: "safety:breaker:plan", TaskKey: taskA, Title: "Breaker plan",
		Rationale: []string{taskA}, ProposedAction: json.RawMessage(`{"step":"2"}`),
	})
	if _, err := q.CoordinatorSetPausedByBreaker(t.Context(), "breaker tripped in test"); err != nil {
		t.Fatalf("trip breaker: %v", err)
	}
	assertDecideConflictExpired(t, f, q, cardBreakerDispatch, coordinator.CardStatusExpired)
	planRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", cardBreakerPlan.ID), coordination.CoordinatorCardDecideRequest{
		Decision: "accept", ExpectedStateDigest: cardBreakerPlan.StateDigest,
	})
	if planRec.Code != http.StatusOK {
		t.Fatalf("non-dispatch plan_proposal must succeed while breaker tripped, got %d %s", planRec.Code, planRec.Body.String())
	}

	// 3. Manual mode=paused -> blocks dispatch_batch and recovery retry/resume (409 + expired), allows non-dispatch cards.
	cur, _ := q.CoordinatorGetSettings(t.Context())
	_, _ = q.CoordinatorUpdateSettings(t.Context(), dbgen.CoordinatorUpdateSettingsParams{
		Mode: coordinator.ModeSuggest, MaxParallel: cur.MaxParallel, WaveBudget: cur.WaveBudget,
		DefaultProfile: cur.DefaultProfile, PauseReason: "", PausedByBreaker: false,
	})
	cardPausedDispatch := wakeSingleChiefCard(t, f, coordinator.ActionCardDraft{
		Kind: coordinator.CardKindDispatchBatch, Priority: 1, RiskLevel: coordinator.RiskMedium,
		DedupeKey: "safety:paused:dispatch", TaskKey: taskA, PartKey: "R1", Title: "Paused dispatch",
		Rationale: []string{taskA}, ProposedAction: dispatchPayload,
	})
	cardPausedRetry := wakeSingleChiefCard(t, f, coordinator.ActionCardDraft{
		Kind: coordinator.CardKindRecoveryAction, Priority: 1, RiskLevel: coordinator.RiskMedium,
		DedupeKey: "safety:paused:retry", TaskKey: taskA, PartKey: "R1", Title: "Paused retry",
		Rationale:      []string{taskA},
		ProposedAction: json.RawMessage(fmt.Sprintf(`{"action":"retry","dispatch_id":%d}`, st.Dispatches[0].ID)),
	})
	cardPausedResume := wakeSingleChiefCard(t, f, coordinator.ActionCardDraft{
		Kind: coordinator.CardKindRecoveryAction, Priority: 1, RiskLevel: coordinator.RiskMedium,
		DedupeKey: "safety:paused:resume", TaskKey: taskA, PartKey: "R1", Title: "Paused resume",
		Rationale:      []string{taskA},
		ProposedAction: json.RawMessage(fmt.Sprintf(`{"action":"resume","dispatch_id":%d}`, st.Dispatches[0].ID)),
	})
	cardPausedUnblock := wakeSingleChiefCard(t, f, coordinator.ActionCardDraft{
		Kind: coordinator.CardKindUnblockConflict, Priority: 1, RiskLevel: coordinator.RiskMedium,
		DedupeKey: "safety:paused:unblock", TaskKey: taskA, Title: "Paused unblock",
		Rationale: []string{taskA}, ProposedAction: json.RawMessage(`{"action":"narrow"}`),
	})
	_, _ = q.CoordinatorUpdateSettings(t.Context(), dbgen.CoordinatorUpdateSettingsParams{
		Mode: coordinator.ModePaused, MaxParallel: cur.MaxParallel, WaveBudget: cur.WaveBudget,
		DefaultProfile: cur.DefaultProfile, PauseReason: "manual pause", PausedByBreaker: false,
	})
	assertDecideConflictExpired(t, f, q, cardPausedDispatch, coordinator.CardStatusExpired)
	assertDecideConflictExpired(t, f, q, cardPausedRetry, coordinator.CardStatusExpired)
	assertDecideConflictExpired(t, f, q, cardPausedResume, coordinator.CardStatusExpired)
	unblockRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", cardPausedUnblock.ID), coordination.CoordinatorCardDecideRequest{
		Decision: "accept", ExpectedStateDigest: cardPausedUnblock.StateDigest,
	})
	if unblockRec.Code != http.StatusOK {
		t.Fatalf("non-dispatch unblock_conflict must succeed while paused, got %d %s", unblockRec.Code, unblockRec.Body.String())
	}
	if f.sup.startedCount() != 0 {
		t.Fatalf("no workers should start under safety conflicts, got %d", f.sup.startedCount())
	}
}

func TestCoordinatorChiefCardFreshnessFailsClosedOnActiveTaint(t *testing.T) {
	f := newChiefFixture(t)
	q := dbgen.New(f.app.db)
	taskA := f.createApprovedTask(t, "P1 · Safety taint target", []string{"pkg/a.go"})
	_ = f.doOperator(t, http.MethodPost, "/api/coordinator/refresh", nil)
	st := f.getStatus(t)
	if len(st.Dispatches) == 0 {
		t.Fatal("expected pending dispatch")
	}
	dispatchPayload := json.RawMessage(fmt.Sprintf(`{"dispatch_ids":[%d],"profile_id":"claude"}`, st.Dispatches[0].ID))

	cardTaintDispatch := wakeSingleChiefCard(t, f, coordinator.ActionCardDraft{
		Kind: coordinator.CardKindDispatchBatch, Priority: 1, RiskLevel: coordinator.RiskMedium,
		DedupeKey: "safety:taint:dispatch", TaskKey: taskA, PartKey: "R1", Title: "Taint dispatch",
		Rationale: []string{taskA}, ProposedAction: dispatchPayload,
	})
	cardTaintUnblock := wakeSingleChiefCard(t, f, coordinator.ActionCardDraft{
		Kind: coordinator.CardKindUnblockConflict, Priority: 1, RiskLevel: coordinator.RiskMedium,
		DedupeKey: "safety:taint:unblock", TaskKey: taskA, Title: "Taint unblock",
		Rationale: []string{taskA}, ProposedAction: json.RawMessage(`{"action":"wait"}`),
	})

	taskTaint := f.createApprovedTask(t, "P1 · Tainted run host", []string{"pkg/c.go"})
	repo := f.app.repos[f.app.project]
	out, err := exec.CommandContext(t.Context(), "git", "-C", repo.Path, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("git rev-parse HEAD: %v", err)
	}
	wtDir := repo.Path + "/.worktrees/taint-fresh"
	if err := exec.CommandContext(t.Context(), "git", "-C", repo.Path, "worktree", "add", "-b", "feat/taint-fresh", wtDir).Run(); err != nil {
		t.Fatalf("git worktree add: %v", err)
	}
	startRec := f.doOperator(t, http.MethodPost, "/api/action", Command{
		Action: "start", Task: taskTaint, Part: "R1", Repo: repo.Key,
		Root: wtDir, Branch: "feat/taint-fresh", SHA: strings.TrimSpace(string(out)),
		Holder: "taint-holder", Rev: f.currentRev(t),
	})
	if startRec.Code != http.StatusOK {
		t.Fatalf("start = %d %s", startRec.Code, startRec.Body.String())
	}
	var started transaction.Result
	_ = json.Unmarshal(startRec.Body.Bytes(), &started)
	taintRec := f.doOperator(t, http.MethodPost, "/api/action", Command{
		Action: "taint_run", Task: taskTaint, Run: started.Run,
		TrustLevel: string(security.TrustUntrustedExternal), TaintSource: "mail:suspicious.eml",
		Rev: f.currentRev(t),
	})
	if taintRec.Code != http.StatusOK {
		t.Fatalf("taint_run = %d %s", taintRec.Code, taintRec.Body.String())
	}

	assertDecideConflictExpired(t, f, q, cardTaintDispatch, coordinator.CardStatusExpired)
	assertDecideConflictExpired(t, f, q, cardTaintUnblock, coordinator.CardStatusExpired)
	if f.sup.startedCount() != 0 {
		t.Fatalf("no workers should start under active taint, got %d", f.sup.startedCount())
	}
}

func TestCoordinatorChiefCardFreshnessCardScopedDispatchAndRecovery(t *testing.T) {
	f := newChiefFixture(t)
	q := dbgen.New(f.app.db)
	taskAID := f.createApprovedTask(t, "P1 · Scoped target A", []string{"pkg/a.go"})
	_ = f.doOperator(t, http.MethodPost, "/api/coordinator/refresh", nil)
	st := f.getStatus(t)
	if len(st.Dispatches) == 0 {
		t.Fatal("expected pending dispatch")
	}
	dispatchA, taskA := st.Dispatches[0].ID, st.Dispatches[0].TaskKey
	_ = taskAID

	// 1. dispatch_batch expires (409) when its own target dispatch leaves pending_confirm.
	dbCard := wakeSingleChiefCard(t, f, coordinator.ActionCardDraft{
		Kind: coordinator.CardKindDispatchBatch, Priority: 1, RiskLevel: coordinator.RiskMedium,
		DedupeKey: "scoped:dispatch:gone", TaskKey: taskA, PartKey: "R1", Title: "Dispatch A",
		Rationale:      []string{taskA},
		ProposedAction: json.RawMessage(fmt.Sprintf(`{"dispatch_ids":[%d],"profile_id":"claude"}`, dispatchA)),
	})
	if _, err := q.CoordinatorSkipDispatch(t.Context(), dispatchA); err != nil {
		t.Fatalf("skip dispatchA: %v", err)
	}
	assertDecideConflictExpired(t, f, q, dbCard, coordinator.CardStatusExpired)

	// 2. recovery_action (retry) survives unrelated churn while target dispatch is skipped/failed.
	retryCard := wakeSingleChiefCard(t, f, coordinator.ActionCardDraft{
		Kind: coordinator.CardKindRecoveryAction, Priority: 1, RiskLevel: coordinator.RiskMedium,
		DedupeKey: "scoped:retry:ok", TaskKey: taskA, PartKey: "R1", Title: "Retry skipped dispatch",
		Rationale:      []string{fmt.Sprintf("%s dispatch:%d", taskA, dispatchA)},
		ProposedAction: json.RawMessage(fmt.Sprintf(`{"action":"retry","dispatch_id":%d,"profile_id":"claude"}`, dispatchA)),
	})
	_ = f.createApprovedTask(t, "P2 · Unrelated churn during retry", []string{"pkg/b.go"})
	retryRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", retryCard.ID), coordination.CoordinatorCardDecideRequest{
		Decision: "accept", ExpectedStateDigest: retryCard.StateDigest,
	})
	if retryRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid retry recovery_action after churn, got %d %s", retryRec.Code, retryRec.Body.String())
	}

	// 3. recovery_action (retry) expires (409) when target dispatch is already completed.
	exitZero := int32(0)
	_, _ = q.CoordinatorFinishDispatch(t.Context(), dbgen.CoordinatorFinishDispatchParams{
		ID: dispatchA, Status: coordinator.DispatchCompleted, ExitCode: &exitZero,
	})
	staleRetryCard := wakeSingleChiefCard(t, f, coordinator.ActionCardDraft{
		Kind: coordinator.CardKindRecoveryAction, Priority: 1, RiskLevel: coordinator.RiskMedium,
		DedupeKey: "scoped:retry:stale", TaskKey: taskA, PartKey: "R1", Title: "Retry completed dispatch",
		Rationale:      []string{fmt.Sprintf("%s dispatch:%d", taskA, dispatchA)},
		ProposedAction: json.RawMessage(fmt.Sprintf(`{"action":"retry","dispatch_id":%d}`, dispatchA)),
	})
	assertDecideConflictExpired(t, f, q, staleRetryCard, coordinator.CardStatusExpired)

	// 4. recovery_action (reset_breaker): works under churn while tripped; expires if already reset.
	_, _ = q.CoordinatorSetPausedByBreaker(t.Context(), "trip for reset test")
	resetCard := wakeSingleChiefCard(t, f, coordinator.ActionCardDraft{
		Kind: coordinator.CardKindRecoveryAction, Priority: 0, RiskLevel: coordinator.RiskHigh,
		DedupeKey: "scoped:reset:ok", TaskKey: taskA, Title: "Reset tripped breaker",
		Rationale:      []string{taskA},
		Foil:           "Оставить паузу до ручной проверки",
		ProposedAction: json.RawMessage(`{"action":"reset_breaker"}`),
	})
	_ = f.createApprovedTask(t, "P2 · Unrelated churn during breaker", []string{"pkg/c.go"})
	resetRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/cards/%d/decide", resetCard.ID), coordination.CoordinatorCardDecideRequest{
		Decision: "accept", ExpectedStateDigest: resetCard.StateDigest,
	})
	if resetRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on reset_breaker while tripped after churn, got %d %s", resetRec.Code, resetRec.Body.String())
	}
	staleResetCard := wakeSingleChiefCard(t, f, coordinator.ActionCardDraft{
		Kind: coordinator.CardKindRecoveryAction, Priority: 0, RiskLevel: coordinator.RiskHigh,
		DedupeKey: "scoped:reset:stale", TaskKey: taskA, Title: "Reset cleared breaker",
		Rationale:      []string{taskA},
		Foil:           "Ничего не делать",
		ProposedAction: json.RawMessage(`{"action":"reset_breaker"}`),
	})
	assertDecideConflictExpired(t, f, q, staleResetCard, coordinator.CardStatusExpired)
}

func TestCoordinatorChiefBuildStateSnapshotMergesManualActiveRuns(t *testing.T) {
	f := newChiefFixture(t)
	q := dbgen.New(f.app.db)
	taskCoordID := f.createApprovedTask(t, "P1 · Coordinator run", []string{"pkg/a.go"})
	taskManualID := f.createApprovedTask(t, "P1 · Manual run", []string{"pkg/b.go"})
	_ = f.doOperator(t, http.MethodPost, "/api/coordinator/refresh", nil)
	st := f.getStatus(t)
	var coordDispatch coordination.CoordinatorDispatch
	for _, d := range st.Dispatches {
		if d.TaskID == taskCoordID {
			coordDispatch = d
			break
		}
	}
	if coordDispatch.ID == 0 {
		t.Fatalf("expected pending dispatch for %s, got %+v", taskCoordID, st.Dispatches)
	}
	appRec := f.doOperator(t, http.MethodPost, "/api/coordinator/dispatches/approve", coordination.CoordinatorApproveRequest{
		IDs: []int64{coordDispatch.ID}, ProfileID: "claude",
	})
	if appRec.Code != http.StatusOK {
		t.Fatalf("approve coordDispatch = %d %s", appRec.Code, appRec.Body.String())
	}

	// Start a manual run via /api/action (simulating manual `vrn agent start`) on taskManualID.
	repo := f.app.repos[f.app.project]
	headSHA := runExecGit(t, repo.Path, "rev-parse", "HEAD")
	wtDir := repo.Path + "/.worktrees/manual-active"
	runExecGit(t, repo.Path, "worktree", "add", "-b", "feat/manual-active", wtDir)
	startRec := f.doOperator(t, http.MethodPost, "/api/action", Command{
		Action: "start", Task: taskManualID, Part: "R1", Repo: repo.Key,
		Root: wtDir, Branch: "feat/manual-active", SHA: headSHA, Holder: "manual-holder", Rev: f.currentRev(t),
	})
	if startRec.Code != http.StatusOK {
		t.Fatalf("manual start = %d %s", startRec.Code, startRec.Body.String())
	}
	var started transaction.Result
	_ = json.Unmarshal(startRec.Body.Bytes(), &started)

	snap, err := f.app.coordination().ChiefEngine().BuildStateSnapshot(t.Context(), q)
	if err != nil {
		t.Fatalf("buildStateSnapshot: %v", err)
	}
	var sawCoord, sawManual int
	for _, r := range snap.Schedule.Active {
		if r.TaskKey == coordDispatch.TaskKey && r.PartKey == "R1" {
			sawCoord++
			if r.DispatchID != coordDispatch.ID {
				t.Fatalf("coordinator run lost dispatch_id: %+v", r)
			}
		}
		if r.WorkRunID == started.Run && r.Holder == "manual-holder" {
			sawManual++
			if r.Status != "active" || r.Branch != "feat/manual-active" || r.DispatchID != 0 {
				t.Fatalf("unexpected manual active run projection: %+v", r)
			}
		}
	}
	if sawCoord != 1 || sawManual != 1 {
		t.Fatalf("expected 1 coord run and 1 manual run without duplicates, got coord=%d manual=%d active=%+v", sawCoord, sawManual, snap.Schedule.Active)
	}

	// Verify buildChiefActiveRuns deduplicates both by TaskKey:PartKey and by WorkRunID.
	_, merged := coord.BuildChiefActiveRuns(
		[]dbgen.CoordinatorDispatch{
			{ID: 10, WorkRunID: 101, TaskKey: "VRN-10", PartKey: "R1", Holder: "w1", Status: coordinator.DispatchRunning, Branch: "feat/10"},
			{ID: 11, WorkRunID: 0, TaskKey: "VRN-11", PartKey: "R1", Holder: "w2", Status: coordinator.DispatchPendingConfirm},
		},
		[]schedule.Active{
			{Task: "VRN-10", Part: "R1", Run: 101, Holder: "w1", Branch: "feat/10"},
			{Task: "VRN-10-DUP-RUN", Part: "R2", Run: 101, Holder: "w1", Branch: "feat/10"},
			{Task: "VRN-11", Part: "R1", Run: 202, Holder: "manual-11", Branch: "feat/11"},
		},
	)
	if len(merged) != 2 || merged[0].DispatchID != 10 || merged[1].WorkRunID != 202 || merged[1].Status != "active" {
		t.Fatalf("unexpected deduped active runs: %+v", merged)
	}
}
