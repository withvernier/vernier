package desk

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/pgops"
)

func TestPGOpenDemoWithoutPGCtlInPathPreservesSystemPG17(t *testing.T) {
	requireDeskPostgres(t)
	// Locate real PostgreSQL 17 before stripping PATH so we can also verify
	// fallback on hosts with non-standard PG17 install directories.
	origRes, err := pgops.ResolveLocal(t.Context())
	if err != nil {
		t.Fatalf("resolve host PostgreSQL 17: %v", err)
	}
	realBin := origRes.BinDir
	if sharedPG != nil {
		realBin = sharedPG.BinDir()
	}

	// Expose only git. On Linux /bin may also expose pg_config via /usr/bin.
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("git unavailable: %v", err)
	}
	cleanPathDir := t.TempDir()
	if err := os.Symlink(gitPath, filepath.Join(cleanPathDir, "git")); err != nil {
		t.Fatalf("symlink git: %v", err)
	}
	t.Setenv("PATH", cleanPathDir)
	t.Setenv("VRN_PG_BIN", "")
	t.Setenv("VRN_PG_NO_DOWNLOAD", "1")

	for _, tool := range []string{"pg_config", "pg_ctl", "initdb"} {
		if p, lookErr := exec.LookPath(tool); lookErr == nil {
			t.Fatalf("expected %s to be absent from clean PATH, found %s", tool, p)
		}
	}

	// Strict system mode rejects missing pg_ctl in PATH.
	t.Setenv("VRN_PG_MODE", "system")
	if _, openErr := Open(t.Context(), filepath.Join(t.TempDir(), "sys-fail"), "", "main"); openErr == nil || !strings.Contains(openErr.Error(), "VRN_PG_MODE=system") {
		t.Fatalf("expected missing system PostgreSQL error, got %v", openErr)
	}

	// Only installations in the resolver's search list can be discovered without PATH.
	t.Setenv("VRN_PG_MODE", "auto")
	if !slices.Contains(pgops.DefaultBinDirs(), realBin) {
		t.Setenv("VRN_PG_BIN", realBin)
	}
	dataDir, err := os.MkdirTemp("/tmp", "vrn-demo-zeroconfig-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
	if err := os.Chmod(dataDir, 0700); err != nil {
		t.Fatalf("chmod: %v", err)
	}

	app, err := Open(t.Context(), dataDir, "", "main")
	if err != nil {
		t.Fatalf("Open demo without pg_ctl in PATH failed: %v", err)
	}
	defer app.Close()
	if app.pg.Source == "path" {
		t.Fatalf("expected non-path PG resolution without pg_ctl in PATH, got %q", app.pg.Source)
	}
}
