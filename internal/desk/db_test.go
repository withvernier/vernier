package desk

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"vernier/internal/desk/pgops"
)

var pgProcessAliveFn = func(pid int) error { return syscall.Kill(pid, 0) }

func TestSharedPGClusterForegroundPGIDAndTemplates(t *testing.T) {
	requireDeskPostgres(t)
	if sharedPG == nil {
		t.Fatal("expected sharedPG cluster to be initialized by TestMain")
	}

	selfPGID, err := syscall.Getpgid(os.Getpid())
	if err != nil {
		t.Fatalf("getpgid(self): %v", err)
	}
	pgPGID, err := syscall.Getpgid(sharedPG.PID())
	if err != nil {
		t.Fatalf("getpgid(postgres): %v", err)
	}
	if pgPGID != selfPGID {
		t.Fatalf("shared postgres PGID=%d differs from test binary PGID=%d (must stay foreground without setsid)", pgPGID, selfPGID)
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
	origAlive := pgProcessAliveFn
	t.Cleanup(func() { pgProcessAliveFn = origAlive })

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

	pgProcessAliveFn = func(pid int) error {
		if pid == 99999999 {
			return syscall.ESRCH
		}
		return nil
	}

	reaped := reapStalePGTestClusters(baseDir)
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

func reapStalePGTestClusters(baseDir string) int {
	matches, err := filepath.Glob(filepath.Join(baseDir, testPGClusterPrefix+"*"))
	if err != nil {
		return 0
	}
	reaped, selfPID := 0, os.Getpid()
	for _, dir := range matches {
		fi, err := os.Stat(dir)
		if err != nil || !fi.IsDir() {
			continue
		}
		if ownerPID, ok := readPIDFile(filepath.Join(dir, "owner.pid")); ok {
			if ownerPID == selfPID || isPIDAlive(ownerPID) {
				continue
			}
		} else if time.Since(fi.ModTime()) < 5*time.Second {
			continue
		}
		stopTrackedSubClusters(filepath.Join(dir, "tracked-clusters.log"))
		stopClusterFromPIDFiles(filepath.Join(dir, "postgres"), filepath.Join(dir, "postgres.pid"))
		if err := os.RemoveAll(dir); err == nil {
			reaped++
		}
	}
	return reaped
}

func stopTrackedSubClusters(trackedPath string) {
	raw, err := os.ReadFile(trackedPath)
	if err != nil {
		return
	}
	seen := make(map[string]struct{})
	for _, line := range strings.Split(string(raw), "\n") {
		pgData := strings.TrimSpace(line)
		if pgData == "" {
			continue
		}
		if _, dup := seen[pgData]; dup {
			continue
		}
		seen[pgData] = struct{}{}
		stopClusterFromPIDFiles(pgData, "")
	}
}

func stopClusterFromPIDFiles(pgData, extraPIDFile string) {
	if raw, err := os.ReadFile(filepath.Join(pgData, "postmaster.pid")); err == nil {
		if info, err := pgops.ParsePostmasterPID(raw); err == nil && info.PID > 0 {
			stopStalePostgresPID(info.PID, pgData)
		}
	}
	if extraPIDFile != "" {
		if pid, ok := readPIDFile(extraPIDFile); ok && pid > 0 {
			stopStalePostgresPID(pid, pgData)
		}
	}
}

func stopStalePostgresPID(pid int, pgData string) {
	if !isPIDAlive(pid) {
		return
	}
	comm, args, err := pgops.InspectProcessCommand(pid)
	if err != nil || !isTestPostgresForDir(comm, args, pgData) {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGINT)
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		if !isPIDAlive(pid) {
			return
		}
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

func isTestPostgresForDir(comm, args, pgData string) bool {
	if !pgops.IsPostgresCommand(comm, args) {
		return false
	}
	return pgData == "" || args == "" || strings.Contains(args, pgData)
}

func readPIDFile(path string) (int, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(strings.SplitN(string(raw), "\n", 2)[0]))
	return pid, err == nil && pid > 0
}

func isPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := pgProcessAliveFn(pid)
	return err == nil || errors.Is(err, syscall.EPERM)
}
