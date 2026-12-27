package gitcheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initDriftCacheTestRepo(t *testing.T) (Repository, func(...string) string) {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	write := func(rel, body string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("keep.go", "package keep\n")
	write("old.go", "package old\n")
	write("moved.go", "package moved\n")
	write("olddir/a.go", "package olddir\n")
	git("add", ".")
	git("commit", "-m", "initial")

	git("rm", "old.go")
	git("mv", "moved.go", "renamed.go")
	git("rm", "-r", "olddir")
	git("commit", "-m", "delete and rename")
	return Repository{Key: "repo1", Path: dir, Branch: "main"}, git
}

func TestPlanDriftCacheOnePassDetectsDeletesRenamesDirsAndNewFiles(t *testing.T) {
	t.Parallel()
	repo, git := initDriftCacheTestRepo(t)
	head := git("rev-parse", "main")
	cache := NewPlanDriftCache()

	scopes := [][]string{
		{"keep.go", "brand_new.go", "old.go", "moved.go", "olddir/"},
	}
	if err := cache.Prewarm(t.Context(), repo, head, scopes); err != nil {
		t.Fatalf("Prewarm: %v", err)
	}
	drifts, err := repo.CheckPlanPathDriftWithCache(t.Context(), "", head, scopes[0], cache)
	if err != nil {
		t.Fatalf("CheckPlanPathDriftWithCache: %v", err)
	}
	if len(drifts) != 3 {
		t.Fatalf("expected 3 drifts (old.go, moved.go, olddir/), got %+v", drifts)
	}
	byPath := map[string]PathDrift{}
	for _, d := range drifts {
		byPath[d.Path] = d
	}
	if byPath["old.go"].Kind != "deleted" {
		t.Fatalf("expected old.go deleted, got %+v", byPath["old.go"])
	}
	if byPath["moved.go"].Kind != "renamed" || byPath["moved.go"].NewPath != "renamed.go" {
		t.Fatalf("expected moved.go renamed -> renamed.go, got %+v", byPath["moved.go"])
	}
	if byPath["olddir/"].Kind != "deleted" {
		t.Fatalf("expected olddir/ deleted, got %+v", byPath["olddir/"])
	}
}

func TestPlanDriftCacheWarmDerivedHeadInheritsBaseAndTracksStackDelta(t *testing.T) {
	t.Parallel()
	repo, git := initDriftCacheTestRepo(t)
	mainHead := git("rev-parse", "main")

	git("switch", "-c", "feat/stack", mainHead)
	if err := os.WriteFile(filepath.Join(repo.Path, "stack_new.go"), []byte("package s\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("rm", "keep.go")
	git("add", "stack_new.go")
	git("commit", "-m", "stack changes")
	stackSHA := git("rev-parse", "HEAD")
	git("switch", "main")

	cache := NewPlanDriftCache()
	if err := cache.Prewarm(t.Context(), repo, mainHead, [][]string{{"old.go", "brand_new.go"}}); err != nil {
		t.Fatalf("Prewarm(main): %v", err)
	}
	if err := cache.WarmDerivedHead(t.Context(), repo, mainHead, stackSHA); err != nil {
		t.Fatalf("WarmDerivedHead: %v", err)
	}

	drifts, err := repo.CheckPlanPathDriftWithCache(t.Context(), "", stackSHA, []string{"stack_new.go", "keep.go", "old.go", "never_existed.go"}, cache)
	if err != nil {
		t.Fatalf("CheckPlanPathDriftWithCache(stack): %v", err)
	}
	if len(drifts) != 2 {
		t.Fatalf("expected 2 drifts on stack (keep.go, old.go), got %+v", drifts)
	}
	if drifts[0].Path != "keep.go" || drifts[1].Path != "old.go" {
		t.Fatalf("unexpected stack drifts: %+v", drifts)
	}
}
