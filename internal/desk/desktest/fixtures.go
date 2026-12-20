package desktest

import (
	"fmt"
	"os"
	"path/filepath"
)

// Save the package directory before a test can call t.Chdir. Resolve inputs
// relative to the module, including for nested packages built with -trimpath.
var packageDir, packageDirErr = os.Getwd()

// The owner, not the client test binary, compiles the migrations and seed.
// During m.Run, ReadDir adds the directory and its entries' metadata to the
// Go test cache key. Track the sources of the templates, never the temporary
// socket or databases. ReadDir is shallow, so include extra migrations too.
func trackFixtureInputs(start string) error {
	root := start
	for {
		if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
			break
		} else if !os.IsNotExist(err) {
			return err
		}
		if root == filepath.Dir(root) {
			return fmt.Errorf("cannot locate go.mod from %s", start)
		}
		root = filepath.Dir(root)
	}
	for _, dir := range []string{
		"internal/desk",
		"internal/desk/dbgen",
		"internal/desk/sql/migrations",
		"internal/desk/sql/migrations/extra",
		"internal/desk/sql/schema",
		"internal/gitcheck",
	} {
		if _, err := os.ReadDir(filepath.Join(root, dir)); err != nil {
			return fmt.Errorf("track PostgreSQL fixture inputs: %w", err)
		}
	}
	return nil
}
