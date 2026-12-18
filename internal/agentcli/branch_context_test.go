package agentcli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/openspec"
)

func runBranchTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Tester",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Tester",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func initBranchContextGitRepo(t *testing.T) (repoDir, headSHA string) {
	t.Helper()
	repoDir = t.TempDir()
	runBranchTestGit(t, repoDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runBranchTestGit(t, repoDir, "add", "README.md")
	runBranchTestGit(t, repoDir, "commit", "-m", "init")
	headSHA = runBranchTestGit(t, repoDir, "rev-parse", "HEAD")
	return repoDir, headSHA
}

func withLocalGitWorkdir(t *testing.T, dir string) {
	t.Helper()
	prev := localGitWorkdir
	localGitWorkdir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { localGitWorkdir = prev })
}

func TestBranchContextBriefReadyAndShowInWorktree(t *testing.T) {
	repoDir, headSHA := initBranchContextGitRepo(t)
	wtDir := filepath.Join(t.TempDir(), "wt-vrn-513")
	runBranchTestGit(t, repoDir, "worktree", "add", "-b", "feat/vrn-513-r1", wtDir, "main")
	t.Cleanup(func() {
		_ = exec.Command("git", "-C", repoDir, "worktree", "remove", "--force", wtDir).Run()
	})
	withLocalGitWorkdir(t, wtDir)

	c := local(8791)
	s := state{
		BaseBranch:   "main",
		ActiveBranch: "release/2.0",
		Project:      "local-proj",
		Repos: map[string]struct{ Path, Branch string }{
			"local-proj": {Path: repoDir, Branch: "main"},
		},
	}
	s.Data.Rev = 42
	s.Data.Tasks = []task{
		{
			ID:     "task-513",
			Number: 513,
			Kind:   "work",
			Title:  "Active project branch",
			State:  "needs_plan",
			Repo:   "local-proj",
			Branch: "release/2.0",
		},
	}

	assertBranchFields := func(label string, out object) {
		t.Helper()
		if out["base_branch"] != "main" {
			t.Fatalf("%s: base_branch=%v, want main", label, out["base_branch"])
		}
		if out["active_branch"] != "release/2.0" {
			t.Fatalf("%s: active_branch=%v, want release/2.0", label, out["active_branch"])
		}
		if out["target_branch"] != "release/2.0" {
			t.Fatalf("%s: target_branch=%v, want release/2.0", label, out["target_branch"])
		}
		if out["target_branch_status"] != "observed" {
			t.Fatalf("%s: target_branch_status=%v, want observed", label, out["target_branch_status"])
		}
		lg, ok := out["local_git"].(object)
		if !ok {
			t.Fatalf("%s: local_git has type %T, want object", label, out["local_git"])
		}
		if lg["status"] != "observed" || lg["branch"] != "feat/vrn-513-r1" || lg["head"] != headSHA || lg["detached"] != false || lg["is_worktree"] != true {
			t.Fatalf("%s: unexpected local_git: %+v", label, lg)
		}
	}

	briefOut := c.briefFor(s, "")
	assertBranchFields("brief", briefOut)
	if briefOut["rev"] != int64(42) || briefOut["project"] != "local-proj" {
		t.Fatalf("brief lost existing fields: %+v", briefOut)
	}

	readyOut := c.briefReady(s, "")
	assertBranchFields("brief --ready", readyOut)
	if readyOut["mode"] != "ready" || readyOut["rev"] != int64(42) {
		t.Fatalf("brief --ready lost existing fields: %+v", readyOut)
	}

	showOut := c.show(s, s.Data.Tasks[0])
	assertBranchFields("show", showOut)
	if showOut["task"] != "VRN-513" || showOut["branch"] != "release/2.0" || showOut["repo"] != "local-proj" {
		t.Fatalf("show lost existing fields: %+v", showOut)
	}
}

func TestBranchContextFallbackAndUnknownTarget(t *testing.T) {
	outside := t.TempDir()
	withLocalGitWorkdir(t, outside)

	c := local(8791)

	// Older server omits base_branch/active_branch, falls back to primary repo branch.
	older := state{
		Project: "local-proj",
		Repos: map[string]struct{ Path, Branch string }{
			"local-proj": {Path: "/tmp/repo", Branch: "develop"},
		},
	}
	older.Data.Rev = 10
	outOlder := c.briefFor(older, "")
	if outOlder["base_branch"] != "develop" || outOlder["active_branch"] != "develop" || outOlder["target_branch"] != "develop" || outOlder["target_branch_status"] != "observed" {
		t.Fatalf("unexpected fallback branch context: base=%v active=%v target=%v status=%v",
			outOlder["base_branch"], outOlder["active_branch"], outOlder["target_branch"], outOlder["target_branch_status"])
	}
	lgOutside, _ := outOlder["local_git"].(object)
	if lgOutside["status"] != "unknown" || len(lgOutside) != 1 {
		t.Fatalf("expected only status=unknown outside git, got %+v", lgOutside)
	}

	// Truly empty branch metadata produces nil + target_branch_status=unknown (ADR-0027).
	empty := state{Project: "local-proj"}
	empty.Data.Rev = 11
	outEmpty := c.briefFor(empty, "")
	if outEmpty["base_branch"] != nil || outEmpty["active_branch"] != nil || outEmpty["target_branch"] != nil || outEmpty["target_branch_status"] != "unknown" {
		t.Fatalf("expected nil branches + unknown status, got base=%v active=%v target=%v status=%v",
			outEmpty["base_branch"], outEmpty["active_branch"], outEmpty["target_branch"], outEmpty["target_branch_status"])
	}
}

func TestBranchContextLocalGitMainAndDetachedHead(t *testing.T) {
	repoDir, headSHA := initBranchContextGitRepo(t)

	mainInfo := inspectLocalGit(repoDir)
	if mainInfo["status"] != "observed" || mainInfo["branch"] != "main" || mainInfo["head"] != headSHA || mainInfo["detached"] != false || mainInfo["is_worktree"] != false {
		t.Fatalf("unexpected main checkout local_git: %+v", mainInfo)
	}

	runBranchTestGit(t, repoDir, "checkout", "--detach", headSHA)
	detachedInfo := inspectLocalGit(repoDir)
	if detachedInfo["status"] != "observed" || detachedInfo["branch"] != "" || detachedInfo["head"] != headSHA || detachedInfo["detached"] != true || detachedInfo["is_worktree"] != false {
		t.Fatalf("unexpected detached local_git: %+v", detachedInfo)
	}
}

func TestBranchContextStateHTTPDecoding(t *testing.T) {
	repoDir, _ := initBranchContextGitRepo(t)
	withLocalGitWorkdir(t, repoDir)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/state" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"project":         "vernier",
			"base_branch":     "main",
			"active_branch":   "feat/release-line",
			"checkout_branch": "main",
			"checkout_dirty":  true,
			"repos": map[string]any{
				"vernier": map[string]any{"Path": repoDir, "Branch": "main"},
			},
			"data": map[string]any{
				"rev":     7,
				"tasks":   []any{},
				"letters": []any{},
				"sources": []any{},
			},
		})
	}))
	defer srv.Close()

	c := local(testServerPort(t, srv))
	s, err := c.read(t.Context())
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	if s.BaseBranch != "main" || s.ActiveBranch != "feat/release-line" || s.CheckoutBranch != "main" || !s.CheckoutDirty {
		t.Fatalf("unexpected decoded state branches: %+v", s)
	}
	brief := c.brief(s)
	raw, err := json.Marshal(brief)
	if err != nil {
		t.Fatalf("marshal brief: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal brief: %v", err)
	}
	if parsed["base_branch"] != "main" || parsed["active_branch"] != "feat/release-line" || parsed["target_branch"] != "feat/release-line" || parsed["target_branch_status"] != "observed" {
		t.Fatalf("unexpected JSON brief branch fields: %+v", parsed)
	}
}

func TestBranchContextBriefReadyBlocksOtherBranchTasks(t *testing.T) {
	repoDir, _ := initBranchContextGitRepo(t)
	withLocalGitWorkdir(t, repoDir)

	s := state{
		Project:      "local-proj",
		BaseBranch:   "dev",
		ActiveBranch: "feat/checkout-flow",
		Repos: map[string]struct{ Path, Branch string }{
			"local-proj": {Path: repoDir, Branch: "dev"},
		},
	}
	s.Data.Rev = 25
	s.Data.Tasks = []task{
		{
			ID:      "t-dev",
			Number:  124,
			Title:   "Old dev task",
			Kind:    "work",
			Repo:    "local-proj",
			Branch:  "dev",
			State:   "results_due",
			Verdict: "approve",
			Plan:    1,
			Parts:   []part{{Key: "R1", State: "missing", Paths: []string{"README.md"}}},
		},
		{
			ID:      "t-feat",
			Number:  125,
			Title:   "Active feat task",
			Kind:    "work",
			Repo:    "local-proj",
			Branch:  "feat/checkout-flow",
			State:   "results_due",
			Verdict: "approve",
			Plan:    1,
			Parts:   []part{{Key: "R1", State: "missing", Paths: []string{"README.md"}}},
		},
	}

	c := local(8791)
	readyOut := c.briefReady(s, "")
	ready, _ := readyOut["ready"].([]readyPart)
	if len(ready) != 1 || ready[0].Task != "VRN-125" || ready[0].Branch != "feat/checkout-flow" {
		t.Fatalf("brief --ready should include only active branch task VRN-125, got %+v", ready)
	}
	blocked, _ := readyOut["blocked"].([]readyBlocked)
	if len(blocked) != 1 || blocked[0].Task != "VRN-124" || blocked[0].Branch != "dev" {
		t.Fatalf("brief --ready should block dev task VRN-124, got %+v", blocked)
	}
	if len(blocked[0].Codes) != 1 || blocked[0].Codes[0] != "branch_mismatch" {
		t.Fatalf("expected branch_mismatch code on blocked VRN-124, got %+v", blocked[0].Codes)
	}
}

func initTwoBranchTestRepo(t *testing.T) (repoDir, devSHA, featSHA string) {
	t.Helper()
	repoDir = t.TempDir()
	if resolved, err := filepath.EvalSymlinks(repoDir); err == nil {
		repoDir = resolved
	}
	runBranchTestGit(t, repoDir, "init", "-b", "dev")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("dev\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runBranchTestGit(t, repoDir, "add", "README.md")
	runBranchTestGit(t, repoDir, "commit", "-m", "dev init")
	devSHA = runBranchTestGit(t, repoDir, "rev-parse", "HEAD")

	runBranchTestGit(t, repoDir, "checkout", "-b", "feat/checkout-flow")
	if err := os.WriteFile(filepath.Join(repoDir, "market.txt"), []byte("market\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runBranchTestGit(t, repoDir, "add", "market.txt")
	runBranchTestGit(t, repoDir, "commit", "-m", "feat market")
	featSHA = runBranchTestGit(t, repoDir, "rev-parse", "HEAD")
	return repoDir, devSHA, featSHA
}

func serveTestState(t *testing.T, getState func() state) client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/state" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(getState())
	}))
	t.Cleanup(srv.Close)
	return local(testServerPort(t, srv))
}

func TestBranchContextActiveBranchShowContextAndMismatch(t *testing.T) {
	repoDir, devSHA, featSHA := initTwoBranchTestRepo(t)
	withLocalGitWorkdir(t, repoDir)
	t.Chdir(repoDir)

	current := state{
		Project:      "local-proj",
		BaseBranch:   "dev",
		ActiveBranch: "feat/checkout-flow",
		Repos: map[string]struct{ Path, Branch string }{
			"local-proj": {Path: repoDir, Branch: "dev"},
		},
	}
	current.Data.Rev = 30
	current.Data.Tasks = []task{
		{
			ID: "t-dev", Number: 124, Title: "Dev task", Kind: "work",
			Repo: "local-proj", Branch: "dev", State: "results_due", Verdict: "approve", Plan: 1,
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"README.md"}}},
		},
		{
			ID: "t-feat", Number: 125, Title: "Market task", Kind: "work",
			Repo: "local-proj", Branch: "feat/checkout-flow", State: "results_due", Verdict: "approve", Plan: 1,
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"market.txt"}}},
		},
		{
			ID: "t-other", Number: 126, Title: "Foreign project task", Kind: "work",
			Repo: "other-proj", Branch: "feat/checkout-flow", State: "needs_plan",
		},
	}
	c := serveTestState(t, func() state { return current })

	// (a) show and context for the active-branch task report one target and matching SHA.
	showFeat := c.show(current, current.Data.Tasks[1])
	ctxFeat, err := c.taskContext(t.Context(), []string{"VRN-125"})
	if err != nil {
		t.Fatalf("context VRN-125 failed: %v", err)
	}
	gitFeat, _ := ctxFeat["git"].(object)
	localGit, _ := showFeat["local_git"].(object)
	if showFeat["branch"] != "feat/checkout-flow" || showFeat["target_branch"] != "feat/checkout-flow" || localGit["head"] != featSHA {
		t.Fatalf("unexpected show for VRN-125: branch=%v target=%v local_git=%+v", showFeat["branch"], showFeat["target_branch"], localGit)
	}
	if ctxFeat["target"] != "feat/checkout-flow" || ctxFeat["active_branch"] != "feat/checkout-flow" || ctxFeat["branch_mismatch"] != nil {
		t.Fatalf("unexpected context VRN-125 branch fields: %+v", ctxFeat)
	}
	if gitFeat["target"] != "feat/checkout-flow" || gitFeat["head"] != featSHA || gitFeat["branch_mismatch"] != nil {
		t.Fatalf("unexpected context VRN-125 git block: %+v", gitFeat)
	}

	// (b) explicit context for the old dev task succeeds, preserves dev, and shows both targets.
	ctxDev, err := c.taskContext(t.Context(), []string{"VRN-124"})
	if err != nil {
		t.Fatalf("context VRN-124 failed: %v", err)
	}
	gitDev, _ := ctxDev["git"].(object)
	mismatch, _ := ctxDev["branch_mismatch"].(object)
	if ctxDev["target"] != "dev" || ctxDev["task_branch"] != "dev" || ctxDev["active_branch"] != "feat/checkout-flow" {
		t.Fatalf("expected both dev and feat/checkout-flow targets, got %+v", ctxDev)
	}
	if mismatch == nil || mismatch["task_branch"] != "dev" || mismatch["active_branch"] != "feat/checkout-flow" || mismatch["warning"] == "" {
		t.Fatalf("expected explicit branch_mismatch warning, got %+v", mismatch)
	}
	if gitDev["target"] != "dev" || gitDev["head"] != devSHA || gitDev["active_branch"] != "feat/checkout-flow" || gitDev["branch_mismatch"] != true {
		t.Fatalf("unexpected context VRN-124 git block: %+v", gitDev)
	}

	// (d) brief --ready and keyless context choices exclude other-branch and other-project tasks.
	readyOut := c.briefReady(current, "")
	ready, _ := readyOut["ready"].([]readyPart)
	if len(ready) != 1 || ready[0].Task != "VRN-125" {
		t.Fatalf("brief --ready should offer only VRN-125, got %+v", ready)
	}
	ctxChoices, err := c.taskContext(t.Context(), nil)
	if err != nil {
		t.Fatalf("keyless context failed: %v", err)
	}
	choices, _ := ctxChoices["choices"].([]object)
	if ctxChoices["next"] != "select_task" || len(choices) != 1 || choices[0]["task"] != "VRN-125" {
		t.Fatalf("keyless context should offer only VRN-125, got %+v", ctxChoices)
	}

	// (e) task from another project stays inaccessible.
	if _, err := c.taskContext(t.Context(), []string{"VRN-126"}); err == nil || !strings.Contains(err.Error(), "задача не найдена в этом проекте") {
		t.Fatalf("expected project isolation error for VRN-126, got %v", err)
	}

	// (c) switching project active_branch preserves the task's own branch.
	current.ActiveBranch = "release/next"
	ctxAfterSwitch, err := c.taskContext(t.Context(), []string{"VRN-125"})
	if err != nil {
		t.Fatalf("context VRN-125 after switch failed: %v", err)
	}
	gitAfter, _ := ctxAfterSwitch["git"].(object)
	if ctxAfterSwitch["target"] != "feat/checkout-flow" || ctxAfterSwitch["active_branch"] != "release/next" || ctxAfterSwitch["branch_mismatch"] == nil {
		t.Fatalf("expected VRN-125 to keep feat/checkout-flow with mismatch against release/next, got %+v", ctxAfterSwitch)
	}
	if gitAfter["target"] != "feat/checkout-flow" || gitAfter["head"] != featSHA {
		t.Fatalf("expected VRN-125 git head to stay on feat/checkout-flow, got %+v", gitAfter)
	}
}

func TestBranchContextWorkingCopyPlanCheckAndMergeSync(t *testing.T) {
	repoDir, devSHA, featSHA := initTwoBranchTestRepo(t)
	wtDir := filepath.Join(t.TempDir(), "wt-vrn-125")
	runBranchTestGit(t, repoDir, "worktree", "add", "-b", "vrn-125-r1", wtDir, "feat/checkout-flow")
	t.Cleanup(func() {
		_ = exec.Command("git", "-C", repoDir, "worktree", "remove", "--force", wtDir).Run()
	})
	if resolved, err := filepath.EvalSymlinks(wtDir); err == nil {
		wtDir = resolved
	}
	t.Chdir(wtDir)

	planRev := review{
		ID: 44, Plan: 1, Ref: "review-v1",
		Body:     `[{"Paths":["market.txt"]}]`,
		OpenSpec: &openspec.Bundle{Change: "market", Files: []openspec.File{{Path: "market.txt", Body: "market\n"}}},
	}
	s := state{
		Project:      "local-proj",
		BaseBranch:   "dev",
		ActiveBranch: "feat/checkout-flow",
		Repos: map[string]struct{ Path, Branch string }{
			"local-proj": {Path: repoDir, Branch: "dev"},
		},
	}
	s.Data.Rev = 31
	featTask := task{
		ID: "t-feat", Number: 125, Title: "Market task", Kind: "work",
		Repo: "local-proj", Branch: "feat/checkout-flow", State: "results_due", Verdict: "approve", Plan: 1, Request: 44,
		Parts:   []part{{Key: "R1", State: "missing", Paths: []string{"market.txt"}}},
		History: []review{planRev},
	}
	devTask := task{
		ID: "t-dev", Number: 124, Title: "Dev task", Kind: "work",
		Repo: "local-proj", Branch: "dev", State: "results_due", Verdict: "approve", Plan: 1,
		Runs: []binding{{ID: 77, Plan: 1, Part: "R1", Root: wtDir, Branch: "vrn-125-r1"}},
	}
	s.Data.Tasks = []task{featTask, devTask}

	// workingCopy and workingCopyChanges accept active-branch task when repo.Branch is base_branch (dev).
	wc, _, err := workingCopyChanges(t.Context(), s, featTask)
	if err != nil || wc["branch"] != "vrn-125-r1" {
		t.Fatalf("workingCopyChanges failed for feat/checkout-flow task: wc=%+v err=%v", wc, err)
	}
	if _, err := workingCopy(t.Context(), s, featTask); err != nil {
		t.Fatalf("workingCopy failed for feat/checkout-flow task: %v", err)
	}

	// plan-check succeeds for feat/checkout-flow task even though repo.Branch is dev.
	checkCmd := ReviewCmd{Request: 44, Part: "R1", Base: devSHA, SHA: featSHA}
	report, err := checkCmd.checkPlan(t.Context(), s)
	if err != nil || report["plan_check"] == nil {
		t.Fatalf("plan-check failed for feat/checkout-flow task: report=%+v err=%v", report, err)
	}

	// resolveTargetBranch uses task.Branch for a bound run and falls back to s.ActiveBranch otherwise.
	c := serveTestState(t, func() state { return s })
	rctx := &cliContext{ctx: t.Context(), client: c}
	ms := &MergeSyncCmd{}
	if got := ms.resolveTargetBranch(rctx, wtDir, "vrn-125-r1"); got != "dev" {
		t.Fatalf("resolveTargetBranch for bound run = %q, want dev", got)
	}
	if got := ms.resolveTargetBranch(rctx, filepath.Join(t.TempDir(), "unbound"), "unbound-branch"); got != "feat/checkout-flow" {
		t.Fatalf("resolveTargetBranch fallback = %q, want feat/checkout-flow", got)
	}

	// Keyless context inside an active worktree still binds to that run's task even if its branch != active_branch.
	matched, checkout, choices, err := c.contextTask(t.Context(), s, "")
	if err != nil || choices != nil || matched.Number != 124 || checkout["branch"] != "vrn-125-r1" {
		t.Fatalf("contextTask in active worktree = task:%d choices:%v checkout:%+v err:%v", matched.Number, choices, checkout, err)
	}
}
