package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

const sample = `{"project":"local","data":{"rev":12,"tasks":[
 {"number":102,"id":"u","title":"Excel","kind":"work","plan":2,"request":3,"verdict":"approve","state":"results_due",
 "parts":[{"key":"R1","source":9,"version":2,"state":"returned","request":5}],
 "history":[{"id":1,"plan":1,"decision":"approve"},{"id":3,"plan":2,"decision":"approve"},{"id":4,"plan":2,"key":"R1"},{"id":5,"plan":2,"key":"R1","decision":"return"}]},
 {"number":103,"id":"v","kind":"work","plan":1,"request":6,"state":"plan_review","history":[{"id":6,"plan":1}]}],
 "sources":[{"id":9,"body":"pinned"},{"id":10,"body":"unrelated"}],
 "letters":[{"id":21,"task":"u","private":true,"options":["secret"],"answer":"secret","body":"secret","status":"pending"},
 {"id":22,"private":false,"task":"u","status":"linked","options":["A","bad;rm"],"answer":"bad;rm"},
 {"id":23,"private":false,"task":"u","status":"accepted"},
 {"id":24,"private":false,"status":"pending"},
 {"id":25,"private":false,"options":["A","B"],"obsolete":true},
 {"id":26,"private":false,"options":["A","B"],"answer":"secret"},
 {"id":27,"task":"u","options":["secret"],"answer":"secret"}]}}`

const sampleActionability = `{"rev":12,"counts":{"mine":1,"other":1,"past":0},"items":[` +
	`{"task_id":"u","number":102,"code":"VRN-102","title":"Excel","lifecycle":"open","primary_part":"R1","group":"mine","phase":"rework","reason":"part_rework_due","owner":{"kind":"agent"}},` +
	`{"task_id":"v","number":103,"code":"VRN-103","lifecycle":"open","group":"other","phase":"review","reason":"plan_review_due","owner":{"kind":"human"}}` +
	`]}`

const sampleActionabilityPast = `{"rev":12,"counts":{"mine":1,"other":1,"past":0},"items":[]}`

func fixture(t *testing.T, post func(http.ResponseWriter, *http.Request)) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-VRN-Desk") != "1" || r.Header.Get("Origin") != "http://"+r.Host {
			t.Error("wrong headers")
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/state":
			io.WriteString(w, sample)
		case r.Method == "GET" && r.URL.Path == "/api/actionability":
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("group") == "past" {
				io.WriteString(w, sampleActionabilityPast)
			} else {
				io.WriteString(w, sampleActionability)
			}
		case post != nil && r.Method == "POST" && r.URL.Path == "/api/action":
			post(w, r)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
}

func invoke(port, line string) (string, error) {
	var out bytes.Buffer
	args := append([]string{"-port", port}, strings.Fields(line)...)
	err := run(context.Background(), args, strings.NewReader("description\n"), &out)
	return out.String(), err
}

func TestReadAndWait(t *testing.T) {
	port := fixture(t, nil)
	for _, tc := range []struct{ line, expect string }{
		{"brief", "#review-6"}, {"show VRN-102", "pinned"}, {"wait -letter 22", `"answer":"bad;rm"`},
		{"wait -letter 23", `"task":"VRN-102"`}, {"wait -letter 25", "obsolete"},
		{"wait -request 1", "obsolete"}, {"wait -request 3", "approve"}, {"wait -request 4", "obsolete"}, {"wait -request 5", "return"},
	} {
		got, e := invoke(port, tc.line)
		if e != nil || !strings.Contains(got, tc.expect) || strings.Contains(got, "secret") || strings.Contains(got, "unrelated") || strings.Contains(got, "msg-21") || strings.Contains(got, "msg-27") || strings.Contains(got, "bad;rm") && tc.line != "wait -letter 22" {
			t.Fatalf("%s: %s %v", tc.line, got, e)
		}
	}
	for _, line := range []string{"wait -request 6", "wait -letter 24"} {
		if _, e := invoke(port, line+" -timeout 50ms"); !errors.Is(e, context.DeadlineExceeded) {
			t.Fatalf("expected timeout, got %v", e)
		}
	}
}

func TestRejectBeforePost(t *testing.T) {
	port := fixture(t, nil)
	for _, line := range []string{
		"plan VRN-102 -rev 12 -path file -row text", "plan VRN-102 -rev 12 -row text -path /tmp/escape",
		"approve", "return", "verify", "merge", "answer", "take", "plan VRN-102 -row text",
		"progress VRN-102 -rev 11 -body old", "progress VRN-102 -rev 12 -reply 21 -body x", "progress VRN-103 -rev 12 -reply 22 -body x", "proposal -rev 12 -title t -body VRN-102",
		"ask VRN-102 -rev 12 -title t -body b -option a -option a",
		"submit VRN-103 -rev 12 -part R1 -body b", "submit VRN-102 -rev 12 -part R1 -body b -issue TASK-1",
		"wait -letter 21", "wait -letter 26", "wait -letter 27", "wait -request 3 -letter 22",
	} {
		if got, e := invoke(port, line); e == nil || got != "" || strings.Contains(e.Error(), "secret") {
			t.Fatalf("%s: %s %v", line, got, e)
		}
	}
}

func TestCommands(t *testing.T) {
	for _, tc := range []struct{ line, action, field string }{
		{"ask VRN-102 -rev 12 -title t -body b -option A -option B", "ask", `"options":["A","B"]`},
		{"progress VRN-102 -rev 12 -reply 22 -body x", "receive", `"id":22`},
		{"progress VRN-102 -rev 12 -body -", "receive", `"body":"description"`},
		{"proposal -rev 12 -title x -body b", "receive", `"title":"x"`},
		{"plan VRN-102 -rev 12 -row x -path dir/ -path file -row y -source 10 -path test", "plan", `"rows":[{"text":"x","source":9,"paths":["dir/","file"]},{"text":"y","source":10,"paths":["test"]}]`},
		{"plan VRN-102 -rev 12 -row x -row y -source 10", "plan", `"rows":[{"text":"x","source":9},{"text":"y","source":10}]`},
		{"submit VRN-102 -rev 12 -part R1 -body b -issue TEST-1 -jira-body draft", "submit", `"jiraBody":"draft"`},
	} {
		t.Run(tc.action, func(t *testing.T) {
			port := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				var cmd object
				if json.Unmarshal(raw, &cmd) != nil || cmd["action"] != tc.action || cmd["rev"] != float64(12) || cmd["publish"] != nil || !strings.Contains(string(raw), tc.field) || (!strings.HasPrefix(tc.line, "proposal") && cmd["task"] != "u") {
					t.Errorf("wrong payload %s", raw)
				}
				fmt.Fprint(w, `{"letter":7,"request":9,"task":"u"}`)
			})
			got, e := invoke(port, tc.line)
			want := "#msg-7"
			if tc.action == "plan" || tc.action == "submit" {
				want = "#review-9"
			}
			if e != nil || !strings.Contains(got, want) {
				t.Fatalf("%s %v", got, e)
			}
		})
	}
}

func TestNoRetryOrRedirect(t *testing.T) {
	for _, code := range []int{307, 409} {
		var count atomic.Int32
		port := fixture(t, func(w http.ResponseWriter, r *http.Request) {
			count.Add(1)
			w.Header().Set("Location", "/api/state")
			http.Error(w, "secret", code)
		})
		got, e := invoke(port, "progress VRN-102 -rev 12 -body hello")
		if e == nil || got != "" || strings.Contains(e.Error(), "secret") || count.Load() != 1 || code == 409 && !errors.Is(e, stale) || code == 307 && !strings.Contains(e.Error(), "307") {
			t.Fatalf("status %d: %s %v", code, got, e)
		}
	}
}

func TestReplacePlan(t *testing.T) {
	name := filepath.Join(t.TempDir(), "plan.md")
	if err := os.WriteFile(name, []byte("# Plan\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var posts atomic.Int32
	port := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		var cmd struct {
			Replace bool
			Impact  []string
			Spec    string
			PDF     []string
		}
		if err := json.NewDecoder(r.Body).Decode(&cmd); err != nil || !cmd.Replace || !slices.Equal(cmd.Impact, []string{"R1"}) || cmd.Spec != "# Plan\n" || !slices.Equal(cmd.PDF, []string{"one.pdf", "two.pdf"}) {
			t.Errorf("%+v %v", cmd, err)
		}
		io.WriteString(w, `{"request":18}`)
	})
	base := "plan VRN-103 -rev 12 -row New"
	for _, extra := range []string{"", " -replace -pdf ../escape.pdf", " -replace -pdf output/pdf/sub/x.pdf", " -replace -spec missing.md", " -replace -impact R2", " -replace -impact R1 -impact R1", " -replace -impact R0"} {
		if _, e := invoke(port, base+extra); e == nil {
			t.Fatal("expected rejection", extra)
		}
	}
	extra := " -replace -impact R1 -spec " + name + " -pdf one.pdf -pdf output/pdf/two.pdf"
	if got, e := invoke(port, base+extra); e != nil || !strings.Contains(got, "#review-18") {
		t.Fatalf("%s %v", got, e)
	}
	if err := os.WriteFile(name, bytes.Repeat([]byte("x"), 32769), 0600); err != nil {
		t.Fatal(err)
	}
	if _, e := invoke(port, base+extra); e == nil || posts.Load() != 1 {
		t.Fatal("oversized draft", e, posts.Load())
	}
}

func TestRunCommands(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	checkoutGit(t, dir, "init", "-b", "main", "--template=")
	checkoutGit(t, dir, "commit", "--allow-empty", "-m", "init")
	checkoutGit(t, dir, "switch", "-c", "feat/code")
	sha := checkoutGit(t, dir, "rev-parse", "HEAD")
	state := object{"project": "local", "repos": object{"local": object{"path": root, "branch": "main"}}, "data": object{"rev": 12, "tasks": []object{
		{"number": 102, "id": "t", "plan": 2, "repo": "local", "branch": "main", "state": "results_due", "verdict": "approve", "parts": []object{{"key": "R1", "state": "returned"}}, "runs": []binding{{ID: 7, Part: "R1", Plan: 2, Root: root, Branch: "feat/code", Base: sha}}}}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			json.NewEncoder(w).Encode(state)
			return
		}
		var msg struct {
			Action, Root, Task, Branch, SHA, Part string
			Run                                   int
		}
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			t.Error(err)
		}
		if msg.Task != "t" || msg.Action != "start" && msg.Run != 7 {
			t.Error(msg)
		}
		if msg.Action != "stop" && (msg.Branch != "feat/code" || msg.SHA != sha || msg.Root != root || msg.Part != "R1") {
			t.Error(msg)
		}
		fmt.Fprint(w, `{"run":7,"request":9}`)
	}))
	defer server.Close()
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")
	if out, err := invoke(port, "submit VRN-102 -rev 12 -part R1 -sha "+sha+" -body tested"); err == nil || !strings.Contains(err.Error(), "-run") || out != "" {
		t.Fatalf("submit without run: %s %v", out, err)
	}
	for _, tc := range []struct{ line, expect string }{
		{"start VRN-102 -rev 12 -part R1", `"run":7`},
		{"next VRN-102", `"resume":7`},
		{"submit VRN-102 -rev 12 -part R1 -run 7 -sha " + sha + " -body tested", `"request":9`},
		{"stop VRN-102 -rev 12 -run 7", `"run":7`},
	} {
		got, err := invoke(port, tc.line)
		if err != nil || !strings.Contains(got, tc.expect) {
			t.Fatalf("%s: %v %s", tc.line, err, got)
		}
	}
}
