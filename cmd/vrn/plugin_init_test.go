package main

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/pkg/pluginapi"
)

func TestPluginInitScaffoldsAllLanguages(t *testing.T) {
	cases := []struct {
		lang      string
		wantFiles []string
	}{
		{lang: "go", wantFiles: []string{"manifest.json", "go.mod", "main.go", "README.md"}},
		{lang: "python", wantFiles: []string{"manifest.json", "plugin.py", "README.md"}},
		{lang: "ts", wantFiles: []string{"manifest.json", "plugin.ts", "README.md"}},
	}

	for _, tc := range cases {
		t.Run(tc.lang, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "scaffold-"+tc.lang)
			out, _, err := runPluginCLI(t, []string{
				"plugin", "init", "acme.demo",
				"--lang", tc.lang,
				"--dir", dir,
				"--capability", "demo.echo",
			}, "")
			if err != nil {
				t.Fatalf("vrn plugin init (%s) failed: %v", tc.lang, err)
			}
			if !strings.Contains(out, "acme.demo") {
				t.Fatalf("expected output to mention plugin id, got:\n%s", out)
			}

			for _, name := range tc.wantFiles {
				if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
					t.Fatalf("expected scaffold file %s: %v", name, err)
				}
			}

			rawManifest, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
			if err != nil {
				t.Fatalf("read manifest.json: %v", err)
			}
			m, err := pluginapi.ParseManifest(rawManifest)
			if err != nil {
				t.Fatalf("pluginapi.ParseManifest failed: %v\n%s", err, string(rawManifest))
			}
			if err := m.Validate(); err != nil {
				t.Fatalf("manifest.Validate failed: %v", err)
			}
			if m.ID != "acme.demo" || len(m.Capabilities) != 1 || m.Capabilities[0] != "demo.echo" {
				t.Fatalf("unexpected manifest identity/capabilities: %+v", m)
			}

			readme, err := os.ReadFile(filepath.Join(dir, "README.md"))
			if err != nil {
				t.Fatalf("read README.md: %v", err)
			}
			if !strings.Contains(string(readme), "vrn plugin install") || !strings.Contains(string(readme), "--sha256") {
				t.Fatalf("README missing install instructions:\n%s", string(readme))
			}

			switch tc.lang {
			case "go":
				fset := token.NewFileSet()
				if _, err := parser.ParseFile(fset, filepath.Join(dir, "main.go"), nil, 0); err != nil {
					t.Fatalf("generated main.go has invalid Go syntax: %v", err)
				}
			case "python":
				fi, err := os.Stat(filepath.Join(dir, "plugin.py"))
				if err != nil {
					t.Fatalf("stat plugin.py: %v", err)
				}
				if fi.Mode().Perm()&0o111 == 0 {
					t.Fatalf("plugin.py must be executable, got mode %o", fi.Mode().Perm())
				}
				pySrc, _ := os.ReadFile(filepath.Join(dir, "plugin.py"))
				if !strings.HasPrefix(string(pySrc), "#!/usr/bin/env python3") || !strings.Contains(string(pySrc), "demo/echo") {
					t.Fatalf("unexpected plugin.py content")
				}
			case "ts":
				tsSrc, _ := os.ReadFile(filepath.Join(dir, "plugin.ts"))
				if !strings.Contains(string(tsSrc), "plugin/initialize") || !strings.Contains(string(tsSrc), "demo/echo") {
					t.Fatalf("unexpected plugin.ts content")
				}
			}
		})
	}
}

func TestPluginInitJSONAndOffline(t *testing.T) {
	if !isPluginOfflineCommand([]string{"init", "acme.demo"}) {
		t.Fatal("expected 'plugin init' to be treated as an offline command")
	}
	dir := filepath.Join(t.TempDir(), "json-out")
	out, _, err := runPluginCLI(t, []string{"plugin", "init", "acme.json", "--lang", "python", "--dir", dir, "--json"}, "")
	if err != nil {
		t.Fatalf("plugin init --json failed: %v", err)
	}
	var res pluginInitResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("decode json output: %v\n%s", err, out)
	}
	if res.ID != "acme.json" || res.Lang != "python" || res.Dir != dir || len(res.Files) != 3 {
		t.Fatalf("unexpected json result: %+v", res)
	}
}

func TestPluginInitRejectsInvalidNamesAndFlags(t *testing.T) {
	badNames := []string{
		"../escape",
		"foo/bar",
		`foo\bar`,
		"a..b",
		"BadUpper",
		"x",
		"-leading-dash",
		"1digit-start",
	}
	for _, bad := range badNames {
		dir := filepath.Join(t.TempDir(), "out")
		if _, _, err := runPluginCLI(t, []string{"plugin", "init", bad, "--dir", dir}, ""); err == nil {
			t.Fatalf("expected invalid plugin name %q to be rejected", bad)
		}
	}

	dir := filepath.Join(t.TempDir(), "bad-lang")
	if _, _, err := runPluginCLI(t, []string{"plugin", "init", "acme.demo", "--lang", "rust", "--dir", dir}, ""); err == nil {
		t.Fatal("expected unsupported --lang to fail")
	}
	if _, _, err := runPluginCLI(t, []string{"plugin", "init", "acme.demo", "--capability", "invalidcap", "--dir", dir}, ""); err == nil {
		t.Fatal("expected invalid --capability to fail")
	}
}

func TestPluginInitExistingDirGuard(t *testing.T) {
	nonEmpty := filepath.Join(t.TempDir(), "existing")
	if err := os.MkdirAll(nonEmpty, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(nonEmpty, "keep.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, _, err := runPluginCLI(t, []string{"plugin", "init", "acme.demo", "--dir", nonEmpty}, ""); err == nil {
		t.Fatal("expected non-empty existing directory to be rejected without --force")
	}
	if _, err := os.Stat(filepath.Join(nonEmpty, "manifest.json")); !os.IsNotExist(err) {
		t.Fatalf("manifest.json must not be created when guard refuses overwrite")
	}

	if _, _, err := runPluginCLI(t, []string{"plugin", "init", "acme.demo", "--dir", nonEmpty, "--force"}, ""); err != nil {
		t.Fatalf("expected --force to allow overwriting existing directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(nonEmpty, "manifest.json")); err != nil {
		t.Fatalf("expected manifest.json after --force: %v", err)
	}

	emptyDir := filepath.Join(t.TempDir(), "empty")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runPluginCLI(t, []string{"plugin", "init", "acme.empty", "--dir", emptyDir}, ""); err != nil {
		t.Fatalf("expected empty existing directory to succeed without --force: %v", err)
	}
}
