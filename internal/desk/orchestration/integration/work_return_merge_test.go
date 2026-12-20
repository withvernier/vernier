package integration_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/transaction"
	"vernier/internal/eval"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func TestWorkReturnMergeRollsBackWhenDiffCommentFails(t *testing.T) {
	f := newMergeFixture(t)
	ctx := t.Context()
	sha := f.accept(t, "Return from merge rolls back")
	taskID, req := f.Tasks[0].ID, f.Tasks[0].Parts[0].Request
	rev := f.Rev
	main := f.git("rev-parse", "main")
	before := len(f.Tasks[0].History)
	removeFailure := rejectWorkApplyInsert(t, f.app, "review_diff_comment")
	cmd := Command{
		Action: "return_merge", Task: taskID, ID: req, Part: "R1", SHA: sha, Rev: rev,
		Body: "Update the result", DiffComments: []DiffCommentInput{{FilePath: "internal/desk/work_apply.go", LineNumber: 15, Body: "Adjust this line"}},
	}
	_, err := f.app.change(ctx, cmd)
	requireWorkApplyInsertFailure(t, err)

	f.read(t)
	current := f.Tasks[0]
	if f.Rev != rev || current.State != "merge_due" || current.Parts[0].Request != req || len(current.History) != before {
		t.Fatalf("partial return after comment failure: rev=%d task=%+v", f.Rev, current)
	}
	if got := readStateMergeCount(t, f.handler); got != 1 || f.git("rev-parse", "main") != main {
		t.Fatalf("failed return changed the merge queue or target: merge queue length=%d", got)
	}
	removeFailure()
	res, err := f.app.change(ctx, cmd)
	if err != nil || res.Request == 0 || res.Request == req {
		t.Fatalf("return at the same revision failed: result=%+v err=%v", res, err)
	}
	f.read(t)
	if f.Rev != rev+1 || f.Tasks[0].Parts[0].State != "returned" || readStateMergeCount(t, f.handler) != 0 {
		t.Fatalf("unexpected state after successful return: rev=%d task=%+v", f.Rev, f.Tasks[0])
	}
}

func acceptWithRequiredScenario(t *testing.T, f *mergeFixture, scenario string) (taskID string, reqID int64, sha, treeSHA string) {
	t.Helper()
	repo := f.app.repos[f.app.project]
	taskID = f.post(t, Command{Action: "create", Repo: repo.Key, Title: "scenario " + scenario}, 200)
	f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{{
		Text:           "implement " + scenario,
		Paths:          []string{"work.txt"},
		RequiredChecks: []string{scenario},
	}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	start := Command{Action: "start", Rev: f.Rev, Task: taskID, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: f.git("rev-parse", "HEAD")}
	run := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)
	if err := os.WriteFile(filepath.Join(repo.Path, "work.txt"), []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "work.txt")
	f.git("commit", "-m", "feat: add work.txt")
	sha = f.git("rev-parse", "HEAD")
	treeSHA = f.git("rev-parse", "--verify", sha+"^{tree}")
	const check = "test -f work.txt"
	report, err := eval.Evaluate(t.Context(), eval.Request{RepoDir: repo.Path, Ref: sha, Commands: []string{check}})
	if err != nil || !report.Passed || report.TreeSHA != treeSHA {
		t.Fatalf("evaluate work tree: %+v, %v", report, err)
	}
	f.postCheckOutcome(t, transaction.CheckOutcomeRequest{
		Rev: f.Rev, Run: run, Plan: 1, Task: taskID, Part: "R1",
		Repo: repo.Key, Root: repo.Path, Branch: start.Branch, SHA: sha, TreeSHA: treeSHA,
		Source: "evaluate",
		Checks: []transaction.CheckOutcomeItem{{CheckKey: "eval-1", Passed: true, ExitCode: 0, DurationMS: 10, EvidenceRef: "sha256:" + report.EvidenceSHA256}},
	}, 200)
	ev := []openspec.ScenarioEvidence{{
		Scenario: scenario,
		Status:   "passed",
		Test:     check,
		SHA:      sha,
		TreeSHA:  treeSHA,
		Report:   eval.FormatEvalScenarioReport(report),
	}}
	f.post(t, Command{Action: "submit", Task: taskID, Part: "R1", Root: repo.Path, Branch: start.Branch, Run: run, SHA: sha, Body: "tested", Evidence: ev}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Parts[0].Request}, 200)
	reqID = f.Tasks[0].Parts[0].Request
	return taskID, reqID, sha, treeSHA
}

func TestWorkReturnMergeIncludesL4CheckFailedDiagnosticAndArtifact(t *testing.T) {
	f := newMergeFixture(t)
	isolateMergeHome(t)
	const scenario = "unit-check"
	taskID, origReq, sha, treeSHA := acceptWithRequiredScenario(t, f, scenario)

	failCmd := `printf '=== RUN TestReturnDiag\n--- FAIL: TestReturnDiag (0.01s)\n    return_test.go:42: expected ok\nFAIL\n'; exit 2`
	rawPolicy, err := json.Marshal(map[string]string{scenario: failCmd})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VRN_MERGE_CHECKS", string(rawPolicy))

	mergeRec := f.merge(t, f.confirmation(sha))
	if mergeRec.Code != http.StatusBadRequest {
		t.Fatalf("expected HTTP 400 on failing L4 check, got %d: %s", mergeRec.Code, mergeRec.Body.String())
	}

	res, err := f.app.change(t.Context(), Command{
		Action: "return_merge", Task: taskID, ID: origReq, Part: "R1", SHA: sha, Rev: f.Rev,
		Body: "Исправьте падение L4",
	})
	if err != nil || res.Request == 0 || res.Request == origReq {
		t.Fatalf("return_merge failed: res=%+v err=%v", res, err)
	}
	f.read(t)
	reason := f.Tasks[0].Parts[0].Reason

	arts, err := dbgen.New(f.app.db).ReviewArtifactListByRequest(t.Context(), res.Request)
	if err != nil || len(arts) != 1 {
		t.Fatalf("expected 1 linked L4 artifact on returned request %d, got len=%d err=%v", res.Request, len(arts), err)
	}
	linkedID := arts[0].ID
	for _, want := range []string{
		"Исправьте падение L4",
		l4CodeCheckFailed,
		"scenario=" + scenario,
		"exit_code=2",
		"tree_sha=" + treeSHA,
		"--- FAIL: TestReturnDiag (0.01s)",
		fmt.Sprintf("artifact_id=%d", linkedID),
		fmt.Sprintf("/api/review-artifacts/%d/content", linkedID),
	} {
		if !strings.Contains(reason, want) {
			t.Fatalf("expected %q in return_merge reason:\n%s", want, reason)
		}
	}

	contentRow, err := dbgen.New(f.app.db).ReviewArtifactGetContent(t.Context(), linkedID)
	if err != nil {
		t.Fatalf("read linked artifact content: %v", err)
	}
	if !strings.Contains(string(contentRow.Data), "return_test.go:42: expected ok") {
		t.Fatalf("missing command log output in linked artifact:\n%s", string(contentRow.Data))
	}
}

func TestWorkReturnMergeIncludesL4DirtyEvalDiagnostic(t *testing.T) {
	f := newMergeFixture(t)
	isolateMergeHome(t)
	sha := f.accept(t, "Return merge dirty eval")
	taskID, origReq := f.Tasks[0].ID, f.Tasks[0].Parts[0].Request
	treeSHA := f.git("rev-parse", "--verify", sha+"^{tree}")

	rawPolicy, err := json.Marshal(map[string]string{"*": `echo "side effect" > generated_dirty.tmp`})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VRN_MERGE_CHECKS", string(rawPolicy))

	mergeRec := f.merge(t, f.confirmation(sha))
	if mergeRec.Code != http.StatusBadRequest {
		t.Fatalf("expected HTTP 400 on dirty_after_eval, got %d: %s", mergeRec.Code, mergeRec.Body.String())
	}

	res, err := f.app.change(t.Context(), Command{
		Action: "return_merge", Task: taskID, ID: origReq, Part: "R1", SHA: sha, Rev: f.Rev,
		Body: "Проверка меняет рабочее дерево",
	})
	if err != nil || res.Request == 0 {
		t.Fatalf("return_merge failed: res=%+v err=%v", res, err)
	}
	f.read(t)
	reason := f.Tasks[0].Parts[0].Reason
	for _, want := range []string{
		"Проверка меняет рабочее дерево",
		l4CodeDirtyEval,
		"tree_sha=" + treeSHA,
		"dirty_files=generated_dirty.tmp",
		"artifact_id=",
	} {
		if !strings.Contains(reason, want) {
			t.Fatalf("expected %q in dirty return_merge reason:\n%s", want, reason)
		}
	}
}

func TestWorkReturnMergeMissingCmdDiagnostic(t *testing.T) {
	f := newMergeFixture(t)
	isolateMergeHome(t)
	const scenario = "missing-scenario"
	taskID, origReq, sha, _ := acceptWithRequiredScenario(t, f, scenario)
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)

	mergeRec := f.merge(t, f.confirmation(sha))
	if mergeRec.Code != http.StatusBadRequest {
		t.Fatalf("expected HTTP 400 on l4_missing_cmd, got %d: %s", mergeRec.Code, mergeRec.Body.String())
	}
	var errResp struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(mergeRec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("decode merge error: %v (%s)", err, mergeRec.Body.String())
	}
	for _, want := range []string{l4CodeMissingCmd, "scenario=" + scenario} {
		if !strings.Contains(errResp.Detail, want) {
			t.Fatalf("expected %q in l4_missing_cmd error detail: %s", want, errResp.Detail)
		}
	}

	res, err := f.app.change(t.Context(), Command{
		Action: "return_merge", Task: taskID, ID: origReq, Part: "R1", SHA: sha, Rev: f.Rev,
		Body: errResp.Detail,
	})
	if err != nil || res.Request == 0 {
		t.Fatalf("return_merge failed: res=%+v err=%v", res, err)
	}
	f.read(t)
	reason := f.Tasks[0].Parts[0].Reason
	if !strings.Contains(reason, l4CodeMissingCmd) || !strings.Contains(reason, "scenario="+scenario) {
		t.Fatalf("expected l4_missing_cmd diagnostic preserved in return reason: %s", reason)
	}
}

func TestSharedCommitNeedsAllCurrentDecisions(t *testing.T) {
	ctx := t.Context()
	r, err := gitcheck.Demo(ctx, filepath.Join(t.TempDir(), "sample"))
	if err != nil {
		t.Fatal(err)
	}
	sha, err := r.Head(ctx, "export-csv")
	if err != nil {
		t.Fatal(err)
	}
	a := App{project: r.Key, repos: map[string]gitcheck.Repository{r.Key: r}}
	task := func(number int, state, partState string) map[string]any {
		return map[string]any{"number": number, "state": state, "repo": r.Key, "branch": "main",
			"parts":   []any{map[string]any{"request": number, "key": "R1", "state": partState, "commits": map[string]string{r.Key: sha}, "due": []string{r.Key}}},
			"history": []any{map[string]any{"id": number, "checkout": map[string]string{"branch": "export-csv"}}}}
	}
	for _, test := range []struct{ state, part, want string }{
		{"merge_due", "accepted", ""},
		{"results_due", "returned", "вернули"},
		{"plan_review", "accepted", "проверка"},
		{"results_due", "review", "проверка"},
		{"checks_due", "accepted", "проверка"},
	} {
		t.Run(test.state+"_"+test.part, func(t *testing.T) {
			data, e := json.Marshal(map[string]any{"tasks": []any{task(102, "merge_due", "accepted"), task(103, test.state, test.part)}})
			if e != nil {
				t.Fatal(e)
			}
			groups := a.mergeService().Integrations(ctx, data)
			if len(groups) != 1 || groups[0].SHA != sha {
				t.Fatal(groups)
			}
			g := groups[0]
			if test.want == "" {
				if len(g.Warnings) != 0 || len(g.Tasks) != 2 || g.Source != "export-csv" {
					t.Fatal(g)
				}
			} else if len(g.Tasks) != 1 || len(g.Warnings) != 1 || !strings.Contains(g.Warnings[0], test.want) || !strings.Contains(g.Warnings[0], "VRN-103") {
				t.Fatal(g)
			}
		})
	}
}
