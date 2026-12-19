package agentcli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"vernier/internal/hook"
)

func TestHookBindingRunSelection(t *testing.T) {
	repo := initTestGitRepoBranch(t, "feature")
	head := strings.TrimSpace(runGitCmd(t, repo, "rev-parse", "HEAD"))
	subdir := filepath.Join(repo, "src")
	if err := os.Mkdir(subdir, 0755); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	const stamp = "2026-01-02T03:04:05Z"
	run := object{
		"id": 7, "root": repo, "plan": 2, "part": "R2", "branch": "recorded", "base": "base", "holder": "owner",
		"tainted": true, "taint_source": "mail", "tainted_at": stamp, "taint_endorsed_at": stamp, "taint_endorsed_by": "reviewer",
	}
	item := object{
		"run_id": 7, "task_id": "task", "task_number": 31, "worktree_path": repo, "base_sha": "base",
		"phase": "review", "allowed_paths": []string{"src/"},
	}
	for _, k := range []string{"plan", "part", "branch", "holder", "tainted", "taint_source", "tainted_at", "taint_endorsed_at", "taint_endorsed_by"} {
		item[k] = run[k]
	}
	compact := object{
		"rev": 9, "project": "proj", "repo_root": repo,
		"bindings": []object{{"run_id": 6, "part": "R1", "worktree_path": repo}, item, {"run_id": 8, "tainted": true}},
	}
	task := object{
		"id": "task", "number": 31, "verdict": "approve",
		"parts": []object{{"key": "R2", "state": "review", "paths": []string{"src/"}}},
		"runs":  []object{{"id": 6, "part": "R1", "root": repo}, run, {"id": 8, "tainted": true}},
	}
	legacy := object{
		"project": "proj", "repos": object{"proj": object{"path": repo}},
		"data": object{"rev": 9, "tasks": []object{task}},
	}
	for _, source := range []string{"binding", "state"} {
		t.Run(source, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/hook/binding":
					if source == "state" {
						http.NotFound(w, r)
						return
					}
					_ = json.NewEncoder(w).Encode(compact)
				case "/api/state":
					_ = json.NewEncoder(w).Encode(legacy)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			cli := client{origin: srv.URL, http: srv.Client()}
			got, s, taints, readErr, runErr := cli.resolveHookRunWithTaint(t.Context(), subdir, "", "R2", "", 0)
			want := hookRunBinding{Rev: 9, TaskID: "task", TaskKey: "VRN-31", Plan: 2, Part: "R2", RunID: 7, Repo: "proj", Root: repo, Branch: "feature", HeadSHA: head, Holder: "owner"}
			if readErr != nil || runErr != nil || got == nil || *got != want {
				t.Fatalf("binding = %+v, %v, %v; want %+v", got, readErr, runErr, want)
			}
			if phase, paths := resolveRunPhaseAndPaths(s, got); phase != hook.PhaseReview || !slices.Equal(paths, []string{"src/"}) {
				t.Fatalf("phase = %s, paths = %v", phase, paths)
			}
			if v := taints[7]; !v.Tainted || v.Source != "mail" || v.TaintedAt == nil || v.EndorsedAt == nil || v.EndorsedBy != "reviewer" || !taints[8].Tainted || len(taints) != 3 {
				t.Fatalf("taints = %+v", taints)
			}
			// An explicit run selects its recorded checkout even if the given directory is unrelated.
			taskFlag := "task"
			if source == "state" {
				taskFlag = "VRN-31"
			}
			got, _, _, readErr, runErr = cli.resolveHookRunWithTaint(t.Context(), other, taskFlag, "R2", "override", 7)
			want.Root, want.Branch, want.HeadSHA, want.Holder = repo, "recorded", "base", "override"
			if readErr != nil || runErr != nil || got == nil || *got != want {
				t.Fatalf("explicit run = %+v, %v, %v; want %+v", got, readErr, runErr, want)
			}
			for _, tc := range []struct {
				dir, part string
				run       int64
			}{{other, "R2", 0}, {repo, "R1", 7}, {repo, "R2", 99}} {
				got, _, _, readErr, runErr := cli.resolveHookRunWithTaint(t.Context(), tc.dir, "", tc.part, "", tc.run)
				if got != nil || readErr != nil || runErr == nil {
					t.Fatalf("unexpected match for %+v: %+v, %v, %v", tc, got, readErr, runErr)
				}
			}
		})
	}
}

func TestHookBindingFailureDoesNotReadState(t *testing.T) {
	var stateHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/state" {
			stateHits.Add(1)
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	cli := client{origin: srv.URL, http: srv.Client()}
	got, _, _, readErr, runErr := cli.resolveHookRunWithTaint(t.Context(), "", "", "", "", 0)
	if got != nil || readErr == nil || !strings.Contains(readErr.Error(), "HTTP 403") || runErr != nil || stateHits.Load() != 0 {
		t.Fatalf("forbidden binding = %+v, %v, %v; state requests = %d", got, readErr, runErr, stateHits.Load())
	}
}
