package desk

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

	"vernier/internal/eval"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func validEvalScenarioReport(sha, tree string) string {
	r := eval.Report{
		Ref: "HEAD", CommitSHA: sha, TreeSHA: tree, Passed: true,
		Checks: []eval.CheckResult{{Command: "go test -race ./...", ExitCode: 0, Passed: true, Output: "ok\tvernier/internal/desk\t0.01s\n"}},
	}
	r.EvidenceSHA256 = eval.ComputeEvidenceSHA256(r)
	return eval.FormatEvalScenarioReport(r)
}

func (f *projectFixture) recordPassedCheckOutcome(t *testing.T, runID int64, task string, repo gitcheck.Repository, branch, sha, tree, ref string) {
	t.Helper()
	f.postCheckOutcome(t, checkOutcomeRequest{
		Rev: f.Rev, Run: runID, Plan: 1, Task: task, Part: "R1",
		Repo: repo.Key, Root: repo.Path, Branch: branch, SHA: sha, TreeSHA: tree, Source: "evaluate",
		Checks: []checkOutcomeItem{{CheckKey: "unit", Passed: true, ExitCode: 0, DurationMS: 10, EvidenceRef: ref}},
	}, 200)
}

type evidenceStateView struct {
	Data struct {
		Tasks []struct {
			ID     string `json:"id"`
			Number int    `json:"number"`
			State  string `json:"state"`
			Parts  []struct {
				Key            string   `json:"key"`
				Text           string   `json:"text"`
				State          string   `json:"state"`
				Request        int64    `json:"request"`
				RequiredChecks []string `json:"required_checks"`
				ChecksDue      []string `json:"checks_due"`
			} `json:"parts"`
			History []struct {
				ID       int64                       `json:"id"`
				Key      string                      `json:"key"`
				Body     string                      `json:"body"`
				Commits  map[string]string           `json:"commits"`
				Evidence []openspec.ScenarioEvidence `json:"evidence"`
			} `json:"history"`
		} `json:"tasks"`
	} `json:"data"`
}

func readEvidenceState(t *testing.T, h http.Handler) evidenceStateView {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, h, testHost)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var view evidenceStateView
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &view) != nil {
		t.Fatalf("state HTTP %d: %s", rec.Code, rec.Body)
	}
	return view
}

func TestScenarioEvidenceImmutableAndHistoryPreserved(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Export verification"}, 200)
	number := f.Tasks[0].Number

	bundle := &openspec.Bundle{
		Change: "export-evidence",
		Files: []openspec.File{
			{
				Path: "docs/adr/ADR-0001-export.md",
				Body: "---\nstatus: accepted\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0001: Export\n",
			},
			{
				Path: "openspec/architecture.yaml",
				Body: `components:
  - id: desk
    name: Desk
    container: app
    code: [internal/desk]
    capabilities: [mail]
traces:
  - component: desk
    file: internal/desk/work.go
    symbol: presentResult
    test: internal/desk/evidence_test.go#TestCSVExport
  - component: desk
    file: internal/desk/evidence.go
    symbol: saveScenarioEvidence
    test: internal/desk/evidence_test.go#TestExcelExport
`,
			},
			{
				Path: "openspec/changes/export-evidence/proposal.md",
				Body: fmt.Sprintf("---\ntask: VRN-%d\nadrs: [ADR-0001]\n---\n# Export verification\n", number),
			},
			{
				Path: "openspec/changes/export-evidence/specs/mail/spec.md",
				Body: `## ADDED Requirements

### Requirement: Экспорт CSV

Система SHALL экспортировать данные в CSV.

#### Scenario: Экспорт CSV

- **WHEN** запускается выгрузка CSV
- **THEN** формируется CSV-файл

### Requirement: Экспорт Excel

Система SHALL экспортировать данные в Excel.

#### Scenario: Экспорт Excel

- **WHEN** запускается выгрузка Excel
- **THEN** формируется XLSX-файл
`,
			},
		},
	}

	specs, err := bundle.Scenarios()
	if err != nil {
		t.Fatalf("bundle.Scenarios(): %v", err)
	}

	// Reject evidence attached to non-submit action.
	planReqID, origPlanBody, writeFile, runA, shaA := prepareEvidencePlanAndRejectInvalidResults(t, f, task, bundle, repo)

	// Submission 1 (SHA A): green build, CSV passed, Excel skipped, optional PDF failed.
	reqA := assertFirstSubmissionPreservesEvidenceAndChecks(t, f, task, runA, repo, shaA, specs)

	// Return submission A, then submit SHA B with both required checks passed and optional check missing.
	assertResubmissionRetainsPriorScenarioEvidence(t, f, reqA, task, repo, shaA, writeFile, planReqID, origPlanBody)
}

func prepareEvidencePlanAndRejectInvalidResults(t *testing.T, f *projectFixture, task string, bundle *openspec.Bundle, repo gitcheck.Repository) (int64, string, func(rel string, body string), int64, string) {
	t.Helper()
	f.post(t, Command{
		Action: "plan",
		Task:   task,
		Rows:   []Criteria{{Text: "Export", Paths: []string{"openspec/", "docs/adr/", "export.txt"}}},
		Evidence: []openspec.ScenarioEvidence{
			{Scenario: "Экспорт CSV", Test: "t#CSV", Status: openspec.EvidencePassed},
		},
	}, 400)

	// Plan with two required checks declared on R1.
	f.post(t, Command{
		Action: "plan",
		Task:   task,
		Rows: []Criteria{{
			Text:           "Экспорт CSV и Excel",
			Paths:          []string{"openspec/", "docs/adr/", "export.txt"},
			RequiredChecks: []string{"Экспорт CSV", "Экспорт Excel"},
		}},
		OpenSpec: bundle,
	}, 200)
	planReqID := f.Tasks[0].Request
	origPlanBody := readEvidenceState(t, f.handler).Data.Tasks[0].History[0].Body
	f.post(t, Command{Action: "approve", ID: planReqID}, 200)

	writeFile := func(rel, body string) {
		t.Helper()
		full := filepath.Join(repo.Path, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	runA := criticalAccept(t, &f.client, Command{
		Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: f.git("rev-parse", "HEAD"),
	}).Run
	for _, file := range bundle.Files {
		writeFile(file.Path, file.Body)
	}
	writeFile("export.txt", "sha-a\n")
	f.git("add", "--", "openspec", "docs/adr", "export.txt")
	f.git("commit", "-m", "feat: export v1")
	shaA := f.git("rev-parse", "HEAD")
	treeA := f.git("rev-parse", "--verify", shaA+"^{tree}")

	// Rejections on submit:
	// 1) passed without executed test even when C4 link is present
	f.post(t, Command{
		Action: "submit", Task: task, Part: "R1", Run: runA, Root: repo.Path, Branch: "feat/one", SHA: shaA,
		Body: "Attempt invalid passed",
		Evidence: []openspec.ScenarioEvidence{
			{Scenario: "Экспорт CSV", C4Test: "internal/desk/evidence_test.go#TestCSVExport", Status: openspec.EvidencePassed, SHA: shaA, TreeSHA: treeA},
		},
	}, 400)
	// 2) mismatched code_sha
	f.post(t, Command{
		Action: "submit", Task: task, Part: "R1", Run: runA, Root: repo.Path, Branch: "feat/one", SHA: shaA,
		Body: "Attempt wrong sha",
		Evidence: []openspec.ScenarioEvidence{
			{Scenario: "Экспорт CSV", Test: "internal/desk/evidence_test.go#TestCSVExport", Status: openspec.EvidencePassed, SHA: "0000000000000000000000000000000000000000", TreeSHA: treeA},
		},
	}, 400)
	// 3) invalid status
	f.post(t, Command{
		Action: "submit", Task: task, Part: "R1", Run: runA, Root: repo.Path, Branch: "feat/one", SHA: shaA,
		Body: "Attempt invalid status",
		Evidence: []openspec.ScenarioEvidence{
			{Scenario: "Экспорт CSV", Test: "internal/desk/evidence_test.go#TestCSVExport", Status: "green"},
		},
	}, 400)
	// 4) passed with empty SHA or empty tree_sha must be rejected (never substituted with submission commit/tree)
	for _, ev := range []openspec.ScenarioEvidence{
		{Scenario: "Экспорт CSV", Test: "internal/desk/evidence_test.go#TestCSVExport", Status: openspec.EvidencePassed, TreeSHA: treeA, Report: validEvalScenarioReport(shaA, treeA)},
		{Scenario: "Экспорт CSV", Test: "internal/desk/evidence_test.go#TestCSVExport", Status: openspec.EvidencePassed, SHA: shaA, Report: validEvalScenarioReport(shaA, treeA)},
	} {
		f.post(t, Command{
			Action: "submit", Task: task, Part: "R1", Run: runA, Root: repo.Path, Branch: "feat/one", SHA: shaA,
			Body: "Attempt empty sha/tree_sha", Evidence: []openspec.ScenarioEvidence{ev},
		}, 400)
	}
	// 5) code part with required_checks without recorded run_check_outcome (pgx.ErrNoRows) must fail closed.
	f.post(t, Command{
		Action: "submit", Task: task, Part: "R1", Run: runA, Root: repo.Path, Branch: "feat/one", SHA: shaA,
		Body: "Attempt submit without check outcome",
		Evidence: []openspec.ScenarioEvidence{
			{Scenario: "Экспорт CSV", C4Test: "internal/desk/evidence_test.go#TestCSVExport", Test: "internal/desk/evidence_test.go#TestCSVExport", Status: openspec.EvidencePassed, SHA: shaA, TreeSHA: treeA, Report: validEvalScenarioReport(shaA, treeA)},
		},
	}, 400)

	// Record matching check outcome for runA on treeA, then verify forged report without eval digest is still rejected.
	f.recordPassedCheckOutcome(t, runA, task, repo, "feat/one", shaA, treeA, "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	// 6) forged ScenarioEvidence without isolated eval report must be rejected.
	f.post(t, Command{
		Action: "submit", Task: task, Part: "R1", Run: runA, Root: repo.Path, Branch: "feat/one", SHA: shaA,
		Body: "Attempt forged evidence report",
		Evidence: []openspec.ScenarioEvidence{
			{Scenario: "Экспорт CSV", C4Test: "internal/desk/evidence_test.go#TestCSVExport", Test: "internal/desk/evidence_test.go#TestCSVExport", Status: openspec.EvidencePassed, SHA: shaA, TreeSHA: treeA, Report: "PASS TestCSVExport (0.02s)"},
		},
	}, 400)
	return planReqID, origPlanBody, writeFile, runA, shaA
}

func assertFirstSubmissionPreservesEvidenceAndChecks(t *testing.T, f *projectFixture, task string, runA int64, repo gitcheck.Repository, shaA string, specs []openspec.ScenarioSpec) int64 {
	t.Helper()
	treeA := f.git("rev-parse", "--verify", shaA+"^{tree}")
	f.post(t, Command{
		Action: "submit", Task: task, Part: "R1", Run: runA, Root: repo.Path, Branch: "feat/one", SHA: shaA,
		Body: "Сборка зелёная: CSV проверен, Excel пропущен",
		Evidence: []openspec.ScenarioEvidence{
			{Scenario: "Экспорт CSV", C4Test: "internal/desk/evidence_test.go#TestCSVExport", Test: "internal/desk/evidence_test.go#TestCSVExport", Status: openspec.EvidencePassed, SHA: shaA, TreeSHA: treeA, Report: validEvalScenarioReport(shaA, treeA)},
			{Scenario: "Экспорт Excel", C4Test: "internal/desk/evidence_test.go#TestExcelExport", Test: "internal/desk/evidence_test.go#TestExcelExport", Status: openspec.EvidenceSkipped, SHA: shaA, Report: "SKIP TestExcelExport: fixture disabled"},
			{Scenario: "Необязательный PDF", Required: true, Test: "internal/desk/evidence_test.go#TestPDFExport", Status: openspec.EvidenceFailed, Report: "FAIL TestPDFExport"},
		},
	}, 200)
	reqA := f.Tasks[0].Parts[0].Request

	// Verify DB-level immutability on review_scenario_evidence.
	for _, sql := range []string{
		"update review_scenario_evidence set status='passed' where request_id=$1",
		"delete from review_scenario_evidence where request_id=$1",
	} {
		if _, err := f.app.db.Exec(t.Context(), sql, reqA); err == nil {
			t.Fatalf("review_scenario_evidence allowed mutation: %s", sql)
		}
	}

	viewA := readEvidenceState(t, f.handler)
	tA := viewA.Data.Tasks[0]
	if !slices.Equal(tA.Parts[0].RequiredChecks, []string{"Экспорт CSV", "Экспорт Excel"}) {
		t.Fatalf("unexpected required_checks: %+v", tA.Parts[0].RequiredChecks)
	}
	if !slices.Equal(tA.Parts[0].ChecksDue, []string{"Экспорт Excel"}) {
		t.Fatalf("expected only required Excel check due, got: %+v", tA.Parts[0].ChecksDue)
	}
	evA := tA.History[0].Evidence
	if len(evA) != 3 {
		t.Fatalf("expected 3 evidence entries on reqA, got %d", len(evA))
	}
	if evA[0].RequirementVersion != specs[0].RequirementVersion || evA[1].RequirementVersion != specs[1].RequirementVersion {
		t.Fatalf("requirement versions not populated from pinned OpenSpec: %+v", evA)
	}
	if evA[0].SHA != shaA || evA[2].SHA != "" {
		t.Fatalf("unexpected SHA preservation on reqA: %+v", evA)
	}
	var csvTree, excelTree string
	_ = f.app.db.QueryRow(t.Context(), "select tree_sha from review_scenario_evidence where request_id=$1 and scenario=$2", reqA, "Экспорт CSV").Scan(&csvTree)
	_ = f.app.db.QueryRow(t.Context(), "select tree_sha from review_scenario_evidence where request_id=$1 and scenario=$2", reqA, "Экспорт Excel").Scan(&excelTree)
	if csvTree != treeA || excelTree != "" {
		t.Fatalf("stored tree_sha mismatch: csv=%q (want %q) excel=%q (want empty)", csvTree, treeA, excelTree)
	}
	if evA[2].Required {
		t.Fatalf("optional scenario must stay required=false: %+v", evA[2])
	}
	if sumA := openspec.SummarizeEvidence(evA); sumA.Label() != "Проверен 1 из 2" || sumA.Ready {
		t.Fatalf("unexpected summary for SHA A: %+v", sumA)
	}
	return reqA
}

func assertResubmissionRetainsPriorScenarioEvidence(t *testing.T, f *projectFixture, reqA int64, task string, repo gitcheck.Repository, shaA string, writeFile func(rel string, body string), planReqID int64, origPlanBody string) {
	t.Helper()
	f.post(t, Command{Action: "return", ID: reqA, Body: "Включите тест Excel"}, 200)

	f.git("switch", "-c", "feat/retry", "main")
	runB := criticalAccept(t, &f.client, Command{
		Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/retry", SHA: f.git("rev-parse", "HEAD"),
	}).Run
	f.git("restore", "--source", shaA, "--staged", "--worktree", "--", "openspec", "docs/adr")
	writeFile("export.txt", "sha-b\n")
	f.git("add", "--", "export.txt")
	f.git("commit", "-m", "feat: export v2")
	shaB := f.git("rev-parse", "HEAD")
	treeB := f.git("rev-parse", "--verify", shaB+"^{tree}")

	f.recordPassedCheckOutcome(t, runB, task, repo, "feat/retry", shaB, treeB, "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")

	f.post(t, Command{
		Action: "submit", Task: task, Part: "R1", Run: runB, Root: repo.Path, Branch: "feat/retry", SHA: shaB,
		Body: "Оба обязательных сценария проверены",
		Evidence: []openspec.ScenarioEvidence{
			{Scenario: "Экспорт CSV", C4Test: "internal/desk/evidence_test.go#TestCSVExport", Test: "internal/desk/evidence_test.go#TestCSVExport", Status: openspec.EvidencePassed, SHA: shaB, TreeSHA: treeB, Report: validEvalScenarioReport(shaB, treeB)},
			{Scenario: "Экспорт Excel", C4Test: "internal/desk/evidence_test.go#TestExcelExport", Test: "internal/desk/evidence_test.go#TestExcelExport", Status: openspec.EvidencePassed, SHA: shaB, TreeSHA: treeB, Report: validEvalScenarioReport(shaB, treeB)},
			{Scenario: "Необязательный PDF", Status: openspec.EvidenceMissing},
		},
	}, 200)
	reqB := f.Tasks[0].Parts[0].Request
	f.post(t, Command{Action: "approve", ID: reqB}, 200)

	viewB := readEvidenceState(t, f.handler)
	tB := viewB.Data.Tasks[0]
	// Optional missing check must NOT block readiness (checks_due is empty, task moves to merge_due).
	if len(tB.Parts[0].ChecksDue) != 0 || tB.State != "merge_due" {
		t.Fatalf("optional check blocked readiness: state=%q checks_due=%+v", tB.State, tB.Parts[0].ChecksDue)
	}
	// History has [reqB, reqA, planReqID]: SHA B evidence on reqB, SHA A evidence preserved on reqA, plan body unchanged.
	if len(tB.History) != 3 {
		t.Fatalf("expected 3 history items, got %d", len(tB.History))
	}
	if tB.History[0].ID != reqB || tB.History[1].ID != reqA || tB.History[2].ID != planReqID {
		t.Fatalf("unexpected history order: %d, %d, %d", tB.History[0].ID, tB.History[1].ID, tB.History[2].ID)
	}
	if tB.History[2].Body != origPlanBody {
		t.Fatal("approved plan text was mutated")
	}
	if sumB := openspec.SummarizeEvidence(tB.History[0].Evidence); sumB.Label() != "Проверен 2 из 2" || !sumB.Ready || sumB.OptionalMissing != 1 {
		t.Fatalf("unexpected SHA B summary: %+v", sumB)
	}
	if sumOld := openspec.SummarizeEvidence(tB.History[1].Evidence); sumOld.Label() != "Проверен 1 из 2" || tB.History[1].Evidence[0].SHA != shaA || tB.History[1].Evidence[1].Status != openspec.EvidenceSkipped {
		t.Fatalf("SHA A history evidence was lost or altered: %+v", tB.History[1].Evidence)
	}
}

func TestRequiredCheckBlocksReadinessUntilPassed(t *testing.T) {
	app := featureProject(t, "")
	c := client{handler: app.Handler(testHost)}
	c.read(t)

	task := c.post(t, Command{Action: "create", Title: "Report checks", Repo: "none"}, 200)
	c.post(t, Command{
		Action: "plan",
		Task:   task,
		Rows: []Criteria{{
			Text:           "Отчёт по сценариям",
			RequiredChecks: []string{"Сценарий A", "Сценарий B"},
		}},
	}, 200)
	c.post(t, Command{Action: "approve", ID: c.Tasks[0].Request}, 200)

	// Submit only Scenario A as passed; Scenario B is omitted -> synthesized as missing.
	c.post(t, Command{
		Action: "submit",
		Task:   task,
		Part:   "R1",
		Body:   "Проверен только сценарий A",
		Evidence: []openspec.ScenarioEvidence{
			{Scenario: "Сценарий A", Test: "report_test.go#TestA", Status: openspec.EvidencePassed, Report: "PASS"},
		},
	}, 200)
	req1 := c.Tasks[0].Parts[0].Request
	c.post(t, Command{Action: "approve", ID: req1}, 200)

	view := readEvidenceState(t, c.handler)
	tk := view.Data.Tasks[0]
	if tk.State != "checks_due" {
		t.Fatalf("expected task state checks_due when required scenario B is missing, got %q", tk.State)
	}
	if !slices.Equal(tk.Parts[0].ChecksDue, []string{"Сценарий B"}) {
		t.Fatalf("expected Scenario B in checks_due, got %+v", tk.Parts[0].ChecksDue)
	}
	if len(tk.History[0].Evidence) != 2 || tk.History[0].Evidence[1].Scenario != "Сценарий B" || tk.History[0].Evidence[1].Status != openspec.EvidenceMissing {
		t.Fatalf("expected synthesized missing evidence for Scenario B: %+v", tk.History[0].Evidence)
	}
}

func TestTreeSHAEvidenceAndCheckOutcomeBinding(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Tree SHA binding"}, 200)
	f.post(t, Command{
		Action: "plan",
		Task:   task,
		Rows: []Criteria{{
			Text:           "Привязать tree_sha к коммиту",
			Paths:          []string{"export.txt"},
			RequiredChecks: []string{"Сценарий дерева"},
		}},
	}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	baseHead := f.git("rev-parse", "HEAD")
	runID := criticalAccept(t, &f.client, Command{
		Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: baseHead, Holder: "agent",
	}).Run

	// Edit export.txt to v1 (uncommitted) and record Stop-gate check outcome with WorktreeTreeSHA (treeV1).
	if err := os.WriteFile(filepath.Join(repo.Path, "export.txt"), []byte("v1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	treeV1, err := gitcheck.WorktreeTreeSHA(t.Context(), repo.Path)
	if err != nil {
		t.Fatalf("WorktreeTreeSHA(v1): %v", err)
	}

	f.postCheckOutcome(t, checkOutcomeRequest{
		Rev: f.Rev, Run: runID, Plan: 1, Task: task, Part: "R1",
		Repo: repo.Key, Root: repo.Path, Branch: "feat/one", SHA: baseHead, TreeSHA: treeV1, Holder: "agent",
		Checks: []checkOutcomeItem{{CheckKey: "unit", Passed: true, ExitCode: 0, DurationMS: 12, EvidenceRef: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}},
	}, 200)

	// Modify file to v2 and commit one commit from baseHead WITHOUT re-running checks -> submit must fail with tree_sha error.
	if err := os.WriteFile(filepath.Join(repo.Path, "export.txt"), []byte("v2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "--", "export.txt")
	f.git("commit", "-m", "feat: v2")
	shaV2 := f.git("rev-parse", "HEAD")
	treeV2 := f.git("rev-parse", "--verify", shaV2+"^{tree}")
	if treeV1 == treeV2 {
		t.Fatal("expected distinct tree SHAs for v1 and v2")
	}

	postRaw := func(cmd Command) *httptest.ResponseRecorder {
		t.Helper()
		cmd.Rev = f.Rev
		raw, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, origin+"/api/action", bytes.NewReader(raw))
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		attachOperatorSession(req, f.handler, testHost)
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Mismatched run_check_outcome.tree_sha blocks submit.
	rec := postRaw(Command{
		Action: "submit", Task: task, Part: "R1", Run: runID, Root: repo.Path, Branch: "feat/one", SHA: shaV2, Holder: "agent",
		Body: "Attempt submit after editing without re-checking",
		Evidence: []openspec.ScenarioEvidence{{
			Scenario: "Сценарий дерева",
			Test:     "internal/desk/evidence_test.go#TestTree",
			Status:   openspec.EvidencePassed,
			SHA:      shaV2,
			TreeSHA:  treeV2,
		}},
	})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "tree_sha") {
		t.Fatalf("expected 400 tree_sha mismatch from run_check_outcome, got HTTP %d: %s", rec.Code, rec.Body)
	}

	// Re-run check outcome on v2 tree.
	assertEvidenceTreeMatchesCheckOutcome(t, f, runID, task, repo, shaV2, treeV2, rec, postRaw, treeV1)
}

func assertEvidenceTreeMatchesCheckOutcome(t *testing.T, f *projectFixture, runID int64, task string, repo gitcheck.Repository, shaV2 string, treeV2 string, rec *httptest.ResponseRecorder, postRaw func(cmd Command) *httptest.ResponseRecorder, treeV1 string) {
	t.Helper()
	f.postCheckOutcome(t, checkOutcomeRequest{
		Rev: f.Rev, Run: runID, Plan: 1, Task: task, Part: "R1",
		Repo: repo.Key, Root: repo.Path, Branch: "feat/one", SHA: shaV2, TreeSHA: treeV2, Holder: "agent",
		Checks: []checkOutcomeItem{{CheckKey: "unit", Passed: true, ExitCode: 0, DurationMS: 15, EvidenceRef: "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}},
	}, 200)

	// 2. Mismatched evidence.tree_sha blocks submit even when run_check_outcome matches.
	rec = postRaw(Command{
		Action: "submit", Task: task, Part: "R1", Run: runID, Root: repo.Path, Branch: "feat/one", SHA: shaV2, Holder: "agent",
		Body: "Attempt submit with wrong evidence tree_sha",
		Evidence: []openspec.ScenarioEvidence{{
			Scenario: "Сценарий дерева",
			Test:     "internal/desk/evidence_test.go#TestTree",
			Status:   openspec.EvidencePassed,
			SHA:      shaV2,
			TreeSHA:  treeV1,
		}},
	})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "tree_sha") {
		t.Fatalf("expected 400 tree_sha mismatch from evidence, got HTTP %d: %s", rec.Code, rec.Body)
	}

	// 3. Matching tree_sha in both run_check_outcome and evidence succeeds and persists tree_sha.
	f.post(t, Command{
		Action: "submit", Task: task, Part: "R1", Run: runID, Root: repo.Path, Branch: "feat/one", SHA: shaV2, Holder: "agent",
		Body: "Verified on v2 tree",
		Evidence: []openspec.ScenarioEvidence{{
			Scenario: "Сценарий дерева",
			Test:     "internal/desk/evidence_test.go#TestTree",
			Status:   openspec.EvidencePassed,
			SHA:      shaV2,
			TreeSHA:  treeV2,
			Report:   validEvalScenarioReport(shaV2, treeV2),
		}},
	}, 200)
	reqID := f.Tasks[0].Parts[0].Request

	var storedTree string
	if err := f.app.db.QueryRow(t.Context(),
		"select tree_sha from review_scenario_evidence where request_id=$1 and scenario=$2",
		reqID, "Сценарий дерева",
	).Scan(&storedTree); err != nil {
		t.Fatalf("query review_scenario_evidence.tree_sha: %v", err)
	}
	if storedTree != treeV2 {
		t.Fatalf("stored review_scenario_evidence.tree_sha=%q want %q", storedTree, treeV2)
	}
	assertStateEvidenceTreeSHA(t, f.app, treeV2)

	// 4. Verify evidenceDigest changes when TreeSHA changes.
	d1 := evidenceDigest([]openspec.ScenarioEvidence{{Scenario: "S", Status: openspec.EvidencePassed, Test: "t#1", SHA: shaV2, TreeSHA: treeV1}})
	d2 := evidenceDigest([]openspec.ScenarioEvidence{{Scenario: "S", Status: openspec.EvidencePassed, Test: "t#1", SHA: shaV2, TreeSHA: treeV2}})
	if d1 == d2 {
		t.Fatal("evidenceDigest did not incorporate TreeSHA")
	}
}

func TestPrepareScenarioEvidenceFailClosed(t *testing.T) {
	sha, tree, otherTree := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	goodReport := validEvalScenarioReport(sha, tree)
	rejects := []struct {
		name, commitTree string
		ev               openspec.ScenarioEvidence
	}{
		{"empty_sha", tree, openspec.ScenarioEvidence{Scenario: "S", Test: "t#1", Status: openspec.EvidencePassed, TreeSHA: tree, Report: goodReport}},
		{"empty_tree", tree, openspec.ScenarioEvidence{Scenario: "S", Test: "t#1", Status: openspec.EvidencePassed, SHA: sha, Report: goodReport}},
		{"empty_commit_tree", "", openspec.ScenarioEvidence{Scenario: "S", Test: "t#1", Status: openspec.EvidencePassed, SHA: sha, TreeSHA: tree, Report: goodReport}},
		{"skipped_wrong_tree", tree, openspec.ScenarioEvidence{Scenario: "S", Test: "t#1", Status: openspec.EvidenceSkipped, TreeSHA: otherTree}},
		{"missing_eval_report", tree, openspec.ScenarioEvidence{Scenario: "S", Test: "t#1", Status: openspec.EvidencePassed, SHA: sha, TreeSHA: tree}},
		{"forged_eval_report", tree, openspec.ScenarioEvidence{Scenario: "S", Test: "t#1", Status: openspec.EvidencePassed, SHA: sha, TreeSHA: tree, Report: "PASS TestFake"}},
		{"report_wrong_tree", tree, openspec.ScenarioEvidence{Scenario: "S", Test: "t#1", Status: openspec.EvidencePassed, SHA: sha, TreeSHA: tree, Report: validEvalScenarioReport(sha, otherTree)}},
	}
	for _, tc := range rejects {
		if _, err := prepareScenarioEvidence(Command{Part: "R1", SHA: sha, Evidence: []openspec.ScenarioEvidence{tc.ev}}, []string{"S"}, nil, true, tc.commitTree); err == nil {
			t.Fatalf("%s: expected error", tc.name)
		}
	}
	if okEv, err := prepareScenarioEvidence(Command{Part: "R1", SHA: sha, Evidence: []openspec.ScenarioEvidence{
		{Scenario: "S", Test: "t#1", Status: openspec.EvidencePassed, SHA: sha, TreeSHA: tree, Report: goodReport},
	}}, []string{"S"}, nil, true, tree); err != nil || len(okEv) != 1 || okEv[0].TreeSHA != tree {
		t.Fatalf("valid isolated eval evidence must pass: got=%+v err=%v", okEv, err)
	}
	got, err := prepareScenarioEvidence(Command{Part: "R1", SHA: sha, Evidence: []openspec.ScenarioEvidence{
		{Scenario: "S1", Test: "t#1", Status: openspec.EvidenceSkipped},
		{Scenario: "S2", Test: "t#2", Status: openspec.EvidenceFailed},
	}}, []string{"S1", "S2"}, nil, true, tree)
	if err != nil || got[0].SHA != "" || got[0].TreeSHA != "" || got[1].SHA != "" || got[1].TreeSHA != "" {
		t.Fatalf("non-passed evidence must not fabricate SHA/tree_sha: got=%+v err=%v", got, err)
	}
}

func assertStateEvidenceTreeSHA(t *testing.T, app *App, wantTree string) {
	t.Helper()
	var stateJSON []byte
	if err := app.db.QueryRow(t.Context(), stateQuery).Scan(&stateJSON); err != nil {
		t.Fatalf("stateQuery failed: %v", err)
	}
	var st struct {
		Tasks []struct{ History []mergeReview }
	}
	if err := json.Unmarshal(stateJSON, &st); err != nil || len(st.Tasks) == 0 || len(st.Tasks[0].History) == 0 || len(st.Tasks[0].History[0].Evidence) == 0 || st.Tasks[0].History[0].Evidence[0].TreeSHA != wantTree {
		t.Fatalf("state.sql history[].evidence missing tree_sha=%q: err=%v tasks=%+v", wantTree, err, st.Tasks)
	}
}
