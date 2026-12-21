package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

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
	sandbox, fakeRepo, trueBin := setupMacosSyncSandbox(t, repoRoot)

	evilDir := filepath.Join(sandbox, "evil")
	validDir := filepath.Join(sandbox, "valid")
	for _, dir := range []string{evilDir, validDir} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Negative security check: unsafe destination name with shell metacharacters must be rejected without injection.
	pwnFile := filepath.Join(sandbox, "pwned")
	evilApp := filepath.Join(evilDir, `Test "$(touch `+pwnFile+`)" Vernier.app`)
	evilStage := prepareSyncSwap(t, fakeRepo, evilApp, trueBin)

	evilCmd := exec.CommandContext(t.Context(), "/bin/bash",
		filepath.Join(fakeRepo, "macos", "sync-app.sh"),
		"--apply-swap", evilStage, "--app-dst", evilApp, "--no-launch",
	)
	evilOut, evilErr := evilCmd.CombinedOutput()
	if evilErr == nil {
		t.Fatalf("expected sync-app.sh --apply-swap to reject unsafe app name %q, but it succeeded:\n%s", evilApp, evilOut)
	}
	if !strings.Contains(string(evilOut), "Invalid Vernier app destination") {
		t.Fatalf("expected destination rejection error for %q, got: %v\n%s", evilApp, evilErr, evilOut)
	}
	if _, err := os.Stat(pwnFile); !os.IsNotExist(err) {
		t.Fatalf("shell injection occurred: %s was created", pwnFile)
	}

	// 2. Positive swap and signature verification with a valid destination name.
	validApp := filepath.Join(validDir, "Vernier.app")
	validStage := prepareSyncSwap(t, fakeRepo, validApp, trueBin)

	cmd := exec.CommandContext(t.Context(), "/bin/bash",
		filepath.Join(fakeRepo, "macos", "sync-app.sh"),
		"--apply-swap", validStage, "--app-dst", validApp, "--no-launch",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sync-app.sh --apply-swap failed: %v\n%s", err, out)
	}
	llamaServer := filepath.Join(validApp, "Contents", "Helpers", "llama", "llama-server")
	if info, err := os.Stat(llamaServer); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		t.Fatalf("expected bundled llama-server executable at %q: %v", llamaServer, err)
	}
	verify := exec.CommandContext(t.Context(), "codesign", "--verify", "--strict",
		filepath.Join(validApp, "Contents", "Helpers", "vrn-desk"),
		filepath.Join(validApp, "Contents", "MacOS", "Vernier"),
		llamaServer,
		validApp,
	)
	if out, err := verify.CombinedOutput(); err != nil {
		t.Fatalf("codesign --verify --strict failed: %v\n%s", err, out)
	}
}

func setupMacosSyncSandbox(t *testing.T, repoRoot string) (string, string, []byte) {
	t.Helper()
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
	return sandbox, fakeRepo, trueBin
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
