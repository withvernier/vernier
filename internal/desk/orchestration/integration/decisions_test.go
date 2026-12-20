package integration_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

func TestDecideParts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("batch decision contacted Jira")
	}))
	t.Cleanup(server.Close)
	t.Setenv("VRN_OV_HUB_REPO", "")
	c := client{handler: featureProject(t, server.URL).Handler(testHost)}
	c.read(t)
	create := func(title string) string {
		t.Helper()
		task := c.post(t, Command{Action: "create", Title: title, Repo: "none"}, 200)
		c.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "Sheets"}, {Text: "Totals"}}}, 200)
		return task
	}
	task := create("Workbook")
	plan := c.Tasks[0].Request
	approve := func(id int64) PartDecision { return PartDecision{ID: id, Verdict: "approve"} }
	decide := func(parts ...PartDecision) Command {
		return Command{Action: "decide", Task: task, Decisions: parts}
	}
	c.post(t, decide(approve(plan)), 409)
	c.post(t, Command{Action: "approve", ID: plan}, 200)
	submit := func(task, part string) int64 {
		t.Helper()
		cmd := Command{Action: "submit", Task: task, Part: part, Body: "Verified", Rev: c.Rev}
		res := acceptedAction(t, postFeature(c.handler, cmd))
		c.read(t)
		return res.Request
	}
	a := approve(submit(task, "R1"))
	old := approve(submit(task, "R2"))
	b := approve(submit(task, "R2"))
	other := create("Another workbook")
	c.post(t, Command{Action: "approve", ID: c.Tasks[1].Request}, 200)
	foreign := approve(submit(other, "R1"))
	pub := decide(a, b)
	pub.Publish = true
	staleRev := decide(a, b)
	staleRev.Rev = c.Rev - 1
	for _, test := range []struct {
		name string
		cmd  Command
		want int
	}{
		{"empty", decide(), 400}, {"publish", pub, 400}, {"stale revision", staleRev, 409},
		{"duplicate", decide(a, a), 409}, {"mixed tasks", decide(a, foreign), 409}, {"obsolete", decide(a, old), 409},
		{"unknown verdict", decide(a, PartDecision{ID: b.ID, Verdict: "other"}), 400},
		{"rollback missing reason", decide(a, PartDecision{ID: b.ID, Verdict: "return", Reason: "  "}), 400},
	} {
		t.Run(test.name, func(t *testing.T) { c.post(t, test.cmd, test.want) })
	}

	mixed := decide(a, PartDecision{ID: b.ID, Verdict: "return", Reason: "  Fix rounding  "})
	if got := c.post(t, mixed, 200); got != task {
		t.Fatalf("unexpected task %q", got)
	}
	p := c.Tasks[0].Parts
	if p[0].State != "accepted" || p[1].State != "returned" || p[1].Reason != "Fix rounding" {
		t.Fatalf("mixed decision: %+v", p)
	}
	c.post(t, mixed, 409)

	first := approve(submit(task, "R1"))
	c.post(t, Command{Action: "submit", Task: task, Part: "R2", Body: "Fixed", Issue: "TEST-1", JiraBody: "Draft"}, 200)
	jira := approve(c.Tasks[0].Parts[1].Request)
	c.post(t, decide(first, jira), 409)
	if pub := readFeatures(t, c.handler).Tasks[0].History[0].Publication; pub == nil || pub.Status != "draft" {
		t.Fatalf("unexpected publication %+v", pub)
	}
	second := approve(submit(task, "R2"))
	c.post(t, decide(first, second), 200)
	if got := c.Tasks[0].State; got != "evidence_complete" {
		t.Fatalf("all accepted: %s", got)
	}
}

func runDeskTestGit(t *testing.T, repoPath string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repoPath, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, raw)
	}
	return strings.TrimSpace(string(raw))
}

func TestDecidePartsMixedNine(t *testing.T) {
	jiraCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		jiraCalls++
		t.Error("batch decision contacted Jira")
	}))
	t.Cleanup(server.Close)
	t.Setenv("VRN_OV_HUB_REPO", "")

	app := featureProject(t, server.URL)
	repo := app.repos[app.project]
	git := func(args ...string) string { return runDeskTestGit(t, repo.Path, args...) }
	git("commit", "--allow-empty", "-m", "test: baseline")
	mainHead := git("rev-parse", "main")

	c := client{handler: app.Handler(testHost)}
	c.read(t)

	task := c.post(t, Command{Action: "create", Repo: repo.Key, Title: "Mixed nine parts"}, 200)
	rows := make([]Criteria, 9)
	for i := range rows {
		rows[i] = Criteria{Text: fmt.Sprintf("Criterion %d", i+1)}
	}
	c.post(t, Command{Action: "plan", Task: task, Rows: rows}, 200)
	c.post(t, Command{Action: "approve", ID: c.Tasks[0].Request}, 200)

	submitPart := func(part, body string) (int64, string) {
		t.Helper()
		branch := fmt.Sprintf("feat/mixed-nine-%s-%d", part, c.Rev)
		git("switch", "-c", branch, mainHead)
		run := acceptedAction(t, postFeature(c.handler, Command{Rev: c.Rev, Action: "start", Task: task, Part: part, Root: repo.Path, Branch: branch, SHA: git("rev-parse", "HEAD")})).Run
		c.read(t)
		git("commit", "--allow-empty", "-m", "work: "+part+" "+body)
		sha := git("rev-parse", "HEAD")
		res := acceptedAction(t, postFeature(c.handler, Command{Action: "submit", Task: task, Part: part, Root: repo.Path, Branch: branch, Run: run, Body: body, SHA: sha, Rev: c.Rev}))
		c.read(t)
		return res.Request, sha
	}
	reqIDs := make([]int64, 9)
	var lastSHA string
	for i := range 9 {
		reqIDs[i], lastSHA = submitPart(fmt.Sprintf("R%d", i+1), fmt.Sprintf("Result %d verified", i+1))
	}
	buildBatch := func(ids []int64) []PartDecision {
		decisions := make([]PartDecision, 0, 8)
		for i := range 6 {
			reason := ""
			if i == 0 {
				reason = "  stray draft comment  "
			}
			decisions = append(decisions, PartDecision{ID: ids[i], Verdict: "approve", Reason: reason})
		}
		return append(decisions, PartDecision{ID: ids[6], Verdict: "return", Reason: "  Уточнить формулу НДС  "}, PartDecision{ID: ids[7], Verdict: "return", Reason: "Добавить проверку пустой даты"})
	}
	assertAllReview := func(label string) {
		t.Helper()
		c.read(t)
		parts := c.Tasks[0].Parts
		if len(parts) != 9 {
			t.Fatalf("%s: expected 9 parts, got %d", label, len(parts))
		}
		for i, p := range parts {
			if p.State != "review" || p.Reason != "" {
				t.Fatalf("%s: part R%d mutated unexpectedly: %+v", label, i+1, p)
			}
		}
	}
	freshBatch := assertBatchRejectionsLeaveAllPartsInReview(t, &c, buildBatch, reqIDs, submitPart, task, assertAllReview, lastSHA, repo)
	assertMixedDecisionsAreAtomicAndResubmittable(t, &c, task, freshBatch, git, mainHead, jiraCalls, submitPart, reqIDs)
}

func assertBatchRejectionsLeaveAllPartsInReview(t *testing.T, c *client, buildBatch func(ids []int64) []PartDecision, reqIDs []int64, submitPart func(part string, body string) (int64, string), task string, assertAllReview func(label string), lastSHA string, repo gitcheck.Repository) []PartDecision {
	t.Helper()
	staleRev := c.Rev
	staleBatch := buildBatch(reqIDs)
	c.post(t, Command{Action: "return", ID: reqIDs[2], Body: "Поправить R3"}, 200)
	newR3, _ := submitPart("R3", "Result 3 updated")
	revAfterReplace := c.Rev

	// 1. Stale revision + obsolete R3 version -> 409 with zero partial writes.
	c.post(t, Command{Action: "decide", Task: task, Decisions: staleBatch, Rev: staleRev}, 409)
	assertAllReview("stale rev")
	if c.Rev != revAfterReplace {
		t.Fatalf("rev changed after stale rev rejection: got %d, want %d", c.Rev, revAfterReplace)
	}
	// 2. Fresh revision + obsolete R3 version -> 409 with zero partial writes.
	c.post(t, Command{Action: "decide", Task: task, Decisions: staleBatch, Rev: c.Rev}, 409)
	assertAllReview("obsolete version")
	if c.Rev != revAfterReplace {
		t.Fatalf("rev changed after obsolete version rejection: got %d, want %d", c.Rev, revAfterReplace)
	}
	reqIDs[2] = newR3
	freshBatch := buildBatch(reqIDs)
	// 3. Missing return reason after earlier approvals -> 400 with zero partial writes.
	missingReason := append([]PartDecision(nil), freshBatch...)
	missingReason[7].Reason = "   \t\n  "
	c.post(t, Command{Action: "decide", Task: task, Decisions: missingReason}, 400)
	assertAllReview("missing return reason")
	// 4. Attempting Jira publication or Git merge fields inside decide -> 400 with zero partial writes.
	for _, bad := range []struct {
		name string
		cmd  Command
	}{
		{"publish", Command{Action: "decide", Task: task, Decisions: freshBatch, Publish: true}},
		{"issue", Command{Action: "decide", Task: task, Decisions: freshBatch, Issue: "TEST-131"}},
		{"jira body", Command{Action: "decide", Task: task, Decisions: freshBatch, JiraBody: "Draft comment"}},
		{"git sha", Command{Action: "decide", Task: task, Decisions: freshBatch, SHA: lastSHA}},
		{"git branch", Command{Action: "decide", Task: task, Decisions: freshBatch, Branch: "main"}},
		{"git repo", Command{Action: "decide", Task: task, Decisions: freshBatch, Repo: repo.Key}},
	} {
		t.Run("reject_"+bad.name, func(t *testing.T) { c.post(t, bad.cmd, 400); assertAllReview(bad.name) })
	}
	return freshBatch
}

func assertMixedDecisionsAreAtomicAndResubmittable(t *testing.T, c *client, task string, freshBatch []PartDecision, git func(args ...string) string, mainHead string, jiraCalls int, submitPart func(part string, body string) (int64, string), reqIDs []int64) {
	t.Helper()
	revBeforeSave := c.Rev
	if got := c.post(t, Command{Action: "decide", Task: task, Decisions: freshBatch}, 200); got != task {
		t.Fatalf("unexpected task %q, want %q", got, task)
	}
	if c.Rev != revBeforeSave+1 {
		t.Fatalf("expected single atomic transaction (+1 rev): got %d, want %d", c.Rev, revBeforeSave+1)
	}

	parts := c.Tasks[0].Parts
	for i := range 6 {
		if parts[i].State != "accepted" {
			t.Fatalf("R%d state = %q, want accepted", i+1, parts[i].State)
		}
		if parts[i].Reason != "" {
			t.Fatalf("R%d accepted reason = %q, want empty", i+1, parts[i].Reason)
		}
	}
	if parts[6].State != "returned" || parts[6].Reason != "Уточнить формулу НДС" {
		t.Fatalf("R7 = %+v, want returned with first comment", parts[6])
	}
	if parts[7].State != "returned" || parts[7].Reason != "Добавить проверку пустой даты" {
		t.Fatalf("R8 = %+v, want returned with second comment", parts[7])
	}
	if parts[8].State != "review" || parts[8].Reason != "" {
		t.Fatalf("R9 = %+v, want still in review", parts[8])
	}
	if c.Tasks[0].State != "results_due" {
		t.Fatalf("task state = %q, want results_due", c.Tasks[0].State)
	}

	// Verify Git main did not move and no git proof was recorded; Jira was never contacted.
	if head := git("rev-parse", "main"); head != mainHead {
		t.Fatalf("main moved during batch decide: got %s, want %s", head, mainHead)
	}
	for _, h := range c.Tasks[0].History {
		if h.Proof != "" {
			t.Fatalf("unexpected git proof recorded by decide: %+v", h)
		}
	}
	if jiraCalls != 0 {
		t.Fatalf("expected 0 Jira calls, got %d", jiraCalls)
	}

	// Resubmit R7 and R8 and approve remaining 3 parts (R7, R8, R9): code task must wait at merge_due, not auto-merge.
	r7v2, _ := submitPart("R7", "VAT formula fixed")
	r8v2, _ := submitPart("R8", "Empty date check added")
	c.post(t, Command{Action: "decide", Task: task, Decisions: []PartDecision{{ID: r7v2, Verdict: "approve"}, {ID: r8v2, Verdict: "approve"}, {ID: reqIDs[8], Verdict: "approve"}}}, 200)
	if c.Tasks[0].State != "merge_due" {
		t.Fatalf("task state after accepting all code parts = %q, want merge_due", c.Tasks[0].State)
	}
	if head := git("rev-parse", "main"); head != mainHead {
		t.Fatalf("main moved after accepting all code parts: got %s, want %s", head, mainHead)
	}
}

type decideBatchTestFixture struct {
	app                                                  *App
	repoPath                                             string
	c                                                    client
	taskA, taskB                                         string
	reqA, reqB, reqHigh, reqUnknown, reqJira, critLetter int64
	reqCritR1, oldReq                                    int64
}

func (f *decideBatchTestFixture) postBatch(t *testing.T, body map[string]any, want int) *httptest.ResponseRecorder {
	t.Helper()
	f.c.ensureSession(t)
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, origin+"/api/decisions/batch", bytes.NewReader(raw))
	req.Host = testHost
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	req.AddCookie(f.c.cookie)
	rec := httptest.NewRecorder()
	f.c.handler.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("POST /api/decisions/batch HTTP %d, want %d: %s", rec.Code, want, rec.Body.String())
	}
	f.c.read(t)
	return rec
}

func newDecideBatchTestFixture(t *testing.T) *decideBatchTestFixture {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("decide_batch contacted Jira")
	}))
	t.Cleanup(server.Close)
	t.Setenv("VRN_OV_HUB_REPO", "")
	app := featureProject(t, server.URL)
	repo := app.repos[app.project]
	git := func(args ...string) string { return runDeskTestGit(t, repo.Path, args...) }
	git("commit", "--allow-empty", "-m", "baseline")
	baseMain := git("rev-parse", "main")
	f := &decideBatchTestFixture{app: app, repoPath: repo.Path, c: client{handler: app.Handler(testHost)}}
	f.c.read(t)

	submitCode := func(title, branch, file string, content []byte, issue string) (string, int64) {
		t.Helper()
		git("switch", "-c", branch, baseMain)
		task := f.c.post(t, Command{Action: "create", Repo: repo.Key, Title: title}, 200)
		f.c.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: title, Paths: []string{file}}}}, 200)
		f.c.post(t, Command{Action: "approve", ID: f.c.Tasks[len(f.c.Tasks)-1].Request}, 200)
		run := acceptedAction(t, postFeature(f.c.handler, Command{Rev: f.c.Rev, Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: branch, SHA: baseMain})).Run
		f.c.read(t)
		full := filepath.Join(repo.Path, file)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, content, 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", file)
		git("commit", "-m", "feat: "+title)
		cmd := Command{Action: "submit", Task: task, Part: "R1", Root: repo.Path, Branch: branch, Run: run, SHA: git("rev-parse", "HEAD"), Body: "verified " + title, Rev: f.c.Rev}
		if issue != "" {
			cmd.Issue, cmd.JiraBody = issue, "Draft Jira update"
		}
		res := acceptedAction(t, postFeature(f.c.handler, cmd))
		f.c.read(t)
		return task, res.Request
	}
	f.taskA, f.reqA = submitCode("Doc A", "feat/db-a", "docs/a.md", []byte("# Doc A\n"), "")
	f.taskB, f.reqB = submitCode("Doc B", "feat/db-b", "docs/b.md", []byte("# Doc B\n"), "")
	_, f.reqHigh = submitCode("High risk", "feat/db-high", "internal/gitcheck/high.go", []byte("package gitcheck\n"), "")
	_, f.reqUnknown = submitCode("Unknown binary", "feat/db-bin", "docs/blob.bin", []byte{0x00, 0x01, 0x02, 0xff}, "")
	_, f.reqJira = submitCode("With Jira", "feat/db-jira", "docs/jira.md", []byte("# Jira\n"), "TEST-99")
	taskCrit := f.c.post(t, Command{Action: "create", Repo: "none", Title: "Critical task"}, 200)
	f.c.post(t, Command{Action: "plan", Task: taskCrit, Rows: []Criteria{{Text: "Part 1"}, {Text: "Part 2"}}}, 200)
	f.c.post(t, Command{Action: "approve", ID: f.c.Tasks[len(f.c.Tasks)-1].Request}, 200)
	f.critLetter = acceptedAction(t, postFeature(f.c.handler, Command{Rev: f.c.Rev, Action: "critical", Task: taskCrit, Part: "R2", Plan: 1, Change: "Change schema", Body: "Breaking change"})).Letter
	f.c.read(t)
	f.reqCritR1 = acceptedAction(t, postFeature(f.c.handler, Command{Rev: f.c.Rev, Action: "submit", Task: taskCrit, Part: "R1", Body: "R1 done"})).Request
	f.c.read(t)
	taskObs, oldReq := submitCode("Obs task", "feat/db-obs", "docs/obs.md", []byte("# Obs v1\n"), "")
	f.oldReq = oldReq
	f.c.post(t, Command{Action: "return", ID: oldReq, Body: "update"}, 200)
	git("switch", "-c", "feat/db-obs-v2", baseMain)
	runObs2 := acceptedAction(t, postFeature(f.c.handler, Command{Rev: f.c.Rev, Action: "start", Task: taskObs, Part: "R1", Root: repo.Path, Branch: "feat/db-obs-v2", SHA: baseMain})).Run
	f.c.read(t)
	if err := os.MkdirAll(filepath.Join(repo.Path, "docs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo.Path, "docs/obs.md"), []byte("# Obs v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "docs/obs.md")
	git("commit", "-m", "obs v2")
	_ = acceptedAction(t, postFeature(f.c.handler, Command{Rev: f.c.Rev, Action: "submit", Task: taskObs, Part: "R1", Root: repo.Path, Branch: "feat/db-obs-v2", Run: runObs2, SHA: git("rev-parse", "HEAD"), Body: "v2"}))
	f.c.read(t)
	return f
}

func TestDecideBatchCrossTaskAtomicAndFailClosed(t *testing.T) {
	f := newDecideBatchTestFixture(t)
	revBefore := f.c.Rev
	assertUnchanged := func(label string) {
		t.Helper()
		if f.c.Rev != revBefore {
			t.Fatalf("%s mutated rev: got %d want %d", label, f.c.Rev, revBefore)
		}
		for _, task := range f.c.Tasks {
			if (task.ID == f.taskA || task.ID == f.taskB) && task.Parts[0].State != "review" {
				t.Fatalf("%s mutated task %s part state to %q", label, task.ID, task.Parts[0].State)
			}
		}
	}

	for _, tc := range []struct {
		name string
		body map[string]any
		want int
	}{
		{"reject_high_risk", map[string]any{"rev": f.c.Rev, "decisions": []PartDecision{{ID: f.reqA, Verdict: "approve"}, {ID: f.reqHigh, Verdict: "approve"}}}, http.StatusBadRequest},
		{"reject_unknown_risk_source", map[string]any{"rev": f.c.Rev, "decisions": []PartDecision{{ID: f.reqA, Verdict: "approve"}, {ID: f.reqUnknown, Verdict: "approve"}}}, http.StatusBadRequest},
		{"reject_critical_letter_id", map[string]any{"rev": f.c.Rev, "decisions": []PartDecision{{ID: f.reqA, Verdict: "approve"}, {ID: f.critLetter, Verdict: "approve"}}}, http.StatusBadRequest},
		{"reject_task_with_open_critical_l3", map[string]any{"rev": f.c.Rev, "decisions": []PartDecision{{ID: f.reqA, Verdict: "approve"}, {ID: f.reqCritR1, Verdict: "approve"}}}, http.StatusBadRequest},
		{"reject_publish_flag", map[string]any{"rev": f.c.Rev, "publish": true, "decisions": []PartDecision{{ID: f.reqA, Verdict: "approve"}}}, http.StatusBadRequest},
		{"reject_item_publish_flag", map[string]any{"rev": f.c.Rev, "decisions": []PartDecision{{ID: f.reqA, Verdict: "approve", Publish: true}}}, http.StatusBadRequest},
		{"reject_jira_publication_draft", map[string]any{"rev": f.c.Rev, "decisions": []PartDecision{{ID: f.reqA, Verdict: "approve"}, {ID: f.reqJira, Verdict: "approve"}}}, http.StatusBadRequest},
		{"reject_obsolete_request_id", map[string]any{"rev": f.c.Rev, "decisions": []PartDecision{{ID: f.reqA, Verdict: "approve"}, {ID: f.oldReq, Verdict: "approve"}}}, http.StatusConflict},
		{"reject_stale_rev", map[string]any{"rev": f.c.Rev - 1, "decisions": []PartDecision{{ID: f.reqA, Verdict: "approve"}, {ID: f.reqB, Verdict: "approve"}}}, http.StatusConflict},
		{"reject_duplicate_id", map[string]any{"rev": f.c.Rev, "decisions": []PartDecision{{ID: f.reqA, Verdict: "approve"}, {ID: f.reqA, Verdict: "approve"}}}, http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.postBatch(t, tc.body, tc.want)
			assertUnchanged(tc.name)
		})
	}

	// Cross-task decide via /api/action (empty task) also rejects high risk fail-closed.
	f.c.post(t, Command{Action: "decide", Decisions: []PartDecision{{ID: f.reqA, Verdict: "approve"}, {ID: f.reqHigh, Verdict: "approve"}}}, http.StatusBadRequest)
	assertUnchanged("action_decide_high_risk")

	// Valid cross-task batch commits atomically (+1 rev) with idempotent replay.
	validBody := map[string]any{"command_id": "decide-batch-1", "rev": f.c.Rev, "decisions": []PartDecision{{ID: f.reqA, Verdict: "approve"}, {ID: f.reqB, Verdict: "return", Reason: "  Add summary  "}}}
	rec := f.postBatch(t, validBody, http.StatusOK)
	var resp transaction.DecideBatchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode decideBatchResponse: %v", err)
	}
	if resp.Decided != 2 || resp.Approved != 1 || resp.Returned != 1 || len(resp.Tasks) != 2 || f.c.Rev != revBefore+1 {
		t.Fatalf("unexpected decideBatchResponse=%+v rev=%d", resp, f.c.Rev)
	}
	for _, task := range f.c.Tasks {
		switch task.ID {
		case f.taskA:
			if task.State != "merge_due" || task.Parts[0].State != "accepted" {
				t.Fatalf("taskA not accepted: %+v", task)
			}
		case f.taskB:
			if task.Parts[0].State != "returned" || task.Parts[0].Reason != "Add summary" {
				t.Fatalf("taskB not returned cleanly: %+v", task.Parts[0])
			}
		}
	}
	revAfter := f.c.Rev
	f.postBatch(t, validBody, http.StatusOK)
	if f.c.Rev != revAfter {
		t.Fatalf("idempotent replay bumped rev: got %d want %d", f.c.Rev, revAfter)
	}
}

func TestDecideBatchHonorsRepoPolicyAndBumpsItemRev(t *testing.T) {
	f := newDecideBatchTestFixture(t)
	policyDir := filepath.Join(f.repoPath, ".vernier")
	if err := os.MkdirAll(policyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	policyPath := filepath.Join(policyDir, "policy.yaml")
	writePolicy := func(content string) {
		t.Helper()
		if err := os.WriteFile(policyPath, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Custom strict high-risk rule for docs/a.md must override cached low result_risk and reject batch.
	writePolicy("version: 1\nprofile: strict\nrules:\n  - name: lock-docs-a\n    paths: [\"docs/a.md\"]\n    risk: high\n    level: L4\n")
	f.postBatch(t, map[string]any{"rev": f.c.Rev, "decisions": []PartDecision{{ID: f.reqA, Verdict: "approve"}}}, http.StatusBadRequest)
	// 2. Corrupt/multi-document policy.yaml must fail closed and reject batch even for docs/b.md.
	writePolicy("version: 1\nprofile: standard\n---\nprofile: strict\n")
	f.postBatch(t, map[string]any{"rev": f.c.Rev, "decisions": []PartDecision{{ID: f.reqB, Verdict: "approve"}}}, http.StatusBadRequest)
	// 3. Removing policy.yaml allows batch; BumpItemRev must run inside tx for all decided tasks.
	if err := os.Remove(policyPath); err != nil {
		t.Fatal(err)
	}
	rec := f.postBatch(t, map[string]any{"rev": f.c.Rev, "decisions": []PartDecision{{ID: f.reqA, Verdict: "approve"}, {ID: f.reqB, Verdict: "return", Reason: "Clarify"}}}, http.StatusOK)
	var resp transaction.DecideBatchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	for _, taskID := range []string{f.taskA, f.taskB} {
		var updatedRev int64
		if err := f.app.db.QueryRow(t.Context(), `select updated_rev from item where task_id=$1`, taskID).Scan(&updatedRev); err != nil {
			t.Fatalf("read updated_rev for %s: %v", taskID, err)
		}
		if updatedRev != resp.Rev {
			t.Fatalf("task %s updated_rev=%d, want %d (BumpItemRev in tx)", taskID, updatedRev, resp.Rev)
		}
	}
}

func readStateMergeCount(t *testing.T, h http.Handler) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, h, testHost)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var snap struct{ Merges []json.RawMessage }
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &snap) != nil {
		t.Fatalf("GET /api/state failed: %d %s", rec.Code, rec.Body.String())
	}
	return len(snap.Merges)
}

func submitAndApproveEmptyPart(t *testing.T, f *mergeFixture, taskID, part, branch, base string) (int64, string) {
	t.Helper()
	repo := f.app.repos[f.app.project]
	f.git("switch", "-c", branch, base)
	run := acceptedAction(t, postFeature(f.handler, Command{Rev: f.Rev, Action: "start", Task: taskID, Part: part, Root: repo.Path, Branch: branch, SHA: base})).Run
	f.read(t)
	f.git("commit", "--allow-empty", "-m", "work: "+part+" "+branch)
	sha := f.git("rev-parse", "HEAD")
	res := acceptedAction(t, postFeature(f.handler, Command{Action: "submit", Task: taskID, Part: part, Root: repo.Path, Branch: branch, Run: run, SHA: sha, Body: part + " ok", Rev: f.Rev}))
	f.read(t)
	f.post(t, Command{Action: "approve", ID: res.Request}, 200)
	return res.Request, sha
}

func TestReturnMergeLifecycleAndGuards(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	mainHead := f.git("rev-parse", "main")
	sha := f.accept(t, "Return from merge")
	task, origReq := f.Tasks[0], f.Tasks[0].Parts[0].Request
	if got := readStateMergeCount(t, f.handler); got != 1 {
		t.Fatalf("expected 1 pending merge, got %d", got)
	}
	// Agent actor cannot execute return_merge (operator-only).
	rawAgent, _ := json.Marshal(Command{Action: "return_merge", Task: task.ID, ID: origReq, Part: "R1", SHA: sha, Body: "Fix", Rev: f.Rev})
	agentReq := httptest.NewRequest(http.MethodPost, origin+"/api/action", bytes.NewReader(rawAgent))
	agentReq.Host = testHost
	agentReq.Header.Set("X-VRN-Desk", "1")
	agentReq.Header.Set("X-VRN-Actor", "agent")
	agentReq.Header.Set("Origin", origin)
	agentReq.Header.Set("Content-Type", "application/json")
	agentRec := httptest.NewRecorder()
	f.handler.ServeHTTP(agentRec, agentReq)
	if agentRec.Code != http.StatusForbidden {
		t.Fatalf("agent return_merge HTTP %d, want 403", agentRec.Code)
	}
	// Validation & state-guard rejections leave state unchanged.
	f.post(t, Command{Action: "return_merge", Task: task.ID, ID: origReq, Part: "R1", SHA: sha, Body: "   "}, 400)
	f.post(t, Command{Action: "return_merge", Task: task.ID, ID: origReq, Part: "R1", SHA: sha, Body: "Fix", Publish: true}, 400)
	f.post(t, Command{Action: "return_merge", Task: task.ID, ID: origReq, Part: "R1", SHA: sha, Body: "Fix", DiffComments: []DiffCommentInput{{FilePath: "a.go", LineNumber: 0, Body: "bad"}}}, 400)
	f.post(t, Command{Action: "return_merge", Task: task.ID, ID: origReq, Part: "R1", SHA: strings.Repeat("a", 40), Body: "Fix"}, 409)
	f.post(t, Command{Action: "return_merge", Task: task.ID, ID: origReq, Part: "R1", SHA: sha, Body: "Fix", Rev: f.Rev - 1}, 409)
	// Happy path: merge_due -> results_due with returned + reason + diff_comments, removed from merges, original approve preserved.
	if got := f.post(t, Command{Action: "return_merge", Task: task.ID, ID: origReq, Part: "R1", SHA: sha, Body: "Merge conflict in main", DiffComments: []DiffCommentInput{{FilePath: "internal/desk/work_apply.go", LineNumber: 15, Body: "Rebase onto main"}}}, 200); got != task.ID {
		t.Fatalf("return_merge task = %q, want %q", got, task.ID)
	}
	if f.Tasks[0].State != "results_due" || f.Tasks[0].Parts[0].State != "returned" || f.Tasks[0].Parts[0].Reason != "Merge conflict in main" || f.Tasks[0].Parts[0].Request == origReq || readStateMergeCount(t, f.handler) != 0 {
		t.Fatalf("unexpected task after return_merge: %+v", f.Tasks[0])
	}
	var updatedRev int64
	if err := f.app.db.QueryRow(t.Context(), `select updated_rev from item where task_id=$1`, task.ID).Scan(&updatedRev); err != nil || updatedRev != f.Rev {
		t.Fatalf("updated_rev=%d err=%v, want %d", updatedRev, err, f.Rev)
	}
	partDC := readStateDiffComments(t, f.app, f.handler).Tasks[0].Parts[0].DiffComments
	if len(partDC) != 1 || partDC[0].FilePath != "internal/desk/work_apply.go" || partDC[0].LineNumber != 15 || partDC[0].CommitSHA != sha || partDC[0].Body != "Rebase onto main" {
		t.Fatalf("unexpected diff_comments after return_merge: %+v", partDC)
	}
	foundOrigApprove, foundNewReturn := false, false
	for _, h := range f.Tasks[0].History {
		foundOrigApprove = foundOrigApprove || (h.ID == origReq && h.Decision == "approve")
		foundNewReturn = foundNewReturn || (h.ID == f.Tasks[0].Parts[0].Request && h.Decision == "return" && h.Reason == "Merge conflict in main")
	}
	if !foundOrigApprove || !foundNewReturn {
		t.Fatalf("history must preserve original approve and append return: %+v", f.Tasks[0].History)
	}
	// Repeat return_merge is rejected; resubmitting on a fresh branch from main and merging works, then already-merged task is rejected.
	f.post(t, Command{Action: "return_merge", Task: task.ID, ID: origReq, Part: "R1", SHA: sha, Body: "Again"}, 409)
	req2, sha2 := submitAndApproveEmptyPart(t, f, task.ID, "R1", "feat/one-v2", mainHead)
	if f.Tasks[0].State != "merge_due" || readStateMergeCount(t, f.handler) != 1 {
		t.Fatalf("expected resubmitted task back in merge_due: %+v", f.Tasks[0])
	}
	if rec := f.merge(t, map[string]any{"rev": f.Rev, "repo": repo.Key, "source": "feat/one-v2", "target": "main", "sha": sha2, "targetHead": mainHead, "confirm_l4": true}); rec.Code != 200 || f.Tasks[0].State != "evidence_complete" {
		t.Fatalf("merge failed: code=%d state=%s body=%s", rec.Code, f.Tasks[0].State, rec.Body.String())
	}
	f.post(t, Command{Action: "return_merge", Task: task.ID, ID: req2, Part: "R1", SHA: sha2, Body: "Too late"}, 409)
	// Multi-part task in merge_due: already-merged R1 rejected (409), unmerged R2 returned with diff_comments-only auto-reason.
	base := f.git("rev-parse", "main")
	task2 := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Multi-part merge return"}, 200)
	f.post(t, Command{Action: "plan", Task: task2, Rows: []Criteria{{Text: "Part 1"}, {Text: "Part 2"}}}, 200)
	cur := func() card { return f.Tasks[len(f.Tasks)-1] }
	f.post(t, Command{Action: "approve", ID: cur().Request}, 200)
	r1Req, r1SHA := submitAndApproveEmptyPart(t, f, task2, "R1", "feat/mp-r1", base)
	r2Req, r2SHA := submitAndApproveEmptyPart(t, f, task2, "R2", "feat/mp-r2", base)
	if rec := f.merge(t, map[string]any{"rev": f.Rev, "repo": repo.Key, "source": "feat/mp-r1", "target": "main", "sha": r1SHA, "targetHead": base, "confirm_l4": true}); rec.Code != 200 || cur().State != "merge_due" {
		t.Fatalf("merge R1 failed: code=%d state=%s body=%s", rec.Code, cur().State, rec.Body.String())
	}
	f.post(t, Command{Action: "return_merge", Task: task2, ID: r1Req, Part: "R1", SHA: r1SHA, Body: "Already merged"}, 409)
	f.post(t, Command{Action: "return_merge", Task: task2, ID: r2Req, Part: "R2", SHA: r2SHA, DiffComments: []DiffCommentInput{{FilePath: "internal/desk/http.go", LineNumber: 105, Body: "Fix lock resolution"}}}, 200)
	if cur().State != "results_due" || cur().Parts[0].State != "accepted" || cur().Parts[1].State != "returned" || !strings.Contains(cur().Parts[1].Reason, "internal/desk/http.go:105") || readStateMergeCount(t, f.handler) != 0 {
		t.Fatalf("unexpected multi-part state after return_merge R2: %+v", cur())
	}
}
