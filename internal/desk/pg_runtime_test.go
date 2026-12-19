package desk

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ulikunitz/xz"
)

func makeFakePGBinDir(t *testing.T, dir, version string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	for _, tool := range []string{"postgres", "initdb", "pg_ctl"} {
		if err := writeFakePGTool(dir, tool, version); err != nil {
			t.Fatalf("write %s: %v", filepath.Join(dir, tool), err)
		}
	}
	return dir
}

func makeFakePGTool(t *testing.T, dir, tool, version string) {
	t.Helper()
	if err := writeFakePGTool(dir, tool, version); err != nil {
		t.Fatal(err)
	}
}

func writeFakePGTool(dir, tool, version string) error {
	script := "#!/bin/sh\nprintf '%s\\n' '" + tool + " (PostgreSQL) " + version + "'\n"
	return os.WriteFile(filepath.Join(dir, tool), []byte(script), 0700)
}

func makeTestPGJar(t *testing.T, files map[string]struct {
	mode int64
	body string
	link string
	kind byte
}) ([]byte, string) {
	t.Helper()
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	for name, spec := range files {
		kind := spec.kind
		if kind == 0 {
			kind = tar.TypeReg
		}
		hdr := &tar.Header{
			Name:     name,
			Mode:     spec.mode,
			Typeflag: kind,
			Linkname: spec.link,
		}
		if kind == tar.TypeReg {
			hdr.Size = int64(len(spec.body))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar header %s: %v", name, err)
		}
		if kind == tar.TypeReg {
			if _, err := tw.Write([]byte(spec.body)); err != nil {
				t.Fatalf("tar body %s: %v", name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}

	var xzBuf bytes.Buffer
	xw, err := xz.NewWriter(&xzBuf)
	if err != nil {
		t.Fatalf("xz writer: %v", err)
	}
	if _, err := xw.Write(tarBuf.Bytes()); err != nil {
		t.Fatalf("xz write: %v", err)
	}
	if err := xw.Close(); err != nil {
		t.Fatalf("xz close: %v", err)
	}

	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	fw, err := zw.Create("postgres-test.txz")
	if err != nil {
		t.Fatalf("zip create: %v", err)
	}
	if _, err := fw.Write(xzBuf.Bytes()); err != nil {
		t.Fatalf("zip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}

	sum := sha256.Sum256(zipBuf.Bytes())
	return zipBuf.Bytes(), hex.EncodeToString(sum[:])
}

func TestPGModeParsing(t *testing.T) {
	for _, tc := range []struct {
		in      string
		want    PGMode
		wantErr bool
	}{
		{"", PGModeAuto, false},
		{"auto", PGModeAuto, false},
		{"SYSTEM", PGModeSystem, false},
		{"managed", PGModeManaged, false},
		{"sqlite", "", true},
	} {
		got, err := ParsePGMode(tc.in)
		if (err != nil) != tc.wantErr {
			t.Fatalf("ParsePGMode(%q) err=%v wantErr=%v", tc.in, err, tc.wantErr)
		}
		if !tc.wantErr && got != tc.want {
			t.Fatalf("ParsePGMode(%q)=%q want %q", tc.in, got, tc.want)
		}
	}
}

func TestPGResolveTiersAndSystemMode(t *testing.T) {
	t.Setenv("VRN_PG_BIN", "")
	t.Setenv("VRN_PG_NO_DOWNLOAD", "")

	envDir := makeFakePGBinDir(t, filepath.Join(t.TempDir(), "env-bin"), "17.12")
	pathDir := makeFakePGBinDir(t, filepath.Join(t.TempDir(), "path-bin"), "17.12")
	localDir := makeFakePGBinDir(t, filepath.Join(t.TempDir(), "local-bin"), "17.12")

	// Tier 1: explicit VRN_PG_BIN wins over PATH and local.
	res, err := resolvePGBinDir(t.Context(), pgResolveOptions{
		Mode:               PGModeAuto,
		BinOverride:        envDir,
		PathEnv:            pathDir,
		UseExplicitPathEnv: true,
		LocalSearchDirs:    []string{localDir},
		CacheDir:           t.TempDir(),
	})
	if err != nil || res.Source != "env" || res.BinDir != envDir {
		t.Fatalf("Tier 1 env failed: res=%+v err=%v", res, err)
	}

	// Tier 1 invalid override fails fast instead of falling through.
	if _, err := resolvePGBinDir(t.Context(), pgResolveOptions{
		Mode:               PGModeAuto,
		BinOverride:        t.TempDir(),
		PathEnv:            pathDir,
		UseExplicitPathEnv: true,
		LocalSearchDirs:    []string{localDir},
		CacheDir:           t.TempDir(),
	}); err == nil {
		t.Fatalf("expected invalid VRN_PG_BIN to fail fast")
	}

	// Tier 2: direct initdb+pg_ctl in PATH (even without pg_config) wins over local.
	res, err = resolvePGBinDir(t.Context(), pgResolveOptions{
		Mode:               PGModeAuto,
		PathEnv:            pathDir,
		UseExplicitPathEnv: true,
		LocalSearchDirs:    []string{localDir},
		CacheDir:           t.TempDir(),
	})
	if err != nil || res.Source != "path" || res.BinDir != pathDir {
		t.Fatalf("Tier 2 path failed: res=%+v err=%v", res, err)
	}

	// Tier 2 strict system mode rejects empty PATH even when local dir exists.
	if _, err := resolvePGBinDir(t.Context(), pgResolveOptions{
		Mode:               PGModeSystem,
		PathEnv:            "",
		UseExplicitPathEnv: true,
		LocalSearchDirs:    []string{localDir},
		CacheDir:           t.TempDir(),
	}); err == nil || !strings.Contains(err.Error(), "VRN_PG_MODE=system") {
		t.Fatalf("expected system mode to reject missing PATH, got %v", err)
	}

	// Tier 3: empty PATH auto-discovers well-known local PG17 installation.
	res, err = resolvePGBinDir(t.Context(), pgResolveOptions{
		Mode:               PGModeAuto,
		PathEnv:            "",
		UseExplicitPathEnv: true,
		LocalSearchDirs:    []string{filepath.Join(t.TempDir(), "missing"), localDir},
		CacheDir:           t.TempDir(),
	})
	if err != nil || res.Source != "local" || res.BinDir != localDir {
		t.Fatalf("Tier 3 local failed: res=%+v err=%v", res, err)
	}
}

func TestPGResolveMatchesClusterAndSkipsMixedInstallations(t *testing.T) {
	t.Setenv("VRN_PG_BIN", "")
	newer := makeFakePGBinDir(t, t.TempDir(), "17.12")
	mixed := makeFakePGBinDir(t, t.TempDir(), "16.11")
	makeFakePGTool(t, mixed, "initdb", "16.12")
	older := makeFakePGBinDir(t, t.TempDir(), "16.11")
	data := t.TempDir()
	path := newer + string(os.PathListSeparator) + mixed + string(os.PathListSeparator) + older
	opts := pgResolveOptions{DataDir: data, Mode: PGModeSystem, PathEnv: path}

	fresh, err := resolvePGBinDir(t.Context(), opts)
	if err != nil || fresh.BinDir != newer {
		t.Fatalf("new cluster: %+v, %v", fresh, err)
	}
	filename := filepath.Join(data, "PG_VERSION")
	if err := os.WriteFile(filename, []byte("16\n"), 0600); err != nil {
		t.Fatal(err)
	}
	existing, err := resolvePGBinDir(t.Context(), opts)
	if err != nil || existing.BinDir != older {
		t.Fatalf("existing cluster: %+v, %v", existing, err)
	}
	opts.BinOverride = newer
	if _, err := resolvePGBinDir(t.Context(), opts); err == nil || !strings.Contains(err.Error(), "требуется PostgreSQL 16") {
		t.Fatalf("incompatible override: %v", err)
	}
	if err := os.WriteFile(filename, []byte("unknown\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolvePGBinDir(t.Context(), opts); err == nil || !strings.Contains(err.Error(), "PG_VERSION") {
		t.Fatalf("invalid cluster marker: %v", err)
	}
}

func TestPGResolveBundledRuntimeFromExecutable(t *testing.T) {
	t.Setenv("VRN_PG_BIN", "")
	helpers := filepath.Join(t.TempDir(), "Vernier.app", "Contents", "Helpers")
	bundled := makeFakePGBinDir(t, filepath.Join(helpers, "postgres", "bin"), "17.12")
	executable := filepath.Join(helpers, "vrn-desk")
	if err := os.WriteFile(executable, nil, 0700); err != nil {
		t.Fatal(err)
	}
	symlink := filepath.Join(t.TempDir(), "vrn-desk")
	if err := os.Symlink(executable, symlink); err != nil {
		t.Fatal(err)
	}
	opts := pgResolveOptions{
		GOOS: "darwin", ExecutablePath: symlink,
		UseExplicitPathEnv: true, LocalSearchDirs: []string{},
		CacheDir: t.TempDir(), DataDir: t.TempDir(),
	}
	expected, err := filepath.EvalSymlinks(bundled)
	if err != nil {
		t.Fatal(err)
	}
	res, err := resolvePGBinDir(t.Context(), opts)
	if err != nil || res.BinDir != expected || res.Source != "bundle" {
		t.Fatalf("bundled runtime: %+v, %v", res, err)
	}
	if err := os.WriteFile(filepath.Join(opts.DataDir, "PG_VERSION"), []byte("16\n"), 0600); err != nil {
		t.Fatal(err)
	}
	matching := makeFakePGBinDir(t, t.TempDir(), "16.12")
	opts.PathEnv = matching
	res, err = resolvePGBinDir(t.Context(), opts)
	if err != nil || res.BinDir != matching || res.Source != "path" {
		t.Fatalf("existing cluster requires matching PATH runtime: %+v, %v", res, err)
	}
}

func TestPGClientVersionSelection(t *testing.T) {
	primary := makeFakePGBinDir(t, t.TempDir(), "17.12")
	first, second := t.TempDir(), t.TempDir()
	makeFakePGTool(t, primary, "pg_dump", "16.12")
	makeFakePGTool(t, primary, "psql", "17.5")
	makeFakePGTool(t, first, "pg_dump", "18.5")
	makeFakePGTool(t, first, "psql", "16.12")
	makeFakePGTool(t, second, "pg_dump", "17.12")
	makeFakePGTool(t, second, "psql", "18.5")
	t.Setenv("PATH", first+string(os.PathListSeparator)+second)

	bin, err := resolvePGClientToolBinDir(t.Context(), primary, "pg_dump")
	if err != nil || bin != second {
		t.Fatalf("pg_dump: %q, %v", bin, err)
	}
	bin, err = resolvePGRestoreClient(t.Context(), primary, []byte("-- database dump\n\\restrict token\n"))
	if err != nil || bin != second {
		t.Fatalf("psql for restricted dump: %q, %v", bin, err)
	}
	bin, err = resolvePGRestoreClient(t.Context(), primary, []byte("-- old database dump\n"))
	if err != nil || bin != primary {
		t.Fatalf("psql for older dump: %q, %v", bin, err)
	}
}

func TestPGResolveManagedBootstrapVerifyAndCache(t *testing.T) {
	t.Setenv("VRN_PG_BIN", "")
	t.Setenv("VRN_PG_NO_DOWNLOAD", "")

	jarBytes, jarSHA := makeTestPGJar(t, map[string]struct {
		mode int64
		body string
		link string
		kind byte
	}{
		"bin/postgres": {mode: 0755, body: "#!/bin/sh\necho 'postgres (PostgreSQL) 17.12'\n"},
		"bin/initdb":   {mode: 0755, body: "#!/bin/sh\necho 'initdb (PostgreSQL) 17.12'\n"},
		"bin/pg_ctl":   {mode: 0755, body: "#!/bin/sh\necho 'pg_ctl (PostgreSQL) 17.12'\n"},
	})

	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if !strings.HasSuffix(r.URL.Path, "/embedded-postgres-binaries-test-plat/17.12.0/embedded-postgres-binaries-test-plat-17.12.0.jar") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(jarBytes)
	}))
	t.Cleanup(srv.Close)

	cacheDir := t.TempDir()
	art := &pgPortableArtifact{
		Platform: "test-plat",
		Version:  "17.12.0",
		SHA256:   jarSHA,
	}

	// First call downloads, verifies SHA-256, extracts atomically.
	res, err := resolvePGBinDir(t.Context(), pgResolveOptions{
		Mode:                 PGModeAuto,
		AllowManagedDownload: true,
		PathEnv:              "",
		UseExplicitPathEnv:   true,
		LocalSearchDirs:      []string{},
		CacheDir:             cacheDir,
		MirrorBaseURL:        srv.URL,
		ArtifactOverride:     art,
		HTTPClient:           srv.Client(),
	})
	if err != nil {
		t.Fatalf("managed bootstrap failed: %v", err)
	}
	if res.Source != "managed" || checkPGServer(t.Context(), res.BinDir, defaultPGMajor) != nil || hits != 1 {
		t.Fatalf("unexpected managed result: res=%+v hits=%d", res, hits)
	}

	// Second call hits local cache with 0 network requests.
	res2, err := resolvePGBinDir(t.Context(), pgResolveOptions{
		Mode:                 PGModeAuto,
		AllowManagedDownload: true,
		PathEnv:              "",
		UseExplicitPathEnv:   true,
		LocalSearchDirs:      []string{},
		CacheDir:             cacheDir,
		MirrorBaseURL:        srv.URL,
		ArtifactOverride:     art,
		HTTPClient:           srv.Client(),
	})
	if err != nil {
		t.Fatalf("cached resolve failed: %v", err)
	}
	if res2.Source != "cache" || res2.BinDir != res.BinDir || hits != 1 {
		t.Fatalf("expected cache reuse with 0 extra downloads: res2=%+v hits=%d", res2, hits)
	}
}

func TestPGResolveRejectsCorruptChecksumAndZipSlip(t *testing.T) {
	t.Setenv("VRN_PG_BIN", "")
	t.Setenv("VRN_PG_NO_DOWNLOAD", "")

	// 1. Corrupt SHA-256 is rejected before extraction.
	jarBytes, _ := makeTestPGJar(t, map[string]struct {
		mode int64
		body string
		link string
		kind byte
	}{
		"bin/postgres": {mode: 0755, body: "#!/bin/sh\necho 'postgres (PostgreSQL) 17.12'\n"},
		"bin/initdb":   {mode: 0755, body: "#!/bin/sh\necho 'initdb (PostgreSQL) 17.12'\n"},
		"bin/pg_ctl":   {mode: 0755, body: "#!/bin/sh\necho 'pg_ctl (PostgreSQL) 17.12'\n"},
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(jarBytes)
	}))
	t.Cleanup(srv.Close)

	_, err := resolvePGBinDir(t.Context(), pgResolveOptions{
		Mode:                 PGModeManaged,
		AllowManagedDownload: true,
		PathEnv:              "",
		UseExplicitPathEnv:   true,
		CacheDir:             t.TempDir(),
		MirrorBaseURL:        srv.URL,
		ArtifactOverride: &pgPortableArtifact{
			Platform: "test-plat",
			Version:  "17.12.0",
			SHA256:   strings.Repeat("0", 64),
		},
		HTTPClient: srv.Client(),
	})
	if err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected SHA-256 mismatch error, got %v", err)
	}

	// 2. Zip-slip traversal inside tar payload is rejected.
	evilJar, evilSHA := makeTestPGJar(t, map[string]struct {
		mode int64
		body string
		link string
		kind byte
	}{
		"../escape.txt": {mode: 0644, body: "pwned"},
	})
	evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(evilJar)
	}))
	t.Cleanup(evilSrv.Close)

	_, err = resolvePGBinDir(t.Context(), pgResolveOptions{
		Mode:                 PGModeManaged,
		AllowManagedDownload: true,
		PathEnv:              "",
		UseExplicitPathEnv:   true,
		CacheDir:             t.TempDir(),
		MirrorBaseURL:        evilSrv.URL,
		ArtifactOverride: &pgPortableArtifact{
			Platform: "test-plat",
			Version:  "17.12.0",
			SHA256:   evilSHA,
		},
		HTTPClient: evilSrv.Client(),
	})
	if err == nil || !strings.Contains(err.Error(), "небезопасный путь") {
		t.Fatalf("expected zip-slip rejection, got %v", err)
	}
}

func TestPGOpenDemoWithoutPGCtlInPathPreservesSystemPG17(t *testing.T) {
	requireDeskPostgres(t)
	// Locate real PostgreSQL 17 before stripping PATH so we can also verify
	// fallback on hosts with non-standard PG17 install directories.
	origRes, err := resolvePGBinDir(t.Context(), pgResolveOptions{
		Mode:                 PGModeAuto,
		AllowManagedDownload: false,
	})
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
	if !slices.Contains(defaultLocalPGDirs(runtime.GOOS, defaultPGMajor), realBin) {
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
	if app.pgSource == "path" {
		t.Fatalf("expected non-path PG resolution without pg_ctl in PATH, got %q", app.pgSource)
	}
}
