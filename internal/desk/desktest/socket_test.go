package desktest

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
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

func TestParsePostmasterShmID(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		wantPID   int
		wantDir   string
		wantShmID int
		wantOK    bool
	}{
		{
			name:      "pg17_empty_listen_addr",
			raw:       "42311\n/tmp/vrn-pgtest-a/postgres\n1735128000\n5432\n/tmp/vrn-pgtest-a\n\n  5432001    720896\nready   \n",
			wantPID:   42311,
			wantDir:   "/tmp/vrn-pgtest-a/postgres",
			wantShmID: 720896,
			wantOK:    true,
		},
		{
			name:      "pg17_with_listen_addr",
			raw:       "42312\n/tmp/vrn-pgtest-b/postgres\n1735128000\n5432\n/tmp/vrn-pgtest-b\n127.0.0.1\n  5432001    65537\nready   \n",
			wantPID:   42312,
			wantDir:   "/tmp/vrn-pgtest-b/postgres",
			wantShmID: 65537,
			wantOK:    true,
		},
		{
			name:      "six_line_fallback",
			raw:       "42313\n/tmp/vrn-pgtest-c/postgres\n1735128000\n5432\n/tmp/vrn-pgtest-c\n  5432001    9830404\n",
			wantPID:   42313,
			wantDir:   "/tmp/vrn-pgtest-c/postgres",
			wantShmID: 9830404,
			wantOK:    true,
		},
		{
			name:      "crlf_lines",
			raw:       "42314\r\n/tmp/vrn-pgtest-d/postgres\r\n1735128000\r\n5432\r\n/tmp/vrn-pgtest-d\r\n\r\n  5432001   16908290\r\nready\r\n",
			wantPID:   42314,
			wantDir:   "/tmp/vrn-pgtest-d/postgres",
			wantShmID: 16908290,
			wantOK:    true,
		},
		{
			name:    "too_short",
			raw:     "42315\n/tmp/vrn-pgtest-e/postgres\n",
			wantPID: 42315,
			wantDir: "/tmp/vrn-pgtest-e/postgres",
			wantOK:  false,
		},
		{
			name:    "invalid_shmid",
			raw:     "42316\n/tmp/vrn-pgtest-f/postgres\n1735128000\n5432\n/tmp/vrn-pgtest-f\n\n  5432001   -5\nready\n",
			wantPID: 42316,
			wantDir: "/tmp/vrn-pgtest-f/postgres",
			wantOK:  false,
		},
		{
			name:   "invalid_pid",
			raw:    "1\n/tmp/vrn-pgtest-g/postgres\n1735128000\n5432\n/tmp/vrn-pgtest-g\n\n  5432001   65537\n",
			wantOK: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pid, dir, shmid, ok := ParsePostmasterShmID([]byte(tc.raw))
			if pid != tc.wantPID || dir != tc.wantDir || shmid != tc.wantShmID || ok != tc.wantOK {
				t.Fatalf("got (%d, %q, %d, %v), want (%d, %q, %d, %v)",
					pid, dir, shmid, ok, tc.wantPID, tc.wantDir, tc.wantShmID, tc.wantOK)
			}
		})
	}
}

func TestCleanupPostmasterShm(t *testing.T) {
	makePGData := func(t *testing.T, pidLine, dirLine, shmLine string) string {
		t.Helper()
		pgData := filepath.Join(t.TempDir(), "postgres")
		if err := os.MkdirAll(pgData, 0700); err != nil {
			t.Fatal(err)
		}
		if dirLine == "" {
			dirLine = pgData
		}
		content := pidLine + "\n" + dirLine + "\n1735128000\n5432\n/tmp/sock\n\n" + shmLine + "\nready\n"
		if err := os.WriteFile(filepath.Join(pgData, "postmaster.pid"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return pgData
	}

	t.Run("dead_pid_removes_shm", func(t *testing.T) {
		pgData := makePGData(t, "998877", "", "  5432001   720896")
		var removed []int
		cleaned := CleanupPostmasterShm(pgData,
			func(pid int, sig syscall.Signal) error {
				if pid != 998877 || sig != 0 {
					t.Fatalf("unexpected signal(%d, %v)", pid, sig)
				}
				return syscall.ESRCH
			},
			func(shmid int) error {
				removed = append(removed, shmid)
				return nil
			},
		)
		if !cleaned || !slices.Equal(removed, []int{720896}) {
			t.Fatalf("cleaned=%v removed=%v, want true [720896]", cleaned, removed)
		}
	})

	t.Run("live_pid_skips_removal", func(t *testing.T) {
		pgData := makePGData(t, "998877", "", "  5432001   720896")
		var removed []int
		cleaned := CleanupPostmasterShm(pgData,
			func(int, syscall.Signal) error { return nil },
			func(shmid int) error { removed = append(removed, shmid); return nil },
		)
		if cleaned || len(removed) != 0 {
			t.Fatalf("live PID must not trigger ipcrm: cleaned=%v removed=%v", cleaned, removed)
		}
	})

	t.Run("eperm_skips_removal", func(t *testing.T) {
		pgData := makePGData(t, "998877", "", "  5432001   720896")
		var removed []int
		cleaned := CleanupPostmasterShm(pgData,
			func(int, syscall.Signal) error { return syscall.EPERM },
			func(shmid int) error { removed = append(removed, shmid); return nil },
		)
		if cleaned || len(removed) != 0 {
			t.Fatalf("EPERM PID must not trigger ipcrm: cleaned=%v removed=%v", cleaned, removed)
		}
	})

	t.Run("mismatched_datadir_skips_removal", func(t *testing.T) {
		pgData := makePGData(t, "998877", "/elsewhere/postgres", "  5432001   720896")
		var removed []int
		cleaned := CleanupPostmasterShm(pgData,
			func(int, syscall.Signal) error { return syscall.ESRCH },
			func(shmid int) error { removed = append(removed, shmid); return nil },
		)
		if cleaned || len(removed) != 0 {
			t.Fatalf("mismatched DataDir must not trigger ipcrm: cleaned=%v removed=%v", cleaned, removed)
		}
	})

	t.Run("symlink_postmaster_pid_rejected", func(t *testing.T) {
		pgData := filepath.Join(t.TempDir(), "postgres")
		if err := os.MkdirAll(pgData, 0700); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "real.pid")
		if err := os.WriteFile(target, []byte("998877\n"+pgData+"\n1\n5432\n/tmp\n\n  5432001   720896\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(pgData, "postmaster.pid")); err != nil {
			t.Fatal(err)
		}
		var removed []int
		cleaned := CleanupPostmasterShm(pgData,
			func(int, syscall.Signal) error { return syscall.ESRCH },
			func(shmid int) error { removed = append(removed, shmid); return nil },
		)
		if cleaned || len(removed) != 0 {
			t.Fatalf("symlink postmaster.pid must not trigger ipcrm: cleaned=%v removed=%v", cleaned, removed)
		}
	})
}

func TestClusterCloseCleansPostmasterShmBeforeRemoveAll(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ClusterPrefix+"close-shm")
	pgData := filepath.Join(dir, "postgres")
	if err := os.MkdirAll(pgData, 0700); err != nil {
		t.Fatal(err)
	}
	pidContent := "998877\n" + pgData + "\n1735128000\n5432\n" + dir + "\n\n  5432001   655360\nready\n"
	if err := os.WriteFile(filepath.Join(pgData, "postmaster.pid"), []byte(pidContent), 0600); err != nil {
		t.Fatal(err)
	}
	var removed []int
	c := newCluster(dir)
	c.owner = &Bootstrap{}
	c.signalFn = func(pid int, sig syscall.Signal) error { return syscall.ESRCH }
	c.removeShm = func(shmid int) error {
		if _, err := os.Stat(filepath.Join(pgData, "postmaster.pid")); err != nil {
			t.Fatalf("postmaster.pid already deleted before shmid cleanup: %v", err)
		}
		removed = append(removed, shmid)
		return nil
	}
	c.Close()
	if !slices.Equal(removed, []int{655360}) {
		t.Fatalf("removed shmids=%v, want [655360]", removed)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("expected cluster dir removed, stat err=%v", err)
	}
}
