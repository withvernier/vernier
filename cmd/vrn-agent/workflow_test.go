package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"vernier/internal/desk"
)

type workflowChange struct {
	Kind, Task, Status, URL string
	Letter, Request         int64
}

type workflowReply struct {
	Rev, Letter, Request, Run, Resume int64
	Consumer, Cursor, Project, Task   string
	Next, Body, Spec, Status, Reason  string
	URL, Base                         string
	MergeURL                          string `json:"merge_url"`
	Pending                           []string
	Changes                           []workflowChange
	Messages                          []letter
	History                           []review
	Parts                             []part
	Criteria                          []row
	Allowed                           bool
}

func (r workflowReply) change(t *testing.T, kind string, id int64, status string) workflowChange {
	t.Helper()
	for _, c := range r.Changes {
		if c.Kind != kind || c.Status != status || c.Task == "" || c.URL == "" {
			continue
		}
		if c.Kind == "task" || c.Kind == "letter" && c.Letter == id || c.Kind == "review" && c.Request == id {
			return c
		}
	}
	t.Fatalf("missing %s %d %q in %+v", kind, id, status, r.Changes)
	return workflowChange{}
}

func workflowDesk(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	if testing.Short() {
		t.Skip("requires local PostgreSQL and Git")
	}
	if _, err := exec.LookPath("pg_config"); err != nil {
		t.Skip("pg_config unavailable")
	}
	// Keep the PostgreSQL socket path short on macOS.
	root, err := os.MkdirTemp("/tmp", "vrn-agent-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("HOME", root)
	t.Setenv("VRN_AGENT_STATE_DIR", filepath.Join(root, "agent"))
	for _, key := range []string{"VRN_OV_URL", "VRN_OV_HUB_REPO", "VRN_JIRA_URL", "VRN_JIRA_TOKEN"} {
		t.Setenv(key, "")
	}
	repo := t.TempDir()
	t.Chdir(repo)
	checkoutGit(t, repo, "init", "--template=", "-b", "main")
	checkoutGit(t, repo, "commit", "--allow-empty", "-m", "test: baseline")
	app, err := desk.OpenProject(t.Context(), filepath.Join(root, "desk"), repo, "main")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	srv := httptest.NewUnstartedServer(nil)
	srv.Config.Handler = app.Handler(srv.Listener.Addr().String())
	srv.Start()
	t.Cleanup(srv.Close)
	return srv, repo
}

func TestAgentWorkflow(t *testing.T) {
	srv, repo := workflowDesk(t)
	git := func(args ...string) string { return checkoutGit(t, repo, args...) }
	base := git("rev-parse", "HEAD")
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	if srv.URL != "http://127.0.0.1:"+strconv.Itoa(port) {
		t.Fatal("the test requires IPv4 loopback")
	}

	// Each invocation starts a new CLI client. Only the test user decides and verifies.
	cli := func(args ...string) workflowReply {
		t.Helper()
		var out bytes.Buffer
		if err := run(t.Context(), append([]string{"-port", strconv.Itoa(port)}, args...), nil, &out); err != nil {
			t.Fatalf("%s: %v", args[0], err)
		}
		var reply workflowReply
		if err := json.Unmarshal(out.Bytes(), &reply); err != nil {
			t.Fatalf("%s: %v: %s", args[0], err, out.String())
		}
		return reply
	}
	user := localOperator(port)
	t.Cleanup(user.http.CloseIdleConnections)
	human := func(cmd desk.Command) string {
		t.Helper()
		raw, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		var reply struct{ Task string }
		if err := user.exchange(t.Context(), raw, &reply); err != nil {
			t.Fatalf("user %s: %v", cmd.Action, err)
		}
		return reply.Task
	}
	inbox := func() workflowReply { return cli("inbox", "-consumer", "workflow") }
	watch := func() workflowReply { return cli("watch", "-consumer", "workflow", "-timeout", "5s") }
	ack := func(r workflowReply) {
		t.Helper()
		if r.Consumer != "workflow" || r.Cursor == "" || r.Project == "" {
			t.Fatalf("missing cursor or identity: %+v", r)
		}
		cli("ack", "-consumer", r.Consumer, "-cursor", r.Cursor)
	}

	brief := cli("brief")
	proposal := cli("proposal", "-rev", fmt.Sprint(brief.Rev), "-title", "Export", "-body", "Add a sample")
	taskID := human(desk.Command{Action: "take", Rev: proposal.Rev, ID: proposal.Letter, Repo: brief.Project})
	first := inbox()
	key := first.change(t, "task", 0, "needs_plan").Task
	if first.change(t, "letter", proposal.Letter, "accepted").Task != key {
		t.Fatal("proposal and task disagree")
	}
	ack(first)
	next := func(want string) workflowReply {
		t.Helper()
		r := cli("next", key)
		if r.Next != want {
			t.Fatalf("want next %s, got %+v", want, r)
		}
		return r
	}
	question := cli("ask", key, "-rev", fmt.Sprint(next("plan").Rev), "-title", "Format", "-body", "Choose", "-option", "CSV", "-option", "TSV")
	before := inbox()
	if pending := before.change(t, "letter", question.Letter, "pending"); pending.URL != question.URL {
		t.Fatal("missing question link")
	}
	human(desk.Command{Action: "answer", Rev: question.Rev, ID: question.Letter, Answer: "CSV"})
	ack(before)
	answer := watch()
	msg := answer.change(t, "letter", question.Letter, "answered")
	thread := cli("thread", fmt.Sprint(msg.Letter))
	if len(thread.Messages) != 1 || thread.Messages[0].Answer != "CSV" {
		t.Fatalf("question thread: %+v", thread.Messages)
	}
	inbox().change(t, "letter", question.Letter, "answered")
	ack(answer)
	if got := inbox(); got.Changes == nil || len(got.Changes) != 0 {
		t.Fatalf("unexpected changes after ack: %+v", got)
	}

	file := filepath.Join(t.TempDir(), "plan.md")
	plan := func(spec string, flags ...string) workflowReply {
		t.Helper()
		if err := os.WriteFile(file, []byte(spec), 0600); err != nil {
			t.Fatal(err)
		}
		args := []string{"plan", key, "-rev", fmt.Sprint(cli("show", key).Rev), "-row", "Export CSV", "-path", "export.csv", "-spec", file}
		return cli(append(args, flags...)...)
	}
	draft := plan("# Draft")
	ack(inbox())
	revised := plan("# CSV", "-replace")
	replacement := watch()
	replacement.change(t, "review", draft.Request, "obsolete")
	archive := cli("review", fmt.Sprint(draft.Request))
	if archive.Status != "obsolete" || archive.Spec != "# Draft" || archive.Task != key || archive.Request != draft.Request {
		t.Fatalf("archive: %+v", archive)
	}
	if len(archive.Criteria) != 1 || !slices.Equal(archive.Criteria[0].Paths, []string{"export.csv"}) {
		t.Fatalf("missing archived paths: %+v", archive.Criteria)
	}
	ack(replacement)
	human(desk.Command{Action: "return", Rev: revised.Rev, ID: revised.Request, Body: "Add header"})
	returned := watch()
	back := returned.change(t, "review", revised.Request, "return")
	if r := cli("review", fmt.Sprint(back.Request)); r.Reason != "Add header" {
		t.Fatalf("missing reason: %+v", r)
	}
	ack(returned)
	next("plan")
	csvWorkflow{
		plan: plan, next: next, ack: ack, inbox: inbox, human: human, watch: watch, git: git, cli: cli,
		key: key, base: base, url: srv.URL, taskID: taskID, project: brief.Project,
	}.complete(t)
}

type csvWorkflow struct {
	plan                            func(string, ...string) workflowReply
	next                            func(string) workflowReply
	ack                             func(workflowReply)
	inbox, watch                    func() workflowReply
	human                           func(desk.Command) string
	git                             func(...string) string
	cli                             func(...string) workflowReply
	key, base, url, taskID, project string
}

func (w csvWorkflow) complete(t *testing.T) {
	t.Helper()
	final := w.plan("# CSV with header")
	if final.URL == "" || !slices.Contains(w.next("wait_plan").Pending, final.URL) {
		t.Fatal("missing plan review link")
	}
	w.ack(w.inbox())
	w.human(desk.Command{Action: "approve", Rev: final.Rev, ID: final.Request})
	approved := w.watch()
	approved.change(t, "review", final.Request, "approve")
	w.ack(approved)

	w.git("switch", "-c", "feat/export")
	start := w.cli("start", w.key, "-rev", fmt.Sprint(w.next("prepare_result").Rev), "-part", "R1")
	if start.Base != w.base || start.Run < 1 || w.next("resume").Resume != start.Run {
		t.Fatalf("invalid run: %+v", start)
	}
	progress := w.cli("progress", w.key, "-rev", fmt.Sprint(start.Rev), "-body", "Testing CSV")
	for _, view := range []workflowReply{w.cli("show", w.key), w.next("resume")} {
		if len(view.Parts) != 1 || !slices.Equal(view.Parts[0].Paths, []string{"export.csv"}) {
			t.Fatalf("missing part paths: %+v", view.Parts)
		}
	}
	check := w.cli("check-write", w.key, "-run", fmt.Sprint(start.Run), "-part", "R1", "-path", "export.csv")
	if !check.Allowed || check.Rev != progress.Rev || check.Run != start.Run {
		t.Fatalf("write check: %+v", check)
	}
	if err := os.WriteFile("export.csv", []byte("name,count\nitem,1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w.git("add", "--", "export.csv")
	w.git("commit", "-m", "feat: add CSV sample")
	sha := w.git("rev-parse", "HEAD")
	if w.git("show", sha+":export.csv") != "name,count\nitem,1" {
		t.Fatal("incorrect CSV in reviewed commit")
	}
	result := w.cli("submit", w.key, "-rev", fmt.Sprint(progress.Rev), "-run", fmt.Sprint(start.Run), "-part", "R1", "-sha", sha, "-body", "CSV checked")
	if result.URL == "" || !slices.Contains(w.next("wait_result").Pending, result.URL) {
		t.Fatal("missing result review link")
	}
	w.ack(w.inbox())
	w.human(desk.Command{Action: "approve", Rev: result.Rev, ID: result.Request})
	accepted := w.watch()
	accepted.change(t, "review", result.Request, "approve")
	if r := w.cli("review", fmt.Sprint(result.Request)); r.Body != "CSV checked" || r.Status != "approve" {
		t.Fatalf("result review: %+v", r)
	}
	w.ack(accepted)
	merge := w.next("developer_merge")
	if !strings.HasPrefix(merge.MergeURL, w.url+"/#git-") || w.git("rev-parse", "main") != w.base {
		t.Fatal("missing developer merge link or premature merge")
	}
	w.git("switch", "main")
	w.git("merge", "--ff-only", "feat/export")
	w.human(desk.Command{Action: "verify", Task: w.taskID, Rev: merge.Rev})
	w.watch().change(t, "task", 0, "evidence_complete")
	w.next("done")
	done := w.cli("show", w.key)
	if len(done.Parts) != 1 || done.Parts[0].State != "accepted" || done.Parts[0].Commits[w.project] != sha ||
		!slices.ContainsFunc(done.History, func(r review) bool { return r.ID == result.Request && r.Proof == sha }) {
		t.Fatalf("missing acceptance or merge proof: %+v", done)
	}
}
