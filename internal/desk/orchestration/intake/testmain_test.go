package intake_test

import (
	"os"
	"testing"

	"vernier/internal/desk/desktest"
)

var pgSuite desktest.Suite

func TestMain(m *testing.M) {
	desktest.ChdirDesk()
	code := m.Run()
	pgSuite.Close()
	os.Exit(code)
}
