package desk

import (
	"bytes"
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
)

func readLocalSchemaMeta(ctx context.Context, absRoot string) (int, string, error) {
	conn, err := connectLocalPG(ctx, absRoot)
	if err != nil {
		return 0, "", fmt.Errorf("подключение к локальному PostgreSQL: %s", SanitizeDSN(err.Error()))
	}
	defer conn.Close(ctx)
	q := dbgen.New(conn)
	var schemaVersion int
	var project string
	sv, err := q.GetDeskSchemaVersion(ctx)
	if err == nil {
		schemaVersion = int(sv)
		if hasProject, e := q.OpsHasDeskProjectTable(ctx); e == nil && hasProject {
			project, _ = q.GetBoundProjectRepo(ctx)
		}
	}
	if err != nil {
		return 0, "", fmt.Errorf("чтение schema_version: %w", err)
	}
	if schemaVersion != SupportedSchemaVersion {
		return 0, "", fmt.Errorf("неподдерживаемая версия схемы %d (ожидается %d)", schemaVersion, SupportedSchemaVersion)
	}
	return schemaVersion, project, nil
}

func prepareBackupTargetDir(absRoot string, opts BackupCreateOptions, now time.Time) (string, error) {
	targetDir := strings.TrimSpace(opts.BackupDir)
	if targetDir == "" {
		outDir := strings.TrimSpace(opts.OutDir)
		if outDir == "" {
			outDir = filepath.Join(absRoot, "backups")
		}
		if err := os.MkdirAll(outDir, 0700); err != nil {
			return "", err
		}
		targetDir = filepath.Join(outDir, "backup-"+now.Format("20060102T150405.000000000Z"))
	}
	targetDir, err := filepath.Abs(targetDir)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(targetDir, 0700); err != nil {
		return "", err
	}
	return targetDir, nil
}

func resolvePGClientToolBinDir(ctx context.Context, primaryBin, tool string) (string, error) {
	if primaryBin != "" && isExecutableFile(filepath.Join(primaryBin, tool)) {
		return primaryBin, nil
	}
	pathEnv := os.Getenv("PATH")
	if toolPath, ok := lookToolInPath(tool, pathEnv); ok {
		return filepath.Dir(toolPath), nil
	}
	if pgConfig, ok := lookToolInPath("pg_config", pathEnv); ok {
		cmd := exec.CommandContext(ctx, pgConfig, "--bindir")
		cmd.Env = []string{"PATH=" + pathEnv, "HOME=" + os.Getenv("HOME"), "LC_ALL=C"}
		if out, err := cmd.Output(); err == nil {
			bin := strings.TrimSpace(string(out))
			if bin != "" && isExecutableFile(filepath.Join(bin, tool)) {
				return bin, nil
			}
		}
	}
	for _, dir := range defaultLocalPGDirs(runtime.GOOS) {
		if isExecutableFile(filepath.Join(dir, tool)) {
			return dir, nil
		}
	}
	return "", fmt.Errorf(
		"не найден %s в %s, PATH и локальных установках PostgreSQL 17 (VRN_PG_BIN может указывать на portable Zonky PG17 без клиентских утилит; установите клиентские утилиты PostgreSQL 17 или добавьте их в PATH)",
		tool, primaryBin,
	)
}

// BackupCreate dumps the local PostgreSQL 17 ctx_next schema using pg_dump,
// calculates its SHA-256 checksum, and atomically writes manifest.json.
func BackupCreate(ctx context.Context, opts BackupCreateOptions) (BackupCreateResult, error) {
	absRoot, pgData, err := validateLocalPGDataDir(opts.DataDir)
	if err != nil {
		return BackupCreateResult{}, err
	}
	bin, err := pgBinDir(ctx)
	if err != nil {
		return BackupCreateResult{}, err
	}
	pgDumpBin, err := resolvePGClientToolBinDir(ctx, bin, "pg_dump")
	if err != nil {
		return BackupCreateResult{}, err
	}

	stopPG, err := ensureLocalPGRunning(ctx, bin, absRoot, pgData)
	if err != nil {
		return BackupCreateResult{}, err
	}
	defer stopPG()
	return createRunningBackup(ctx, absRoot, pgDumpBin, opts)
}

func createRunningBackup(ctx context.Context, absRoot, pgDumpBin string, opts BackupCreateOptions) (BackupCreateResult, error) {
	schemaVersion, project, err := readLocalSchemaMeta(ctx, absRoot)
	if err != nil {
		return BackupCreateResult{}, err
	}

	now := time.Now().UTC()
	targetDir, err := prepareBackupTargetDir(absRoot, opts, now)
	if err != nil {
		return BackupCreateResult{}, err
	}

	tmpDump := filepath.Join(targetDir, BackupDumpFile+".tmp")
	finalDump := filepath.Join(targetDir, BackupDumpFile)
	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			_ = os.Remove(tmpDump)
		}
	}()

	if _, err := runPGTool(ctx, pgDumpBin, "pg_dump", nil,
		"-h", absRoot,
		"-p", "5432",
		"-U", "ctx_local",
		"-d", "postgres",
		"--schema=ctx_next",
		"--no-owner",
		"--no-privileges",
		"--format=plain",
		"--file", tmpDump,
	); err != nil {
		return BackupCreateResult{}, err
	}
	if err := os.Chmod(tmpDump, 0600); err != nil {
		return BackupCreateResult{}, err
	}
	if err := os.Rename(tmpDump, finalDump); err != nil {
		return BackupCreateResult{}, err
	}

	digest, size, err := hashFileSHA256(finalDump)
	if err != nil {
		return BackupCreateResult{}, err
	}

	rawDSN := strings.TrimSpace(opts.DSN)
	if rawDSN == "" {
		rawDSN = fmt.Sprintf("host=%s port=5432 user=ctx_local dbname=postgres sslmode=disable", absRoot)
	}

	manifest := BackupManifest{
		Version:       BackupManifestVersion,
		CreatedAt:     now.Format(time.RFC3339Nano),
		SchemaVersion: schemaVersion,
		DumpFile:      BackupDumpFile,
		SHA256:        digest,
		SizeBytes:     size,
		SanitizedDSN:  SanitizeDSN(rawDSN),
		Project:       project,
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return BackupCreateResult{}, err
	}
	manifestBytes = append(manifestBytes, '\n')
	if err := writeFileAtomic(filepath.Join(targetDir, BackupManifestFile), manifestBytes, 0600); err != nil {
		return BackupCreateResult{}, err
	}
	cleanupOnErr = false
	return BackupCreateResult{Dir: targetDir, Manifest: manifest}, nil
}

// BackupVerify validates manifest.json, schema_version, DSN sanitization, and SHA-256 of the dump file.
func BackupVerify(ctx context.Context, backupDir string) (BackupManifest, error) {
	if err := ctx.Err(); err != nil {
		return BackupManifest{}, err
	}
	if strings.TrimSpace(backupDir) == "" {
		return BackupManifest{}, errors.New("укажите каталог резервной копии")
	}
	absDir, err := filepath.Abs(backupDir)
	if err != nil {
		return BackupManifest{}, err
	}
	raw, err := os.ReadFile(filepath.Join(absDir, BackupManifestFile))
	if err != nil {
		return BackupManifest{}, fmt.Errorf("чтение %s: %w", BackupManifestFile, err)
	}
	var m BackupManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return BackupManifest{}, fmt.Errorf("разбор %s: %w", BackupManifestFile, err)
	}
	if m.Version != BackupManifestVersion {
		return BackupManifest{}, fmt.Errorf("неподдерживаемая версия манифеста %d (ожидается %d)", m.Version, BackupManifestVersion)
	}
	if m.SchemaVersion != SupportedSchemaVersion {
		return BackupManifest{}, fmt.Errorf("несовместимая schema_version %d (поддерживается %d)", m.SchemaVersion, SupportedSchemaVersion)
	}
	if m.DumpFile == "" || m.DumpFile != filepath.Base(m.DumpFile) || strings.ContainsAny(m.DumpFile, `/\`) || m.DumpFile == "." || m.DumpFile == ".." {
		return BackupManifest{}, fmt.Errorf("некорректное имя файла дампа %q", m.DumpFile)
	}
	if !sha256HexPattern.MatchString(m.SHA256) {
		return BackupManifest{}, errors.New("некорректный формат SHA-256 в манифесте")
	}
	if hasUnsanitizedDSN(m.SanitizedDSN) {
		return BackupManifest{}, errors.New("манифест содержит несанитизированный секрет в DSN")
	}
	dumpPath := filepath.Join(absDir, m.DumpFile)
	actualSHA, actualSize, err := hashFileSHA256(dumpPath)
	if err != nil {
		return BackupManifest{}, fmt.Errorf("проверка файла дампа: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(actualSHA), []byte(m.SHA256)) != 1 {
		return BackupManifest{}, fmt.Errorf("несовпадение SHA-256 дампа: ожидалось %s, получено %s", m.SHA256, actualSHA)
	}
	if m.SizeBytes > 0 && actualSize != m.SizeBytes {
		return BackupManifest{}, fmt.Errorf("несовпадение размера дампа: ожидалось %d, получено %d", m.SizeBytes, actualSize)
	}
	return m, nil
}

// A schema-only selection includes the trigram index but omits its extension.
func writeSchemaDump(script *bytes.Buffer, dump []byte) {
	const schema = "\nCREATE SCHEMA ctx_next;\n"
	const index = "\nCREATE INDEX idx_search_chunks_trgm ON ctx_next.search_chunks USING gin "
	before, after, found := bytes.Cut(dump, []byte(schema))
	if found && bytes.Contains(after, []byte(index)) {
		script.Write(before)
		script.WriteString(schema)
		script.WriteString(createTrgmExtensionSQL + ";\n")
		dump = after
	}
	script.Write(dump)
}

// BackupRestore verifies the backup first and either checks readiness (--dry-run)
// or restores ctx_next inside a single PostgreSQL transaction.
func BackupRestore(ctx context.Context, opts BackupRestoreOptions) (BackupRestoreResult, error) {
	manifest, err := BackupVerify(ctx, opts.BackupDir)
	if err != nil {
		return BackupRestoreResult{}, err
	}
	absBackup, err := filepath.Abs(opts.BackupDir)
	if err != nil {
		return BackupRestoreResult{}, err
	}
	bin, err := pgBinDir(ctx)
	if err != nil {
		return BackupRestoreResult{}, err
	}
	if !isExecutableFile(filepath.Join(bin, "pg_ctl")) {
		return BackupRestoreResult{}, fmt.Errorf("не найден pg_ctl в %s", bin)
	}
	psqlBin, err := resolvePGClientToolBinDir(ctx, bin, "psql")
	if err != nil {
		return BackupRestoreResult{}, err
	}

	var absRoot, pgData string
	if strings.TrimSpace(opts.DataDir) != "" || !opts.DryRun {
		absRoot, pgData, err = validateLocalPGDataDir(opts.DataDir)
		if err != nil {
			return BackupRestoreResult{}, err
		}
	}

	if opts.DryRun {
		return BackupRestoreResult{
			BackupDir:     absBackup,
			DataDir:       absRoot,
			DryRun:        true,
			Verified:      true,
			Restored:      false,
			SchemaVersion: manifest.SchemaVersion,
			Manifest:      manifest,
		}, nil
	}

	stopPG, err := ensureLocalPGRunning(ctx, bin, absRoot, pgData)
	if err != nil {
		return BackupRestoreResult{}, err
	}
	defer stopPG()

	dumpData, err := os.ReadFile(filepath.Join(absBackup, manifest.DumpFile))
	if err != nil {
		return BackupRestoreResult{}, err
	}
	var script bytes.Buffer
	script.WriteString("DROP SCHEMA IF EXISTS ctx_next CASCADE;\n")
	writeSchemaDump(&script, dumpData)

	if _, err := runPGTool(ctx, psqlBin, "psql", &script,
		"-h", absRoot,
		"-p", "5432",
		"-U", "ctx_local",
		"-d", "postgres",
		"--single-transaction",
		"-v", "ON_ERROR_STOP=1",
	); err != nil {
		return BackupRestoreResult{}, err
	}

	conn, err := connectLocalPG(ctx, absRoot)
	if err != nil {
		return BackupRestoreResult{}, fmt.Errorf("проверка после восстановления: %s", SanitizeDSN(err.Error()))
	}
	rv, err := dbgen.New(conn).GetDeskSchemaVersion(ctx)
	restoredVersion := int(rv)
	_ = conn.Close(ctx)
	if err != nil {
		return BackupRestoreResult{}, fmt.Errorf("чтение schema_version после восстановления: %w", err)
	}
	if restoredVersion != manifest.SchemaVersion {
		return BackupRestoreResult{}, fmt.Errorf("версия схемы после восстановления %d != %d", restoredVersion, manifest.SchemaVersion)
	}

	return BackupRestoreResult{
		BackupDir:     absBackup,
		DataDir:       absRoot,
		DryRun:        false,
		Verified:      true,
		Restored:      true,
		SchemaVersion: restoredVersion,
		Manifest:      manifest,
	}, nil
}

// BackupPrune keeps the newest `keep` valid backup directories inside backupsRoot
// and deletes older recognized backup directories without touching unrelated files.
func BackupPrune(ctx context.Context, backupsRoot string, keep int) (BackupPruneResult, error) {
	if err := ctx.Err(); err != nil {
		return BackupPruneResult{}, err
	}
	if keep < 1 {
		return BackupPruneResult{}, errors.New("параметр keep должен быть >= 1")
	}
	if strings.TrimSpace(backupsRoot) == "" {
		return BackupPruneResult{}, errors.New("укажите каталог резервных копий")
	}
	absRoot, err := filepath.Abs(backupsRoot)
	if err != nil {
		return BackupPruneResult{}, err
	}
	entries, err := os.ReadDir(absRoot)
	if err != nil {
		return BackupPruneResult{}, err
	}

	type candidate struct {
		name      string
		fullPath  string
		createdAt time.Time
	}
	var valid []candidate
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		full := filepath.Join(absRoot, entry.Name())
		manifest, err := BackupVerify(ctx, full)
		if err != nil {
			continue
		}
		ts, err := time.Parse(time.RFC3339Nano, manifest.CreatedAt)
		if err != nil {
			ts, err = time.Parse(time.RFC3339, manifest.CreatedAt)
			if err != nil {
				continue
			}
		}
		valid = append(valid, candidate{
			name:      entry.Name(),
			fullPath:  full,
			createdAt: ts,
		})
	}

	// Sort newest first; break ties by name descending.
	slices.SortFunc(valid, func(a, b candidate) int {
		if !a.createdAt.Equal(b.createdAt) {
			if a.createdAt.After(b.createdAt) {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.name, a.name)
	})

	res := BackupPruneResult{
		Root:    absRoot,
		Keep:    keep,
		Kept:    []string{},
		Removed: []string{},
	}
	for i, item := range valid {
		if i < keep {
			res.Kept = append(res.Kept, item.name)
			continue
		}
		if err := os.RemoveAll(item.fullPath); err != nil {
			return res, err
		}
		res.Removed = append(res.Removed, item.name)
	}
	return res, nil
}
