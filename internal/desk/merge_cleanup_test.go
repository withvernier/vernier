package desk

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"vernier/internal/gitcheck"
)

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{
		"-C", dir,
		"-c", "user.name=test",
		"-c", "user.email=test@example.invalid",
		"-c", "core.hooksPath=/dev/null",
	}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func initCleanupRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	runTestGit(t, repo, "init", "-b", "main", "--template=")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("base\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repo, "add", "README.md")
	runTestGit(t, repo, "commit", "-m", "init")
	return repo
}

func testCleanupPin(t *testing.T, repo, source string) gitcheck.WorktreeEntry {
	t.Helper()
	sha := runTestGit(t, repo, "rev-parse", "refs/heads/"+source)
	return captureCleanupPins(t.Context(), repo).forSource(source, sha, "")
}

func cleanupMergedWorktree(ctx context.Context, repo, source, target string) (string, string, string) {
	sha, _ := (gitcheck.Repository{Path: repo}).Head(ctx, source)
	pin := captureCleanupPins(ctx, repo).forSource(source, sha, "")
	return cleanupMergedWorktreesWithProtected(ctx, repo, source, target, nil, nil, pin)
}

func TestMergeCleanupUnitGuardsAndBehavior(t *testing.T) {
	t.Run("removes clean linked worktree and merged branch", func(t *testing.T) {
		repo := initCleanupRepo(t)
		wt := filepath.Join(t.TempDir(), "wt-clean")
		runTestGit(t, repo, "worktree", "add", "-b", "feat/clean", wt, "main")
		if err := os.WriteFile(filepath.Join(wt, "feature.txt"), []byte("done\n"), 0600); err != nil {
			t.Fatal(err)
		}
		runTestGit(t, wt, "add", "feature.txt")
		runTestGit(t, wt, "commit", "-m", "feat: clean")
		runTestGit(t, repo, "merge", "--ff-only", "feat/clean")

		cleanedWT, cleanedBranch, warn := cleanupMergedWorktree(t.Context(), repo, "feat/clean", "main")
		if warn != "" {
			t.Fatalf("unexpected cleanup warning: %q", warn)
		}
		if canonicalCleanupPath(cleanedWT) != canonicalCleanupPath(wt) {
			t.Fatalf("cleanedWT=%q, want %q", cleanedWT, wt)
		}
		if cleanedBranch != "feat/clean" {
			t.Fatalf("cleanedBranch=%q, want feat/clean", cleanedBranch)
		}
		if _, err := os.Stat(wt); !os.IsNotExist(err) {
			t.Fatalf("expected linked worktree %s to be removed, stat err=%v", wt, err)
		}
		if branches := runTestGit(t, repo, "branch", "--list", "feat/clean"); branches != "" {
			t.Fatalf("expected branch feat/clean to be deleted, got %q", branches)
		}
		if _, err := os.Stat(filepath.Join(repo, "README.md")); err != nil {
			t.Fatalf("main repo checkout must remain intact: %v", err)
		}
	})

	t.Run("preserves dirty linked worktree and reports warning", func(t *testing.T) {
		repo := initCleanupRepo(t)
		wt := filepath.Join(t.TempDir(), "wt-dirty")
		runTestGit(t, repo, "worktree", "add", "-b", "feat/dirty", wt, "main")
		if err := os.WriteFile(filepath.Join(wt, "done.txt"), []byte("merged\n"), 0600); err != nil {
			t.Fatal(err)
		}
		runTestGit(t, wt, "add", "done.txt")
		runTestGit(t, wt, "commit", "-m", "feat: dirty")
		runTestGit(t, repo, "merge", "--ff-only", "feat/dirty")

		dirtyFile := filepath.Join(wt, "uncommitted.txt")
		if err := os.WriteFile(dirtyFile, []byte("keep me\n"), 0600); err != nil {
			t.Fatal(err)
		}

		cleanedWT, cleanedBranch, warn := cleanupMergedWorktree(t.Context(), repo, "feat/dirty", "main")
		if cleanedWT != "" || cleanedBranch != "" || warn == "" {
			t.Fatalf("expected warning without deletion for dirty worktree, got wt=%q branch=%q warn=%q", cleanedWT, cleanedBranch, warn)
		}
		data, err := os.ReadFile(dirtyFile)
		if err != nil || string(data) != "keep me\n" {
			t.Fatalf("dirty file must be preserved, err=%v data=%q", err, data)
		}
		if branches := runTestGit(t, repo, "branch", "--list", "feat/dirty"); !strings.Contains(branches, "feat/dirty") {
			t.Fatalf("branch feat/dirty should remain intact when worktree is dirty, got %q", branches)
		}
	})

	t.Run("never force-deletes unmerged branch", func(t *testing.T) {
		repo := initCleanupRepo(t)
		runTestGit(t, repo, "branch", "feat/unmerged")
		wt := filepath.Join(t.TempDir(), "wt-unmerged")
		runTestGit(t, repo, "worktree", "add", wt, "feat/unmerged")
		if err := os.WriteFile(filepath.Join(wt, "wip.txt"), []byte("unmerged\n"), 0600); err != nil {
			t.Fatal(err)
		}
		runTestGit(t, wt, "add", "wip.txt")
		runTestGit(t, wt, "commit", "-m", "wip unmerged")

		_, cleanedBranch, warn := cleanupMergedWorktree(t.Context(), repo, "feat/unmerged", "main")
		if cleanedBranch != "" || warn == "" {
			t.Fatalf("expected refusal to delete unmerged branch, got branch=%q warn=%q", cleanedBranch, warn)
		}
		if branches := runTestGit(t, repo, "branch", "--list", "feat/unmerged"); !strings.Contains(branches, "feat/unmerged") {
			t.Fatalf("unmerged branch must never be deleted: %q", branches)
		}
	})

	t.Run("never touches main master target or main checkout", func(t *testing.T) {
		repo := initCleanupRepo(t)
		for _, tc := range [][2]string{
			{"", "main"},
			{"main", "main"},
			{"main", "release"},
			{"master", "release"},
			{"release", "release"},
			{"-D", "main"},
		} {
			wt, br, warn := cleanupMergedWorktree(t.Context(), repo, tc[0], tc[1])
			if wt != "" || br != "" || warn != "" {
				t.Fatalf("protected branch %v should be no-op, got wt=%q br=%q warn=%q", tc, wt, br, warn)
			}
		}

		// When sourceBranch is checked out in the main repository itself, main repo must never be removed.
		runTestGit(t, repo, "switch", "-c", "feat/in-main")
		wt, br, warn := cleanupMergedWorktree(t.Context(), repo, "feat/in-main", "main")
		if wt != "" || br != "" || warn == "" {
			t.Fatalf("expected warning and no worktree removal when checked out in main repo, got wt=%q br=%q warn=%q", wt, br, warn)
		}
		if _, err := os.Stat(filepath.Join(repo, "README.md")); err != nil {
			t.Fatalf("main repo checkout was unexpectedly modified: %v", err)
		}
	})
}

func TestMergeCleanupEndToEndL4(t *testing.T) {
	t.Run("l4 merge with cleanup_worktree removes clean linked worktree and branch", func(t *testing.T) {
		t.Setenv("VRN_OV_HUB_REPO", "")
		a := featureProject(t, "")
		repo := a.repos[a.project]
		runTestGit(t, repo.Path, "commit", "--allow-empty", "-m", "test: baseline")

		wtDir := filepath.Join(canonicalCleanupPath(t.TempDir()), "wt-r1")
		runTestGit(t, repo.Path, "worktree", "add", "-b", "feat/cleanup-ok", wtDir, "main")

		f := &mergeFixture{
			client: client{handler: a.Handler(testHost)},
			app:    a,
			git:    func(args ...string) string { return runTestGit(t, repo.Path, args...) },
		}
		f.read(t)

		taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Cleanup ok"}, 200)
		f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{{Text: "Cleanup ok"}}}, 200)
		cur := func() card { return f.Tasks[len(f.Tasks)-1] }
		f.post(t, Command{Action: "approve", ID: cur().Request}, 200)

		startCmd := Command{
			Rev:    f.Rev,
			Action: "start",
			Task:   taskID,
			Part:   "R1",
			Root:   wtDir,
			Branch: "feat/cleanup-ok",
			SHA:    runTestGit(t, wtDir, "rev-parse", "HEAD"),
		}
		runID := acceptedAction(t, postFeature(f.handler, startCmd)).Run
		f.read(t)

		runTestGit(t, wtDir, "commit", "--allow-empty", "-m", "test: linked worktree commit")
		sha := runTestGit(t, wtDir, "rev-parse", "HEAD")

		f.post(t, Command{
			Action: "submit",
			Task:   taskID,
			Part:   "R1",
			Root:   wtDir,
			Branch: "feat/cleanup-ok",
			Run:    runID,
			SHA:    sha,
			Body:   "verified",
		}, 200)
		f.post(t, Command{Action: "approve", ID: cur().Parts[0].Request}, 200)

		rec := f.merge(t, map[string]any{
			"rev":              f.Rev,
			"repo":             repo.Key,
			"source":           "feat/cleanup-ok",
			"target":           "main",
			"sha":              sha,
			"targetHead":       runTestGit(t, repo.Path, "rev-parse", "main"),
			"updateCheckout":   true,
			"confirm_l4":       true,
			"cleanup_worktree": true,
		})
		if rec.Code != 200 {
			t.Fatalf("merge HTTP %d: %s", rec.Code, rec.Body.String())
		}
		var resp mergeResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if !resp.Merged || !resp.Verified {
			t.Fatalf("expected merged+verified response, got %+v", resp)
		}
		if canonicalCleanupPath(resp.CleanedWorktree) != canonicalCleanupPath(wtDir) {
			t.Fatalf("cleaned_worktree=%q, want %q", resp.CleanedWorktree, wtDir)
		}
		if resp.CleanedBranch != "feat/cleanup-ok" || resp.CleanupWarning != "" {
			t.Fatalf("unexpected cleanup response: %+v", resp)
		}
		if _, err := os.Stat(wtDir); !os.IsNotExist(err) {
			t.Fatalf("expected worktree %s removed, stat err=%v", wtDir, err)
		}
		if br := runTestGit(t, repo.Path, "branch", "--list", "feat/cleanup-ok"); br != "" {
			t.Fatalf("expected branch removed, got %q", br)
		}
	})

	assertL4KeepsDirtyLinkedWorktree(t)
}

func assertL4KeepsDirtyLinkedWorktree(t *testing.T) {
	t.Helper()
	t.Run("l4 merge succeeds with warning when linked worktree is dirty", func(t *testing.T) {
		t.Setenv("VRN_OV_HUB_REPO", "")
		a := featureProject(t, "")
		repo := a.repos[a.project]
		runTestGit(t, repo.Path, "commit", "--allow-empty", "-m", "test: baseline")

		wtDir := filepath.Join(canonicalCleanupPath(t.TempDir()), "wt-dirty-l4")
		runTestGit(t, repo.Path, "worktree", "add", "-b", "feat/cleanup-dirty", wtDir, "main")

		f := &mergeFixture{
			client: client{handler: a.Handler(testHost)},
			app:    a,
			git:    func(args ...string) string { return runTestGit(t, repo.Path, args...) },
		}
		f.read(t)

		taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Cleanup dirty"}, 200)
		f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{{Text: "Cleanup dirty"}}}, 200)
		cur := func() card { return f.Tasks[len(f.Tasks)-1] }
		f.post(t, Command{Action: "approve", ID: cur().Request}, 200)

		startCmd := Command{
			Rev:    f.Rev,
			Action: "start",
			Task:   taskID,
			Part:   "R1",
			Root:   wtDir,
			Branch: "feat/cleanup-dirty",
			SHA:    runTestGit(t, wtDir, "rev-parse", "HEAD"),
		}
		runID := acceptedAction(t, postFeature(f.handler, startCmd)).Run
		f.read(t)

		runTestGit(t, wtDir, "commit", "--allow-empty", "-m", "test: linked commit before dirty")
		sha := runTestGit(t, wtDir, "rev-parse", "HEAD")

		f.post(t, Command{
			Action: "submit",
			Task:   taskID,
			Part:   "R1",
			Root:   wtDir,
			Branch: "feat/cleanup-dirty",
			Run:    runID,
			SHA:    sha,
			Body:   "verified",
		}, 200)
		f.post(t, Command{Action: "approve", ID: cur().Parts[0].Request}, 200)

		dirtyNote := filepath.Join(wtDir, "local-notes.txt")
		if err := os.WriteFile(dirtyNote, []byte("unsaved\n"), 0600); err != nil {
			t.Fatal(err)
		}

		rec := f.merge(t, map[string]any{
			"rev":              f.Rev,
			"repo":             repo.Key,
			"source":           "feat/cleanup-dirty",
			"target":           "main",
			"sha":              sha,
			"targetHead":       runTestGit(t, repo.Path, "rev-parse", "main"),
			"updateCheckout":   true,
			"confirm_l4":       true,
			"cleanup_worktree": true,
		})
		if rec.Code != 200 {
			t.Fatalf("dirty cleanup must not fail merge, got HTTP %d: %s", rec.Code, rec.Body.String())
		}
		var resp mergeResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if !resp.Merged || !resp.Verified || resp.CleanupWarning == "" || resp.CleanedWorktree != "" {
			t.Fatalf("expected merged+verified with cleanup warning, got %+v", resp)
		}
		if _, err := os.Stat(dirtyNote); err != nil {
			t.Fatalf("dirty file must remain intact: %v", err)
		}
	})
}

func TestIntegrationProofCacheMultiTreeAndSingleflight(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	logPath := filepath.Join(t.TempDir(), "runs")
	t.Setenv("VRN_TEST_RUN_LOG", logPath)

	commitFile := func(name, body string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo.Path, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		f.git("add", name)
		f.git("commit", "-m", "add "+name)
		return f.git("rev-parse", "HEAD")
	}
	sha1 := commitFile("one.txt", "1\n")
	sha2 := commitFile("two.txt", "2\n")

	suite := mergeSuite{
		id:       "multi-tree-sf-" + t.Name(),
		commands: []string{`sleep 0.05 && echo run >> "$VRN_TEST_RUN_LOG"`},
	}

	// Concurrent calls on the same tree must coalesce via singleflight into one eval run.
	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i := range errs {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = suite.run(repo)(t.Context(), sha1)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("call %d failed: %v", i, err)
		}
	}

	// Evaluate a second distinct tree, then re-check the first tree — must hit multi-entry cache.
	if _, err := suite.run(repo)(t.Context(), sha2); err != nil {
		t.Fatalf("sha2 failed: %v", err)
	}
	if _, err := suite.run(repo)(t.Context(), sha1); err != nil {
		t.Fatalf("sha1 cached recheck failed: %v", err)
	}

	body, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(string(body)), "\n"); len(lines) != 2 {
		t.Fatalf("expected exactly 2 eval runs (1 coalesced sha1 + 1 sha2), got %d: %q", len(lines), body)
	}
}

func TestMergeCleanupProtectsActiveWorkRunAndCleansChain(t *testing.T) {
	t.Run("only the selected branch is eligible for cleanup", func(t *testing.T) {
		repo := initCleanupRepo(t)
		wtR1 := filepath.Join(t.TempDir(), "wt-r1")
		wtR2 := filepath.Join(t.TempDir(), "wt-r2")
		wtActive := filepath.Join(t.TempDir(), "wt-active")
		wtDirty := filepath.Join(t.TempDir(), "wt-dirty")

		runTestGit(t, repo, "worktree", "add", "-b", "feat/r1", wtR1, "main")
		if err := os.WriteFile(filepath.Join(wtR1, "r1.txt"), []byte("r1\n"), 0600); err != nil {
			t.Fatal(err)
		}
		runTestGit(t, wtR1, "add", "r1.txt")
		runTestGit(t, wtR1, "commit", "-m", "feat: r1")

		runTestGit(t, repo, "worktree", "add", "-b", "feat/r2", wtR2, "feat/r1")
		if err := os.WriteFile(filepath.Join(wtR2, "r2.txt"), []byte("r2\n"), 0600); err != nil {
			t.Fatal(err)
		}
		runTestGit(t, wtR2, "add", "r2.txt")
		runTestGit(t, wtR2, "commit", "-m", "feat: r2")
		runTestGit(t, repo, "merge", "--ff-only", "feat/r2")

		runTestGit(t, repo, "worktree", "add", "-b", "feat/active", wtActive, "main")
		runTestGit(t, repo, "worktree", "add", "-b", "feat/dirty-sib", wtDirty, "main")
		if err := os.WriteFile(filepath.Join(wtDirty, "wip.txt"), []byte("wip\n"), 0600); err != nil {
			t.Fatal(err)
		}

		// Protected branch/path refuses direct cleanup.
		wt, br, warn := cleanupMergedWorktreesWithProtected(
			t.Context(), repo, "feat/active", "main",
			map[string]bool{wtActive: true}, map[string]bool{"feat/active": true}, testCleanupPin(t, repo, "feat/active"),
		)
		if wt != "" || br != "" || warn == "" {
			t.Fatalf("expected active work_run refused, got wt=%q br=%q warn=%q", wt, br, warn)
		}

		// Even an ancestor of the selected source is not an explicit cleanup target.
		cleanedWT, cleanedBr, warn := cleanupMergedWorktreesWithProtected(
			t.Context(), repo, "feat/r2", "main",
			map[string]bool{wtActive: true}, map[string]bool{"feat/active": true}, testCleanupPin(t, repo, "feat/r2"),
		)
		if warn != "" || canonicalCleanupPath(cleanedWT) != canonicalCleanupPath(wtR2) || cleanedBr != "feat/r2" {
			t.Fatalf("unexpected chain cleanup: wt=%q br=%q warn=%q", cleanedWT, cleanedBr, warn)
		}
		if _, err := os.Stat(wtR2); !os.IsNotExist(err) {
			t.Fatalf("expected selected worktree %s removed, stat err=%v", wtR2, err)
		}
		if brList := runTestGit(t, repo, "branch", "--list", "feat/r2"); brList != "" {
			t.Fatalf("expected selected branch deleted, got %q", brList)
		}
		if got := runTestGit(t, repo, "branch", "--list", "feat/r1"); !strings.Contains(got, "feat/r1") {
			t.Fatal("unselected ancestor branch removed")
		}
		for _, kept := range []string{wtR1, wtActive, wtDirty} {
			if _, err := os.Stat(kept); err != nil {
				t.Fatalf("protected/dirty worktree %s must remain intact: %v", kept, err)
			}
		}
	})

	t.Run("app cleanup checks active work_run in DB and fails closed without DB", func(t *testing.T) {
		t.Setenv("VRN_OV_HUB_REPO", "")
		a := featureProject(t, "")
		repo := a.repos[a.project]
		runTestGit(t, repo.Path, "commit", "--allow-empty", "-m", "test: base")

		wtActive := filepath.Join(canonicalCleanupPath(t.TempDir()), "wt-db-active")
		wtMerged := filepath.Join(canonicalCleanupPath(t.TempDir()), "wt-db-merged")
		runTestGit(t, repo.Path, "worktree", "add", "-b", "feat/db-merged", wtMerged, "main")
		runTestGit(t, wtMerged, "commit", "--allow-empty", "-m", "test: merged")
		runTestGit(t, repo.Path, "merge", "--ff-only", "feat/db-merged")
		runTestGit(t, repo.Path, "worktree", "add", "-b", "feat/db-active", wtActive, "main")

		f := &mergeFixture{
			client: client{handler: a.Handler(testHost)},
			app:    a,
			git:    func(args ...string) string { return runTestGit(t, repo.Path, args...) },
		}
		f.read(t)
		taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Active run protection"}, 200)
		f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{{Text: "Protect active"}}}, 200)
		cur := func() card { return f.Tasks[len(f.Tasks)-1] }
		f.post(t, Command{Action: "approve", ID: cur().Request}, 200)
		_ = acceptedAction(t, postFeature(f.handler, Command{
			Rev: f.Rev, Action: "start", Task: taskID, Part: "R1",
			Root: wtActive, Branch: "feat/db-active", SHA: runTestGit(t, wtActive, "rev-parse", "HEAD"),
		}))

		// Direct cleanup of active work_run branch is refused.
		wt, br, warn := a.cleanupMergedWorktree(t.Context(), repo.Path, "feat/db-active", "main", testCleanupPin(t, repo.Path, "feat/db-active"))
		if wt != "" || br != "" || warn == "" {
			t.Fatalf("expected active work_run cleanup blocked, got wt=%q br=%q warn=%q", wt, br, warn)
		}
		if _, err := os.Stat(wtActive); err != nil {
			t.Fatalf("active work_run worktree was removed: %v", err)
		}

		// Cleanup of inactive merged branch succeeds while keeping active work_run intact.
		wt, br, warn = a.cleanupMergedWorktree(t.Context(), repo.Path, "feat/db-merged", "main", testCleanupPin(t, repo.Path, "feat/db-merged"))
		if warn != "" || canonicalCleanupPath(wt) != canonicalCleanupPath(wtMerged) || br != "feat/db-merged" {
			t.Fatalf("expected inactive merged worktree cleaned, got wt=%q br=%q warn=%q", wt, br, warn)
		}
		if _, err := os.Stat(wtActive); err != nil {
			t.Fatalf("active work_run worktree must survive sibling cleanup: %v", err)
		}

		// Fail-closed when DB is unavailable.
		var nilApp App
		wt, br, warn = nilApp.cleanupMergedWorktree(t.Context(), repo.Path, "feat/db-active", "main", testCleanupPin(t, repo.Path, "feat/db-active"))
		if wt != "" || br != "" || warn == "" {
			t.Fatalf("expected fail-closed refusal without DB, got wt=%q br=%q warn=%q", wt, br, warn)
		}
	})
}

func TestStateMergesAnnotateDryRunBatchCompatibilityWithoutEval(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	git := f.git
	baseMain := git("rev-parse", "main")

	// Disjoint planned paths ("collision" file vs "collision/child.txt") pass individual checks
	// and collide only during contactless git merge-tree chaining.
	_, _, _ = f.acceptOnWorktree(t, "dry a", "feat/dry-a", "dry_a.txt", "alpha\n", baseMain)
	_, _, _ = f.acceptOnWorktree(t, "dry b", "feat/dry-b", "collision", "file-version\n", baseMain)
	_, _, _ = f.acceptOnWorktree(t, "dry c", "feat/dry-c", "collision/child.txt", "dir-version\n", baseMain)

	git("switch", "main")
	if err := os.WriteFile(filepath.Join(repo.Path, "main_tick.txt"), []byte("tick\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "main_tick.txt")
	git("commit", "-m", "advance main")
	targetHead := git("rev-parse", "main")
	git("switch", "feat/one")

	marker := filepath.Join(t.TempDir(), "eval-must-not-run")
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"touch '`+marker+`'"}`)

	readMerges := func() []gitcheck.Integration {
		t.Helper()
		req := httptest.NewRequest("GET", origin+"/api/state", nil)
		req.Header.Set("X-VRN-Desk", "1")
		attachOperatorSession(req, f.handler, testHost)
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("GET /api/state HTTP %d: %s", rec.Code, rec.Body.String())
		}
		var state struct{ Merges []gitcheck.Integration }
		if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
			t.Fatal(err)
		}
		return state.Merges
	}

	merges := readMerges()
	_ = readMerges() // second read hits TTL cache cleanly
	if len(merges) != 3 {
		t.Fatalf("expected 3 merges in /api/state, got %d: %+v", len(merges), merges)
	}
	compatCount, conflictCount := 0, 0
	for _, m := range merges {
		if !m.CanMerge || m.TargetHead != targetHead {
			t.Fatalf("expected ready merge at targetHead %s, got %+v", targetHead, m)
		}
		if m.BatchCompatible {
			compatCount++
			if m.BatchSize != 2 || len(m.BatchConflicts) != 0 {
				t.Fatalf("unexpected compatible batch metadata: %+v", m)
			}
		} else {
			conflictCount++
			if len(m.BatchConflicts) == 0 || !strings.Contains(strings.Join(m.BatchConflicts, ","), "collision") || m.BatchReason == "" {
				t.Fatalf("expected collision dry-run conflict on excluded branch, got %+v", m)
			}
		}
	}
	if compatCount != 2 || conflictCount != 1 {
		t.Fatalf("expected 2 batch-compatible + 1 conflicting branch, got compat=%d conflict=%d (%+v)", compatCount, conflictCount, merges)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("eval.Evaluate unexpectedly ran during GET /api/state dry-run batch check")
	}
	if cur := git("rev-parse", "main"); cur != targetHead {
		t.Fatalf("GET /api/state mutated main from %s to %s", targetHead, cur)
	}
	if status := git("status", "--porcelain"); status != "" {
		t.Fatalf("GET /api/state dirtied working copy: %q", status)
	}
}
