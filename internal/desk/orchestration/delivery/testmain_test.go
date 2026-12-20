package delivery_test

import (
	"os"
	"testing"

	"vernier/internal/desk/desktest"
)

var pgSuite desktest.Suite

func TestMain(m *testing.M) {
	code := m.Run()
	pgSuite.Close()
	os.Exit(code)
}
