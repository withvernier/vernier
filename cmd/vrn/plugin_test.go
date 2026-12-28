package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"vernier/internal/codexrules"
	"vernier/internal/plugins"
)

func setupPluginTestServer(t *testing.T) (*httptest.Server, string, *pluginMockState) {
	t.Helper()
	st := &pluginMockState{
		token: "test-operator-token-0123456789abcdef0123456789abcdef",
		info: pluginInfo{
			ID:           "demo.sync",
			DisplayName:  "Demo Sync",
			Version:      "1.2.3",
			Origin:       "custom",
			State:        "idle",
			Enabled:      true,
			Capabilities: []string{"sync.read"},
			SandboxMode:  "seatbelt",
			ConfigSchema: pluginConfigSchema{Fields: []pluginConfigField{
				{Key: "endpoint", Type: "url", Required: true},
				{Key: "retries", Type: "integer"},
				{Key: "api_key", Type: "secret", Secret: true, Required: true},
			}},
			Config:  map[string]any{"endpoint": "https://example.com", "retries": 3, "api_key": "SHOULD_BE_STRIPPED"},
			Secrets: map[string]pluginSecretStatus{"api_key": {Configured: true, UpdatedAt: "2026-12-26T00:00:00Z"}},
		},
		testOK: true,
	}
	lat := int64(14)
	st.info.LatencyMS = &lat

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+st.token || r.Header.Get("X-VRN-Desk") != "1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		st.calls = append(st.calls, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/plugins":
			_ = json.NewEncoder(w).Encode(map[string]any{"plugins": []pluginInfo{st.info}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/plugins/demo.sync":
			_ = json.NewEncoder(w).Encode(map[string]any{"plugin": st.info})
		case r.Method == http.MethodPost && r.URL.Path == "/api/plugins/demo.sync/enable":
			st.info.Enabled, st.info.State = true, "running"
			_ = json.NewEncoder(w).Encode(map[string]any{"plugin": st.info})
		case r.Method == http.MethodPost && r.URL.Path == "/api/plugins/demo.sync/disable":
			st.info.Enabled, st.info.State = false, "disabled"
			_ = json.NewEncoder(w).Encode(map[string]any{"plugin": st.info})
		case r.Method == http.MethodPost && r.URL.Path == "/api/plugins/demo.sync/trust":
			st.info.State = "idle"
			_ = json.NewEncoder(w).Encode(map[string]any{"plugin": st.info})
		case r.Method == http.MethodPost && r.URL.Path == "/api/plugins/demo.sync/test":
			status := map[bool]string{true: "ok", false: "unhealthy"}[st.testOK]
			_ = json.NewEncoder(w).Encode(pluginHealthTestResult{OK: st.testOK, Status: status, LatencyMS: 9, Detail: "probe"})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/plugins/demo.sync/config":
			_ = json.NewDecoder(r.Body).Decode(&st.lastPatch)
			for k, v := range st.lastPatch {
				if v == nil {
					delete(st.info.Config, k)
				} else {
					st.info.Config[k] = v
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"plugin": st.info})
		case r.Method == http.MethodPut && r.URL.Path == "/api/plugins/demo.sync/secrets/api_key":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			st.lastSecret = body["value"]
			st.info.Secrets["api_key"] = pluginSecretStatus{Configured: true, UpdatedAt: "2026-12-26T01:00:00Z"}
			_ = json.NewEncoder(w).Encode(map[string]any{"configured": true, "updated_at": "2026-12-26T01:00:00Z"})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/plugins/demo.sync/secrets/api_key":
			st.deletedSecret = "api_key"
			delete(st.info.Secrets, "api_key")
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("VRN_OPERATOR_TOKEN", st.token)
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
	return srv, port, st
}

type pluginMockState struct {
	mu            sync.Mutex
	token         string
	info          pluginInfo
	testOK        bool
	calls         []string
	lastPatch     map[string]any
	lastSecret    string
	deletedSecret string
}

func runPluginCLI(t *testing.T, args []string, stdin string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := runWithProgram(t.Context(), "vrn", args, strings.NewReader(stdin), &out, &errOut)
	return out.String(), errOut.String(), err
}

func TestPluginHTTPSubcommands(t *testing.T) {
	_, port, st := setupPluginTestServer(t)

	// list (table + --json)
	out, _, err := runPluginCLI(t, []string{"-port", port, "plugin", "list"}, "")
	if err != nil {
		t.Fatalf("plugin list failed: %v", err)
	}
	for _, want := range []string{"ID", "VERSION", "ORIGIN", "STATE", "CAPABILITIES", "LATENCY", "demo.sync", "1.2.3", "14ms"} {
		if !strings.Contains(out, want) {
			t.Fatalf("plugin list missing %q:\n%s", want, out)
		}
	}
	if outJSON, _, err := runPluginCLI(t, []string{"-port", port, "plugin", "list", "--json"}, ""); err != nil || !strings.Contains(outJSON, `"demo.sync"`) {
		t.Fatalf("plugin list --json failed: err=%v out=%s", err, outJSON)
	}

	// status (all + single)
	if out, _, err := runPluginCLI(t, []string{"-port", port, "plugin", "status", "demo.sync"}, ""); err != nil || !strings.Contains(out, "ID: demo.sync") {
		t.Fatalf("plugin status failed: err=%v out=%s", err, out)
	}

	// inspect must never leak plaintext secrets even if server returns one in config
	out, _, err = runPluginCLI(t, []string{"-port", port, "plugin", "inspect", "demo.sync"}, "")
	if err != nil {
		t.Fatalf("plugin inspect failed: %v", err)
	}
	if strings.Contains(out, "SHOULD_BE_STRIPPED") || !strings.Contains(out, "api_key: configured") {
		t.Fatalf("plugin inspect leaked secret or missed status:\n%s", out)
	}

	// enable / disable / trust
	for _, act := range []string{"enable", "disable", "trust"} {
		if _, _, err := runPluginCLI(t, []string{"-port", port, "plugin", act, "demo.sync"}, ""); err != nil {
			t.Fatalf("plugin %s failed: %v", act, err)
		}
	}

	// test pass + fail exit
	if out, _, err := runPluginCLI(t, []string{"-port", port, "plugin", "test", "demo.sync", "--timeout", "5s"}, ""); err != nil || !strings.Contains(out, "demo.sync: ok") {
		t.Fatalf("plugin test pass failed: err=%v out=%s", err, out)
	}
	st.mu.Lock()
	st.testOK = false
	st.mu.Unlock()
	if _, _, err := runPluginCLI(t, []string{"-port", port, "plugin", "test", "demo.sync", "--json"}, ""); err == nil {
		t.Fatal("expected non-zero error when plugin test returns ok=false")
	}
}

func TestPluginConfigAndSecretSafety(t *testing.T) {
	_, port, st := setupPluginTestServer(t)

	// config rejects secret field client-side with clear hint before PATCH
	_, _, err := runPluginCLI(t, []string{"-port", port, "plugin", "config", "demo.sync", "--set", "api_key=leak"}, "")
	if err == nil || !strings.Contains(err.Error(), "vrn plugin secret demo.sync set api_key") {
		t.Fatalf("expected secret hint error, got: %v", err)
	}

	// config --set + --unset sends coerced PATCH
	_, _, err = runPluginCLI(t, []string{"-port", port, "plugin", "config", "demo.sync", "--set", "retries=7", "--unset", "endpoint"}, "")
	if err != nil {
		t.Fatalf("plugin config patch failed: %v", err)
	}
	st.mu.Lock()
	gotRetries, hasEndpoint := st.lastPatch["retries"], st.lastPatch["endpoint"]
	st.mu.Unlock()
	if gotRetries != float64(7) || hasEndpoint != nil {
		t.Fatalf("unexpected PATCH payload: %#v", st.lastPatch)
	}

	// secret set rejects positional secret value AND flag secret value
	if _, _, err := runPluginCLI(t, []string{"-port", port, "plugin", "secret", "demo.sync", "set", "api_key", "supersecret"}, ""); err == nil {
		t.Fatal("expected rejection of positional secret value")
	}
	if _, _, err := runPluginCLI(t, []string{"-port", port, "plugin", "secret", "demo.sync", "set", "api_key", "--value", "supersecret"}, ""); err == nil {
		t.Fatal("expected rejection of secret flag value")
	}

	// secret set --stdin succeeds and never echoes plaintext
	out, _, err := runPluginCLI(t, []string{"-port", port, "plugin", "secret", "demo.sync", "set", "api_key", "--stdin"}, "top-secret-token\n")
	if err != nil {
		t.Fatalf("plugin secret set --stdin failed: %v", err)
	}
	if strings.Contains(out, "top-secret-token") {
		t.Fatalf("secret set echoed plaintext secret: %s", out)
	}
	st.mu.Lock()
	gotSec := st.lastSecret
	st.mu.Unlock()
	if gotSec != "top-secret-token" {
		t.Fatalf("PUT secret body = %q, want %q", gotSec, "top-secret-token")
	}

	// secret list + delete
	if out, _, err := runPluginCLI(t, []string{"-port", port, "plugin", "secret", "demo.sync", "list"}, ""); err != nil || !strings.Contains(out, "api_key: configured") {
		t.Fatalf("plugin secret list failed: err=%v out=%s", err, out)
	}
	// secret set via interactive prompt (without --stdin)
	_, errOut, err := runPluginCLI(t, []string{"-port", port, "plugin", "secret", "demo.sync", "set", "api_key"}, "interactive-secret\n")
	if err != nil || !strings.Contains(errOut, "Enter secret") {
		t.Fatalf("interactive secret set failed: err=%v errOut=%q", err, errOut)
	}
	st.mu.Lock()
	gotInteractive := st.lastSecret
	st.mu.Unlock()
	if gotInteractive != "interactive-secret" {
		t.Fatalf("interactive PUT secret = %q, want interactive-secret", gotInteractive)
	}
	if _, _, err := runPluginCLI(t, []string{"-port", port, "plugin", "secret", "demo.sync", "delete", "api_key"}, ""); err != nil {
		t.Fatalf("plugin secret delete failed: %v", err)
	}
	st.mu.Lock()
	delSec := st.deletedSecret
	st.mu.Unlock()
	if delSec != "api_key" {
		t.Fatalf("deletedSecret = %q, want api_key", delSec)
	}
}

func setupLocalPluginFixture(t *testing.T) (home, bundledDir, helperPath, script, validSHA string) {
	t.Helper()
	home, bundledDir = t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("VRN_RUNTIME_PORTS_DIR", filepath.Join(home, "ports"))
	for _, key := range []string{"VRN_PORT", "VRN_SERVER_URL", "VRN_PROJECT", "VRN_REPO", "VRN_PROFILE", "VRN_TOKEN", "VRN_OPERATOR_TOKEN"} {
		t.Setenv(key, "")
	}
	if err := os.Unsetenv("VRN_PORT"); err != nil {
		t.Fatal(err)
	}
	origOpts := pluginDiscoverOptsFn
	pluginDiscoverOptsFn = func() plugins.DiscoverOptions {
		return plugins.DiscoverOptions{
			PluginsDir:       bundledDir,
			UserDir:          filepath.Join(home, ".vernier", "plugins"),
			DisableSystemDir: true,
		}
	}
	t.Cleanup(func() { pluginDiscoverOptsFn = origOpts })

	helperPath = filepath.Join(t.TempDir(), "helper-plugin")
	script = "#!/bin/sh\nif [ \"$1\" = \"--manifest\" ]; then\n" +
		"  printf '%s\\n' '{\"manifest_version\":1,\"id\":\"local.echo\",\"name\":\"Local Echo\",\"version\":\"1.0.0\",\"capabilities\":[\"tools.read\"]}'\n" +
		"  exit 0\nfi\nexit 1\n"
	if err := os.WriteFile(helperPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(script))
	return home, bundledDir, helperPath, script, hex.EncodeToString(sum[:])
}

func TestPluginInstallFailClosedAndHTTPS(t *testing.T) {
	home, _, helperPath, script, validSHA := setupLocalPluginFixture(t)

	// 1. Fail-closed: missing --sha256, plain http://, wrong SHA-256 rejected
	if _, _, err := runPluginCLI(t, []string{"plugin", "install", helperPath}, ""); err == nil || !strings.Contains(err.Error(), "--sha256") {
		t.Fatalf("expected --sha256 required error, got: %v", err)
	}
	if _, _, err := runPluginCLI(t, []string{"plugin", "install", "http://example.com/p.bin", "--sha256", validSHA}, ""); err == nil || !strings.Contains(err.Error(), "http://") {
		t.Fatalf("expected http:// rejection, got: %v", err)
	}
	if _, _, err := runPluginCLI(t, []string{"plugin", "install", helperPath, "--sha256", strings.Repeat("a", 64)}, ""); err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("expected sha256 mismatch error, got: %v", err)
	}

	// 2. Valid local install writes 0700 dir, 0755 bin, manifest.json, pins.json (disabled by default)
	out, _, err := runPluginCLI(t, []string{"plugin", "install", helperPath, "--sha256", validSHA, "--json"}, "")
	if err != nil {
		t.Fatalf("plugin install failed: %v", err)
	}
	var instRes pluginInstallResult
	if err := json.Unmarshal([]byte(out), &instRes); err != nil || instRes.ID != "local.echo" || instRes.Enabled {
		t.Fatalf("unexpected install result: err=%v res=%+v", err, instRes)
	}
	if fi, err := os.Stat(instRes.PluginDir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("plugin dir mode = %o (err=%v), want 0700", fi.Mode().Perm(), err)
	}
	if fi, err := os.Stat(instRes.BinaryPath); err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("plugin bin mode = %o (err=%v), want 0755", fi.Mode().Perm(), err)
	}
	pins, err := plugins.NewPinStore(filepath.Join(home, ".vernier", "plugins", "pins.json")).LoadPins()
	if err != nil || pins["local.echo"].BinarySHA256 != validSHA {
		t.Fatalf("pin store mismatch: err=%v pins=%+v", err, pins)
	}

	// 3. --id mismatch and duplicate without --force rejected; HTTPS + --force succeeds
	if _, _, err := runPluginCLI(t, []string{"plugin", "install", helperPath, "--sha256", validSHA, "--id", "other.id"}, ""); err == nil {
		t.Fatal("expected --id mismatch error")
	}
	if _, _, err := runPluginCLI(t, []string{"plugin", "install", helperPath, "--sha256", validSHA}, ""); err == nil {
		t.Fatal("expected duplicate install rejection without --force")
	}
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(script))
	}))
	t.Cleanup(tlsSrv.Close)
	origHTTP := pluginInstallHTTPClient
	pluginInstallHTTPClient = tlsSrv.Client()
	t.Cleanup(func() { pluginInstallHTTPClient = origHTTP })
	if _, _, err := runPluginCLI(t, []string{"plugin", "install", tlsSrv.URL + "/plugin.bin", "--sha256", validSHA, "--force"}, ""); err != nil {
		t.Fatalf("HTTPS --force install failed: %v", err)
	}
}

func TestPluginDoctorTamperAndRemove(t *testing.T) {
	home, bundledDir, helperPath, script, validSHA := setupLocalPluginFixture(t)

	out, _, err := runPluginCLI(t, []string{"plugin", "install", helperPath, "--sha256", validSHA, "--json"}, "")
	if err != nil {
		t.Fatalf("plugin install failed: %v", err)
	}
	var instRes pluginInstallResult
	if err := json.Unmarshal([]byte(out), &instRes); err != nil {
		t.Fatalf("decode install result: %v", err)
	}

	// Doctor passes on clean install; offline list discovers local.echo
	if _, _, err := runPluginCLI(t, []string{"plugin", "doctor", "--json"}, ""); err != nil {
		t.Fatalf("plugin doctor should pass: %v", err)
	}
	if out, _, err := runPluginCLI(t, []string{"plugin", "list"}, ""); err != nil || !strings.Contains(out, "local.echo") {
		t.Fatalf("offline plugin list failed: err=%v out=%s", err, out)
	}

	// World-writable binary and tampered binary both cause doctor to fail
	if err := os.Chmod(instRes.BinaryPath, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runPluginCLI(t, []string{"plugin", "doctor"}, ""); err == nil {
		t.Fatal("expected doctor failure on world-writable binary")
	}
	if err := os.WriteFile(instRes.BinaryPath, []byte(script+"# tampered\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	docOut, _, err := runPluginCLI(t, []string{"plugin", "doctor", "--json"}, "")
	if err == nil || !strings.Contains(docOut, "pin verification failed") {
		t.Fatalf("expected doctor failure on tampered binary: err=%v out=%s", err, docOut)
	}

	// Remove cleans up dir and pin
	if _, _, err := runPluginCLI(t, []string{"plugin", "remove", "local.echo"}, ""); err != nil {
		t.Fatalf("plugin remove failed: %v", err)
	}
	if _, err := os.Stat(instRes.PluginDir); !os.IsNotExist(err) {
		t.Fatalf("expected plugin dir removed, err=%v", err)
	}
	pins, _ := plugins.NewPinStore(filepath.Join(home, ".vernier", "plugins", "pins.json")).LoadPins()
	if _, exists := pins["local.echo"]; exists {
		t.Fatalf("expected pin removed for local.echo")
	}

	// Refuses to remove bundled official plugin
	officialDir := filepath.Join(bundledDir, "official.git")
	if err := os.MkdirAll(officialDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(officialDir, "manifest.json"), []byte(`{"manifest_version":1,"id":"official.git","name":"Official Git","version":"1.0.0","capabilities":["tools.read"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(officialDir, "vrn-plugin-official.git"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runPluginCLI(t, []string{"plugin", "remove", "official.git"}, ""); err == nil || !strings.Contains(err.Error(), "vrn plugin disable official.git") {
		t.Fatalf("expected bundled removal refusal with disable hint, got: %v", err)
	}
}

func TestPluginOperatorOnlyAndCodexRulesSafety(t *testing.T) {
	if !slices.Contains(publicRootCommands, "plugin") {
		t.Fatalf("publicRootCommands missing \"plugin\": %v", publicRootCommands)
	}
	var helpOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"--help"}, strings.NewReader(""), &helpOut, io.Discard); err != nil {
		t.Fatalf("vrn --help failed: %v", err)
	}
	if !strings.Contains(helpOut.String(), "plugin") {
		t.Fatalf("vrn --help missing plugin command:\n%s", helpOut.String())
	}
	for _, tc := range []struct {
		prog string
		args []string
	}{
		{"vrn", []string{"agent", "plugin", "list"}},
		{"vrn-agent", []string{"plugin", "list"}},
	} {
		if err := runWithProgram(t.Context(), tc.prog, tc.args, strings.NewReader(""), io.Discard, io.Discard); err == nil {
			t.Fatalf("%s %v must not expose operator plugin CLI under vrn agent", tc.prog, tc.args)
		}
	}
	rules := string(codexrules.ManagedBlock(t.TempDir()))
	if strings.Contains(rules, `"plugin"`) || strings.Contains(rules, `pattern=["vrn"]`) {
		t.Fatalf("codexrules must not grant agent access to vrn plugin:\n%s", rules)
	}
}
