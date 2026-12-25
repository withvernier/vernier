package desk

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/transaction"
	"vernier/internal/openspec"
)

func intPtr(v int) *int       { return &v }
func strPtr(v string) *string { return &v }

func postActionRes(t *testing.T, f *mergeFixture, cmd Command) transaction.Result {
	t.Helper()
	cmd.Rev = f.Rev
	res := acceptedAction(t, postFeature(f.handler, cmd))
	f.read(t)
	return res
}

func callAutonomyAPI(t *testing.T, f *mergeFixture, asAgent bool, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(raw)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, origin+path, rdr)
	req.Host = testHost
	req.Header.Set("X-VRN-Desk", "1")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if asAgent {
		req.Header.Set("X-VRN-Actor", "agent")
	} else {
		req.Header.Set("Authorization", "Bearer "+f.app.OperatorToken())
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func putAutonomySettings(t *testing.T, f *mergeFixture, req coordination.CoordinatorAutonomyUpdateRequest) coordination.CoordinatorAutonomyStatusResponse {
	t.Helper()
	rec := callAutonomyAPI(t, f, false, http.MethodPut, "/api/coordinator/autonomy", req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/coordinator/autonomy HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var out coordination.CoordinatorAutonomyStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode autonomy status: %v", err)
	}
	return out
}

func getAutonomyStatus(t *testing.T, f *mergeFixture) coordination.CoordinatorAutonomyStatusResponse {
	t.Helper()
	rec := callAutonomyAPI(t, f, false, http.MethodGet, "/api/coordinator/autonomy", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/coordinator/autonomy HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var out coordination.CoordinatorAutonomyStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode autonomy status: %v", err)
	}
	return out
}

type autonomyGateCase struct {
	name      string
	allowAtA3 bool
	mut       func(*coordination.AutonomyGateInput)
}

func greenA2GateInput(taskID string) coordination.AutonomyGateInput {
	return coordination.AutonomyGateInput{
		Stage: "A2", ItemKind: "submit", TaskID: taskID, PlanVersion: 1,
		Risk: reviewpolicy.RiskLow, Paths: []string{"docs/guide.md"}, DiffLOC: 40,
		EvaluatorPassed: boolPtr(true), TreeSHAMatched: boolPtr(true),
		TestGuardPassed: boolPtr(true), ReflexionPassed: boolPtr(true), ErosionPassed: boolPtr(true),
	}
}

func autonomyGateMatrixCases() []autonomyGateCase {
	return []autonomyGateCase{
		{"A3 stage", true, func(in *coordination.AutonomyGateInput) { in.Stage = "A3" }},
		{"legacy L3 stage", true, func(in *coordination.AutonomyGateInput) { in.Stage = "L3" }},
		{"A1 without coordinator actor", false, func(in *coordination.AutonomyGateInput) { in.Stage, in.ItemKind = "A1", "ask" }},
		{"A1 unknown kind without coordinator actor", false, func(in *coordination.AutonomyGateInput) { in.Stage, in.ItemKind = "A1", "" }},
		{"ask kind without coordinator actor", false, func(in *coordination.AutonomyGateInput) { in.ItemKind = "ask" }},
		{"critical kind", true, func(in *coordination.AutonomyGateInput) { in.ItemKind = "critical" }},
		{"open A1 blocker", false, func(in *coordination.AutonomyGateInput) { in.HasOpenA1 = true }},
		{"open legacy L1 blocker", false, func(in *coordination.AutonomyGateInput) { in.HasOpenL1 = true }},
		{"high risk", true, func(in *coordination.AutonomyGateInput) { in.Risk = reviewpolicy.RiskHigh }},
		{"tainted", true, func(in *coordination.AutonomyGateInput) { in.Tainted = true }},
		{"untrusted source", true, func(in *coordination.AutonomyGateInput) { in.SourceUntrusted = true }},
		{"preflight warnings", true, func(in *coordination.AutonomyGateInput) { in.PreflightWarnings = 1 }},
		{"preflight failed", false, func(in *coordination.AutonomyGateInput) { in.PreflightFailed = true }},
		{"evaluator missing", false, func(in *coordination.AutonomyGateInput) { in.EvaluatorPassed = nil }},
		{"evaluator failed", false, func(in *coordination.AutonomyGateInput) { in.EvaluatorPassed = boolPtr(false) }},
		{"tree_sha mismatch", false, func(in *coordination.AutonomyGateInput) { in.TreeSHAMatched = boolPtr(false) }},
		{"test-guard missing", false, func(in *coordination.AutonomyGateInput) { in.TestGuardPassed = nil }},
		{"test-guard failed", false, func(in *coordination.AutonomyGateInput) { in.TestGuardPassed = boolPtr(false) }},
		{"reflexion missing", false, func(in *coordination.AutonomyGateInput) { in.ReflexionPassed = nil }},
		{"reflexion failed", false, func(in *coordination.AutonomyGateInput) { in.ReflexionPassed = boolPtr(false) }},
		{"erosion missing", false, func(in *coordination.AutonomyGateInput) { in.ErosionPassed = nil }},
		{"erosion failed", false, func(in *coordination.AutonomyGateInput) { in.ErosionPassed = boolPtr(false) }},
		{"A4 merge_checks failed", false, func(in *coordination.AutonomyGateInput) { in.Stage, in.MergeChecksPassed = "A4", boolPtr(false) }},
		{"A4 dirtyPaths", false, func(in *coordination.AutonomyGateInput) {
			in.Stage, in.MergeChecksPassed, in.DirtyPaths = "A4", boolPtr(true), []string{"README.md"}
		}},
	}
}

func TestAutonomyGateFilterAndSampling(t *testing.T) {
	greenA4 := func(taskID string) coordination.AutonomyGateInput {
		in := greenA2GateInput(taskID)
		in.Stage, in.ItemKind, in.MergeChecksPassed = "A4", "merge", boolPtr(true)
		return in
	}
	strictCfg := coordination.AutonomySettings{ControlLevel: coordination.ControlLevelA0, AutonomyMode: coordination.AutonomyModeStrict, AuditSamplePct: 0, MergeVetoSeconds: 15}
	semiCfg := coordination.AutonomySettings{ControlLevel: coordination.ControlLevelA2, AutonomyMode: coordination.AutonomyModeSemiAuto, AuditSamplePct: 0, MergeVetoSeconds: 15}
	a3Cfg := coordination.AutonomySettings{ControlLevel: coordination.ControlLevelA3, AutonomyMode: coordination.ControlLevelA3, AuditSamplePct: 0, MergeVetoSeconds: 15}
	autoCfg := coordination.AutonomySettings{ControlLevel: coordination.ControlLevelA4, AutonomyMode: coordination.AutonomyModeGreenAutopilot, AuditSamplePct: 0, MergeVetoSeconds: 15}

	if dec := coordination.EvaluateAutonomyGate(strictCfg, greenA2GateInput("task-1")); dec.Allowed {
		t.Fatalf("a0/strict must never auto-accept: %+v", dec)
	}
	if dec := coordination.EvaluateAutonomyGate(semiCfg, greenA2GateInput("task-1")); !dec.Allowed {
		t.Fatalf("a2/semi_auto must allow green low A2 submit: %+v", dec)
	}
	medA2 := greenA2GateInput("task-1")
	medA2.Risk = reviewpolicy.RiskMedium
	if dec := coordination.EvaluateAutonomyGate(semiCfg, medA2); !dec.Allowed {
		t.Fatalf("a2/semi_auto must allow green medium A2 submit: %+v", dec)
	}
	if dec := coordination.EvaluateAutonomyGate(semiCfg, greenA4("task-1")); dec.Allowed {
		t.Fatalf("a2/semi_auto must NOT allow A4 merge: %+v", dec)
	}
	if dec := coordination.EvaluateAutonomyGate(a3Cfg, greenA4("task-1")); dec.Allowed {
		t.Fatalf("a3 must NOT allow A4 merge: %+v", dec)
	}
	if dec := coordination.EvaluateAutonomyGate(autoCfg, greenA4("task-1")); !dec.Allowed {
		t.Fatalf("a4/green_autopilot must allow 100%% green A4: %+v", dec)
	}

	// Protected perimeter: blocked at a2, allowed at a3 and a4.
	for _, p := range []string{
		"internal/hook/stopgate.go", "internal/security/taint.go", "skills/vernier/SKILL.md",
		"openspec/architecture.yaml", "docs/adr/ADR-0024.md", ".agents/hooks.json",
		".codex/config.toml", ".git/hooks/pre-commit",
	} {
		in := greenA2GateInput("task-1")
		in.Paths = []string{p}
		if dec := coordination.EvaluateAutonomyGate(semiCfg, in); dec.Allowed {
			t.Fatalf("protected perimeter %q must escalate in a2/semi_auto", p)
		}
		if dec := coordination.EvaluateAutonomyGate(a3Cfg, in); !dec.Allowed {
			t.Fatalf("protected perimeter %q must be allowed in a3: %+v", p, dec)
		}
		if dec := coordination.EvaluateAutonomyGate(autoCfg, in); !dec.Allowed {
			t.Fatalf("protected perimeter %q must be allowed in a4: %+v", p, dec)
		}
	}

	// A3 blockers fail closed at a2 and are lifted at a3/a4; A0 machine checks always fail closed.
	for _, tc := range autonomyGateMatrixCases() {
		in := greenA2GateInput("task-1")
		tc.mut(&in)
		if dec := coordination.EvaluateAutonomyGate(semiCfg, in); dec.Allowed {
			t.Fatalf("case %q must fail closed at a2, got %+v", tc.name, dec)
		}
		if dec := coordination.EvaluateAutonomyGate(a3Cfg, in); dec.Allowed != tc.allowAtA3 {
			t.Fatalf("case %q at a3 got allowed=%v want %v: %+v", tc.name, dec.Allowed, tc.allowAtA3, dec)
		}
		if dec := coordination.EvaluateAutonomyGate(autoCfg, in); dec.Allowed != tc.allowAtA3 {
			t.Fatalf("case %q at a4 got allowed=%v want %v: %+v", tc.name, dec.Allowed, tc.allowAtA3, dec)
		}
	}

	// >350 LOC escalates at a2 and is lifted at a3/a4 when AuditSamplePct == 0.
	bigIn := greenA2GateInput("task-1")
	bigIn.DiffLOC = 351
	if dec := coordination.EvaluateAutonomyGate(semiCfg, bigIn); dec.Allowed || !dec.AuditSampled || dec.Reason != coordination.AutonomyAuditSampleReason {
		t.Fatalf(">350 LOC must trigger audit sampling at a2: %+v", dec)
	}
	if dec := coordination.EvaluateAutonomyGate(a3Cfg, bigIn); !dec.Allowed {
		t.Fatalf(">350 LOC must be allowed at a3: %+v", dec)
	}
	if dec := coordination.EvaluateAutonomyGate(autoCfg, bigIn); !dec.Allowed {
		t.Fatalf(">350 LOC must be allowed at a4: %+v", dec)
	}

	// Deterministic ~10% probabilistic audit sampling over 200 items.
	sampleCfg := coordination.AutonomySettings{ControlLevel: coordination.ControlLevelA4, AutonomyMode: coordination.AutonomyModeGreenAutopilot, AuditSamplePct: 10, MergeVetoSeconds: 15}
	sampledCount := 0
	for i := range 200 {
		id := fmt.Sprintf("task-sample-%03d", i)
		d1 := coordination.EvaluateAutonomyGate(sampleCfg, greenA2GateInput(id))
		d2 := coordination.EvaluateAutonomyGate(sampleCfg, greenA2GateInput(id))
		if d1.Allowed != d2.Allowed || d1.AuditBucket != d2.AuditBucket || d1.AuditSampled != d2.AuditSampled {
			t.Fatalf("sampling must be deterministic for %s: %+v vs %+v", id, d1, d2)
		}
		if d1.AuditSampled {
			if d1.Allowed || d1.Reason != coordination.AutonomyAuditSampleReason {
				t.Fatalf("sampled item must escalate with %q, got %+v", coordination.AutonomyAuditSampleReason, d1)
			}
			sampledCount++
		}
	}
	if sampledCount < 10 || sampledCount > 35 {
		t.Fatalf("expected ~10%% sampled out of 200 (10..35), got %d", sampledCount)
	}
}

func TestAutonomyMigrationConstraintsAndRBAC(t *testing.T) {
	f := newMergeFixture(t)
	ctx := t.Context()

	// Verify migration 027 defaults via operator GET /api/coordinator/autonomy.
	st := getAutonomyStatus(t, f)
	if st.AutonomyMode != coordination.AutonomyModeStrict || st.AuditSamplePct != 10 || st.MergeVetoSeconds != 15 {
		t.Fatalf("unexpected migration 027 defaults: %+v", st)
	}

	// Verify migration 037 accepts control_level='a3' / autonomy_mode='a3', while rejecting invalid values.
	if _, err := f.app.db.Exec(ctx, "UPDATE ctx_next.coordinator_settings SET control_level = 'a3', autonomy_mode = 'a3' WHERE id = 1"); err != nil {
		t.Fatalf("expected migration 037 to accept control_level='a3': %v", err)
	}
	if _, err := f.app.db.Exec(ctx, "UPDATE ctx_next.coordinator_settings SET control_level = 'a0', autonomy_mode = 'strict' WHERE id = 1"); err != nil {
		t.Fatalf("reset control_level to a0: %v", err)
	}
	for _, sql := range []string{
		"UPDATE ctx_next.coordinator_settings SET control_level = 'a5' WHERE id = 1",
		"UPDATE ctx_next.coordinator_settings SET autonomy_mode = 'yolo' WHERE id = 1",
		"UPDATE ctx_next.coordinator_settings SET audit_sample_pct = -1 WHERE id = 1",
		"UPDATE ctx_next.coordinator_settings SET audit_sample_pct = 51 WHERE id = 1",
		"UPDATE ctx_next.coordinator_settings SET merge_veto_seconds = -1 WHERE id = 1",
		"UPDATE ctx_next.coordinator_settings SET merge_veto_seconds = 61 WHERE id = 1",
	} {
		if _, err := f.app.db.Exec(ctx, sql); err == nil {
			t.Fatalf("expected CHECK constraint failure for %q", sql)
		}
	}

	// Agents MUST get 403 Forbidden on ALL autonomy endpoints (including a3 mutation) and decision/merge routes.
	for _, ep := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/coordinator/autonomy", nil},
		{http.MethodPut, "/api/coordinator/autonomy", coordination.CoordinatorAutonomyUpdateRequest{ControlLevel: strPtr(coordination.ControlLevelA3)}},
		{http.MethodPut, "/api/coordinator/autonomy", coordination.CoordinatorAutonomyUpdateRequest{AutonomyMode: strPtr(coordination.AutonomyModeGreenAutopilot)}},
		{http.MethodPost, "/api/coordinator/autonomy/veto", coordination.CoordinatorAutonomyActionRequest{ID: 1}},
		{http.MethodPost, "/api/coordinator/autonomy/undo", coordination.CoordinatorAutonomyActionRequest{ID: 1}},
		{http.MethodPost, "/api/coordinator/autonomy/override", coordination.CoordinatorAutonomyOverrideRequest{ID: 1}},
		{http.MethodPost, "/api/git/merge", integration.MergeRequest{Confirm: true}},
		{http.MethodPost, "/api/action", Command{Action: "approve", ID: 1}},
	} {
		rec := callAutonomyAPI(t, f, true, ep.method, ep.path, ep.body)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("agent %s %s expected 403, got HTTP %d: %s", ep.method, ep.path, rec.Code, rec.Body.String())
		}
	}

	// Operator validation rejects invalid autonomy settings with 400.
	if rec := callAutonomyAPI(t, f, false, http.MethodPut, "/api/coordinator/autonomy", coordination.CoordinatorAutonomyUpdateRequest{AutonomyMode: strPtr("invalid")}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid mode, got %d", rec.Code)
	}
	if rec := callAutonomyAPI(t, f, false, http.MethodPut, "/api/coordinator/autonomy", coordination.CoordinatorAutonomyUpdateRequest{AuditSamplePct: intPtr(55)}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid audit_sample_pct, got %d", rec.Code)
	}
	if rec := callAutonomyAPI(t, f, false, http.MethodPut, "/api/coordinator/autonomy", coordination.CoordinatorAutonomyUpdateRequest{MergeVetoSeconds: intPtr(99)}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid merge_veto_seconds, got %d", rec.Code)
	}
}

func submitGreenPart(t *testing.T, f *mergeFixture, taskID, branch, relFile, content string) (reqID int64, sha string) {
	t.Helper()
	repo := f.app.repos[f.app.project]
	f.git("checkout", "-B", branch, "main")
	baseSHA := f.git("rev-parse", "HEAD")
	startRes := postActionRes(t, f, Command{Action: "start", Task: taskID, Part: "R1", Root: repo.Path, Branch: branch, SHA: baseSHA, Holder: "agent"})

	full := filepath.Join(repo.Path, relFile)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	f.git("add", relFile)
	f.git("commit", "-m", "feat: "+relFile)
	sha = f.git("rev-parse", "HEAD")
	tree, err := repo.CommitTreeSHA(t.Context(), sha)
	if err != nil {
		t.Fatalf("CommitTreeSHA: %v", err)
	}

	f.postCheckOutcome(t, transaction.CheckOutcomeRequest{
		Rev: f.Rev, Run: startRes.Run, Plan: 1, Task: taskID, Part: "R1",
		Repo: repo.Key, Root: repo.Path, Branch: branch, SHA: sha, TreeSHA: tree, Holder: "agent",
		Checks: []transaction.CheckOutcomeItem{{CheckKey: "unit", Passed: true, ExitCode: 0, DurationMS: 10, EvidenceRef: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}},
	}, 200)
	subRes := postActionRes(t, f, Command{
		Action: "submit", Task: taskID, Part: "R1", Run: startRes.Run,
		Root: repo.Path, Branch: branch, SHA: sha, Holder: "agent",
		Body: "Verified green part",
		Evidence: []openspec.ScenarioEvidence{{
			Scenario: "unit", Test: "docs/note_test.go#TestOK", Status: openspec.EvidencePassed,
			SHA: sha, TreeSHA: tree, Report: validEvalScenarioReport(sha, tree),
		}},
	})
	return subRes.Request, sha
}

func assertDecisionActor(t *testing.T, f *mergeFixture, reqID int64, wantActor string) {
	t.Helper()
	var actor, verdict string
	err := f.app.db.QueryRow(t.Context(), "SELECT actor_id, verdict FROM ctx_next.decision WHERE request_id = $1", reqID).Scan(&actor, &verdict)
	if wantActor == "" {
		if err == nil {
			t.Fatalf("expected no auto-decision for request %d, got actor=%q verdict=%q", reqID, actor, verdict)
		}
		return
	}
	if err != nil || actor != wantActor || verdict != "approve" {
		st := getAutonomyStatus(t, f)
		raw, _ := json.MarshalIndent(st.AuditLog, "", "  ")
		t.Fatalf("request %d decision=(%q,%q,err=%v), want (%q,'approve'); audit=%s", reqID, actor, verdict, err, wantActor, raw)
	}
}

func TestAutonomyStrictAndSemiAutoEndToEnd(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]

	// 1. Strict mode (default): L2 plan is NOT auto-accepted.
	tStrict := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Strict task"}, 200)
	pStrict := postActionRes(t, f, Command{Action: "plan", Task: tStrict, Rows: []Criteria{{Text: "Update doc", Paths: []string{"docs/strict.md"}, RequiredChecks: []string{"unit"}}}})
	assertDecisionActor(t, f, pStrict.Request, "")

	// 2. Semi-auto (audit_sample_pct=0): green low L2 & L3 ARE auto-accepted by system:green_autopilot, L4 NOT auto-merged.
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		AutonomyMode: strPtr(coordination.AutonomyModeSemiAuto), AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(0),
	})
	tSemi := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Semi-auto task"}, 200)
	pSemi := postActionRes(t, f, Command{Action: "plan", Task: tSemi, Rows: []Criteria{{Text: "Update doc", Paths: []string{"docs/semi.md"}, RequiredChecks: []string{"unit"}}}})
	assertDecisionActor(t, f, pSemi.Request, coordination.AutonomyActorSystem)

	mainBefore := f.git("rev-parse", "main")
	subReqID, _ := submitGreenPart(t, f, tSemi, "feat/semi", "docs/semi.md", "# Semi Auto\n")
	assertDecisionActor(t, f, subReqID, coordination.AutonomyActorSystem)
	if mainAfter := f.git("rev-parse", "main"); mainAfter != mainBefore {
		t.Fatalf("semi_auto must NOT auto-merge L4: main moved from %s to %s", mainBefore, mainAfter)
	}

	// 3. Protected perimeter path MUST NOT auto-accept at a2/semi_auto, and DOES auto-accept at a3 and a4.
	tPerimA2 := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Perimeter task a2"}, 200)
	pPerimA2 := postActionRes(t, f, Command{Action: "plan", Task: tPerimA2, Rows: []Criteria{{Text: "Touch security", Paths: []string{"internal/security/guard.go"}, RequiredChecks: []string{"unit"}}}})
	assertDecisionActor(t, f, pPerimA2.Request, "")

	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA3), AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(0),
	})
	tPerimA3 := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Perimeter task a3"}, 200)
	pPerimA3 := postActionRes(t, f, Command{Action: "plan", Task: tPerimA3, Rows: []Criteria{{Text: "Touch security", Paths: []string{"internal/security/guard.go"}, RequiredChecks: []string{"unit"}}}})
	assertDecisionActor(t, f, pPerimA3.Request, coordination.AutonomyActorSystem)
	critA3 := postActionRes(t, f, Command{Action: "critical", Task: tPerimA3, Plan: 1, Part: "R1", Change: "A3 auto-approve", Body: "Allowed under a3"})
	var critVerdict string
	if err := f.app.db.QueryRow(t.Context(), "SELECT verdict FROM ctx_next.critical_decision WHERE letter_id = $1", critA3.Letter).Scan(&critVerdict); err != nil || critVerdict != "approve" {
		t.Fatalf("expected A3 critical letter %d auto-approved at a3, got verdict=%q err=%v", critA3.Letter, critVerdict, err)
	}

	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		AutonomyMode: strPtr(coordination.AutonomyModeGreenAutopilot), AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(0),
	})
	tPerimA4 := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Perimeter task a4"}, 200)
	pPerimA4 := postActionRes(t, f, Command{Action: "plan", Task: tPerimA4, Rows: []Criteria{{Text: "Touch security", Paths: []string{"internal/security/guard.go"}, RequiredChecks: []string{"unit"}}}})
	assertDecisionActor(t, f, pPerimA4.Request, coordination.AutonomyActorSystem)

	// 4. Probabilistic audit sampling: audit_sample_pct=50 + deterministic sampled task escalates with audit_sampled=true.
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		AutonomyMode: strPtr(coordination.AutonomyModeGreenAutopilot), AuditSamplePct: intPtr(50), MergeVetoSeconds: intPtr(0),
	})
	var sampledTask string
	for i := range 50 {
		cand := f.post(t, Command{Action: "create", Repo: repo.Key, Title: fmt.Sprintf("Sample probe %d", i)}, 200)
		if coordination.AutonomyAuditBucket(cand, 1) < 50 {
			sampledTask = cand
			break
		}
	}
	if sampledTask == "" {
		t.Fatal("failed to find sampled task with bucket < 50")
	}
	pSampled := postActionRes(t, f, Command{Action: "plan", Task: sampledTask, Rows: []Criteria{{Text: "Sampled doc", Paths: []string{"docs/sampled.md"}, RequiredChecks: []string{"unit"}}}})
	assertDecisionActor(t, f, pSampled.Request, "")
	st := getAutonomyStatus(t, f)
	foundSampleLog := false
	for _, entry := range st.AuditLog {
		if entry.RequestID == pSampled.Request && entry.AuditSampled && entry.Reason == coordination.AutonomyAuditSampleReason {
			foundSampleLog = true
			break
		}
	}
	if !foundSampleLog {
		t.Fatalf("expected audit_sample log entry with reason %q for req %d", coordination.AutonomyAuditSampleReason, pSampled.Request)
	}
}

func TestAutonomyGreenAutopilotL4VetoAndUndo(t *testing.T) {
	f := newMergeFixture(t)
	f.app.StartCoordinator()
	waitRiverRuntimeActive(t, f.app)
	repo := f.app.repos[f.app.project]
	// Configure repository merge check acceptance for verified scenario evidence.
	t.Setenv("VRN_MERGE_CHECKS", `{"*":{"command":"true","accept_verified_scenarios":true}}`)

	// Part A: L4 veto window cancels auto-merge before main changes.
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		AutonomyMode: strPtr(coordination.AutonomyModeGreenAutopilot), AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(30),
	})
	tVeto := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "L4 veto test"}, 200)
	pVeto := postActionRes(t, f, Command{Action: "plan", Task: tVeto, Rows: []Criteria{{Text: "Doc for veto", Paths: []string{"docs/veto.md"}, RequiredChecks: []string{"unit"}}}})
	assertDecisionActor(t, f, pVeto.Request, coordination.AutonomyActorSystem)

	mainBeforeVeto := f.git("rev-parse", "main")
	subVetoReq, _ := submitGreenPart(t, f, tVeto, "feat/veto", "docs/veto.md", "# Veto Window\n")
	assertDecisionActor(t, f, subVetoReq, coordination.AutonomyActorSystem)

	var pendingID int64
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		st := getAutonomyStatus(t, f)
		for _, m := range st.PendingMerges {
			if m.RequestID == subVetoReq && m.Status == "veto_pending" {
				pendingID = m.ID
				break
			}
		}
		if pendingID > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if pendingID == 0 {
		st := getAutonomyStatus(t, f)
		raw, _ := json.MarshalIndent(st.AuditLog, "", "  ")
		t.Fatalf("expected L4 item queued in veto_pending; audit_log=%s", raw)
	}

	vetoRec := callAutonomyAPI(t, f, false, http.MethodPost, "/api/coordinator/autonomy/veto", coordination.CoordinatorAutonomyActionRequest{ID: pendingID, Reason: "Ручная проверка"})
	if vetoRec.Code != http.StatusOK {
		t.Fatalf("POST /api/coordinator/autonomy/veto HTTP %d: %s", vetoRec.Code, vetoRec.Body.String())
	}
	var vetoed dbgen.AutonomyAuditLog
	if err := json.Unmarshal(vetoRec.Body.Bytes(), &vetoed); err != nil || vetoed.Status != "vetoed" {
		t.Fatalf("expected vetoed entry, got (%+v, %v)", vetoed, err)
	}
	if head := f.git("rev-parse", "main"); head != mainBeforeVeto {
		t.Fatalf("vetoed merge must not change main: got %s want %s", head, mainBeforeVeto)
	}

	// Part B: L4 auto-merge executes with veto=0 and operator Undo safely rolls main back to pre_merge_sha.
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		AutonomyMode: strPtr(coordination.AutonomyModeGreenAutopilot), AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(0),
	})
	tAuto := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "L4 auto-merge + undo"}, 200)
	pAuto := postActionRes(t, f, Command{Action: "plan", Task: tAuto, Rows: []Criteria{{Text: "Doc for auto merge", Paths: []string{"docs/autopilot-merge.md"}, RequiredChecks: []string{"unit"}}}})
	assertDecisionActor(t, f, pAuto.Request, coordination.AutonomyActorSystem)

	preMergeSHA := f.git("rev-parse", "main")
	subAutoReq, subSHA := submitGreenPart(t, f, tAuto, "feat/auto", "docs/autopilot-merge.md", "# Auto Merged\n")
	assertDecisionActor(t, f, subAutoReq, coordination.AutonomyActorSystem)

	var mergedEntry dbgen.AutonomyAuditLog
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		st := getAutonomyStatus(t, f)
		for _, m := range st.RecentMerges {
			if m.RequestID == subAutoReq && m.Status == "merged" {
				mergedEntry = m
				break
			}
		}
		if mergedEntry.ID > 0 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if mergedEntry.ID == 0 || mergedEntry.MergedSha == "" || mergedEntry.PreMergeSha != preMergeSHA {
		t.Fatalf("expected merged L4 entry with pre_merge_sha=%s, got %+v", preMergeSHA, mergedEntry)
	}
	if head := f.git("rev-parse", "main"); head != subSHA && head != mergedEntry.MergedSha {
		t.Fatalf("expected main advanced to merged commit (%s / %s), got %s", subSHA, mergedEntry.MergedSha, head)
	}

	// Safe L4 Undo via operator POST /api/coordinator/autonomy/undo.
	undoRec := callAutonomyAPI(t, f, false, http.MethodPost, "/api/coordinator/autonomy/undo", coordination.CoordinatorAutonomyActionRequest{ID: mergedEntry.ID, Reason: "Откат после авто-слияния"})
	if undoRec.Code != http.StatusOK {
		t.Fatalf("POST /api/coordinator/autonomy/undo HTTP %d: %s", undoRec.Code, undoRec.Body.String())
	}
	var reverted dbgen.AutonomyAuditLog
	if err := json.Unmarshal(undoRec.Body.Bytes(), &reverted); err != nil || reverted.Status != "reverted" || reverted.RevertedSha != preMergeSHA {
		t.Fatalf("expected reverted entry to %s, got (%+v, %v)", preMergeSHA, reverted, err)
	}
	if head := f.git("rev-parse", "main"); head != preMergeSHA {
		t.Fatalf("expected main rolled back to %s after undo, got %s", preMergeSHA, head)
	}
}

func TestSubmitEvaluatorGateHonorsEvalRunOutcomes(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA2), AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(0),
	})
	writeCommit := func(rel, content string, amend bool) (string, string) {
		full := filepath.Join(repo.Path, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		f.git("add", rel)
		if amend {
			f.git("commit", "--amend", "-m", "feat: "+rel)
		} else {
			f.git("commit", "-m", "feat: "+rel)
		}
		sha := f.git("rev-parse", "HEAD")
		tree, err := repo.CommitTreeSHA(t.Context(), sha)
		if err != nil {
			t.Fatal(err)
		}
		return sha, tree
	}
	postOutcome := func(runID int64, tid, branch, sha, tree, key string, passed bool) {
		f.postCheckOutcome(t, transaction.CheckOutcomeRequest{
			Rev: f.Rev, Run: runID, Plan: 1, Task: tid, Part: "R1", Repo: repo.Key, Root: repo.Path, Branch: branch, SHA: sha, TreeSHA: tree, Holder: "agent",
			Checks: []transaction.CheckOutcomeItem{{CheckKey: key, Passed: passed, ExitCode: 0, DurationMS: 5, EvidenceRef: "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}},
		}, 200)
	}
	runCase := func(branch, rel, mode string) int64 {
		tid := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Eval " + mode}, 200)
		assertDecisionActor(t, f, postActionRes(t, f, Command{Action: "plan", Task: tid, Rows: []Criteria{{Text: "Doc " + mode, Paths: []string{rel}}}}).Request, coordination.AutonomyActorSystem)
		f.git("checkout", "-B", branch, "main")
		st := postActionRes(t, f, Command{Action: "start", Task: tid, Part: "R1", Root: repo.Path, Branch: branch, SHA: f.git("rev-parse", "HEAD"), Holder: "agent"})
		sha, tree := writeCommit(rel, "# "+mode+"\n", false)
		if mode == "stale_tree" {
			postOutcome(st.Run, tid, branch, sha, tree, "eval-1", true)
			sha, tree = writeCommit(rel, "# stale follow-up\n", true)
			postOutcome(st.Run, tid, branch, sha, tree, "unit", true)
		} else {
			postOutcome(st.Run, tid, branch, sha, tree, "eval-1", mode == "pass")
		}
		return postActionRes(t, f, Command{Action: "submit", Task: tid, Part: "R1", Run: st.Run, Root: repo.Path, Branch: branch, SHA: sha, Holder: "agent", Body: "Eval " + mode}).Request
	}
	assertDecisionActor(t, f, runCase("feat/eval-pass", "docs/eval-pass.md", "pass"), coordination.AutonomyActorSystem)
	assertDecisionActor(t, f, runCase("feat/eval-fail", "docs/eval-fail.md", "fail"), "")
	assertDecisionActor(t, f, runCase("feat/eval-stale", "docs/eval-stale.md", "stale_tree"), "")
}
