package transaction_test

import (
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"vernier/internal/desk/transaction"
)

type criticalLetterView struct {
	ID                 int64
	Task, Status, Body string
	Obsolete           bool
	Critical           *struct {
		Part, Before, Change, Verdict, Reason, Actor string
		PageSHA256                                   string `json:"page_sha256"`
		Plan                                         int
		Allowed                                      bool
	}
}

func criticalSnapshot(t *testing.T, c *client, task, part, want string, letter int64) criticalLetterView {
	t.Helper()
	req := httptest.NewRequest("GET", origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, c.handler, testHost)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	var view struct {
		Data struct {
			Tasks []struct {
				ID    string
				Parts []struct {
					Key      string
					Critical *struct {
						Letter int64
						Status string
					}
				}
			}
			Letters []criticalLetterView
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil || rec.Code != 200 {
		t.Fatalf("state HTTP %d: %v", rec.Code, err)
	}
	var matched bool
	for _, row := range view.Data.Tasks {
		if row.ID != task {
			continue
		}
		for _, p := range row.Parts {
			if p.Key != part {
				continue
			}
			if p.Critical == nil || p.Critical.Status != want || p.Critical.Letter != letter {
				t.Fatalf("%s got %+v, want %s letter %d", part, p.Critical, want, letter)
			}
			matched = true
		}
	}
	if !matched {
		t.Fatalf("part %s not found", part)
	}
	for _, l := range view.Data.Letters {
		if l.ID == letter && l.Task == task && l.Status == "linked" && l.Critical != nil {
			hash, err := hex.DecodeString(l.Critical.PageSHA256)
			if err != nil || len(hash) != 32 {
				t.Fatalf("bad critical page hash for %d", letter)
			}
			return l
		}
	}
	t.Fatalf("missing linked critical letter %d", letter)
	return criticalLetterView{}
}

func criticalAccept(t *testing.T, c *client, cmd Command) transaction.Result {
	t.Helper()
	cmd.Rev = c.Rev
	result := acceptedAction(t, postFeature(c.handler, cmd))
	c.read(t)
	return result
}

func TestCriticalPartDecisions(t *testing.T) {
	t.Setenv("VRN_OV_HUB_REPO", "")
	c := client{handler: featureProject(t, "").Handler(testHost)}
	c.read(t)
	task := c.post(t, Command{Action: "create", Title: "Export", Repo: "none"}, 200)
	plan := Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "CSV"}, {Text: "Excel v1"}}}
	c.post(t, plan, 200)
	ask := Command{Action: "critical", Task: task, Part: "R2", Plan: 1, Change: "New Excel format", Body: "Update importer"}
	c.post(t, ask, 409)
	c.post(t, Command{Action: "approve", ID: c.Tasks[0].Request}, 200)
	for key, status := range map[string]int{"": 400, "R3": 409} {
		invalid := ask
		invalid.Part = key
		c.post(t, invalid, status)
	}
	empty := ask
	empty.Change = " "
	c.post(t, empty, 400)
	empty.Change, empty.Body = ask.Change, " "
	c.post(t, empty, 400)
	first := criticalAccept(t, &c, ask).Letter
	l := criticalSnapshot(t, &c, task, "R2", "pending", first)
	if !l.Critical.Allowed || l.Critical.Part != "R2" || l.Critical.Plan != 1 || l.Critical.Change != ask.Change || l.Body != ask.Body || l.Critical.Before != "Excel v1" || l.Obsolete {
		t.Fatalf("unexpected request %+v", l.Critical)
	}
	c.post(t, ask, 409)
	decide := Command{Action: "decide_critical", Task: task, Part: "R2", Plan: 1, ID: first, Verdict: "approve", ConfirmL3: true, PageSHA256: l.Critical.PageSHA256}
	for _, verdict := range []string{"approve", "return"} {
		bad := decide
		bad.Verdict = verdict
		if verdict == "return" {
			bad.Body = "Revise"
		}
		bad.ConfirmL3 = false
		c.post(t, bad, 422)
		bad.ConfirmL3 = true
		bad.PageSHA256 = ""
		c.post(t, bad, 409)
		bad.PageSHA256 = strings.Repeat("a", 64)
		c.post(t, bad, 409)
	}
	staleDecision := decide
	staleDecision.Rev = c.Rev
	submit := Command{Action: "submit", Task: task, Part: "R2", Body: "Tested"}
	c.post(t, submit, 400)
	csv := criticalAccept(t, &c, Command{Action: "submit", Task: task, Part: "R1", Body: "CSV verified"}).Request
	invalid := ask
	invalid.Part = "R1"
	c.post(t, invalid, 409)
	c.post(t, Command{Action: "decide", Task: task, Decisions: []PartDecision{{ID: csv, Verdict: "approve"}}}, 200)
	c.post(t, invalid, 409)
	q := criticalAccept(t, &c, Command{Action: "ask", Task: task, Title: "Separator", Body: "Choose", Options: []string{"Comma", "Dot"}}).Letter
	c.post(t, Command{Action: "answer", ID: q, Answer: "Comma"}, 200)
	c.post(t, Command{Action: "answer", ID: first, Answer: "approve"}, 409)
	c.post(t, Command{Action: "approve", ID: first}, 409)
	c.post(t, Command{Action: "decide", Task: task, Decisions: []PartDecision{{ID: first, Verdict: "approve"}}}, 409)
	c.post(t, staleDecision, 409)
	c.post(t, submit, 400)
	for _, test := range []struct {
		change func(*Command)
		status int
	}{
		{func(q *Command) { q.Task = "00000000-0000-0000-0000-000000000001" }, 409},
		{func(q *Command) { q.Plan = 2 }, 409},
		{func(q *Command) { q.Part = "R1" }, 409},
		{func(q *Command) { q.Verdict = "ok" }, 400},
		{func(q *Command) { q.Verdict = "return"; q.Body = " " }, 400},
		{func(q *Command) { q.Publish = true }, 400},
		{func(q *Command) { q.Decisions = []PartDecision{{ID: csv, Verdict: "approve"}} }, 400},
	} {
		bad := decide
		test.change(&bad)
		c.post(t, bad, test.status)
	}
	returned := decide
	returned.Verdict, returned.Body = "return", "Keep the old format"
	c.post(t, returned, 200)
	l = criticalSnapshot(t, &c, task, "R2", "returned", first)
	if l.Critical.Verdict != "return" || l.Critical.Reason != returned.Body || l.Critical.Actor != "local" {
		t.Fatal(l.Critical)
	}
	c.post(t, decide, 409)
	c.post(t, submit, 400)
	ask.Change = "Optional Excel format"
	second := criticalAccept(t, &c, ask).Letter
	if second == first {
		t.Fatal("reused a returned request")
	}
	c.post(t, decide, 409)
	decide.ID = second
	c.post(t, decide, 409)
	decide.PageSHA256 = criticalSnapshot(t, &c, task, "R2", "pending", second).Critical.PageSHA256
	c.post(t, decide, 200)
	c.post(t, decide, 409)
	criticalSnapshot(t, &c, task, "R2", "approved", second)
	assertCriterionRevisionInvalidatesCriticalDecision(t, plan, &c, l, task, second, ask, submit, decide, csv)
}

func assertCriterionRevisionInvalidatesCriticalDecision(t *testing.T, plan Command, c *client, l criticalLetterView, task string, second int64, ask Command, submit Command, decide Command, csv int64) {
	t.Helper()
	plan.Rows[1].Text = "Excel v2"
	c.post(t, plan, 200)
	c.post(t, Command{Action: "approve", ID: c.Tasks[0].Request}, 200)
	l = criticalSnapshot(t, c, task, "R2", "renew", second)
	if !l.Obsolete || l.Critical.Before != "Excel v1" || l.Critical.Verdict != "approve" || l.Critical.Actor != "local" {
		t.Fatalf("lost previous decision %+v", l.Critical)
	}
	c.post(t, ask, 409)
	c.post(t, submit, 400)
	ask.Plan, decide.Plan = 2, 2
	decide.ID = criticalAccept(t, c, ask).Letter
	decide.PageSHA256 = criticalSnapshot(t, c, task, "R2", "pending", decide.ID).Critical.PageSHA256
	c.post(t, plan, 200)
	c.post(t, decide, 409)
	c.post(t, Command{Action: "approve", ID: c.Tasks[0].Request}, 200)
	c.post(t, decide, 409)
	c.post(t, submit, 400)
	ask.Plan, decide.Plan = 3, 3
	decide.ID = criticalAccept(t, c, ask).Letter
	decide.PageSHA256 = criticalSnapshot(t, c, task, "R2", "pending", decide.ID).Critical.PageSHA256
	c.post(t, decide, 200)
	if p := c.Tasks[0].Parts; p[0].Request != csv || p[0].State != "accepted" || p[1].State != "missing" {
		t.Fatalf("changed L2 states: %+v", p)
	}
	excel := criticalAccept(t, c, submit).Request
	if c.Tasks[0].Parts[1].State != "review" {
		t.Fatal("L3 replaced result review")
	}
	c.post(t, Command{Action: "approve", ID: excel}, 200)
	if c.Tasks[0].State != "evidence_complete" {
		t.Fatal(c.Tasks[0])
	}
}

func TestCriticalOpenRun(t *testing.T) {
	t.Setenv("VRN_OV_HUB_REPO", "")
	a := featureProject(t, "")
	c := client{handler: a.Handler(testHost)}
	c.read(t)
	repo := a.repos[a.project]
	for _, args := range [][]string{{"commit", "--allow-empty", "-m", "test: baseline"}, {"switch", "-c", "feat/excel"}} {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo.Path, "-c", "core.hooksPath=/dev/null", "-c", "user.name=test", "-c", "user.email=test@example.invalid"}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %v %s", err, out)
		}
	}
	head, err := repo.Head(t.Context(), "feat/excel")
	if err != nil {
		t.Fatal(err)
	}
	task := c.post(t, Command{Action: "create", Title: "Excel", Repo: a.project}, 200)
	c.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "Excel"}}}, 200)
	c.post(t, Command{Action: "approve", ID: c.Tasks[0].Request}, 200)
	ask := Command{Action: "critical", Task: task, Plan: 1, Part: "R1", Change: "Date format", Body: "Migrate clients"}
	approve := Command{Action: "decide_critical", Task: task, Plan: 1, Part: "R1", Verdict: "approve"}
	approve.ID = criticalAccept(t, &c, ask).Letter
	approve.ConfirmL3 = true
	approve.PageSHA256 = criticalSnapshot(t, &c, task, "R1", "pending", approve.ID).Critical.PageSHA256
	start := Command{Action: "start", Task: task, Part: "R1", SHA: head, Root: repo.Path, Branch: "feat/excel"}
	c.post(t, start, 400)
	c.post(t, approve, 200)
	submit := start
	submit.Action, submit.Body, submit.Run = "submit", "Tested", criticalAccept(t, &c, start).Run
	ask.Change = "Number format"
	approve.ID = criticalAccept(t, &c, ask).Letter
	approve.ConfirmL3 = true
	approve.PageSHA256 = criticalSnapshot(t, &c, task, "R1", "pending", approve.ID).Critical.PageSHA256
	c.post(t, submit, 400)
	c.post(t, approve, 200)
	c.post(t, submit, 200)
	if c.Tasks[0].Parts[0].State != "review" {
		t.Fatal("result not submitted")
	}
}

func TestCriticalLocalAuthority(t *testing.T) {
	t.Setenv("VRN_OV_HUB_REPO", "")
	a := featureProject(t, "")
	c := client{handler: a.Handler(testHost)}
	for _, roles := range []struct{ owner, reviewer string }{{"other", "local"}, {"local", "other"}, {"other", "other"}} {
		var task string
		err := a.db.QueryRow(t.Context(), "insert into task values(gen_random_uuid(),null,'work','Excel',$1,null) returning id::text", roles.owner).Scan(&task)
		if err != nil {
			t.Fatal(err)
		}
		for _, sql := range []string{
			"insert into item(task_id) values($1)",
			"insert into plan values($1,1,'v1')",
			"insert into plan_part(task_id,plan_rev,part) values($1,1,'R1')",
			"insert into criterion(task_id,code,revision,meaning) values($1,'R1',1,'Excel')",
			"insert into part_criterion values($1,1,'R1','R1',1)",
		} {
			if _, err = a.db.Exec(t.Context(), sql, task); err != nil {
				t.Fatal(err)
			}
		}
		var request int64
		err = a.db.QueryRow(t.Context(), "insert into review_request(task_id,plan_rev,reviewer,requested_by,artifact_ref) values($1,1,$2,'local','v1') returning id", task, roles.reviewer).Scan(&request)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = a.db.Exec(t.Context(), "insert into decision(request_id,actor_id,verdict) values($1,$2,'approve')", request, roles.reviewer); err != nil {
			t.Fatal(err)
		}
		c.read(t)
		letter := criticalAccept(t, &c, Command{Action: "critical", Task: task, Part: "R1", Plan: 1, Change: "Format", Body: "Upgrade clients"}).Letter
		l := criticalSnapshot(t, &c, task, "R1", "unauthorized", letter)
		if l.Critical.Allowed {
			t.Fatalf("allowed %+v", roles)
		}
		c.post(t, Command{Action: "decide_critical", Task: task, ID: letter, Plan: 1, Part: "R1", Verdict: "approve", ConfirmL3: true, PageSHA256: l.Critical.PageSHA256, Sender: roles.reviewer}, 409)
		c.post(t, Command{Action: "submit", Task: task, Part: "R1", Body: "Verified"}, 400)
	}
}
