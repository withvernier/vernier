package projectid

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestProjectIDOutsideGit(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, link, " " + link + " "} {
		if root, ok := Resolve(path); ok || root != want {
			t.Fatalf("outside Git: got %q, %t, want %q, false", root, ok, want)
		}
	}
	if root, ok := Resolve("  "); ok || root != "" {
		t.Fatalf("blank path: %q, %t", root, ok)
	}
	if root, ok := WorktreeRoot(dir); ok || root != "" {
		t.Fatalf("unexpected checkout: %q, %t", root, ok)
	}
}

func TestProjectIDPortContract(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("VRN_RUNTIME_PORTS_DIR", "")
	if got := PortsDir(); got != filepath.Join(home, ".vernier", "runtime", "ports") {
		t.Fatalf("default ports: %q", got)
	}
	t.Setenv("VRN_RUNTIME_PORTS_DIR", " /tmp/ports ")
	if got := PortsDir(); got != "/tmp/ports" {
		t.Fatalf("ports override: %q", got)
	}
	if Hash(" ") != "" || Hash(" abc ") != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal("repository digest changed")
	}
	got, err := json.Marshal(PortRecord{Repo: "/repo", RepoHash: "abc", Port: 9456, PID: 42})
	if err != nil || string(got) != `{"repo":"/repo","repo_hash":"abc","port":9456,"pid":42}` || HeaderRepoHash != "X-VRN-Repo-Hash" {
		t.Fatalf("invalid record %s: %v", got, err)
	}
}
