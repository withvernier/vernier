package transaction_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/reviewpolicy"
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
