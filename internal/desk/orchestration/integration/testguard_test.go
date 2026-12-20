package integration_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
)

func TestSubmitTestWeakeningGuardAndL3Waiver(t *testing.T) {
	t.Setenv("VRN_OV_HUB_REPO", "")
	a := featureProject(t, "")
	c := client{handler: a.Handler(testHost)}
	c.read(t)
	r := a.repos[a.project]

	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", r.Path,
			"-c", "user.name=test",
			"-c", "user.email=test@example.invalid",
			"-c", "core.hooksPath=/dev/null",
			"-c", "commit.gpgSign=false",
		}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		raw, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, raw)
		}
		return strings.TrimSpace(string(raw))
	}

	pkgDir := filepath.Join(r.Path, "pkg")
	if err := os.MkdirAll(pkgDir, 0700); err != nil {
		t.Fatal(err)
	}
	testFile := filepath.Join(pkgDir, "sample_test.go")
	baseSrc := `package pkg

import "testing"

func TestKeep(t *testing.T) {
	t.Fatal("keep")
}

func TestToSkip(t *testing.T) {
	t.Error("check")
}

func TestToEmpty(t *testing.T) {
	t.Error("one")
	t.Error("two")
}
`
	if err := os.WriteFile(testFile, []byte(baseSrc), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "pkg/sample_test.go")
	git("commit", "-m", "init baseline tests")
	baseSHA := git("rev-parse", "HEAD")

	git("switch", "-c", "feat/guard-r1")

	task := c.post(t, Command{Action: "create", Repo: a.project, Title: "Test guard task"}, 200)
	plan := Command{
		Action: "plan",
		Task:   task,
		Rows: []Criteria{
			{Text: "Update pkg tests", Paths: []string{"pkg/"}},
			{Text: "Second clean part", Paths: []string{"other/"}},
		},
	}
	c.post(t, plan, 200)
	planReqID := c.Tasks[0].Request
	c.post(t, Command{Action: "approve", ID: planReqID}, 200)

	startRes := acceptedAction(t, postFeature(c.handler, Command{
		Action: "start",
		Rev:    c.Rev,
		Task:   task,
		Part:   "R1",
		SHA:    baseSHA,
		Root:   r.Path,
		Branch: "feat/guard-r1",
	}))
	c.read(t)
	runID := startRes.Run

	// Weaken tests: delete TestKeep, skip TestToSkip, zero out TestToEmpty.
	weakSHA, expectedReport, submitCmd := assertWeakeningBlocksFirstSubmission(t, testFile, git, r, baseSHA, &c, task, runID)

	// Verify active work_run remained open and no review_request was created for R1.
	readGuardState := assertRejectedTestWeakeningPersistsEvidenceOnly(t, a, runID, task, planReqID, expectedReport, &c)

	// Raise L3 critical request for this exact digest.
	critLetter := assertL3WaiverAppliesOnlyToApprovedTestDigest(t, &c, task, expectedReport, submitCmd, testFile, git, r, baseSHA)

	// Reset branch back to the exact L3-approved commit (weakSHA) and submit: MUST succeed!
	assertWaivedAndCleanSubmissionsSucceed(t, git, weakSHA, &c, submitCmd, a, expectedReport, readGuardState, critLetter, baseSHA, task, r)
}

func assertWeakeningBlocksFirstSubmission(t *testing.T, testFile string, git func(args ...string) string, r gitcheck.Repository, baseSHA string, c *client, task string, runID int64) (string, gitcheck.TestWeakeningReport, Command) {
	t.Helper()
	weakSrc := `package pkg

import "testing"

func TestToSkip(t *testing.T) {
	t.Skip("disabled")
	t.Error("check")
}

func TestToEmpty(t *testing.T) {
	_ = 1
}
`
	if err := os.WriteFile(testFile, []byte(weakSrc), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "pkg/sample_test.go")
	git("commit", "-m", "weaken tests")
	weakSHA := git("rev-parse", "HEAD")

	expectedReport, err := r.CheckTestWeakening(t.Context(), baseSHA, weakSHA)
	if err != nil {
		t.Fatalf("CheckTestWeakening failed: %v", err)
	}
	if expectedReport.Passed || len(expectedReport.Findings) != 3 {
		t.Fatalf("expected 3 findings, got %+v", expectedReport)
	}

	submitCmd := Command{
		Action: "submit",
		Rev:    c.Rev,
		Task:   task,
		Part:   "R1",
		Run:    runID,
		Body:   "attempted submit with weakened tests",
		SHA:    weakSHA,
		Branch: "feat/guard-r1",
		Root:   r.Path,
	}
	rec := postFeature(c.handler, submitCmd)
	if rec.Code != 400 {
		t.Fatalf("expected 400 on weakened tests submit, got %d: %s", rec.Code, rec.Body.String())
	}
	errMsg := rec.Body.String()
	for _, want := range []string{
		"pkg/sample_test.go:5 TestKeep (test_deleted)",
		"pkg/sample_test.go:6 TestToSkip (test_skipped)",
		"pkg/sample_test.go:10 TestToEmpty (assertions_reduced: 2 -> 0)",
		"test-guard:" + expectedReport.Digest,
	} {
		if !strings.Contains(errMsg, want) {
			t.Fatalf("reject message %q missing %q", errMsg, want)
		}
	}
	return weakSHA, expectedReport, submitCmd
}

func assertRejectedTestWeakeningPersistsEvidenceOnly(t *testing.T, a *App, runID int64, task string, planReqID int64, expectedReport gitcheck.TestWeakeningReport, c *client) func() (*guardView, *guardView) {
	t.Helper()
	var openRuns, partRequests int
	if err := a.db.QueryRow(t.Context(), "select count(*) from work_run where id=$1 and ended_at is null", runID).Scan(&openRuns); err != nil || openRuns != 1 {
		t.Fatalf("expected open run %d, got count=%d err=%v", runID, openRuns, err)
	}
	if err := a.db.QueryRow(t.Context(), "select count(*) from review_request where task_id=$1 and part='R1'", task).Scan(&partRequests); err != nil || partRequests != 0 {
		t.Fatalf("expected 0 part review_requests, got %d err=%v", partRequests, err)
	}

	// Verify failed check_outcome and test_guard_outcome persisted despite submit rollback.
	var failedOutcomes int
	var evidenceRef string
	if err := a.db.QueryRow(t.Context(), `
		select count(*), coalesce(max(o.evidence_ref), '')
		from check_attempt a
		join check_outcome o on o.attempt_id = a.id
		where a.request_id = $1 and a.check_key = 'test_weakening_guard' and o.passed = false`,
		planReqID).Scan(&failedOutcomes, &evidenceRef); err != nil || failedOutcomes != 1 {
		t.Fatalf("expected 1 persisted failed check_outcome, got %d err=%v", failedOutcomes, err)
	}
	if !strings.Contains(evidenceRef, "test-guard:"+expectedReport.Digest) {
		t.Fatalf("unexpected failed check_outcome evidence_ref: %q", evidenceRef)
	}

	// Verify test_guard_outcome immutability trigger.
	if _, err := a.db.Exec(t.Context(), "update test_guard_outcome set passed=true"); err == nil {
		t.Fatal("expected immutable trigger to reject UPDATE on test_guard_outcome")
	}
	if _, err := a.db.Exec(t.Context(), "delete from test_guard_outcome"); err == nil {
		t.Fatal("expected immutable trigger to reject DELETE on test_guard_outcome")
	}

	// Verify /api/state exposes failed test_guard on both part and active run.
	readGuardState := func() (partGuard *guardView, runGuard *guardView) {
		t.Helper()
		req := httptest.NewRequest("GET", origin+"/api/state", nil)
		req.Header.Set("X-VRN-Desk", "1")
		attachOperatorSession(req, c.handler, testHost)
		stateRec := httptest.NewRecorder()
		c.handler.ServeHTTP(stateRec, req)
		if stateRec.Code != 200 {
			t.Fatalf("state HTTP %d", stateRec.Code)
		}
		var snap struct {
			Data struct {
				Tasks []struct {
					ID   string `json:"id"`
					Runs []struct {
						ID        int64      `json:"id"`
						TestGuard *guardView `json:"test_guard"`
					} `json:"runs"`
					Parts []struct {
						Key       string     `json:"key"`
						TestGuard *guardView `json:"test_guard"`
					} `json:"parts"`
				} `json:"tasks"`
			} `json:"data"`
		}
		if err := json.Unmarshal(stateRec.Body.Bytes(), &snap); err != nil {
			t.Fatal(err)
		}
		for _, tk := range snap.Data.Tasks {
			if tk.ID != task {
				continue
			}
			for _, p := range tk.Parts {
				if p.Key == "R1" {
					partGuard = p.TestGuard
				}
			}
			for _, u := range tk.Runs {
				if u.ID == runID {
					runGuard = u.TestGuard
				}
			}
		}
		return partGuard, runGuard
	}

	pg, rg := readGuardState()
	if pg == nil || pg.Passed || pg.FindingsDigest != expectedReport.Digest || len(pg.Findings) != 3 || pg.WaivedByLetter != nil {
		t.Fatalf("unexpected part test_guard state: %+v", pg)
	}
	if rg == nil || rg.Passed || rg.FindingsDigest != expectedReport.Digest || len(rg.Findings) != 3 {
		t.Fatalf("unexpected run test_guard state: %+v", rg)
	}
	return readGuardState
}

func assertL3WaiverAppliesOnlyToApprovedTestDigest(t *testing.T, c *client, task string, expectedReport gitcheck.TestWeakeningReport, submitCmd Command, testFile string, git func(args ...string) string, r gitcheck.Repository, baseSHA string) int64 {
	t.Helper()
	c.read(t)
	critLetter := criticalAccept(t, c, Command{
		Action: "critical",
		Task:   task,
		Part:   "R1",
		Plan:   1,
		Change: "Согласовать ослабление тестов test-guard:" + expectedReport.Digest,
		Body:   "Устаревшие тесты будут перенесены в интеграционный набор",
	}).Letter

	// While L3 is still pending, submit remains blocked.
	submitCmd.Rev = c.Rev
	if rec := postFeature(c.handler, submitCmd); rec.Code != 400 {
		t.Fatalf("expected 400 while L3 pending, got %d: %s", rec.Code, rec.Body.String())
	}

	// Approve L3 with ConfirmL3=true and valid PageSHA256.
	critView := criticalSnapshot(t, c, task, "R1", "pending", critLetter)
	c.post(t, Command{
		Action:     "decide_critical",
		Task:       task,
		Part:       "R1",
		Plan:       1,
		ID:         critLetter,
		Verdict:    "approve",
		ConfirmL3:  true,
		PageSHA256: critView.Critical.PageSHA256,
	}, 200)

	// Now suppose tests are weakened DIFFERENTLY (new digest) BEFORE submitting:
	// the old L3 approval MUST NOT unlock the new digest!
	weakerSrc := `package pkg

import "testing"

func TestToSkip(t *testing.T) {
	t.Skip("disabled 1")
	t.Skip("disabled 2")
	t.Error("check")
}

func TestToEmpty(t *testing.T) {
	_ = 1
}
`
	if err := os.WriteFile(testFile, []byte(weakerSrc), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "pkg/sample_test.go")
	git("commit", "--amend", "-m", "weaken tests further")
	weakerSHA := git("rev-parse", "HEAD")

	weakerReport, err := r.CheckTestWeakening(t.Context(), baseSHA, weakerSHA)
	if err != nil {
		t.Fatal(err)
	}
	if weakerReport.Digest == expectedReport.Digest {
		t.Fatal("expected different digest after additional weakening")
	}

	c.read(t)
	badChanged := submitCmd
	badChanged.Rev = c.Rev
	badChanged.SHA = weakerSHA
	recChanged := postFeature(c.handler, badChanged)
	if recChanged.Code != 400 || !strings.Contains(recChanged.Body.String(), "test-guard:"+weakerReport.Digest) {
		t.Fatalf("expected 400 with new digest %s, got %d: %s", weakerReport.Digest, recChanged.Code, recChanged.Body.String())
	}
	return critLetter
}

func assertWaivedAndCleanSubmissionsSucceed(t *testing.T, git func(args ...string) string, weakSHA string, c *client, submitCmd Command, a *App, expectedReport gitcheck.TestWeakeningReport, readGuardState func() (*guardView, *guardView), critLetter int64, baseSHA string, task string, r gitcheck.Repository) {
	t.Helper()
	git("reset", "--hard", weakSHA)
	c.read(t)
	submitCmd.Rev = c.Rev
	submitCmd.SHA = weakSHA
	okRes := acceptedAction(t, postFeature(c.handler, submitCmd))
	if okRes.Request == 0 {
		t.Fatalf("expected created review_request after L3 approval, got %+v", okRes)
	}

	// Verify passed check_outcome and waived_by_letter in DB and state.
	var passedOK bool
	var okEvidence string
	if err := a.db.QueryRow(t.Context(), `
		select o.passed, o.evidence_ref
		from check_attempt a
		join check_outcome o on o.attempt_id = a.id
		where a.request_id = $1 and a.check_key = 'test_weakening_guard'
		order by a.id desc limit 1`,
		okRes.Request).Scan(&passedOK, &okEvidence); err != nil || !passedOK {
		t.Fatalf("expected passed check_outcome on request %d, got passed=%v err=%v", okRes.Request, passedOK, err)
	}
	if !strings.Contains(okEvidence, "test-guard:"+expectedReport.Digest) || !strings.Contains(okEvidence, "waived_by_letter:") {
		t.Fatalf("unexpected accepted evidence_ref: %q", okEvidence)
	}

	pgAfter, _ := readGuardState()
	if pgAfter == nil || !pgAfter.Passed || pgAfter.WaivedByLetter == nil || *pgAfter.WaivedByLetter != critLetter || pgAfter.FindingsDigest != expectedReport.Digest {
		t.Fatalf("unexpected waived test_guard state: %+v", pgAfter)
	}

	// Verify a clean commit on R2 passes without any L3 waiver.
	git("switch", "-c", "feat/guard-r2", baseSHA)
	c.read(t)
	r2Run := acceptedAction(t, postFeature(c.handler, Command{
		Action: "start",
		Rev:    c.Rev,
		Task:   task,
		Part:   "R2",
		SHA:    baseSHA,
		Root:   r.Path,
		Branch: "feat/guard-r2",
	})).Run

	otherDir := filepath.Join(r.Path, "other")
	if err := os.MkdirAll(otherDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, "clean_test.go"), []byte("package other\nimport \"testing\"\nfunc TestClean(t *testing.T) { t.Fatal(\"ok\") }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "other/clean_test.go")
	git("commit", "-m", "add clean test")
	cleanSHA := git("rev-parse", "HEAD")

	c.read(t)
	r2Res := acceptedAction(t, postFeature(c.handler, Command{
		Action: "submit",
		Rev:    c.Rev,
		Task:   task,
		Part:   "R2",
		Run:    r2Run,
		Body:   "added clean test",
		SHA:    cleanSHA,
		Branch: "feat/guard-r2",
		Root:   r.Path,
	}))
	var r2Passed bool
	var r2Waived *int64
	if err := a.db.QueryRow(t.Context(), `
		select passed, waived_by_letter from test_guard_outcome
		where request_id = $1`, r2Res.Request).Scan(&r2Passed, &r2Waived); err != nil || !r2Passed || r2Waived != nil {
		t.Fatalf("expected clean passed test_guard_outcome without waiver, got passed=%v waived=%v err=%v", r2Passed, r2Waived, err)
	}
}

type guardView struct {
	Passed         bool                            `json:"passed"`
	CodeSHA        string                          `json:"code_sha"`
	FindingsDigest string                          `json:"findings_digest"`
	Findings       []gitcheck.TestWeakeningFinding `json:"findings"`
	WaivedByLetter *int64                          `json:"waived_by_letter"`
}
