package transaction_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck/factsheet"
)

func TestFactSheetPreflightAndSubmitProjections(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	f.git("switch", "main")
	if err := os.WriteFile(filepath.Join(repo.Path, "go.mod"), []byte("module demo\n\ngo 1.25\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "go.mod")
	f.git("commit", "-m", "chore: add go.mod")
	f.git("switch", "feat/one")
	f.git("reset", "--hard", "main")
	baseSHA := f.git("rev-parse", "HEAD")

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Fact sheet wiring"}, 200)
	f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{
		{Text: "Add calc export", Paths: []string{"pkg/calc/calc.go"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	runID := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "start", Task: taskID, Part: "R1",
		Root: repo.Path, Branch: "feat/one", SHA: baseSHA, Holder: "agent",
	})).Run
	f.read(t)

	calcPath := filepath.Join(repo.Path, "pkg", "calc", "calc.go")
	if err := os.MkdirAll(filepath.Dir(calcPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(calcPath, []byte("package calc\n\nfunc ComputeTotal(x int) int { return x + 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "pkg/calc/calc.go")
	f.git("commit", "-m", "feat: add ComputeTotal")
	headSHA := f.git("rev-parse", "HEAD")
	headTree := f.git("rev-parse", "--verify", headSHA+"^{tree}")

	f.postCheckOutcome(t, transaction.CheckOutcomeRequest{
		Rev: f.Rev, Run: runID, Plan: 1, Task: taskID, Part: "R1",
		Repo: repo.Key, Root: repo.Path, Branch: "feat/one",
		SHA: headSHA, TreeSHA: headTree, Holder: "agent", Source: "evaluate",
		Checks: []transaction.CheckOutcomeItem{{
			CheckKey:    "eval-1",
			Passed:      true,
			ExitCode:    0,
			DurationMS:  42,
			EvidenceRef: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			Command:     "go test ./pkg/calc",
			Facts:       json.RawMessage(`{"tests_run":3,"tests_passed":3,"tests_failed":0,"tests_skipped":0,"runner_completed":true}`),
		}},
	}, 200)

	submitCmd := Command{
		Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
		Run: runID, Root: repo.Path, Branch: "feat/one",
		SHA: headSHA, Holder: "agent", Body: "Added `ComputeTotal` in pkg/calc/calc.go; 3 tests passed.",
	}

	// 1. Lock-free PreflightSubmit populates factSheet before opening a DB tx.
	q := dbgen.New(f.app.db)
	pf, err := f.app.transactions().PreflightSubmit(t.Context(), q, submitCmd)
	if err != nil {
		t.Fatalf("PreflightSubmit error: %v", err)
	}
	if pf == nil || len(pf.FactSheet()) == 0 {
		t.Fatalf("expected non-empty preflight factSheet, got pf=%v", pf)
	}
	assertFactSheetContent(t, pf.FactSheet(), baseSHA, headSHA)

	// 2. Submit persists desk_commit_fact_sheet and projects it across state.sql,
	// state_summary.sql, MailGetTaskDetailJSON, and MailGetReviewDetailJSON.
	res := acceptedAction(t, postFeature(f.handler, submitCmd))
	reqID := res.Request
	f.read(t)

	var stored json.RawMessage
	if err := f.app.db.QueryRow(t.Context(), `SELECT sheet FROM desk_commit_fact_sheet WHERE request_id = $1`, reqID).Scan(&stored); err != nil {
		t.Fatalf("query desk_commit_fact_sheet: %v", err)
	}
	assertFactSheetContent(t, stored, baseSHA, headSHA)

	assertStateSQLHasFactSheet(t, f, stateQuery, baseSHA, headSHA)

	summaryBytes, err := os.ReadFile(filepath.Join("..", "state_summary.sql"))
	if err != nil {
		t.Fatalf("read state_summary.sql: %v", err)
	}
	var summaryRaw json.RawMessage
	if err := f.app.db.QueryRow(t.Context(), string(summaryBytes), -1, false).Scan(&summaryRaw); err != nil {
		t.Fatalf("query state_summary.sql: %v", err)
	}
	assertStatePayloadHasFactSheet(t, "state_summary.sql", summaryRaw, baseSHA, headSHA)

	taskDetail, err := q.MailGetTaskDetailJSON(t.Context(), dbgen.MailGetTaskDetailJSONParams{TaskID: taskID})
	if err != nil {
		t.Fatalf("MailGetTaskDetailJSON: %v", err)
	}
	assertTaskJSONHasFactSheet(t, "MailGetTaskDetailJSON", taskDetail.Task, baseSHA, headSHA)

	revDetail, err := q.MailGetReviewDetailJSON(t.Context(), reqID)
	if err != nil {
		t.Fatalf("MailGetReviewDetailJSON: %v", err)
	}
	var revObj struct {
		FactSheet json.RawMessage `json:"fact_sheet"`
	}
	if err := json.Unmarshal(revDetail.Review, &revObj); err != nil {
		t.Fatalf("decode review detail: %v", err)
	}
	assertFactSheetContent(t, revObj.FactSheet, baseSHA, headSHA)
}

func TestFactSheetPairFinishFallbackPersistsSheet(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	head := f.git("rev-parse", "HEAD")

	startResp, err := f.app.transactions().PairStart(t.Context(), transaction.PairStartRequest{
		Repo:    repo.Key,
		Title:   "Pair fact sheet",
		Paths:   []string{"pair_note.go"},
		Root:    repo.Path,
		Branch:  "feat/one",
		BaseSHA: head,
		Holder:  "agent",
	})
	if err != nil {
		t.Fatalf("PairStart: %v", err)
	}

	if err := os.WriteFile(filepath.Join(repo.Path, "pair_note.go"), []byte("package demo\n\nfunc PairHelper() int { return 7 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "pair_note.go")
	f.git("commit", "-m", "feat: pair helper")
	tip := f.git("rev-parse", "HEAD")

	finResp, err := f.app.transactions().PairFinish(t.Context(), transaction.PairFinishRequest{
		RunID:        startResp.RunID,
		SHA:          tip,
		Summary:      "Added PairHelper",
		ChecksPassed: true,
	})
	if err != nil {
		t.Fatalf("PairFinish: %v", err)
	}

	var stored json.RawMessage
	if err := f.app.db.QueryRow(t.Context(), `SELECT sheet FROM desk_commit_fact_sheet WHERE request_id = $1`, finResp.RequestID).Scan(&stored); err != nil {
		t.Fatalf("expected pair finish fallback to insert desk_commit_fact_sheet: %v", err)
	}
	var sheet factsheet.FactSheet
	if err := json.Unmarshal(stored, &sheet); err != nil {
		t.Fatalf("unmarshal pair fact_sheet: %v", err)
	}
	if sheet.BaseSHA != head || sheet.HeadSHA != tip || sheet.Summary.FilesChanged != 1 {
		t.Fatalf("unexpected pair fact_sheet: %+v", sheet)
	}
}

func assertFactSheetContent(t *testing.T, raw json.RawMessage, baseSHA, headSHA string) {
	t.Helper()
	if len(raw) == 0 {
		t.Fatal("fact_sheet is empty")
	}
	var sheet factsheet.FactSheet
	if err := json.Unmarshal(raw, &sheet); err != nil {
		t.Fatalf("unmarshal fact_sheet: %v (%s)", err, string(raw))
	}
	if sheet.BaseSHA != baseSHA || sheet.HeadSHA != headSHA {
		t.Fatalf("base/head mismatch: got %s..%s want %s..%s", sheet.BaseSHA, sheet.HeadSHA, baseSHA, headSHA)
	}
	if sheet.Summary.FilesChanged != 1 || sheet.Summary.FilesAdded != 1 {
		t.Fatalf("unexpected file counts: %+v", sheet.Summary)
	}
	if !slices.Contains(sheet.ImpactEval.EvaluatedPackages, "pkg/calc") {
		t.Fatalf("expected pkg/calc in evaluated packages, got %+v", sheet.ImpactEval)
	}
	if len(sheet.ImpactEval.UnevaluatedChangedPackages) != 0 {
		t.Fatalf("expected 0 unevaluated changed packages, got %+v", sheet.ImpactEval.UnevaluatedChangedPackages)
	}
	foundExport := false
	for _, u := range sheet.UnwiredExports {
		if u.Symbol == "ComputeTotal" {
			foundExport = true
			break
		}
	}
	if !foundExport {
		t.Fatalf("expected ComputeTotal in unwired_exports, got %+v", sheet.UnwiredExports)
	}
}

func assertStateSQLHasFactSheet(t *testing.T, f *projectFixture, query, baseSHA, headSHA string) {
	t.Helper()
	var raw json.RawMessage
	if err := f.app.db.QueryRow(t.Context(), query).Scan(&raw); err != nil {
		t.Fatalf("query state.sql: %v", err)
	}
	assertStatePayloadHasFactSheet(t, "state.sql", raw, baseSHA, headSHA)
}

func assertStatePayloadHasFactSheet(t *testing.T, label string, raw json.RawMessage, baseSHA, headSHA string) {
	t.Helper()
	var doc struct {
		Tasks []json.RawMessage `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Tasks) == 0 {
		t.Fatalf("%s: decode tasks failed (len=%d err=%v)", label, len(doc.Tasks), err)
	}
	assertTaskJSONHasFactSheet(t, label, doc.Tasks[0], baseSHA, headSHA)
}

func assertTaskJSONHasFactSheet(t *testing.T, label string, taskRaw json.RawMessage, baseSHA, headSHA string) {
	t.Helper()
	var task struct {
		Parts []struct {
			Key       string          `json:"key"`
			FactSheet json.RawMessage `json:"fact_sheet"`
		} `json:"parts"`
		History []struct {
			Key       string          `json:"key"`
			FactSheet json.RawMessage `json:"fact_sheet"`
		} `json:"history"`
	}
	if err := json.Unmarshal(taskRaw, &task); err != nil {
		t.Fatalf("%s: decode task failed: %v", label, err)
	}
	if len(task.Parts) == 0 {
		t.Fatalf("%s: missing parts", label)
	}
	assertFactSheetContent(t, task.Parts[0].FactSheet, baseSHA, headSHA)
	foundHistory := false
	for _, h := range task.History {
		if h.Key == "R1" {
			assertFactSheetContent(t, h.FactSheet, baseSHA, headSHA)
			foundHistory = true
			break
		}
	}
	if !foundHistory {
		t.Fatalf("%s: missing R1 entry in history", label)
	}
}
