package codecheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHasOpenSpecDirAndRunArchCheckNoOpenSpec(t *testing.T) {
	root := t.TempDir()
	writeVendorFixtureFile(t, root, "go.mod", "module example.com/noopenspec\n\ngo 1.24\n")
	writeVendorFixtureFile(t, root, "main.go", "package main\nfunc main() {}\n")

	present, err := HasOpenSpecDir(root)
	if err != nil || present {
		t.Fatalf("HasOpenSpecDir(no openspec) = (%v, %v), want (false, nil)", present, err)
	}

	out, err := RunArchCheck(ArchCheckOptions{Reflexion: true, Strict: true, Dir: root})
	if err != nil {
		t.Fatalf("RunArchCheck(-reflexion -strict without openspec) unexpected err: %v (out=%+v)", err, out)
	}
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("expected ok=true, got %+v", out)
	}
	if skipped, _ := out["skipped"].(bool); !skipped {
		t.Fatalf("expected skipped=true, got %+v", out)
	}
	if out["status"] != "skipped" || out["reason"] != NoOpenSpecReason || out["mode"] != "reflexion" {
		t.Fatalf("unexpected skipped reflexion payload: %+v", out)
	}

	catOut, err := RunArchCheck(ArchCheckOptions{Dir: root})
	if err != nil {
		t.Fatalf("RunArchCheck(catalog without openspec) unexpected err: %v (out=%+v)", err, catOut)
	}
	if skipped, _ := catOut["skipped"].(bool); !skipped || catOut["reason"] != NoOpenSpecReason || catOut["mode"] != "catalog" {
		t.Fatalf("unexpected skipped catalog payload: %+v", catOut)
	}
}

func TestHasOpenSpecDirFailClosedOnSymlinkFileAndMissingDir(t *testing.T) {
	t.Run("symlink_to_dir", func(t *testing.T) {
		outside := t.TempDir()
		root := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(root, "openspec")); err != nil {
			t.Fatal(err)
		}
		if present, err := HasOpenSpecDir(root); err == nil || present {
			t.Fatalf("expected error on openspec symlink, got (%v, %v)", present, err)
		}
		out, err := RunArchCheck(ArchCheckOptions{Reflexion: true, Strict: true, Dir: root})
		if err == nil {
			t.Fatalf("expected fail-closed error on openspec symlink, got out=%+v", out)
		}
		if ok, _ := out["ok"].(bool); ok {
			t.Fatalf("expected ok=false on symlink failure, got %+v", out)
		}
	})

	t.Run("dangling_symlink", func(t *testing.T) {
		root := t.TempDir()
		if err := os.Symlink(filepath.Join(root, "nonexistent-target"), filepath.Join(root, "openspec")); err != nil {
			t.Fatal(err)
		}
		if _, err := RunArchCheck(ArchCheckOptions{Reflexion: true, Strict: true, Dir: root}); err == nil {
			t.Fatal("expected fail-closed error on dangling openspec symlink")
		}
	})

	t.Run("regular_file", func(t *testing.T) {
		root := t.TempDir()
		writeVendorFixtureFile(t, root, "openspec", "not a directory\n")
		if present, err := HasOpenSpecDir(root); err == nil || present {
			t.Fatalf("expected error when openspec is a file, got (%v, %v)", present, err)
		}
		if _, err := RunArchCheck(ArchCheckOptions{Reflexion: true, Strict: true, Dir: root}); err == nil {
			t.Fatal("expected fail-closed error when openspec is a regular file")
		}
	})

	t.Run("missing_root_dir", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "does-not-exist")
		if _, err := RunArchCheck(ArchCheckOptions{Reflexion: true, Strict: true, Dir: missing}); err == nil {
			t.Fatal("expected fail-closed error when target dir does not exist")
		}
	})
}

func TestRunArchCheckReflexionStrictFailClosedWhenOpenSpecPresent(t *testing.T) {
	t.Run("broken_openspec_dir_fails_closed", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "openspec"), 0o755); err != nil {
			t.Fatal(err)
		}
		present, err := HasOpenSpecDir(root)
		if err != nil || !present {
			t.Fatalf("HasOpenSpecDir(empty openspec) = (%v, %v), want (true, nil)", present, err)
		}
		out, err := RunArchCheck(ArchCheckOptions{Reflexion: true, Strict: true, Dir: root})
		if err == nil {
			t.Fatalf("expected fail-closed error for empty openspec/, got out=%+v", out)
		}
		if _, hasSkipped := out["skipped"]; hasSkipped {
			t.Fatalf("broken openspec/ must not report skipped, got %+v", out)
		}
	})

	t.Run("divergence_in_openspec_repo_fails_closed", func(t *testing.T) {
		root := t.TempDir()
		writeVendorFixtureFile(t, root, "go.mod", "module example.com/div\n\ngo 1.24\n")
		writeVendorFixtureFile(t, root, "docs/adr/.keep", "")
		writeVendorFixtureFile(t, root, "pkg/a/a.go", "package a\nimport _ \"example.com/div/pkg/b\"\nfunc A() {}\n")
		writeVendorFixtureFile(t, root, "pkg/a/a_test.go", "package a\nimport \"testing\"\nfunc TestA(t *testing.T) {}\n")
		writeVendorFixtureFile(t, root, "pkg/b/b.go", "package b\nfunc B() {}\n")
		writeVendorFixtureFile(t, root, "openspec/specs/demo/spec.md", "## Requirements\n\n### Requirement: Demo\nSystem SHALL work.\n\n#### Scenario: Works\n- **WHEN** called\n- **THEN** ok\n- Test: `pkg/a/a_test.go#TestA`\n")
		writeVendorFixtureFile(t, root, "openspec/architecture.yaml", `system: {id: demo, name: Demo}
people: [{id: dev, name: Dev}]
external: [{id: ext, name: Ext}]
containers: [{id: app, name: App}]
components:
  - {id: comp-a, name: A, container: app, code: [pkg/a], capabilities: [demo]}
  - {id: comp-b, name: B, container: app, code: [pkg/b], capabilities: [demo]}
relations:
  - {from: dev, to: comp-a, label: Uses}
traces:
  - {component: comp-a, file: pkg/a/a.go, symbol: A, test: pkg/a/a_test.go#TestA}
`)
		out, err := RunArchCheck(ArchCheckOptions{Reflexion: true, Strict: true, Dir: root})
		if err == nil || !strings.Contains(err.Error(), "divergences") {
			t.Fatalf("expected strict reflexion divergence error, got err=%v out=%+v", err, out)
		}
		if _, hasSkipped := out["skipped"]; hasSkipped {
			t.Fatalf("openspec repo must not report skipped, got %+v", out)
		}
	})

	t.Run("vernier_real_repo_strict_not_skipped", func(t *testing.T) {
		repoRoot := filepath.Join("..", "..", "..")
		present, err := HasOpenSpecDir(repoRoot)
		if err != nil || !present {
			t.Fatalf("HasOpenSpecDir(vernier) = (%v, %v), want (true, nil)", present, err)
		}
		out, err := RunArchCheck(ArchCheckOptions{Reflexion: true, Strict: true, Dir: repoRoot})
		if err != nil {
			t.Fatalf("RunArchCheck(vernier -reflexion -strict) failed: %v (out=%+v)", err, out)
		}
		if ok, _ := out["ok"].(bool); !ok {
			t.Fatalf("expected ok=true on real repo, got %+v", out)
		}
		if _, hasSkipped := out["skipped"]; hasSkipped {
			t.Fatalf("real Vernier repo must not skip reflexion, got %+v", out)
		}
	})
}
