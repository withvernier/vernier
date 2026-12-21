package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
