package agentcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestWorktreeAuditReportsVerifiedRunsAndRetention(t *testing.T) {
	root := initTestGitRepoBranch(t, "main")
	fresh := filepath.Join(t.TempDir(), "retained")
	running := filepath.Join(t.TempDir(), "running")
	for branch, path := range map[string]string{"feat/retained": fresh, "feat/running": running} {
		if _, err := runLocalGit(t.Context(), root, "worktree", "add", "-b", branch, path); err != nil {
			t.Fatal(err)
		}
	}
	// The command runs inside a linked checkout. Desk registers the main root.
	t.Chdir(running)
	match := binding{ID: 11, Root: running, Branch: "feat/running", Part: "R1", Holder: "tester"}
	stale := binding{ID: 12, Root: fresh, Branch: "feat/renamed", Part: "R1"}
	tasks := []task{
		{Number: 293, Repo: "local", Runs: []binding{match, stale}},
		{Number: 294, Repo: "other", Runs: []binding{{ID: 13, Root: fresh, Branch: "feat/retained", Part: "R1"}}},
	}

	for _, name := range []string{"available", "unavailable", "unlinked"} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/state" || r.Header.Get("X-VRN-Actor") != "agent" {
					t.Errorf("unexpected Desk call: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
					return
				}
				if name == "unavailable" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				var s state
				s.Project, s.Data.Rev, s.Data.Tasks = "local", 1, tasks
				path := root
				if name == "unlinked" {
					path = fresh
				}
				s.Repos = map[string]struct{ Path, Branch string }{"local": {Path: path, Branch: "main"}}
				_ = json.NewEncoder(w).Encode(s)
			}))
			defer server.Close()
			rep := readWorktreeAudit(t, testServerPort(t, server))
			assertWorktreeRunSource(t, rep, name)
		})
	}
}

type worktreeAuditFixtureReport struct {
	RunSource string               `json:"run_source"`
	Summary   map[string]int       `json:"summary"`
	Active    []auditWorktreeEntry `json:"active"`
	Retained  []auditWorktreeEntry `json:"merged_retained"`
	Protected []auditWorktreeEntry `json:"protected"`
}

func readWorktreeAudit(t *testing.T, port int) worktreeAuditFixtureReport {
	t.Helper()
	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn-agent", []string{"-port", strconv.Itoa(port), "worktree", "audit"}, nil, &out)
	if err != nil {
		t.Fatal(err)
	}
	var report worktreeAuditFixtureReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("invalid report %q: %v", out.String(), err)
	}
	return report
}

func assertWorktreeRunSource(t *testing.T, rep worktreeAuditFixtureReport, source string) {
	t.Helper()
	if rep.RunSource != source || rep.Summary["total"] != 2 || rep.Summary["merged_retained"] != 1 ||
		len(rep.Retained) != 1 || len(rep.Protected) != 1 {
		t.Fatalf("unexpected report for %s: %+v", source, rep)
	}
	fresh := rep.Retained[0]
	if fresh.MergeStatus != "merged" || fresh.Reason != "retention" || fresh.RetentionLeft == "" {
		t.Fatalf("missing retention details for %s: %+v", source, fresh)
	}
	if source == "available" {
		if fresh.RunStatus != "inactive" || rep.Summary["active"] != 1 || len(rep.Active) != 1 ||
			rep.Protected[0].RunStatus != "active" || len(rep.Active[0].Runs) != 1 || rep.Active[0].Runs[0].Run != 11 {
			t.Fatalf("expected only the exact Desk run: %+v", rep)
		}
	} else if fresh.RunStatus != "unknown" || rep.Protected[0].RunStatus != "unknown" || len(rep.Active) != 0 {
		t.Fatalf("expected unknown run status when no matching snapshot is available: %+v", rep)
	}
}

func TestWorktreeAuditReportsGitInspectionError(t *testing.T) {
	root := initTestGitRepoBranch(t, "main")
	tree := filepath.Join(t.TempDir(), "broken")
	if _, err := runLocalGit(t.Context(), root, "worktree", "add", "-b", "feat/broken", tree); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, ".git"), []byte("gitdir: /nonexistent/worktree\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	var out bytes.Buffer
	if err := RunAgent(t.Context(), "vrn-agent", []string{"worktree", "audit"}, nil, &out); err != nil {
		t.Fatal(err)
	}
	var rep struct {
		Attention []auditWorktreeEntry `json:"needs_attention"`
		Safe      []auditWorktreeEntry `json:"safe_to_prune"`
		Errors    []struct{ Path, Error string }
	}
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Safe) != 0 || len(rep.Attention) != 1 || rep.Attention[0].Reason != "git_error" ||
		rep.Attention[0].GitError == "" || len(rep.Errors) != 1 || rep.Errors[0].Error == "" {
		t.Fatalf("Git inspection failure must be explicit and prevent pruning: %+v", rep)
	}
}

func TestWorktreePruneProtectsActiveRunsAndFailsClosedWhenDeskUnavailable(t *testing.T) {
	t.Run("available desk protects active work_run even at stale-after=0 and prunes inactive", func(t *testing.T) {
		root := initTestGitRepoBranch(t, "main")
		wtActive := filepath.Join(t.TempDir(), "active-run")
		wtInactive := filepath.Join(t.TempDir(), "inactive-merged")
		for br, dir := range map[string]string{"feat/active-run": wtActive, "feat/inactive-merged": wtInactive} {
			if _, err := runLocalGit(t.Context(), root, "worktree", "add", "-b", br, dir); err != nil {
				t.Fatal(err)
			}
		}
		t.Chdir(root)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var s state
			s.Project, s.Data.Rev = "local", 1
			s.Repos = map[string]struct{ Path, Branch string }{"local": {Path: root, Branch: "main"}}
			s.Data.Tasks = []task{{
				Number: 339, Repo: "local",
				Runs: []binding{{ID: 99, Root: wtActive, Branch: "feat/active-run", Part: "R1", Holder: "worker"}},
			}}
			_ = json.NewEncoder(w).Encode(s)
		}))
		defer server.Close()

		// Default audit stale-after is 1h.
		var auditOut bytes.Buffer
		if err := RunAgent(t.Context(), "vrn-agent", []string{"-port", strconv.Itoa(testServerPort(t, server)), "worktree", "audit"}, nil, &auditOut); err != nil {
			t.Fatal(err)
		}
		var auditRep struct {
			StaleAfter string `json:"stale_after"`
		}
		if err := json.Unmarshal(auditOut.Bytes(), &auditRep); err != nil {
			t.Fatal(err)
		}
		if auditRep.StaleAfter != "1h0m0s" {
			t.Fatalf("default stale_after = %q, want 1h0m0s", auditRep.StaleAfter)
		}

		// Operator prune with -stale-after 0 removes wtInactive and preserves wtActive.
		c := local(testServerPort(t, server))
		res, err := c.worktreeCommand(t.Context(), []string{"prune", "-stale-after", "0"}, true)
		if err != nil {
			t.Fatalf("worktree prune: %v", err)
		}
		if res["run_source"] != "available" {
			t.Fatalf("run_source = %v, want available", res["run_source"])
		}
		if _, err := os.Stat(wtActive); err != nil {
			t.Fatalf("active work_run worktree must not be pruned: %v", err)
		}
		if _, err := os.Stat(wtInactive); !os.IsNotExist(err) {
			t.Fatalf("inactive merged_clean worktree must be pruned, stat err=%v", err)
		}
	})

	t.Run("unavailable desk fails closed on fresh worktrees and only cleans missing_dir", func(t *testing.T) {
		root := initTestGitRepoBranch(t, "main")
		wtFresh := filepath.Join(t.TempDir(), "fresh-user")
		wtMissing := filepath.Join(t.TempDir(), "missing-dir")
		for br, dir := range map[string]string{"feat/fresh-user": wtFresh, "feat/missing-dir": wtMissing} {
			if _, err := runLocalGit(t.Context(), root, "worktree", "add", "-b", br, dir); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.RemoveAll(wtMissing); err != nil {
			t.Fatal(err)
		}
		t.Chdir(root)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer server.Close()

		c := local(testServerPort(t, server))
		res, err := c.worktreeCommand(t.Context(), []string{"prune", "-stale-after", "0"}, true)
		if err != nil {
			t.Fatalf("worktree prune unavailable: %v", err)
		}
		if res["run_source"] != "unavailable" || res["stale_after"] != "72h0m0s" {
			t.Fatalf("expected unavailable fail-closed 72h floor, got run_source=%v stale_after=%v", res["run_source"], res["stale_after"])
		}
		if _, err := os.Stat(wtFresh); err != nil {
			t.Fatalf("fresh worktree younger than 72h must not be deleted when Desk unavailable: %v", err)
		}
		if branches, err := runLocalGit(t.Context(), root, "branch", "--list", "feat/missing-dir"); err != nil || branches != "" {
			t.Fatalf("missing_dir merged branch should still be cleaned, got %q err=%v", branches, err)
		}
	})
}
