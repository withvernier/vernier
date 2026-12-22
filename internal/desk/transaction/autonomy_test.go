package transaction_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/reviewpolicy"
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
