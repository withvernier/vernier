package integration_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/merge"
	"vernier/internal/desk/transaction"
	"vernier/internal/eval"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func TestVerifiedProjectMerge(t *testing.T) {
	f := newMergeFixture(t)
	dir := isolateMergeHome(t)
	repo := f.app.repos[f.app.project]
	git := f.git
	names := []string{"Обновление каталога", "Проверка отображения", "contract"}
	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "feature"}, 200)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: "enable", Paths: []string{"feature.cfg"}, RequiredChecks: names}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	start := Command{Action: "start", Rev: f.Rev, Task: id, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: git("rev-parse", "HEAD")}
	run := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)
	write := func(path string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo.Path, path), []byte("ok\n"), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", path)
		git("commit", "-m", "test: "+path)
		return git("rev-parse", "HEAD")
	}
	sha := write("feature.cfg")
	treeSHA := git("rev-parse", "--verify", sha+"^{tree}")
	const check = "test -f feature.cfg"
	report, err := eval.Evaluate(t.Context(), eval.Request{
		RepoDir: repo.Path, Ref: sha, Commands: []string{check},
	})
	if err != nil || !report.Passed || report.TreeSHA != treeSHA {
		t.Fatalf("evaluate feature tree %s: %+v, %v", treeSHA, report, err)
	}
	f.recordPassedCheckOutcome(t, run, id, repo, start.Branch, sha, treeSHA, "sha256:"+report.EvidenceSHA256)
	var evidence []openspec.ScenarioEvidence
	for _, name := range names {
		evidence = append(evidence, openspec.ScenarioEvidence{Scenario: name, Status: "passed", Test: check, SHA: sha, TreeSHA: treeSHA, Report: eval.FormatEvalScenarioReport(report)})
	}
	f.post(t, Command{Action: "submit", Task: id, Part: "R1", Root: repo.Path, Branch: start.Branch, Run: run, SHA: sha, Body: "tested", Evidence: evidence}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Parts[0].Request}, 200)
	git("switch", "main")
	head := write("other.cfg")
	git("switch", "feat/one")
	f.read(t)
	log := filepath.Join(t.TempDir(), "runs")
	t.Setenv("VRN_TEST_MERGE_LOG", log)
	policy := func(exact string) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{
			"*":        map[string]any{"command": `test -f feature.cfg && test -f other.cfg && echo project >> "$VRN_TEST_MERGE_LOG"`, "accept_verified_scenarios": true},
			"contract": exact,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, repo.Key+".json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	policy("false")
	input := f.confirmation(sha)
	input["confirm_l4"] = false
	f.reject(t, input)
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal("command before confirmation")
	}
	input["confirm_l4"] = true
	rec := f.merge(t, input)
	if rec.Code == 200 || !strings.Contains(rec.Body.String(), "не прошла") || git("rev-parse", "main") != head {
		t.Fatal(rec.Code, rec.Body)
	}
	policy(`echo contract >> "$VRN_TEST_MERGE_LOG"`)
	rec = f.merge(t, f.confirmation(sha))
	if rec.Code != 200 || git("rev-parse", "main^1") != head || git("rev-parse", "main^2") != sha || f.Tasks[0].State != "evidence_complete" {
		t.Fatal(rec.Code, rec.Body)
	}
	if runs, err := os.ReadFile(log); err != nil || string(runs) != "project\nproject\ncontract\n" {
		t.Fatalf("runs: %q, %v", runs, err)
	}
}

func TestVerifiedMergePolicy(t *testing.T) {
	repo := gitcheck.Repository{Key: "repo"}
	plan := gitcheck.Integration{Commits: []string{"abc"}}
	const data = `{"tasks":[{
  "parts":[{"key":"R1","state":"accepted","request":42,"commits":{"repo":"abc"},"required_checks":["new","contract"]}],
  "history":[{"id":42,"key":"R1","decision":"approve","commits":{"repo":"abc"},
    "evidence":[{"required":true,"scenario":"new","test":"never-run-this","status":"passed","sha":"abc"}]}]
 }]}`
	const policy = `{"*":{"command":"project","accept_verified_scenarios":true},"contract":"extra"}`
	suite := func(config, snapshot string) (merge.Suite, error) {
		t.Helper()
		t.Setenv("VRN_MERGE_CHECKS", config)
		return integrationSuite(t.Context(), repo, plan, []byte(snapshot))
	}
	first, err := suite(policy, data)
	if err != nil || len(first.Commands) != 3 || !slices.Equal(first.Commands[1:], []string{"project", "extra"}) {
		t.Fatal(first, err)
	}
	for _, bad := range []string{
		`{"*":"project","contract":"extra"}`, `{"contract":"extra"}`,
		strings.Replace(policy, "true", "false", 1), strings.Replace(policy, "project", " ", 1),
		strings.Replace(policy, "true", "1", 1), strings.Replace(policy, "accept_verified_scenarios", "unknown", 1),
		strings.Replace(policy, `"extra"`, `{"command":"extra"}`, 1),
	} {
		if _, err := suite(bad, data); err == nil {
			t.Errorf("accepted policy %s", bad)
		}
	}
	for _, pair := range [][2]string{
		{"accepted", "returned"}, {"approve", "return"}, {`"id":42`, `"id":41`}, {`"sha":"abc"`, `"sha":"old"`},
		{"passed", "failed"}, {"passed", "skipped"}, {"never-run-this", " "}, {"true", "false"},
		{`"request":42`, `"request":42,"checks_due":["new"]`},
		{`"parts":[`, `"parts":[{"key":"R2","state":"accepted","request":43,"commits":{"repo":"abc"},"required_checks":["new"]},`},
	} {
		if _, err := suite(policy, strings.Replace(data, pair[0], pair[1], 1)); err == nil {
			t.Errorf("accepted %v", pair)
		}
	}
	changed, err := suite(policy, strings.ReplaceAll(data, "42", "43"))
	if err != nil || changed.ID == first.ID {
		t.Fatal("reused proof for a different request", err)
	}
}

func TestVerifiedMergeInputs(t *testing.T) {
	t.Setenv("VRN_MERGE_CHECKS", `{"*":{"command":"project","accept_verified_scenarios":true}}`)
	const template = `{"tasks":[{"parts":[{
 "state":"accepted","key":"R1","request":42,"commits":{"repo":"abc"},"required_checks":["input_versions"],
 "inputs":[{"request_id":20}],
 "input_check":{"id":17,"part":"R1","status":"passed","passed":true,"is_latest":true,"digest":"v1"}
 }],"history":[{"id":42,"key":"R1","decision":"approve","commits":{"repo":"abc"}}]}]}`
	digest := transaction.InputSetDigest([]transaction.InputSnapshot{{RequestID: 20}})
	data := strings.Replace(template, "v1", digest, 1)
	suite := func(snapshot string) (merge.Suite, error) {
		return integrationSuite(t.Context(), gitcheck.Repository{Key: "repo"}, gitcheck.Integration{Commits: []string{"abc"}}, []byte(snapshot))
	}
	first, err := suite(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.Replace(data, `"request_id":20`, `"request_id":null`, 1),
		strings.Replace(data, `"request_id":20`, `"request_id":21`, 1),
		strings.Replace(data, digest, "stale", 1),
		strings.Replace(data, `"is_latest":true`, `"is_latest":false`, 1),
		strings.Replace(data, `"passed":true`, `"passed":false`, 1),
		strings.Replace(data, `"status":"passed"`, `"status":"pending"`, 1),
		strings.Replace(data, `"request":42`, `"request":42,"checks_due":["input_versions"]`, 1),
	} {
		if _, err := suite(bad); err == nil {
			t.Fatal("unconfirmed inputs accepted")
		}
	}
	next, err := suite(strings.Replace(data, `"id":17`, `"id":18`, 1))
	if err != nil || next.ID == first.ID {
		t.Fatal("reused proof after input change", err)
	}
}
