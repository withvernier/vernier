package transaction_test

import (
	"strings"
	"testing"

	"vernier/internal/desk/transaction"
	"vernier/internal/eval"
	"vernier/internal/openspec"
)

func TestSubmitObservedEvidence(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Run facts"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "Run facts", Paths: []string{"export.txt"}, RequiredChecks: []string{"unit"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	const branch = "feat/one"
	run := criticalAccept(t, &f.client, Command{Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: branch, SHA: f.git("rev-parse", "HEAD"), Holder: "agent"}).Run
	f.git("commit", "--allow-empty", "-m", "test: submit observations")
	sha, tree := f.git("rev-parse", "HEAD"), f.git("rev-parse", "HEAD^{tree}")
	report := eval.Report{CommitSHA: sha, TreeSHA: tree, Passed: true, Checks: []eval.CheckResult{{Command: "go test", Passed: true}}, Facts: &eval.RunFacts{Commands: []string{"go"}, Environment: []string{"PGHOST"}}}
	report.EvidenceSHA256 = eval.ComputeEvidenceSHA256(report)
	record := func(digest string) {
		f.postCheckOutcome(t, transaction.CheckOutcomeRequest{Rev: f.Rev, Run: run, Plan: 1, Task: task, Part: "R1", Repo: repo.Key, Root: repo.Path, Branch: branch, SHA: sha, TreeSHA: tree, Holder: "agent", Source: "evaluate",
			Checks: []transaction.CheckOutcomeItem{{CheckKey: "eval-1", Passed: true, EvidenceRef: "sha256:" + digest}}}, 200)
	}
	submit := func(summary string, status int) {
		f.post(t, Command{Action: "submit", Task: task, Part: "R1", Run: run, Root: repo.Path, Branch: branch, SHA: sha, Holder: "agent", Body: "Check observations",
			Evidence: []openspec.ScenarioEvidence{{Scenario: "unit", Test: "go", Status: openspec.EvidencePassed, SHA: sha, TreeSHA: tree, Report: summary}}}, status)
	}
	summary := eval.FormatEvalScenarioReport(report)
	record(strings.Repeat("a", 64))
	submit(summary, 400)
	record(report.EvidenceSHA256)
	submit(strings.Replace(summary, "PGHOST", "PGPORT", 1), 400)
	submit(summary, 200)
	history := readEvidenceState(t, f.handler).Data.Tasks[0].History
	for _, req := range history {
		if len(req.Evidence) == 1 && req.Evidence[0].Report == summary {
			return
		}
	}
	t.Fatal("missing registered facts in review history")
}
