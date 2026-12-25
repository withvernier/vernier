package coordination_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/reviewpolicy"
)

func TestControlLevelNormalizersAndGateMatrix(t *testing.T) {
	// Control level normalization (including legacy aliases) across cumulative a0..a4.
	for raw, want := range map[string]string{
		"a0": coordination.ControlLevelA0, "A0": coordination.ControlLevelA0, "strict": coordination.ControlLevelA0,
		"a1": coordination.ControlLevelA1, "A1": coordination.ControlLevelA1,
		"a2": coordination.ControlLevelA2, "semi_auto": coordination.ControlLevelA2,
		"a3": coordination.ControlLevelA3, "A3": coordination.ControlLevelA3,
		"a4": coordination.ControlLevelA4, "green_autopilot": coordination.ControlLevelA4,
	} {
		got, ok := coordination.NormalizeControlLevel(raw)
		if !ok || got != want {
			t.Fatalf("NormalizeControlLevel(%q) = (%q, %v), want (%q, true)", raw, got, ok, want)
		}
	}
	for _, bad := range []string{"", "a5", "l3", "yolo"} {
		if got, ok := coordination.NormalizeControlLevel(bad); ok {
			t.Fatalf("NormalizeControlLevel(%q) unexpectedly accepted: %q", bad, got)
		}
	}

	// Gate stage normalization A0..A4 and legacy L0..L4 -> A0..A4.
	for raw, want := range map[string]string{
		"A0": "A0", "L0": "A0", "A1": "A1", "L1": "A1",
		"A2": "A2", "L2": "A2", "A3": "A3", "L3": "A3", "A4": "A4", "L4": "A4",
	} {
		got, ok := coordination.NormalizeGateStage(raw)
		if !ok || got != want {
			t.Fatalf("NormalizeGateStage(%q) = (%q, %v), want (%q, true)", raw, got, ok, want)
		}
	}

	a0Cfg := coordination.AutonomySettings{ControlLevel: coordination.ControlLevelA0}
	a1Cfg := coordination.AutonomySettings{ControlLevel: coordination.ControlLevelA1}
	a2Cfg := coordination.AutonomySettings{ControlLevel: coordination.ControlLevelA2}
	a3Cfg := coordination.AutonomySettings{ControlLevel: coordination.ControlLevelA3}
	a4Cfg := coordination.AutonomySettings{ControlLevel: coordination.ControlLevelA4}

	validAsk := coordination.AutonomyGateInput{
		Stage: "A1", ItemKind: "ask", TaskID: "t-1", PlanVersion: 1,
		Risk: reviewpolicy.RiskLow, CoordinatorActor: true, Answer: "CSV", AnswerValid: boolPtr(true),
	}
	if dec := coordination.EvaluateControlGate(a0Cfg, validAsk); dec.Allowed {
		t.Fatalf("A0 must block A1 ask: %+v", dec)
	}
	if dec := coordination.EvaluateControlGate(a1Cfg, validAsk); !dec.Allowed {
		t.Fatalf("A1 must allow low-risk coordinator ask: %+v", dec)
	}
	if dec := coordination.EvaluateControlGate(a4Cfg, validAsk); !dec.Allowed {
		t.Fatalf("A4 must allow low-risk coordinator ask: %+v", dec)
	}

	// A1 checks: structural invariants always fail closed; A3 blockers fail closed at A1/A2 and open at A3/A4.
	for _, tc := range []struct {
		name      string
		allowAtA3 bool
		mut       func(*coordination.AutonomyGateInput)
	}{
		{"without coordinator actor", false, func(in *coordination.AutonomyGateInput) { in.CoordinatorActor = false }},
		{"medium risk", true, func(in *coordination.AutonomyGateInput) { in.Risk = reviewpolicy.RiskMedium }},
		{"untrusted source", true, func(in *coordination.AutonomyGateInput) { in.SourceUntrusted = true }},
		{"empty answer", false, func(in *coordination.AutonomyGateInput) { in.Answer = "" }},
		{"invalid answer", false, func(in *coordination.AutonomyGateInput) { in.AnswerValid = boolPtr(false) }},
		{"tainted", true, func(in *coordination.AutonomyGateInput) { in.Tainted = true }},
		{"protected perimeter", true, func(in *coordination.AutonomyGateInput) { in.Paths = []string{"internal/security/taint.go"} }},
	} {
		in := validAsk
		tc.mut(&in)
		if dec := coordination.EvaluateControlGate(a2Cfg, in); dec.Allowed {
			t.Fatalf("A1 case %q must fail closed at A2: %+v", tc.name, dec)
		}
		if dec := coordination.EvaluateControlGate(a3Cfg, in); dec.Allowed != tc.allowAtA3 {
			t.Fatalf("A1 case %q at A3 got allowed=%v, want %v: %+v", tc.name, dec.Allowed, tc.allowAtA3, dec)
		}
		if dec := coordination.EvaluateControlGate(a4Cfg, in); dec.Allowed != tc.allowAtA3 {
			t.Fatalf("A1 case %q at A4 got allowed=%v, want %v: %+v", tc.name, dec.Allowed, tc.allowAtA3, dec)
		}
	}

	// A2 plan blocked at A1, allowed at A2/A3/A4.
	planIn := coordination.AutonomyGateInput{
		Stage: "A2", ItemKind: "plan", TaskID: "t-2", PlanVersion: 1, Risk: reviewpolicy.RiskMedium, Paths: []string{"docs/a.md"},
	}
	if dec := coordination.EvaluateControlGate(a1Cfg, planIn); dec.Allowed {
		t.Fatalf("A1 must block A2 plan: %+v", dec)
	}
	if dec := coordination.EvaluateControlGate(a2Cfg, planIn); !dec.Allowed {
		t.Fatalf("A2 must allow medium plan: %+v", dec)
	}

	// A3 critical is blocked at A0/A1/A2 and allowed at A3/A4.
	a3In := coordination.AutonomyGateInput{
		Stage: "A3", ItemKind: "critical", TaskID: "t-3", PlanVersion: 1, Risk: reviewpolicy.RiskHigh, CoordinatorActor: true,
	}
	if dec := coordination.EvaluateControlGate(a2Cfg, a3In); dec.Allowed {
		t.Fatalf("A3 must be blocked at A2: %+v", dec)
	}
	if dec := coordination.EvaluateControlGate(a3Cfg, a3In); !dec.Allowed {
		t.Fatalf("A3 must be allowed at A3: %+v", dec)
	}
	if dec := coordination.EvaluateControlGate(a4Cfg, a3In); !dec.Allowed {
		t.Fatalf("A3 must be allowed at A4: %+v", dec)
	}
}

func TestAskRecommendPersistenceAndValidation(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Ask recommend test"}, 200)

	rec := postFeature(f.handler, Command{Action: "ask", Rev: f.Rev, Task: taskID, Title: "Q", Body: "Pick one", Options: []string{"CSV", "JSON"}, RecommendedOption: "XML"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid recommended_option, got %d: %s", rec.Code, rec.Body.String())
	}
	syntheticToken := "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
	recSecret := postFeature(f.handler, Command{Action: "ask", Rev: f.Rev, Task: taskID, Title: "Q", Body: "Pick one", Options: []string{"CSV", "JSON"}, RecommendedOption: "JSON", RecommendReason: "use token " + syntheticToken})
	if recSecret.Code == http.StatusOK {
		t.Fatalf("expected secret in recommend_reason to be rejected, got 200")
	}
	res := postActionRes(t, f, Command{Action: "ask", Task: taskID, Title: "Export format", Body: "Pick format", Options: []string{"CSV", "JSON"}, RecommendedOption: "JSON", RecommendReason: "Matches API schema"})
	var state struct {
		Letters []struct {
			ID                int64  `json:"id"`
			RecommendedOption string `json:"recommended_option"`
			RecommendReason   string `json:"recommend_reason"`
			AnsweredBy        string `json:"answered_by"`
		} `json:"letters"`
	}
	if err := json.Unmarshal(readRawState(t, f), &state); err != nil {
		t.Fatalf("unmarshal state: %v", err)
	}
	found := false
	for _, l := range state.Letters {
		if l.ID == res.Letter {
			found = true
			if l.RecommendedOption != "JSON" || l.RecommendReason != "Matches API schema" || l.AnsweredBy != "" {
				t.Fatalf("unexpected question projection: %+v", l)
			}
		}
	}
	if !found {
		t.Fatalf("question letter #%d not found in state", res.Letter)
	}
}

func setupChiefGateFixture(t *testing.T) (*mergeFixture, *dbgen.Queries, string, string) {
	t.Helper()
	f := newMergeFixture(t)
	ctx := t.Context()
	repo := f.app.repos[f.app.project]
	q := dbgen.New(f.app.db)
	if err := q.CoordinatorEnsureSettings(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CoordinatorChiefUpdateSettings(ctx, dbgen.CoordinatorChiefUpdateSettingsParams{
		ChiefEnabled: true, ChiefProfile: "claude", IntakeProfile: "claude",
		CoalesceWindowMs: 3000, MaxTurnsPerSession: 20, InterventionBudgetPct: 15,
	}); err != nil {
		t.Fatal(err)
	}
	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Chief gate decision test"}, 200)
	var snapTasks struct {
		Tasks []struct {
			ID     string `json:"id"`
			Number int    `json:"number"`
		} `json:"tasks"`
	}
	_ = json.Unmarshal(readRawState(t, f), &snapTasks)
	taskKey := "VRN-101"
	for _, tk := range snapTasks.Tasks {
		if tk.ID == taskID && tk.Number > 0 {
			taskKey = "VRN-" + itoa(tk.Number)
		}
	}
	return f, q, taskID, taskKey
}

func fakeGateDecisionExecutor(t *testing.T, summary, dedupeKey, taskKey, title string, payload coordinator.GateDecisionPayload, checkPrompt func(string)) coordinator.ChiefExecutor {
	t.Helper()
	return fakeChiefFunc(func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		if checkPrompt != nil {
			checkPrompt(req.Prompt)
		}
		out := coordinator.ChiefTurnOutput{
			TurnSummary: summary,
			ActionCards: []coordinator.ActionCardDraft{{
				Kind: coordinator.CardKindGateDecision, Priority: 1, RiskLevel: coordinator.RiskLow,
				DedupeKey: dedupeKey, TaskKey: taskKey, Title: title,
				Rationale: []string{taskKey + ": gate decision"}, ProposedAction: mustMarshalJSON(payload),
			}},
		}
		return coordinator.ChiefExecResult{Output: "```vrn-actions\n" + string(mustMarshalJSON(out)) + "\n```"}, nil
	})
}

func TestChiefGateDecisionA1AutoExecuteAndOperatorOverride(t *testing.T) {
	f, q, taskID, taskKey := setupChiefGateFixture(t)
	ctx := t.Context()

	stA3Check := putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{ControlLevel: strPtr(coordination.ControlLevelA3)})
	if stA3Check.ControlLevel != coordination.ControlLevelA3 || stA3Check.AutonomyMode != coordination.ControlLevelA3 {
		t.Fatalf("expected synced a3 level, got %+v", stA3Check)
	}
	if rec := callAutonomyAPI(t, f, false, http.MethodPut, "/api/coordinator/autonomy", coordination.CoordinatorAutonomyUpdateRequest{ControlLevel: strPtr("a5")}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when setting control_level=a5, got %d: %s", rec.Code, rec.Body.String())
	}
	qRes := postActionRes(t, f, Command{Action: "ask", Task: taskID, Title: "Output format", Body: "Select output format", Options: []string{"CSV", "JSON"}, RecommendedOption: "JSON", RecommendReason: "Typed JSON"})
	payload := coordinator.GateDecisionPayload{Gate: "A1", Action: "answer_question", LetterID: qRes.Letter, Answer: "JSON"}

	// At a0, gate_decision stays pending & executable for Operator.
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{ControlLevel: strPtr(coordination.ControlLevelA0), AuditSamplePct: intPtr(0)})
	f.app.coordination().SetCoordinatorChiefExecutor(fakeGateDecisionExecutor(t, "Proposed A1", "gate:a1:a0-test", taskKey, "Answer A1", payload, func(p string) {
		if !strings.Contains(p, `"control_level":"a0"`) || !strings.Contains(p, `"recommended_option":"JSON"`) {
			t.Errorf("expected control_level=a0 and pending decision in prompt")
		}
	}))
	wakeA0, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "check pending"})
	if err != nil || len(wakeA0.Cards) != 1 || wakeA0.Cards[0].Status != coordinator.CardStatusPending || !wakeA0.Cards[0].Executable {
		t.Fatalf("at a0 gate_decision must stay pending & executable, err=%v cards=%+v", err, wakeA0.Cards)
	}

	// At a1, gate_decision auto-executes with actor coordinator:chief.
	stA1 := putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{ControlLevel: strPtr(coordination.ControlLevelA1), AuditSamplePct: intPtr(0)})
	if stA1.ControlLevel != coordination.ControlLevelA1 || stA1.AutonomyMode != coordination.ControlLevelA1 {
		t.Fatalf("expected synced a1 level, got %+v", stA1)
	}
	f.app.coordination().SetCoordinatorChiefExecutor(fakeGateDecisionExecutor(t, "Auto-answered A1", "gate:a1:a1-exec", taskKey, "Answer A1", payload, nil))
	wakeA1, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "decide a1"})
	if err != nil || len(wakeA1.Cards) != 1 || wakeA1.Cards[0].Status != coordinator.CardStatusAutoExecuted || wakeA1.Cards[0].DecidedBy != coordination.AutonomyActorCoordinator {
		t.Fatalf("at a1 gate_decision must auto-execute by coordinator:chief, err=%v cards=%+v", err, wakeA1.Cards)
	}
	cardID := wakeA1.Cards[0].ID
	f.read(t)
	assertQuestionAnswer(t, readRawState(t, f), qRes.Letter, "JSON", coordination.AutonomyActorCoordinator)

	// Agent override is forbidden (403); operator override updates question & records calibration.
	if rec := callAutonomyAPI(t, f, true, http.MethodPost, "/api/coordinator/autonomy/override", coordination.CoordinatorAutonomyOverrideRequest{
		CardID: cardID, Answer: "CSV", Reason: "Need CSV",
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("agent override must be 403, got %d", rec.Code)
	}
	ovRec := callAutonomyAPI(t, f, false, http.MethodPost, "/api/coordinator/autonomy/override", coordination.CoordinatorAutonomyOverrideRequest{
		CardID: cardID, Answer: "CSV", Reason: "Need CSV for legacy consumer",
	})
	if ovRec.Code != http.StatusOK {
		t.Fatalf("operator override failed HTTP %d: %s", ovRec.Code, ovRec.Body.String())
	}
	var ovEntry coordination.AutonomyAuditEntry
	if err := json.Unmarshal(ovRec.Body.Bytes(), &ovEntry); err != nil {
		t.Fatalf("decode override entry: %v", err)
	}
	if ovEntry.Status != "overridden" || ovEntry.OverrideActor != "operator" || ovEntry.OverriddenAt == nil || ovEntry.FollowedRecommendation == nil || !*ovEntry.FollowedRecommendation {
		t.Fatalf("unexpected overridden audit entry: %+v", ovEntry)
	}
	f.read(t)
	assertQuestionAnswer(t, readRawState(t, f), qRes.Letter, "CSV", "operator")
	if cardRow, err := q.CoordinatorCardGetByID(ctx, cardID); err != nil || cardRow.Status != coordinator.CardStatusOverridden {
		t.Fatalf("expected linked card status overridden, got %+v err=%v", cardRow, err)
	}
	cal := getAutonomyStatus(t, f).Calibration
	if cal.DelegatedCount != 1 || cal.OverrideCount != 1 || cal.OverrideRate != 1.0 || cal.A1FollowedCount != 1 || cal.A1TotalCount != 1 {
		t.Fatalf("unexpected calibration stats after override: %+v", cal)
	}
}

func TestChiefGateDecisionA2DelegationAndPerimeterBlock(t *testing.T) {
	f, _, taskID, taskKey := setupChiefGateFixture(t)
	ctx := t.Context()
	repo := f.app.repos[f.app.project]

	// At a2 with chief_enabled=true, work_auto_accept defers A2 plan to Chief.
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{ControlLevel: strPtr(coordination.ControlLevelA2), AuditSamplePct: intPtr(0)})
	planOut := postActionRes(t, f, Command{
		Action: "plan", Task: taskID, Rows: []Criteria{
			{Text: "Update docs", Paths: []string{"docs/guide.md"}, RequiredChecks: []string{"unit"}},
		},
	})
	assertDecisionActor(t, f, planOut.Request, "")

	f.app.coordination().SetCoordinatorChiefExecutor(fakeGateDecisionExecutor(t, "Approve A2 plan", "gate:a2:plan-exec", taskKey, "Approve A2 plan",
		coordinator.GateDecisionPayload{Gate: "A2", Action: "approve_plan", RequestID: planOut.Request}, nil))
	wakeA2, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "approve plan"})
	if err != nil || len(wakeA2.Cards) != 1 || wakeA2.Cards[0].Status != coordinator.CardStatusAutoExecuted {
		t.Fatalf("expected A2 plan card auto_executed, err=%v cards=%+v", err, wakeA2.Cards)
	}
	assertDecisionActor(t, f, planOut.Request, coordination.AutonomyActorCoordinator)

	// Server-verified risk: at A2, Chief claiming risk_level=low on protected perimeter path MUST stay pending.
	f.read(t)
	perimTaskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Perimeter plan test"}, 200)
	perimPlan := postActionRes(t, f, Command{
		Action: "plan", Task: perimTaskID, Rows: []Criteria{
			{Text: "Touch security hooks", Paths: []string{"internal/security/taint.go"}, RequiredChecks: []string{"unit"}},
		},
	})
	f.app.coordination().SetCoordinatorChiefExecutor(fakeGateDecisionExecutor(t, "Attempt perimeter", "gate:a2:perimeter-blocked", taskKey, "Approve perimeter plan",
		coordinator.GateDecisionPayload{Gate: "A2", Action: "approve_plan", RequestID: perimPlan.Request}, nil))
	wakePerim, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "try perimeter"})
	if err != nil || len(wakePerim.Cards) != 1 || wakePerim.Cards[0].Status != coordinator.CardStatusPending {
		t.Fatalf("perimeter plan must NOT auto-execute at A2 even when Chief claims risk_level=low, err=%v cards=%+v", err, wakePerim.Cards)
	}
	assertDecisionActor(t, f, perimPlan.Request, "")

	// At A3, protected perimeter plan AND A3 approve_critical card auto-execute via coordinator:chief.
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{ControlLevel: strPtr(coordination.ControlLevelA3), AuditSamplePct: intPtr(0)})
	f.app.coordination().SetCoordinatorChiefExecutor(fakeGateDecisionExecutor(t, "Approve perimeter at A3", "gate:a2:perimeter-a3", taskKey, "Approve perimeter plan",
		coordinator.GateDecisionPayload{Gate: "A2", Action: "approve_plan", RequestID: perimPlan.Request}, nil))
	wakePerimA3, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "approve perimeter at a3"})
	if err != nil || len(wakePerimA3.Cards) != 1 || wakePerimA3.Cards[0].Status != coordinator.CardStatusAutoExecuted {
		t.Fatalf("perimeter plan must auto-execute at A3, err=%v cards=%+v", err, wakePerimA3.Cards)
	}
	assertDecisionActor(t, f, perimPlan.Request, coordination.AutonomyActorCoordinator)

	f.read(t)
	critRes := postActionRes(t, f, Command{
		Action: "critical", Task: taskID, Plan: 1, Part: "R1", Change: "Change A3 contract", Body: "Needs critical approval",
	})
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{ControlLevel: strPtr(coordination.ControlLevelA2), AuditSamplePct: intPtr(0)})
	f.app.coordination().SetCoordinatorChiefExecutor(fakeGateDecisionExecutor(t, "Blocked A3 critical at A2", "gate:a3:blocked-a2", taskKey, "Approve critical",
		coordinator.GateDecisionPayload{Gate: "A3", Action: coordinator.GateActionApproveCritical, LetterID: critRes.Letter, TaskKey: taskKey}, nil))
	wakeCritA2, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "try critical at a2"})
	if err != nil || len(wakeCritA2.Cards) != 1 || wakeCritA2.Cards[0].Status != coordinator.CardStatusPending {
		t.Fatalf("A3 critical must stay pending at A2, err=%v cards=%+v", err, wakeCritA2.Cards)
	}
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{ControlLevel: strPtr(coordination.ControlLevelA3), AuditSamplePct: intPtr(0)})
	f.app.coordination().SetCoordinatorChiefExecutor(fakeGateDecisionExecutor(t, "Auto-approve A3 critical", "gate:a3:exec-a3", taskKey, "Approve critical",
		coordinator.GateDecisionPayload{Gate: "A3", Action: coordinator.GateActionApproveCritical, LetterID: critRes.Letter, TaskKey: taskKey}, nil))
	wakeCritA3, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "approve critical at a3"})
	if err != nil || len(wakeCritA3.Cards) != 1 || wakeCritA3.Cards[0].Status != coordinator.CardStatusAutoExecuted {
		t.Fatalf("A3 critical must auto-execute at A3, err=%v cards=%+v", err, wakeCritA3.Cards)
	}
}

type fakeChiefFunc func(ctx context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error)

func (fn fakeChiefFunc) ExecuteTurn(ctx context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
	return fn(ctx, req)
}

func mustMarshalJSON(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return raw
}
func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }
func readRawState(t *testing.T, f *mergeFixture) []byte {
	t.Helper()
	var raw json.RawMessage
	if err := f.app.db.QueryRow(t.Context(), stateQuery).Scan(&raw); err != nil {
		t.Fatalf("read stateQuery: %v", err)
	}
	return raw
}
func assertQuestionAnswer(t *testing.T, rawState []byte, letterID int64, wantAns, wantBy string) {
	t.Helper()
	var state struct {
		Letters []struct {
			ID         int64  `json:"id"`
			Answer     string `json:"answer"`
			AnsweredBy string `json:"answered_by"`
		} `json:"letters"`
	}
	if err := json.Unmarshal(rawState, &state); err != nil {
		t.Fatalf("unmarshal state: %v", err)
	}
	for _, l := range state.Letters {
		if l.ID == letterID {
			if l.Answer != wantAns || l.AnsweredBy != wantBy {
				t.Fatalf("question #%d: got answer=%q answered_by=%q, want %q / %q", letterID, l.Answer, l.AnsweredBy, wantAns, wantBy)
			}
			return
		}
	}
	t.Fatalf("question #%d not found", letterID)
}
func assertLetterStatus(t *testing.T, f *mergeFixture, letterID int64, want string) {
	t.Helper()
	var status string
	if err := f.app.db.QueryRow(t.Context(), "SELECT status FROM ctx_next.letter WHERE id = $1", letterID).Scan(&status); err != nil || status != want {
		t.Fatalf("letter #%d status=(%q, err=%v), want %q", letterID, status, err, want)
	}
}
func postFeatureAsRole(t *testing.T, f *mergeFixture, asAgent bool, cmd Command) *httptest.ResponseRecorder {
	t.Helper()
	rdr, err := harness.MarshalJSONBody(cmd)
	if err != nil {
		t.Fatal(err)
	}
	return harness.SendJSON(f.handler, testHost, http.MethodPost, "/api/action", rdr, true, func(req *http.Request) {
		if asAgent {
			req.Header.Set("X-VRN-Actor", "agent")
		} else {
			req.Header.Set("Authorization", "Bearer "+f.app.OperatorToken())
		}
	})
}

func TestProposalAutoAcceptA1AndA2Gates(t *testing.T) {
	f := newMergeFixture(t)
	ctx := t.Context()
	q := dbgen.New(f.app.db)
	if err := q.CoordinatorEnsureSettings(ctx); err != nil {
		t.Fatal(err)
	}
	lowRows := func(path string) []Criteria {
		return []Criteria{{Text: "Update doc", Paths: []string{path}}}
	}

	// (a) chief_enabled=false, control_level=a1: trusted low-risk proposal auto-accepts, plan stays plan_review.
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA1), AuditSamplePct: intPtr(0),
	})
	resA1 := postActionRes(t, f, Command{
		Action: "receive", Title: "A1 trusted proposal", Body: "Safe docs update", Rows: lowRows("docs/a1.md"),
	})
	if resA1.Task == "" || resA1.Request <= 0 {
		t.Fatalf("expected A1 proposal auto-accepted with draft plan, got %+v", resA1)
	}
	assertLetterStatus(t, f, resA1.Letter, "accepted")
	assertDecisionActor(t, f, resA1.Request, "")

	// (b) chief_enabled=false, control_level=a2: trusted proposal + draft plan auto-approved immediately.
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA2), AuditSamplePct: intPtr(0),
	})
	resA2 := postActionRes(t, f, Command{
		Action: "receive", Title: "A2 trusted proposal", Body: "Safe docs update", Rows: lowRows("docs/a2.md"),
	})
	if resA2.Task == "" || resA2.Request <= 0 {
		t.Fatalf("expected A2 proposal auto-accepted with plan, got %+v", resA2)
	}
	assertLetterStatus(t, f, resA2.Letter, "accepted")
	assertDecisionActor(t, f, resA2.Request, coordination.AutonomyActorSystem)

	// Protected perimeter at a2 stays pending.
	resPerim := postActionRes(t, f, Command{
		Action: "receive", Title: "A2 perimeter proposal", Body: "Touch security",
		Rows: []Criteria{{Text: "Security edit", Paths: []string{"internal/security/taint.go"}}},
	})
	if resPerim.Task != "" || resPerim.Request != 0 {
		t.Fatalf("perimeter proposal must not auto-accept at a2: %+v", resPerim)
	}
	assertLetterStatus(t, f, resPerim.Letter, "pending")

	// Untrusted agent proposal (spoofed system sender -> integrity=untrusted) stays pending at a2.
	recUntrusted := postFeatureAsRole(t, f, true, Command{
		Action: "receive", Rev: f.Rev, Sender: "Система", Title: "Spoofed proposal", Body: "Should stay pending",
	})
	resUntrusted := acceptedAction(t, recUntrusted)
	f.read(t)
	if resUntrusted.Task != "" {
		t.Fatalf("untrusted proposal must not auto-accept at a2: %+v", resUntrusted)
	}
	assertLetterStatus(t, f, resUntrusted.Letter, "pending")

	// Active tainted run blocks proposal auto-accept at a2 (fail-closed).
	repo := f.app.repos[f.app.project]
	f.git("checkout", "-B", "feat/taint-a2", "main")
	baseSHA := f.git("rev-parse", "HEAD")
	runRes := postActionRes(t, f, Command{Action: "start", Task: resA2.Task, Part: "R1", Root: repo.Path, Branch: "feat/taint-a2", SHA: baseSHA, Holder: "agent"})
	postActionRes(t, f, Command{Action: "taint_run", Task: resA2.Task, Run: runRes.Run, Body: "external untrusted input"})
	resTainted := postActionRes(t, f, Command{
		Action: "receive", Title: "Proposal while tainted", Body: "Must escalate", Rows: lowRows("docs/tainted.md"),
	})
	if resTainted.Task != "" {
		t.Fatalf("proposal must not auto-accept while active taint exists: %+v", resTainted)
	}
	assertLetterStatus(t, f, resTainted.Letter, "pending")
	postActionRes(t, f, Command{Action: "endorse_run", Task: resA2.Task, Run: runRes.Run, Endorsed: true, EndorsedBy: "reviewer"})
	postActionRes(t, f, Command{Action: "stop", Task: resA2.Task, Run: runRes.Run, Holder: "agent"})

	// (c) control_level=a4 with chief_enabled=false auto-accepts proposal + plan.
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA4), AuditSamplePct: intPtr(0),
	})
	resA4 := postActionRes(t, f, Command{
		Action: "receive", Title: "A4 trusted proposal", Body: "Autopilot docs update", Rows: lowRows("docs/a4.md"),
	})
	if resA4.Task == "" || resA4.Request <= 0 {
		t.Fatalf("expected A4 proposal auto-accepted with plan, got %+v", resA4)
	}
	assertDecisionActor(t, f, resA4.Request, coordination.AutonomyActorSystem)

	// (d) chief_enabled=true defers proposal decision to Chief (stays pending in receive).
	if _, err := q.CoordinatorChiefUpdateSettings(ctx, dbgen.CoordinatorChiefUpdateSettingsParams{
		ChiefEnabled: true, ChiefProfile: "claude", IntakeProfile: "claude",
		CoalesceWindowMs: 3000, MaxTurnsPerSession: 20, InterventionBudgetPct: 15,
	}); err != nil {
		t.Fatal(err)
	}
	resChief := postActionRes(t, f, Command{
		Action: "receive", Title: "Chief deferred proposal", Body: "Wait for Chief", Rows: lowRows("docs/chief.md"),
	})
	if resChief.Task != "" || resChief.Request != 0 {
		t.Fatalf("with chief_enabled=true receive must defer proposal to Chief: %+v", resChief)
	}
	assertLetterStatus(t, f, resChief.Letter, "pending")
}

func TestA4VetoCommitSetDriftAndRestartReconcile(t *testing.T) {
	t.Run("commit_set_drift_during_veto_cancels_and_reschedules", func(t *testing.T) {
		f, mainBefore, first, subReqB, shaA, shaB := setupA4VetoCommitSetDrift(t)
		if !waitForDriftedVeto(t, f, first.ID) {
			t.Fatalf("expected original veto_pending #%d to be cancelled on commit drift", first.ID)
		}
		second := waitForRescheduledPendingVeto(t, f, first.ID)
		assertRescheduledDriftVeto(t, f, mainBefore, first, second, subReqB, shaA, shaB)
		vetoed := vetoPendingMergeAPI(t, f, second.ID, "Отмена повторно запланированного автослияния оператором")
		if vetoed.ID != second.ID || vetoed.Status != "vetoed" {
			t.Fatalf("expected operator veto of rescheduled entry #%d, got %+v", second.ID, vetoed)
		}
		if st := getAutonomyStatus(t, f); len(st.PendingMerges) != 0 {
			t.Fatalf("expected no pending vetoes after operator cancellation, got %+v", st.PendingMerges)
		}
		if head := f.git("rev-parse", "main"); head != mainBefore {
			t.Fatalf("drifted commit set must not be silently merged: got %s want %s", head, mainBefore)
		}
	})
	t.Run("restart_reconciles_orphaned_veto_pending_to_operator", func(t *testing.T) {
		f := newMergeFixture(t)
		ctx, q, past := t.Context(), dbgen.New(f.app.db), time.Now().UTC().Add(-time.Minute)
		row, err := q.AutonomyInsertAuditLog(ctx, dbgen.AutonomyInsertAuditLogParams{
			Stage: "A4", Action: "veto_queued", ActorID: coordination.AutonomyActorSystem,
			AutonomyMode: coordination.AutonomyModeGreenAutopilot, RiskTier: "low",
			CommitSha: "deadbeef", SourceBranch: "feat/orphan", TargetBranch: "main",
			Status: "veto_pending", VetoUntil: &past, Reason: "Окно вето перед рестартом", GateSnapshot: []byte(`{}`),
		})
		if err != nil {
			t.Fatalf("seed orphaned veto_pending: %v", err)
		}
		if n, err := f.app.coordination().AutonomyEngine().ReconcilePendingAutoMergeVetoes(ctx); err != nil || n != 1 {
			t.Fatalf("ReconcilePendingAutoMergeVetoes = (%d, %v), want (1, nil)", n, err)
		}
		if got, err := q.AutonomyGetAuditByID(ctx, row.ID); err != nil || got.Status != "vetoed" || !strings.Contains(got.Reason, "Перезапуск Desk прервал окно вето") {
			t.Fatalf("orphaned veto_pending must move to operator review, got %+v err=%v", got, err)
		}
	})
}

type spyMergeService struct {
	coordination.MergeService
	cleanupRequested *atomic.Bool
}

func (s spyMergeService) MergeFromMail(ctx context.Context, req coordination.MergeRequest) (coordination.MergeResult, error) {
	if req.CleanupWorktree {
		s.cleanupRequested.Store(true)
	}
	return s.MergeService.MergeFromMail(ctx, req)
}

func TestAutonomyA4AutoMergeCleansWorktree(t *testing.T) {
	f := newMergeFixture(t)
	var cleanupRequested atomic.Bool
	svc := f.app.coordination()
	svc.MergeService = spyMergeService{MergeService: svc.MergeService, cleanupRequested: &cleanupRequested}
	setChiefEnabledForTest(t, f, false)
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA4), AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(0),
	})
	subReq, _ := setupA4DriftTask(t, f, "A4 cleanup worktree", "feat/a4-cleanup", "main", "docs/a4-cleanup.md", "# A4\n")
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		for _, m := range getAutonomyStatus(t, f).RecentMerges {
			if m.RequestID == subReq && m.Status == "merged" {
				if !cleanupRequested.Load() {
					t.Fatalf("expected A4 auto-merge to set CleanupWorktree=true")
				}
				return
			}
		}
	}
	t.Fatalf("timed out waiting for A4 auto-merge req %d to complete", subReq)
}
