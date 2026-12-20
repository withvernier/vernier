package runners_test

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	runner "vernier/internal/desk/orchestration/runners"
	deskruntime "vernier/internal/desk/runtime"
	"vernier/internal/desk/transaction"
)

func addTestWorktreeFrom(t *testing.T, repoPath, startPoint, branch string) (wtPath, head string) {
	t.Helper()
	wtPath = filepath.Join(t.TempDir(), strings.ReplaceAll(branch, "/", "-"))
	cmd := exec.CommandContext(t.Context(), "git",
		"-C", repoPath,
		"-c", "user.name=Test",
		"-c", "user.email=test@example.invalid",
		"-c", "core.hooksPath=/dev/null",
		"worktree", "add", "-b", branch, wtPath, startPoint,
	)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add %s from %s: %v\n%s", branch, startPoint, err, out)
	}
	if resolved, err := filepath.EvalSymlinks(wtPath); err == nil {
		wtPath = resolved
	}
	head = gitInDir(t, wtPath, "rev-parse", "HEAD")
	return wtPath, head
}

func setupActiveProjectBranch(t *testing.T, f *projectFixture, activeBranch string) (mainHead, activeHead string) {
	t.Helper()
	mainHead = f.git("rev-parse", "main")
	f.git("switch", "-c", activeBranch, "main")
	activeHead = commitFileInWorktree(t, f.app.repos[f.app.project].Path, "work-base.txt", "active branch base\n", "chore: active branch base")
	if activeHead == mainHead {
		t.Fatalf("expected active branch %s to diverge from main %s", activeBranch, mainHead)
	}
	opAuth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.app.OperatorToken()) }
	rec := doDeskJSON(t, f.handler, http.MethodPost, "/api/project/branch", ProjectBranchSwitchRequest{
		Branch:       activeBranch,
		SyncCheckout: false,
	}, opAuth)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/project/branch (%s) = HTTP %d: %s", activeBranch, rec.Code, rec.Body.String())
	}
	if got := branchesFor(f.app).ActiveBranch(); got != activeBranch {
		t.Fatalf("activeBranch() = %q, want %q", got, activeBranch)
	}
	f.read(t)
	return mainHead, activeHead
}

func TestProjectBranchPairRejectsActiveAndAutoMergesToActive(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	opAuth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.app.OperatorToken()) }

	mainHead, workHead := setupActiveProjectBranch(t, f, "feat/work")

	// 1. pairStart must reject working directly on active_branch (feat/work), even though base_branch is main.
	directRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/start", transaction.PairStartRequest{
		Title:   "Direct on active",
		Paths:   []string{"notes/"},
		Root:    repo.Path,
		Branch:  "feat/work",
		BaseSHA: workHead,
		Holder:  "dev-op",
	}, opAuth)
	if directRec.Code != http.StatusBadRequest {
		t.Fatalf("pairStart directly on feat/work = HTTP %d, want 400 (%s)", directRec.Code, directRec.Body.String())
	}
	if !strings.Contains(directRec.Body.String(), "отдельной ветке") {
		t.Fatalf("expected separate-branch error for feat/work, got: %s", directRec.Body.String())
	}

	// 2. Start pair session from a separate worktree branched off feat/work, commit, and auto-merge into feat/work.
	wt, base := addTestWorktreeFrom(t, repo.Path, "feat/work", "pair/on-work")
	if base != workHead {
		t.Fatalf("worktree base = %s, want feat/work HEAD %s", base, workHead)
	}
	// Move main checkout off feat/work so contactless fast-forward updates refs/heads/feat/work cleanly.
	f.git("switch", "feat/one")

	startRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/start", transaction.PairStartRequest{
		Title:   "Pair on active branch",
		Paths:   []string{"notes/"},
		Root:    wt,
		Branch:  "pair/on-work",
		BaseSHA: base,
		Holder:  "dev-op",
	}, opAuth)
	if startRec.Code != http.StatusOK {
		t.Fatalf("POST /api/pair/start = HTTP %d: %s", startRec.Code, startRec.Body.String())
	}
	var started transaction.PairStartResponse
	if err := json.Unmarshal(startRec.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}

	commitSHA := commitFileInWorktree(t, wt, "notes/work.md", "pair work\n", "docs: pair on active branch")
	finRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/pair/finish", transaction.PairFinishRequest{
		RunID:        started.RunID,
		SHA:          commitSHA,
		Summary:      "Merged into active branch",
		ChecksPassed: true,
		AutoMerge:    true,
	}, opAuth)
	if finRec.Code != http.StatusOK {
		t.Fatalf("POST /api/pair/finish = HTTP %d: %s", finRec.Code, finRec.Body.String())
	}
	var finished transaction.PairFinishResponse
	if err := json.Unmarshal(finRec.Body.Bytes(), &finished); err != nil {
		t.Fatal(err)
	}
	if finished.Status != "accepted" || !finished.Merged || finished.MergeKind != "pair" || finished.MergeError != "" {
		t.Fatalf("expected accepted+merged pairFinishResponse, got %+v", finished)
	}

	if gotWork := f.git("rev-parse", "feat/work"); gotWork != commitSHA {
		t.Fatalf("feat/work HEAD = %s, want %s", gotWork, commitSHA)
	}
	if gotMain := f.git("rev-parse", "main"); gotMain != mainHead {
		t.Fatalf("main HEAD changed to %s, want untouched %s", gotMain, mainHead)
	}
	var mergeKind string
	if err := f.app.db.QueryRow(t.Context(), `select merge_kind from harness_merge_log where repo=$1 and branch=$2 and applied_sha=$3`,
		repo.Key, "feat/work", commitSHA).Scan(&mergeKind); err != nil {
		t.Fatalf("expected harness_merge_log entry on feat/work: %v", err)
	}
	if mergeKind != "pair" {
		t.Fatalf("merge_kind = %q, want pair", mergeKind)
	}
}

func TestProjectBranchRunnerCreatesWorktreeFromTaskTargetBranch(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	opAuth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.app.OperatorToken()) }

	mainHead, workHead := setupActiveProjectBranch(t, f, "feat/work")

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Runner on active branch"}, http.StatusOK)
	f.post(t, Command{
		Action: "plan",
		Task:   taskID,
		Rows:   []Criteria{{Text: "Part one", Paths: []string{"part1/"}}},
	}, http.StatusOK)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, http.StatusOK)

	script := writeTestRunnerScript(t, "fake-runner-branch.sh", "git rev-parse HEAD\n")
	mgr := runners(f.app).Manager
	mgr.Configure(func(opts *runner.Options) { opts.Grace = 150 * time.Millisecond })
	mgr.Configure(func(opts *runner.Options) {
		opts.ResolvePreset = func(preset, prompt string) (string, []string, error) {
			return script, []string{prompt}, nil
		}
	})

	rec := doDeskJSON(t, f.handler, http.MethodPost, "/api/runners/launch", RunnerLaunchRequest{
		Task:   taskID,
		Part:   "R1",
		Preset: "agy",
	}, opAuth)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/runners/launch = HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var sess RunnerSession
	if err := json.Unmarshal(rec.Body.Bytes(), &sess); err != nil {
		t.Fatal(err)
	}
	if sess.BaseSHA != workHead {
		t.Fatalf("runner BaseSHA = %s, want feat/work HEAD %s (main=%s)", sess.BaseSHA, workHead, mainHead)
	}
	if wtHead := gitInDir(t, sess.Worktree, "rev-parse", "HEAD"); wtHead != workHead {
		t.Fatalf("runner worktree HEAD = %s, want feat/work HEAD %s", wtHead, workHead)
	}
	done := waitRunnerStatus(t, f, opAuth, sess.ID, deskruntime.StatusExited)
	if done.ExitCode == nil || *done.ExitCode != 0 {
		t.Fatalf("expected runner exit 0, got %+v", done)
	}
	waitWorkRunStopped(t, f, sess.RunID)
}

func TestProjectBranchHandoffAndWaveValidateAgainstTargetBranch(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	agentAuth := func(r *http.Request) { r.Header.Set("X-VRN-Actor", "agent") }

	_, workHead := setupActiveProjectBranch(t, f, "feat/work")

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Handoff and wave on feat/work"}, http.StatusOK)
	f.post(t, Command{
		Action: "plan",
		Task:   taskID,
		Rows:   []Criteria{{Text: "Work scope", Paths: []string{"internal/a/", "internal/b/"}}},
	}, http.StatusOK)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, http.StatusOK)

	wtAlice, headAlice := addTestWorktreeFrom(t, repo.Path, "feat/work", "feat/alice")
	start := criticalAccept(t, &f.client, Command{
		Action: "start", Task: taskID, Part: "R1",
		Root: wtAlice, Branch: "feat/alice", SHA: headAlice, Holder: "alice",
	})

	// 1. Wave spawn must reject a write worker and a quarantine_spoke pointing directly at target_branch (feat/work).
	badWorkerRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/waves/spawn", transaction.WaveSpawnRequest{
		ParentRunID: start.Run,
		Workers: []transaction.WaveWorkerSpec{
			{Holder: "w-active", Root: repo.Path, Branch: "feat/work", BaseSHA: workHead, AllowedPaths: []string{"internal/a/"}},
		},
	}, agentAuth)
	if badWorkerRec.Code != http.StatusBadRequest || !strings.Contains(badWorkerRec.Body.String(), "отдельной ветке") {
		t.Fatalf("wave_worker on feat/work = HTTP %d (%s), want 400 separate-branch error", badWorkerRec.Code, badWorkerRec.Body.String())
	}

	badSpokeRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/waves/spawn", transaction.WaveSpawnRequest{
		ParentRunID: start.Run,
		Workers: []transaction.WaveWorkerSpec{
			{Holder: "spoke-active", Root: repo.Path, Branch: "feat/work", Role: "quarantine_spoke", AllowedPaths: []string{}},
		},
	}, agentAuth)
	if badSpokeRec.Code != http.StatusBadRequest || !strings.Contains(badSpokeRec.Body.String(), "отдельной ветке") {
		t.Fatalf("quarantine_spoke on feat/work = HTTP %d (%s), want 400 separate-branch error", badSpokeRec.Code, badSpokeRec.Body.String())
	}

	// 2. Handoff offer succeeds from alice's branch, while handoff accept must reject feat/work and accept a separate worktree.
	offer := criticalAccept(t, &f.client, Command{
		Action: "handoff_offer", Task: taskID, Part: "R1", Run: start.Run,
		Holder: "alice", Recipient: "bob", Root: wtAlice, Branch: "feat/alice", SHA: headAlice, Body: "Pass to bob",
	})
	if offer.Handoff <= 0 {
		t.Fatalf("expected handoff id, got %+v", offer)
	}

	badAcceptRec := postFeature(f.handler, Command{
		Rev: f.Rev, Action: "handoff_accept", Task: taskID, Handoff: offer.Handoff,
		Holder: "bob", Accept: true, Root: repo.Path, Branch: "feat/work", SHA: workHead,
	})
	if badAcceptRec.Code != http.StatusBadRequest || !strings.Contains(badAcceptRec.Body.String(), "отдельной ветке") {
		t.Fatalf("handoff_accept on feat/work = HTTP %d (%s), want 400 separate-branch error", badAcceptRec.Code, badAcceptRec.Body.String())
	}

	wtBob, headBob := addTestWorktreeFrom(t, repo.Path, "feat/work", "feat/bob")
	accepted := criticalAccept(t, &f.client, Command{
		Action: "handoff_accept", Task: taskID, Handoff: offer.Handoff,
		Holder: "bob", Accept: true, Root: wtBob, Branch: "feat/bob", SHA: headBob,
	})
	if accepted.Run <= 0 {
		t.Fatalf("expected accepted handoff run id, got %+v", accepted)
	}

	// 3. Valid wave worker on a separate branch from feat/work succeeds under the accepted parent run.
	wtWave, headWave := addTestWorktreeFrom(t, repo.Path, "feat/work", "wave/on-work")
	okWaveRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/waves/spawn", transaction.WaveSpawnRequest{
		ParentRunID: accepted.Run,
		Workers: []transaction.WaveWorkerSpec{
			{Holder: "w-ok", Root: wtWave, Branch: "wave/on-work", BaseSHA: headWave, AllowedPaths: []string{"internal/b/"}},
		},
	}, agentAuth)
	if okWaveRec.Code != http.StatusOK {
		t.Fatalf("valid wave spawn off feat/work = HTTP %d: %s", okWaveRec.Code, okWaveRec.Body.String())
	}
	f.read(t)

	// 4. Handoff offer also validates the sender's run against target_branch (feat/work).
	if _, err := f.app.db.Exec(t.Context(), `update work_run set root=$1, branch=$2, base_sha=$3 where id=$4`,
		repo.Path, "feat/work", workHead, accepted.Run); err != nil {
		t.Fatalf("update work_run for handoff_offer regression: %v", err)
	}
	f.read(t)
	badOfferRec := postFeature(f.handler, Command{
		Rev: f.Rev, Action: "handoff_offer", Task: taskID, Part: "R1", Run: accepted.Run,
		Holder: "bob", Recipient: "charlie", Root: repo.Path, Branch: "feat/work", SHA: workHead,
	})
	if badOfferRec.Code != http.StatusBadRequest || !strings.Contains(badOfferRec.Body.String(), "отдельной ветке") {
		t.Fatalf("handoff_offer on feat/work = HTTP %d (%s), want 400 separate-branch error", badOfferRec.Code, badOfferRec.Body.String())
	}
}
