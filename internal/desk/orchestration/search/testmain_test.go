package search_test

import (
	"flag"
	"os"
	"testing"

	"vernier/internal/desk/desktest"
)

var pgSuite desktest.Suite

func TestMain(m *testing.M) {
	_ = os.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	_ = os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	_ = os.Setenv("VRN_AUTO_BACKUP", "0")
	desktest.ChdirDesk()
	flag.Parse()
	code := m.Run()
	pgSuite.Close()
	os.Exit(code)
}
