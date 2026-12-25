package desk

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"vernier/internal/desk/desktest"
	"vernier/internal/desk/pgops"
)

func TestSharedPGClusterForegroundPGIDAndTemplates(t *testing.T) {
	requireDeskPostgres(t)
	if sharedPG == nil {
		t.Fatal("expected sharedPG cluster to be initialized by TestMain")
	}

	owner, ok := readPIDFile(filepath.Join(sharedPG.Socket(), "owner.pid"))
	if !ok {
		t.Fatal("invalid PG owner PID")
	}
	ownerPGID, err := syscall.Getpgid(owner)
	if err != nil {
		t.Fatalf("getpgid(owner): %v", err)
	}
	pgPGID, err := syscall.Getpgid(sharedPG.PID())
	if err != nil {
		t.Fatalf("getpgid(postgres): %v", err)
	}
	if pgPGID != ownerPGID {
		t.Fatalf("shared postgres PGID=%d differs from owner PGID=%d (must stay foreground without setsid)", pgPGID, ownerPGID)
	}

	conn, err := sharedPG.ConnectAdmin(t.Context())
	if err != nil {
		t.Fatalf("connect admin: %v", err)
	}
	defer conn.Close(t.Context())

	for _, setting := range []struct {
		name string
		want string
	}{
		{"fsync", "off"},
		{"synchronous_commit", "off"},
		{"full_page_writes", "off"},
		{"autovacuum", "off"},
	} {
		var got string
		if err := conn.QueryRow(t.Context(), "SHOW "+setting.name).Scan(&got); err != nil {
			t.Fatalf("SHOW %s: %v", setting.name, err)
		}
		if got != setting.want {
			t.Fatalf("shared PG %s = %q, want %q", setting.name, got, setting.want)
		}
	}

	for _, tpl := range []string{testPGTemplateProj, testPGTemplateDemo} {
		var isTpl, allowConn bool
		if err := conn.QueryRow(t.Context(), "SELECT datistemplate, datallowconn FROM pg_database WHERE datname = $1", tpl).Scan(&isTpl, &allowConn); err != nil {
			t.Fatalf("inspect template %s: %v", tpl, err)
		}
		if !isTpl || allowConn {
			t.Fatalf("template %s: is_template=%v allow_connections=%v, want true/false", tpl, isTpl, allowConn)
		}
	}
}

func TestSharedPGTemplateIsolationAndCleanup(t *testing.T) {
	requireDeskPostgres(t)
	if sharedPG == nil {
		t.Fatal("expected sharedPG cluster to be initialized by TestMain")
	}

	// Concurrent template clones must never hit active-connection errors.
	const workers = 4
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			dbName, pool := createSharedTestDB(t, testPGTemplateProj)
			taskID := fmt.Sprintf("00000000-0000-0000-0000-0000000000%02d", idx+1)
			if _, err := pool.Exec(t.Context(), "INSERT INTO ctx_next.task(id, kind, title, owner_id) VALUES ($1, 'work', $2, 'tester')", taskID, "isolated-"+dbName); err != nil {
				errs <- fmt.Errorf("insert in %s: %w", dbName, err)
				return
			}
			var count int
			if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM ctx_next.task").Scan(&count); err != nil {
				errs <- fmt.Errorf("count in %s: %w", dbName, err)
				return
			}
			if count != 1 {
				errs <- fmt.Errorf("expected 1 isolated task in %s, got %d", dbName, count)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	// Demo template contains pre-seeded demo tasks.
	_, demoPool := createSharedTestDB(t, testPGTemplateDemo)
	var demoTasks int
	if err := demoPool.QueryRow(t.Context(), "SELECT count(*) FROM ctx_next.task").Scan(&demoTasks); err != nil {
		t.Fatalf("count demo template tasks: %v", err)
	}
	if demoTasks == 0 {
		t.Fatal("expected pre-seeded demo tasks in vrn_tpl_demo")
	}

	// Subtest cleanup must close pool and drop the cloned database.
	var droppedDB string
	t.Run("drop_on_cleanup", func(t *testing.T) {
		var poolName string
		poolName, _ = createSharedTestDB(t, testPGTemplateProj)
		droppedDB = poolName
	})
	conn, err := sharedPG.ConnectAdmin(t.Context())
	if err != nil {
		t.Fatalf("connect admin: %v", err)
	}
	defer conn.Close(t.Context())
	var stillExists bool
	if err := conn.QueryRow(t.Context(), "SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname = $1)", droppedDB).Scan(&stillExists); err != nil {
		t.Fatalf("check dropped db: %v", err)
	}
	if stillExists {
		t.Fatalf("expected cloned database %s to be dropped in t.Cleanup", droppedDB)
	}
}

func TestReapStalePGTestClusters(t *testing.T) {
	baseDir := t.TempDir()
	deadDir := filepath.Join(baseDir, testPGClusterPrefix+"dead-1")
	liveDir := filepath.Join(baseDir, testPGClusterPrefix+"live-1")
	otherDir := filepath.Join(baseDir, "unrelated-dir")
	for _, dir := range []string{deadDir, liveDir, otherDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(deadDir, "owner.pid"), []byte("99999999\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(liveDir, "owner.pid"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	writeTestClusterMarkers(t, deadDir)
	writeTestClusterMarkers(t, liveDir)
	cleaner := pgTestCleaner{signal: func(pid int, sig syscall.Signal) error {
		if sig != 0 {
			t.Fatalf("unexpected signal %v", sig)
		}
		return syscall.ESRCH
	}}
	reaped := cleaner.reap(baseDir)
	if reaped != 1 {
		t.Fatalf("reapStalePGTestClusters = %d, want 1", reaped)
	}
	if _, err := os.Stat(deadDir); !os.IsNotExist(err) {
		t.Fatalf("expected dead cluster dir removed, stat err=%v", err)
	}
	if _, err := os.Stat(liveDir); err != nil {
		t.Fatalf("expected live cluster dir preserved, stat err=%v", err)
	}
	if _, err := os.Stat(otherDir); err != nil {
		t.Fatalf("expected unrelated dir preserved, stat err=%v", err)
	}

	// Verify command guard never matches unrelated binaries or other data dirs.
	if isTestPostgresForDir("python3", "/usr/bin/python3 app.py", "/tmp/vrn-pgtest-x/postgres") {
		t.Fatal("non-postgres command must not match")
	}
	if isTestPostgresForDir("postgres", "/opt/pg17/bin/postgres -D /tmp/other/postgres", "/tmp/vrn-pgtest-x/postgres") {
		t.Fatal("postgres on different data dir must not match")
	}
	if !isTestPostgresForDir("postgres", "/opt/pg17/bin/postgres -D /tmp/vrn-pgtest-x/postgres", "/tmp/vrn-pgtest-x/postgres") {
		t.Fatal("matching postgres command must match")
	}
}

func TestReapStalePGTestClustersWithoutManifestAndShm(t *testing.T) {
	baseDir := t.TempDir()

	// 1. Directory left after failed initdb (dead owner, no desktest.json, no postgres.pid).
	initFailDir := filepath.Join(baseDir, testPGClusterPrefix+"initdb-fail")
	if err := os.MkdirAll(filepath.Join(initFailDir, "postgres"), 0700); err != nil {
		t.Fatal(err)
	}
	writePGMarker(t, filepath.Join(initFailDir, "owner.pid"), "99999991\n")

	// 2. Directory killed during bootstrap before desktest.json (dead owner, valid postgresql.conf, postmaster.pid with shmid).
	bootDir := filepath.Join(baseDir, testPGClusterPrefix+"bootstrap-kill")
	bootData := filepath.Join(bootDir, "postgres")
	if err := os.MkdirAll(bootData, 0700); err != nil {
		t.Fatal(err)
	}
	writePGMarker(t, filepath.Join(bootDir, "owner.pid"), "99999992\n")
	writePGMarker(t, filepath.Join(bootDir, "postgres.pid"), "55551\n")
	writePGMarker(t, filepath.Join(bootData, "postgresql.conf"),
		"cluster_name = '"+filepath.Base(bootDir)+"'\nunix_socket_directories = '"+bootDir+"'\n")
	writePGMarker(t, filepath.Join(bootData, "postmaster.pid"),
		"55551\n"+bootData+"\n1735128000\n5432\n"+bootDir+"\n\n  5432001   777111\nready\n")

	// 3. Completed cluster whose postgres resists SIGINT and dies on SIGKILL, leaving postmaster.pid with shmid.
	killDir := filepath.Join(baseDir, testPGClusterPrefix+"sigkill-shm")
	killData := filepath.Join(killDir, "postgres")
	if err := os.MkdirAll(killData, 0700); err != nil {
		t.Fatal(err)
	}
	writePGMarker(t, filepath.Join(killDir, "owner.pid"), "99999993\n")
	writePGMarker(t, filepath.Join(killDir, "postgres.pid"), "55552\n")
	writePGMarker(t, filepath.Join(killDir, "desktest.json"), `{"PID":55552,"BinDir":"/opt/bin"}`)
	writePGMarker(t, filepath.Join(killData, "postmaster.pid"),
		"55552\n"+killData+"\n1735128000\n5432\n"+killDir+"\n\n  5432001   777222\nready\n")

	killed := false
	var removedShm []int
	cleaner := pgTestCleaner{
		signal: func(pid int, sig syscall.Signal) error {
			if pid == 55552 {
				if sig == syscall.SIGKILL {
					killed = true
					return nil
				}
				if killed {
					return syscall.ESRCH
				}
				return nil
			}
			return syscall.ESRCH
		},
		inspect: func(pid int) (string, string, error) {
			return "postgres", "/opt/bin/postgres -D " + killData, nil
		},
		removeShm: func(shmid int) error {
			removedShm = append(removedShm, shmid)
			return nil
		},
	}
	if got := cleaner.reap(baseDir); got != 3 {
		t.Fatalf("reap = %d, want 3", got)
	}
	for _, dir := range []string{initFailDir, bootDir, killDir} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("expected %s removed, stat err=%v", dir, err)
		}
	}
	if len(removedShm) != 2 || (removedShm[0] != 777111 && removedShm[1] != 777111) || (removedShm[0] != 777222 && removedShm[1] != 777222) {
		t.Fatalf("removedShm = %v, want {777111, 777222}", removedShm)
	}
}

type pgTestCleaner struct {
	signal    func(int, syscall.Signal) error
	inspect   func(int) (string, string, error)
	grace     time.Duration
	removeShm func(int) error
}

var testCleaner = pgTestCleaner{
	signal:    syscall.Kill,
	inspect:   pgops.InspectProcessCommand,
	grace:     2 * time.Second,
	removeShm: desktest.RemoveShm,
}

func reapStalePGTestClusters(baseDir string) int { return testCleaner.reap(baseDir) }

func stopTrackedSubClusters(trackedPath string) { testCleaner.stopTracked(trackedPath) }

func privateTestDir(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.IsDir() && fi.Mode().Perm() == 0700 && fi.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}

func readTestMarker(path string) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	stat := fi.Sys().(*syscall.Stat_t)
	if !fi.Mode().IsRegular() || fi.Mode().Perm() != 0600 || stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 {
		return nil, os.ErrPermission
	}
	return os.ReadFile(path)
}

func readPIDFile(path string) (int, bool) {
	raw, err := readTestMarker(path)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 32)
	return int(pid), err == nil && pid > 1
}

func hasTestPGConfig(dir, pgData string) bool {
	raw, err := readTestMarker(filepath.Join(pgData, "postgresql.conf"))
	if err != nil {
		return false
	}
	conf := string(raw)
	if !strings.Contains(conf, "cluster_name = '"+filepath.Base(dir)+"'") {
		return false
	}
	escaped := strings.ReplaceAll(dir, "'", "''")
	if strings.Contains(conf, "unix_socket_directories = '"+escaped+"'") {
		return true
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	return strings.Contains(conf, "unix_socket_directories = '"+strings.ReplaceAll(resolved, "'", "''")+"'")
}

func (c pgTestCleaner) cleanupShm(data string) {
	desktest.CleanupPostmasterShm(data, c.signal, c.removeShm)
}

// A name or an old mtime is not evidence that the directory is disposable.
// Reap a completed test fixture with a dead owner and consistent PID files,
// or an incomplete fixture left behind by a failed initdb/bootstrap before
// desktest.json was written.
func (c pgTestCleaner) staleCluster(dir string) (int, bool) {
	if !privateTestDir(dir) {
		return 0, false
	}
	owner, ok := readPIDFile(filepath.Join(dir, "owner.pid"))
	if !ok || owner == os.Getpid() || !errors.Is(c.signal(owner, 0), syscall.ESRCH) {
		return 0, false
	}
	pgData := filepath.Join(dir, "postgres")
	pgDataExists := true
	if _, err := os.Lstat(pgData); err != nil {
		if !os.IsNotExist(err) {
			return 0, false
		}
		pgDataExists = false
	} else if !privateTestDir(pgData) {
		return 0, false
	}
	raw, err := readTestMarker(filepath.Join(dir, "desktest.json"))
	if err == nil {
		if !pgDataExists {
			return 0, false
		}
		pid, ok := readPIDFile(filepath.Join(dir, "postgres.pid"))
		var manifest struct {
			PID    int
			BinDir string
		}
		return pid, ok && json.Unmarshal(raw, &manifest) == nil &&
			manifest.PID == pid && filepath.IsAbs(manifest.BinDir)
	}
	if !os.IsNotExist(err) {
		return 0, false
	}
	if _, statErr := os.Lstat(filepath.Join(dir, "postgres.pid")); statErr == nil {
		pid, ok := readPIDFile(filepath.Join(dir, "postgres.pid"))
		return pid, ok && pgDataExists && hasTestPGConfig(dir, pgData)
	} else if !os.IsNotExist(statErr) {
		return 0, false
	}
	if !pgDataExists {
		return 0, true
	}
	if _, pmErr := os.Lstat(filepath.Join(pgData, "postmaster.pid")); os.IsNotExist(pmErr) {
		return 0, true
	} else if pmErr != nil || !hasTestPGConfig(dir, pgData) {
		return 0, false
	}
	pid, pmErr := testPostmaster(pgData)
	return pid, pmErr == nil
}

func (c pgTestCleaner) reap(baseDir string) int {
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return 0
	}
	reaped := 0
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), testPGClusterPrefix) {
			continue
		}
		dir := filepath.Join(baseDir, entry.Name())
		pid, ok := c.staleCluster(dir)
		if !ok {
			continue
		}
		pgData := filepath.Join(dir, "postgres")
		if pid > 0 && !c.stop(pid, pgData, dir) {
			continue
		}
		c.stopTracked(filepath.Join(dir, "tracked-clusters.log"))
		// The grace period may have allowed another server to start.
		current, ok := c.staleCluster(dir)
		if !ok || current != pid || (pid > 0 && !c.stopped(pid, pgData)) {
			continue
		}
		if err := os.RemoveAll(dir); err == nil {
			reaped++
		}
	}
	return reaped
}

func (c pgTestCleaner) stopTracked(trackedPath string) {
	root := filepath.Dir(trackedPath)
	if !privateTestDir(root) || !strings.HasPrefix(filepath.Base(root), testPGClusterPrefix) {
		return
	}
	raw, err := readTestMarker(trackedPath)
	if err != nil {
		return
	}
	for _, data := range strings.Split(string(raw), "\n") {
		// The shim uses private test directories below the same temp root.
		if data == filepath.Join(root, "postgres") || !safeTrackedPath(filepath.Dir(root), data) {
			continue
		}
		if pid, err := testPostmaster(data); err == nil {
			c.stop(pid, data, root)
		}
	}
}

func safeTrackedPath(base, data string) bool {
	if !filepath.IsAbs(data) || filepath.Clean(data) != data || filepath.Base(data) != "postgres" {
		return false
	}
	// macOS exposes /tmp as /private/tmp. Only the temporary root may
	// resolve differently. Any symlink below that boundary is unsafe.
	root, err := filepath.EvalSymlinks(base)
	if err != nil {
		return false
	}
	resolved, err := filepath.EvalSymlinks(data)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, resolved)
	return err == nil && filepath.IsLocal(rel) && (data == resolved || data == filepath.Join(base, rel)) &&
		privateTestDir(filepath.Dir(data)) && privateTestDir(data)
}

func sameTestDataDir(data, reported string) bool {
	if data == reported {
		return true
	}
	// PostgreSQL may record the physical path while -D used the temporary alias.
	resolved, err := filepath.EvalSymlinks(data)
	return err == nil && reported == resolved
}

func testPostmaster(data string) (int, error) {
	raw, err := readTestMarker(filepath.Join(data, "postmaster.pid"))
	if err != nil {
		return 0, err
	}
	info, err := pgops.ParsePostmasterPID(raw)
	if err != nil || info.PID <= 1 || info.PID > 1<<31-1 || !sameTestDataDir(data, info.DataDir) {
		return 0, os.ErrInvalid
	}
	return info.PID, nil
}

func (c pgTestCleaner) stopped(pid int, data string) bool {
	server, err := testPostmaster(data)
	return (os.IsNotExist(err) || (err == nil && server == pid)) && errors.Is(c.signal(pid, 0), syscall.ESRCH)
}

func (c pgTestCleaner) stop(pid int, data, root string) bool {
	marker := filepath.Base(root)
	if data == filepath.Join(root, "postgres") {
		marker = ""
	}
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGKILL} {
		if c.stopped(pid, data) {
			c.cleanupShm(data)
			return true
		}
		server, err := testPostmaster(data)
		if err != nil || server != pid || c.signal(pid, 0) != nil {
			return false
		}
		if marker == "" {
			if current, ok := c.staleCluster(root); !ok || current != pid {
				return false
			}
		} else if !safeTrackedPath(filepath.Dir(root), data) || !privateTestDir(root) {
			return false
		}
		comm, args, err := c.inspect(pid)
		if err != nil || !isTestPostgresForDir(comm, args, data) || !matchesTestOwner(args, marker) {
			return false
		}
		if err := c.signal(pid, sig); err != nil {
			return false
		}
		for deadline := time.Now().Add(c.grace); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
			if errors.Is(c.signal(pid, 0), syscall.ESRCH) {
				c.cleanupShm(data)
				return true
			}
		}
	}
	if c.stopped(pid, data) {
		c.cleanupShm(data)
		return true
	}
	return false
}

func isTestPostgresForDir(comm, args, data string) bool {
	fields := strings.Fields(args)
	return len(fields) >= 3 && pgops.IsPostgresCommand(comm, "") && pgops.IsPostgresCommand("", args) &&
		fields[1] == "-D" && sameTestDataDir(data, fields[2])
}

func matchesTestOwner(args, marker string) bool {
	fields := strings.Fields(args)
	if marker == "" {
		return len(fields) == 3
	}
	if len(fields) < 5 || fields[3] != "-c" || fields[4] != "cluster_name="+marker {
		return false
	}
	for i := 5; i < len(fields); i += 2 {
		if fields[i] != "-c" || i+1 == len(fields) || strings.HasPrefix(fields[i+1], "cluster_name=") || strings.HasPrefix(fields[i+1], "data_directory=") {
			return false
		}
	}
	return true
}

func featureProject(t *testing.T, server string) *App {
	t.Helper()
	requireDeskPostgres(t)
	if sharedPG == nil {
		if _, err := exec.LookPath("pg_config"); err != nil {
			t.Skip("pg_config unavailable")
		}
	}
	root, err := os.MkdirTemp("/tmp", "ctx-features-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("HOME", root)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_JIRA_URL", server)
	t.Setenv("VRN_JIRA_TOKEN", "")
	if server != "" {
		t.Setenv("VRN_JIRA_TOKEN", "test-only")
	}
	repo := filepath.Join(root, "empty")
	initRepo := exec.Command("git", "init", "-b", "main", "--template=", repo)
	initRepo.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "GIT_CONFIG_NOSYSTEM=1"}
	if err := initRepo.Run(); err != nil {
		t.Fatal(err)
	}
	if sharedPG != nil {
		return openSharedProjectApp(t, filepath.Join(root, "desk"), repo, "main")
	}
	app, err := OpenProject(t.Context(), filepath.Join(root, "desk"), repo, "main")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		app.coordination().StopCoordinatorChief()
		app.coordination().StopCoordinatorIntake()
		app.coordination().StopCoordinator()
		app.Close()
	})
	return app
}
