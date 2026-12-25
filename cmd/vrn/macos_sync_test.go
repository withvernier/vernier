package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	for _, rel := range []string{
		"macos/sync-app.sh", "macos/scripts/build-common.sh", "macos/scripts/app-destination.sh",
		"macos/scripts/build-extensions.sh", "macos/scripts/swift-sources.sh", "macos/Info.plist", "macos/Resources/Vernier.icns",
	} {
		data, rerr := os.ReadFile(filepath.Join(repoRoot, rel))
		if rerr != nil {
			t.Fatal(rerr)
		}
		if werr := os.WriteFile(filepath.Join(fakeRepo, rel), data, 0755); werr != nil {
			t.Fatal(werr)
		}
	}
	// Stage a local Mach-O so the sync test exercises helper signing without a download.
	bundleStub := `#!/bin/bash
set -euo pipefail
if [[ "${1:-}" == "--print-version" ]]; then echo "test-llama"; exit 0; fi
mkdir -p "$1"
install -m 755 /usr/bin/true "$1/llama-server"
printf 'test-llama\n' > "$1/.llama-version"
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

func TestMacosVersionValidationAcrossScripts(t *testing.T) {
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	if commonRaw, rerr := os.ReadFile(filepath.Join(repoRoot, "macos", "scripts", "build-common.sh")); rerr != nil {
		t.Fatal(rerr)
	} else if !strings.Contains(string(commonRaw), "SEMVER_RE=") {
		t.Fatalf("macos/scripts/build-common.sh missing unified SEMVER_RE validation")
	}
	for _, script := range []string{"build-dmg.sh", "build-app.sh", "sync-app.sh"} {
		raw, rerr := os.ReadFile(filepath.Join(repoRoot, "macos", script))
		if rerr != nil {
			t.Fatal(rerr)
		}
		body := string(raw)
		if !strings.Contains(body, "scripts/build-common.sh") ||
			(!strings.Contains(body, "validate_semver_version") && !strings.Contains(body, "validate_app_version_env")) {
			t.Fatalf("macos/%s missing unified SEMVER_RE validation via scripts/build-common.sh", script)
		}
	}
	if runtime.GOOS != "darwin" {
		return
	}
	sandbox, fakeRepo, trueBin := setupMacosVersionSandbox(t, repoRoot)
	syncTarget := filepath.Join(sandbox, "SyncTarget", "Vernier.app")
	initSignedAppFixture(t, fakeRepo, syncTarget, trueBin)

	env := macosVersionTestEnv{
		fakeRepo:    fakeRepo,
		syncTarget:  syncTarget,
		appBundle:   filepath.Join(fakeRepo, "macos", "build", "Vernier.app"),
		traceFile:   filepath.Join(sandbox, "build.trace"),
		stagedPlist: filepath.Join(sandbox, "staged-Info.plist"),
		baseEnv: append(os.Environ(),
			"PATH="+filepath.Join(sandbox, "fakebin")+string(os.PathListSeparator)+os.Getenv("PATH"),
			"TRACE_FILE="+filepath.Join(sandbox, "build.trace"),
			"STAGED_PLIST="+filepath.Join(sandbox, "staged-Info.plist"),
			"BUNDLE_POSTGRES=0",
			"BUNDLE_LLAMA=0",
			"DEVELOPER_ID=-",
			"VERNIER_RELEASE_PROFILE=local",
			"VERNIER_WAIT_PID=",
			"VERNIER_WAIT_DESK_PID=",
		),
	}
	assertRejectedMacosVersions(t, env)
	assertAcceptedMacosVersions(t, env)
}

type macosVersionTestEnv struct {
	fakeRepo    string
	syncTarget  string
	appBundle   string
	traceFile   string
	stagedPlist string
	baseEnv     []string
}

func (e macosVersionTestEnv) env(version, buildNum string) []string {
	out := make([]string, 0, len(e.baseEnv)+2)
	for _, kv := range e.baseEnv {
		if strings.HasPrefix(kv, "VERSION=") || strings.HasPrefix(kv, "BUILD_NUMBER=") {
			continue
		}
		out = append(out, kv)
	}
	if version != "" {
		out = append(out, "VERSION="+version)
	}
	if buildNum != "" {
		out = append(out, "BUILD_NUMBER="+buildNum)
	}
	return out
}

func readPlistVersions(t *testing.T, plistPath string) (string, string) {
	t.Helper()
	extract := func(key string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), "/usr/bin/plutil", "-extract", key, "raw", plistPath).CombinedOutput()
		if err != nil {
			t.Fatalf("plutil -extract %s %s failed: %v\n%s", key, plistPath, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	return extract("CFBundleShortVersionString"), extract("CFBundleVersion")
}

func assertRejectedMacosVersions(t *testing.T, env macosVersionTestEnv) {
	t.Helper()
	rejected := []struct {
		name     string
		version  string
		buildNum string
		wantText string
	}{
		{name: "bare_git_sha", version: "a1b2c3d", buildNum: "", wantText: "a1b2c3d"},
		{name: "underscore_version", version: "v1.2.3_rc1", buildNum: "42", wantText: "v1.2.3_rc1"},
		{name: "underscore_version_no_build", version: "v1.2.3_rc1", buildNum: "", wantText: "v1.2.3_rc1"},
		{name: "invalid_build_number", version: "v1.2.3", buildNum: "42_bad", wantText: "42_bad"},
	}
	scripts := []struct {
		name string
		args []string
	}{
		{name: "build-dmg.sh", args: []string{filepath.Join(env.fakeRepo, "macos", "build-dmg.sh")}},
		{name: "build-app.sh", args: []string{filepath.Join(env.fakeRepo, "macos", "build-app.sh")}},
		{name: "sync-app.sh", args: []string{filepath.Join(env.fakeRepo, "macos", "sync-app.sh"), "--skip-build", "--app-dst", env.syncTarget, "--no-launch"}},
	}
	for _, tc := range rejected {
		for _, sc := range scripts {
			t.Run("reject_"+tc.name+"_"+sc.name, func(t *testing.T) {
				_ = os.Remove(env.traceFile)
				_ = os.RemoveAll(env.appBundle)
				cmd := exec.CommandContext(t.Context(), "/bin/bash", sc.args...)
				cmd.Env = env.env(tc.version, tc.buildNum)
				var stdout, stderr bytes.Buffer
				cmd.Stdout = &stdout
				cmd.Stderr = &stderr
				if err := cmd.Run(); err == nil {
					t.Fatalf("%s accepted invalid VERSION=%q BUILD_NUMBER=%q (stdout=%q stderr=%q)",
						sc.name, tc.version, tc.buildNum, stdout.String(), stderr.String())
				}
				if !strings.Contains(stderr.String(), tc.wantText) {
					t.Fatalf("%s stderr missing %q: %q", sc.name, tc.wantText, stderr.String())
				}
				if data, err := os.ReadFile(env.traceFile); err == nil {
					t.Fatalf("%s invoked build tools before rejecting invalid input:\n%s", sc.name, data)
				}
				if sc.name != "sync-app.sh" {
					if _, err := os.Stat(env.appBundle); !os.IsNotExist(err) {
						t.Fatalf("%s created %s despite invalid input", sc.name, env.appBundle)
					}
				}
			})
		}
	}
}

func assertAcceptedMacosVersions(t *testing.T, env macosVersionTestEnv) {
	t.Helper()
	accepted := []struct {
		version   string
		buildNum  string
		wantShort string
		wantBuild string
	}{
		{version: "v1.2.3", buildNum: "42", wantShort: "1.2.3", wantBuild: "42"},
		{version: "v1.2.3", buildNum: "", wantShort: "1.2.3", wantBuild: "1"},
		{version: "v1.2.3-rc1", buildNum: "42", wantShort: "1.2.3-rc1", wantBuild: "42"},
		{version: "v1.2.3-rc1", buildNum: "", wantShort: "1.2.3-rc1", wantBuild: "1"},
		{version: "1.2.3-rc.1", buildNum: "42", wantShort: "1.2.3-rc.1", wantBuild: "42"},
		{version: "1.2.3-rc.1", buildNum: "", wantShort: "1.2.3-rc.1", wantBuild: "1"},
		{version: "0.6.2-dev", buildNum: "", wantShort: "0.6.2-dev", wantBuild: "1"},
		{version: "0.0.0-dev.a1b2c3d", buildNum: "", wantShort: "0.0.0-dev.a1b2c3d", wantBuild: "1"},
		{version: "v0.6.2-151-gf11e23b", buildNum: "", wantShort: "0.6.2-151-gf11e23b", wantBuild: "1"},
	}
	for _, tc := range accepted {
		label := tc.version + "_build_" + tc.buildNum
		if tc.buildNum == "" {
			label = tc.version + "_build_unset"
		}
		t.Run("accept_"+label, func(t *testing.T) {
			runEnv := env.env(tc.version, tc.buildNum)
			runAndCheck := func(name, plist string, args ...string) {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), "/bin/bash", args...)
				cmd.Env = runEnv
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s failed: %v\n%s", name, err, out)
				}
				gotShort, gotBuild := readPlistVersions(t, plist)
				if gotShort != tc.wantShort || gotBuild != tc.wantBuild {
					t.Fatalf("%s Info.plist = (%q, %q), want (%q, %q)", name, gotShort, gotBuild, tc.wantShort, tc.wantBuild)
				}
			}

			_ = os.RemoveAll(env.appBundle)
			runAndCheck("build-app.sh", filepath.Join(env.appBundle, "Contents", "Info.plist"), filepath.Join(env.fakeRepo, "macos", "build-app.sh"))
			_ = os.RemoveAll(env.appBundle)
			_ = os.RemoveAll(filepath.Join(env.fakeRepo, "dist"))
			_ = os.Remove(env.stagedPlist)
			runAndCheck("build-dmg.sh", env.stagedPlist, filepath.Join(env.fakeRepo, "macos", "build-dmg.sh"))
			runAndCheck("sync-app.sh", filepath.Join(env.syncTarget, "Contents", "Info.plist"), filepath.Join(env.fakeRepo, "macos", "sync-app.sh"), "--skip-build", "--app-dst", env.syncTarget, "--no-launch")
		})
	}
}

func setupMacosVersionSandbox(t *testing.T, repoRoot string) (string, string, []byte) {
	t.Helper()
	sandbox, fakeRepo, trueBin := setupMacosSyncSandbox(t, repoRoot)
	for _, rel := range []string{"macos/build-app.sh", "macos/build-dmg.sh"} {
		data, err := os.ReadFile(filepath.Join(repoRoot, rel))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(fakeRepo, rel), data, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(fakeRepo, "macos", "Sources", "Fixture.swift"), []byte("@main struct App { static func main() {} }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeRepo, "macos", "scripts", "extract-app-intents.sh"), []byte("#!/bin/bash\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}

	fakeBinDir := filepath.Join(sandbox, "fakebin")
	if err := os.MkdirAll(fakeBinDir, 0755); err != nil {
		t.Fatal(err)
	}
	fakeSwiftc := `#!/bin/bash
set -euo pipefail
if [[ "${1:-}" == "--version" ]]; then echo "fake swiftc"; exit 0; fi
printf 'swiftc %s\n' "$*" >>"$TRACE_FILE"
out=""
while [[ $# -gt 0 ]]; do
  if [[ "$1" == "-o" ]]; then out="$2"; shift 2; continue; fi
  shift
done
install -m 755 /usr/bin/true "$out"
`
	fakeHdiutil := `#!/bin/bash
set -euo pipefail
printf 'hdiutil %s\n' "$*" >>"$TRACE_FILE"
src=""
last=""
while [[ $# -gt 0 ]]; do
  if [[ "$1" == "-srcfolder" ]]; then src="$2"; shift 2; continue; fi
  last="$1"
  shift
done
cp "$src/Vernier.app/Contents/Info.plist" "$STAGED_PLIST"
printf 'fixture dmg' >"$last"
`
	fakeMake := `#!/bin/bash
printf 'make %s\n' "$*" >>"$TRACE_FILE"
exit 1
`
	for name, body := range map[string]string{
		"swiftc":  fakeSwiftc,
		"hdiutil": fakeHdiutil,
		"make":    fakeMake,
	} {
		if err := os.WriteFile(filepath.Join(fakeBinDir, name), []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	return sandbox, fakeRepo, trueBin
}

func initSignedAppFixture(t *testing.T, repo, target string, binary []byte) {
	t.Helper()
	contents := filepath.Join(target, "Contents")
	for _, dir := range []string{"MacOS", "Helpers", "Resources"} {
		if err := os.MkdirAll(filepath.Join(contents, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	plistData, err := os.ReadFile(filepath.Join(repo, "macos", "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), plistData, 0644); err != nil {
		t.Fatal(err)
	}
	desk := filepath.Join(contents, "Helpers", "vrn-desk")
	if err := os.WriteFile(desk, binary, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contents, "MacOS", "Vernier"), binary, 0755); err != nil {
		t.Fatal(err)
	}
	for _, item := range []string{desk, target} {
		if out, cerr := exec.CommandContext(t.Context(), "codesign", "--force", "--sign", "-", item).CombinedOutput(); cerr != nil {
			t.Fatalf("codesign %s failed: %v\n%s", item, cerr, out)
		}
	}
}

func TestMakefileUntaggedRepoMacosVersion(t *testing.T) {
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	repoDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(repoDir, "mk"), 0755)
	mkData, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil || os.WriteFile(filepath.Join(repoDir, "Makefile"), mkData, 0644) != nil {
		t.Fatalf("copy Makefile: %v", err)
	}
	if testMk, rerr := os.ReadFile(filepath.Join(repoRoot, "mk", "test.mk")); rerr != nil || os.WriteFile(filepath.Join(repoDir, "mk", "test.mk"), testMk, 0644) != nil {
		t.Fatalf("copy mk/test.mk: %v", rerr)
	}
	runGit := func(dir string, args ...string) string {
		t.Helper()
		out, gerr := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if gerr != nil {
			t.Fatalf("git %v failed: %v\n%s", args, gerr, out)
		}
		return strings.TrimSpace(string(out))
	}
	initCommit := func(dir, file string) string {
		t.Helper()
		for _, a := range [][]string{{"init", "-q"}, {"add", file}, {"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "init"}} {
			runGit(dir, a...)
		}
		return runGit(dir, "rev-parse", "--short", "HEAD")
	}
	shortSHA := initCommit(repoDir, "Makefile")
	makeVersion := func() string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "make", "-n", "macos-sync")
		cmd.Dir = repoDir
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "VERSION=") && !strings.HasPrefix(kv, "BUILD_NUMBER=") && !strings.HasPrefix(kv, "MAKEFLAGS=") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		out, merr := cmd.CombinedOutput()
		m := regexp.MustCompile(`VERSION="([^"]+)"`).FindStringSubmatch(string(out))
		if merr != nil || len(m) != 2 {
			t.Fatalf("make -n macos-sync failed (%v):\n%s", merr, out)
		}
		return m[1]
	}

	untaggedVer, wantClean := makeVersion(), "0.0.0-dev."+shortSHA
	if untaggedVer != wantClean {
		t.Fatalf("untagged Makefile VERSION = %q, want %q", untaggedVer, wantClean)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "Makefile"), append(append([]byte(nil), mkData...), "\n# dirty\n"...), 0644); err != nil {
		t.Fatal(err)
	}
	if dirtyVer := makeVersion(); dirtyVer != wantClean+"-dirty" {
		t.Fatalf("dirty untagged Makefile VERSION = %q, want %q", dirtyVer, wantClean+"-dirty")
	}
	runGit(repoDir, "checkout", "--", "Makefile")
	runGit(repoDir, "-c", "tag.gpgsign=false", "tag", "v0.6.2")
	if taggedVer := makeVersion(); taggedVer != "v0.6.2" {
		t.Fatalf("tagged Makefile VERSION = %q, want v0.6.2", taggedVer)
	}
	if runtime.GOOS != "darwin" {
		return
	}
	sandbox, fakeRepo, trueBin := setupMacosVersionSandbox(t, repoRoot)
	fakeSHA := initCommit(fakeRepo, "macos/Info.plist")
	syncTarget := filepath.Join(sandbox, "SyncTarget", "Vernier.app")
	initSignedAppFixture(t, fakeRepo, syncTarget, trueBin)
	env := macosVersionTestEnv{
		fakeRepo: fakeRepo, syncTarget: syncTarget, appBundle: filepath.Join(fakeRepo, "macos", "build", "Vernier.app"),
		traceFile: filepath.Join(sandbox, "build.trace"), stagedPlist: filepath.Join(sandbox, "staged-Info.plist"),
		baseEnv: append(os.Environ(), "PATH="+filepath.Join(sandbox, "fakebin")+string(os.PathListSeparator)+os.Getenv("PATH"),
			"TRACE_FILE="+filepath.Join(sandbox, "build.trace"), "STAGED_PLIST="+filepath.Join(sandbox, "staged-Info.plist"),
			"BUNDLE_POSTGRES=0", "BUNDLE_LLAMA=0", "DEVELOPER_ID=-", "VERNIER_RELEASE_PROFILE=local", "VERNIER_WAIT_PID=", "VERNIER_WAIT_DESK_PID="),
	}
	plists := []string{filepath.Join(env.appBundle, "Contents", "Info.plist"), env.stagedPlist, filepath.Join(syncTarget, "Contents", "Info.plist")}
	scriptCmds := [][]string{
		{filepath.Join(fakeRepo, "macos", "build-app.sh")},
		{filepath.Join(fakeRepo, "macos", "build-dmg.sh")},
		{filepath.Join(fakeRepo, "macos", "sync-app.sh"), "--skip-build", "--app-dst", syncTarget, "--no-launch"},
	}
	for _, tc := range []struct {
		idx       int
		ver, want string
	}{{0, untaggedVer, untaggedVer}, {1, untaggedVer, untaggedVer}, {2, untaggedVer, untaggedVer}, {1, "", "0.0.0-dev." + fakeSHA}} {
		for _, p := range []string{env.appBundle, filepath.Join(fakeRepo, "dist"), env.stagedPlist} {
			_ = os.RemoveAll(p)
		}
		cmd := exec.CommandContext(t.Context(), "/bin/bash", scriptCmds[tc.idx]...)
		cmd.Env = env.env(tc.ver, "")
		if out, cerr := cmd.CombinedOutput(); cerr != nil {
			t.Fatalf("%s failed for VERSION=%q: %v\n%s", filepath.Base(scriptCmds[tc.idx][0]), tc.ver, cerr, out)
		} else if got, _ := readPlistVersions(t, plists[tc.idx]); got != tc.want {
			t.Fatalf("%s CFBundleShortVersionString = %q, want %q", filepath.Base(scriptCmds[tc.idx][0]), got, tc.want)
		}
	}
	for _, bad := range []string{shortSHA, "v1.2.3_rc1"} {
		for _, args := range scriptCmds {
			_ = os.Remove(env.traceFile)
			cmd := exec.CommandContext(t.Context(), "/bin/bash", args...)
			cmd.Env = env.env(bad, "")
			if out, cerr := cmd.CombinedOutput(); cerr == nil {
				t.Fatalf("%s accepted invalid VERSION=%q:\n%s", filepath.Base(args[0]), bad, out)
			} else if data, rerr := os.ReadFile(env.traceFile); rerr == nil {
				t.Fatalf("%s ran build tools for invalid VERSION=%q:\n%s", filepath.Base(args[0]), bad, data)
			}
		}
	}
}
