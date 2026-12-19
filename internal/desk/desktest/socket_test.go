package desktest

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExternalPGRejectsOrdinaryDirectory(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, ClusterPrefix+"unrelated")
	if err := os.Mkdir(socket, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(socket, "postgres")
	if err := os.WriteFile(marker, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, ClusterPrefix+"symlink")
	if err := os.Symlink(socket, link); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"localhost", "/tmp", socket, link} {
		if _, err := Attach(t.Context(), value); err == nil {
			t.Fatalf("accepted non-test socket %q", value)
		}
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "untouched" {
		t.Fatalf("changed foreign directory: %q, %v", data, err)
	}
}

func TestExternalPGIsolatedClones(t *testing.T) {
	var suite Suite
	t.Cleanup(suite.Close)
	name, db := suite.Database(t, Project)
	var tasks int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM ctx_next.task").Scan(&tasks); err != nil || tasks != 0 {
		t.Fatalf("unmigrated or dirty project: %v tasks=%d", err, tasks)
	}
	owner := suite.cluster
	if dir := InheritedSocket(); dir != "" && (dir != owner.Socket() || owner.externalStop != nil) {
		t.Fatalf("failed to reuse %s", dir)
	}
	peer, err := Attach(t.Context(), owner.Socket())
	if err != nil {
		t.Fatal(err)
	}
	t.Run("second_client", func(t *testing.T) {
		t.Cleanup(peer.Close)
		second, demo := peer.Database(t, Demo)
		if second == name || peer.PID() != owner.PID() {
			t.Fatalf("shared clone or wrong server: %s %s", name, second)
		}
		if err := demo.QueryRow(t.Context(), "SELECT count(*) FROM ctx_next.task").Scan(&tasks); err != nil || tasks == 0 {
			t.Fatalf("unseeded demo: %v tasks=%d", err, tasks)
		}
		if _, err := peer.cloneFromTemplate(t.Context(), "other"); err == nil {
			t.Fatal("accepted unknown template")
		}
	})
	if err := db.Ping(t.Context()); err != nil {
		t.Fatalf("peer shutdown affected owner: %v", err)
	}
}
