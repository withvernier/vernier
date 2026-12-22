package transaction_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/jira"
)

func runC1Git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func setupRemoteC1Fixture(t *testing.T, remoteName string) (*projectFixture, string, string) {
	t.Helper()
	t.Setenv("VRN_OV_HUB_REPO", "")
	if remoteName != "" {
		t.Setenv("VRN_GIT_REMOTE", remoteName)
	} else {
		remoteName = "origin"
	}
	root := t.TempDir()
	originBare := filepath.Join(root, "origin.git")
	devClone := filepath.Join(root, "dev")
	serverMirror := filepath.Join(root, "server")

	if err := os.MkdirAll(originBare, 0o700); err != nil {
		t.Fatal(err)
	}
	runC1Git(t, originBare, "init", "--bare", "-b", "main")
	runC1Git(t, root, "clone", originBare, devClone)
	runC1Git(t, devClone, "config", "user.name", "Dev User")
	runC1Git(t, devClone, "config", "user.email", "dev@example.test")
	runC1Git(t, devClone, "commit", "--allow-empty", "-m", "init: baseline")
	runC1Git(t, devClone, "push", "-u", "origin", "main")

	runC1Git(t, root, "clone", "--origin", remoteName, originBare, serverMirror)
	runC1Git(t, serverMirror, "config", "user.name", "Server Mirror")
	runC1Git(t, serverMirror, "config", "user.email", "server@example.test")

	repo, err := gitcheck.Open(t.Context(), serverMirror, "main")
	if err != nil {
		t.Fatalf("open server mirror: %v", err)
	}
	jiraClient, err := jira.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	authRoot := filepath.Join(root, "desk")
	if err := os.MkdirAll(authRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	b := harness.NewBase(t, &pgSuite, authRoot, repo, jiraClient)
	harness.EnsureSimpleDeskProject(t, b.DB, repo)
	stateQuery = b.StateQuery
	a := &App{db: b.DB, project: b.Project, repos: b.Repos, jira: b.Jira, authRoot: b.AuthRoot, h: b}
	f := &projectFixture{
		client: newClient(a.Handler(testHost)),
		app:    a,
		git: func(args ...string) string {
			t.Helper()
			return runTestGit(t, serverMirror, args...)
		},
	}
	f.read(t)
	return f, devClone, serverMirror
}

func TestRemoteC1ServerFetchOnStartStopGateAndSubmit(t *testing.T) {
	f, devClone, serverMirror := setupRemoteC1Fixture(t, "upstream")
	repo := f.app.repos[f.app.project]

	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Topology C1 remote sync"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{
		{Text: "Part 1", Paths: []string{"reports/"}, RequiredChecks: []string{"unit"}},
		{Text: "Part 2", Paths: []string{"notes/"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	// 1. Dev advances main on origin; serverMirror does NOT have this commit yet.
	if err := os.WriteFile(filepath.Join(devClone, "README.md"), []byte("baseline\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runC1Git(t, devClone, "add", "--", "README.md")
	runC1Git(t, devClone, "commit", "-m", "chore: advance main on origin")
	runC1Git(t, devClone, "push", "origin", "main")
	newMainSHA := runC1Git(t, devClone, "rev-parse", "HEAD")

	if _, err := runReadOnlyGit(t.Context(), serverMirror, "cat-file", "-e", newMainSHA+"^{commit}"); err == nil {
		t.Fatalf("expected server mirror to lack %s before auto-fetch", newMainSHA)
	}

	// PreflightStart + start with Source:"remote" must auto-fetch newMainSHA from configured remote ("upstream").
	startCmd := Command{
		Rev:    f.Rev,
		Action: "start",
		Task:   task,
		Part:   "R1",
		Root:   "/remote/dev/worktree",
		Branch: "feat/c1-part1",
		SHA:    newMainSHA,
		Source: "remote",
		Holder: "remote-agent",
	}
	pfStart, err := f.app.transactions().PreflightAction(t.Context(), startCmd)
	if err != nil || pfStart == nil {
		t.Fatalf("PreflightStart failed: pf=%+v err=%v", pfStart, err)
	}
	startRes, err := f.app.change(transaction.WithActionPreflight(t.Context(), pfStart), startCmd)
	if err != nil || startRes.Run <= 0 {
		t.Fatalf("remote start failed: res=%+v err=%v", startRes, err)
	}
	f.read(t)

	// 2. Dev commits work locally (NOT pushed yet) and sends remote Stop-gate check-outcome.
	runC1Git(t, devClone, "switch", "-c", "feat/c1-part1")
	reportPath := filepath.Join(devClone, "reports", "c1.txt")
	if err := os.MkdirAll(filepath.Dir(reportPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(reportPath, []byte("c1-ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runC1Git(t, devClone, "add", "--", "reports/c1.txt")
	runC1Git(t, devClone, "commit", "-m", "feat: c1 report")
	workSHA := runC1Git(t, devClone, "rev-parse", "HEAD")
	workTree := runC1Git(t, devClone, "rev-parse", workSHA+"^{tree}")

	coResp, err := f.app.transactions().ExecuteRecordCheckOutcome(t.Context(), transaction.CheckOutcomeRequest{
		Rev:          f.Rev,
		Run:          startRes.Run,
		Plan:         1,
		Task:         task,
		Part:         "R1",
		Repo:         repo.Key,
		Root:         "/remote/dev/worktree",
		Branch:       "feat/c1-part1",
		SHA:          workSHA,
		TreeSHA:      workTree,
		Holder:       "remote-agent",
		RemoteClient: true,
		Checks: []transaction.CheckOutcomeItem{{
			CheckKey:    "unit",
			Passed:      true,
			ExitCode:    0,
			DurationMS:  42,
			EvidenceRef: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		}},
	})
	if err != nil || !coResp.Passed || coResp.Recorded != 1 {
		t.Fatalf("remote Stop-gate before push failed: resp=%+v err=%v", coResp, err)
	}
	f.read(t)

	// 3. Dev pushes refs/vernier/runs/<id> to origin; server mirror auto-fetches on submit.
	remoteRef := "refs/vernier/runs/" + strconv.FormatInt(startRes.Run, 10)
	runC1Git(t, devClone, "push", "origin", "+HEAD:"+remoteRef)
	if _, err := runReadOnlyGit(t.Context(), serverMirror, "rev-parse", "--verify", "--quiet", remoteRef); err == nil {
		t.Fatalf("expected server mirror to lack %s before submit fetch", remoteRef)
	}

	submitCmd := Command{
		Rev:    f.Rev,
		Action: "submit",
		Task:   task,
		Part:   "R1",
		Run:    startRes.Run,
		Root:   "/remote/dev/worktree",
		Branch: "feat/c1-part1",
		SHA:    workSHA,
		Source: "remote",
		Target: remoteRef,
		Holder: "remote-agent",
		Body:   "Verified on remote client",
	}
	pfSubmit, err := f.app.transactions().PreflightAction(t.Context(), submitCmd)
	if err != nil || pfSubmit == nil {
		t.Fatalf("PreflightSubmit failed: pf=%+v err=%v", pfSubmit, err)
	}
	subRes, err := f.app.change(transaction.WithActionPreflight(t.Context(), pfSubmit), submitCmd)
	if err != nil || subRes.Request <= 0 {
		t.Fatalf("remote submit failed: res=%+v err=%v", subRes, err)
	}
	f.read(t)

	// 4. Stale local refs/vernier/runs/<id> is re-fetched when dev updates the ref on origin.
	verifyRemoteC1StaleRefRefetch(t, f, devClone, serverMirror, task, newMainSHA)
}

func verifyRemoteC1StaleRefRefetch(t *testing.T, f *projectFixture, devClone, serverMirror, task, baseSHA string) {
	t.Helper()
	run2 := execAsActor(t, f, t.Context(), Command{
		Action: "start", Task: task, Part: "R2", Root: "/remote/dev/wt2",
		Branch: "feat/c1-part2", SHA: baseSHA, Source: "remote", Holder: "remote-agent-2",
	}).Run
	remoteRef := "refs/vernier/runs/" + strconv.FormatInt(run2, 10)

	runC1Git(t, devClone, "switch", "-c", "feat/c1-part2", baseSHA)
	notePath := filepath.Join(devClone, "notes", "a.txt")
	if err := os.MkdirAll(filepath.Dir(notePath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(notePath, []byte("draft1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runC1Git(t, devClone, "add", "--", "notes/a.txt")
	runC1Git(t, devClone, "commit", "-m", "feat: draft1")
	runC1Git(t, devClone, "push", "origin", "+HEAD:"+remoteRef)
	// Pre-populate stale ref on serverMirror pointing to draft1.
	runC1Git(t, serverMirror, "fetch", "--no-tags", "upstream", "+"+remoteRef+":"+remoteRef)

	// Dev amends commit and force-pushes updated ref to origin.
	if err := os.WriteFile(notePath, []byte("draft2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runC1Git(t, devClone, "add", "--", "notes/a.txt")
	runC1Git(t, devClone, "commit", "--amend", "-m", "feat: draft2")
	sha2 := runC1Git(t, devClone, "rev-parse", "HEAD")
	runC1Git(t, devClone, "push", "origin", "+HEAD:"+remoteRef)

	subRes := execAsActor(t, f, t.Context(), Command{
		Action: "submit", Task: task, Part: "R2", Run: run2, Root: "/remote/dev/wt2",
		Branch: "feat/c1-part2", SHA: sha2, Source: "remote", Target: remoteRef,
		Holder: "remote-agent-2", Body: "Updated commit after stale local ref",
	})
	if subRes.Request <= 0 {
		t.Fatal("expected submit request after re-fetching stale ref")
	}
}

func TestRemoteStopGateRejectsMismatchedTreeWhenCommitPresent(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Remote Stop-gate tree check"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "Work", Paths: []string{"reports/"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	head := f.git("rev-parse", "HEAD")
	runID := criticalAccept(t, &f.client, Command{
		Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: head, Holder: "agent",
	}).Run

	_, err := f.app.transactions().ExecuteRecordCheckOutcome(t.Context(), transaction.CheckOutcomeRequest{
		Rev:          f.Rev,
		Run:          runID,
		Plan:         1,
		Task:         task,
		Part:         "R1",
		Repo:         repo.Key,
		Root:         repo.Path,
		Branch:       "feat/one",
		SHA:          head,
		TreeSHA:      strings.Repeat("0", 40),
		Holder:       "agent",
		RemoteClient: true,
		Checks: []transaction.CheckOutcomeItem{{
			CheckKey:    "unit",
			Passed:      true,
			ExitCode:    0,
			EvidenceRef: "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		}},
	})
	if err == nil || !strings.Contains(err.Error(), "tree_sha") {
		t.Fatalf("expected tree_sha mismatch rejection when commit is present on server, got %v", err)
	}
}

func TestRemoteC1FetchFailureIncludesGitStderrAndBareMirrorStart(t *testing.T) {
	f, devClone, serverMirror := setupRemoteC1Fixture(t, "origin")
	repo := f.app.repos[f.app.project]
	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Remote fetch diagnostics"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{
		{Text: "Part 1", Paths: []string{"reports/"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	head := runC1Git(t, devClone, "rev-parse", "HEAD")
	runRes := execAsActor(t, f, t.Context(), Command{
		Action: "start", Task: task, Part: "R1", Root: "/remote/dev/wt-diag",
		Branch: "feat/diag", SHA: head, Source: "remote", Holder: "remote-diag",
	})
	f.read(t)

	// Point server mirror origin to a nonexistent path so git fetch fails with stderr.
	runC1Git(t, serverMirror, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing-origin.git"))
	remoteRef := "refs/vernier/runs/" + strconv.FormatInt(runRes.Run, 10)
	_, err := f.app.change(t.Context(), Command{
		Rev:    f.Rev,
		Action: "submit",
		Task:   task,
		Part:   "R1",
		Run:    runRes.Run,
		Root:   "/remote/dev/wt-diag",
		Branch: "feat/diag",
		SHA:    head,
		Source: "remote",
		Target: remoteRef,
		Holder: "remote-diag",
		Body:   "Should surface fetch stderr",
	})
	if err == nil || !strings.Contains(err.Error(), "git fetch origin") {
		t.Fatalf("expected git fetch error details with stderr, got %v", err)
	}
}

func TestRemoteC1BareMirrorAutoFetchOnStart(t *testing.T) {
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_GIT_REMOTE", "origin")

	root := t.TempDir()
	originBare := filepath.Join(root, "origin.git")
	devClone := filepath.Join(root, "dev")
	serverBare := filepath.Join(root, "server.git")

	if err := os.MkdirAll(originBare, 0o700); err != nil {
		t.Fatal(err)
	}
	runC1Git(t, originBare, "init", "--bare", "-b", "main")
	runC1Git(t, root, "clone", originBare, devClone)
	runC1Git(t, devClone, "config", "user.name", "Dev User")
	runC1Git(t, devClone, "config", "user.email", "dev@example.test")
	runC1Git(t, devClone, "commit", "--allow-empty", "-m", "init: baseline")
	runC1Git(t, devClone, "push", "-u", "origin", "main")
	runC1Git(t, root, "clone", "--bare", originBare, serverBare)

	repo := gitcheck.Repository{Key: "local-bare-c1", Path: serverBare, Branch: "main"}
	jiraClient, err := jira.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	authRoot := filepath.Join(root, "desk")
	if err := os.MkdirAll(authRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	b := harness.NewBase(t, &pgSuite, authRoot, repo, jiraClient)
	harness.EnsureSimpleDeskProject(t, b.DB, repo)
	stateQuery = b.StateQuery
	a := &App{db: b.DB, project: b.Project, repos: b.Repos, jira: b.Jira, authRoot: b.AuthRoot, h: b}
	f := &projectFixture{
		client: newClient(a.Handler(testHost)),
		app:    a,
		git: func(args ...string) string {
			t.Helper()
			return runTestGit(t, serverBare, args...)
		},
	}
	f.read(t)

	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Bare mirror C1 start"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{
		{Text: "Part 1", Paths: []string{"reports/"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	if err := os.WriteFile(filepath.Join(devClone, "README.md"), []byte("bare-c1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runC1Git(t, devClone, "add", "--", "README.md")
	runC1Git(t, devClone, "commit", "-m", "chore: advance main for bare mirror")
	runC1Git(t, devClone, "push", "origin", "main")
	newMainSHA := runC1Git(t, devClone, "rev-parse", "HEAD")

	startCmd := Command{
		Rev:    f.Rev,
		Action: "start",
		Task:   task,
		Part:   "R1",
		Root:   "/remote/dev/wt-bare",
		Branch: "feat/bare-c1",
		SHA:    newMainSHA,
		Source: "remote",
		Holder: "remote-bare",
	}
	pf, err := f.app.transactions().PreflightAction(t.Context(), startCmd)
	if err != nil || pf == nil {
		t.Fatalf("PreflightStart on bare mirror failed: pf=%+v err=%v", pf, err)
	}
	res, err := f.app.change(transaction.WithActionPreflight(t.Context(), pf), startCmd)
	if err != nil || res.Run <= 0 {
		t.Fatalf("remote start on bare mirror failed: res=%+v err=%v", res, err)
	}
	if got := runC1Git(t, serverBare, "rev-parse", "refs/heads/main"); got != newMainSHA {
		t.Fatalf("server bare refs/heads/main = %q, want %q", got, newMainSHA)
	}
}
