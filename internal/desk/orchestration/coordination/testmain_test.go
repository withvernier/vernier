package coordination_test

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"vernier/internal/desk/desktest"
)

var (
	pgSuite    desktest.Suite
	stateQuery string
)

func TestMain(m *testing.M) {
	_ = os.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	_ = os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	_ = os.Setenv("VRN_AUTO_BACKUP", "0")
	repoRoot := findRepoRoot()
	if repoRoot != "" {
		if raw, err := os.ReadFile(filepath.Join(repoRoot, "internal", "desk", "state.sql")); err == nil {
			stateQuery = string(raw)
		}
		_ = os.Chdir(filepath.Join(repoRoot, "internal", "desk"))
	}
	flag.Parse()
	code := m.Run()
	pgSuite.Close()
	os.Exit(code)
}

func findRepoRoot() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}
