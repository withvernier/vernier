package integration

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/desk/merge"
	"vernier/internal/gitcheck"
)

func initFastSingleTestRepo(t *testing.T) (gitcheck.Repository, func(...string) string) {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "base.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "base.txt")
	run("commit", "-m", "init")
	return gitcheck.Repository{Key: "repo1", Path: dir, Branch: "main"}, run
}

func TestPreemptMergePrewarmCancelsActivePassWithoutStoppingWorker(t *testing.T) {
	t.Parallel()
	var pw mergePrewarmer
	parentCtx, parentCancel := context.WithCancel(t.Context())
	defer parentCancel()

	pw.mu.Lock()
	passCtx, passCancel := pw.beginPassLocked(parentCtx)
	pw.mu.Unlock()
	defer passCancel()

	if err := passCtx.Err(); err != nil {
		t.Fatalf("expected active pass context, got %v", err)
	}

	pw.preempt()

	select {
	case <-passCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("expected passCtx to be canceled by preempt()")
	}
	if err := parentCtx.Err(); err != nil {
		t.Fatalf("parent worker context must remain alive after preempt, got %v", err)
	}

	// Nil-safe Service.PreemptMergePrewarm
	var nilSvc *Service
	nilSvc.PreemptMergePrewarm()
	(&Service{}).PreemptMergePrewarm()
}

func TestScopePendingAndIntegrationForSingleMerge(t *testing.T) {
	t.Parallel()
	repo, git := initFastSingleTestRepo(t)
	targetHead := git("rev-parse", "main")

	// Branch 1: stacked 2 commits (R1 + R2)
	git("switch", "-c", "feat/stacked", targetHead)
	if err := os.WriteFile(filepath.Join(repo.Path, "r1.txt"), []byte("r1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "r1.txt")
	git("commit", "-m", "r1")
	r1SHA := git("rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(repo.Path, "r2.txt"), []byte("r2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "r2.txt")
	git("commit", "-m", "r2")
	r2SHA := git("rev-parse", "HEAD")

	// Branch 2: unrelated merge_due branch
	git("switch", "-c", "feat/other", targetHead)
	if err := os.WriteFile(filepath.Join(repo.Path, "other.txt"), []byte("other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "other.txt")
	git("commit", "-m", "other")
	otherSHA := git("rev-parse", "HEAD")

	git("switch", "main")

	pending := map[string]*gitcheck.Candidate{
		r1SHA:    {Branches: []string{"feat/stacked"}, Tasks: []string{"VRN-10"}},
		r2SHA:    {Branches: []string{"feat/stacked"}, Tasks: []string{"VRN-10"}},
		otherSHA: {Branches: []string{"feat/other"}, Tasks: []string{"VRN-20"}},
	}
	input := MergeRequest{
		Repo:       repo.Key,
		Target:     "main",
		TargetHead: targetHead,
		Source:     "feat/stacked",
		SHA:        r2SHA,
	}

	scoped := scopePendingForSingleMerge(t.Context(), repo, input, pending)
	if len(scoped) != 2 {
		t.Fatalf("expected 2 commits in stacked chain (R1+R2), got %d: %v", len(scoped), scoped)
	}
	if scoped[r1SHA] == nil || scoped[r2SHA] == nil {
		t.Fatalf("expected both R1 and R2 in scoped pending, got %v", scoped)
	}
	if scoped[otherSHA] != nil {
		t.Fatalf("expected unrelated branch %s to be excluded from scoped pending", otherSHA)
	}

	// Verify integrationForSingleMerge matches full Integrations on the target branch
	// while omitting batch-compatibility annotations.
	snap := integrationStateView{
		Tasks: []integrationTaskView{
			{
				Number: 10,
				Repo:   repo.Key,
				Branch: "main",
				State:  "merge_due",
				Parts: []integrationPartView{
					{Request: 1, State: "accepted", Key: "R1", Commits: map[string]string{repo.Key: r1SHA}, Due: []string{repo.Key}},
					{Request: 2, State: "accepted", Key: "R2", Commits: map[string]string{repo.Key: r2SHA}, Due: []string{repo.Key}},
				},
				History: []integrationHistoryEntry{
					{ID: 1, Key: "R1", Decision: "approve", Commits: map[string]string{repo.Key: r1SHA}, Checkout: &struct{ Branch string }{Branch: "feat/stacked"}},
					{ID: 2, Key: "R2", Decision: "approve", Commits: map[string]string{repo.Key: r2SHA}, Checkout: &struct{ Branch string }{Branch: "feat/stacked"}},
				},
			},
			{
				Number: 20,
				Repo:   repo.Key,
				Branch: "main",
				State:  "merge_due",
				Parts: []integrationPartView{
					{Request: 3, State: "accepted", Key: "R1", Commits: map[string]string{repo.Key: otherSHA}, Due: []string{repo.Key}},
				},
				History: []integrationHistoryEntry{
					{ID: 3, Key: "R1", Decision: "approve", Commits: map[string]string{repo.Key: otherSHA}, Checkout: &struct{ Branch string }{Branch: "feat/other"}},
				},
			},
		},
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{
		Repositories: Repositories{
			Project: repo.Key,
			Repos:   map[string]gitcheck.Repository{repo.Key: repo},
		},
	}
	plan, ok := svc.integrationForSingleMerge(t.Context(), repo, input, raw)
	if !ok {
		t.Fatal("expected integrationForSingleMerge to find feat/stacked plan")
	}
	if !plan.CanMerge || plan.Source != "feat/stacked" || plan.SHA != r2SHA {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if !slices.Contains(plan.Commits, r1SHA) || !slices.Contains(plan.Commits, r2SHA) {
		t.Fatalf("expected both stacked commits in plan.Commits, got %v", plan.Commits)
	}
	if plan.BatchCompatible || plan.BatchSize != 0 {
		t.Fatalf("single-merge fast path must skip AnnotateBatchCompatibility, got compat=%v size=%d", plan.BatchCompatible, plan.BatchSize)
	}
}

func TestNotifyMergeCompletedDoesNotBlockForegroundWhenCallbackEmptyOrBusy(t *testing.T) {
	t.Parallel()
	var called atomic.Int32
	svc := &Service{
		OnMergeCompleted: func(_ context.Context, _ MergeCompletedEvent) {
			called.Add(1)
		},
	}
	repo := gitcheck.Repository{Key: "repo1", Path: t.TempDir(), Branch: "main"}
	// With DB==nil, resolveMergedEventMetadata runs inside the goroutine and exits cleanly without blocking.
	start := time.Now()
	svc.notifyMergeCompleted(t.Context(), repo, []int64{101}, true, 42)
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("notifyMergeCompleted blocked foreground for %v", elapsed)
	}
	// Wait briefly to confirm no panic and callback skipped when metadata is unavailable.
	time.Sleep(25 * time.Millisecond)
	if called.Load() != 0 {
		t.Fatalf("expected 0 callbacks when DB is nil, got %d", called.Load())
	}
}

func TestRevalidatePreparedPlanSingleFastOnUnrelatedRevAdvance(t *testing.T) {
	t.Parallel()
	if mergeLockApplyTimeout < 60*time.Second || mergeIntPlanTimeout < 25*time.Second {
		t.Fatalf("merge timeouts too tight for loaded hosts: lock=%v int=%v", mergeLockApplyTimeout, mergeIntPlanTimeout)
	}
	repo, git := initFastSingleTestRepo(t)
	targetHead := git("rev-parse", "main")
	git("switch", "-c", "feat/stacked", targetHead)
	if err := os.WriteFile(filepath.Join(repo.Path, "r1.txt"), []byte("r1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "r1.txt")
	git("commit", "-m", "r1")
	r1SHA := git("rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(repo.Path, "r2.txt"), []byte("r2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "r2.txt")
	git("commit", "-m", "r2")
	r2SHA := git("rev-parse", "HEAD")
	git("switch", "-c", "feat/other", targetHead)
	if err := os.WriteFile(filepath.Join(repo.Path, "other.txt"), []byte("other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "other.txt")
	git("commit", "-m", "other")
	otherSHA := git("rev-parse", "HEAD")
	git("switch", "main")

	raw, err := json.Marshal(map[string]any{
		"rev": 52,
		"tasks": []map[string]any{
			{
				"id":          "task-10",
				"number":      10,
				"repo":        repo.Key,
				"branch":      "main",
				"state":       "merge_due",
				"updated_rev": 40,
				"parts": []map[string]any{
					{"request": 1, "state": "accepted", "key": "R1", "commits": map[string]string{repo.Key: r1SHA}, "due": []string{repo.Key}},
					{"request": 2, "state": "accepted", "key": "R2", "commits": map[string]string{repo.Key: r2SHA}, "due": []string{repo.Key}},
				},
				"history": []map[string]any{
					{"id": 1, "key": "R1", "decision": "approve", "commits": map[string]string{repo.Key: r1SHA}, "checkout": map[string]string{"branch": "feat/stacked"}},
					{"id": 2, "key": "R2", "decision": "approve", "commits": map[string]string{repo.Key: r2SHA}, "checkout": map[string]string{"branch": "feat/stacked"}},
				},
			},
			{
				"id":          "task-20",
				"number":      20,
				"repo":        repo.Key,
				"branch":      "main",
				"state":       "merge_due",
				"updated_rev": 52,
				"parts": []map[string]any{
					{"request": 3, "state": "accepted", "key": "R1", "commits": map[string]string{repo.Key: otherSHA}, "due": []string{repo.Key}},
				},
				"history": []map[string]any{
					{"id": 3, "key": "R1", "decision": "approve", "commits": map[string]string{repo.Key: otherSHA}, "checkout": map[string]string{"branch": "feat/other"}},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := merge.ParseSnapshot(raw)
	if err != nil {
		t.Fatalf("ParseSnapshot: %v", err)
	}
	input := MergeRequest{
		Rev:            50,
		Repo:           repo.Key,
		Target:         "main",
		TargetHead:     targetHead,
		Source:         "feat/stacked",
		SHA:            r2SHA,
		UpdateCheckout: true,
	}
	svc := &Service{
		Repositories: Repositories{
			Project: repo.Key,
			Repos:   map[string]gitcheck.Repository{repo.Key: repo},
		},
	}
	plan, ok := svc.integrationForSingleMerge(t.Context(), repo, input, raw)
	if !ok {
		t.Fatal("expected initial integrationForSingleMerge plan")
	}
	prep := preparedMergeWithPins{
		rev:          50,
		expectedReqs: []int64{1, 2},
	}
	prep.Plan, prep.HasPlan = plan, true
	gotPlan, _, err := svc.revalidatePreparedPlanSingleFast(t.Context(), repo, raw, snap, input, prep)
	if err != nil {
		t.Fatalf("revalidatePreparedPlanSingleFast failed on unrelated rev advance: %v", err)
	}
	if gotPlan.SHA != r2SHA || !gotPlan.CanMerge {
		t.Fatalf("unexpected revalidated plan: %+v", gotPlan)
	}
}
