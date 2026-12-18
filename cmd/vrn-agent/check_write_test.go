package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCheckWrite(t *testing.T) {
	dir := t.TempDir()
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	checkoutGit(t, dir, "init", "--template=", "-b", "feature")
	checkoutGit(t, dir, "commit", "--allow-empty", "-m", "init")
	head := checkoutGit(t, dir, "rev-parse", "HEAD")
	file := filepath.Join(root, "new.csv")
	item := task{
		ID: "internal", Number: 102, Repo: "local", Branch: "main", Plan: 2, Verdict: "approve", State: "results_due",
		Runs: []binding{{ID: 7, Part: "R1", Plan: 2, Root: root, Branch: "feature", Base: head}},
		Parts: []part{{Key: "R1", State: "missing", Paths: []string{"old.csv", "new.csv"}},
			{Key: "R2", State: "missing", Critical: &criticalRef{Status: "pending"}}},
	}
	var s state
	s.Project = "local"
	s.Repos = map[string]struct{ Path, Branch string }{"local": {root, "main"}}
	s.Data.Rev, s.Data.Tasks = 12, []task{item}
	const check = "check-write VRN-102 -run 7 -part R1"
	line := check + " -path old.csv -path " + file
	const approval = `{"allowed":true,"rev":12,"run":7,"part":"R1"}`
	for _, tc := range []struct {
		command string
		code    int
		reply   string
	}{
		{line, 200, approval},
		{line, 200, `{}`},
		{line, 200, approval + " trailing"},
		{line, 200, strings.Replace(approval, "true", "false", 1)},
		{line, 200, strings.Replace(approval, "12", "13", 1)},
		{line, 200, strings.Replace(approval, "7", "8", 1)},
		{line, 200, strings.Replace(approval, "R1", "R2", 1)},
		{line, 503, approval},
		{line, 409, "refused\n\x1b[31m"},
		{"start VRN-102 -rev 12 -part R1", 400, "refused\n\x1b[31m"},
		{"submit VRN-102 -rev 12 -part R1 -run 7 -sha " + head + " -body test", 409, "refused\n\x1b[31m"},
	} {
		var posts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "GET" && r.URL.Path == "/api/state" {
				json.NewEncoder(w).Encode(s)
				return
			}
			posts.Add(1)
			if tc.command == line {
				var msg struct {
					Task, Part, Repo, Branch, Root, SHA string
					Rev, Run, Plan                      int64
					Paths                               []string
				}
				if r.Method != "POST" || r.URL.Path != "/api/check-write" || json.NewDecoder(r.Body).Decode(&msg) != nil ||
					msg.Task != "internal" || msg.Rev != 12 || msg.Run != 7 || msg.Plan != 2 || msg.Part != "R1" ||
					msg.Repo != "local" || msg.Branch != "feature" || msg.Root != root || msg.SHA != head || !slices.Equal(msg.Paths, []string{"old.csv", file}) {
					t.Errorf("unexpected request %s %+v", r.URL, msg)
				}
			}
			if tc.code != 200 {
				http.Error(w, tc.reply, tc.code)
				return
			}
			fmt.Fprint(w, tc.reply)
		}))
		got, err := invoke(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"), tc.command)
		srv.Close()
		if posts.Load() != 1 {
			t.Fatalf("posts=%d: %v", posts.Load(), err)
		}
		if tc.code == 200 && tc.reply == approval {
			if err != nil || !strings.Contains(got, `"allowed":true`) {
				t.Fatal(got, err)
			}
		} else if err == nil || got != "" {
			t.Fatalf("unexpected approval %q %v", got, err)
		} else if tc.code == 400 || tc.code == 409 {
			if !strings.Contains(err.Error(), "refused") || !strings.Contains(err.Error(), "R1") || strings.ContainsAny(err.Error(), "\n\x1b") {
				t.Fatal(err)
			}
		}
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("check touched file: %v", err)
	}

	assertCheckWriteRefusesInvalidBinding(t, s, check, line, item, root)
}

func assertCheckWriteRefusesInvalidBinding(t *testing.T, s state, check, line string, item task, root string) {
	t.Helper()
	reject := func(command string) {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" {
				t.Error("unexpected check after local refusal")
			}
			json.NewEncoder(w).Encode(s)
		}))
		defer srv.Close()
		if got, err := invoke(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"), command); err == nil || got != "" {
			t.Fatalf("unexpected approval for %s: %s %v", command, got, err)
		}
	}
	reject(check)
	reject(line + " -rev 12")
	reject(strings.Replace(line, "-run 7", "-run 8", 1))
	item.Parts[0].Critical = &criticalRef{Status: "pending"}
	reject(line)
	item.Parts[0].Critical = nil
	item.Runs[0].Plan++
	reject(line)
	item.Runs[0].Plan--
	item.Runs[0].Branch = "other"
	reject(line)
	item.Runs[0].Branch = "feature"
	item.Runs[0].Root = t.TempDir()
	reject(line)
	item.Runs[0].Root = root
	item.Parts[0].Paths = nil
	reject(line)
	item.Parts[0].Paths = []string{"old.csv", "new.csv"}
	s.Data.Tasks[0].Runs = nil
	reject(line)
}
