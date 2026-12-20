package merge_test

import (
	"os"
	"path/filepath"
	"testing"

	"vernier/internal/desk/desktest"
	"vernier/internal/desk/merge"
	"vernier/internal/gitcheck"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return desktest.RunGit(t, dir, args...)
}

func TestMergeRequiresExecutedGoTest(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "--template=", "-b", "main")
	for name, src := range map[string]string{"go.mod": "module example.com/skip\ngo 1.24\n", "example_test.go": `package skip
import "testing"
func TestIntegration(t *testing.T) {
 if testing.Short() { t.Skip("requires PostgreSQL") }
 t.Fatal("real test would fail")
}
func TestReady(t *testing.T){}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-m", "fixture")
	head := gitIn(t, dir, "rev-parse", "HEAD")
	repo := gitcheck.Repository{Key: "fixture", Branch: "main", Path: dir}
	for _, tc := range []struct {
		args string
		want bool
	}{
		{"-short -run ^TestIntegration$", false},
		{"-short -v -run ^TestIntegration$", false},
		{"-run ^TestIntegration$", false},
		{"-run ^TestReady$", true},
	} {
		cmd := "go test -count=1 " + tc.args + " ."
		s := merge.Suite{ID: cmd, Commands: []string{cmd}, Scenarios: []string{"integration"}}
		p, err := s.Run(repo)(t.Context(), head)
		if (err == nil) != tc.want || p.Passed != tc.want {
			t.Errorf("%q proof.passed=%v err=%v", cmd, p.Passed, err)
		}
	}
}
