package transaction_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func postActionDecode(t *testing.T, f *projectFixture, cmd Command, want int) transaction.Result {
	t.Helper()
	if cmd.Rev == 0 {
		cmd.Rev = f.Rev
	}
	rec := postFeature(f.handler, cmd)
	if rec.Code != want {
		t.Fatalf("%s HTTP %d want %d: %s", cmd.Action, rec.Code, want, rec.Body.String())
	}
	var res transaction.Result
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatalf("decode %s result: %v (%s)", cmd.Action, err, rec.Body.String())
		}
		f.read(t)
	}
	return res
}

func postActionAsAgent(t *testing.T, f *projectFixture, cmd Command) *httptest.ResponseRecorder {
	t.Helper()
	if cmd.Rev == 0 {
		cmd.Rev = f.Rev
	}
	raw, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, origin+"/api/action", bytes.NewReader(raw))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("X-VRN-Role", "agent")
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func startHoldFixtureRun(t *testing.T, f *projectFixture, allowedPaths []string, requiredChecks []string) (string, int64, string) {
	t.Helper()
	repo := f.app.repos[f.app.project]
	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Hold transaction test"}, http.StatusOK)
	f.post(t, Command{
		Action: "plan",
		Task:   task,
		Rows:   []Criteria{{Text: "Implement with hold", Paths: allowedPaths, RequiredChecks: requiredChecks}},
	}, http.StatusOK)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, http.StatusOK)
	head := f.git("rev-parse", "HEAD")
	runID := criticalAccept(t, &f.client, Command{
		Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: head,
	}).Run
	f.read(t)
	return task, runID, head
}

func TestHoldEnterReleaseLifecycleCheckpointsAndAttribution(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	task, runID, head := startHoldFixtureRun(t, f, []string{"reports/"}, nil)

	// Agents cannot enter or release hold (403 Forbidden).
	if rec := postActionAsAgent(t, f, Command{Action: "hold_enter", Task: task, Part: "R1", Run: runID}); rec.Code != http.StatusForbidden {
		t.Fatalf("agent hold_enter = %d, want 403: %s", rec.Code, rec.Body.String())
	}

	// Secret in hold reason is rejected.
	postActionDecode(t, f, Command{
		Action: "hold_enter", Task: task, Part: "R1", Run: runID,
		Reason: "token=" + "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4",
	}, http.StatusBadRequest)

	// Enter hold atomically captures WorktreeTreeSHA and pins refs/vernier/live/<runID>.
	enterRes := postActionDecode(t, f, Command{
		Action: "hold_enter", Task: task, Part: "R1", Run: runID, Reason: "open_in_editor:reports/a.txt:1",
	}, http.StatusOK)
	if enterRes.HoldActive == nil || !*enterRes.HoldActive || enterRes.CheckpointTreeSHA == "" || enterRes.LeaseFingerprint == "" || enterRes.Origin != transaction.HoldOriginHumanDirect {
		t.Fatalf("unexpected hold_enter result: %+v", enterRes)
	}
	pinnedEnter, err := gitcheck.ReadLiveTreeRef(t.Context(), repo.Path, runID)
	if err != nil || pinnedEnter != enterRes.CheckpointTreeSHA {
		t.Fatalf("live ref after enter = (%q, %v), want %q", pinnedEnter, err, enterRes.CheckpointTreeSHA)
	}

	// Same operator calling hold_enter again preserves pre-hold checkpoint.
	reenterRes := postActionDecode(t, f, Command{
		Action: "hold_enter", Task: task, Part: "R1", Run: runID, Reason: "open_in_editor:reports/b.txt:5",
	}, http.StatusOK)
	if reenterRes.CheckpointTreeSHA != enterRes.CheckpointTreeSHA {
		t.Fatalf("re-entering hold must preserve pre-hold checkpoint: got %q want %q", reenterRes.CheckpointTreeSHA, enterRes.CheckpointTreeSHA)
	}

	// While held: check-write and submit fail closed with 403 Forbidden.
	wq := transaction.WriteRequest{
		Rev: f.Rev, Run: runID, Plan: 1, Task: task, Part: "R1",
		Repo: repo.Key, Root: repo.Path, Branch: "feat/one", SHA: head, Paths: []string{"reports/a.txt"},
	}
	f.preflight(t, wq, http.StatusForbidden)
	postActionDecode(t, f, Command{
		Action: "submit", Task: task, Part: "R1", Run: runID, Root: repo.Path, Branch: "feat/one", SHA: head, Body: "blocked submit",
	}, http.StatusForbidden)

	// Operator edits an allowed file during hold.
	target := filepath.Join(repo.Path, "reports", "a.txt")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("operator fix\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Agent still cannot release hold.
	if rec := postActionAsAgent(t, f, Command{Action: "hold_release", Task: task, Part: "R1", Run: runID}); rec.Code != http.StatusForbidden {
		t.Fatalf("agent hold_release = %d, want 403: %s", rec.Code, rec.Body.String())
	}

	// Operator releases hold -> new checkpoint, human_direct attribution, a0_invalidated=true, flipped fingerprint.
	relRes := postActionDecode(t, f, Command{
		Action: "hold_release", Task: task, Part: "R1", Run: runID, Reason: "finished edit",
	}, http.StatusOK)
	if relRes.HoldActive == nil || *relRes.HoldActive {
		t.Fatalf("expected hold_active=false after release, got %+v", relRes)
	}
	if relRes.CheckpointTreeSHA == "" || relRes.CheckpointTreeSHA == enterRes.CheckpointTreeSHA {
		t.Fatalf("expected new checkpoint tree_sha on release: enter=%q release=%q", enterRes.CheckpointTreeSHA, relRes.CheckpointTreeSHA)
	}
	if !slices.Equal(relRes.ChangedFiles, []string{"reports/a.txt"}) || !relRes.A0Invalidated || relRes.Origin != "human_direct" {
		t.Fatalf("unexpected release attribution/delta: %+v", relRes)
	}
	if relRes.LeaseFingerprint == "" || relRes.LeaseFingerprint == enterRes.LeaseFingerprint {
		t.Fatalf("expected flipped lease_fingerprint after release: enter=%q release=%q", enterRes.LeaseFingerprint, relRes.LeaseFingerprint)
	}
	pinnedRel, err := gitcheck.ReadLiveTreeRef(t.Context(), repo.Path, runID)
	if err != nil || pinnedRel != relRes.CheckpointTreeSHA {
		t.Fatalf("live ref after release = (%q, %v), want %q", pinnedRel, err, relRes.CheckpointTreeSHA)
	}

	// Releasing a non-held run fails with 400.
	postActionDecode(t, f, Command{Action: "hold_release", Task: task, Part: "R1", Run: runID}, http.StatusBadRequest)

	// Verify run_live_snapshot has both hold_enter (seq=1) and hold_release (seq=2) with human_direct/operator.
	var snapCount int
	var trigger, originKind, actorKind string
	var a0Inv bool
	if err := f.app.db.QueryRow(t.Context(),
		`SELECT count(*) FROM run_live_snapshot WHERE run_id = $1`, runID,
	).Scan(&snapCount); err != nil || snapCount != 2 {
		t.Fatalf("run_live_snapshot count = (%d, %v), want 2", snapCount, err)
	}
	if err := f.app.db.QueryRow(t.Context(),
		`SELECT trigger_kind, origin_kind, actor_kind, a0_invalidated FROM run_live_snapshot WHERE run_id = $1 AND seq = 2`, runID,
	).Scan(&trigger, &originKind, &actorKind, &a0Inv); err != nil {
		t.Fatal(err)
	}
	if trigger != "hold_release" || originKind != "human_direct" || actorKind != "operator" || !a0Inv {
		t.Fatalf("unexpected release snapshot row: trigger=%q origin=%q actor=%q a0=%v", trigger, originKind, actorKind, a0Inv)
	}

	// After release, check-write succeeds again.
	wq.Rev = f.Rev
	f.preflight(t, wq, http.StatusOK)

	// Verify /api/state projects hold_last_* fields on the active run for contextpack dynamic_tail.
	req := httptest.NewRequest(http.MethodGet, origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, f.handler, testHost)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"hold_last_origin":"human_direct"`) || !strings.Contains(rec.Body.String(), relRes.CheckpointTreeSHA) {
		t.Fatalf("expected state run projection with human_direct hold release metadata: HTTP %d", rec.Code)
	}
}

func TestHoldReleaseRejectsProtectedPathsAndOutOfScopeEditsFailClosed(t *testing.T) {
	t.Setenv("VRN_MERGE_CHECKS", `{"holdout-guard":{"command":"true","holdout":true,"protected_paths":["tests/holdout/"]}}`)
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	// Even if plan allowed tests/holdout/ (or allowed broader dir), ProtectedPaths must fail closed!
	task, runID, _ := startHoldFixtureRun(t, f, []string{"reports/", "tests/"}, nil)

	enterRes := postActionDecode(t, f, Command{Action: "hold_enter", Task: task, Part: "R1", Run: runID}, http.StatusOK)

	// 1. Modify a holdout ProtectedPath -> hold_release MUST fail closed and keep hold_active=true.
	protectedFile := filepath.Join(repo.Path, "tests", "holdout", "frozen_test.go")
	if err := os.MkdirAll(filepath.Dir(protectedFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(protectedFile, []byte("package holdout\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	recProt := postFeature(f.handler, Command{Rev: f.Rev, Action: "hold_release", Task: task, Part: "R1", Run: runID})
	if recProt.Code != http.StatusBadRequest || !strings.Contains(recProt.Body.String(), "holdout") {
		t.Fatalf("protected path hold_release = HTTP %d %s, want 400 mentioning holdout", recProt.Code, recProt.Body.String())
	}
	var stillHeld bool
	if err := f.app.db.QueryRow(t.Context(), `SELECT hold_active FROM work_run WHERE id = $1`, runID).Scan(&stillHeld); err != nil || !stillHeld {
		t.Fatalf("expected hold_active=true after rejected ProtectedPaths release, got (%v, %v)", stillHeld, err)
	}
	if refTree, _ := gitcheck.ReadLiveTreeRef(t.Context(), repo.Path, runID); refTree != enterRes.CheckpointTreeSHA {
		t.Fatalf("live ref must not advance on rejected release: got %q want %q", refTree, enterRes.CheckpointTreeSHA)
	}

	// Revert protected edit, introduce out-of-scope edit -> hold_release MUST fail closed.
	_ = os.Remove(protectedFile)
	outsideFile := filepath.Join(repo.Path, "outside", "stray.txt")
	if err := os.MkdirAll(filepath.Dir(outsideFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideFile, []byte("out of scope\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	recOut := postFeature(f.handler, Command{Rev: f.Rev, Action: "hold_release", Task: task, Part: "R1", Run: runID})
	if recOut.Code != http.StatusBadRequest || !strings.Contains(recOut.Body.String(), "allowed_paths") {
		t.Fatalf("out-of-scope hold_release = HTTP %d %s, want 400 mentioning allowed_paths", recOut.Code, recOut.Body.String())
	}

	// Revert out-of-scope edit and edit an allowed file -> hold_release succeeds.
	_ = os.Remove(outsideFile)
	okFile := filepath.Join(repo.Path, "reports", "valid.txt")
	if err := os.MkdirAll(filepath.Dir(okFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(okFile, []byte("allowed edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	relRes := postActionDecode(t, f, Command{Action: "hold_release", Task: task, Part: "R1", Run: runID}, http.StatusOK)
	if !slices.Equal(relRes.ChangedFiles, []string{"reports/valid.txt"}) {
		t.Fatalf("unexpected changed_files after clean release: %v", relRes.ChangedFiles)
	}
}

func TestHoldReleaseInvalidatesA0EvidenceUntilReevaluated(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	task, runID, _ := startHoldFixtureRun(t, f, []string{"reports/"}, []string{"unit"})

	// 1. Agent creates commit C1 (tree T1) and records passing A0 evaluation outcome for T1.
	reportPath := filepath.Join(repo.Path, "reports", "a.txt")
	if err := os.MkdirAll(filepath.Dir(reportPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(reportPath, []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "reports/a.txt")
	f.git("commit", "-m", "agent: v1")
	c1 := f.git("rev-parse", "HEAD")
	t1 := f.git("rev-parse", "HEAD^{tree}")
	rep1 := validEvalScenarioReport(c1, t1)
	f.recordPassedCheckOutcome(t, runID, task, repo, "feat/one", c1, t1, "sha256:1111111111111111111111111111111111111111111111111111111111111111")

	// 2. No-op hold cycle keeps A0 valid (a0_invalidated=false).
	postActionDecode(t, f, Command{Action: "hold_enter", Task: task, Part: "R1", Run: runID}, http.StatusOK)
	noopRel := postActionDecode(t, f, Command{Action: "hold_release", Task: task, Part: "R1", Run: runID}, http.StatusOK)
	if noopRel.A0Invalidated || len(noopRel.ChangedFiles) != 0 {
		t.Fatalf("no-op hold_release must not invalidate A0: %+v", noopRel)
	}

	// 3. Real human edit during hold -> new tree T2 -> A0 invalidated!
	postActionDecode(t, f, Command{Action: "hold_enter", Task: task, Part: "R1", Run: runID}, http.StatusOK)
	if err := os.WriteFile(reportPath, []byte("v2 human_direct\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rel := postActionDecode(t, f, Command{Action: "hold_release", Task: task, Part: "R1", Run: runID}, http.StatusOK)
	if !rel.A0Invalidated {
		t.Fatalf("expected a0_invalidated=true after human_direct edit, got %+v", rel)
	}

	// Submitting old C1 (with pre-hold passing A0 outcome for T1!) MUST be rejected because watermark invalidated it.
	recOld := postFeature(f.handler, Command{
		Rev: f.Rev, Action: "submit", Task: task, Part: "R1", Run: runID,
		Root: repo.Path, Branch: "feat/one", SHA: c1, Body: "stale evidence",
		Evidence: []openspec.ScenarioEvidence{{
			Scenario: "unit", Required: true, Status: openspec.EvidencePassed,
			Test: "go test ./...", SHA: c1, TreeSHA: t1, Report: rep1,
		}},
	})
	if recOld.Code != http.StatusBadRequest {
		t.Fatalf("submit with invalidated pre-hold A0 evidence = HTTP %d %s, want 400", recOld.Code, recOld.Body.String())
	}

	// Amend into a single commit C2 (tree T2) from run base; submit without re-running A0 MUST also be rejected.
	f.git("add", "reports/a.txt")
	f.git("commit", "--amend", "-m", "human: v2")
	c2 := f.git("rev-parse", "HEAD")
	t2 := f.git("rev-parse", "HEAD^{tree}")
	rep2 := validEvalScenarioReport(c2, t2)
	recNoReeval := postFeature(f.handler, Command{
		Rev: f.Rev, Action: "submit", Task: task, Part: "R1", Run: runID,
		Root: repo.Path, Branch: "feat/one", SHA: c2, Body: "missing fresh A0",
		Evidence: []openspec.ScenarioEvidence{{
			Scenario: "unit", Required: true, Status: openspec.EvidencePassed,
			Test: "go test ./...", SHA: c2, TreeSHA: t2, Report: rep2,
		}},
	})
	if recNoReeval.Code != http.StatusBadRequest {
		t.Fatalf("submit C2 without fresh A0 = HTTP %d %s, want 400", recNoReeval.Code, recNoReeval.Body.String())
	}

	// 4. Record fresh passing A0 evaluation outcome for (C2, T2) -> submit succeeds!
	f.recordPassedCheckOutcome(t, runID, task, repo, "feat/one", c2, t2, "sha256:2222222222222222222222222222222222222222222222222222222222222222")
	subRes := postActionDecode(t, f, Command{
		Action: "submit", Task: task, Part: "R1", Run: runID,
		Root: repo.Path, Branch: "feat/one", SHA: c2, Body: fmt.Sprintf("reverified after hold (%s)", t2[:8]),
		Evidence: []openspec.ScenarioEvidence{{
			Scenario: "unit", Required: true, Status: openspec.EvidencePassed,
			Test: "go test ./...", SHA: c2, TreeSHA: t2, Report: rep2,
		}},
	}, http.StatusOK)
	if subRes.Request <= 0 {
		t.Fatalf("expected successful submit request after fresh A0, got %+v", subRes)
	}
}
