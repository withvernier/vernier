package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestDemoCommandDefaultsAndFlags(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("VRN_DEMO_DATA_DIR", "")

	origListen := isPortListeningFn
	isPortListeningFn = func(int) bool { return false }
	t.Cleanup(func() { isPortListeningFn = origListen })

	var gotArgs []string
	var gotMode string
	origRun := runDemoDeskFn
	runDemoDeskFn = func(ctx context.Context, subArgs []string, pgMode string, in io.Reader, out, errOut io.Writer) error {
		gotArgs = append([]string(nil), subArgs...)
		gotMode = pgMode
		return nil
	}
	t.Cleanup(func() { runDemoDeskFn = origRun })

	var out, errOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"demo"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn demo failed: %v", err)
	}
	wantData := filepath.Join(home, ".vernier-demo")
	if gotMode != "auto" {
		t.Fatalf("pgMode=%q want auto", gotMode)
	}
	joined := strings.Join(gotArgs, " ")
	for _, want := range []string{"-port 8792", "-data " + wantData, "-pg-mode auto"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("vrn demo args=%q missing %q", joined, want)
		}
	}
	if !strings.Contains(out.String(), "http://127.0.0.1:8792/#inbox") {
		t.Fatalf("unexpected banner: %s", out.String())
	}

	// Top-level --port is respected when subcommand --port is omitted.
	gotArgs = nil
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"--port", "8795", "demo", "-pg-mode", "system"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn --port 8795 demo failed: %v", err)
	}
	if gotMode != "system" || !strings.Contains(strings.Join(gotArgs, " "), "-port 8795") {
		t.Fatalf("unexpected override args=%v mode=%q", gotArgs, gotMode)
	}
}

func TestDemoResetSafetyAndOpenHook(t *testing.T) {
	origListen := isPortListeningFn
	isPortListeningFn = func(int) bool { return false }
	t.Cleanup(func() { isPortListeningFn = origListen })

	// Refuses to wipe an unrelated directory without desk.v1 marker.
	foreignDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(foreignDir, "keep.txt"), []byte("important"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	err := runWithProgram(t.Context(), "vrn", []string{"demo", "--data", foreignDir, "--reset"}, strings.NewReader(""), &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "desk.v1") {
		t.Fatalf("expected --reset to refuse foreign directory, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(foreignDir, "keep.txt")); statErr != nil {
		t.Fatalf("foreign file must not be deleted: %v", statErr)
	}

	// Removes a genuine Vernier demo directory containing desk.v1 and triggers --open.
	demoDir := filepath.Join(t.TempDir(), "demo-data")
	if err := os.MkdirAll(demoDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(demoDir, "desk.v1"), []byte("vernier"), 0600); err != nil {
		t.Fatal(err)
	}

	openedCh := make(chan string, 1)
	origOpen := openBrowserURLFn
	openBrowserURLFn = func(ctx context.Context, url string) error {
		openedCh <- url
		return nil
	}
	t.Cleanup(func() { openBrowserURLFn = origOpen })

	origProbe := probeDeskRevisionFn
	probeDeskRevisionFn = func(ctx context.Context, port int) (int64, int, error) {
		return 1, http.StatusOK, nil
	}
	t.Cleanup(func() { probeDeskRevisionFn = origProbe })

	origRun := runDemoDeskFn
	runDemoDeskFn = func(ctx context.Context, subArgs []string, pgMode string, in io.Reader, out, errOut io.Writer) error {
		select {
		case <-openedCh:
			openedCh <- "http://127.0.0.1:8794/#inbox"
		case <-time.After(2 * time.Second):
		}
		return nil
	}
	t.Cleanup(func() { runDemoDeskFn = origRun })

	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"demo", "--port", "8794", "--data", demoDir, "--reset", "--open"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn demo --reset --open failed: %v", err)
	}
	if _, statErr := os.Stat(demoDir); !os.IsNotExist(statErr) {
		t.Fatalf("expected demo dir to be cleaned on --reset, statErr=%v", statErr)
	}
	select {
	case url := <-openedCh:
		if url != "http://127.0.0.1:8794/#inbox" {
			t.Fatalf("opened url=%q want http://127.0.0.1:8794/#inbox", url)
		}
	default:
		t.Fatalf("expected --open to invoke browser opener")
	}
}

func TestDemoResetGuardsWorkingDirFlockAndPostmasterPID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("VRN_DEMO_DATA_DIR", "")

	// 1. Explicitly refuses ~/.vernier (even with desk.v1) and symlink/subpath to ~/.vernier.
	workDir := filepath.Join(home, ".vernier")
	if err := os.MkdirAll(filepath.Join(workDir, "repos", "demo"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "desk.v1"), []byte("vernier"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "repos", "demo", "desk.v1"), []byte("vernier"), 0600); err != nil {
		t.Fatal(err)
	}
	symToWork := filepath.Join(t.TempDir(), "sneaky-link")
	if err := os.Symlink(workDir, symToWork); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{workDir, symToWork, filepath.Join(workDir, "repos", "demo")} {
		err := resetDemoDataDir(target)
		if err == nil || !strings.Contains(err.Error(), "~/.vernier") {
			t.Fatalf("resetDemoDataDir(%q) = %v, want ~/.vernier refusal", target, err)
		}
	}
	if _, err := os.Stat(filepath.Join(workDir, "desk.v1")); err != nil {
		t.Fatalf("~/.vernier must remain intact: %v", err)
	}

	// 2. Refuses reset while another process/descriptor holds flock on desk.lock.
	lockedDir := filepath.Join(t.TempDir(), "locked-demo")
	if err := os.MkdirAll(lockedDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lockedDir, "desk.v1"), []byte("vernier"), 0600); err != nil {
		t.Fatal(err)
	}
	lockFile, err := os.OpenFile(filepath.Join(lockedDir, "desk.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lockFile.Close() })
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("flock setup failed: %v", err)
	}
	if err := resetDemoDataDir(lockedDir); err == nil || !strings.Contains(err.Error(), "desk.lock") {
		t.Fatalf("expected desk.lock refusal, got %v", err)
	}
	_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
	_ = lockFile.Close()

	// 3. Refuses reset while postgres/postmaster.pid points to a live PID.
	livePGDir := filepath.Join(t.TempDir(), "live-pg-demo")
	if err := os.MkdirAll(filepath.Join(livePGDir, "postgres"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(livePGDir, "desk.v1"), []byte("vernier"), 0600); err != nil {
		t.Fatal(err)
	}
	pidContent := strconv.Itoa(os.Getpid()) + "\n" + livePGDir + "\n"
	if err := os.WriteFile(filepath.Join(livePGDir, "postgres", "postmaster.pid"), []byte(pidContent), 0600); err != nil {
		t.Fatal(err)
	}
	if err := resetDemoDataDir(livePGDir); err == nil || !strings.Contains(err.Error(), "postmaster.pid") {
		t.Fatalf("expected postmaster.pid live refusal, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(livePGDir, "desk.v1")); err != nil {
		t.Fatalf("live PG dir must remain intact: %v", err)
	}

	// 4. Allows reset when postmaster.pid contains a dead/stale PID.
	if err := os.WriteFile(filepath.Join(livePGDir, "postgres", "postmaster.pid"), []byte("999999\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := resetDemoDataDir(livePGDir); err != nil {
		t.Fatalf("expected stale postmaster.pid reset to succeed, got %v", err)
	}
	if _, err := os.Stat(livePGDir); !os.IsNotExist(err) {
		t.Fatalf("expected stale demo dir to be removed, stat=%v", err)
	}
}

func TestDemoOpenRejectsBusyPortBeforeSpawningBrowser(t *testing.T) {
	origListen := isPortListeningFn
	isPortListeningFn = func(int) bool { return true }
	t.Cleanup(func() { isPortListeningFn = origListen })

	browserOpened := false
	origOpen := openBrowserURLFn
	openBrowserURLFn = func(ctx context.Context, url string) error {
		browserOpened = true
		return nil
	}
	t.Cleanup(func() { openBrowserURLFn = origOpen })

	deskRan := false
	origRun := runDemoDeskFn
	runDemoDeskFn = func(ctx context.Context, subArgs []string, pgMode string, in io.Reader, out, errOut io.Writer) error {
		deskRan = true
		return nil
	}
	t.Cleanup(func() { runDemoDeskFn = origRun })

	var out, errOut bytes.Buffer
	err := runWithProgram(t.Context(), "vrn", []string{"demo", "--open"}, strings.NewReader(""), &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "уже занят") {
		t.Fatalf("expected busy port error, got %v", err)
	}
	if browserOpened || deskRan {
		t.Fatalf("expected neither browser nor desk to run on busy port (open=%v desk=%v)", browserOpened, deskRan)
	}
}

func TestProbeDeskRevisionAvoids403WithMismatchedWorkToken(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("VRN_DATA_DIR", "")

	workToken := strings.Repeat("a", 48)
	demoToken := strings.Repeat("b", 48)
	if err := os.MkdirAll(filepath.Join(home, ".vernier"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".vernier", "operator.token"), []byte(workToken+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// Simulate vrn-desk auth: Bearer with wrong token -> 403; matching demo token or X-VRN-Actor: agent -> 200.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/revision" || r.Header.Get("X-VRN-Desk") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if auth := r.Header.Get("Authorization"); auth != "" {
			if auth == "Bearer "+demoToken {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte("42\n"))
				return
			}
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if strings.EqualFold(r.Header.Get("X-VRN-Actor"), "agent") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("42\n"))
			return
		}
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)
	port := srv.Listener.Addr().(*net.TCPAddr).Port

	// Case A: only mismatched ~/.vernier/operator.token exists -> falls back to agent on /api/revision (HTTP 200).
	rev, status, err := probeDeskRevision(t.Context(), port)
	if err != nil || status != http.StatusOK || rev != 42 {
		t.Fatalf("probeDeskRevision without demo token: rev=%d status=%d err=%v", rev, status, err)
	}

	// Case B: custom dataDir has matching operator.token -> succeeds directly with HTTP 200.
	customDemoDir := filepath.Join(t.TempDir(), "custom-demo")
	if err := os.MkdirAll(customDemoDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(customDemoDir, "operator.token"), []byte(demoToken+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	rev, status, err = probeDeskRevision(withProbeDataDir(t.Context(), customDemoDir), port)
	if err != nil || status != http.StatusOK || rev != 42 {
		t.Fatalf("probeDeskRevision with target dataDir token: rev=%d status=%d err=%v", rev, status, err)
	}

	// Case C: vrn --port <port> desk status succeeds with JSON output (no 403).
	var out, errOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"--port", strconv.Itoa(port), "desk", "status"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn desk status failed: %v (out=%s)", err, out.String())
	}
	if !strings.Contains(out.String(), `"ok":true`) || !strings.Contains(out.String(), `"rev":42`) {
		t.Fatalf("unexpected desk status output: %s", out.String())
	}
}

func TestBackupRestoreDryRunFindsPsqlFallbackWhenZonkyBinLacksClientTools(t *testing.T) {
	deskBin := filepath.Join(t.TempDir(), "vrn-desk-test")
	buildCmd := exec.CommandContext(t.Context(), "go", "build", "-o", deskBin, "../vrn-desk")
	if b, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build vrn-desk: %v\n%s", err, b)
	}

	// Create valid backup manifest + dump.sql.
	backupDir := t.TempDir()
	dumpData := []byte("-- test dump\n")
	if err := os.WriteFile(filepath.Join(backupDir, "dump.sql"), dumpData, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(dumpData)
	manifest := map[string]any{
		"version":        1,
		"created_at":     time.Now().UTC().Format(time.RFC3339Nano),
		"schema_version": 1,
		"dump_file":      "dump.sql",
		"sha256":         hex.EncodeToString(sum[:]),
		"size_bytes":     len(dumpData),
		"sanitized_dsn":  "host=/tmp/test port=5432 user=ctx_local dbname=postgres sslmode=disable",
	}
	rawManifest, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backupDir, "manifest.json"), rawManifest, 0600); err != nil {
		t.Fatal(err)
	}

	// Simulate Zonky portable VRN_PG_BIN containing only server tools, without psql/pg_dump.
	zonkyBin := filepath.Join(t.TempDir(), "zonky-bin")
	if err := os.MkdirAll(zonkyBin, 0755); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"postgres", "initdb", "pg_ctl"} {
		script := "#!/bin/sh\ntest \"$1\" = --version || exit 1\necho '" + tool + " (PostgreSQL) 17.12'\n"
		if err := os.WriteFile(filepath.Join(zonkyBin, tool), []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
	}

	// Provide a psql that records the version probe and refuses other calls.
	fallbackPathDir := filepath.Join(t.TempDir(), "pg-client-bin")
	if err := os.MkdirAll(fallbackPathDir, 0755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ntest \"$1\" = --version || exit 1\ntouch \"$HOME/psql-probed\"\necho 'psql (PostgreSQL) 17.12'\n"
	if err := os.WriteFile(filepath.Join(fallbackPathDir, "psql"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()

	cmd := exec.CommandContext(t.Context(), deskBin, "backup", "restore", "-backup", backupDir, "--dry-run")
	cmd.Env = []string{
		"HOME=" + home,
		"VRN_PG_BIN=" + zonkyBin,
		"PATH=" + fallbackPathDir + ":/usr/bin:/bin",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("vrn-desk backup restore --dry-run failed with fallback psql: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), `"verified": true`) && !strings.Contains(string(out), `"verified":true`) {
		t.Fatalf("unexpected dry-run backup restore output: %s", out)
	}
	if _, err := os.Stat(filepath.Join(home, "psql-probed")); err != nil {
		t.Fatalf("fallback psql was not probed: %v", err)
	}
}

func TestDemoRejectedForAgentAndShownInHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"--help"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn --help: %v", err)
	}
	if !strings.Contains(out.String(), "demo") {
		t.Fatalf("expected demo in vrn --help:\n%s", out.String())
	}

	for _, tc := range []struct {
		prog string
		args []string
	}{
		{"vrn", []string{"agent", "demo"}},
		{"vrn-agent", []string{"demo"}},
	} {
		out.Reset()
		err := runWithProgram(t.Context(), tc.prog, tc.args, strings.NewReader(""), &out, &errOut)
		if err == nil || !strings.Contains(err.Error(), "только оператору") {
			t.Fatalf("%s %v: expected operator-only error, got %v", tc.prog, tc.args, err)
		}
	}
}

func TestDeskNormalizePGModeFlag(t *testing.T) {
	_, args, err := normalizeDeskArgs(8791, []string{"--pg-mode", "system", "--pg-mode=managed"})
	if err != nil {
		t.Fatalf("normalizeDeskArgs: %v", err)
	}
	got := strings.Join(args, " ")
	if !strings.Contains(got, "-pg-mode system") || !strings.Contains(got, "-pg-mode=managed") {
		t.Fatalf("unexpected normalized args: %q", got)
	}
}

func TestMacosSyncScriptNoShellInjectionAndSwiftSecurity(t *testing.T) {
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	syncRaw, err := os.ReadFile(filepath.Join(repoRoot, "macos", "sync-app.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(syncRaw), `script = f"""`) || strings.Contains(string(syncRaw), `["/bin/bash", "-c"`) {
		t.Fatalf("macos/sync-app.sh must not interpolate paths into /bin/bash -c script")
	}
	buildRaw, err := os.ReadFile(filepath.Join(repoRoot, "macos", "build-app.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(buildRaw), "codesign --force --deep") {
		t.Fatalf("macos/build-app.sh must use bottom-up codesign without --deep")
	}

	swiftFiles, err := filepath.Glob(filepath.Join(repoRoot, "macos", "Sources", "*.swift"))
	if err != nil || len(swiftFiles) < 4 {
		t.Fatalf("expected split Swift sources in macos/Sources, got %v (err=%v)", swiftFiles, err)
	}
	for _, f := range swiftFiles {
		raw, rerr := os.ReadFile(f)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if lines := bytes.Count(raw, []byte{'\n'}); lines > 600 {
			t.Fatalf("%s has %d lines (> 600)", filepath.Base(f), lines)
		}
	}

	if runtime.GOOS != "darwin" {
		return
	}
	// sync-app.sh resolves the target's parent before matching its sibling stage.
	sandbox, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fakeRepo := filepath.Join(sandbox, "repo")
	for _, sub := range []string{"bin", "macos/Resources", "macos/scripts", "macos/Sources"} {
		if err := os.MkdirAll(filepath.Join(fakeRepo, sub), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, cp := range [][2]string{
		{"macos/sync-app.sh", "macos/sync-app.sh"},
		{"macos/scripts/app-destination.sh", "macos/scripts/app-destination.sh"},
		{"macos/scripts/build-extensions.sh", "macos/scripts/build-extensions.sh"},
		{"macos/scripts/swift-sources.sh", "macos/scripts/swift-sources.sh"},
		{"macos/Info.plist", "macos/Info.plist"},
		{"macos/Resources/Vernier.icns", "macos/Resources/Vernier.icns"},
	} {
		data, rerr := os.ReadFile(filepath.Join(repoRoot, cp[0]))
		if rerr != nil {
			t.Fatal(rerr)
		}
		if werr := os.WriteFile(filepath.Join(fakeRepo, cp[1]), data, 0755); werr != nil {
			t.Fatal(werr)
		}
	}
	// Stage a local Mach-O so the sync test exercises helper signing without a download.
	bundleStub := `#!/bin/bash
set -euo pipefail
mkdir -p "$1"
install -m 755 /usr/bin/true "$1/llama-server"
`
	if err := os.WriteFile(filepath.Join(fakeRepo, "macos", "scripts", "bundle-llama.sh"), []byte(bundleStub), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BUNDLE_LLAMA", "1")
	t.Setenv("DEVELOPER_ID", "-")
	t.Setenv("VERNIER_WAIT_PID", "")
	t.Setenv("VERNIER_WAIT_DESK_PID", "")

	// Copy a real Mach-O binary (/usr/bin/true) so codesign --verify --strict exercises real Mach-O signing.
	trueBin, err := os.ReadFile("/usr/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"vrn-desk", "vrn", "vrn-agent"} {
		if err := os.WriteFile(filepath.Join(fakeRepo, "bin", name), trueBin, 0755); err != nil {
			t.Fatal(err)
		}
	}

	pwnFile := filepath.Join(sandbox, "pwned")
	evilApp := filepath.Join(sandbox, `Test "$(touch `+pwnFile+`)" Vernier.app`)
	stage := prepareSyncSwap(t, fakeRepo, evilApp, trueBin)

	cmd := exec.CommandContext(t.Context(), "/bin/bash",
		filepath.Join(fakeRepo, "macos", "sync-app.sh"),
		"--apply-swap", stage, "--app-dst", evilApp, "--no-launch",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sync-app.sh --apply-swap failed: %v\n%s", err, out)
	}
	if _, err := os.Stat(pwnFile); !os.IsNotExist(err) {
		t.Fatalf("shell injection occurred: %s was created", pwnFile)
	}
	llamaServer := filepath.Join(evilApp, "Contents", "Helpers", "llama", "llama-server")
	if info, err := os.Stat(llamaServer); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		t.Fatalf("expected bundled llama-server executable at %q: %v", llamaServer, err)
	}
	verify := exec.CommandContext(t.Context(), "codesign", "--verify", "--strict",
		filepath.Join(evilApp, "Contents", "Helpers", "vrn-desk"),
		filepath.Join(evilApp, "Contents", "MacOS", "Vernier"),
		llamaServer,
		evilApp,
	)
	if out, err := verify.CombinedOutput(); err != nil {
		t.Fatalf("codesign --verify --strict failed: %v\n%s", err, out)
	}
}

// Exercise both sync phases synchronously so the test observes worker failures.
func prepareSyncSwap(t *testing.T, repo, target string, binary []byte) string {
	t.Helper()
	run := func(name string, args ...string) []byte {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %q failed: %v\n%s", name, args, err, out)
		}
		return out
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0755); err != nil {
			t.Fatal(err)
		}
	}
	contents := filepath.Join(target, "Contents")
	for _, dir := range []string{"MacOS", "Helpers", "Resources"} {
		if err := os.MkdirAll(filepath.Join(contents, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	run("cp", filepath.Join(repo, "macos/Info.plist"), contents)
	desk := filepath.Join(contents, "Helpers/vrn-desk")
	write(desk, binary)
	write(filepath.Join(contents, "MacOS/Vernier"), binary)
	run("codesign", "--force", "--sign", "-", desk)
	run("codesign", "--force", "--sign", "-", target)

	stage := filepath.Join(filepath.Dir(target), ".vernier-sync.12345678")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(stage, "original"), run("stat", "-f", "%d:%i", target))
	prepared := filepath.Join(stage, "Vernier.app")
	run("cp", "-R", target, prepared)
	// The minimal Swift fixture has no Shortcuts metadata to extract.
	write(filepath.Join(repo, "macos/Sources/Fixture.swift"), []byte("@main struct App { static func main() {} }\n"))
	write(filepath.Join(repo, "macos/scripts/extract-app-intents.sh"), []byte("#!/bin/bash\nexit 0\n"))
	run("/bin/bash", filepath.Join(repo, "macos/sync-app.sh"), "--skip-build", "--app-dst", prepared, "--no-launch")
	return stage
}
