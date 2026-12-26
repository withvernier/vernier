package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

func TestBuildPluginEnvStrictAllowlistAndChildIsolation(t *testing.T) {
	defer goleak.VerifyNone(t)

	forbidden := map[string]string{
		"VRN_OPERATOR_TOKEN":    "op-token-must-not-leak",
		"VRN_CONNECTOR_TOKEN":   "conn-token-must-not-leak",
		"VRN_MASTER_KEY":        "k1:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"DATABASE_URL":          "postgres://vernier:supersecret@localhost/vernier",
		"PGPASSWORD":            "pg-secret-password",
		"SSH_AUTH_SOCK":         "/tmp/ssh-agent.sock",
		"AWS_SECRET_ACCESS_KEY": "aws-secret-must-not-leak",
		"ANTHROPIC_API_KEY":     "sk-ant-must-not-leak",
	}
	for k, v := range forbidden {
		t.Setenv(k, v)
	}
	t.Setenv("NO_COLOR", "1")
	t.Setenv("TZ", "UTC")

	scratch := t.TempDir()
	env := BuildPluginEnv(scratch, "vernier.test", true)
	joined := strings.Join(env, "\n")
	for k, v := range forbidden {
		if strings.Contains(joined, k) || strings.Contains(joined, v) {
			t.Fatalf("BuildPluginEnv leaked %s: %s", k, joined)
		}
	}
	for _, want := range []string{"HOME=" + scratch, "TMPDIR=" + scratch, "VRN_PLUGIN_ID=vernier.test", "VRN_PLUGIN_PROTOCOL=1", "VRN_SECRETS_FD=3", "NO_COLOR=1", "TZ=UTC"} {
		if !slices.Contains(env, want) {
			t.Fatalf("BuildPluginEnv missing %q in %v", want, env)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	proc, err := SpawnProcess(ctx, SpawnConfig{
		PluginID:   "vernier.test",
		BinaryPath: os.Args[0],
		Args:       []string{"-test.run=^TestPluginHelperProcess$", "--", "--vrn-plugin-helper", "echo"},
		ScratchDir: scratch,
	})
	if err != nil {
		t.Fatalf("SpawnProcess: %v", err)
	}
	client := NewProcessClient(proc)
	defer func() { _ = client.Close() }()

	if _, err := client.Initialize(ctx, pluginapi.InitializeParams{PluginID: "vernier.test"}); err != nil {
		t.Fatalf("Initialize: %v (stderr=%q)", err, proc.StderrTail())
	}
	var envResp map[string]string
	if err := client.Call(ctx, "test/env", nil, &envResp); err != nil {
		t.Fatalf("test/env: %v", err)
	}
	for k := range forbidden {
		if envResp[k] != "" {
			t.Fatalf("child observed forbidden env %s=%q", k, envResp[k])
		}
	}
	if envResp["VRN_PLUGIN_ID"] != "vernier.test" || envResp["VRN_PLUGIN_PROTOCOL"] != "1" || envResp["HOME"] != scratch {
		t.Fatalf("child missing expected synthesized env: %+v", envResp)
	}
	if _, err := client.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}

func TestSecretBoxAEADAndFD3DeliveryAndStderrScrubbing(t *testing.T) {
	defer goleak.VerifyNone(t)

	rawKey := make([]byte, security.SecretKeySize)
	for i := range rawKey {
		rawKey[i] = byte(i + 1)
	}
	cipher, err := security.NewSecretCipher(security.SecretKey{ID: "k1", Key: rawKey})
	if err != nil {
		t.Fatalf("NewSecretCipher: %v", err)
	}
	box, err := NewSecretBox(cipher)
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}

	const activeSecret = "vrn-jira-pat-super-sensitive-9876543210"
	sealed, err := box.SealSecret("proj-alpha", "vrn-plugin-jira", "api_token", activeSecret)
	if err != nil {
		t.Fatalf("SealSecret: %v", err)
	}
	opened, err := box.OpenSecret("proj-alpha", "vrn-plugin-jira", "api_token", sealed)
	if err != nil || opened != activeSecret {
		t.Fatalf("OpenSecret = (%q, %v), want %q", opened, err, activeSecret)
	}
	for _, tc := range [][3]string{
		{"proj-alpha", "other-plugin", "api_token"},
		{"proj-beta", "vrn-plugin-jira", "api_token"},
		{"proj-alpha", "vrn-plugin-jira", "other_field"},
	} {
		if _, err := box.OpenSecret(tc[0], tc[1], tc[2], sealed); !errors.Is(err, security.ErrSecretDecryptFailed) {
			t.Fatalf("OpenSecret(%v) = %v, want ErrSecretDecryptFailed", tc, err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	proc, err := SpawnProcess(ctx, SpawnConfig{
		PluginID:   "vernier.test",
		BinaryPath: os.Args[0],
		Args:       []string{"-test.run=^TestPluginHelperProcess$", "--", "--vrn-plugin-helper", "echo"},
		ScratchDir: t.TempDir(),
		Secrets:    map[string]string{"api_token": opened},
	})
	if err != nil {
		t.Fatalf("SpawnProcess: %v", err)
	}
	client := NewProcessClient(proc)
	defer func() { _ = client.Close() }()

	if _, err := client.Initialize(ctx, pluginapi.InitializeParams{PluginID: "vernier.test"}); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	var gotSecrets map[string]string
	if err := client.Call(ctx, "test/fd3", nil, &gotSecrets); err != nil {
		t.Fatalf("test/fd3: %v", err)
	}
	if gotSecrets["api_token"] != activeSecret {
		t.Fatalf("child fd:3 secret = %q, want %q", gotSecrets["api_token"], activeSecret)
	}
	if _, err := client.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	tail := proc.StderrTail()
	if strings.Contains(tail, activeSecret) || !strings.Contains(tail, redactedSecretTag) || !strings.Contains(tail, "helper-ready") {
		t.Fatalf("unexpected scrubbed stderr tail: %q", tail)
	}
}

func TestPinStoreAndVerifyPinnedBinaryAndSchemaDrift(t *testing.T) {
	defer goleak.VerifyNone(t)

	dir := t.TempDir()
	binPath := filepath.Join(dir, "vrn-plugin-demo")
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatalf("write binary: %v", err)
	}
	sum, err := ComputeFileSHA256(binPath)
	if err != nil {
		t.Fatalf("ComputeFileSHA256: %v", err)
	}
	if err := VerifyPinnedBinary(binPath, sum); err != nil {
		t.Fatalf("VerifyPinnedBinary valid: %v", err)
	}
	if err := VerifyPinnedBinary(binPath, ""); !errors.Is(err, ErrUntrustedPlugin) {
		t.Fatalf("VerifyPinnedBinary empty = %v, want ErrUntrustedPlugin", err)
	}
	wrongSum := strings.Repeat("0", 64)
	if err := VerifyPinnedBinary(binPath, wrongSum); !errors.Is(err, ErrPinMismatch) {
		t.Fatalf("VerifyPinnedBinary mismatch = %v, want ErrPinMismatch", err)
	}

	symPath := filepath.Join(dir, "vrn-plugin-symlink")
	if err := os.Symlink(binPath, symPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := VerifyPinnedBinary(symPath, sum); !errors.Is(err, ErrUnsafeBinary) {
		t.Fatalf("VerifyPinnedBinary symlink = %v, want ErrUnsafeBinary", err)
	}

	schemaHash, err := ComputeToolSchemaSHA256(map[string]any{"tool": "extract", "v": 1})
	if err != nil {
		t.Fatalf("ComputeToolSchemaSHA256: %v", err)
	}
	if err := VerifyToolSchemaPin(schemaHash, schemaHash); err != nil {
		t.Fatalf("VerifyToolSchemaPin valid: %v", err)
	}
	if err := VerifyToolSchemaPin(schemaHash, ""); !errors.Is(err, ErrUntrustedPlugin) {
		t.Fatalf("VerifyToolSchemaPin empty = %v, want ErrUntrustedPlugin", err)
	}
	if err := VerifyToolSchemaPin(wrongSum, schemaHash); !errors.Is(err, ErrSchemaDrift) {
		t.Fatalf("VerifyToolSchemaPin drift = %v, want ErrSchemaDrift", err)
	}

	storePath := filepath.Join(dir, "state", "pins.json")
	store := NewPinStore(storePath)
	permDigest, err := ComputePermissionsDigest(pluginapi.Permissions{Network: []string{"api.openalex.org", "export.arxiv.org"}})
	if err != nil {
		t.Fatalf("ComputePermissionsDigest: %v", err)
	}
	if err := store.SavePins(map[string]TrustPin{
		"vernier.demo": {PluginID: "vernier.demo", Version: "1.0.0", BinarySHA256: sum, ToolSchemaSHA256: schemaHash, PermissionsDigest: permDigest},
	}); err != nil {
		t.Fatalf("SavePins: %v", err)
	}
	if fi, err := os.Stat(storePath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("pin store stat = (%v, %v), want 0600", fi, err)
	}
	loaded, err := store.LoadPins()
	if err != nil || loaded["vernier.demo"].BinarySHA256 != sum || loaded["vernier.demo"].ToolSchemaSHA256 != schemaHash {
		t.Fatalf("LoadPins = (%+v, %v)", loaded, err)
	}
}

func TestDiscoverMultiTierMacOSLayoutAndRepoDeclared(t *testing.T) {
	defer goleak.VerifyNone(t)

	root := t.TempDir()
	macOSBin := filepath.Join(root, "Vernier.app", "Contents", "MacOS", "vrn-desk")
	helpersOffice := filepath.Join(root, "Vernier.app", "Contents", "Helpers", "plugins", "office")
	resourcesOffice := filepath.Join(root, "Vernier.app", "Contents", "Resources", "plugins", "office")
	for _, d := range []string{filepath.Dir(macOSBin), helpersOffice, resourcesOffice} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	writeTestPlugin(t, helpersOffice, resourcesOffice, "vrn-plugin-office", "vernier.office", "document.extract")

	userDir := filepath.Join(root, "user-plugins")
	userJira := filepath.Join(userDir, "jira")
	if err := os.MkdirAll(userJira, 0o700); err != nil {
		t.Fatalf("mkdir userJira: %v", err)
	}
	writeTestPlugin(t, userJira, userJira, "vrn-plugin-jira", "vrn-plugin-jira", "comment.publish")

	repoRoot := filepath.Join(root, "repo")
	if err := os.MkdirAll(filepath.Join(repoRoot, ".vernier"), 0o755); err != nil {
		t.Fatalf("mkdir .vernier: %v", err)
	}
	sha := strings.Repeat("a", 64)
	repoYAML := fmt.Sprintf("version: 1\nplugins:\n  - id: custom.sensor\n    version: 1.2.0\n    sha256: %s\n", sha)
	if err := os.WriteFile(filepath.Join(repoRoot, ".vernier", "plugins.yaml"), []byte(repoYAML), 0o644); err != nil {
		t.Fatalf("write plugins.yaml: %v", err)
	}

	found, err := Discover(DiscoverOptions{ExecutablePath: macOSBin, UserDir: userDir, RepoRoot: repoRoot, DisableSystemDir: true})
	if err != nil || len(found) != 3 {
		t.Fatalf("Discover = (%+v, %v), want 3 entries", found, err)
	}
	byID := make(map[string]DiscoveredPlugin, len(found))
	for _, p := range found {
		byID[p.ID] = p
	}
	if p := byID["vernier.office"]; p.Origin != OriginBundled || !p.Executable || !strings.Contains(p.ManifestPath, "Resources") {
		t.Fatalf("unexpected bundled macOS plugin: %+v", p)
	}
	if p := byID["vrn-plugin-jira"]; p.Origin != OriginUser || !p.Executable {
		t.Fatalf("unexpected user plugin: %+v", p)
	}
	if p := byID["custom.sensor"]; p.Origin != OriginRepoDeclared || p.Executable || p.BinaryPath != "" || p.DeclaredSHA256 != sha {
		t.Fatalf("repo-declared plugin must never resolve binary path: %+v", p)
	}
	if _, err := ParseRepoPluginsYAML([]byte("plugins:\n  - id: evil\n    binary_path: /tmp/evil\n")); !errors.Is(err, ErrInvalidRepoPlugins) {
		t.Fatalf("ParseRepoPluginsYAML unknown field = %v, want ErrInvalidRepoPlugins", err)
	}

	badCustom := filepath.Join(root, "world-writable")
	if err := os.MkdirAll(badCustom, 0o777); err != nil {
		t.Fatalf("mkdir badCustom: %v", err)
	}
	_ = os.Chmod(badCustom, 0o777)
	if _, err := Discover(DiscoverOptions{CustomDir: badCustom, DisableSystemDir: true, DisableUserDir: true}); !errors.Is(err, ErrInsecurePermissions) {
		t.Fatalf("Discover world-writable CustomDir = %v, want ErrInsecurePermissions", err)
	}
}

func TestTransportClientRoundTripCancelSandboxAndReap(t *testing.T) {
	defer goleak.VerifyNone(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	scratch := t.TempDir()
	binSum, err := ComputeFileSHA256(os.Args[0])
	if err != nil {
		t.Fatalf("ComputeFileSHA256: %v", err)
	}
	var sandboxSpec *SandboxSpec
	if runtime.GOOS == "darwin" {
		sandboxSpec = &SandboxSpec{PluginDir: filepath.Dir(os.Args[0]), ScratchDir: scratch, NetworkMode: "none"}
	}

	proc, err := SpawnProcess(ctx, SpawnConfig{
		PluginID: "vernier.test", BinaryPath: os.Args[0],
		Args:           []string{"-test.run=^TestPluginHelperProcess$", "--", "--vrn-plugin-helper", "echo"},
		ScratchDir:     scratch,
		ExpectedSHA256: binSum, RequirePin: true, Sandbox: sandboxSpec, ShutdownGrace: 500 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("SpawnProcess: %v", err)
	}
	if runtime.GOOS == "darwin" && proc.SandboxMode() != SandboxModeSeatbelt && proc.SandboxMode() != SandboxModeRlimitOnly {
		t.Fatalf("unexpected darwin sandbox mode: %q", proc.SandboxMode())
	}

	pgid := proc.PGID()
	client := NewProcessClient(proc)
	defer func() { _ = client.Close() }()

	initRes, err := client.Initialize(ctx, pluginapi.InitializeParams{
		PluginID: "vernier.test", HostInfo: &pluginapi.HostInfo{Name: "vernier-test", Version: "1.0.0"},
	})
	if err != nil || initRes.Manifest.ID != "vernier.test" {
		t.Fatalf("Initialize = (%+v, %v, stderr=%q)", initRes, err, proc.StderrTail())
	}
	if health, err := client.Health(ctx); err != nil || health.Status != pluginapi.HealthStatusOK {
		t.Fatalf("Health = (%+v, %v)", health, err)
	}
	var echoOut struct {
		Echo string `json:"echo"`
	}
	if err := client.Call(ctx, "test/echo", map[string]string{"msg": "hello-plugin"}, &echoOut); err != nil || echoOut.Echo != "hello-plugin" {
		t.Fatalf("test/echo = (%+v, %v)", echoOut, err)
	}

	slowCtx, slowCancel := context.WithTimeout(ctx, 80*time.Millisecond)
	err = client.Call(slowCtx, "test/slow", nil, nil)
	slowCancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("test/slow err = %v, want DeadlineExceeded", err)
	}
	if shutdownRes, err := client.Shutdown(ctx); err != nil || !shutdownRes.OK {
		t.Fatalf("Shutdown = (%+v, %v)", shutdownRes, err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if processGroupAlive(pgid) {
		t.Fatalf("expected process group %d to be reaped after Close", pgid)
	}
}

func TestChildProcessStubbornSIGTERMToSIGKILLEscalation(t *testing.T) {
	defer goleak.VerifyNone(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	proc, err := SpawnProcess(ctx, SpawnConfig{
		PluginID: "vernier.stubborn", BinaryPath: os.Args[0],
		Args:       []string{"-test.run=^TestPluginHelperProcess$", "--", "--vrn-plugin-helper", "stubborn"},
		ScratchDir: t.TempDir(), ShutdownGrace: 100 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("SpawnProcess stubborn: %v", err)
	}
	pgid := proc.PGID()
	client := NewProcessClient(proc)
	if _, err := client.Initialize(ctx, pluginapi.InitializeParams{PluginID: "vernier.test"}); err != nil {
		_ = client.Close()
		t.Fatalf("Initialize stubborn: %v", err)
	}
	start := time.Now()
	if err := client.Close(); err != nil {
		t.Fatalf("Close stubborn: %v", err)
	}
	if time.Since(start) > 4*time.Second || processGroupAlive(pgid) {
		t.Fatalf("stubborn process group %d not cleanly SIGKILLed in time", pgid)
	}
}

func writeTestPlugin(t *testing.T, binDir, manifestDir, binName, id string, cap pluginapi.Capability) {
	t.Helper()
	raw, err := json.Marshal(pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1, ID: id, Name: "Test " + id,
		Version: "1.0.0", Capabilities: []pluginapi.Capability{cap},
	})
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(manifestDir, "manifest.json"), raw, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(binDir, binName), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write plugin bin: %v", err)
	}
}

// TestPluginHelperProcess acts as a real out-of-process pluginapi.Server when invoked
// with --vrn-plugin-helper <mode>. During normal `go test` runs it returns immediately.
func TestPluginHelperProcess(t *testing.T) {
	idx := slices.Index(os.Args, "--vrn-plugin-helper")
	if idx < 0 {
		if len(os.Args) == 0 || os.Args[0] == "" {
			t.Fatal("expected non-empty test binary path")
		}
		return
	}
	defer os.Exit(0)

	mode := "echo"
	if idx+1 < len(os.Args) {
		mode = os.Args[idx+1]
	}
	if mode == "stubborn" {
		sigCh := make(chan os.Signal, 2)
		signal.Notify(sigCh, syscall.SIGTERM)
	}

	fdSecrets, _ := ReadSecretsFD3()
	if tok := fdSecrets["api_token"]; tok != "" {
		_, _ = fmt.Fprintf(os.Stderr, "helper-ready leaked=%s\n", tok)
	} else {
		_, _ = fmt.Fprintln(os.Stderr, "helper-ready")
	}

	srv, err := pluginapi.NewServer(pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1, ID: "vernier.test",
		Name: "Test Helper Plugin", Version: "1.0.0",
		Capabilities: []pluginapi.Capability{pluginapi.CapabilityDocumentExtract},
	})
	if err != nil {
		os.Exit(2)
	}
	_ = srv.Handle("test/echo", func(_ context.Context, params json.RawMessage) (any, error) {
		var in struct {
			Msg string `json:"msg"`
		}
		_ = json.Unmarshal(params, &in)
		return map[string]string{"echo": in.Msg}, nil
	})
	_ = srv.Handle("test/env", func(_ context.Context, _ json.RawMessage) (any, error) {
		out := make(map[string]string)
		for _, entry := range os.Environ() {
			if k, v, ok := strings.Cut(entry, "="); ok {
				out[k] = v
			}
		}
		return out, nil
	})
	_ = srv.Handle("test/fd3", func(_ context.Context, _ json.RawMessage) (any, error) { return fdSecrets, nil })
	_ = srv.Handle("test/slow", func(ctx context.Context, _ json.RawMessage) (any, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Second):
			return map[string]bool{"ok": true}, nil
		}
	})

	if mode == "stubborn" {
		_ = srv.Serve(context.Background(), os.Stdin, os.Stdout)
		select {}
	}
	_ = pluginapi.ServeStdio(context.Background(), srv)
}
