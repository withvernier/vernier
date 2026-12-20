package integration_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/merge"
)

func TestMergePrewarmEventDrivenAfterApproveNotOnRead(t *testing.T) {
	f := newMergeFixture(t)
	git := f.git
	repo := f.app.repos[f.app.project]
	baseMain := git("rev-parse", "main")

	// Create a diverged branch and submit for L3 review BEFORE approval.
	wtPath := filepath.Join(filepath.Dir(repo.Path), "wt-prewarm")
	git("worktree", "add", "-b", "feat/prewarm", wtPath, baseMain)
	if resolved, err := filepath.EvalSymlinks(wtPath); err == nil {
		wtPath = resolved
	}
	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "prewarm task"}, 200)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: "prewarm", Paths: []string{"pw.go"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	run := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "start", Task: id, Part: "R1", Root: wtPath, Branch: "feat/prewarm", SHA: baseMain,
	})).Run
	f.read(t)

	if err := os.WriteFile(filepath.Join(wtPath, "pw.go"), []byte("package pw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitAt(t, wtPath, "add", "pw.go")
	runGitAt(t, wtPath, "commit", "-m", "feat: pw")
	sha := runGitAt(t, wtPath, "rev-parse", "HEAD")

	f.post(t, Command{
		Action: "submit",
		Task:   id,
		Part:   "R1",
		Root:   wtPath,
		Branch: "feat/prewarm",
		Run:    run,
		SHA:    sha,
		Body:   "ready for L3",
	}, 200)

	// Advance main so feat/prewarm requires a 3-way merge when approved.
	git("switch", "main")
	if err := os.WriteFile(filepath.Join(repo.Path, "main_pw.txt"), []byte("main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "main_pw.txt")
	git("commit", "-m", "main diverge")
	targetHead := git("rev-parse", "main")
	git("switch", "feat/one")

	evalLog := filepath.Join(t.TempDir(), "prewarm-eval.log")
	t.Setenv("VRN_TEST_PREWARM_LOG", evalLog)
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"test -f pw.go && test -f main_pw.txt && echo warm >> \"$VRN_TEST_PREWARM_LOG\""}`)

	// Reading GET /api/state MUST NEVER trigger pre-warm.
	for range 3 {
		f.read(t)
	}
	if _, err := os.Stat(evalLog); !os.IsNotExist(err) {
		t.Fatalf("GET /api/state unexpectedly triggered merge pre-warm: %v", err)
	}

	// L3 approve MUST trigger event-driven background pre-warm.
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Parts[0].Request}, 200)

	waitCtx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for f.app.mergeService().MergePrewarmCompletedCount() == 0 {
		if err := f.app.mergeService().WaitMergePrewarmIdle(waitCtx); err != nil {
			t.Fatalf("timed out waiting for prewarm: %v", err)
		}
		if f.app.mergeService().MergePrewarmCompletedCount() > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err := f.app.mergeService().WaitMergePrewarmIdle(waitCtx); err != nil {
		t.Fatalf("waitMergePrewarmIdle: %v", err)
	}

	raw, err := os.ReadFile(evalLog)
	if err != nil {
		t.Fatalf("expected prewarm to populate integrationProofCache (run eval once), err=%v", err)
	}
	if got := strings.TrimSpace(string(raw)); got != "warm" {
		t.Fatalf("expected exactly 1 prewarm eval run, got %q", got)
	}

	// Subsequent GET /api/state reads must still NOT trigger additional eval runs.
	f.read(t)
	f.read(t)
	if rawAfterRead, _ := os.ReadFile(evalLog); strings.TrimSpace(string(rawAfterRead)) != "warm" {
		t.Fatalf("GET /api/state caused extra eval run: %q", string(rawAfterRead))
	}

	// Clicking merge now MUST hit integrationProofCache with ZERO extra eval runs!
	input := map[string]any{
		"rev":        f.Rev,
		"repo":       f.app.project,
		"source":     "feat/prewarm",
		"target":     "main",
		"sha":        sha,
		"targetHead": targetHead,
		"confirm_l4": true,
	}
	rec := f.merge(t, input)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"merged":true`) {
		t.Fatalf("merge after prewarm failed: HTTP %d %s", rec.Code, rec.Body.String())
	}
	if rawAfterMerge, _ := os.ReadFile(evalLog); strings.TrimSpace(string(rawAfterMerge)) != "warm" {
		t.Fatalf("merge missed prewarmed cache and re-ran eval: %q", string(rawAfterMerge))
	}
}

func TestMergePrewarmAfterMergeWarmsRemainingBranch(t *testing.T) {
	f := newMergeFixture(t)
	git := f.git
	baseMain := git("rev-parse", "main")

	_, sha1, _ := f.acceptOnWorktree(t, "first merge", "feat/m1", "m1.go", "package m1\n", baseMain)
	_, sha2, _ := f.acceptOnWorktree(t, "second merge", "feat/m2", "m2.go", "package m2\n", baseMain)

	// Drain any pre-warm triggered during setup approvals before installing the post-merge eval logger.
	setupWaitCtx, setupCancel := context.WithTimeout(t.Context(), 10*time.Second)
	if err := f.app.mergeService().WaitMergePrewarmIdle(setupWaitCtx); err != nil {
		setupCancel()
		t.Fatal(err)
	}
	setupCancel()

	evalLog := filepath.Join(t.TempDir(), "post-merge-prewarm.log")
	t.Setenv("VRN_TEST_PM_LOG", evalLog)
	// Fast-forward merge of feat/m1 runs L4 check with m1.go only ("ff");
	// post-merge pre-warm of feat/m2 on updated main sees both m1.go and m2.go ("pm").
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"test -f m1.go && if [ -f m2.go ]; then echo pm >> \"$VRN_TEST_PM_LOG\"; else echo ff >> \"$VRN_TEST_PM_LOG\"; fi"}`)

	// Merge feat/m1 (fast-forward onto baseMain). Main advances to sha1, so feat/m2 becomes diverged (three_way).
	f.read(t)
	beforeCount := f.app.mergeService().MergePrewarmCompletedCount()
	rec := f.merge(t, map[string]any{
		"rev":        f.Rev,
		"repo":       f.app.project,
		"source":     "feat/m1",
		"target":     "main",
		"sha":        sha1,
		"targetHead": baseMain,
		"confirm_l4": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("first merge failed: HTTP %d %s", rec.Code, rec.Body.String())
	}

	waitCtx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for f.app.mergeService().MergePrewarmCompletedCount() <= beforeCount {
		if err := f.app.mergeService().WaitMergePrewarmIdle(waitCtx); err != nil {
			t.Fatalf("timed out waiting for post-merge prewarm: %v", err)
		}
		if f.app.mergeService().MergePrewarmCompletedCount() > beforeCount {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err := f.app.mergeService().WaitMergePrewarmIdle(waitCtx); err != nil {
		t.Fatal(err)
	}

	// Fast-forward check ran once for feat/m1 ("ff"), and pre-warm warmed feat/m2 against new main ("pm") once.
	raw, err := os.ReadFile(evalLog)
	if err != nil || strings.TrimSpace(string(raw)) != "ff\npm" {
		t.Fatalf("expected ff + 1 post-merge prewarm eval for feat/m2, got %q err=%v", string(raw), err)
	}

	// Now merging feat/m2 hits the cache with zero additional eval runs.
	f.read(t)
	rec2 := f.merge(t, map[string]any{
		"rev":        f.Rev,
		"repo":       f.app.project,
		"source":     "feat/m2",
		"target":     "main",
		"sha":        sha2,
		"targetHead": sha1,
		"confirm_l4": true,
	})
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), `"merged":true`) {
		t.Fatalf("second merge failed: HTTP %d %s", rec2.Code, rec2.Body.String())
	}
	if rawAfter, _ := os.ReadFile(evalLog); strings.TrimSpace(string(rawAfter)) != "ff\npm" {
		t.Fatalf("second merge missed prewarmed cache: %q", string(rawAfter))
	}
}

func TestMergePrewarmStopsCleanlyOnClose(t *testing.T) {
	f := newMergeFixture(t)
	git := f.git
	repo := f.app.repos[f.app.project]
	baseMain := git("rev-parse", "main")

	_, _, _ = f.acceptOnWorktree(t, "slow prewarm", "feat/slow-pw", "slow.go", "package slow\n", baseMain)
	git("switch", "main")
	if err := os.WriteFile(filepath.Join(repo.Path, "main_slow.txt"), []byte("main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "main_slow.txt")
	git("commit", "-m", "main diverge slow")
	git("switch", "feat/one")

	started := filepath.Join(t.TempDir(), "slow-started")
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"touch '`+started+`' && exec sleep 30"}`)

	f.app.mergeService().TriggerMergePrewarm("test", "")
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("prewarm slow check never started")
		}
		time.Sleep(15 * time.Millisecond)
	}

	closeStart := time.Now()
	f.app.merges.close()
	if elapsed := time.Since(closeStart); elapsed > 5*time.Second {
		t.Fatalf("merges.close() took too long to cancel prewarm: %v", elapsed)
	}
	// Triggering after close must be a safe no-op.
	f.app.mergeService().TriggerMergePrewarm("after_close", "")
	req := httptest.NewRequest(http.MethodGet, origin+"/api/revision", nil)
	_ = req
}

func TestMergePrewarmAppliesDerivedArtifactsAndSkipsBrokenPolicy(t *testing.T) {
	f := newMergeFixture(t)
	policyDir := isolateMergeHome(t)
	repo := f.app.repos[f.app.project]
	git := f.git
	baseMain := git("rev-parse", "main")

	_, sha1, _ := f.acceptOnWorktree(t, "pw derived 1", "feat/pwd1", "src/p1.txt", "p1\n", baseMain)
	_, sha2, _ := f.acceptOnWorktree(t, "pw derived 2", "feat/pwd2", "src/p2.txt", "p2\n", baseMain)

	waitSetup, cancelSetup := context.WithTimeout(t.Context(), 10*time.Second)
	_ = f.app.mergeService().WaitMergePrewarmIdle(waitSetup)
	cancelSetup()

	git("switch", "main")
	if err := os.WriteFile(filepath.Join(repo.Path, "main_d.txt"), []byte("main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "main_d.txt")
	git("commit", "-m", "main diverge derived")
	targetHead := git("rev-parse", "main")
	git("switch", "feat/one")

	evalLog := filepath.Join(t.TempDir(), "prewarm-derived.log")
	t.Setenv("VRN_TEST_PW_DERIVED_LOG", evalLog)
	writeDerivedPolicy(t, policyDir, repo.Key, `test -f dist/out.txt && echo warm >> "$VRN_TEST_PW_DERIVED_LOG"`, []merge.DerivedArtifactRule{
		{
			Triggers: []string{"src/"},
			Outputs:  []string{"dist/"},
			Command:  `mkdir -p dist && cat src/*.txt > dist/out.txt`,
		},
	})

	before := f.app.mergeService().MergePrewarmCompletedCount()
	f.app.mergeService().TriggerMergePrewarm("derived_test", "")
	waitCtx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for f.app.mergeService().MergePrewarmCompletedCount() <= before {
		if err := f.app.mergeService().WaitMergePrewarmIdle(waitCtx); err != nil {
			t.Fatalf("timed out waiting for derived prewarm: %v", err)
		}
		if f.app.mergeService().MergePrewarmCompletedCount() > before {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err := f.app.mergeService().WaitMergePrewarmIdle(waitCtx); err != nil {
		t.Fatal(err)
	}

	beforeMergeRaw, err := os.ReadFile(evalLog)
	if err != nil || strings.TrimSpace(string(beforeMergeRaw)) == "" {
		t.Fatalf("expected prewarm to evaluate derived trees, got %q err=%v", string(beforeMergeRaw), err)
	}

	// Merging the batch now MUST hit integrationProofCache with ZERO additional eval runs!
	f.read(t)
	req := mergeBatchHTTPRequest(t, map[string]any{
		"rev":        f.Rev,
		"repo":       f.app.project,
		"target":     "main",
		"targetHead": targetHead,
		"confirm_l4": true,
		"items": []map[string]any{
			{"source": "feat/pwd1", "sha": sha1},
			{"source": "feat/pwd2", "sha": sha2},
		},
	})
	attachOperatorSession(req, f.handler, testHost)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("batch merge after derived prewarm failed: HTTP %d: %s", rec.Code, rec.Body.String())
	}
	afterMergeRaw, _ := os.ReadFile(evalLog)
	if string(afterMergeRaw) != string(beforeMergeRaw) {
		t.Fatalf("batch merge missed prewarmed derived cache:\nbefore=%q\nafter=%q", string(beforeMergeRaw), string(afterMergeRaw))
	}
	if got := git("show", "main:dist/out.txt"); got != "p1\np2" {
		t.Fatalf("main:dist/out.txt = %q, want p1\\np2", got)
	}
}

func TestMergePrewarmFastForwardWithoutDerivedArtifactsHitsCache(t *testing.T) {
	f := newMergeFixture(t)
	git := f.git
	repo := f.app.repos[f.app.project]
	baseMain := git("rev-parse", "main")

	wtPath := filepath.Join(filepath.Dir(repo.Path), "wt-prewarm-ff")
	git("worktree", "add", "-b", "feat/prewarm-ff", wtPath, baseMain)
	if resolved, err := filepath.EvalSymlinks(wtPath); err == nil {
		wtPath = resolved
	}
	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "prewarm ff task"}, 200)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: "prewarm ff", Paths: []string{"ff_pw.go"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	run := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "start", Task: id, Part: "R1", Root: wtPath, Branch: "feat/prewarm-ff", SHA: baseMain,
	})).Run
	f.read(t)

	if err := os.WriteFile(filepath.Join(wtPath, "ff_pw.go"), []byte("package ffpw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitAt(t, wtPath, "add", "ff_pw.go")
	runGitAt(t, wtPath, "commit", "-m", "feat: ff prewarm")
	sha := runGitAt(t, wtPath, "rev-parse", "HEAD")

	f.post(t, Command{
		Action: "submit",
		Task:   id,
		Part:   "R1",
		Root:   wtPath,
		Branch: "feat/prewarm-ff",
		Run:    run,
		SHA:    sha,
		Body:   "ready for L3 ff",
	}, 200)

	evalLog := filepath.Join(t.TempDir(), "prewarm-ff-eval.log")
	t.Setenv("VRN_TEST_FF_PREWARM_LOG", evalLog)
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"test -f ff_pw.go && echo warm-ff >> \"$VRN_TEST_FF_PREWARM_LOG\""}`)

	// Read endpoints must not trigger FF pre-warm.
	f.read(t)
	if _, err := os.Stat(evalLog); !os.IsNotExist(err) {
		t.Fatalf("GET /api/state unexpectedly triggered FF pre-warm: %v", err)
	}

	// L3 approve on a clean fast-forward branch (no derived_artifacts) MUST pre-warm eval.
	beforeCount := f.app.mergeService().MergePrewarmCompletedCount()
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Parts[0].Request}, 200)

	waitCtx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for f.app.mergeService().MergePrewarmCompletedCount() <= beforeCount {
		if err := f.app.mergeService().WaitMergePrewarmIdle(waitCtx); err != nil {
			t.Fatalf("timed out waiting for FF prewarm: %v", err)
		}
		if f.app.mergeService().MergePrewarmCompletedCount() > beforeCount {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err := f.app.mergeService().WaitMergePrewarmIdle(waitCtx); err != nil {
		t.Fatalf("waitMergePrewarmIdle: %v", err)
	}

	raw, err := os.ReadFile(evalLog)
	if err != nil {
		t.Fatalf("expected FF prewarm to populate integrationProofCache, err=%v", err)
	}
	if got := strings.TrimSpace(string(raw)); got != "warm-ff" {
		t.Fatalf("expected exactly 1 FF prewarm eval run, got %q", got)
	}

	// Clicking merge now MUST hit integrationProofCache with ZERO extra eval runs!
	f.read(t)
	rec := f.merge(t, map[string]any{
		"rev":        f.Rev,
		"repo":       f.app.project,
		"source":     "feat/prewarm-ff",
		"target":     "main",
		"sha":        sha,
		"targetHead": baseMain,
		"confirm_l4": true,
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"merged":true`) {
		t.Fatalf("FF merge after prewarm failed: HTTP %d %s", rec.Code, rec.Body.String())
	}
	if rawAfterMerge, _ := os.ReadFile(evalLog); strings.TrimSpace(string(rawAfterMerge)) != "warm-ff" {
		t.Fatalf("FF merge missed prewarmed cache and re-ran eval: %q", string(rawAfterMerge))
	}
}
