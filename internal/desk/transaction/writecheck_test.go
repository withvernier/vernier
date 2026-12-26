package transaction_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"vernier/internal/desk/transaction"

	"github.com/google/go-cmp/cmp"
)

func (f *projectFixture) preflight(t *testing.T, in transaction.WriteRequest, want int) bool {
	t.Helper()
	before := f.snapshot
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", origin+"/api/check-write", bytes.NewReader(raw))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	attachOperatorSession(req, f.handler, testHost)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("%s HTTP %d want %d: %s", in.Part, rec.Code, want, rec.Body)
	}
	f.read(t)
	if diff := cmp.Diff(before, f.snapshot); diff != "" {
		t.Fatalf("preflight state (-want +got):\n%s", diff)
	}
	var result struct {
		Allowed  bool
		Rev, Run int64
		Part     string
	}
	if rec.Code != 200 {
		return false
	}
	if json.Unmarshal(rec.Body.Bytes(), &result) != nil || !result.Allowed || result.Rev != in.Rev || result.Run != in.Run || result.Part != in.Part {
		t.Fatalf("invalid permission %s", rec.Body)
	}
	return true
}

func TestWriteCheckTwoWorktrees(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	other := filepath.Join(filepath.Dir(repo.Path), "excel")
	f.git("worktree", "add", "-b", "feat/two", other, "main")
	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Export"}, 200)
	plan := Command{Action: "plan", Task: task, Rows: []Criteria{
		{Text: "CSV", Paths: []string{"reports/csv/", "README.md", "reports/csv/"}},
		{Text: "Excel", Paths: []string{"reports/csv-old/"}},
		{Text: "Another CSV", Paths: []string{"reports/csv/x.csv"}},
	}}
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "escape", Paths: []string{"../outside"}}}}, 400)
	f.post(t, plan, 200)
	if !slices.Equal(f.Tasks[0].Parts[0].Paths, []string{"README.md", "reports/csv/"}) {
		t.Fatal("CP1 scope lost")
	}
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	head := f.git("rev-parse", "HEAD")
	start := Command{Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: head}
	csv := transaction.WriteRequest{Task: task, Part: start.Part, Repo: repo.Key, Plan: 1, Root: repo.Path, Branch: start.Branch, SHA: head, Paths: []string{"reports/csv/x.csv"}}
	csv.Run = criticalAccept(t, &f.client, start).Run
	start.Part, start.Root, start.Branch = "R3", other, "feat/two"
	f.post(t, start, 400)
	start.Part = "R2"
	excel := transaction.WriteRequest{Task: task, Part: start.Part, Repo: repo.Key, Plan: 1, Root: other, Branch: start.Branch, SHA: head, Paths: []string{"reports/csv-old/x.xlsx"}}
	excel.Run = criticalAccept(t, &f.client, start).Run
	excel.Rev, csv.Rev = f.Rev, f.Rev
	f.preflight(t, excel, 200)
	for _, alter := range []func(*transaction.WriteRequest){
		func(q *transaction.WriteRequest) { q.Root = repo.Path }, func(q *transaction.WriteRequest) { q.Branch = csv.Branch },
		func(q *transaction.WriteRequest) { q.Repo = "foreign" }, func(q *transaction.WriteRequest) { q.SHA = "other" },
		func(q *transaction.WriteRequest) { q.Paths = []string{q.Paths[0], "reports/csv/renamed"} },
		func(q *transaction.WriteRequest) { q.Paths = []string{"reports/csv-old/../csv/x.csv"} },
	} {
		bad := excel
		alter(&bad)
		f.preflight(t, bad, 400)
	}
	bad := excel
	bad.Plan++
	f.preflight(t, bad, 409)
	bad = excel
	bad.Run = csv.Run
	f.preflight(t, bad, 409)

	write := func(q transaction.WriteRequest, body string) {
		t.Helper()
		path := filepath.Join(q.Root, q.Paths[0])
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(excel, "before")
	ask := criticalAccept(t, &f.client, Command{Action: "critical", Task: task, Plan: 1, Part: "R2", Change: "Excel format", Body: "Update importer"})
	f.preflight(t, excel, 409)
	attempt := func(q transaction.WriteRequest, want int) {
		t.Helper()
		q.Rev = f.Rev
		if f.preflight(t, q, want) {
			write(q, "after")
		}
	}
	attempt(excel, 400)
	attempt(csv, 200)
	f.post(t, Command{Action: "receive", ID: ask.Letter, Task: task, Title: "Re: Excel", Body: "OK", Sender: "Reviewer"}, 200)
	attempt(excel, 400)
	assertBody := func(q transaction.WriteRequest, want string) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(q.Root, q.Paths[0]))
		if err != nil || string(raw) != want {
			t.Fatalf("%s %q %v", q.Part, raw, err)
		}
	}
	assertBody(excel, "before")
	assertBody(csv, "after")
	digest := criticalSnapshot(t, &f.client, task, "R2", "pending", ask.Letter).Critical.PageSHA256
	f.post(t, Command{Action: "decide_critical", Task: task, Plan: 1, Part: "R2", ID: ask.Letter, Verdict: "approve", ConfirmL3: true, PageSHA256: digest}, 200)
	attempt(excel, 200)
	assertBody(excel, "after")
	f.post(t, Command{Action: "stop", Task: task, Run: excel.Run}, 200)
	attempt(excel, 409)
	plan.Rows[1].Paths = []string{"excel/"}
	f.post(t, plan, 200)
	attempt(csv, 409)
}

func TestWriteScopeSubmissionAndReapproval(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Export"}, 200)
	plan := Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "CSV", Paths: []string{"a.csv"}}, {Text: "Excel", Paths: []string{"b.xlsx"}}, {Text: "Read only"}}}
	f.post(t, plan, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	for i, part := range []string{"R1", "R2", "R3"} {
		cmd := Command{Action: "start", Task: task, Part: part, Root: repo.Path, Branch: "feat/one", SHA: f.git("rev-parse", "HEAD")}
		cmd.Run = criticalAccept(t, &f.client, cmd).Run
		cmd.Action, cmd.Body = "submit", "Tested"
		file := []string{"a.csv", "b.xlsx", "other"}[i]
		if err := os.WriteFile(filepath.Join(repo.Path, file), []byte(part), 0600); err != nil {
			t.Fatal(err)
		}
		f.git("add", "--", file)
		if i == 0 {
			if err := os.WriteFile(filepath.Join(repo.Path, "outside"), []byte("out"), 0600); err != nil {
				t.Fatal(err)
			}
			f.git("add", "--", "outside")
		}
		f.git("commit", "-m", "test: "+part)
		cmd.SHA = f.git("rev-parse", "HEAD")
		if i == 2 {
			f.preflight(t, transaction.WriteRequest{Rev: f.Rev, Task: task, Part: part, Plan: 1, Repo: repo.Key, Root: repo.Path, Branch: cmd.Branch, SHA: cmd.SHA, Run: cmd.Run, Paths: []string{file}}, 400)
			f.post(t, cmd, 400)
			break
		}
		if i == 0 {
			bypass := cmd
			bypass.Run = 0
			f.post(t, bypass, 400)
			f.post(t, cmd, 400)
			f.git("rm", "--cached", "--", "outside")
			f.git("commit", "--amend", "--no-edit")
			f.post(t, cmd, 400)
			cmd.SHA = f.git("rev-parse", "HEAD")
		}
		f.post(t, cmd, 200)
		f.post(t, Command{Action: "approve", ID: f.Tasks[0].Parts[i].Request}, 200)
	}
	accepted := f.Tasks[0].Parts[0].Request
	plan.Rows[1].Paths = []string{"new.xlsx"}
	f.post(t, plan, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	parts := f.Tasks[0].Parts
	if parts[0].State != "accepted" || parts[0].Request != accepted || parts[0].Version != 1 ||
		parts[1].State != "stale" || parts[1].Version != 2 || !slices.Equal(parts[1].PreviousPaths, []string{"b.xlsx"}) || !slices.Equal(parts[1].Paths, []string{"new.xlsx"}) {
		t.Fatalf("scope-only change: %+v", parts)
	}
}

func TestWriteScopeConcurrentStarts(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	other := filepath.Join(filepath.Dir(repo.Path), "second")
	f.git("worktree", "add", "-b", "feat/two", other, "main")
	head := f.git("rev-parse", "HEAD")
	newTask := func(root, branch, path string) Command {
		task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: branch}, 200)
		f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "Export", Paths: []string{path}}}}, 200)
		f.post(t, Command{Action: "approve", ID: f.Tasks[len(f.Tasks)-1].Request}, 200)
		return Command{Action: "start", Root: root, Branch: branch, SHA: head, Part: "R1", Task: task}
	}
	a := newTask(repo.Path, "feat/one", "reports/")
	b := newTask(other, "feat/two", "reports/x.csv")
	a.Rev, b.Rev = f.Rev, f.Rev
	ready := make(chan struct{})
	type startOutcome struct {
		code int
		body string
	}
	result := make(chan startOutcome, 2)
	for _, cmd := range []Command{a, b} {
		go func() {
			<-ready
			rec := postFeature(f.handler, cmd)
			result <- startOutcome{code: rec.Code, body: rec.Body.String()}
		}()
	}
	close(ready)
	outcomes := []startOutcome{<-result, <-result}
	codes := []int{outcomes[0].code, outcomes[1].code}
	slices.Sort(codes)
	f.read(t)
	if !slices.Equal(codes, []int{200, 400}) || f.Rev != a.Rev+1 {
		t.Fatalf("concurrent starts %+v rev %d", outcomes, f.Rev)
	}
	for _, out := range outcomes {
		if out.code == 400 && !strings.Contains(out.body, "VRN-") {
			t.Fatalf("expected overlap conflict reason in 400 body, got: %s", out.body)
		}
	}
	var winner string
	if err := f.app.db.QueryRow(t.Context(), "select task_id::text from work_run where ended_at is null").Scan(&winner); err != nil {
		t.Fatal(err)
	}
	retry := a
	if winner == a.Task {
		retry = b
	}
	retry.Rev = f.Rev
	rec := postFeature(f.handler, retry)
	if rec.Code != 400 || !bytes.Contains(rec.Body.Bytes(), []byte("VRN-")) {
		t.Fatalf("overlapping retry: %d %s", rec.Code, rec.Body)
	}
}

func TestWriteCheckRevokedAfterHandoff(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	other := filepath.Join(filepath.Dir(repo.Path), "handoff-wt")
	f.git("worktree", "add", "-b", "feat/two", other, "main")

	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Handoff preflight"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "CSV", Paths: []string{"reports/csv/"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	head := f.git("rev-parse", "HEAD")
	oldRun := criticalAccept(t, &f.client, Command{Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "alice"}).Run
	offer := criticalAccept(t, &f.client, Command{Action: "handoff_offer", Task: task, Run: oldRun, Part: "R1", Holder: "alice", Recipient: "bob", Root: repo.Path, Branch: "feat/one", SHA: head})
	newRun := criticalAccept(t, &f.client, Command{Action: "handoff_accept", Task: task, Handoff: offer.Handoff, Holder: "bob", Accept: true, Root: other, Branch: "feat/two", SHA: head}).Run

	f.preflight(t, transaction.WriteRequest{Rev: f.Rev, Run: oldRun, Plan: 1, Task: task, Part: "R1", Repo: repo.Key, Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "alice", Paths: []string{"reports/csv/a.csv"}}, 409)
	f.preflight(t, transaction.WriteRequest{Rev: f.Rev, Run: newRun, Plan: 1, Task: task, Part: "R1", Repo: repo.Key, Root: other, Branch: "feat/two", SHA: head, Holder: "alice", Paths: []string{"reports/csv/a.csv"}}, 400)
	f.preflight(t, transaction.WriteRequest{Rev: f.Rev, Run: newRun, Plan: 1, Task: task, Part: "R1", Repo: repo.Key, Root: other, Branch: "feat/two", SHA: head, Holder: "bob", Paths: []string{"other/file.txt"}}, 400)
	f.preflight(t, transaction.WriteRequest{Rev: f.Rev, Run: newRun, Plan: 1, Task: task, Part: "R1", Repo: repo.Key, Root: other, Branch: "feat/two", SHA: head, Holder: "bob", Paths: []string{"reports/csv/a.csv"}}, 200)
}

func TestWriteCheckBlockedWhileRunHeld(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Hold writecheck"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "Report", Paths: []string{"reports/"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	head := f.git("rev-parse", "HEAD")
	runID := criticalAccept(t, &f.client, Command{
		Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: head,
	}).Run
	f.read(t)

	q := transaction.WriteRequest{
		Rev: f.Rev, Run: runID, Plan: 1, Task: task, Part: "R1",
		Repo: repo.Key, Root: repo.Path, Branch: "feat/one", SHA: head, Paths: []string{"reports/a.txt"},
	}
	if !f.preflight(t, q, 200) {
		t.Fatal("expected check-write allowed before hold_enter")
	}

	f.post(t, Command{Action: "hold_enter", Task: task, Part: "R1", Run: runID, Reason: "open_in_editor"}, 200)
	q.Rev = f.Rev
	if f.preflight(t, q, 403) {
		t.Fatal("expected check-write denied while hold_active=true")
	}

	f.post(t, Command{Action: "hold_release", Task: task, Part: "R1", Run: runID}, 200)
	q.Rev = f.Rev
	if !f.preflight(t, q, 200) {
		t.Fatal("expected check-write allowed after hold_release")
	}
}
