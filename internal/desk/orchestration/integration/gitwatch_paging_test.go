package integration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"vernier/internal/gitcheck"
)

func initGitWatchPagingRepo(t *testing.T) (gitcheck.Repository, string, func(rel, content, msg string) string) {
	t.Helper()
	dir := t.TempDir()
	runTestGit(t, dir, "init", "--template=", "-b", "main")
	commitFile := func(rel, content, msg string) string {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		runTestGit(t, dir, "add", "--", rel)
		runTestGit(t, dir, "commit", "-m", msg)
		return runTestGit(t, dir, "rev-parse", "HEAD")
	}
	base := commitFile("README.md", "base\n", "chore: base")
	repo := gitcheck.Repository{Key: "paging-repo", Path: dir, Branch: "main"}
	return repo, base, commitFile
}

func createLinearWatchCommits(t *testing.T, commitFile func(rel, content, msg string) string, count int) []string {
	t.Helper()
	shas := make([]string, 0, count)
	for i := 1; i <= count; i++ {
		name := fmt.Sprintf("changes/c%03d.txt", i)
		sha := commitFile(name, fmt.Sprintf("commit %03d\n", i), fmt.Sprintf("feat: commit C%02d", i))
		shas = append(shas, sha)
	}
	return shas
}

func TestGitWatchPagingBoundaries(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		count     int
		wantPages []int
	}{
		{name: "exact_50", count: 50, wantPages: []int{50}},
		{name: "boundary_51", count: 51, wantPages: []int{50, 1}},
		{name: "multi_page_101", count: 101, wantPages: []int{50, 50, 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo, base, commitFile := initGitWatchPagingRepo(t)
			wantSHAs := createLinearWatchCommits(t, commitFile, tc.count)
			headSHA := wantSHAs[len(wantSHAs)-1]

			var (
				gotSHAs   []string
				pageSizes []int
				cursorSeq []string
				savedCur  = base
				commitIdx = 0
			)
			err := walkOOBCommitPages(t.Context(), repo, savedCur, headSHA, oobCommitPageSize, func(_ context.Context, page oobCommitPage) error {
				if page.NonFastForward {
					t.Fatalf("expected fast-forward page, got NonFastForward=true")
				}
				pageSizes = append(pageSizes, len(page.Commits))
				for _, c := range page.Commits {
					commitIdx++
					wantFile := fmt.Sprintf("changes/c%03d.txt", commitIdx)
					if !slices.Equal(c.Files, []string{wantFile}) {
						t.Fatalf("commit #%d (%s) files = %v, want [%s]", commitIdx, c.SHA, c.Files, wantFile)
					}
					gotSHAs = append(gotSHAs, c.SHA)
				}
				savedCur = page.CursorSHA
				cursorSeq = append(cursorSeq, savedCur)
				return nil
			})
			if err != nil {
				t.Fatalf("walkOOBCommitPages: %v", err)
			}
			if !slices.Equal(pageSizes, tc.wantPages) {
				t.Fatalf("page sizes = %v, want %v", pageSizes, tc.wantPages)
			}
			if !slices.Equal(gotSHAs, wantSHAs) {
				t.Fatalf("collected %d commits, want %d (first got=%s want=%s)", len(gotSHAs), len(wantSHAs), gotSHAs[0], wantSHAs[0])
			}
			if savedCur != headSHA {
				t.Fatalf("final cursor = %s, want head %s", savedCur, headSHA)
			}
			if len(cursorSeq) != len(tc.wantPages) || cursorSeq[0] != wantSHAs[tc.wantPages[0]-1] {
				t.Fatalf("unexpected cursor progression: %v", cursorSeq)
			}

			// Re-running from the final cursor is a no-op.
			extraPages := 0
			if err := walkOOBCommitPages(t.Context(), repo, savedCur, headSHA, oobCommitPageSize, func(context.Context, oobCommitPage) error {
				extraPages++
				return nil
			}); err != nil {
				t.Fatalf("second walk at head: %v", err)
			}
			if extraPages != 0 {
				t.Fatalf("expected 0 pages after cursor caught up, got %d", extraPages)
			}
		})
	}
}

func TestGitWatchPagingResumeAfterMidBatchStop(t *testing.T) {
	t.Parallel()
	t.Run("error_on_second_page_preserves_first_page_cursor", func(t *testing.T) {
		t.Parallel()
		repo, base, commitFile := initGitWatchPagingRepo(t)
		wantSHAs := createLinearWatchCommits(t, commitFile, 101)
		headSHA := wantSHAs[len(wantSHAs)-1]

		stopErr := errors.New("simulated page 2 failure")
		cursor := base
		var seen []string
		pageNum := 0

		err := walkOOBCommitPages(t.Context(), repo, cursor, headSHA, oobCommitPageSize, func(_ context.Context, page oobCommitPage) error {
			pageNum++
			if pageNum == 2 {
				return stopErr
			}
			for _, c := range page.Commits {
				seen = append(seen, c.SHA)
			}
			cursor = page.CursorSHA
			return nil
		})
		if !errors.Is(err, stopErr) {
			t.Fatalf("tick 1 err = %v, want %v", err, stopErr)
		}
		if pageNum != 2 {
			t.Fatalf("tick 1 invoked %d pages, want 2", pageNum)
		}
		if cursor != wantSHAs[49] {
			t.Fatalf("cursor after page 1 = %s, want C50 %s (must not jump to head %s)", cursor, wantSHAs[49], headSHA)
		}

		// Second tick resumes from C50 and catches up C51..C101 without skips or duplicates.
		var tick2Pages []int
		err = walkOOBCommitPages(t.Context(), repo, cursor, headSHA, oobCommitPageSize, func(_ context.Context, page oobCommitPage) error {
			tick2Pages = append(tick2Pages, len(page.Commits))
			for _, c := range page.Commits {
				seen = append(seen, c.SHA)
			}
			cursor = page.CursorSHA
			return nil
		})
		if err != nil {
			t.Fatalf("tick 2 err = %v", err)
		}
		if !slices.Equal(tick2Pages, []int{50, 1}) {
			t.Fatalf("tick 2 page sizes = %v, want [50 1]", tick2Pages)
		}
		if cursor != headSHA {
			t.Fatalf("cursor after tick 2 = %s, want head %s", cursor, headSHA)
		}
		if !slices.Equal(seen, wantSHAs) {
			t.Fatalf("combined SHAs mismatch: got %d, want %d", len(seen), len(wantSHAs))
		}
	})

	t.Run("context_cancel_between_pages_resumes_cleanly", func(t *testing.T) {
		t.Parallel()
		repo, base, commitFile := initGitWatchPagingRepo(t)
		wantSHAs := createLinearWatchCommits(t, commitFile, 101)
		headSHA := wantSHAs[len(wantSHAs)-1]

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		cursor := base
		var seen []string
		tick1Pages := 0
		err := walkOOBCommitPages(ctx, repo, cursor, headSHA, oobCommitPageSize, func(_ context.Context, page oobCommitPage) error {
			tick1Pages++
			for _, c := range page.Commits {
				seen = append(seen, c.SHA)
			}
			cursor = page.CursorSHA
			cancel()
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("tick 1 err = %v, want context.Canceled", err)
		}
		if tick1Pages != 1 {
			t.Fatalf("tick 1 pages = %d, want 1", tick1Pages)
		}
		if cursor != wantSHAs[49] {
			t.Fatalf("cursor after canceled tick = %s, want C50 %s", cursor, wantSHAs[49])
		}

		err = walkOOBCommitPages(t.Context(), repo, cursor, headSHA, oobCommitPageSize, func(_ context.Context, page oobCommitPage) error {
			for _, c := range page.Commits {
				seen = append(seen, c.SHA)
			}
			cursor = page.CursorSHA
			return nil
		})
		if err != nil {
			t.Fatalf("tick 2 err = %v", err)
		}
		if cursor != headSHA || !slices.Equal(seen, wantSHAs) {
			t.Fatalf("resume mismatch: cursor=%s want=%s seen=%d want=%d", cursor, headSHA, len(seen), len(wantSHAs))
		}
	})
}

func TestGitWatchPagingForcePushAndNonAncestorRewrite(t *testing.T) {
	t.Parallel()
	t.Run("rewind_and_rewrite_detected_as_non_fast_forward", func(t *testing.T) {
		t.Parallel()
		repo, base, commitFile := initGitWatchPagingRepo(t)
		commitFile("old1.txt", "old1\n", "old: one")
		oldCursor := commitFile("old2.txt", "old2\n", "old: two")

		// Force-push / rewind main back to base and create 12 rewritten commits.
		runTestGit(t, repo.Path, "reset", "--hard", base)
		rewritten := make([]string, 0, 12)
		for i := 1; i <= 12; i++ {
			sha := commitFile(fmt.Sprintf("rewritten/r%02d.txt", i), fmt.Sprintf("r%02d\n", i), fmt.Sprintf("rewrite: R%02d", i))
			rewritten = append(rewritten, sha)
		}
		newHead := rewritten[len(rewritten)-1]

		var (
			pages    []oobCommitPage
			gotSHAs  []string
			savedCur = oldCursor
		)
		err := walkOOBCommitPages(t.Context(), repo, oldCursor, newHead, oobCommitPageSize, func(_ context.Context, page oobCommitPage) error {
			pages = append(pages, page)
			for _, c := range page.Commits {
				gotSHAs = append(gotSHAs, c.SHA)
			}
			savedCur = page.CursorSHA
			return nil
		})
		if err != nil {
			t.Fatalf("walkOOBCommitPages non-ff: %v", err)
		}
		if len(pages) != 1 || !pages[0].NonFastForward {
			t.Fatalf("expected 1 NonFastForward page, got %d pages (nff=%v)", len(pages), len(pages) > 0 && pages[0].NonFastForward)
		}
		wantTail := rewritten[len(rewritten)-10:]
		if !slices.Equal(gotSHAs, wantTail) {
			t.Fatalf("non-ff commits = %v, want last 10 oldest-to-newest %v", gotSHAs, wantTail)
		}
		if savedCur != newHead {
			t.Fatalf("non-ff cursor = %s, want %s", savedCur, newHead)
		}
	})

	t.Run("canceled_context_does_not_misclassify_as_non_fast_forward", func(t *testing.T) {
		t.Parallel()
		repo, base, commitFile := initGitWatchPagingRepo(t)
		head := commitFile("one.txt", "1\n", "feat: one")

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		called := 0
		err := walkOOBCommitPages(ctx, repo, base, head, oobCommitPageSize, func(context.Context, oobCommitPage) error {
			called++
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if called != 0 {
			t.Fatalf("handlePage called %d times on canceled context", called)
		}
	})
}

func TestGitWatchPagingDAGHistory(t *testing.T) {
	t.Parallel()
	t.Run("three_way_merge_preserves_first_parent_paging", func(t *testing.T) {
		t.Parallel()
		repo, base, commitFile := initGitWatchPagingRepo(t)

		firstHalf := createLinearWatchCommits(t, commitFile, 25)
		runTestGit(t, repo.Path, "switch", "-c", "feat/side")
		commitFile("side/a.txt", "a\n", "side: a")
		commitFile("side/b.txt", "b\n", "side: b")
		runTestGit(t, repo.Path, "switch", "main")
		runTestGit(t, repo.Path, "merge", "--no-ff", "feat/side", "-m", "merge: feat/side")
		mergeSHA := runTestGit(t, repo.Path, "rev-parse", "HEAD")

		secondHalf := make([]string, 0, 30)
		for i := 26; i <= 55; i++ {
			sha := commitFile(fmt.Sprintf("changes/c%03d.txt", i), fmt.Sprintf("commit %03d\n", i), fmt.Sprintf("feat: commit C%02d", i))
			secondHalf = append(secondHalf, sha)
		}
		wantSHAs := append(append(slices.Clone(firstHalf), mergeSHA), secondHalf...)
		headSHA := wantSHAs[len(wantSHAs)-1]

		var (
			gotSHAs    []string
			pageSizes  []int
			mergeFiles []string
		)
		err := walkOOBCommitPages(t.Context(), repo, base, headSHA, oobCommitPageSize, func(_ context.Context, page oobCommitPage) error {
			if page.NonFastForward {
				t.Fatal("expected fast-forward DAG paging")
			}
			pageSizes = append(pageSizes, len(page.Commits))
			for _, c := range page.Commits {
				gotSHAs = append(gotSHAs, c.SHA)
				if c.SHA == mergeSHA {
					mergeFiles = c.Files
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walkOOBCommitPages DAG: %v", err)
		}
		if !slices.Equal(pageSizes, []int{50, 6}) {
			t.Fatalf("page sizes = %v, want [50 6]", pageSizes)
		}
		if !slices.Equal(gotSHAs, wantSHAs) {
			t.Fatalf("DAG SHAs mismatch: got %d want %d", len(gotSHAs), len(wantSHAs))
		}
		if !slices.Equal(mergeFiles, []string{"side/a.txt", "side/b.txt"}) {
			t.Fatalf("merge files = %v, want [side/a.txt side/b.txt]", mergeFiles)
		}
	})

	t.Run("foxtrot_merge_pages_without_truncating_first_page", func(t *testing.T) {
		t.Parallel()
		repo, _, commitFile := initGitWatchPagingRepo(t)
		runTestGit(t, repo.Path, "switch", "-c", "feat/foxtrot")
		sideSHAs := createLinearWatchCommits(t, commitFile, 55)

		runTestGit(t, repo.Path, "switch", "main")
		base := commitFile("main_base.txt", "main\n", "main: base")

		// Merge main into feat/foxtrot and advance main so base is reachable only via second parent.
		runTestGit(t, repo.Path, "switch", "feat/foxtrot")
		runTestGit(t, repo.Path, "merge", "--no-ff", "main", "-m", "merge: foxtrot")
		mergeSHA := runTestGit(t, repo.Path, "rev-parse", "HEAD")
		runTestGit(t, repo.Path, "branch", "-f", "main", mergeSHA)

		wantSHAs := append(slices.Clone(sideSHAs), mergeSHA)
		var (
			gotSHAs   []string
			pageSizes []int
		)
		err := walkOOBCommitPages(t.Context(), repo, base, mergeSHA, oobCommitPageSize, func(_ context.Context, page oobCommitPage) error {
			if page.NonFastForward {
				t.Fatal("expected ancestor foxtrot merge to stay fast-forward")
			}
			pageSizes = append(pageSizes, len(page.Commits))
			for _, c := range page.Commits {
				gotSHAs = append(gotSHAs, c.SHA)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walkOOBCommitPages foxtrot: %v", err)
		}
		if !slices.Equal(pageSizes, []int{50, 6}) {
			t.Fatalf("foxtrot page sizes = %v, want [50 6]", pageSizes)
		}
		if !slices.Equal(gotSHAs, wantSHAs) {
			t.Fatalf("foxtrot SHAs mismatch: got %d want %d", len(gotSHAs), len(wantSHAs))
		}
	})
}
