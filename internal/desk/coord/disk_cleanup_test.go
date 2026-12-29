package coord

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/pgops"
)

func writeSizedFile(t *testing.T, p string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(p), err)
	}
	if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

func assertPathExists(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); err != nil {
		t.Fatalf("expected path to remain intact %s: %v", p, err)
	}
}

func assertPathRemoved(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected path to be removed %s, stat err=%v", p, err)
	}
}

func findCleanupItem(t *testing.T, rep DiskCleanupReport, name string) DiskCleanupItemResult {
	t.Helper()
	for _, it := range rep.Items {
		if it.Name == name {
			return it
		}
	}
	t.Fatalf("cleanup item %q not found in %+v", name, rep.Items)
	return DiskCleanupItemResult{}
}

func TestDiskCleanupRunnerTempDirsAndProtectedPaths(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	oldTime := now.Add(-2 * time.Hour)
	freshTime := now.Add(-5 * time.Minute)

	tempRoot := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "precious.txt")
	writeSizedFile(t, outsideFile, 1024)

	staleWorker := filepath.Join(tempRoot, "vrn-worker-gotmp-stale")
	staleEval := filepath.Join(tempRoot, "vrn-eval-gotmp-stale")
	freshWorker := filepath.Join(tempRoot, "vrn-worker-gotmp-fresh")
	activeWorker := filepath.Join(tempRoot, "vrn-worker-gotmp-active")
	unrelated := filepath.Join(tempRoot, "other-app-tmp")
	symlinkDir := filepath.Join(tempRoot, "vrn-worker-gotmp-link")

	const mib = 1024 * 1024
	writeSizedFile(t, filepath.Join(staleWorker, "a.bin"), mib)
	writeSizedFile(t, filepath.Join(staleEval, "b.bin"), mib/2)
	writeSizedFile(t, filepath.Join(freshWorker, "c.bin"), mib)
	writeSizedFile(t, filepath.Join(activeWorker, "d.bin"), mib)
	writeSizedFile(t, filepath.Join(unrelated, "e.bin"), mib)
	if err := os.Symlink(outsideDir, symlinkDir); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	for _, dir := range []string{staleWorker, staleEval, activeWorker, unrelated} {
		if err := os.Chtimes(dir, oldTime, oldTime); err != nil {
			t.Fatalf("chtimes %s: %v", dir, err)
		}
	}
	if err := os.Chtimes(freshWorker, freshTime, freshTime); err != nil {
		t.Fatalf("chtimes fresh: %v", err)
	}

	pol := DiskCleanupPolicy{Enabled: true, AutoDetect: false}
	runner := NewDiskCleanupRunner(DiskCleanupOptions{
		Policy: &pol,
		Now:    func() time.Time { return now },
	})
	req := DiskCleanupRequest{
		TempRoot:       tempRoot,
		ProtectedPaths: map[string]struct{}{activeWorker: {}},
		GraceWindow:    30 * time.Minute,
		Now:            now,
		DryRun:         true,
	}

	dryRep, err := runner.Run(context.Background(), req)
	if err != nil {
		t.Fatalf("dry-run error: %v", err)
	}
	if !dryRep.DryRun || dryRep.FreedBytes != mib+mib/2 || dryRep.FreedMB != 1.5 {
		t.Fatalf("unexpected dry-run report: %+v", dryRep)
	}
	assertPathExists(t, staleWorker)
	assertPathExists(t, staleEval)

	req.DryRun = false
	rep, err := runner.Run(context.Background(), req)
	if err != nil {
		t.Fatalf("clean error: %v", err)
	}
	if rep.DryRun || rep.FreedBytes != mib+mib/2 || rep.FreedMB != 1.5 {
		t.Fatalf("unexpected clean report: %+v", rep)
	}
	assertPathRemoved(t, staleWorker)
	assertPathRemoved(t, staleEval)
	assertPathExists(t, freshWorker)
	assertPathExists(t, activeWorker)
	assertPathExists(t, unrelated)
	assertPathExists(t, symlinkDir)
	assertPathExists(t, outsideFile)
}

func TestDiskCleanupAutoDetectProvidersGoJSPythonRust(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	caches := t.TempDir()
	const chunk = 512 * 1024 // 0.5 MiB

	for _, marker := range []string{
		"go.mod", "web/bun.lock", "pnpm-lock.yaml", "package-lock.json",
		"uv.lock", "requirements.txt", "Cargo.toml",
	} {
		writeSizedFile(t, filepath.Join(repo, filepath.FromSlash(marker)), 16)
	}
	rustSrc := filepath.Join(repo, "src", "lib.rs")
	rustTarget := filepath.Join(repo, "target", "debug", "app")
	writeSizedFile(t, rustSrc, 64)
	writeSizedFile(t, rustTarget, 128)

	envMap := map[string]string{
		"GOCACHE":               filepath.Join(caches, "go"),
		"BUN_INSTALL_CACHE_DIR": filepath.Join(caches, "bun"),
		"PNPM_STORE_DIR":        filepath.Join(caches, "pnpm"),
		"npm_config_cache":      filepath.Join(caches, "npm"),
		"UV_CACHE_DIR":          filepath.Join(caches, "uv"),
		"PIP_CACHE_DIR":         filepath.Join(caches, "pip"),
		"CARGO_HOME":            filepath.Join(caches, "cargo"),
	}
	cacheFiles := map[string]string{
		"go":   filepath.Join(envMap["GOCACHE"], "obj.a"),
		"bun":  filepath.Join(envMap["BUN_INSTALL_CACHE_DIR"], "pkg.tgz"),
		"pnpm": filepath.Join(envMap["PNPM_STORE_DIR"], "v3", "store.bin"),
		"npm":  filepath.Join(envMap["npm_config_cache"], "cache.bin"),
		"uv":   filepath.Join(envMap["UV_CACHE_DIR"], "wheel.whl"),
		"pip":  filepath.Join(envMap["PIP_CACHE_DIR"], "http.bin"),
		"rust": filepath.Join(envMap["CARGO_HOME"], "registry", "cache", "serde.crate"),
	}
	for _, f := range cacheFiles {
		writeSizedFile(t, f, chunk)
	}

	var invoked []string
	pol := DiskCleanupPolicy{
		Enabled:          true,
		AutoDetect:       true,
		DisableProviders: []string{"npm", "runner-temp"},
	}
	runner := NewDiskCleanupRunner(DiskCleanupOptions{
		Policy:    &pol,
		HomeDir:   caches,
		CacheDir:  caches,
		LookupEnv: func(k string) (string, bool) { v, ok := envMap[k]; return v, ok },
		LookPath:  func(file string) (string, error) { return "/fake/bin/" + file, nil },
		RunCommand: func(_ context.Context, dir, name string, args ...string) ([]byte, error) {
			invoked = append(invoked, name+" "+strings.Join(args, " "))
			switch name {
			case "go":
				_ = os.RemoveAll(cacheFiles["go"])
			case "bun":
				_ = os.RemoveAll(cacheFiles["bun"])
			case "pnpm":
				_ = os.RemoveAll(cacheFiles["pnpm"])
			case "uv":
				_ = os.RemoveAll(cacheFiles["uv"])
			case "pip3", "pip":
				_ = os.RemoveAll(cacheFiles["pip"])
			}
			return []byte("ok"), nil
		},
	})

	dryRep, err := runner.Run(context.Background(), DiskCleanupRequest{RepoPath: repo, DryRun: true})
	if err != nil {
		t.Fatalf("dry-run error: %v", err)
	}
	if len(invoked) != 0 {
		t.Fatalf("dry-run must not execute commands, got %v", invoked)
	}
	if dryRep.FreedBytes != 6*chunk || dryRep.FreedMB != 3.0 {
		t.Fatalf("dry-run freed = %d bytes (%.2f MB), want %d (3.0 MB)", dryRep.FreedBytes, dryRep.FreedMB, 6*chunk)
	}
	for _, f := range cacheFiles {
		assertPathExists(t, f)
	}

	rep, err := runner.Run(context.Background(), DiskCleanupRequest{RepoPath: repo, DryRun: false})
	if err != nil {
		t.Fatalf("clean error: %v", err)
	}
	if len(rep.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", rep.Errors)
	}
	if rep.FreedBytes != 6*chunk || rep.FreedMB != 3.0 {
		t.Fatalf("clean freed = %d bytes (%.2f MB), want %d (3.0 MB)", rep.FreedBytes, rep.FreedMB, 6*chunk)
	}
	wantCmds := []string{
		"go clean -cache -testcache",
		"bun pm cache rm",
		"pnpm store prune",
		"uv cache prune",
		"pip3 cache purge",
	}
	if !slices.Equal(invoked, wantCmds) {
		t.Fatalf("invoked commands = %v, want %v", invoked, wantCmds)
	}
	// Disabled npm cache, Rust repo source/target must remain untouched; Rust registry cache cleaned.
	assertPathExists(t, cacheFiles["npm"])
	assertPathRemoved(t, cacheFiles["rust"])
	assertPathExists(t, rustSrc)
	assertPathExists(t, rustTarget)
}

func TestDiskCleanupDeclarativePolicyRulesAndControlCase(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	outside := t.TempDir()
	outsideSecret := filepath.Join(outside, "do-not-delete.txt")
	writeSizedFile(t, outsideSecret, 2048)

	// Allowed cache dir inside repo + protected repo dirs + active worktree + symlink escape.
	allowedCache := filepath.Join(repo, ".cache", "build", "artifact.o")
	activeWTFile := filepath.Join(repo, ".worktrees", "coord-vrn-1390-active", "work.go")
	gitObjFile := filepath.Join(repo, ".git", "objects", "obj")
	policyFile := filepath.Join(repo, ".vernier", "policy.yaml")
	protectedSub := filepath.Join(repo, "tmp", "active-run")
	protectedSubFile := filepath.Join(protectedSub, "state.json")
	writeSizedFile(t, allowedCache, 1024*1024)
	writeSizedFile(t, activeWTFile, 1024)
	writeSizedFile(t, gitObjFile, 1024)
	writeSizedFile(t, policyFile, 1024)
	writeSizedFile(t, protectedSubFile, 1024)

	escapeLink := filepath.Join(repo, ".cache", "escape")
	if err := os.Symlink(outside, escapeLink); err != nil {
		t.Fatalf("symlink escape: %v", err)
	}

	var ranCmds []string
	freeBytes := int64(5 * 1024 * 1024)
	pol := DiskCleanupPolicy{
		Enabled:          true,
		AutoDetect:       false,
		DisableProviders: []string{"runner-temp"},
		Paths: []string{
			".cache/build",
			".cache/missing",
			"../outside",
			".worktrees/coord-vrn-1390-active",
			".git/objects",
			".vernier/policy.yaml",
			".cache/escape",
			"tmp/active-run",
		},
		Commands: []DiskCleanupCommand{
			{Name: "custom-make", Command: "make clean-cache", Timeout: 5 * time.Second},
			{Name: "unsafe-shell", Command: "sh -c 'rm -rf /'", Timeout: 5 * time.Second},
			{Name: "unsafe-rm", Command: "rm -rf .cache/build", Timeout: 5 * time.Second},
			{Name: "unsafe-pipe", Command: "go clean -cache; id", Timeout: 5 * time.Second},
		},
	}
	runner := NewDiskCleanupRunner(DiskCleanupOptions{
		Policy:   &pol,
		LookPath: func(file string) (string, error) { return "/usr/bin/" + file, nil },
		RunCommand: func(_ context.Context, dir, name string, args ...string) ([]byte, error) {
			ranCmds = append(ranCmds, name+" "+strings.Join(args, " "))
			freeBytes += 2 * 1024 * 1024 // simulate 2 MiB freed by make clean-cache
			return []byte("cleaned"), nil
		},
		DiskFreeBytes: func(string) (int64, bool) { return freeBytes, true },
	})

	req := DiskCleanupRequest{
		RepoPath: repo,
		ProtectedPaths: map[string]struct{}{
			filepath.Join(repo, ".worktrees", "coord-vrn-1390-active"): {},
			protectedSub: {},
		},
	}

	rep, err := runner.Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}

	assertPathRemoved(t, filepath.Join(repo, ".cache", "build"))
	assertPathExists(t, activeWTFile)
	assertPathExists(t, gitObjFile)
	assertPathExists(t, policyFile)
	assertPathExists(t, protectedSubFile)
	assertPathExists(t, outsideSecret)

	if !slices.Equal(ranCmds, []string{"make clean-cache"}) {
		t.Fatalf("ranCmds = %v, want [make clean-cache]", ranCmds)
	}
	if rep.FreedMB != 3.0 {
		t.Fatalf("FreedMB = %.2f, want 3.0 (1 MiB path + 2 MiB cmd)", rep.FreedMB)
	}
	missing := findCleanupItem(t, rep, "policy-path:.cache/missing")
	if !missing.Skipped || missing.SkipReason != "not_found" {
		t.Fatalf("missing path item = %+v", missing)
	}
	for _, blockedName := range []string{
		"policy-path:../outside",
		"policy-path:.worktrees/coord-vrn-1390-active",
		"policy-path:.git/objects",
		"policy-path:.vernier/policy.yaml",
		"policy-path:.cache/escape",
		"policy-path:tmp/active-run",
		"policy-cmd:unsafe-shell",
		"policy-cmd:unsafe-rm",
		"policy-cmd:unsafe-pipe",
	} {
		item := findCleanupItem(t, rep, blockedName)
		if item.Error == "" {
			t.Errorf("expected error for blocked item %q, got %+v", blockedName, item)
		}
	}
}

func TestDiskCleanupDisabledPolicyAndCustomCleaner(t *testing.T) {
	t.Parallel()

	disabled := DiskCleanupPolicy{Enabled: false, AutoDetect: true}
	rOff := NewDiskCleanupRunner(DiskCleanupOptions{Policy: &disabled})
	repOff, err := rOff.Run(context.Background(), DiskCleanupRequest{RepoPath: t.TempDir()})
	if err != nil {
		t.Fatalf("disabled Run error: %v", err)
	}
	if len(repOff.Items) != 0 || repOff.FreedBytes != 0 {
		t.Fatalf("expected empty report when disabled, got %+v", repOff)
	}

	custom := &stubDiskCleaner{name: "orphan-worktrees", detected: true, freedBytes: 4 * 1024 * 1024}
	pol := DiskCleanupPolicy{Enabled: true, AutoDetect: false, DisableProviders: []string{"runner-temp"}}
	rCustom := NewDiskCleanupRunner(DiskCleanupOptions{Policy: &pol, ExtraCleaners: []DiskCleaner{custom}})
	rep, err := rCustom.Run(context.Background(), DiskCleanupRequest{RepoPath: t.TempDir(), DryRun: true})
	if err != nil {
		t.Fatalf("custom Run error: %v", err)
	}
	if !custom.called || !custom.lastDryRun || rep.FreedMB != 4.0 {
		t.Fatalf("unexpected custom cleaner result: called=%v dry=%v rep=%+v", custom.called, custom.lastDryRun, rep)
	}
}

func TestDiskCleanupTimeoutStopsExecution(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	pol := DiskCleanupPolicy{
		Enabled:          true,
		AutoDetect:       false,
		DisableProviders: []string{"runner-temp"},
		Commands: []DiskCleanupCommand{
			{Name: "slow-cmd", Command: "go clean -cache", Timeout: 5 * time.Second},
			{Name: "second-cmd", Command: "pnpm store prune", Timeout: 5 * time.Second},
		},
	}
	var calls []string
	runner := NewDiskCleanupRunner(DiskCleanupOptions{
		Policy:   &pol,
		LookPath: func(file string) (string, error) { return "/usr/bin/" + file, nil },
		RunCommand: func(ctx context.Context, _ string, name string, args ...string) ([]byte, error) {
			calls = append(calls, name)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	})

	rep, err := runner.Run(context.Background(), DiskCleanupRequest{
		RepoPath: repo,
		Timeout:  40 * time.Millisecond,
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if !slices.Equal(calls, []string{"go"}) {
		t.Fatalf("expected second command not to start after timeout, calls=%v", calls)
	}
	if len(rep.Errors) == 0 {
		t.Fatalf("expected timeout error recorded in report, got %+v", rep)
	}
}

func TestDiskCleanupProviderSkipsProtectedCacheDir(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	writeSizedFile(t, filepath.Join(repo, "Cargo.toml"), 16)
	cargoHome := t.TempDir()
	rustCache := filepath.Join(cargoHome, "registry", "cache")
	crateFile := filepath.Join(rustCache, "important.crate")
	writeSizedFile(t, crateFile, 2048)

	pol := DiskCleanupPolicy{
		Enabled:          true,
		AutoDetect:       true,
		DisableProviders: []string{"runner-temp"},
	}
	runner := NewDiskCleanupRunner(DiskCleanupOptions{
		Policy:    &pol,
		LookupEnv: func(k string) (string, bool) { return cargoHome, k == "CARGO_HOME" },
		LookPath:  func(string) (string, error) { return "", errors.New("not found") },
	})

	rep, err := runner.Run(context.Background(), DiskCleanupRequest{
		RepoPath:       repo,
		ProtectedPaths: map[string]struct{}{rustCache: {}},
	})
	if err != nil {
		t.Fatalf("Run error: %v", err)
	}
	item := findCleanupItem(t, rep, "rust")
	if !item.Skipped || item.SkipReason != "protected_path" {
		t.Fatalf("expected rust provider skipped for protected_path, got %+v", item)
	}
	assertPathExists(t, crateFile)
}

type stubDiskCleaner struct {
	name       string
	detected   bool
	freedBytes int64
	called     bool
	lastDryRun bool
}

func (s *stubDiskCleaner) Name() string                                    { return s.name }
func (s *stubDiskCleaner) Detect(context.Context, DiskCleanupRequest) bool { return s.detected }
func (s *stubDiskCleaner) Clean(_ context.Context, req DiskCleanupRequest) DiskCleanupItemResult {
	s.called = true
	s.lastDryRun = req.DryRun
	return DiskCleanupItemResult{Name: s.name, Kind: "custom", DryRun: req.DryRun, FreedBytes: s.freedBytes}
}

func writeValidPGTestBackup(t *testing.T, parentDir, name string, createdAt time.Time, payloadBytes int) (string, int64) {
	t.Helper()
	dir := filepath.Join(parentDir, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	dump := bytes.Repeat([]byte("-- dump\n"), max(payloadBytes/8, 1))
	sum := sha256.Sum256(dump)
	manifest, _ := json.Marshal(pgops.BackupManifest{
		Version: pgops.BackupManifestVersion, CreatedAt: createdAt.UTC().Format(time.RFC3339Nano),
		SchemaVersion: pgops.SupportedSchemaVersion, DumpFile: pgops.BackupDumpFile,
		SHA256: hex.EncodeToString(sum[:]), SizeBytes: int64(len(dump)),
	})
	if err := os.WriteFile(filepath.Join(dir, pgops.BackupDumpFile), dump, 0o600); err != nil {
		t.Fatalf("write dump: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, pgops.BackupManifestFile), manifest, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	return dir, sumDirSizes(dir)
}

func TestDiskCleanupPGStorageRetentionAndLogRotation(t *testing.T) {
	t.Parallel()
	dataRoot := t.TempDir()
	preMigDir, regularBase := pgops.PreMigrationBackupsDir(dataRoot), filepath.Join(dataRoot, "backups")
	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

	regularDir, _ := writeValidPGTestBackup(t, regularBase, "backup-regular-001", base.Add(-24*time.Hour), 2048)
	var snapDirs [5]string
	var snapSizes [5]int64
	for i := range snapDirs {
		snapDirs[i], snapSizes[i] = writeValidPGTestBackup(t, preMigDir, fmt.Sprintf("backup-20261229T100%d00Z", i), base.Add(time.Duration(i)*time.Minute), 1024+i*256)
	}
	pendingDir, brokenDir := filepath.Join(preMigDir, ".pending-snap"), filepath.Join(preMigDir, "backup-broken")
	writeSizedFile(t, filepath.Join(pendingDir, "tmp.dump"), 512)
	writeSizedFile(t, filepath.Join(brokenDir, "manifest.json"), 64)

	logPath := pgops.PostgresLogPath(dataRoot)
	logHead, logTail, arch1Orig := bytes.Repeat([]byte("A"), 6*1024), bytes.Repeat([]byte("Z"), 1024), bytes.Repeat([]byte("1"), 512)
	logOrig := append(slices.Clone(logHead), logTail...)
	if err := os.WriteFile(logPath, logOrig, 0o600); err != nil {
		t.Fatalf("write postgres.log: %v", err)
	}
	if err := os.WriteFile(logPath+".1", arch1Orig, 0o600); err != nil {
		t.Fatalf("write postgres.log.1: %v", err)
	}
	writeSizedFile(t, logPath+".2", 768)
	writeSizedFile(t, logPath+".3", 1024)
	beforeLogInfo, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("stat postgres.log: %v", err)
	}

	pol := DiskCleanupPolicy{Enabled: true, AutoDetect: false, DisableProviders: []string{"runner-temp"}}
	runner := NewDiskCleanupRunner(DiskCleanupOptions{
		Policy:    &pol,
		PGStorage: &PGStorageCleanupOptions{PreMigrationKeep: 3, PostgresLogMaxBytes: 4 * 1024, PostgresLogArchiveMaxBytes: 1024, PostgresLogKeepArchives: 2},
	})
	wantPreMigFreed, wantLogFreed := snapSizes[0]+snapSizes[1], int64(len(logOrig)-len(logTail))+768+1024

	// Control case: dry_run reports exact freed_bytes without modifying or deleting any file.
	dryRep, err := runner.Run(context.Background(), DiskCleanupRequest{DataRoot: dataRoot, DryRun: true})
	if err != nil || len(dryRep.Errors) != 0 || dryRep.FreedBytes != wantPreMigFreed+wantLogFreed ||
		findCleanupItem(t, dryRep, pgPreMigrationCleanerName).FreedBytes != wantPreMigFreed ||
		findCleanupItem(t, dryRep, pgPostgresLogCleanerName).FreedBytes != wantLogFreed {
		t.Fatalf("dry-run mismatch: err=%v rep=%+v", err, dryRep)
	}
	for _, p := range append(snapDirs[:], logPath+".3") {
		assertPathExists(t, p)
	}
	if got, err := os.ReadFile(logPath); err != nil || !bytes.Equal(got, logOrig) {
		t.Fatalf("dry-run mutated postgres.log: err=%v len=%d", err, len(got))
	}

	beforeDisk := sumDirSizes(dataRoot)
	rep, err := runner.Run(context.Background(), DiskCleanupRequest{DataRoot: dataRoot, DryRun: false})
	if err != nil || len(rep.Errors) != 0 || rep.FreedBytes != dryRep.FreedBytes || beforeDisk-sumDirSizes(dataRoot) != rep.FreedBytes {
		t.Fatalf("clean mismatch: err=%v rep=%+v dry=%d actual=%d", err, rep, dryRep.FreedBytes, beforeDisk-sumDirSizes(dataRoot))
	}
	for _, rm := range []string{snapDirs[0], snapDirs[1], logPath + ".3"} {
		assertPathRemoved(t, rm)
	}
	for _, keep := range []string{snapDirs[2], snapDirs[3], snapDirs[4], regularDir, pendingDir, brokenDir} {
		assertPathExists(t, keep)
	}
	if afterLogInfo, err := os.Stat(logPath); err != nil || afterLogInfo.Size() != 0 || !os.SameFile(beforeLogInfo, afterLogInfo) {
		t.Fatalf("expected truncated postgres.log with preserved inode, err=%v st=%+v", err, afterLogInfo)
	}
	if got1, err1 := os.ReadFile(logPath + ".1"); err1 != nil || !bytes.Equal(got1, logTail) {
		t.Fatalf("postgres.log.1 tail mismatch: err=%v len=%d", err1, len(got1))
	}
	if got2, err2 := os.ReadFile(logPath + ".2"); err2 != nil || !bytes.Equal(got2, arch1Orig) {
		t.Fatalf("postgres.log.2 shift mismatch: err=%v len=%d", err2, len(got2))
	}
	if secondRep, err := runner.Run(context.Background(), DiskCleanupRequest{DataRoot: dataRoot}); err != nil || secondRep.FreedBytes != 0 ||
		findCleanupItem(t, secondRep, pgPreMigrationCleanerName).SkipReason != "within_retention" ||
		findCleanupItem(t, secondRep, pgPostgresLogCleanerName).SkipReason != "below_threshold" {
		t.Fatalf("unexpected second run: err=%v rep=%+v", err, secondRep)
	}
}

func TestDiskCleanupPGStorageProtectionDisableAndEnvResolve(t *testing.T) {
	t.Parallel()
	homeDir := t.TempDir()
	dataRoot := filepath.Join(homeDir, ".vernier")
	preMigDir, logPath := pgops.PreMigrationBackupsDir(dataRoot), pgops.PostgresLogPath(dataRoot)
	base := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	oldestSnap, oldestSize := writeValidPGTestBackup(t, preMigDir, "backup-0", base.Add(-time.Hour), 1024)
	protectedSnap, _ := writeValidPGTestBackup(t, preMigDir, "backup-1", base, 1024)
	newestSnap, _ := writeValidPGTestBackup(t, preMigDir, "backup-2", base.Add(time.Hour), 1024)
	writeSizedFile(t, logPath, 8*1024)

	pol := DiskCleanupPolicy{Enabled: true, AutoDetect: false, DisableProviders: []string{"runner-temp"}}
	runner := NewDiskCleanupRunner(DiskCleanupOptions{
		Policy: &pol, HomeDir: homeDir, PGStorage: &PGStorageCleanupOptions{PreMigrationKeep: 1, PostgresLogMaxBytes: 1024},
	})
	rep, err := runner.Run(context.Background(), DiskCleanupRequest{ProtectedPaths: map[string]struct{}{protectedSnap: {}, logPath: {}}})
	if err != nil || rep.FreedBytes != oldestSize || findCleanupItem(t, rep, pgPostgresLogCleanerName).SkipReason != "protected_path" {
		t.Fatalf("expected only unprotected oldest snapshot cleaned: err=%v rep=%+v want=%d", err, rep, oldestSize)
	}
	assertPathRemoved(t, oldestSnap)
	assertPathExists(t, protectedSnap)
	assertPathExists(t, newestSnap)

	offPol := DiskCleanupPolicy{Enabled: true, AutoDetect: false, DisableProviders: []string{"runner-temp", "pgops"}}
	rOff := NewDiskCleanupRunner(DiskCleanupOptions{
		Policy: &offPol, LookupEnv: func(k string) (string, bool) { return dataRoot, k == "VRN_DATA_DIR" },
		PGStorage: &PGStorageCleanupOptions{PreMigrationKeep: 1, PostgresLogMaxBytes: 1024},
	})
	if repOff, err := rOff.Run(context.Background(), DiskCleanupRequest{}); err != nil || len(repOff.Items) != 0 {
		t.Fatalf("expected pgops cleaners disabled, err=%v rep=%+v", err, repOff)
	}
}
