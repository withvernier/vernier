package desk

import (
	"os"
	"testing"
)

// requireDeskPostgres gates both shared and private PG fixtures before any
// runtime lookup or initdb. In the full suite a missing cluster is still an error.
func requireDeskPostgres(t testing.TB) {
	t.Helper()
	if shouldSkipSharedPGBoot(testing.Short(), os.Getenv) {
		t.Skip("PostgreSQL integration test disabled by -short or VRN_SKIP_PG_TESTS")
	}
	if _, err := ensureSharedPGCluster(); err != nil {
		t.Fatalf("shared test PostgreSQL: %v", err)
	}
}
