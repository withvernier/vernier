package project

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDirectoryRejectsCheckoutAndHardLink(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".vernier")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const id = "c61bba8c-bb93-4134-a553-63c23130f754"
	const host = "127.0.0.1:19876"
	path := filepath.Join(dir, "projects.json")
	if err := os.WriteFile(path, []byte(`[{"id":"`+id+`","name":"North","port":19876}]`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := Directory(id, host, nil); len(got) != 1 {
		t.Fatalf("private registry: %+v", got)
	}
	if got := Directory(id, host, &dir); got != nil {
		t.Fatalf("registry in checkout: %+v", got)
	}
	alias := filepath.Join(home, "checkout")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	if got := Directory(id, host, &alias); got != nil {
		t.Fatalf("registry in aliased checkout: %+v", got)
	}
	if err := os.Link(path, filepath.Join(home, "linked")); err != nil {
		t.Fatal(err)
	}
	if got := Directory(id, host, nil); got != nil {
		t.Fatalf("hard-linked registry: %+v", got)
	}
}
