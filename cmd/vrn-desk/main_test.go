package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/coordinator/acp"
	"vernier/internal/desk"
	"vernier/internal/desk/plugindesk"
	"vernier/internal/runtimeconfig"
)

func TestMain(m *testing.M) {
	_ = os.Setenv("VRN_AUTO_BACKUP", "0")
	if socketDir := strings.TrimSpace(os.Getenv("VRN_TEST_PG_SOCKET")); socketDir != "" {
		shimBin := filepath.Join(socketDir, "shim", "bin")
		if fi, err := os.Stat(filepath.Join(shimBin, "pg_ctl")); err == nil && !fi.IsDir() {
			_ = os.Setenv("VRN_PG_BIN", shimBin)
		}
	}
	os.Exit(m.Run())
}

func newTestDeskDataDir(t *testing.T, prefix string) string {
	t.Helper()
	dataDir, err := os.MkdirTemp("/tmp", prefix)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dataDir, 0700); err != nil {
		_ = os.RemoveAll(dataDir)
		t.Fatal(err)
	}
	// Registered before app.Close so LIFO cleanup stops PostgreSQL before removing dataDir.
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
	return dataDir
}

func TestResolveServeAddressesAndLoopbackEnforcement(t *testing.T) {
	bind, host, err := resolveServeAddresses("", 8791, "")
	if err != nil || bind != "127.0.0.1:8791" || host != "" {
		t.Fatalf("unexpected default addresses: bind=%q host=%q err=%v", bind, host, err)
	}

	bind, host, err = resolveServeAddresses("0.0.0.0", 8791, "")
	if err != nil || bind != "0.0.0.0:8791" || host != "127.0.0.1:8791" {
		t.Fatalf("unexpected docker addresses: bind=%q host=%q err=%v", bind, host, err)
	}

	bind, host, err = resolveServeAddresses("0.0.0.0", 8791, "localhost:8791")
	if err != nil || bind != "0.0.0.0:8791" || host != "localhost:8791" {
		t.Fatalf("unexpected explicit localhost public-host: bind=%q host=%q err=%v", bind, host, err)
	}

	if _, _, err := resolveServeAddresses("192.168.1.5", 8791, ""); err == nil {
		t.Fatal("expected arbitrary listen interface to be rejected")
	}
	if _, _, err := resolveServeAddresses("0.0.0.0", 8791, "evil.example:8791"); err == nil {
		t.Fatal("expected non-loopback public-host to be rejected")
	}
}

func TestReadinessProbe(t *testing.T) {
	const defaultHost = "127.0.0.1:8791"
	const customHost = "127.0.0.1:9456"

	for _, tt := range []struct {
		name, publicHost, requestHost, method, path string
		wantStatus                                  int
		wantDelegated                               bool
	}{
		{"default port", defaultHost, defaultHost, http.MethodGet, "/readyz", http.StatusNoContent, false},
		{"custom public port", customHost, customHost, http.MethodGet, "/readyz", http.StatusNoContent, false},
		{"internal port rejected", customHost, defaultHost, http.MethodGet, "/readyz", http.StatusForbidden, false},
		{"foreign host rejected", customHost, "evil.example:9456", http.MethodGet, "/readyz", http.StatusForbidden, false},
		{"post rejected", customHost, customHost, http.MethodPost, "/readyz", http.StatusMethodNotAllowed, false},
		{"api remains delegated", customHost, customHost, http.MethodGet, "/api/state", http.StatusForbidden, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			delegated := false
			handler := withReadinessProbe(tt.publicHost, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				delegated = true
				w.WriteHeader(http.StatusForbidden)
			}))
			req := httptest.NewRequest(tt.method, "http://127.0.0.1:8791"+tt.path, nil)
			req.Host = tt.requestHost
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tt.wantStatus || delegated != tt.wantDelegated {
				t.Fatalf("got status %d, delegated %t; want %d, delegated %t", rec.Code, delegated, tt.wantStatus, tt.wantDelegated)
			}
			if !delegated && (rec.Body.Len() != 0 || rec.Header().Get("Set-Cookie") != "" || rec.Header().Get(desk.HeaderRepoHash) != "") {
				t.Fatalf("probe leaked response data: %v %q", rec.Header(), rec.Body.String())
			}
		})
	}
}

func TestDockerLoopbackHostHeaderAndPackagingFiles(t *testing.T) {
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_EMBED_URL", "")

	dataDir := newTestDeskDataDir(t, "ctx-docker-host-")
	app, err := desk.Open(t.Context(), dataDir, "", "main")
	if err != nil {
		t.Fatalf("desk.Open failed: %v", err)
	}
	t.Cleanup(app.Close)

	_, expectedHost, err := resolveServeAddresses("0.0.0.0", 8791, "127.0.0.1:8791")
	if err != nil {
		t.Fatal(err)
	}
	handler := withReadinessProbe(expectedHost, app.Handler(expectedHost))

	// Allowed loopback Host header succeeds with operator token.
	okReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8791/api/state", nil)
	okReq.Host = "127.0.0.1:8791"
	okReq.Header.Set("X-VRN-Desk", "1")
	okReq.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	okRec := httptest.NewRecorder()
	handler.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for loopback Host, got %d: %s", okRec.Code, okRec.Body.String())
	}

	unauthReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8791/api/state", nil)
	unauthReq.Header.Set("X-VRN-Desk", "1")
	unauthRec := httptest.NewRecorder()
	handler.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without authorization, got %d", unauthRec.Code)
	}

	// Foreign Host header is rejected with 403 even when listening on 0.0.0.0.
	badReq := httptest.NewRequest(http.MethodGet, "http://evil.example:8791/api/state", nil)
	badReq.Host = "evil.example:8791"
	badReq.Header.Set("X-VRN-Desk", "1")
	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for foreign Host, got %d", badRec.Code)
	}

	// Verify Dockerfile and docker-compose.yml enforce non-root, loopback port publish, and semantic ollama profile.
	repoRoot := filepath.Clean(filepath.Join("..", ".."))
	dockerfile, err := os.ReadFile(filepath.Join(repoRoot, "Dockerfile"))
	if err != nil {
		t.Fatalf("read Dockerfile: %v", err)
	}
	dfText := string(dockerfile)
	if !strings.Contains(dfText, "postgres:17") || !strings.Contains(dfText, "USER postgres") {
		t.Fatalf("Dockerfile must use postgres:17 runtime and non-root USER postgres")
	}

	for _, want := range []string{
		"VRN_DOCKER_PUBLIC_HOST=127.0.0.1:8791",
		`-H "Host: ${VRN_DOCKER_PUBLIC_HOST}" http://127.0.0.1:8791/readyz`,
	} {
		if !strings.Contains(dfText, want) {
			t.Fatalf("Dockerfile missing probe configuration %q", want)
		}
	}

	compose, err := os.ReadFile(filepath.Join(repoRoot, "docker-compose.yml"))
	if err != nil {
		t.Fatalf("read docker-compose.yml: %v", err)
	}
	composeText := string(compose)
	for _, want := range []string{"127.0.0.1:", "profiles:", "semantic", "ollama:", "VRN_EMBED_URL"} {
		if !strings.Contains(composeText, want) {
			t.Fatalf("docker-compose.yml missing required token %q", want)
		}
	}
}

func setupStaleBinaryRepo(t *testing.T) (repoDir, deskMain, webApp, headSHA, fakeBin string, older, newer time.Time) {
	t.Helper()
	repoDir = t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repoDir, "-c", "core.hooksPath=/dev/null", "-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "--template=", "-b", "main")
	deskMain = filepath.Join(repoDir, "cmd", "vrn-desk", "main.go")
	webApp = filepath.Join(repoDir, "web", "src", "App.tsx")
	for p, body := range map[string]string{
		deskMain: "package main\n",
		webApp:   "export const App = () => null;\n",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	runGit("add", ".")
	runGit("commit", "-m", "initial vernier sources")
	headSHA = runGit("rev-parse", "HEAD")

	fakeBin = filepath.Join(t.TempDir(), "vrn-desk")
	if err := os.WriteFile(fakeBin, []byte("bin"), 0755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second).Add(2 * time.Second)
	older = now.Add(-10 * time.Minute)
	newer = now.Add(10 * time.Minute)
	for _, item := range []struct {
		path string
		ts   time.Time
	}{
		{fakeBin, now},
		{deskMain, older},
		{webApp, older},
	} {
		if err := os.Chtimes(item.path, item.ts, item.ts); err != nil {
			t.Fatal(err)
		}
	}
	return repoDir, deskMain, webApp, headSHA, fakeBin, older, newer
}

func TestDeskBuildInfoAndAPIStateBinaryStale(t *testing.T) {
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_EMBED_URL", "")

	prevVersion, prevCommit, prevTime := buildVersion, buildCommit, buildTime
	t.Cleanup(func() {
		buildVersion, buildCommit, buildTime = prevVersion, prevCommit, prevTime
		desk.SetBuildInfo(desk.BuildInfo{})
	})

	buildVersion = "v1.2.3"
	buildCommit = "abcdef123456"
	buildTime = "2026-12-15T20:00:00Z"
	gotInfo := resolveDeskBuildInfo()
	if gotInfo.Version != "v1.2.3" || gotInfo.Commit != "abcdef123456" || gotInfo.BuildTime != "2026-12-15T20:00:00Z" {
		t.Fatalf("unexpected resolveDeskBuildInfo: %+v", gotInfo)
	}

	repoDir, deskMain, webApp, headSHA, fakeBin, older, newer := setupStaleBinaryRepo(t)
	dataDir := newTestDeskDataDir(t, "vrn-desk-stale-")
	app, err := desk.OpenProject(t.Context(), dataDir, repoDir, "main")
	if err != nil {
		t.Fatalf("desk.OpenProject failed: %v", err)
	}
	t.Cleanup(app.Close)
	handler := app.Handler("127.0.0.1:8791")

	fetchState := func(asAgent bool) (bool, string, bool) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8791/api/state", nil)
		req.Host = "127.0.0.1:8791"
		req.Header.Set("X-VRN-Desk", "1")
		if asAgent {
			req.Header.Set("X-VRN-Actor", "agent")
		} else {
			req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/state (agent=%v): HTTP %d %s", asAgent, rec.Code, rec.Body.String())
		}
		var doc map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatalf("decode /api/state: %v", err)
		}
		staleVal, ok := doc["binary_stale"].(bool)
		if !ok {
			t.Fatalf("missing boolean binary_stale field in /api/state: %v", doc)
		}
		reasonRaw, hasReason := doc["binary_stale_reason"]
		reasonStr, _ := reasonRaw.(string)
		return staleVal, reasonStr, hasReason
	}

	desk.SetBuildInfo(desk.BuildInfo{Version: "v1.0.0", Commit: headSHA[:7], ExePath: fakeBin})
	if stale, reason, hasReason := fetchState(false); stale || hasReason || reason != "" {
		t.Fatalf("expected fresh binary_stale=false without reason, got stale=%v hasReason=%v reason=%q", stale, hasReason, reason)
	}

	desk.SetBuildInfo(desk.BuildInfo{Version: "v1.0.0", Commit: "0000000", ExePath: fakeBin})
	if stale, reason, _ := fetchState(false); !stale || !strings.Contains(reason, "0000000") {
		t.Fatalf("expected stale=true on commit mismatch, got stale=%v reason=%q", stale, reason)
	}
	if agentStale, _, _ := fetchState(true); !agentStale {
		t.Fatal("expected agent /api/state to also report binary_stale=true")
	}

	if err := os.Chtimes(webApp, newer, newer); err != nil {
		t.Fatal(err)
	}
	desk.SetBuildInfo(desk.BuildInfo{Version: "v1.0.0", Commit: headSHA[:7], ExePath: fakeBin})
	if stale, reason, _ := fetchState(false); !stale || !strings.Contains(reason, "web/src/App.tsx") {
		t.Fatalf("expected stale=true for newer web/src/App.tsx, got stale=%v reason=%q", stale, reason)
	}

	if err := os.Chtimes(webApp, older, older); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(deskMain, newer, newer); err != nil {
		t.Fatal(err)
	}
	desk.SetBuildInfo(desk.BuildInfo{Version: "v1.0.0", Commit: headSHA[:7], ExePath: fakeBin})
	if stale, reason, _ := fetchState(false); !stale || !strings.Contains(reason, "cmd/vrn-desk/main.go") {
		t.Fatalf("expected stale=true for newer cmd/vrn-desk/main.go, got stale=%v reason=%q", stale, reason)
	}
}

func TestOpenProjectAutoDetectsDevelopBranch(t *testing.T) {
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_EMBED_URL", "")

	repoDir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", repoDir, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgSign=false",
			"-c", "user.name=Test", "-c", "user.email=test@example.invalid",
		}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "--template=", "-b", "develop")
	runGit("commit", "--allow-empty", "-m", "init: develop only repo")

	dataDir := newTestDeskDataDir(t, "vrn-desk-auto-branch-")
	app, err := desk.OpenProject(t.Context(), dataDir, repoDir, "")
	if err != nil {
		t.Fatalf("desk.OpenProject with empty branch on develop-only repo failed: %v", err)
	}
	t.Cleanup(app.Close)

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8791/api/state", nil)
	req.Host = "127.0.0.1:8791"
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	rec := httptest.NewRecorder()
	app.Handler("127.0.0.1:8791").ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/state: HTTP %d %s", rec.Code, rec.Body.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode /api/state: %v", err)
	}
	if !strings.Contains(rec.Body.String(), `"develop"`) {
		t.Fatalf("expected /api/state to reference auto-detected branch develop, got: %s", rec.Body.String())
	}

	demoDir := newTestDeskDataDir(t, "vrn-desk-demo-auto-")
	demoApp, err := desk.Open(t.Context(), demoDir, "", "")
	if err != nil {
		t.Fatalf("desk.Open demo with empty branch failed: %v", err)
	}
	t.Cleanup(demoApp.Close)
}

func TestWriteServeErrorMachineReadableProjectConflict(t *testing.T) {
	var conflictBuf bytes.Buffer
	conflictErr := desk.ErrDataDirProjectMismatch
	exitCode := writeServeError(&conflictBuf, conflictErr)
	if exitCode != exitCodeProjectDirConflict {
		t.Fatalf("expected exit code %d, got %d", exitCodeProjectDirConflict, exitCode)
	}
	lines := strings.Split(strings.TrimSpace(conflictBuf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected JSON marker line plus human message, got %d lines: %q", len(lines), conflictBuf.String())
	}
	var parsed structuredDeskError
	if err := json.Unmarshal([]byte(lines[0]), &parsed); err != nil {
		t.Fatalf("first line must be valid JSON: %v (line=%q)", err, lines[0])
	}
	if parsed.Error != errCodeProjectDirConflict {
		t.Fatalf("expected vrn_error=%q, got %q", errCodeProjectDirConflict, parsed.Error)
	}
	if !strings.Contains(parsed.Message, "каталог привязан к другому проекту") {
		t.Fatalf("expected human message in JSON payload, got %q", parsed.Message)
	}
	if lines[1] != conflictErr.Error() {
		t.Fatalf("expected intact human-readable message on stderr, got %q", lines[1])
	}

	var genericBuf bytes.Buffer
	genericExit := writeServeError(&genericBuf, errors.New("listen tcp4: address already in use"))
	if genericExit != 1 {
		t.Fatalf("expected generic exit code 1, got %d", genericExit)
	}
	if strings.Contains(genericBuf.String(), `"vrn_error"`) {
		t.Fatalf("generic error should not emit vrn_error marker: %q", genericBuf.String())
	}
	if !strings.Contains(genericBuf.String(), "address already in use") {
		t.Fatalf("expected generic human message, got %q", genericBuf.String())
	}
}

func TestClassifyServeError(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
		exit int
	}{
		{nil, "", 0},
		{desk.ErrDataDirProjectMismatch, errCodeProjectDirConflict, exitCodeProjectDirConflict},
		{errors.Join(errors.New("open"), desk.ErrDataDirProjectMismatch), errCodeProjectDirConflict, exitCodeProjectDirConflict},
		{errors.New("каталог привязан к другому проекту"), "", 1},
	} {
		if c, e := classifyServeError(tc.err); c != tc.code || e != tc.exit {
			t.Fatalf("classifyServeError(%v) = (%q, %d), want (%q, %d)", tc.err, c, e, tc.code, tc.exit)
		}
	}
}

func TestOpenProjectConflictEmitsStructuredMarker(t *testing.T) {
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_EMBED_URL", "")

	initRepo := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		run := func(args ...string) {
			cmd := exec.CommandContext(t.Context(), "git", append([]string{
				"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgSign=false",
				"-c", "user.name=Test", "-c", "user.email=test@example.invalid",
			}, args...)...)
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		run("init", "--template=", "-b", "main")
		run("commit", "--allow-empty", "-m", "init")
		return dir
	}

	repoA := initRepo(t)
	repoB := initRepo(t)
	dataDir := newTestDeskDataDir(t, "vrn-desk-conflict-")

	appA, err := desk.OpenProject(t.Context(), dataDir, repoA, "main")
	if err != nil {
		t.Fatalf("desk.OpenProject repoA failed: %v", err)
	}
	appA.Close()

	_, err = desk.OpenProject(t.Context(), dataDir, repoB, "main")
	if err == nil {
		t.Fatal("expected project directory conflict when opening repoB on repoA dataDir")
	}
	code, exitCode := classifyServeError(err)
	if code != errCodeProjectDirConflict || exitCode != exitCodeProjectDirConflict {
		t.Fatalf("expected (%q, %d), got (%q, %d) for err=%v", errCodeProjectDirConflict, exitCodeProjectDirConflict, code, exitCode, err)
	}
	var out bytes.Buffer
	if got := writeServeError(&out, err); got != exitCodeProjectDirConflict {
		t.Fatalf("expected exit code %d, got %d", exitCodeProjectDirConflict, got)
	}
	if !strings.Contains(out.String(), `"vrn_error":"project_dir_conflict"`) {
		t.Fatalf("expected structured conflict JSON marker, got %q", out.String())
	}
}

func TestResolveServeRuntimeEnvWiringWithoutProcessEnvMutation(t *testing.T) {
	t.Setenv("VRN_PG_MODE", "")
	t.Setenv("VRN_TRUSTED_MCP_ORIGINS", "")
	t.Cleanup(func() {
		runtimeconfig.SetCurrentSnapshot(nil)
		acp.SetDefaultTrustedMCPOrigins(nil)
		coordinator.SetDefaultPromptsDir("")
		coordinator.SetDefaultContainerMode(false)
	})

	cfgPath := writePrivateRuntimeYAML(t, `server:
  port: 9444
  mcp_allowed_origins:
    - "https://mcp-yaml.example"
database:
  mode: "auto"
plugins:
  dir: "/srv/plugins-yaml"
  custom_dir: "/srv/custom-yaml"
  pins_file: "/srv/pins.json"
  allow_custom: true
coordinator:
  config_dir: "/srv/coord-cfg"
`)

	opts, pluginCfg, pgMode, allowExplicit, helpShown, err := parseDeskServeFlags(
		t.TempDir(),
		[]string{
			"-config", cfgPath,
			"-pg-mode", "SYSTEM",
			"-mcp-allowed-origins", "https://mcp-cli.example:8443",
			"-plugins-dir", "/srv/plugins-cli",
		},
		io.Discard,
		io.Discard,
	)
	if err != nil || helpShown {
		t.Fatalf("parseDeskServeFlags failed: help=%v err=%v", helpShown, err)
	}
	if opts.ConfigPath != cfgPath || opts.Port != 0 || pgMode != "SYSTEM" || allowExplicit {
		t.Fatalf("unexpected parsed flags: opts=%+v pgMode=%q allowExplicit=%v", opts, pgMode, allowExplicit)
	}
	opts.LookupEnv = mapLookup(nil)

	resolved, wiredPlugins, err := resolveServeRuntime(opts, pluginCfg, allowExplicit, pgMode)
	if err != nil {
		t.Fatalf("resolveServeRuntime: %v", err)
	}
	if got := os.Getenv("VRN_PG_MODE"); got != "" {
		t.Fatalf("VRN_PG_MODE leaked into process env: %q", got)
	}
	if got := os.Getenv("VRN_TRUSTED_MCP_ORIGINS"); got != "" {
		t.Fatalf("VRN_TRUSTED_MCP_ORIGINS leaked into process env: %q", got)
	}
	if resolved.DatabaseMode != string(desk.PGModeSystem) || resolved.BindAddr != "127.0.0.1:9444" {
		t.Fatalf("unexpected resolved runtime: mode=%q bind=%q", resolved.DatabaseMode, resolved.BindAddr)
	}
	if snap := runtimeconfig.CurrentSnapshot(); snap == nil || snap.Config.Database.Mode != string(desk.PGModeSystem) {
		t.Fatalf("CurrentSnapshot not updated with pgMode: %+v", snap)
	} else if prov := snap.ProvenanceFor("database.mode"); prov.Kind != runtimeconfig.SourceFlag || prov.Source != "flag:--pg-mode" {
		t.Fatalf("unexpected database.mode provenance: %+v", prov)
	}
	if mode, err := desk.PGModeFromEnv(); err != nil || mode != desk.PGModeSystem {
		t.Fatalf("desk.PGModeFromEnv() = (%q, %v), want system", mode, err)
	}
	if got := acp.TrustedMCPOriginsFromEnv(); !slices.Equal(got, []string{"https://mcp-cli.example:8443"}) {
		t.Fatalf("TrustedMCPOriginsFromEnv() = %v, want [https://mcp-cli.example:8443]", got)
	}
	if err := acp.ValidateReadOnlyMCPServers([]acp.MCPServerConfig{{Name: "ok", Type: "http", URL: "https://mcp-cli.example:8443/mcp", ReadOnly: true}}); err != nil {
		t.Fatalf("expected allowlisted MCP origin to pass validation: %v", err)
	}
	if err := acp.ValidateReadOnlyMCPServers([]acp.MCPServerConfig{{Name: "bad", Type: "http", URL: "https://untrusted.example/mcp", ReadOnly: true}}); err == nil {
		t.Fatal("expected untrusted MCP origin to be rejected")
	}
	if wiredPlugins.PluginsDir != "/srv/plugins-cli" || wiredPlugins.CustomDir != "/srv/custom-yaml" || wiredPlugins.PinsFile != "/srv/pins.json" || !wiredPlugins.AllowCustom {
		t.Fatalf("unexpected wiredPlugins: %+v", wiredPlugins)
	}
	deskOpts := buildDeskOptions(resolved, &wiredPlugins)
	if deskOpts.RuntimeConfig == nil || deskOpts.RuntimeConfig.Database.Mode != string(desk.PGModeSystem) || deskOpts.Plugins != &wiredPlugins {
		t.Fatalf("unexpected buildDeskOptions: %+v", deskOpts)
	}
	if _, _, err := resolveServeRuntime(opts, plugindesk.PluginConfig{}, false, "invalid-mode"); err == nil {
		t.Fatal("expected invalid --pg-mode to fail closed")
	}
}

func TestDeskEntrypointHasNoDirectOSEnvCalls(t *testing.T) {
	fset := token.NewFileSet()
	forbidden := map[string]bool{"Getenv": true, "LookupEnv": true, "Setenv": true, "Unsetenv": true, "Environ": true}
	for _, name := range []string{"main.go", "env_wiring.go", "remote_config.go"} {
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "os" && forbidden[sel.Sel.Name] {
				t.Errorf("%s:%d: forbidden direct os.%s in cmd/vrn-desk production entrypoint", name, fset.Position(sel.Pos()).Line, sel.Sel.Name)
			}
			return true
		})
	}
}
