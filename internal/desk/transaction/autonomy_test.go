package transaction_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/transaction"
	"vernier/internal/openspec"
)

func TestBuildSubmitAutonomyInputResolvesRunTaintPathsAndArchGates(t *testing.T) {
	f := newProjectFixture(t)
	ctx := t.Context()
	repo := f.app.repos[f.app.project]

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "B2 BuildSubmitAutonomyInput"}, 200)
	f.post(t, Command{
		Action: "plan",
		Task:   taskID,
		Rows:   []Criteria{{Text: "Edit security guard", Paths: []string{"internal/security/b2_guard.go"}}},
	}, 200)
	planReq := f.Tasks[0].Request
	f.post(t, Command{Action: "approve", ID: planReq}, 200)

	f.git("checkout", "-B", "feat/b2-guard", "main")
	baseSHA := f.git("rev-parse", "HEAD")
	start := Command{Rev: f.Rev, Action: "start", Task: taskID, Part: "R1", Root: repo.Path, Branch: "feat/b2-guard", SHA: baseSHA}
	runID := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)

	targetFile := filepath.Join(repo.Path, "internal/security/b2_guard.go")
	if err := os.MkdirAll(filepath.Dir(targetFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetFile, []byte("package security\n\nfunc B2Guard() bool { return true }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "internal/security/b2_guard.go")
	f.git("commit", "-m", "security: add b2 guard")
	commitSHA := f.git("rev-parse", "HEAD")
	treeSHA, err := repo.CommitTreeSHA(ctx, commitSHA)
	if err != nil {
		t.Fatalf("CommitTreeSHA: %v", err)
	}

	// Seed failed reflexion and erosion outcomes on the run before submit ends it.
	for _, key := range []string{"arch-reflexion", "arch-erosion"} {
		if _, err := f.app.db.Exec(ctx,
			`INSERT INTO ctx_next.run_check_outcome (run_id, task_id, plan_rev, part, check_key, source, code_sha, tree_sha, passed, exit_code, duration_ms, evidence_ref, output_excerpt)
			 VALUES ($1, $2::uuid, 1, 'R1', $3, 'agent', $4, $5, false, 1, 10, 'sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb', 'failed')`,
			runID, taskID, key, commitSHA, treeSHA,
		); err != nil {
			t.Fatalf("seed run_check_outcome %s: %v", key, err)
		}
	}

	f.post(t, Command{
		Action: "submit", Task: taskID, Part: "R1", Run: runID,
		Root: repo.Path, Branch: "feat/b2-guard", SHA: commitSHA, Body: "Submitted security guard",
	}, 200)
	subReq := f.Tasks[0].Parts[0].Request

	// Mark the now-ended work_run tainted to verify completed run taint is preserved when Command{Run: 0} is passed.
	if _, err := f.app.db.Exec(ctx, `UPDATE ctx_next.work_run SET tainted = true, taint_source = 'untrusted-mail' WHERE id = $1`, runID); err != nil {
		t.Fatalf("mark work_run tainted: %v", err)
	}

	buildInput := func(clearPartScope bool) (reviewpolicy.RiskTier, []string, int, bool, bool, bool) {
		t.Helper()
		tx, err := f.app.db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		sub, err := dbgen.New(tx).AutonomyGetSubmitContext(ctx, subReq)
		if err != nil {
			t.Fatalf("AutonomyGetSubmitContext: %v", err)
		}
		if clearPartScope {
			sub.Part = ""
		}
		w := f.app.transactions().NewWork(ctx, tx)
		in, sha := w.BuildSubmitAutonomyInput(sub.TaskID, Command{}, sub)
		if sha != commitSHA {
			t.Fatalf("sha=%q want %q", sha, commitSHA)
		}
		refOK := in.ReflexionPassed != nil && *in.ReflexionPassed
		eroOK := in.ErosionPassed != nil && *in.ErosionPassed
		return in.Risk, in.Paths, in.DiffLOC, in.Tainted, refOK, eroOK
	}

	t.Run("resolves_run_from_request_id_for_paths_taint_and_arch_outcomes", func(t *testing.T) {
		risk, paths, diffLOC, tainted, refOK, eroOK := buildInput(false)
		if !slices.Contains(paths, "internal/security/b2_guard.go") {
			t.Fatalf("expected protected perimeter path in Paths, got %v", paths)
		}
		if diffLOC <= 0 {
			t.Fatalf("expected positive DiffLOC from resolved run baseSHA, got %d", diffLOC)
		}
		if risk != reviewpolicy.RiskHigh {
			t.Fatalf("expected RiskHigh for security path, got %q", risk)
		}
		if !tainted {
			t.Fatalf("expected Tainted=true from completed work_run linked to request_id")
		}
		if refOK || eroOK {
			t.Fatalf("expected failed reflexion/erosion run_check_outcome to block arch gates, got ref=%v ero=%v", refOK, eroOK)
		}
	})

	t.Run("fallback_merge_base_recovers_paths_when_no_work_run_linked", func(t *testing.T) {
		if _, err := f.app.db.Exec(ctx, `UPDATE ctx_next.work_run SET outcome = 'stopped', request_id = NULL WHERE id = $1`, runID); err != nil {
			t.Fatalf("unlink work_run: %v", err)
		}
		risk, paths, diffLOC, _, _, _ := buildInput(true)
		if !slices.Contains(paths, "internal/security/b2_guard.go") {
			t.Fatalf("expected merge-base fallback to recover diff paths even without work_run/desk_scope, got %v", paths)
		}
		if diffLOC <= 0 {
			t.Fatalf("expected positive DiffLOC from merge-base fallback, got %d", diffLOC)
		}
		if risk != reviewpolicy.RiskHigh {
			t.Fatalf("expected RiskHigh after merge-base diff recovery, got %q", risk)
		}
	})
}

func TestBuildSubmitAutonomyInputBlocksMissingRequiredScenarioEvidence(t *testing.T) {
	f := newProjectFixture(t)
	ctx := t.Context()
	repo := f.app.repos[f.app.project]
	const reqScenario = "go test ./..."

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Required scenario evidence gate"}, 200)
	f.post(t, Command{
		Action: "plan", Task: taskID,
		Rows: []Criteria{{Text: "Add helper", Paths: []string{"internal/demo/helper.go"}, RequiredChecks: []string{reqScenario}}},
	}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	baseSHA := f.git("rev-parse", "main")
	targetFile := filepath.Join(repo.Path, "internal/demo/helper.go")

	submitWithScenario := func(branch, scenario, ref string) (int64, coord.AutonomyGateInput) {
		t.Helper()
		f.git("checkout", "-B", branch, "main")
		runID := acceptedAction(t, postFeature(f.handler, Command{
			Rev: f.Rev, Action: "start", Task: taskID, Part: "R1", Root: repo.Path, Branch: branch, SHA: baseSHA,
		})).Run
		f.read(t)
		if err := os.MkdirAll(filepath.Dir(targetFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(targetFile, []byte("package demo\n\nfunc Helper() int { return 1 }\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		f.git("add", "internal/demo/helper.go")
		f.git("commit", "-m", "demo: add helper")
		commitSHA := f.git("rev-parse", "HEAD")
		treeSHA, err := repo.CommitTreeSHA(ctx, commitSHA)
		if err != nil {
			t.Fatalf("CommitTreeSHA: %v", err)
		}
		f.recordPassedCheckOutcome(t, runID, taskID, repo, branch, commitSHA, treeSHA, ref)
		f.read(t)
		f.post(t, Command{
			Action: "submit", Task: taskID, Part: "R1", Run: runID,
			Root: repo.Path, Branch: branch, SHA: commitSHA, Body: "Submit " + scenario,
			Evidence: []openspec.ScenarioEvidence{{
				Scenario: scenario, Test: reqScenario, Status: openspec.EvidencePassed,
				SHA: commitSHA, TreeSHA: treeSHA, Report: validEvalScenarioReport(commitSHA, treeSHA),
			}},
		}, 200)
		reqID := f.Tasks[0].Parts[0].Request
		tx, err := f.app.db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		sub, err := dbgen.New(tx).AutonomyGetSubmitContext(ctx, reqID)
		if err != nil {
			t.Fatalf("AutonomyGetSubmitContext: %v", err)
		}
		in, _ := f.app.transactions().NewWork(ctx, tx).BuildSubmitAutonomyInput(sub.TaskID, Command{Run: runID}, sub)
		return reqID, in
	}

	mismatchReq, mismatchIn := submitWithScenario("feat/req-scenario-1", "short-slug", "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc")
	var missingCount int
	if err := f.app.db.QueryRow(ctx,
		"SELECT COUNT(*) FROM review_scenario_evidence WHERE request_id = $1 AND required AND status <> 'passed'",
		mismatchReq,
	).Scan(&missingCount); err != nil || missingCount != 1 {
		t.Fatalf("expected 1 missing required scenario evidence row, got count=%d err=%v", missingCount, err)
	}
	if mismatchIn.EvaluatorPassed == nil || *mismatchIn.EvaluatorPassed {
		t.Fatalf("expected EvaluatorPassed=false for mismatched scenario slug, got %v", mismatchIn.EvaluatorPassed)
	}
	yes := true
	mismatchIn.TestGuardPassed, mismatchIn.ReflexionPassed, mismatchIn.ErosionPassed = &yes, &yes, &yes
	a4Cfg := coord.AutonomySettings{
		ControlLevel: coord.ControlLevelA4, AutonomyMode: coord.AutonomyModeGreenAutopilot,
		AutoStage: coord.AutoStageMerge, MaxAutoRisk: coord.AutoRiskAll,
	}
	if dec := coord.EvaluateAutonomyGate(a4Cfg, mismatchIn); dec.Allowed {
		t.Fatalf("expected A2/A4 gate to block auto-accept with missing required scenario, got allowed: %+v", dec)
	}

	f.post(t, Command{Action: "return", ID: mismatchReq, Body: "Use exact plan scenario name"}, 200)
	exactReq, exactIn := submitWithScenario("feat/req-scenario-2", reqScenario, "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd")
	var exactMissingCount int
	if err := f.app.db.QueryRow(ctx,
		"SELECT COUNT(*) FROM review_scenario_evidence WHERE request_id = $1 AND required AND status <> 'passed'",
		exactReq,
	).Scan(&exactMissingCount); err != nil || exactMissingCount != 0 {
		t.Fatalf("expected 0 unpassed required scenario evidence rows for exact submit, got count=%d err=%v", exactMissingCount, err)
	}
	if exactIn.EvaluatorPassed == nil || !*exactIn.EvaluatorPassed {
		t.Fatalf("expected EvaluatorPassed=true for exact passed required scenario, got %v", exactIn.EvaluatorPassed)
	}
	if exactIn.TreeSHAMatched == nil || !*exactIn.TreeSHAMatched {
		t.Fatalf("expected TreeSHAMatched=true for exact passed required scenario, got %v", exactIn.TreeSHAMatched)
	}
	exactIn.TestGuardPassed, exactIn.ReflexionPassed, exactIn.ErosionPassed = &yes, &yes, &yes
	if dec := coord.EvaluateAutonomyGate(a4Cfg, exactIn); !dec.Allowed {
		t.Fatalf("expected A2/A4 gate to allow exact passed required scenario, got denied: %+v", dec)
	}
	if exactReq <= mismatchReq {
		t.Fatalf("expected new review request id after return, got exactReq=%d mismatchReq=%d", exactReq, mismatchReq)
	}
}

func setupChiefAutonomyFixture(t *testing.T, level, autoStage, maxRisk string, auditPct int32) (*projectFixture, func(Command) transaction.Result, func(int64) string) {
	t.Helper()
	f := newProjectFixture(t)
	ctx := t.Context()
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
	if _, err := q.AutonomyUpdateSettings(ctx, dbgen.AutonomyUpdateSettingsParams{
		ControlLevel: level, AutonomyMode: coord.ControlLevelToLegacyMode(level),
		AuditSamplePct: auditPct, MergeVetoSeconds: 0,
		AutoStage: autoStage, MaxAutoRisk: maxRisk,
		MergeTargetMode: coord.MergeTargetMain, HedwigPolicy: coord.HedwigPolicyPause,
	}); err != nil {
		t.Fatalf("AutonomyUpdateSettings(%s): %v", level, err)
	}
	letterStatus := func(letterID int64) string {
		t.Helper()
		var st string
		if err := f.app.db.QueryRow(ctx, `SELECT status FROM letter WHERE id = $1`, letterID).Scan(&st); err != nil {
			t.Fatalf("letter status(%d): %v", letterID, err)
		}
		return st
	}
	receive := func(cmd Command) transaction.Result {
		t.Helper()
		cmd.Rev = f.Rev
		cmd.Action = "receive"
		res := acceptedAction(t, postFeature(f.handler, cmd))
		f.read(t)
		return res
	}
	return f, receive, letterStatus
}

func TestAutonomyProposalGreenFastPathWithChiefEnabled(t *testing.T) {
	lowRows := func(paths ...string) []Criteria {
		return []Criteria{{Text: "Update docs", Paths: paths}}
	}

	// A0 stays manual even with chiefEnabled=true.
	_, receiveA0, statusA0 := setupChiefAutonomyFixture(t, coord.ControlLevelA0, coord.AutoStageManual, coord.AutoRiskLow, 0)
	resA0 := receiveA0(Command{Title: "A0 docs proposal", Body: "Stay pending at A0", Rows: lowRows("docs/a0.md")})
	if resA0.Task != "" || statusA0(resA0.Letter) != "pending" {
		t.Fatalf("A0 must not auto-accept with chiefEnabled=true: res=%+v status=%s", resA0, statusA0(resA0.Letter))
	}

	// Enable A4 (max_auto_risk=all) + chiefEnabled=true to prove green fast-path works
	// AND fail-closed escalation still blocks tainted/untrusted/perimeter/non-low/non-green.
	_, receive, letterStatus := setupChiefAutonomyFixture(t, coord.ControlLevelA4, coord.AutoStageMerge, coord.AutoRiskAll, 0)

	t.Run("green_low_risk_auto_accepts_with_chief_enabled", func(t *testing.T) {
		res := receive(Command{
			Title: "Chief green RiskLow proposal", Body: "Docs only update",
			Rows: lowRows("docs/chief_green.md"),
		})
		if res.Task == "" {
			t.Fatalf("expected 100%% green RiskLow proposal to auto-accept with chiefEnabled=true, got %+v", res)
		}
		if st := letterStatus(res.Letter); st == "pending" {
			t.Fatalf("expected auto-accepted letter not to stay pending, got %q", st)
		}
	})

	t.Run("non_low_risk_and_perimeter_escalate_fail_closed", func(t *testing.T) {
		resMed := receive(Command{
			Title: "Medium risk proposal", Body: "Code change",
			Rows: []Criteria{{Text: "Edit code", Paths: []string{"internal/demo/medium.go"}}},
		})
		if resMed.Task != "" || letterStatus(resMed.Letter) != "pending" {
			t.Fatalf("RiskMedium proposal must escalate to Chief: res=%+v status=%s", resMed, letterStatus(resMed.Letter))
		}
		resPerim := receive(Command{
			Title: "Protected perimeter proposal", Body: "Security guard change",
			Rows: []Criteria{{Text: "Edit security", Paths: []string{"internal/security/guard.go"}}},
		})
		if resPerim.Task != "" || letterStatus(resPerim.Letter) != "pending" {
			t.Fatalf("protected perimeter proposal must escalate to Chief: res=%+v status=%s", resPerim, letterStatus(resPerim.Letter))
		}
	})
}

func TestAutonomyProposalChiefFailClosedEscalations(t *testing.T) {
	f, receive, letterStatus := setupChiefAutonomyFixture(t, coord.ControlLevelA4, coord.AutoStageMerge, coord.AutoRiskAll, 0)
	ctx := t.Context()
	repo := f.app.repos[f.app.project]
	lowRows := func(paths ...string) []Criteria {
		return []Criteria{{Text: "Update docs", Paths: paths}}
	}

	t.Run("untrusted_proposal_escalates_fail_closed", func(t *testing.T) {
		tx, err := f.app.db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		agentCtx := deskkit.WithPrincipal(ctx, deskkit.Principal{ID: "agent:untrusted-test", Role: deskkit.RoleAgent})
		w := f.app.transactions().NewWork(agentCtx, tx)
		var out transaction.Result
		taskID, err := w.Apply(Command{
			Action: "receive", Sender: "Система", Title: "Untrusted docs proposal",
			Body: "Spoofed system sender", Rows: lowRows("docs/untrusted_chief.md"),
		}, &out, nil)
		if err != nil {
			t.Fatalf("Apply untrusted receive: %v", err)
		}
		if taskID != "" {
			t.Fatalf("untrusted proposal must not auto-accept with chiefEnabled=true: task=%q out=%+v", taskID, out)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if st := letterStatus(out.Letter); st != "pending" {
			t.Fatalf("expected untrusted letter status=pending, got %q", st)
		}
	})

	t.Run("non_green_preflight_warning_escalates_fail_closed", func(t *testing.T) {
		guideFile := filepath.Join(repo.Path, "docs/guide.md")
		if err := os.MkdirAll(filepath.Dir(guideFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(guideFile, []byte("# Guide\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		f.git("add", "docs/guide.md")
		f.git("commit", "-m", "docs: add guide")

		// Typo of an existing docs file produces a blocking ghost_path_typo preflight warning on a RiskLow proposal.
		resWarn := receive(Command{
			Title: "Typo docs proposal", Body: "Triggers blocking ghost_path_typo preflight warning",
			Rows: lowRows("docs/giude.md"),
		})
		if len(resWarn.Warnings) == 0 {
			t.Fatalf("expected blocking preflight warning for ghost path typo, got none")
		}
		if resWarn.Task != "" || letterStatus(resWarn.Letter) != "pending" {
			t.Fatalf("non-green proposal with preflight warnings must escalate to Chief: res=%+v status=%s", resWarn, letterStatus(resWarn.Letter))
		}
	})

	t.Run("active_taint_escalates_fail_closed", func(t *testing.T) {
		taintTask := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Taint host task"}, 200)
		f.post(t, Command{Action: "plan", Task: taintTask, Rows: lowRows("docs/taint_host.md")}, 200)
		f.post(t, Command{Action: "approve", ID: f.Tasks[len(f.Tasks)-1].Request}, 200)
		f.git("checkout", "-B", "feat/chief-taint", "main")
		baseSHA := f.git("rev-parse", "HEAD")
		runID := acceptedAction(t, postFeature(f.handler, Command{
			Rev: f.Rev, Action: "start", Task: taintTask, Part: "R1", Root: repo.Path, Branch: "feat/chief-taint", SHA: baseSHA,
		})).Run
		f.read(t)
		f.post(t, Command{Action: "taint_run", Task: taintTask, Run: runID, Body: "external untrusted input"}, 200)
		defer func() {
			f.post(t, Command{Action: "endorse_run", Task: taintTask, Run: runID, Endorsed: true, EndorsedBy: "reviewer"}, 200)
			f.post(t, Command{Action: "stop", Task: taintTask, Run: runID}, 200)
		}()

		resTainted := receive(Command{
			Title: "Tainted green docs proposal", Body: "Must escalate while tainted",
			Rows: lowRows("docs/tainted_chief.md"),
		})
		if resTainted.Task != "" || letterStatus(resTainted.Letter) != "pending" {
			t.Fatalf("proposal must escalate to Chief while active taint exists: res=%+v status=%s", resTainted, letterStatus(resTainted.Letter))
		}
	})
}

type chiefSubmitCase struct {
	title, branch, relPath, content, ref string
	mismatchScenario, taintRun, openAsk  bool
	failReflexion                        bool
}

func runChiefSubmitCase(t *testing.T, f *projectFixture, tc chiefSubmitCase) (int64, string) {
	t.Helper()
	ctx := t.Context()
	repo := f.app.repos[f.app.project]
	const reqScenario = "docs verification"

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: tc.title}, 200)
	rows := []Criteria{{Text: tc.title, Paths: []string{tc.relPath}, RequiredChecks: []string{reqScenario}}}
	if tc.taintRun {
		rows = append(rows, Criteria{Text: tc.title + " peer", Paths: []string{tc.relPath + ".peer"}})
	}
	f.post(t, Command{Action: "plan", Task: taskID, Rows: rows}, 200)
	var planReq int64
	for _, tk := range f.Tasks {
		if tk.ID == taskID {
			planReq = tk.Request
			break
		}
	}
	f.post(t, Command{Action: "approve", ID: planReq}, 200)

	f.git("checkout", "-B", tc.branch, "main")
	baseSHA := f.git("rev-parse", "HEAD")
	runID := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "start", Task: taskID, Part: "R1", Root: repo.Path, Branch: tc.branch, SHA: baseSHA,
	})).Run
	f.read(t)

	targetFile := filepath.Join(repo.Path, filepath.FromSlash(tc.relPath))
	if err := os.MkdirAll(filepath.Dir(targetFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetFile, []byte(tc.content), 0o600); err != nil {
		t.Fatal(err)
	}
	f.git("add", tc.relPath)
	f.git("commit", "-m", "test: "+tc.title)
	commitSHA := f.git("rev-parse", "HEAD")
	treeSHA, err := repo.CommitTreeSHA(ctx, commitSHA)
	if err != nil {
		t.Fatalf("CommitTreeSHA: %v", err)
	}
	f.recordPassedCheckOutcome(t, runID, taskID, repo, tc.branch, commitSHA, treeSHA, tc.ref)
	f.read(t)
	if tc.failReflexion {
		if _, err := f.app.db.Exec(ctx,
			`INSERT INTO ctx_next.run_check_outcome (run_id, task_id, plan_rev, part, check_key, source, code_sha, tree_sha, passed, exit_code, duration_ms, evidence_ref, output_excerpt)
			 VALUES ($1, $2::uuid, 1, 'R1', 'arch-reflexion', 'agent', $3, $4, false, 1, 5, $5, 'reflexion failed')`,
			runID, taskID, commitSHA, treeSHA, tc.ref,
		); err != nil {
			t.Fatalf("seed failed arch-reflexion: %v", err)
		}
	}
	if tc.taintRun {
		if _, err := f.app.db.Exec(ctx,
			`INSERT INTO ctx_next.work_run (task_id, plan_rev, part, root, branch, base_sha, holder, tainted, taint_source, tainted_at)
			 SELECT task_id, plan_rev, 'R2', root || '-taint', branch || '-taint', base_sha, 'taint-peer', true, 'untrusted-mail', now()
			 FROM ctx_next.work_run WHERE id = $1`, runID,
		); err != nil {
			t.Fatalf("seed tainted peer work_run: %v", err)
		}
		defer func() {
			_, _ = f.app.db.Exec(ctx, `UPDATE ctx_next.work_run SET ended_at = now(), outcome = 'stopped' WHERE task_id = $1::uuid AND part = 'R2'`, taskID)
		}()
	}
	if tc.openAsk {
		f.post(t, Command{Action: "ask", Task: taskID, Part: "R1", Title: "Need confirmation", Body: "Open A1 blocker", Options: []string{"Option A", "Option B"}}, 200)
	}
	evScenario := reqScenario
	if tc.mismatchScenario {
		evScenario = "mismatched-scenario"
	}
	submitCmd := Command{
		Action: "submit", Task: taskID, Part: "R1", Run: runID,
		Root: repo.Path, Branch: tc.branch, SHA: commitSHA, Body: "Submit " + tc.title,
		Evidence: []openspec.ScenarioEvidence{{
			Scenario: evScenario, Test: reqScenario, Status: openspec.EvidencePassed,
			SHA: commitSHA, TreeSHA: treeSHA, Report: validEvalScenarioReport(commitSHA, treeSHA),
		}},
	}
	f.post(t, submitCmd, 200)

	var reqID int64
	for _, tk := range f.Tasks {
		if tk.ID == taskID && len(tk.Parts) > 0 {
			reqID = tk.Parts[0].Request
			break
		}
	}
	var verdict string
	if err := f.app.db.QueryRow(ctx,
		`SELECT COALESCE((SELECT verdict FROM decision WHERE request_id = $1 LIMIT 1), 'pending')`,
		reqID,
	).Scan(&verdict); err != nil {
		t.Fatalf("query submit decision(%d): %v", reqID, err)
	}
	return reqID, verdict
}

func TestAutonomySubmitGreenFastPathWithChiefEnabled(t *testing.T) {
	// A1 stays manual for submit even with chiefEnabled=true.
	fA1, _, _ := setupChiefAutonomyFixture(t, coord.ControlLevelA1, coord.AutoStageTriage, coord.AutoRiskLow, 0)
	if _, v := runChiefSubmitCase(t, fA1, chiefSubmitCase{
		title: "A1 submit stays pending", branch: "feat/chief-sub-a1", relPath: "docs/chief_sub_a1.md",
		content: "# A1\n", ref: "sha256:1111111111111111111111111111111111111111111111111111111111111111",
	}); v != "pending" {
		t.Fatalf("A1 must not auto-accept submit with chiefEnabled=true, got verdict=%q", v)
	}

	// A2 + chiefEnabled=true auto-accepts 100% green RiskLow submit.
	fA2, _, _ := setupChiefAutonomyFixture(t, coord.ControlLevelA2, coord.AutoStageReview, coord.AutoRiskLow, 0)
	if _, v := runChiefSubmitCase(t, fA2, chiefSubmitCase{
		title: "A2 green RiskLow submit", branch: "feat/chief-sub-a2", relPath: "docs/chief_sub_a2.md",
		content: "# A2\n", ref: "sha256:2222222222222222222222222222222222222222222222222222222222222222",
	}); v != "approve" {
		t.Fatalf("expected 100%% green RiskLow submit to auto-accept at A2 with chiefEnabled=true, got verdict=%q", v)
	}

	// A0 stays manual for submit even with chiefEnabled=true.
	fA0, _, _ := setupChiefAutonomyFixture(t, coord.ControlLevelA0, coord.AutoStageManual, coord.AutoRiskLow, 0)
	if _, v := runChiefSubmitCase(t, fA0, chiefSubmitCase{
		title: "A0 submit stays pending", branch: "feat/chief-sub-a0", relPath: "docs/chief_sub_a0.md",
		content: "# A0\n", ref: "sha256:3333333333333333333333333333333333333333333333333333333333333333",
	}); v != "pending" {
		t.Fatalf("A0 must not auto-accept submit with chiefEnabled=true, got verdict=%q", v)
	}
}

func TestAutonomySubmitChiefFailClosedEscalations(t *testing.T) {
	// A4 + max_auto_risk=all + chiefEnabled=true proves fast-path ONLY allows 100% green RiskLow
	// and escalates RiskMedium, protected perimeter, non-green A0, taint, and open A1 fail-closed.
	f, _, _ := setupChiefAutonomyFixture(t, coord.ControlLevelA4, coord.AutoStageMerge, coord.AutoRiskAll, 0)
	cases := []struct {
		name, want string
		tc         chiefSubmitCase
	}{
		{"green_low_risk_auto_accepts_at_a4_with_chief", "approve", chiefSubmitCase{
			title: "A4 green docs", branch: "feat/chief-sub-a4-ok", relPath: "docs/chief_sub_a4_ok.md",
			content: "# OK\n", ref: "sha256:4444444444444444444444444444444444444444444444444444444444444444",
		}},
		{"medium_risk_escalates_fail_closed", "pending", chiefSubmitCase{
			title: "Medium code", branch: "feat/chief-sub-med", relPath: "internal/demo/chief_med.go",
			content: "package demo\n\nfunc Med() int { return 1 }\n", ref: "sha256:5555555555555555555555555555555555555555555555555555555555555555",
		}},
		{"protected_perimeter_escalates_fail_closed", "pending", chiefSubmitCase{
			title: "Perimeter guard", branch: "feat/chief-sub-perim", relPath: "internal/security/chief_guard.go",
			content: "package security\n\nfunc ChiefGuard() bool { return true }\n", ref: "sha256:6666666666666666666666666666666666666666666666666666666666666666",
		}},
		{"missing_evaluator_evidence_escalates_fail_closed", "pending", chiefSubmitCase{
			title: "Missing eval", branch: "feat/chief-sub-noeval", relPath: "docs/chief_sub_noeval.md",
			content: "# No eval\n", mismatchScenario: true,
			ref: "sha256:6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a",
		}},
		{"failed_reflexion_escalates_fail_closed", "pending", chiefSubmitCase{
			title: "Failed reflexion", branch: "feat/chief-sub-ref", relPath: "docs/chief_sub_ref.md",
			content: "# Ref\n", failReflexion: true, ref: "sha256:7777777777777777777777777777777777777777777777777777777777777777",
		}},
		{"tainted_run_escalates_fail_closed", "pending", chiefSubmitCase{
			title: "Tainted submit", branch: "feat/chief-sub-taint", relPath: "docs/chief_sub_taint.md",
			content: "# Taint\n", taintRun: true, ref: "sha256:8888888888888888888888888888888888888888888888888888888888888888",
		}},
		{"open_a1_blocker_escalates_fail_closed", "pending", chiefSubmitCase{
			title: "Open A1 submit", branch: "feat/chief-sub-a1open", relPath: "docs/chief_sub_a1open.md",
			content: "# Open A1\n", openAsk: true, ref: "sha256:9999999999999999999999999999999999999999999999999999999999999999",
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, got := runChiefSubmitCase(t, f, c.tc); got != c.want {
				t.Fatalf("case %s: verdict=%q want %q", c.name, got, c.want)
			}
		})
	}
}
