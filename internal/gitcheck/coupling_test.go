package gitcheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestAnalyzeCommitCouplingThresholds(t *testing.T) {
	commits := [][]string{
		{"a.go", "b.go", "c.go"},
		{"a.go", "b.go"},
		{"a.go", "b.go"},
		{"a.go", "d.go"}, // b.go is 3/4 = 75% (>= 70%), c.go and d.go are 1/4 = 25%
		{"x.go", "y.go"},
		{"x.go", "y.go"}, // only 2 commits (< MinSupport=3)
	}

	got := AnalyzeCommitCoupling(commits, []string{"a.go", "x.go"}, CouplingOptions{})
	if len(got) != 1 {
		t.Fatalf("expected 1 coupled path, got %+v", got)
	}
	if got[0].Source != "a.go" || got[0].Target != "b.go" || got[0].CoCommits != 3 || got[0].SourceCommits != 4 {
		t.Fatalf("unexpected coupled path: %+v", got[0])
	}

	// Already covered by planned file or directory -> no warning
	gotCovered := AnalyzeCommitCoupling(commits, []string{"a.go", "b.go"}, CouplingOptions{})
	if len(gotCovered) != 0 {
		t.Fatalf("expected 0 coupled paths when b.go is already planned, got %+v", gotCovered)
	}
}

func TestDetectGitCouplingRealRepoAndCacheSpeed(t *testing.T) {
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	runGit("init", "-b", "main")
	for i := 1; i <= 4; i++ {
		write("pkg/api.go", "package pkg // v"+string(rune('0'+i))+"\n")
		write("pkg/router.go", "package pkg // v"+string(rune('0'+i))+"\n")
		if i == 1 {
			write("pkg/deleted.go", "package pkg\n")
		}
		runGit("add", ".")
		runGit("commit", "-m", "co-change commit")
	}

	coupled, err := DetectGitCoupling(t.Context(), dir, []string{"pkg/api.go"}, CouplingOptions{})
	if err != nil {
		t.Fatalf("DetectGitCoupling failed: %v", err)
	}
	if len(coupled) != 1 || coupled[0].Target != "pkg/router.go" || coupled[0].Confidence < 0.99 {
		t.Fatalf("expected pkg/router.go coupled at 100%%, got %+v", coupled)
	}

	// Warm call should hit HEAD-keyed cache and complete in well under 50ms.
	start := time.Now()
	coupled2, err := DetectGitCoupling(t.Context(), dir, []string{"pkg/api.go"}, CouplingOptions{})
	if err != nil {
		t.Fatalf("warm DetectGitCoupling failed: %v", err)
	}
	if len(coupled2) != 1 {
		t.Fatalf("expected cached result, got %+v", coupled2)
	}
	if elapsed := time.Since(start); elapsed > 20*time.Millisecond {
		t.Fatalf("warm DetectGitCoupling too slow: %v", elapsed)
	}
}
