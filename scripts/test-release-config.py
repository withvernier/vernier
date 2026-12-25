"""Isolated configuration and installer checks. No external credentials or installation."""
import contextlib
import hashlib
import http.server
import json
import os
from pathlib import Path
import plistlib
import re
import shutil
import subprocess
import sys
import tempfile
import threading
import unittest

ROOT = Path(__file__).resolve().parents[1]
TOKEN = "fixture-token"
DATA = b"fixture binary"
DIGEST = hashlib.sha256(DATA).hexdigest()


def run(args, *, env=None, cwd=ROOT, check=True):
    return subprocess.run(
        args, cwd=cwd, env=env, check=check, text=True, capture_output=True, timeout=30
    )


def cli_rows():
    for line in (ROOT / "scripts/release-platforms.tsv").read_text().splitlines():
        if line.startswith("#"):
            continue
        kind, os_name, arch, requirement = line.split("\t")
        if kind == "cli":
            suffix = ".exe" if os_name == "windows" else ""
            yield [os_name, arch, requirement, f"vrn-{os_name}-{arch}{suffix}", f"vrn-desk-{os_name}-{arch}{suffix}"]


def fake_bin(directory, name, script):
    path = directory / name
    path.write_text("#!/bin/sh\n" + script)
    path.chmod(0o700)


@contextlib.contextmanager
def receiver(reply):
    calls = []

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            calls.append((self.path, self.headers.get("Authorization")))
            status, body, redirect = reply(self.path)
            self.send_response(status)
            if redirect:
                self.send_header("Location", redirect)
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *_):
            pass

    with http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler) as server:
        thread = threading.Thread(target=server.serve_forever)
        thread.start()
        try:
            yield f"http://127.0.0.1:{server.server_port}", calls
        finally:
            server.shutdown()
            thread.join()


class InstallerChecks:
    def assert_pinned_mirror(self, args, expected):
        primary, desk = expected
        manifest = f"{DIGEST}  {primary}\n{DIGEST}  {desk}\n".encode()

        def binary(path):
            if path == "/checksums.txt":
                return 200, manifest, None
            if path == f"/{primary}":
                return 200, DATA, None
            if path == f"/{desk}":
                return 200, b"wrong bytes", None
            return 404, b"", None

        with tempfile.TemporaryDirectory() as work, receiver(binary) as (origin, received):
            with receiver(lambda _: (302, b"", origin + "/checksums.txt")) as (router, redirects):
                env = os.environ | {
                    "VRN_INSTALL_DIR": str(Path(work) / "untouched"),
                    "VRN_BASE_URL": router,
                    "GITHUB_TOKEN": TOKEN,
                }
                env.pop("VRN_CHECKSUMS_SHA256", None)
                outcome = run(args, env=env, check=False)
                self.assertNotEqual(outcome.returncode, 0)
                self.assertIn("VRN_CHECKSUMS_SHA256", outcome.stderr)
                self.assertEqual(redirects, [])
                self.assertEqual(received, [])

                env["VRN_CHECKSUMS_SHA256"] = "0" * 64
                outcome = run(args, env=env, check=False)
                self.assertNotEqual(outcome.returncode, 0)
                self.assertIn("mismatch for checksums.txt", outcome.stderr)
                self.assertEqual(received, [("/checksums.txt", None)])
                self.assertEqual(redirects, [("/checksums.txt", None)])
                self.assertFalse(Path(env["VRN_INSTALL_DIR"]).exists())

            env["VRN_BASE_URL"] = origin
            env["VRN_CHECKSUMS_SHA256"] = hashlib.sha256(manifest).hexdigest()
            outcome = run(args, env=env, check=False)
            self.assertNotEqual(outcome.returncode, 0)
            self.assertIn(f"mismatch for {desk}", outcome.stderr)
            self.assertEqual(received[-3:], [("/checksums.txt", None), (f"/{primary}", None), (f"/{desk}", None)])
            self.assertFalse(Path(env["VRN_INSTALL_DIR"]).exists())


class UnixInstaller(unittest.TestCase, InstallerChecks):
    args = ["sh", "scripts/install.sh"]

    def test_asset_names(self):
        for os_name, arch, _, primary, desk in cli_rows():
            if os_name == "windows":
                continue
            with self.subTest(os=os_name, arch=arch), tempfile.TemporaryDirectory() as scratch:
                system = {"darwin": "Darwin", "linux": "Linux"}[os_name]
                machine = {"amd64": "x86_64", "arm64": "aarch64"}[arch]
                fake_bin(Path(scratch), "uname", f'case "$1" in -s) echo {system};; -m) echo {machine};; esac\n')
                env = os.environ | {"PATH": scratch + os.pathsep + os.environ["PATH"]}
                result = run(self.args + ["--list-assets"], env=env)
                self.assertEqual(result.stdout.splitlines(), [primary, desk])

    def test_pinned_mirror(self):
        expected = run(self.args + ["--list-assets"]).stdout.splitlines()
        self.assert_pinned_mirror(self.args, expected)

    def test_github_redirect_drops_authorization(self):
        with tempfile.TemporaryDirectory() as scratch:
            bin_dir = Path(scratch)
            log = bin_dir / "requests"
            fake_bin(bin_dir, "curl", """
header=absent
while [ "$#" -gt 0 ]; do
  case "$1" in
    --header) grep -Fxq 'Authorization: Bearer fixture-token' "${2#@}" || exit 1; header=present; shift 2 ;;
    --output) output="$2"; shift 2 ;;
    --) url="$2"; break ;;
    *) shift ;;
  esac
done
printf '%s %s\n' "$url" "$header" >> "$TEST_LOG"
case "$url" in
  https://github.com/*) printf '302 https://cdn.example.invalid/fixture' ;;
  https://cdn.example.invalid/*) printf '200 '; printf 'fixture' > "$output" ;;
  *) exit 2 ;;
esac
""")
            env = os.environ | {
                "PATH": scratch + os.pathsep + os.environ["PATH"], "TEST_LOG": str(log),
                "GITHUB_TOKEN": TOKEN, "VRN_CHECKSUMS_SHA256": "0" * 64,
            }
            env.pop("VRN_BASE_URL", None)
            result = run(self.args, env=env, check=False)
            self.assertIn("mismatch for checksums.txt", result.stderr)
            origin, cdn = log.read_text().splitlines()
            self.assertRegex(origin, r"^https://github\.com/\S+ present$")
            self.assertEqual(cdn, "https://cdn.example.invalid/fixture absent")


class PowerShellInstaller(unittest.TestCase, InstallerChecks):
    args = ["pwsh", "-NoProfile", "-NonInteractive", "-File", "scripts/install.ps1"]

    def test_asset_names(self):
        for os_name, arch, _, primary, desk in cli_rows():
            if os_name != "windows":
                continue
            env = os.environ | {"PROCESSOR_ARCHITECTURE": arch.upper()}
            result = run(self.args + ["-ListAssets"], env=env)
            self.assertEqual(result.stdout.splitlines(), [primary, desk])

    def test_pinned_mirror(self):
        expected = run(self.args + ["-ListAssets"]).stdout.splitlines()
        self.assert_pinned_mirror(self.args, expected)

    def test_github_redirect_drops_authorization(self):
        script = """
$ErrorActionPreference = 'Stop'
$tokens = $errors = $null
$ast = [System.Management.Automation.Language.Parser]::ParseFile(
    (Join-Path $PWD 'scripts/install.ps1'), [ref]$tokens, [ref]$errors)
$function = $ast.Find({ param($node)
    $node -is [System.Management.Automation.Language.FunctionDefinitionAst] -and
    $node.Name -eq 'Receive-ReleaseFile'
}, $false)
. ([scriptblock]::Create($function.Extent.Text))
$GitHubAuth = $true
$LocalMirror = $false
$env:GITHUB_TOKEN = 'fixture-token'
$script:records = [System.Collections.Generic.List[string]]::new()
$Client = [pscustomobject]@{}
$Client | Add-Member ScriptMethod SendAsync {
    param($request, $option)
    $script:records.Add("$($request.RequestUri.Host) $($request.Headers.Authorization)")
    if ($request.RequestUri.Host -eq 'github.com') {
        $response = [System.Net.Http.HttpResponseMessage]::new([System.Net.HttpStatusCode]::Found)
        $response.Headers.Location = [Uri]'https://cdn.example.invalid/asset'
    } else {
        $response = [System.Net.Http.HttpResponseMessage]::new([System.Net.HttpStatusCode]::OK)
        $response.Content = [System.Net.Http.StringContent]::new('fixture')
    }
    return [System.Threading.Tasks.Task[System.Net.Http.HttpResponseMessage]]::FromResult($response)
}
Receive-ReleaseFile 'https://github.com/owner/repo/releases/fixture' $env:FIXTURE_OUTPUT
$script:records | ConvertTo-Json -Compress
"""
        with tempfile.TemporaryDirectory() as scratch:
            path = Path(scratch) / "fixture"
            env = os.environ | {"FIXTURE_OUTPUT": str(path)}
            fixture_script = Path(scratch) / "fixture.ps1"
            fixture_script.write_text(script)
            result = run(["pwsh", "-NoProfile", "-NonInteractive", "-File", fixture_script], env=env, check=False)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertTrue(result.stdout.strip(), result.stderr)
            self.assertEqual(json.loads(result.stdout), ["github.com Bearer fixture-token", "cdn.example.invalid "], result.stdout)
            self.assertEqual(path.read_text(), "fixture")


class ReleaseConfiguration(unittest.TestCase):
    def test_matrix_requires_complete_pairs(self):
        rows = list(cli_rows())
        cli_output = run(["bash", "scripts/release-artifacts.sh", "list-cli"]).stdout
        self.assertEqual(cli_output.splitlines(), ["\t".join(row) for row in rows])
        required = {(os_name, arch) for os_name, arch, level, *_ in rows if level == "required"}
        self.assertEqual(required, {(os_name, arch) for os_name in ("darwin", "linux") for arch in ("amd64", "arm64")})
        self.assertEqual(run(["bash", "scripts/release-artifacts.sh", "list-dmg", "v3.2.1"]).stdout.strip(), "Vernier-v3.2.1-arm64.dmg")
        with tempfile.TemporaryDirectory() as scratch:
            folder = Path(scratch)
            checksums = []
            for _, _, level, *names in rows:
                if level == "required":
                    for name in names:
                        (folder / name).write_bytes(DATA)
                        checksums.append(f"{DIGEST}  {name}\n")
            (folder / "checksums.txt").write_text("".join(checksums))
            args = ["bash", "scripts/release-artifacts.sh", "verify-cli", folder]
            run(args)
            (folder / "vrn-windows-arm64.exe").write_bytes(DATA)
            self.assertIn("Missing release binary pair", run(args, check=False).stderr)

    def test_build_discards_incomplete_optional_pairs(self):
        with tempfile.TemporaryDirectory() as temp:
            sandbox = Path(temp)
            scripts = sandbox / "scripts"
            scripts.mkdir()
            for name in ("release-artifacts.sh", "release-platforms.tsv", "install.sh", "install.ps1"):
                shutil.copyfile(ROOT / "scripts" / name, scripts / name)
            (sandbox / "LICENSE").write_text("fixture")
            fake_bin(sandbox, "go-fixture", """
while [ "$#" -gt 1 ]; do
  case "$1" in
    -o) output="$2"; shift ;;
  esac
  shift
done
if [ "$GOOS" = windows ] && [ "$1" = ./cmd/vrn-desk ]; then exit 1; fi
printf 'fixture binary' > "$output"
""")
            args = ["bash", scripts / "release-artifacts.sh", "build", "v1.0.0", sandbox / "go-fixture", "-s -w"]
            run(args + ["0"], cwd=sandbox)
            dist = sandbox / "dist/v1.0.0"
            self.assertEqual(len(list(dist.glob("vrn-*"))), 8)
            self.assertEqual(list(dist.glob("*windows*")), [])
            failure = run(args + ["1"], cwd=sandbox, check=False)
            self.assertNotEqual(failure.returncode, 0)
            self.assertIn("Required release binaries for windows/", failure.stderr)
            self.assertEqual(len(list(dist.glob("vrn-*"))), 8)
            self.assertEqual(list((sandbox / "dist").glob(".release.*")), [])

    def test_ci_requires_pg17_all_tools(self):
        with tempfile.TemporaryDirectory() as scratch:
            folder = Path(scratch)
            for tool in ("postgres", "pg_ctl", "initdb", "pg_dump", "psql"):
                fake_bin(folder, tool, f"echo '{tool} (PostgreSQL) 17.12'\n")
            github_env = folder / "github-env"
            env = os.environ | {"GITHUB_ENV": str(github_env)}
            args = ["bash", "scripts/setup-ci-postgres.sh", folder]
            run(args, env=env)
            self.assertEqual(github_env.read_text(), f"VRN_PG_BIN={folder}\n")
            fake_bin(folder, "psql", "echo 'psql (PostgreSQL) 16.9'\n")
            outcome = run(args, env=env, check=False)
            self.assertNotEqual(outcome.returncode, 0)
            self.assertIn("PostgreSQL 17 required", outcome.stderr)

    def test_pin_versions(self):
        self.assertRegex((ROOT / ".bun-version").read_text().strip(), r"^\d+\.\d+\.\d+$")
        for name in ("ci.yml", "release.yml", "pages.yml"):
            workflow = (ROOT / ".github/workflows" / name).read_text()
            self.assertEqual(workflow.count("uses: oven-sh/setup-bun@v2"), workflow.count("bun-version-file: .bun-version"))
        dockerfile = (ROOT / "Dockerfile").read_text()
        version = re.search(r"^go (\S+)$", (ROOT / "go.mod").read_text(), re.M)[1]
        self.assertIn(f"FROM golang:{version}-bookworm@sha256:", dockerfile)
        self.assertRegex(dockerfile, r"FROM postgres:17\.\d+-bookworm@sha256:[0-9a-f]{64}")
        compose = (ROOT / "docker-compose.yml").read_text()
        self.assertRegex(compose, r'ollama/ollama:\d+\.\d+\.\d+@sha256:[0-9a-f]{64}')
        self.assertEqual(compose.count("image: *ollama-image"), 2)

    def test_tag_signing_profiles(self):
        cmd = ["bash", "scripts/release-artifacts.sh", "signing-profile"]
        values = {
            "DEVELOPER_ID": "Developer ID Application: Example (TEST)",
            "CERTIFICATE": "fixture",
            "CERTIFICATE_PASSWORD": "fixture",
            "APPLE_ID": "ci@example.invalid",
            "APPLE_TEAM_ID": "TEST",
            "NOTARY_PASSWORD": "fixture",
        }
        base_env = {
            k: v
            for k, v in os.environ.items()
            if k not in ("MACOS_ALLOW_ADHOC_RELEASE", "VERNIER_RELEASE_PROFILE", "CI", "GITHUB_ACTIONS")
        }
        all_mask = (1 << len(values)) - 1
        for mask in range(1 << len(values)):
            env = {k: v if mask & (1 << i) else "" for i, (k, v) in enumerate(values.items())}
            with self.subTest(mask=mask):
                result = run(cmd, env=base_env | env, check=False)
                if mask == all_mask:
                    self.assertEqual(result.returncode, 0)
                    self.assertEqual(result.stdout.strip(), "public")
                else:
                    self.assertNotEqual(result.returncode, 0)
                    self.assertEqual(result.stdout, "")
                    if mask == 0:
                        self.assertIn("MACOS_ALLOW_ADHOC_RELEASE=true", result.stderr)

        empty_creds = {k: "" for k in values}
        # Explicit opt-in allows ad hoc signing when all signing secrets are empty, including in CI.
        for ci_env in ({}, {"CI": "true", "GITHUB_ACTIONS": "true"}):
            with self.subTest(adhoc_opt_in=ci_env):
                result = run(cmd, env=base_env | empty_creds | ci_env | {"MACOS_ALLOW_ADHOC_RELEASE": "true"}, check=False)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(result.stdout.strip(), "local")

        # Non-"true" opt-in values must still fail closed.
        for bad_opt_in in ("", "false", "1", "TRUE"):
            with self.subTest(bad_opt_in=bad_opt_in):
                result = run(cmd, env=base_env | empty_creds | {"MACOS_ALLOW_ADHOC_RELEASE": bad_opt_in}, check=False)
                self.assertNotEqual(result.returncode, 0)
                self.assertEqual(result.stdout, "")

        # Opt-in must never downgrade partial or complete credentials.
        partial_result = run(
            cmd,
            env=base_env | empty_creds | {"DEVELOPER_ID": values["DEVELOPER_ID"], "MACOS_ALLOW_ADHOC_RELEASE": "true"},
            check=False,
        )
        self.assertNotEqual(partial_result.returncode, 0)
        self.assertEqual(partial_result.stdout, "")
        full_result = run(cmd, env=base_env | values | {"MACOS_ALLOW_ADHOC_RELEASE": "true"}, check=False)
        self.assertEqual(full_result.returncode, 0, full_result.stderr)
        self.assertEqual(full_result.stdout.strip(), "public")

        # Local developer explicit profile works outside CI, but cannot bypass fail-closed in CI.
        local_dev = run(cmd, env=base_env | empty_creds | {"VERNIER_RELEASE_PROFILE": "local"}, check=False)
        self.assertEqual(local_dev.returncode, 0, local_dev.stderr)
        self.assertEqual(local_dev.stdout.strip(), "local")
        for ci_flag in ({"CI": "true"}, {"GITHUB_ACTIONS": "true"}):
            with self.subTest(ci_local_rejected=ci_flag):
                ci_local = run(cmd, env=base_env | empty_creds | ci_flag | {"VERNIER_RELEASE_PROFILE": "local"}, check=False)
                self.assertNotEqual(ci_local.returncode, 0)
                self.assertEqual(ci_local.stdout, "")

        for bad in ("-", "Developer ID Application: ", "unrecognized"):
            env = base_env | values | {"DEVELOPER_ID": bad}
            self.assertNotEqual(run(cmd, env=env, check=False).returncode, 0)

    def test_release_warning_matches_signing_profile(self):
        cmd = ["bash", "scripts/release-artifacts.sh", "release-notes"]
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp) / "notes.md"
            text = "Release details\n"
            path.write_text(text)
            self.assertEqual(run([*cmd, "public", path]).stdout, text)
            notes = run([*cmd, "local", path]).stdout
            self.assertTrue(notes.startswith("> [!WARNING]"))
            self.assertIn("ad hoc", notes)
            self.assertIn("Gatekeeper", notes)
            self.assertTrue(notes.endswith(text))
            for invalid in ("", "unknown"):
                self.assertNotEqual(run([*cmd, invalid, path], check=False).returncode, 0)
            path.write_text("   \n")
            self.assertNotEqual(run([*cmd, "local", path], check=False).returncode, 0)

    def test_public_release_requires_credentials(self):
        env = os.environ | {"VERNIER_RELEASE_PROFILE": "public", "DEVELOPER_ID": "-", "NOTARY_PROFILE": ""}
        outcome = run(["bash", "macos/build-dmg.sh"], env=env, check=False)
        self.assertNotEqual(outcome.returncode, 0)
        self.assertIn("Public macOS release requires", outcome.stderr)
        workflow = (ROOT / ".github/workflows/release.yml").read_text()
        self.assertIn("'macos-release'", workflow)
        self.assertIn("MACOS_ALLOW_ADHOC_RELEASE", workflow)
        self.assertIn("verify-dmg", workflow)
        self.assertLess(workflow.index("Build and verify macOS disk image"), workflow.index("Upload verified macOS DMG"))


    def test_public_release_requires_signed_and_stapled_dmg(self):
        with tempfile.TemporaryDirectory() as temp:
            sandbox = Path(temp)
            macos = sandbox / "macos"
            (macos / "build/Vernier.app").mkdir(parents=True)
            (macos / "scripts").mkdir(parents=True)
            shutil.copyfile(ROOT / "macos/build-dmg.sh", macos / "build-dmg.sh")
            shutil.copyfile(ROOT / "macos/scripts/build-common.sh", macos / "scripts/build-common.sh")
            fake_bin(sandbox, "codesign", """
printf 'codesign %s\n' "$*" >>"$TRACE"
if [ "$1" = --display ]; then printf 'Authority=%s\n' "$DEVELOPER_ID" >&2; fi
""")
            fake_bin(sandbox, "hdiutil", """
for last do :; done
printf 'fixture dmg' >"$last"
""")
            fake_bin(sandbox, "xcrun", """
printf 'xcrun %s\n' "$*" >>"$TRACE"
if [ "$1" = notarytool ]; then printf '{"status":"%s"}\n' "$NOTARY_STATUS"; fi
""")
            trace = sandbox / "trace"
            env = os.environ | {
                "PATH": temp + os.pathsep + os.environ["PATH"], "TRACE": str(trace),
                "VERNIER_RELEASE_PROFILE": "public", "VERSION": "v1.0.0",
                "DEVELOPER_ID": "Developer ID Application: Fixture (FIXTURE)",
                "NOTARY_PROFILE": "fixture",
                "NOTARY_STATUS": "Invalid",
            }
            args = ["bash", macos / "build-dmg.sh"]
            outcome = run(args, cwd=sandbox, env=env, check=False)
            self.assertNotEqual(outcome.returncode, 0)
            self.assertIn("Notarization was not accepted", outcome.stderr)
            self.assertEqual(list((sandbox / "dist").glob("*.sha256")), [])
            env["NOTARY_STATUS"] = "Accepted"
            run(args, cwd=sandbox, env=env)
            cmds = trace.read_text()
            self.assertIn("codesign --verify --deep --strict", cmds)
            self.assertIn("codesign --force --timestamp --sign Developer ID Application:", cmds)
            self.assertLess(cmds.index("xcrun stapler staple"), cmds.index("xcrun stapler validate"))
            self.assertEqual(len(list((sandbox / "dist").glob("*.sha256"))), 1)


class AppDestination(unittest.TestCase):
    def app_fixture(self, directory, name):
        app = directory / name
        contents = app / "Contents"
        for relative in ("MacOS", "Helpers", "Resources"):
            (contents / relative).mkdir(parents=True)
        for relative in ("MacOS/Vernier", "Helpers/vrn-desk"):
            shutil.copyfile(directory / "process-fixture", contents / relative)
            (contents / relative).chmod(0o755)
        (contents / "Info.plist").write_bytes(plistlib.dumps({"CFBundleIdentifier": "dev.vernier.desk"}))
        return app

    def test_process_selection_with_two_bundles(self):
        with tempfile.TemporaryDirectory() as work:
            folder = Path(work)
            source = folder / "fixture.c"
            source.write_text("#include <unistd.h>\nint main(void) { for (;;) pause(); }\n")
            run(["cc", source, "-o", folder / "process-fixture"])
            first = self.app_fixture(folder, "First Vernier.app")
            second = self.app_fixture(folder, "Second Vernier.app")
            macos = folder / "macos"
            (macos / "scripts").mkdir(parents=True)
            shutil.copyfile(ROOT / "macos/install-app.sh", macos / "install-app.sh")
            shutil.copyfile(ROOT / "macos/scripts/app-destination.sh", macos / "scripts/app-destination.sh")
            built = macos / "build/Vernier.app"
            shutil.copytree(second, built)
            marker = "Contents/Resources/build-marker"
            (built / marker).write_text("replacement")
            first_process = subprocess.Popen([first / "Contents/MacOS/Vernier", "20"])
            second_process = subprocess.Popen([second / "Contents/MacOS/Vernier", "20"])
            try:
                code = 'source macos/scripts/app-destination.sh; dest="$(resolve_app_destination "$1")" && verify_vernier_bundle "$dest" && stop_bundle_processes "$dest" "$2"'
                env = os.environ | {"VERNIER_APP_DST": str(first)}
                run(["bash", macos / "install-app.sh", "--no-launch"], env=env)
                first_process.wait(timeout=5)
                self.assertIsNone(second_process.poll())
                self.assertEqual((first / marker).read_text(), "replacement")
                self.assertFalse((second / marker).exists())
            finally:
                for process in (first_process, second_process):
                    if process.poll() is None:
                        process.terminate()
                    process.wait(timeout=5)

            link = folder / "Alias.app"
            link.symlink_to(first)
            outcome = run(["bash", "-c", code, "test", link, ""], check=False)
            self.assertNotEqual(outcome.returncode, 0)
            (second / "Contents/Info.plist").write_bytes(plistlib.dumps({"CFBundleIdentifier": "dev.other.app"}))
            outcome = run(["bash", "-c", code, "test", second, ""], check=False)
            self.assertNotEqual(outcome.returncode, 0)


if __name__ == "__main__":
    groups = {"unix": UnixInstaller, "powershell": PowerShellInstaller, "config": ReleaseConfiguration, "app": AppDestination}
    selected = sys.argv[1] if len(sys.argv) > 1 else "config"
    suite = unittest.defaultTestLoader.loadTestsFromTestCase(groups[selected])
    result = unittest.TextTestRunner().run(suite)
    sys.exit(not result.wasSuccessful())
