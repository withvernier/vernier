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
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/openspec"
)

func intPtr(v int) *int       { return &v }
func strPtr(v string) *string { return &v }

func postActionRes(t *testing.T, f *mergeFixture, cmd Command) actionResult {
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

func putAutonomySettings(t *testing.T, f *mergeFixture, req CoordinatorAutonomyUpdateRequest) CoordinatorAutonomyStatusResponse {
	t.Helper()
	rec := callAutonomyAPI(t, f, false, http.MethodPut, "/api/coordinator/autonomy", req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/coordinator/autonomy HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var out CoordinatorAutonomyStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode autonomy status: %v", err)
	}
	return out
}

func getAutonomyStatus(t *testing.T, f *mergeFixture) CoordinatorAutonomyStatusResponse {
	t.Helper()
	rec := callAutonomyAPI(t, f, false, http.MethodGet, "/api/coordinator/autonomy", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/coordinator/autonomy HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var out CoordinatorAutonomyStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode autonomy status: %v", err)
	}
	return out
}

func TestAutonomyGateFilterAndSampling(t *testing.T) {
	greenA2 := func(taskID string) AutonomyGateInput {
		return AutonomyGateInput{
			Stage: "A2", ItemKind: "submit", TaskID: taskID, PlanVersion: 1,
			Risk: reviewpolicy.RiskLow, Paths: []string{"docs/guide.md"}, DiffLOC: 40,
			EvaluatorPassed: boolPtr(true), TreeSHAMatched: boolPtr(true),
			TestGuardPassed: boolPtr(true), ReflexionPassed: boolPtr(true), ErosionPassed: boolPtr(true),
		}
	}
	greenA4 := func(taskID string) AutonomyGateInput {
		in := greenA2(taskID)
		in.Stage, in.ItemKind, in.MergeChecksPassed = "A4", "merge", boolPtr(true)
		return in
	}
	strictCfg := AutonomySettings{ControlLevel: ControlLevelA0, AutonomyMode: AutonomyModeStrict, AuditSamplePct: 0, MergeVetoSeconds: 15}
	semiCfg := AutonomySettings{ControlLevel: ControlLevelA2, AutonomyMode: AutonomyModeSemiAuto, AuditSamplePct: 0, MergeVetoSeconds: 15}
	autoCfg := AutonomySettings{ControlLevel: ControlLevelA4, AutonomyMode: AutonomyModeGreenAutopilot, AuditSamplePct: 0, MergeVetoSeconds: 15}

	if dec := EvaluateAutonomyGate(strictCfg, greenA2("task-1")); dec.Allowed {
		t.Fatalf("a0/strict must never auto-accept: %+v", dec)
	}
	if dec := EvaluateAutonomyGate(semiCfg, greenA2("task-1")); !dec.Allowed {
		t.Fatalf("a2/semi_auto must allow green low A2 submit: %+v", dec)
	}
	medA2 := greenA2("task-1")
	medA2.Risk = reviewpolicy.RiskMedium
	if dec := EvaluateAutonomyGate(semiCfg, medA2); !dec.Allowed {
		t.Fatalf("a2/semi_auto must allow green medium A2 submit: %+v", dec)
	}
	if dec := EvaluateAutonomyGate(semiCfg, greenA4("task-1")); dec.Allowed {
		t.Fatalf("a2/semi_auto must NOT allow A4 merge: %+v", dec)
	}
	if dec := EvaluateAutonomyGate(autoCfg, greenA4("task-1")); !dec.Allowed {
		t.Fatalf("a4/green_autopilot must allow 100%% green A4: %+v", dec)
	}

	// Strict fail-closed cases: A3, uncoordinated A1, high risk, protected perimeter, taint, red/missing A0 gates, dirtyPaths.
	perimeterPaths := []string{
		"internal/hook/stopgate.go", "internal/security/taint.go", "skills/vernier/SKILL.md",
		"openspec/architecture.yaml", "docs/adr/ADR-0024.md", ".agents/hooks.json",
		".codex/config.toml", ".git/hooks/pre-commit",
	}
	for _, p := range perimeterPaths {
		in := greenA2("task-1")
		in.Paths = []string{p}
		if dec := EvaluateAutonomyGate(autoCfg, in); dec.Allowed {
			t.Fatalf("protected perimeter %q must escalate in a4/green_autopilot", p)
		}
	}

	failCases := []struct {
		name string
		mut  func(*AutonomyGateInput)
	}{
		{"A3 stage hard block", func(in *AutonomyGateInput) { in.Stage = "A3" }},
		{"legacy L3 stage hard block", func(in *AutonomyGateInput) { in.Stage = "L3" }},
		{"A1 without coordinator actor", func(in *AutonomyGateInput) { in.Stage, in.ItemKind = "A1", "ask" }},
		{"proposal kind without coordinator actor", func(in *AutonomyGateInput) { in.Stage, in.ItemKind = "A1", "proposal" }},
		{"ask kind without coordinator actor", func(in *AutonomyGateInput) { in.ItemKind = "ask" }},
		{"critical kind", func(in *AutonomyGateInput) { in.ItemKind = "critical" }},
		{"open A1 blocker", func(in *AutonomyGateInput) { in.HasOpenA1 = true }},
		{"open legacy L1 blocker", func(in *AutonomyGateInput) { in.HasOpenL1 = true }},
		{"high risk", func(in *AutonomyGateInput) { in.Risk = reviewpolicy.RiskHigh }},
		{"tainted", func(in *AutonomyGateInput) { in.Tainted = true }},
		{"untrusted source", func(in *AutonomyGateInput) { in.SourceUntrusted = true }},
		{"preflight warnings", func(in *AutonomyGateInput) { in.PreflightWarnings = 1 }},
		{"preflight failed", func(in *AutonomyGateInput) { in.PreflightFailed = true }},
		{"evaluator missing", func(in *AutonomyGateInput) { in.EvaluatorPassed = nil }},
		{"evaluator failed", func(in *AutonomyGateInput) { in.EvaluatorPassed = boolPtr(false) }},
		{"tree_sha mismatch", func(in *AutonomyGateInput) { in.TreeSHAMatched = boolPtr(false) }},
		{"test-guard missing", func(in *AutonomyGateInput) { in.TestGuardPassed = nil }},
		{"test-guard failed", func(in *AutonomyGateInput) { in.TestGuardPassed = boolPtr(false) }},
		{"reflexion missing", func(in *AutonomyGateInput) { in.ReflexionPassed = nil }},
		{"reflexion failed", func(in *AutonomyGateInput) { in.ReflexionPassed = boolPtr(false) }},
		{"erosion missing", func(in *AutonomyGateInput) { in.ErosionPassed = nil }},
		{"erosion failed", func(in *AutonomyGateInput) { in.ErosionPassed = boolPtr(false) }},
		{"A4 merge_checks failed", func(in *AutonomyGateInput) { in.Stage, in.MergeChecksPassed = "A4", boolPtr(false) }},
		{"A4 dirtyPaths", func(in *AutonomyGateInput) {
			in.Stage, in.MergeChecksPassed, in.DirtyPaths = "A4", boolPtr(true), []string{"README.md"}
		}},
	}
	for _, tc := range failCases {
		in := greenA2("task-1")
		tc.mut(&in)
		if dec := EvaluateAutonomyGate(autoCfg, in); dec.Allowed {
			t.Fatalf("case %q must fail closed, got %+v", tc.name, dec)
		}
	}

	// >350 LOC diff escalates with explicit anti-drift audit reason.
	bigIn := greenA2("task-1")
	bigIn.DiffLOC = 351
	if dec := EvaluateAutonomyGate(autoCfg, bigIn); dec.Allowed || !dec.AuditSampled || dec.Reason != AutonomyAuditSampleReason {
		t.Fatalf(">350 LOC must trigger audit sampling reason %q, got %+v", AutonomyAuditSampleReason, dec)
	}

	// Deterministic ~10% probabilistic audit sampling over 200 items.
	sampleCfg := AutonomySettings{ControlLevel: ControlLevelA4, AutonomyMode: AutonomyModeGreenAutopilot, AuditSamplePct: 10, MergeVetoSeconds: 15}
	sampledCount := 0
	for i := range 200 {
		id := fmt.Sprintf("task-sample-%03d", i)
		d1 := EvaluateAutonomyGate(sampleCfg, greenA2(id))
		d2 := EvaluateAutonomyGate(sampleCfg, greenA2(id))
		if d1.Allowed != d2.Allowed || d1.AuditBucket != d2.AuditBucket || d1.AuditSampled != d2.AuditSampled {
			t.Fatalf("sampling must be deterministic for %s: %+v vs %+v", id, d1, d2)
		}
		if d1.AuditSampled {
			if d1.Allowed || d1.Reason != AutonomyAuditSampleReason {
				t.Fatalf("sampled item must escalate with %q, got %+v", AutonomyAuditSampleReason, d1)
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
	if st.AutonomyMode != AutonomyModeStrict || st.AuditSamplePct != 10 || st.MergeVetoSeconds != 15 {
		t.Fatalf("unexpected migration 027 defaults: %+v", st)
	}

	// Verify PG17 CHECK constraints reject out-of-range values and a3.
	for _, sql := range []string{
		"UPDATE ctx_next.coordinator_settings SET control_level = 'a3' WHERE id = 1",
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

	// Agents MUST get 403 Forbidden on ALL autonomy endpoints and decision/merge routes.
	for _, ep := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/coordinator/autonomy", nil},
		{http.MethodPut, "/api/coordinator/autonomy", CoordinatorAutonomyUpdateRequest{AutonomyMode: strPtr(AutonomyModeGreenAutopilot)}},
		{http.MethodPost, "/api/coordinator/autonomy/veto", CoordinatorAutonomyActionRequest{ID: 1}},
		{http.MethodPost, "/api/coordinator/autonomy/undo", CoordinatorAutonomyActionRequest{ID: 1}},
		{http.MethodPost, "/api/coordinator/autonomy/override", CoordinatorAutonomyOverrideRequest{ID: 1}},
		{http.MethodPost, "/api/git/merge", mergeRequest{Confirm: true}},
		{http.MethodPost, "/api/action", Command{Action: "approve", ID: 1}},
	} {
		rec := callAutonomyAPI(t, f, true, ep.method, ep.path, ep.body)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("agent %s %s expected 403, got HTTP %d: %s", ep.method, ep.path, rec.Code, rec.Body.String())
		}
	}

	// Operator validation rejects invalid autonomy settings with 400.
	if rec := callAutonomyAPI(t, f, false, http.MethodPut, "/api/coordinator/autonomy", CoordinatorAutonomyUpdateRequest{AutonomyMode: strPtr("invalid")}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid mode, got %d", rec.Code)
	}
	if rec := callAutonomyAPI(t, f, false, http.MethodPut, "/api/coordinator/autonomy", CoordinatorAutonomyUpdateRequest{AuditSamplePct: intPtr(55)}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid audit_sample_pct, got %d", rec.Code)
	}
	if rec := callAutonomyAPI(t, f, false, http.MethodPut, "/api/coordinator/autonomy", CoordinatorAutonomyUpdateRequest{MergeVetoSeconds: intPtr(99)}); rec.Code != http.StatusBadRequest {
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

	f.postCheckOutcome(t, checkOutcomeRequest{
		Rev: f.Rev, Run: startRes.Run, Plan: 1, Task: taskID, Part: "R1",
		Repo: repo.Key, Root: repo.Path, Branch: branch, SHA: sha, TreeSHA: tree, Holder: "agent",
		Checks: []checkOutcomeItem{{CheckKey: "unit", Passed: true, ExitCode: 0, DurationMS: 10, EvidenceRef: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}},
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
	putAutonomySettings(t, f, CoordinatorAutonomyUpdateRequest{
		AutonomyMode: strPtr(AutonomyModeSemiAuto), AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(0),
	})
	tSemi := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Semi-auto task"}, 200)
	pSemi := postActionRes(t, f, Command{Action: "plan", Task: tSemi, Rows: []Criteria{{Text: "Update doc", Paths: []string{"docs/semi.md"}, RequiredChecks: []string{"unit"}}}})
	assertDecisionActor(t, f, pSemi.Request, AutonomyActorSystem)

	mainBefore := f.git("rev-parse", "main")
	subReqID, _ := submitGreenPart(t, f, tSemi, "feat/semi", "docs/semi.md", "# Semi Auto\n")
	assertDecisionActor(t, f, subReqID, AutonomyActorSystem)
	if mainAfter := f.git("rev-parse", "main"); mainAfter != mainBefore {
		t.Fatalf("semi_auto must NOT auto-merge L4: main moved from %s to %s", mainBefore, mainAfter)
	}

	// 3. Protected perimeter path (internal/security/...) MUST NOT auto-accept even in green_autopilot.
	putAutonomySettings(t, f, CoordinatorAutonomyUpdateRequest{
		AutonomyMode: strPtr(AutonomyModeGreenAutopilot), AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(0),
	})
	tPerim := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Perimeter task"}, 200)
	pPerim := postActionRes(t, f, Command{Action: "plan", Task: tPerim, Rows: []Criteria{{Text: "Touch security", Paths: []string{"internal/security/guard.go"}, RequiredChecks: []string{"unit"}}}})
	assertDecisionActor(t, f, pPerim.Request, "")

	// 4. Probabilistic audit sampling: audit_sample_pct=50 + deterministic sampled task escalates with audit_sampled=true.
	putAutonomySettings(t, f, CoordinatorAutonomyUpdateRequest{
		AutonomyMode: strPtr(AutonomyModeGreenAutopilot), AuditSamplePct: intPtr(50), MergeVetoSeconds: intPtr(0),
	})
	var sampledTask string
	for i := range 50 {
		cand := f.post(t, Command{Action: "create", Repo: repo.Key, Title: fmt.Sprintf("Sample probe %d", i)}, 200)
		if AutonomyAuditBucket(cand, 1) < 50 {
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
		if entry.RequestID == pSampled.Request && entry.AuditSampled && entry.Reason == AutonomyAuditSampleReason {
			foundSampleLog = true
			break
		}
	}
	if !foundSampleLog {
		t.Fatalf("expected audit_sample log entry with reason %q for req %d", AutonomyAuditSampleReason, pSampled.Request)
	}
}

func TestAutonomyGreenAutopilotL4VetoAndUndo(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	// Configure repository merge check acceptance for verified scenario evidence.
	t.Setenv("VRN_MERGE_CHECKS", `{"*":{"command":"true","accept_verified_scenarios":true}}`)

	// Part A: L4 veto window cancels auto-merge before main changes.
	putAutonomySettings(t, f, CoordinatorAutonomyUpdateRequest{
		AutonomyMode: strPtr(AutonomyModeGreenAutopilot), AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(30),
	})
	tVeto := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "L4 veto test"}, 200)
	pVeto := postActionRes(t, f, Command{Action: "plan", Task: tVeto, Rows: []Criteria{{Text: "Doc for veto", Paths: []string{"docs/veto.md"}, RequiredChecks: []string{"unit"}}}})
	assertDecisionActor(t, f, pVeto.Request, AutonomyActorSystem)

	mainBeforeVeto := f.git("rev-parse", "main")
	subVetoReq, _ := submitGreenPart(t, f, tVeto, "feat/veto", "docs/veto.md", "# Veto Window\n")
	assertDecisionActor(t, f, subVetoReq, AutonomyActorSystem)

	var pendingID int64
	deadline := time.Now().Add(4 * time.Second)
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

	vetoRec := callAutonomyAPI(t, f, false, http.MethodPost, "/api/coordinator/autonomy/veto", CoordinatorAutonomyActionRequest{ID: pendingID, Reason: "Ручная проверка"})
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
	putAutonomySettings(t, f, CoordinatorAutonomyUpdateRequest{
		AutonomyMode: strPtr(AutonomyModeGreenAutopilot), AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(0),
	})
	tAuto := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "L4 auto-merge + undo"}, 200)
	pAuto := postActionRes(t, f, Command{Action: "plan", Task: tAuto, Rows: []Criteria{{Text: "Doc for auto merge", Paths: []string{"docs/autopilot-merge.md"}, RequiredChecks: []string{"unit"}}}})
	assertDecisionActor(t, f, pAuto.Request, AutonomyActorSystem)

	preMergeSHA := f.git("rev-parse", "main")
	subAutoReq, subSHA := submitGreenPart(t, f, tAuto, "feat/auto", "docs/autopilot-merge.md", "# Auto Merged\n")
	assertDecisionActor(t, f, subAutoReq, AutonomyActorSystem)

	var mergedEntry dbgen.AutonomyAuditLog
	deadline = time.Now().Add(6 * time.Second)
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
	undoRec := callAutonomyAPI(t, f, false, http.MethodPost, "/api/coordinator/autonomy/undo", CoordinatorAutonomyActionRequest{ID: mergedEntry.ID, Reason: "Откат после авто-слияния"})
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
