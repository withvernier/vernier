package desk

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

func writePGMarker(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func writeTestClusterMarkers(t *testing.T, dir string) {
	t.Helper()
	writePGMarker(t, filepath.Join(dir, "postgres.pid"), "12345\n")
	writePGMarker(t, filepath.Join(dir, "desktest.json"), `{"PID":12345,"BinDir":"/opt/bin"}`)
	data := filepath.Join(dir, "postgres")
	writePGMarker(t, filepath.Join(data, "postmaster.pid"), "12345\n"+data+"\n")
}

func TestPGCleanupRejectsUnprovenOwnership(t *testing.T) {
	for _, name := range []string{"missing-owner", "invalid-owner", "live-owner", "permission", "missing-manifest", "unsafe-dir", "symlink-dir", "symlink-owner", "wrong-data", "new-server"} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			dir := filepath.Join(base, testPGClusterPrefix+"fixture")
			owner := filepath.Join(dir, "owner.pid")
			writeTestClusterMarkers(t, dir)
			if name != "missing-owner" {
				writePGMarker(t, owner, "987654321\n")
			}
			var err error
			switch name {
			case "invalid-owner":
				writePGMarker(t, owner, "4294967297\n")
			case "missing-manifest":
				err = os.Remove(filepath.Join(dir, "desktest.json"))
			case "unsafe-dir":
				err = os.Chmod(dir, 0755)
			case "symlink-dir", "symlink-owner":
				path := dir
				if name == "symlink-owner" {
					path = owner
				}
				target := filepath.Join(base, "other")
				if err := os.Rename(path, target); err != nil {
					t.Fatal(err)
				}
				err = os.Symlink(target, path)
			case "wrong-data":
				writePGMarker(t, filepath.Join(dir, "postgres/postmaster.pid"), "12345\n/elsewhere\n")
			case "new-server":
				writePGMarker(t, filepath.Join(dir, "postgres/postmaster.pid"), "22222\n"+filepath.Join(dir, "postgres")+"\n")
			}
			if err != nil {
				t.Fatal(err)
			}
			old := time.Unix(1, 0)
			if name == "missing-owner" {
				if err := os.Chtimes(dir, old, old); err != nil {
					t.Fatal(err)
				}
			}
			c := pgTestCleaner{signal: func(pid int, sig syscall.Signal) error {
				if sig != 0 {
					t.Fatalf("unexpected signal %v", sig)
				}
				if name == "live-owner" && pid == 987654321 {
					return nil
				}
				if name == "permission" {
					return syscall.EPERM
				}
				return syscall.ESRCH
			}}
			if c.reap(base) != 0 {
				t.Fatal("removed unproven cluster")
			}
			if _, err := os.Lstat(dir); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPGCleanupRevalidatesBeforeSignalsAndRemoval(t *testing.T) {
	for _, name := range []string{"graceful", "recycled", "owner-restarted", "still-live", "empty-args", "data-prefix", "no-D", "probe-error"} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			dir := filepath.Join(base, testPGClusterPrefix+"fixture")
			writeTestClusterMarkers(t, dir)
			writePGMarker(t, filepath.Join(dir, "owner.pid"), "987654321\n")
			args := "/opt/bin/postgres -D " + filepath.Join(dir, "postgres")
			var got, want []syscall.Signal
			switch name {
			case "graceful", "recycled", "owner-restarted":
				want = []syscall.Signal{syscall.SIGINT}
			case "still-live":
				want = []syscall.Signal{syscall.SIGINT, syscall.SIGKILL}
			case "empty-args":
				args = ""
			case "data-prefix":
				args += "-other"
			case "no-D":
				args = "postgres -c " + filepath.Join(dir, "postgres")
			}
			c := pgTestCleaner{
				signal: func(pid int, sig syscall.Signal) error {
					if pid == 987654321 && name == "owner-restarted" && len(got) > 0 {
						return nil
					}
					if pid == 987654321 || (name == "graceful" && len(got) > 0) {
						return syscall.ESRCH
					}
					if name == "probe-error" {
						return syscall.EIO
					}
					if sig != 0 {
						got = append(got, sig)
					}
					return nil
				},
				inspect: func(pid int) (string, string, error) {
					if name == "recycled" && len(got) > 0 {
						return "postgres", "postgres -D /elsewhere", nil
					}
					return "postgres", args, nil
				},
			}
			reaped := c.reap(base)
			if !slices.Equal(got, want) || (reaped == 1) != (name == "graceful") {
				t.Fatalf("signals %v, want %v, reaped %d", got, want, reaped)
			}
		})
	}
}

func TestPGCleanupTrackedRequiresMatchingShimMarker(t *testing.T) {
	base := newTempDeskDir(t, "ctx-cleanup-")
	dir := filepath.Join(base, testPGClusterPrefix+"fixture")
	log := filepath.Join(dir, "tracked-clusters.log")
	data := filepath.Join(base, "child", "postgres")
	physical, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	canonical := filepath.Join(physical, "child", "postgres")
	writePGMarker(t, filepath.Join(data, "postmaster.pid"), "12345\n"+canonical+"\n")
	if !safeTrackedPath(base, canonical) {
		t.Fatalf("rejected physical temp path %s", canonical)
	}
	writePGMarker(t, log, data+"\n")
	args := "/opt/bin/postgres -D " + data
	marker := " -c cluster_name=" + filepath.Base(dir)
	var signals int
	c := pgTestCleaner{
		signal: func(pid int, sig syscall.Signal) error {
			if signals > 0 {
				return syscall.ESRCH
			}
			if sig != 0 {
				signals++
			}
			return nil
		},
		inspect: func(pid int) (string, string, error) { return "postgres", args, nil },
	}
	for _, suffix := range []string{"", marker + "-other", marker + " -D /elsewhere", marker + " -c data_directory=/elsewhere"} {
		args = "postgres -D " + data + suffix
		c.stopTracked(log)
		if signals > 0 {
			t.Fatalf("accepted %q", args)
		}
	}
	args = "postgres -D " + canonical + marker + " -c fsync=off"
	c.stopTracked(log)
	if signals != 1 {
		t.Fatalf("valid tracked process received %d signals", signals)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(filepath.Dir(data), alias); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(alias, "postgres"), data + "/../postgres", "postgres", filepath.Join(t.TempDir(), "postgres")} {
		if safeTrackedPath(base, path) {
			t.Errorf("accepted unsafe tracked path %q", path)
		}
	}
}
