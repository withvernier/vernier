package transaction_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/merge"
	"vernier/internal/gitcheck"
)

func (f *projectFixture) candidateStart(t *testing.T, title string, paths ...string) Command {
	t.Helper()
	id := f.post(t, Command{Action: "create", Repo: f.app.project, Title: title}, 200)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: title, Paths: paths}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[len(f.Tasks)-1].Request}, 200)
	return Command{Task: id, Action: "start", Root: f.app.repos[f.app.project].Path, Branch: f.git("branch", "--show-current"), SHA: f.git("rev-parse", "HEAD"), Part: "R1"}
}

func (f *projectFixture) blockedCandidate(t *testing.T, c Command, want ...string) {
	t.Helper()
	c.Rev = f.Rev
	rec := postFeature(f.handler, c)
	if rec.Code != 400 {
		t.Fatalf("HTTP %d: %s", rec.Code, rec.Body)
	}
	for _, s := range want {
		if !strings.Contains(rec.Body.String(), s) {
			t.Fatalf("missing %q: %s", s, rec.Body)
		}
	}
	rev := f.Rev
	f.read(t)
	if f.Rev != rev {
		t.Fatal("rejected action changed revision")
	}
}

func TestCandidateRetryPreservesRunAndReturn(t *testing.T) {
	f := newProjectFixture(t)
	start := f.candidateStart(t, "retry")
	c := start
	c.Run = criticalAccept(t, &f.client, c).Run
	c.Action, c.Body = "submit", "tested"
	f.git("commit", "--allow-empty", "-m", "intermediate")
	stray := f.git("rev-parse", "HEAD")
	f.git("commit", "--allow-empty", "-m", "work")
	c.SHA = f.git("rev-parse", "HEAD")
	f.blockedCandidate(t, c, stray[:7], "Запуск сохранён")
	f.git("branch", "saved")
	f.git("switch", "-C", c.Branch, start.SHA)
	f.git("commit", "--allow-empty", "-m", "complete")
	c.SHA = f.git("rev-parse", "HEAD")
	f.post(t, c, 200)
	f.post(t, Command{Action: "return", ID: f.Tasks[0].Parts[0].Request, Body: "Исправить"}, 200)
	start.SHA = c.SHA
	f.blockedCandidate(t, start, c.SHA[:7], "на новой ветке")
	f.git("switch", "-c", "retry", "main")
	start.Branch, start.SHA = "retry", f.git("rev-parse", "HEAD")
	if criticalAccept(t, &f.client, start).Run == 0 || f.git("rev-parse", "feat/one") != c.SHA {
		t.Fatal("lost old result")
	}
}

func TestCandidateScopeUntilMerge(t *testing.T) {
	f := newProjectFixture(t)
	const bundle = "internal/desk/ui/app.js"
	c := f.candidateStart(t, "first", "web/src/", bundle)
	c.Run = criticalAccept(t, &f.client, c).Run
	f.git("commit", "--allow-empty", "-m", "first")
	c.Action, c.Body, c.SHA = "submit", "tested", f.git("rev-parse", "HEAD")
	f.post(t, c, 200)
	req := f.Tasks[0].Parts[0].Request
	f.git("switch", "-c", "parallel", "main")
	other := f.candidateStart(t, "second", "web/src/a.ts", bundle)
	f.blockedCandidate(t, other, "VRN-", "R1", "web/src/a.ts", "файлы сборки")
	f.post(t, Command{Action: "approve", ID: req}, 200)
	f.blockedCandidate(t, other, "web/src/a.ts")
	generated := f.candidateStart(t, "bundle", "web/new/", bundle)
	f.blockedCandidate(t, generated, "файлы сборки", bundle)
	independent := f.candidateStart(t, "independent", "server/")
	independent.Run = criticalAccept(t, &f.client, independent).Run
	independent.Action = "stop"
	f.post(t, independent, 200)
	f.git("switch", "-c", "dependent", c.SHA)
	other.Branch, other.SHA = "dependent", c.SHA
	if criticalAccept(t, &f.client, other).Run == 0 {
		t.Fatal("approved base blocked")
	}
}

func TestCandidateAcceptedCommitUsesActualDiff(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	// Task 1 declares broad directory internal/desk/, but only edits internal/desk/foo.go.
	c := f.candidateStart(t, "broad-dir", "internal/desk/")
	c.Run = criticalAccept(t, &f.client, c).Run
	fooPath := filepath.Join(repo.Path, "internal", "desk", "foo.go")
	if err := os.MkdirAll(filepath.Dir(fooPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fooPath, []byte("package desk\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "--", "internal/desk/foo.go")
	f.git("commit", "-m", "touch only foo.go")
	c.Action, c.Body, c.SHA = "submit", "tested", f.git("rev-parse", "HEAD")
	f.post(t, c, 200)
	reqID := f.Tasks[0].Parts[0].Request

	f.git("switch", "-c", "parallel-diff", "main")
	// While Task 1 is in review, full declared paths MUST still block a sibling file in internal/desk/.
	sibling := f.candidateStart(t, "sibling-bar", "internal/desk/bar.go")
	f.blockedCandidate(t, sibling, "internal/desk/bar.go")

	// Approve Task 1 (now state == "accepted", still unmerged in main).
	f.post(t, Command{Action: "approve", ID: reqID}, 200)

	// Sibling file bar.go was NOT modified by the accepted commit -> allowed!
	siblingRun := criticalAccept(t, &f.client, sibling).Run
	if siblingRun == 0 {
		t.Fatal("expected non-overlapping sibling file in broad dir to be allowed after accept")
	}
	f.post(t, Command{Action: "stop", Task: sibling.Task, Run: siblingRun}, 200)

	// Actually modified file foo.go MUST still be blocked!
	sameFile := f.candidateStart(t, "same-foo", "internal/desk/foo.go")
	f.blockedCandidate(t, sameFile, "internal/desk/foo.go")

	// Broad directory internal/desk/ covers modified foo.go -> MUST still be blocked!
	broadAgain := f.candidateStart(t, "broad-again", "internal/desk/")
	f.blockedCandidate(t, broadAgain, "internal/desk/foo.go")

	// Fail-closed: invalid or missing commit SHA falls back to declared paths.
	declared := []string{"internal/desk/"}
	got := merge.AcceptedCommitPaths(t.Context(), repo, f.git("rev-parse", "main"), "0000000000000000000000000000000000000000", declared)
	if !slices.Equal(got, declared) {
		t.Fatalf("expected fail-closed fallback %v, got %v", declared, got)
	}
	badRepo := gitcheck.Repository{Path: filepath.Join(t.TempDir(), "nonexistent")}
	gotBad := merge.AcceptedCommitPaths(t.Context(), badRepo, f.git("rev-parse", "main"), c.SHA, declared)
	if !slices.Equal(gotBad, declared) {
		t.Fatalf("expected fail-closed fallback on git error %v, got %v", declared, gotBad)
	}
}

func TestCandidateSubmitUsesActualCommitDiff(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	// Fail if the fixture accidentally relies on Git inferring the author's identity.
	f.git("config", "--local", "user.useConfigOnly", "true")
	const shared = "web/openapi.json"

	// Configure web/openapi.json as a valid derived path on main so parallel runs may share it in their plans.
	f.git("switch", "main")
	writeFiles := func(dir string, files map[string]string) {
		t.Helper()
		for rel, content := range files {
			full := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	derivedSetup := map[string]string{
		".vernier/policy.yaml":          "version: 1\nderived_paths:\n  - paths:\n      - \"web/openapi.json\"\n      - \"web/src/api/generated/\"\n    regen: \"make generate-api\"\n",
		"Makefile":                      "generate-api:\n\tgo run scripts/gen_openapi.go && bunx orval --config web/orval.config.ts\n",
		"go.mod":                        "module demo\n",
		"go.sum":                        "\n",
		"scripts/gen_openapi.go":        "package main\n",
		"web/bun.lock":                  "{}\n",
		"web/orval.config.ts":           "export default {};\n",
		"web/package.json":              "{}\n",
		shared:                          `{"openapi":"3.1.0"}`,
		"web/src/api/generated/desk.ts": "/**\n * Generated by orval \n */\nexport {};\n",
	}
	writeFiles(repo.Path, derivedSetup)
	f.git("add", "-A")
	f.git("commit", "-m", "add derived path policy")

	wtBase, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	startWorktree := func(title, branch, holder string, paths ...string) (Command, string) {
		t.Helper()
		wt := filepath.Join(wtBase, branch)
		f.git("worktree", "add", "-b", branch, wt, "main")
		t.Cleanup(func() { _, _ = runReadOnlyGit(t.Context(), repo.Path, "worktree", "remove", "--force", wt) })
		cmd := f.candidateStart(t, title, paths...)
		cmd.Root = wt
		cmd.Branch = branch
		cmd.Holder = holder
		cmd.SHA = strings.TrimSpace(mustGitDir(t, wt, "rev-parse", "HEAD"))
		cmd.Run = criticalAccept(t, &f.client, cmd).Run
		return cmd, wt
	}
	writeAndCommit := func(wt, msg string, files map[string]string) string {
		t.Helper()
		writeFiles(wt, files)
		for rel := range files {
			gitIn(t, wt, "add", "--", rel)
		}
		gitIn(t, wt, "commit", "-m", msg)
		return strings.TrimSpace(mustGitDir(t, wt, "rev-parse", "HEAD"))
	}

	taskA, wtA := startWorktree("task-a", "feat-a", "agent-a", "internal/desk/a.go", shared)
	taskB, wtB := startWorktree("task-b", "feat-b", "agent-b", "internal/desk/b.go", shared)
	taskC, wtC := startWorktree("task-c", "feat-c", "agent-c", "internal/desk/c.go", shared)
	taskD, wtD := startWorktree("task-d", "feat-d", "agent-d", "internal/desk/d.go", shared)
	taskE, wtE := startWorktree("task-e", "feat-e", "agent-e", "internal/desk/e.go", shared)

	// Task A edits and submits both a.go and shared web/openapi.json -> enters review.
	taskA.Action, taskA.Body = "submit", "tested"
	taskA.SHA = writeAndCommit(wtA, "task A edits shared", map[string]string{
		"internal/desk/a.go": "package desk\n",
		shared:               `{"openapi":"3.1.0","info":{"title":"A"}}`,
	})
	f.post(t, taskA, 200)
	reqA := f.Tasks[0].Parts[0].Request

	// With a valid derived_paths policy on main, derived-only overlap on submit is allowed.
	taskE.Action, taskE.Body = "submit", "tested"
	taskE.SHA = writeAndCommit(wtE, "task E edits derived shared", map[string]string{
		"internal/desk/e.go": "package desk\n",
		shared:               `{"openapi":"3.1.0","info":{"title":"E"}}`,
	})
	f.post(t, taskE, 200)
	reqE := f.Tasks[4].Parts[0].Request

	// Remove derived_paths policy on main (fail-closed) so submit enforces actual diff overlap on shared.
	f.git("rm", "--", ".vernier/policy.yaml")
	f.git("commit", "-m", "remove derived path policy")

	// Task B declared shared web/openapi.json, but ONLY edited b.go -> submit succeeds without false collision.
	taskB.Action, taskB.Body = "submit", "tested"
	taskB.SHA = writeAndCommit(wtB, "task B touches only b.go", map[string]string{
		"internal/desk/b.go": "package desk\n",
	})
	f.post(t, taskB, 200)

	// Task C actually edited shared web/openapi.json -> submit MUST still be blocked while Task A is in review.
	taskC.Action, taskC.Body = "submit", "tested"
	taskC.SHA = writeAndCommit(wtC, "task C edits shared", map[string]string{
		"internal/desk/c.go": "package desk\n",
		shared:               `{"openapi":"3.1.0","info":{"title":"C"}}`,
	})
	f.blockedCandidate(t, taskC, shared)

	// Approve Task A and Task E (state == "accepted") -> Task C is STILL blocked because commits touch shared.
	f.post(t, Command{Action: "approve", ID: reqA}, 200)
	f.post(t, Command{Action: "approve", ID: reqE}, 200)
	f.blockedCandidate(t, taskC, shared)

	// Task D declared shared web/openapi.json, but ONLY edited d.go -> submit succeeds against accepted Task A.
	taskD.Action, taskD.Body = "submit", "tested"
	taskD.SHA = writeAndCommit(wtD, "task D touches only d.go", map[string]string{
		"internal/desk/d.go": "package desk\n",
	})
	f.post(t, taskD, 200)
}

func mustGitDir(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := runReadOnlyGit(t.Context(), dir, args...)
	if err != nil {
		t.Fatalf("git %v in %s: %v", args, dir, err)
	}
	return out
}

func TestOverlapReasonCompactsDerivedArtifacts(t *testing.T) {
	t.Parallel()

	// 1. Many Orval generated files + OpenAPI + normal source file -> compact directory summary.
	paths := []string{
		"internal/desk/candidate.go",
		"web/openapi.json",
		"web/src/api/generated/desk.ts",
	}
	for i := 1; i <= 15; i++ {
		paths = append(paths, fmt.Sprintf("web/src/api/generated/model/item%02d.ts", i))
	}
	got := merge.OverlapReason(paths)
	if !strings.Contains(got, "Общие пути: internal/desk/candidate.go.") {
		t.Fatalf("expected normal source path in reason, got %q", got)
	}
	if !strings.Contains(got, "web/src/api/generated/ (16 файлов)") {
		t.Fatalf("expected compact generated dir summary, got %q", got)
	}
	if !strings.Contains(got, "web/openapi.json") {
		t.Fatalf("expected openapi.json in build outputs, got %q", got)
	}
	if strings.Contains(got, "item01.ts") || strings.Contains(got, "item15.ts") {
		t.Fatalf("expected individual generated files to be collapsed, got %q", got)
	}

	// 2. dist/ and dbgen/ artifact directories + long list of *.pb.go generated files.
	multi := []string{
		"internal/desk/ui/dist/app.js",
		"internal/desk/ui/dist/style.css",
		"internal/desk/ui/dist/index.html",
		"internal/desk/dbgen/queries.sql.go",
		"internal/desk/dbgen/models.go",
		"api/v1/a.pb.go",
		"api/v1/b.pb.go",
		"api/v1/c.pb.go",
		"api/v1/d.pb.go",
	}
	gotMulti := merge.OverlapReason(multi)
	for _, want := range []string{
		"Общие файлы сборки:",
		"internal/desk/ui/dist/ (3 файла)",
		"internal/desk/dbgen/ (2 файла)",
		"api/v1/ (4 файла)",
	} {
		if !strings.Contains(gotMulti, want) {
			t.Fatalf("expected %q in %q", want, gotMulti)
		}
	}
	if strings.Contains(gotMulti, "Общие пути:") {
		t.Fatalf("did not expect normal paths section for pure artifacts: %q", gotMulti)
	}
}
