package transaction_test

import (
	"os"
	"testing"

	"vernier/internal/desk/desktest"
)

var (
	pgSuite    desktest.Suite
	stateQuery string
)

func TestMain(m *testing.M) {
	if raw, err := os.ReadFile("../state.sql"); err == nil {
		stateQuery = string(raw)
	}
	code := m.Run()
	pgSuite.Close()
	os.Exit(code)
}
