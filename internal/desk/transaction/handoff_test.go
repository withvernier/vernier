package transaction_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"vernier/internal/desk/transaction"
)

type handoffView struct {
	ID      int64          `json:"id"`
	Run     int64          `json:"run"`
	Part    string         `json:"part"`
	Plan    int            `json:"plan"`
	From    string         `json:"from"`
	To      string         `json:"to"`
	Status  string         `json:"status"`
	Summary map[string]any `json:"summary"`
}

type runView struct {
	ID     int64  `json:"id"`
	Part   string `json:"part"`
	Plan   int    `json:"plan"`
	Root   string `json:"root"`
	Branch string `json:"branch"`
	Base   string `json:"base"`
	Holder string `json:"holder"`
}

func readTaskHandoffState(t *testing.T, f *projectFixture) (runs []runView, handoffs []handoffView, raw string) {
	t.Helper()
	req := httptest.NewRequest("GET", origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, f.handler, testHost)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET /api/state: %d %s", rec.Code, rec.Body)
	}
	raw = rec.Body.String()
	var parsed struct {
		Data struct {
			Tasks []struct {
				Runs     []runView     `json:"runs"`
				Handoffs []handoffView `json:"handoffs"`
			} `json:"tasks"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Data.Tasks) == 0 {
		return nil, nil, raw
	}
	return parsed.Data.Tasks[0].Runs, parsed.Data.Tasks[0].Handoffs, raw
}

func TestConsultPreservesRunAndPublicBoundary(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Consult boundary"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "CSV", Paths: []string{"reports/csv/"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	pub := criticalAccept(t, &f.client, Command{Action: "receive", Task: task, Title: "Public thread", Body: "Need architecture input", Sender: "Alice"})
	priv := criticalAccept(t, &f.client, Command{Action: "receive", Task: task, Title: "Private thread", Body: "TOP SECRET PRIVATE", Sender: "Owner", Private: true})

	head := f.git("rev-parse", "HEAD")
	start := criticalAccept(t, &f.client, Command{Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "alice"})

	// Consultation rejects private messages, private parents, and authority escalation.
	f.post(t, Command{Action: "consult", Task: task, Holder: "alice", Recipient: "bob", Body: "Secret", Private: true}, 400)
	f.post(t, Command{Action: "consult", Task: task, ID: priv.Letter, Holder: "alice", Recipient: "bob", Body: "Reply to private"}, 400)
	f.post(t, Command{Action: "consult", Task: task, Holder: "alice", Recipient: "bob", Body: "Widen", Rows: []Criteria{{Text: "x", Paths: []string{"other/"}}}}, 400)
	f.post(t, Command{Action: "consult", Task: task, Holder: "alice", Recipient: "bob", Body: "Approve L3", ConfirmL3: true}, 400)

	// Valid public consultation posts a public letter and keeps alice as sole run owner.
	consulted := criticalAccept(t, &f.client, Command{Action: "consult", Task: task, Part: "R1", ID: pub.Letter, Holder: "alice", Recipient: "bob", Body: "Please review CSV schema"})
	if consulted.Letter == 0 || consulted.Run != 0 {
		t.Fatalf("unexpected consult result: %+v", consulted)
	}
	runs, handoffs, _ := readTaskHandoffState(t, f)
	if len(runs) != 1 || runs[0].ID != start.Run || runs[0].Holder != "alice" || len(handoffs) != 0 {
		t.Fatalf("consult altered runs or handoffs: runs=%+v handoffs=%+v", runs, handoffs)
	}
	// Consultant has no write rights; original holder retains write rights.
	f.preflight(t, transaction.WriteRequest{Rev: f.Rev, Run: start.Run, Plan: 1, Task: task, Part: "R1", Repo: repo.Key, Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "bob", Paths: []string{"reports/csv/a.csv"}}, 400)
	f.preflight(t, transaction.WriteRequest{Rev: f.Rev, Run: start.Run, Plan: 1, Task: task, Part: "R1", Repo: repo.Key, Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "alice", Paths: []string{"reports/csv/a.csv"}}, 200)
}

func TestHandoffAtomicAcceptRevokesOldRun(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	other := filepath.Join(filepath.Dir(repo.Path), "bob-wt")
	f.git("worktree", "add", "-b", "feat/bob", other, "main")

	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Atomic handoff"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "CSV export", Paths: []string{"reports/csv/"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	// Add both a private message and a public unanswered question.
	f.post(t, Command{Action: "receive", Task: task, Title: "Private note", Body: "PRIVATE-SECRET-DO-NOT-LEAK", Sender: "Manager", Private: true}, 200)
	f.post(t, Command{Action: "ask", Task: task, Title: "Delimiter", Body: "Choose separator", Options: []string{"comma", "semicolon"}}, 200)

	head := f.git("rev-parse", "HEAD")
	run1 := criticalAccept(t, &f.client, Command{Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "alice"}).Run

	// Unauthorized offer, self-handoff, and authority escalation are rejected.
	f.post(t, Command{Action: "handoff_offer", Task: task, Run: run1, Part: "R1", Holder: "mallory", Recipient: "bob"}, 400)
	f.post(t, Command{Action: "handoff_offer", Task: task, Run: run1, Part: "R1", Holder: "alice", Recipient: "alice"}, 400)
	f.post(t, Command{Action: "handoff_offer", Task: task, Run: run1, Part: "R1", Holder: "alice", Recipient: "bob", Rows: []Criteria{{Text: "wide", Paths: []string{"other/"}}}}, 400)
	f.post(t, Command{Action: "handoff_offer", Task: task, Run: run1, Part: "R1", Holder: "alice", Recipient: "bob", ConfirmL3: true}, 400)

	offer := criticalAccept(t, &f.client, Command{
		Action: "handoff_offer", Task: task, Run: run1, Part: "R1",
		Holder: "alice", Recipient: "bob", Root: repo.Path, Branch: "feat/one", SHA: head,
		Body: "Take over CSV parser",
		HandoffSummary: &HandoffSummary{
			Dirty:  true,
			Staged: true,
			Paths:  []string{"reports/csv/draft.csv"},
		},
	})
	if offer.Handoff <= 0 || offer.Run != run1 {
		t.Fatalf("unexpected offer result: %+v", offer)
	}
	// Duplicate offer on the same active run is rejected.
	f.post(t, Command{Action: "handoff_offer", Task: task, Run: run1, Part: "R1", Holder: "alice", Recipient: "carol"}, 400)

	runs, handoffs, _ := readTaskHandoffState(t, f)
	if len(runs) != 1 || runs[0].ID != run1 || runs[0].Holder != "alice" {
		t.Fatalf("offer must preserve active run until acceptance: %+v", runs)
	}
	if len(handoffs) != 1 || handoffs[0].ID != offer.Handoff || handoffs[0].From != "alice" || handoffs[0].To != "bob" || handoffs[0].Status != "pending" {
		t.Fatalf("unexpected pending handoff: %+v", handoffs)
	}
	summaryJSON, _ := json.Marshal(handoffs[0].Summary)
	summaryStr := string(summaryJSON)
	if strings.Contains(summaryStr, "PRIVATE-SECRET-DO-NOT-LEAK") || strings.Contains(summaryStr, "Private note") {
		t.Fatalf("private mail leaked into handoff summary: %s", summaryStr)
	}
	for _, want := range []string{`"recipient":"bob"`, `"part":"R1"`, `"reports/csv/"`, `"reports/csv/draft.csv"`, `"Delimiter"`} {
		if !strings.Contains(summaryStr, want) {
			t.Fatalf("handoff summary missing %s: %s", want, summaryStr)
		}
	}

	// Acceptance requires explicit Accept=true, exact recipient, and no authority escalation.
	f.post(t, Command{Action: "handoff_accept", Task: task, Handoff: offer.Handoff, Holder: "bob", Accept: false, Root: other, Branch: "feat/bob", SHA: head}, 400)
	f.post(t, Command{Action: "handoff_accept", Task: task, Handoff: offer.Handoff, Holder: "mallory", Accept: true, Root: other, Branch: "feat/bob", SHA: head}, 400)
	f.post(t, Command{Action: "handoff_accept", Task: task, Handoff: offer.Handoff, Holder: "bob", Accept: true, Root: other, Branch: "feat/bob", SHA: head, Verdict: "approve"}, 400)

	// Valid atomic acceptance switches ownership in one transaction.
	accepted := criticalAccept(t, &f.client, Command{
		Action: "handoff_accept", Task: task, Handoff: offer.Handoff,
		Holder: "bob", Accept: true, Root: other, Branch: "feat/bob", SHA: head,
	})
	run2 := accepted.Run
	if run2 <= 0 || run2 == run1 {
		t.Fatalf("expected new run id, got %+v (old %d)", accepted, run1)
	}

	// Verify DB state: old run revoked with outcome 'handed_off', new run active with holder 'bob'.
	var oldOutcome string
	var oldEnded bool
	if err := f.app.db.QueryRow(t.Context(), "select outcome, ended_at is not null from work_run where id=$1", run1).Scan(&oldOutcome, &oldEnded); err != nil {
		t.Fatal(err)
	}
	if oldOutcome != "handed_off" || !oldEnded {
		t.Fatalf("old run not revoked properly: outcome=%q ended=%v", oldOutcome, oldEnded)
	}
	var hStatus string
	var linkedNewRun int64
	if err := f.app.db.QueryRow(t.Context(), "select status, new_run_id from run_handoff where id=$1", offer.Handoff).Scan(&hStatus, &linkedNewRun); err != nil {
		t.Fatal(err)
	}
	if hStatus != "accepted" || linkedNewRun != run2 {
		t.Fatalf("handoff record mismatch: status=%q new_run_id=%d", hStatus, linkedNewRun)
	}

	runs, handoffs, _ = readTaskHandoffState(t, f)
	if len(runs) != 1 || runs[0].ID != run2 || runs[0].Holder != "bob" || runs[0].Root != other || runs[0].Branch != "feat/bob" || len(handoffs) != 0 {
		t.Fatalf("unexpected state after accept: runs=%+v handoffs=%+v", runs, handoffs)
	}
	if !slices.Equal(f.Tasks[0].Parts[0].Paths, []string{"reports/csv/"}) {
		t.Fatalf("plan scope changed after handoff: %v", f.Tasks[0].Parts[0].Paths)
	}

	// Old run is immediately denied by check-write and submit.
	f.preflight(t, transaction.WriteRequest{Rev: f.Rev, Run: run1, Plan: 1, Task: task, Part: "R1", Repo: repo.Key, Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "alice", Paths: []string{"reports/csv/a.csv"}}, 409)
	f.post(t, Command{Action: "submit", Task: task, Part: "R1", Run: run1, Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "alice", Body: "stale submit"}, 409)

	// New run enforces both holder and original plan boundaries.
	f.preflight(t, transaction.WriteRequest{Rev: f.Rev, Run: run2, Plan: 1, Task: task, Part: "R1", Repo: repo.Key, Root: other, Branch: "feat/bob", SHA: head, Holder: "alice", Paths: []string{"reports/csv/a.csv"}}, 400)
	f.preflight(t, transaction.WriteRequest{Rev: f.Rev, Run: run2, Plan: 1, Task: task, Part: "R1", Repo: repo.Key, Root: other, Branch: "feat/bob", SHA: head, Holder: "bob", Paths: []string{"outside.txt"}}, 400)
	f.preflight(t, transaction.WriteRequest{Rev: f.Rev, Run: run2, Plan: 1, Task: task, Part: "R1", Repo: repo.Key, Root: other, Branch: "feat/bob", SHA: head, Holder: "bob", Paths: []string{"reports/csv/a.csv"}}, 200)

	// Bob commits within approved scope and submits successfully.
	outFile := filepath.Join(other, "reports/csv/a.csv")
	if err := os.MkdirAll(filepath.Dir(outFile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outFile, []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, other, "add", "--", "reports/csv/a.csv")
	gitIn(t, other, "commit", "-m", "feat: csv")
	bobHead := gitIn(t, other, "rev-parse", "HEAD")
	f.post(t, Command{Action: "submit", Task: task, Part: "R1", Run: run2, Root: other, Branch: "feat/bob", SHA: bobHead, Holder: "bob", Body: "Completed after handoff"}, 200)
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, raw)
	}
	return strings.TrimSpace(string(raw))
}

func TestHandoffDeclineAndCancelPreserveState(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Decline handoff"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "CSV", Paths: []string{"reports/csv/"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	head := f.git("rev-parse", "HEAD")
	run := criticalAccept(t, &f.client, Command{
		Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "alice",
	}).Run
	reason := strings.Repeat("я", 2000)
	for _, tc := range []struct{ action, actor, unauthorized, status string }{
		{"handoff_decline", "bob", "mallory", "declined"},
		{"handoff_cancel", "alice", "bob", "cancelled"},
	} {
		offer := criticalAccept(t, &f.client, Command{
			Action: "handoff_offer", Task: task, Run: run, Part: "R1", Holder: "alice", Recipient: "bob",
			Root: repo.Path, Branch: "feat/one", SHA: head,
		})
		cmd := Command{Action: tc.action, Task: task, Handoff: offer.Handoff, Holder: tc.unauthorized, Body: "nope"}
		f.post(t, cmd, 400)
		cmd.Holder, cmd.Body = tc.actor, reason+"я"
		f.post(t, cmd, 400)
		_, pending, _ := readTaskHandoffState(t, f)
		if len(pending) != 1 || pending[0].ID != offer.Handoff || pending[0].Status != "pending" {
			t.Fatalf("%s changed the pending offer after a rejected request: %+v", tc.action, pending)
		}
		if pending[0].From != "alice" || pending[0].To != "bob" || pending[0].Run != run {
			t.Fatalf("%s changed ownership after a rejected request: %+v", tc.action, pending[0])
		}
		cmd.Body = reason
		result := criticalAccept(t, &f.client, cmd)
		if result.Task != task || result.Handoff != offer.Handoff || result.Run != run {
			t.Fatalf("%s returned %+v", tc.action, result)
		}
		cmd.Body = "retry"
		f.post(t, cmd, 409)

		var status, savedReason string
		var newRun *int64
		const query = "select status, reason, new_run_id from run_handoff where id=$1"
		if err := f.app.db.QueryRow(t.Context(), query, offer.Handoff).Scan(&status, &savedReason, &newRun); err != nil {
			t.Fatal(err)
		}
		if status != tc.status || savedReason != reason || newRun != nil {
			t.Fatalf("%s: status=%q reason preserved=%v new_run=%v", tc.action, status, savedReason == reason, newRun)
		}
		runs, handoffs, _ := readTaskHandoffState(t, f)
		if len(runs) != 1 || runs[0].ID != run || runs[0].Holder != "alice" || len(handoffs) != 0 {
			t.Fatalf("%s altered active run: runs=%+v handoffs=%+v", tc.action, runs, handoffs)
		}
		write := transaction.WriteRequest{
			Rev: f.Rev, Run: run, Plan: 1, Task: task, Part: "R1", Repo: repo.Key, Root: repo.Path,
			Branch: "feat/one", SHA: head, Holder: "alice", Paths: []string{"reports/csv/a.csv"},
		}
		f.preflight(t, write, 200)
		write.Holder = "bob"
		f.preflight(t, write, 400)
	}
}

func TestHandoffBlockedByOccupiedWorktreeL3AndAuthority(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	wt2 := filepath.Join(filepath.Dir(repo.Path), "wt2")
	wt3 := filepath.Join(filepath.Dir(repo.Path), "wt3")
	f.git("worktree", "add", "-b", "feat/two", wt2, "main")
	f.git("worktree", "add", "-b", "feat/three", wt3, "main")

	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Blocked handoff"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{
		{Text: "CSV", Paths: []string{"reports/csv/"}},
		{Text: "Excel", Paths: []string{"reports/excel/"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	head := f.git("rev-parse", "HEAD")
	run1 := criticalAccept(t, &f.client, Command{Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "alice"}).Run
	run2 := criticalAccept(t, &f.client, Command{Action: "start", Task: task, Part: "R2", Root: wt2, Branch: "feat/two", SHA: head, Holder: "carol"}).Run
	offer := criticalAccept(t, &f.client, Command{Action: "handoff_offer", Task: task, Run: run1, Part: "R1", Holder: "alice", Recipient: "bob", Root: repo.Path, Branch: "feat/one", SHA: head})

	// 1) Target worktree/branch held by another active run (carol) -> rejected, run1 preserved.
	f.post(t, Command{Action: "handoff_accept", Task: task, Handoff: offer.Handoff, Holder: "bob", Accept: true, Root: wt2, Branch: "feat/two", SHA: head}, 400)
	runs, handoffs, _ := readTaskHandoffState(t, f)
	if len(runs) != 2 || runs[0].ID != run1 || runs[0].Holder != "alice" || runs[1].ID != run2 || len(handoffs) != 1 {
		t.Fatalf("failed accept mutated runs: runs=%+v handoffs=%+v", runs, handoffs)
	}

	// 2) Open L3 critical gate after offer -> accept rejected, run1 preserved.
	ask := criticalAccept(t, &f.client, Command{Action: "critical", Task: task, Plan: 1, Part: "R1", Change: "Schema change", Body: "Breaking CSV change"})
	f.post(t, Command{Action: "handoff_accept", Task: task, Handoff: offer.Handoff, Holder: "bob", Accept: true, Root: wt3, Branch: "feat/three", SHA: head}, 400)
	runs, handoffs, _ = readTaskHandoffState(t, f)
	if len(runs) != 2 || runs[0].ID != run1 || runs[0].Holder != "alice" || len(handoffs) != 1 {
		t.Fatalf("L3 blocked accept mutated state: runs=%+v handoffs=%+v", runs, handoffs)
	}

	// Approve L3 -> now valid accept on free wt3 succeeds.
	digest := criticalSnapshot(t, &f.client, task, "R1", "pending", ask.Letter).Critical.PageSHA256
	f.post(t, Command{Action: "decide_critical", Task: task, Plan: 1, Part: "R1", ID: ask.Letter, Verdict: "approve", ConfirmL3: true, PageSHA256: digest}, 200)
	accepted := criticalAccept(t, &f.client, Command{Action: "handoff_accept", Task: task, Handoff: offer.Handoff, Holder: "bob", Accept: true, Root: wt3, Branch: "feat/three", SHA: head})
	if accepted.Run <= 0 || accepted.Run == run1 || accepted.Run == run2 {
		t.Fatalf("unexpected accepted run: %+v", accepted)
	}

	// 3) Unauthorized task owner (owner_id != 'local') blocks handoff offer and accept.
	wt4 := filepath.Join(filepath.Dir(repo.Path), "wt4")
	f.git("worktree", "add", "-b", "feat/four", wt4, "main")
	var foreignTask string
	if err := f.app.db.QueryRow(t.Context(), "insert into task values(gen_random_uuid(),null,'work','Foreign','other',null) returning id::text").Scan(&foreignTask); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"insert into item(task_id,repo,branch) values($1,$2,'main')",
		"insert into plan values($1,1,'v1')",
		"insert into plan_part(task_id,plan_rev,part) values($1,1,'R1')",
		"insert into criterion(task_id,code,revision,meaning) values($1,'R1',1,'Foreign')",
		"insert into part_criterion values($1,1,'R1','R1',1)",
	} {
		args := []any{foreignTask}
		if strings.Contains(sql, "$2") {
			args = append(args, repo.Key)
		}
		if _, err := f.app.db.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	var reqID int64
	if err := f.app.db.QueryRow(t.Context(), "insert into review_request(task_id,plan_rev,reviewer,requested_by,artifact_ref) values($1,1,'local','local','v1') returning id", foreignTask).Scan(&reqID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.db.Exec(t.Context(), `insert into submission values($1,'[{"Text":"Foreign","Paths":["foreign/"]}]')`, reqID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.db.Exec(t.Context(), "insert into decision(request_id,actor_id,verdict) values($1,'local','approve')", reqID); err != nil {
		t.Fatal(err)
	}
	var foreignRun int64
	if err := f.app.db.QueryRow(t.Context(), "insert into work_run(task_id,plan_rev,part,root,branch,base_sha,holder) values($1,1,'R1',$2,'feat/four',$3,'alice') returning id", foreignTask, wt4, head).Scan(&foreignRun); err != nil {
		t.Fatal(err)
	}
	f.read(t)
	f.post(t, Command{Action: "handoff_offer", Task: foreignTask, Run: foreignRun, Part: "R1", Holder: "alice", Recipient: "bob", Root: wt4, Branch: "feat/four", SHA: head}, 400)
}

func TestHandoffSameWorktreePreservesBaseAndConcurrency(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Same worktree handoff"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "CSV", Paths: []string{"reports/csv/"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	base := f.git("rev-parse", "HEAD")
	run1 := criticalAccept(t, &f.client, Command{Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: base, Holder: "alice"}).Run

	// Alice commits an out-of-scope file before handing off in the same worktree.
	if err := os.WriteFile(filepath.Join(repo.Path, "outside.txt"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "--", "outside.txt")
	f.git("commit", "-m", "bad commit")
	dirtyHead := f.git("rev-parse", "HEAD")

	offer := criticalAccept(t, &f.client, Command{Action: "handoff_offer", Task: task, Run: run1, Part: "R1", Holder: "alice", Recipient: "bob", Root: repo.Path, Branch: "feat/one", SHA: dirtyHead})

	// Race two concurrent accepts at the same rev: exactly one succeeds (200), one gets 409.
	acceptCmd := Command{Action: "handoff_accept", Rev: f.Rev, Task: task, Handoff: offer.Handoff, Holder: "bob", Accept: true, Root: repo.Path, Branch: "feat/one", SHA: dirtyHead}
	ready := make(chan struct{})
	codes := make(chan int, 2)
	for range 2 {
		go func() { <-ready; codes <- postFeature(f.handler, acceptCmd).Code }()
	}
	close(ready)
	got := []int{<-codes, <-codes}
	slices.Sort(got)
	if !slices.Equal(got, []int{200, 409}) {
		t.Fatalf("concurrent handoff_accept codes = %v, want [200 409]", got)
	}
	f.read(t)
	runs, _, _ := readTaskHandoffState(t, f)
	if len(runs) != 1 || runs[0].Holder != "bob" || runs[0].Base != base {
		t.Fatalf("expected single bob run preserving original base %s, got %+v", base, runs)
	}
	// Submitting with out-of-scope commit carried from alice must still be rejected!
	rec := postFeature(f.handler, Command{Action: "submit", Rev: f.Rev, Task: task, Part: "R1", Run: runs[0].ID, Root: repo.Path, Branch: "feat/one", SHA: dirtyHead, Holder: "bob", Body: "try bypass"})
	if rec.Code != 400 || !bytes.Contains(rec.Body.Bytes(), []byte("outside.txt")) {
		t.Fatalf("expected scope rejection for carried-over commit: %d %s", rec.Code, rec.Body)
	}
}
