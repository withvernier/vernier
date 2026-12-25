package reports_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"vernier/internal/desk/orchestration/reports"
)

func TestParseActivityWindow(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantDur time.Duration
		wantErr bool
	}{
		{"", "12h", 12 * time.Hour, false},
		{"12h", "12h", 12 * time.Hour, false},
		{"1h", "1h", time.Hour, false},
		{"6h", "6h", 6 * time.Hour, false},
		{"24H", "24h", 24 * time.Hour, false},
		{"7d", "", 0, true},
		{"bogus", "", 0, true},
	}
	for _, tc := range cases {
		got, dur, err := reports.ParseActivityWindow(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseActivityWindow(%q): expected error, got %q/%v", tc.in, got, dur)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseActivityWindow(%q): unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want || dur != tc.wantDur {
			t.Errorf("ParseActivityWindow(%q) = (%q, %v), want (%q, %v)", tc.in, got, dur, tc.want, tc.wantDur)
		}
	}
}

func TestClampActivityRunInterval(t *testing.T) {
	fromTS, toTS := int64(1000), int64(2000)
	end := func(v int64) *int64 { return &v }

	// Before window -> excluded.
	if _, _, ok := reports.ClampActivityRunInterval(100, end(900), fromTS, toTS); ok {
		t.Error("interval ending before fromTS must be excluded")
	}
	// After window -> excluded.
	if _, _, ok := reports.ClampActivityRunInterval(2100, end(2500), fromTS, toTS); ok {
		t.Error("interval starting after toTS must be excluded")
	}
	// Overlapping left and right -> clamped.
	s, e, ok := reports.ClampActivityRunInterval(500, end(2500), fromTS, toTS)
	if !ok || s != fromTS || e == nil || *e != toTS {
		t.Fatalf("clamped = (%d, %v, %v), want (%d, %d, true)", s, e, ok, fromTS, toTS)
	}
	// Active (open) run started before window -> start clamped, end remains nil.
	s, e, ok = reports.ClampActivityRunInterval(400, nil, fromTS, toTS)
	if !ok || s != fromTS || e != nil {
		t.Fatalf("open clamped = (%d, %v, %v), want (%d, nil, true)", s, e, ok, fromTS)
	}
	// Active run inside window -> preserved.
	s, e, ok = reports.ClampActivityRunInterval(1500, nil, fromTS, toTS)
	if !ok || s != 1500 || e != nil {
		t.Fatalf("open inner = (%d, %v, %v), want (1500, nil, true)", s, e, ok)
	}
}

func TestParseGitLogOutputMergeAndRegularAndWindowFilter(t *testing.T) {
	raw := "" +
		"aaaaaaa111111111111111111111111111111111\x1f1500\x1fparent1 parent2\x1fMerge branch 'feat/vrn-768-r1' into main\n" +
		"bbbbbbb222222222222222222222222222222222\x1f1200\x1fparent1\x1ffeat(desk): implement VRN-775 timeline\n" +
		"ccccccc333333333333333333333333333333333\x1f900\x1fparent1\x1fout of window commit\n" +
		"malformed line without separators\n"

	commits := reports.ParseGitLogOutput(raw, 1000, 2000)
	if len(commits) != 2 {
		t.Fatalf("len(commits) = %d, want 2 (%+v)", len(commits), commits)
	}
	// Sorted ascending by TS.
	if commits[0].ShortSHA != "bbbbbbb" || commits[0].IsMerge || commits[0].Task != "VRN-775" {
		t.Errorf("commits[0] = %+v, want regular commit VRN-775", commits[0])
	}
	if commits[1].ShortSHA != "aaaaaaa" || !commits[1].IsMerge || commits[1].Task != "VRN-768" {
		t.Errorf("commits[1] = %+v, want merge commit VRN-768", commits[1])
	}
}

func TestReadActivityTimelineEmptyAndSyntheticGitRepo(t *testing.T) {
	// Empty state with nil DB and empty repo path must never panic and returns empty non-nil slices.
	emptyResp, err := reports.ReadActivityTimeline(context.Background(), nil, "", "6h")
	if err != nil {
		t.Fatalf("ReadActivityTimeline empty: %v", err)
	}
	if emptyResp.Window != "6h" || emptyResp.Runs == nil || emptyResp.Commits == nil || emptyResp.Friction.Items == nil {
		t.Fatalf("expected initialized non-nil slices, got %+v", emptyResp)
	}

	// Synthetic temp git repo with 1 regular commit and 1 merge commit.
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(cmd.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("commit", "--allow-empty", "-m", "feat: VRN-775 base commit")
	runGit("checkout", "-b", "feat-side")
	runGit("commit", "--allow-empty", "-m", "feat: VRN-776 side work")
	runGit("checkout", "main")
	runGit("merge", "--no-ff", "feat-side", "-m", "Merge VRN-776 into main")

	resp, err := reports.ReadActivityTimeline(context.Background(), nil, filepath.Clean(dir), "1h")
	if err != nil {
		t.Fatalf("ReadActivityTimeline synthetic git: %v", err)
	}
	if len(resp.Commits) < 3 {
		t.Fatalf("expected >= 3 commits, got %d (%+v)", len(resp.Commits), resp.Commits)
	}
	merges := 0
	for _, c := range resp.Commits {
		if c.IsMerge {
			merges++
		}
	}
	if merges != 1 {
		t.Errorf("merge commits = %d, want 1", merges)
	}
}

func TestReadGitCommitsCacheHitSingleflightAndFreshCommitInvalidation(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	bucket := time.Now().UTC().Truncate(15 * time.Second)
	from := bucket.Add(-30 * time.Minute)
	to := bucket.Add(14 * time.Second)
	runGitAt := func(ts time.Time, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{
			"-C", dir,
			"-c", "user.name=Test",
			"-c", "user.email=test@example.invalid",
			"-c", "commit.gpgSign=false",
		}, args...)...)
		if !ts.IsZero() {
			stamp := ts.UTC().Format(time.RFC3339)
			cmd.Env = append(cmd.Environ(), "GIT_AUTHOR_DATE="+stamp, "GIT_COMMITTER_DATE="+stamp)
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	runGitAt(time.Time{}, "init", "--template=", "-b", "main")
	runGitAt(bucket.Add(-2*time.Minute), "commit", "--allow-empty", "-m", "feat: VRN-1227 initial cached commit")
	opts := reports.ActivityTimelineOptions{TargetBranch: "main"}

	// Pre-canceled context returns an empty non-nil slice without panicking.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if got := reports.ReadGitCommits(canceledCtx, dir, from, to, opts); got == nil || len(got) != 0 {
		t.Fatalf("canceled context: got %#v, want empty non-nil slice", got)
	}

	// Concurrent cold readers coalesce through singleflight without data races.
	_, missesBefore := reports.GitCommitsCacheStats()
	const workers = 8
	results := make([][]reports.ActivityTimelineCommit, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx] = reports.ReadGitCommits(ctx, dir, from, to, opts)
		}(i)
	}
	close(start)
	wg.Wait()

	for i, got := range results {
		if len(got) != 1 || got[0].Task != "VRN-1227" {
			t.Fatalf("worker %d: got %+v, want single VRN-1227 commit", i, got)
		}
	}
	hitsAfterBurst, missesAfterBurst := reports.GitCommitsCacheStats()
	if missesAfterBurst-missesBefore != 1 {
		t.Fatalf("expected singleflight cold burst to run git log once, misses delta = %d", missesAfterBurst-missesBefore)
	}

	// A follow-up call within the same 15s bucket hits cache and returns an isolated copy.
	cached := reports.ReadGitCommits(ctx, dir, from.Add(time.Second), to.Add(-time.Second), opts)
	if len(cached) != 1 || cached[0].Task != "VRN-1227" {
		t.Fatalf("cached read: got %+v, want single VRN-1227 commit", cached)
	}
	hitsAfterHit, missesAfterHit := reports.GitCommitsCacheStats()
	if hitsAfterHit <= hitsAfterBurst || missesAfterHit != missesAfterBurst {
		t.Fatalf("expected cache hit without new miss: hits %d->%d, misses %d->%d", hitsAfterBurst, hitsAfterHit, missesAfterBurst, missesAfterHit)
	}
	cached[0].Subject = "mutated-by-caller"
	again := reports.ReadGitCommits(ctx, dir, from, to, opts)
	if len(again) != 1 || again[0].Subject == "mutated-by-caller" {
		t.Fatalf("cached slice was mutated by caller: %+v", again)
	}

	// Adding a new commit on main changes the resolved HEAD SHA and is visible immediately for the exact same window.
	runGitAt(bucket.Add(-1*time.Minute), "commit", "--allow-empty", "-m", "feat: VRN-1228 fresh commit")
	fresh := reports.ReadGitCommits(ctx, dir, from, to, opts)
	if len(fresh) != 2 || fresh[0].Task != "VRN-1227" || fresh[1].Task != "VRN-1228" {
		t.Fatalf("fresh read after commit: got %+v, want [VRN-1227, VRN-1228]", fresh)
	}
	_, missesAfterFresh := reports.GitCommitsCacheStats()
	if missesAfterFresh != missesAfterHit+1 {
		t.Fatalf("expected fresh commit to miss cache once: misses %d->%d", missesAfterHit, missesAfterFresh)
	}
}

func TestReadActivityTimelineParallelDBAndGit(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-activity-parallel-")
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{
			"-C", dir,
			"-c", "user.name=Test",
			"-c", "user.email=test@example.invalid",
			"-c", "commit.gpgSign=false",
		}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	runGit("init", "--template=", "-b", "main")
	runGit("commit", "--allow-empty", "-m", "feat: VRN-1227 parallel timeline commit")

	resp, err := reports.ReadActivityTimeline(ctx, pool, dir, "1h")
	if err != nil {
		t.Fatalf("ReadActivityTimeline with DB+git: %v", err)
	}
	if len(resp.Commits) != 1 || resp.Commits[0].Task != "VRN-1227" {
		t.Fatalf("expected parallel git commit VRN-1227, got %+v", resp.Commits)
	}
	if resp.Runs == nil || resp.Friction.Items == nil {
		t.Fatalf("expected non-nil runs and friction items, got %+v", resp)
	}

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := reports.ReadActivityTimeline(canceledCtx, pool, dir, "1h"); err == nil {
		t.Fatal("expected error for canceled context with DB")
	}
}
