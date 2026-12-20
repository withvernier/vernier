package coordination_test

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/transaction"
	"vernier/internal/desk/workspace"
	"vernier/internal/gitcheck"
)

func TestWorkspaceEditorThroughDesk(t *testing.T) {
	f, _, _ := newSupervisorFixture(t)
	task := f.createApprovedTask(t, "workspace", []string{"pkg/a.go"})
	repo := f.app.repos[f.app.project]
	head, err := repo.Head(t.Context(), "main")
	if err != nil {
		t.Fatal(err)
	}
	temp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(temp, "copy with spaces")
	branch := "feat/editor"
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo.Path
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
	}
	git("worktree", "add", "-b", branch, root, "main")
	var started transaction.Result
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{Action: "start", Task: task, Part: "R1", Root: root, Branch: branch, SHA: head, Holder: "sol", Rev: f.currentRev(t)}, &started)

	editor := filepath.Join(temp, "editor")
	if err := os.WriteFile(editor, []byte("#!/bin/sh\nprintf '%s' \"$1\" > \"$0.log\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	log := editor + ".log"
	config := filepath.Join(f.cfgDir, "workspace.yaml")
	body := fmt.Sprintf("projects:\n  %q:\n    editor: [%q]\n    preview: [/usr/bin/false]\n", f.app.project, editor)
	if err := os.WriteFile(config, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	const endpoint = "/api/workspace"
	if (Principal{Role: RoleAgent}).canAccessAPI(http.MethodPost, endpoint) {
		t.Fatal("agent can launch host programs")
	}
	meta, err := dbgen.New(f.app.db).ReviewArtifactGetRunMeta(t.Context(), started.Run)
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(strings.TrimPrefix(meta.TaskKey, "VRN-"))
	if err != nil || n < 1 {
		t.Fatal(meta, err)
	}
	var list workspace.Response
	f.mustOperatorJSON(t, http.MethodPost, endpoint, workspace.Action{Task: int32(n), Action: "list"}, &list)
	if !list.Preview || len(list.Rows) != 1 || list.Rows[0].Head != head || list.Rows[0].TargetHead != head || list.Rows[0].Run != started.Run {
		t.Fatalf("bad list: %+v", list)
	}
	req := workspace.Action{Task: int32(n), Action: "editor", Run: started.Run, Head: head, Editor: "custom"}
	bad := req
	bad.Editor = "/bin/sh"
	if rec := f.doOperator(t, http.MethodPost, endpoint, bad); rec.Code != 422 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	bad.Action = "mac"
	if rec := f.doOperator(t, http.MethodPost, endpoint, bad); rec.Code != 422 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	bad.Base = true
	if rec := f.doOperator(t, http.MethodPost, endpoint, bad); rec.Code != 409 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	bad = req
	bad.Head = strings.Repeat("0", 40)
	if rec := f.doOperator(t, http.MethodPost, endpoint, bad); rec.Code != 409 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	f.mustOperatorJSON(t, http.MethodPost, endpoint, req, &list)
	if path, err := os.ReadFile(log); err != nil || string(path) != root {
		t.Fatal(string(path), err)
	}
	git("-C", root, "switch", "-c", "other")
	if rec := f.doOperator(t, http.MethodPost, endpoint, req); rec.Code != 409 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	req.Action = "mac"
	req.Editor = "/usr/bin/open"
	if rec := f.doOperator(t, http.MethodPost, endpoint, req); rec.Code != 409 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if err := os.Chmod(config, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := coordinator.LoadWorkspaceSettings(f.cfgDir, f.app.project); err == nil {
		t.Fatal("insecure file accepted")
	}
}

func TestWorkspaceBindingRejectsMainAndMovedWorktrees(t *testing.T) {
	r := dbgen.WorkspaceRunsRow{ID: 1, Part: "R1", Branch: "feat", Root: "/repo/copy", Target: "main"}
	for _, wt := range []gitcheck.WorktreeEntry{
		{Main: true, Branch: "feat", Path: r.Root, Head: "a"},
		{Branch: "feat", Path: "/other", Head: "b"},
		{Branch: "feat", Prunable: true, Path: r.Root, Head: "c"},
	} {
		got, _ := workspace.Binding(gitcheck.Repository{Branch: "main"}, []gitcheck.WorktreeEntry{wt}, r)
		if got.Head != "" {
			t.Fatal(got)
		}
	}
}
