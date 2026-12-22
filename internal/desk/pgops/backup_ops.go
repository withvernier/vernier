package pgops

import (
	"bytes"
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
)

func readLocalSchemaMeta(ctx context.Context, absRoot string) (int, string, error) {
	conn, err := ConnectLocal(ctx, absRoot)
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

// DumpClient finds a pg_dump compatible with this server before a migration.
func (s Server) DumpClient(ctx context.Context) (string, error) {
	return resolvePGClientToolBinDir(ctx, s.BinDir, "pg_dump")
}

func resolvePGClientToolBinDir(ctx context.Context, primaryBin, tool string) (string, error) {
	server, err := probePGVersion(ctx, primaryBin, "postgres")
	if err != nil {
		return "", err
	}
	// A newer pg_dump can read the server but may produce SQL incompatible
	// with that server when Vernier restores its plain-text backup.
	return findPGClient(ctx, primaryBin, tool, server.major, fmt.Sprintf("PostgreSQL %d", server.major), func(version pgVersion) bool {
		return version.major == server.major
	})
}

func findPGClient(ctx context.Context, primaryBin, tool string, major int, requirement string, accepts func(pgVersion) bool) (string, error) {
	compatible := func(bin string) bool {
		version, err := probePGVersion(ctx, bin, tool)
		return err == nil && accepts(version)
	}
	if compatible(primaryBin) {
		return primaryBin, nil
	}
	for bin := range pgPathCandidates(ctx, os.Getenv("PATH")) {
		if bin != primaryBin && compatible(bin) {
			return bin, nil
		}
	}
	for _, bin := range defaultLocalPGDirs(runtime.GOOS, major) {
		if bin != primaryBin && compatible(bin) {
			return bin, nil
		}
	}
	return "", fmt.Errorf("не найден совместимый %s (%s) в %s, PATH и локальных установках; установите подходящие клиентские утилиты PostgreSQL", tool, requirement, primaryBin)
}

func resolvePGRestoreClient(ctx context.Context, primaryBin string, dump []byte) (string, error) {
	server, err := probePGVersion(ctx, primaryBin, "postgres")
	if err != nil {
		return "", err
	}
	restricted := bytes.Contains(dump, []byte("\n\\restrict "))
	requirement := fmt.Sprintf("PostgreSQL %d или новее", server.major)
	if restricted {
		requirement += " с поддержкой \\restrict"
	}
	return findPGClient(ctx, primaryBin, "psql", server.major, requirement, func(version pgVersion) bool {
		return version.major >= server.major && (!restricted || version.supportsRestrict())
	})
}

// BackupCreate dumps the local PostgreSQL 17 ctx_next schema using pg_dump,
// calculates its SHA-256 checksum, and atomically writes manifest.json.
func BackupCreate(ctx context.Context, opts BackupCreateOptions) (BackupCreateResult, error) {
	absRoot, pgData, err := validateLocalPGDataDir(opts.DataDir)
	if err != nil {
		return BackupCreateResult{}, err
	}
	bin, err := BinDir(ctx, pgData)
	if err != nil {
		return BackupCreateResult{}, err
	}
	pgDumpBin, err := resolvePGClientToolBinDir(ctx, bin, "pg_dump")
	if err != nil {
		return BackupCreateResult{}, err
	}

	stopPG, err := EnsureLocalRunning(ctx, bin, absRoot, pgData)
	if err != nil {
		return BackupCreateResult{}, err
	}
	defer stopPG()
	return CreateRunningBackup(ctx, absRoot, pgDumpBin, opts)
}

// CreateRunningBackup dumps a server already held open by the caller.
func CreateRunningBackup(ctx context.Context, absRoot, pgDumpBin string, opts BackupCreateOptions) (BackupCreateResult, error) {
	if strings.TrimSpace(opts.ArchiveFile) != "" {
		return CreateRunningBackupArchive(ctx, absRoot, pgDumpBin, opts)
	}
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
		"-p", localPGPort,
		"-U", localPGUser,
		"-d", localPGDB,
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
		rawDSN = "host=" + absRoot + " " + LocalDSN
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

// BackupVerify validates manifest.json, schema_version, DSN sanitization, and SHA-256
// for either a backup directory or a single-file backup archive (.vrnbak).
func BackupVerify(ctx context.Context, backupPath string) (BackupManifest, error) {
	if err := ctx.Err(); err != nil {
		return BackupManifest{}, err
	}
	if strings.TrimSpace(backupPath) == "" {
		return BackupManifest{}, errors.New("укажите каталог или файл резервной копии")
	}
	absTarget, err := filepath.Abs(backupPath)
	if err != nil {
		return BackupManifest{}, err
	}
	info, err := os.Stat(absTarget)
	if err != nil {
		return BackupManifest{}, err
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return BackupManifest{}, fmt.Errorf("резервная копия %q должна быть каталогом или обычным файлом", filepath.Base(absTarget))
		}
		return BackupVerifyArchive(ctx, absTarget)
	}
	return verifyBackupDir(absTarget)
}

func verifyBackupDir(absDir string) (BackupManifest, error) {
	raw, err := os.ReadFile(filepath.Join(absDir, BackupManifestFile))
	if err != nil {
		return BackupManifest{}, fmt.Errorf("чтение %s: %w", BackupManifestFile, err)
	}
	var m BackupManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return BackupManifest{}, fmt.Errorf("разбор %s: %w", BackupManifestFile, err)
	}
	if err := validateManifestMetadata(m); err != nil {
		return BackupManifest{}, err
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

func readPGDumpHeader(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	// pg_dump emits the optional \restrict command at the start of the header.
	return io.ReadAll(io.LimitReader(file, dumpHeaderProbeBytes))
}

func verifyBackupSourceHeader(ctx context.Context, absSource string) (BackupManifest, []byte, error) {
	info, err := os.Stat(absSource)
	if err != nil {
		return BackupManifest{}, nil, err
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return BackupManifest{}, nil, fmt.Errorf("резервная копия %q должна быть каталогом или обычным файлом", filepath.Base(absSource))
		}
		return inspectBackupArchive(ctx, absSource, nil)
	}
	manifest, err := verifyBackupDir(absSource)
	if err != nil {
		return BackupManifest{}, nil, err
	}
	header, err := readPGDumpHeader(filepath.Join(absSource, manifest.DumpFile))
	if err != nil {
		return BackupManifest{}, nil, err
	}
	return manifest, header, nil
}

func loadVerifiedBackupDump(ctx context.Context, absSource string) (BackupManifest, []byte, error) {
	info, err := os.Stat(absSource)
	if err != nil {
		return BackupManifest{}, nil, err
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return BackupManifest{}, nil, fmt.Errorf("резервная копия %q должна быть каталогом или обычным файлом", filepath.Base(absSource))
		}
		return ExtractVerifiedArchiveDump(ctx, absSource)
	}
	manifest, err := verifyBackupDir(absSource)
	if err != nil {
		return BackupManifest{}, nil, err
	}
	dumpData, err := os.ReadFile(filepath.Join(absSource, manifest.DumpFile))
	if err != nil {
		return BackupManifest{}, nil, err
	}
	return manifest, dumpData, nil
}

// RestoreRunningBackup verifies sourcePath (archive file or directory) and restores
// ctx_next into an already running local PostgreSQL server without stopping it.
func RestoreRunningBackup(ctx context.Context, absRoot, pgData, pgBin, sourcePath, extensionSQL string) (BackupRestoreResult, error) {
	if err := ctx.Err(); err != nil {
		return BackupRestoreResult{}, err
	}
	if strings.TrimSpace(sourcePath) == "" {
		return BackupRestoreResult{}, errors.New("укажите каталог или файл резервной копии")
	}
	absSource, err := filepath.Abs(sourcePath)
	if err != nil {
		return BackupRestoreResult{}, err
	}
	manifest, dumpData, err := loadVerifiedBackupDump(ctx, absSource)
	if err != nil {
		return BackupRestoreResult{}, err
	}
	bin := strings.TrimSpace(pgBin)
	if bin == "" {
		bin, err = BinDir(ctx, pgData)
		if err != nil {
			return BackupRestoreResult{}, err
		}
	}
	header := dumpData
	if len(header) > dumpHeaderProbeBytes {
		header = header[:dumpHeaderProbeBytes]
	}
	psqlBin, err := resolvePGRestoreClient(ctx, bin, header)
	if err != nil {
		return BackupRestoreResult{}, err
	}

	var script bytes.Buffer
	script.WriteString("DROP SCHEMA IF EXISTS ctx_next CASCADE;\n")
	WriteSchemaDump(&script, dumpData, extensionSQL)

	if _, err := runPGTool(ctx, psqlBin, "psql", &script,
		"-h", absRoot,
		"-p", localPGPort,
		"-U", localPGUser,
		"-d", localPGDB,
		"-X", "--single-transaction",
		"-v", "ON_ERROR_STOP=1", "-f", "-",
	); err != nil {
		return BackupRestoreResult{}, err
	}

	conn, err := ConnectLocal(ctx, absRoot)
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
		BackupDir:     absSource,
		DataDir:       absRoot,
		DryRun:        false,
		Verified:      true,
		Restored:      true,
		SchemaVersion: restoredVersion,
		Manifest:      manifest,
	}, nil
}

// BackupRestore verifies the backup first (directory or archive file) and either
// checks readiness (--dry-run) or restores ctx_next inside a single PostgreSQL transaction.
func BackupRestore(ctx context.Context, opts BackupRestoreOptions, extensionSQL string) (BackupRestoreResult, error) {
	if err := ctx.Err(); err != nil {
		return BackupRestoreResult{}, err
	}
	if strings.TrimSpace(opts.BackupDir) == "" {
		return BackupRestoreResult{}, errors.New("укажите каталог или файл резервной копии")
	}
	absBackup, err := filepath.Abs(opts.BackupDir)
	if err != nil {
		return BackupRestoreResult{}, err
	}
	manifest, header, err := verifyBackupSourceHeader(ctx, absBackup)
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
	bin, err := BinDir(ctx, pgData)
	if err != nil {
		return BackupRestoreResult{}, err
	}
	if _, err := resolvePGRestoreClient(ctx, bin, header); err != nil {
		return BackupRestoreResult{}, err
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

	stopPG, err := EnsureLocalRunning(ctx, bin, absRoot, pgData)
	if err != nil {
		return BackupRestoreResult{}, err
	}
	defer stopPG()

	return RestoreRunningBackup(ctx, absRoot, pgData, bin, absBackup, extensionSQL)
}

// BackupPrune keeps the newest `keep` valid backup directories and archive files inside backupsRoot
// and deletes older recognized backups without touching unrelated files.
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
		isCandidate := entry.IsDir() || (entry.Type().IsRegular() && isBackupArchiveFilename(entry.Name()))
		if !isCandidate {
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

// A schema-only selection includes the trigram index but omits its extension.
func WriteSchemaDump(script *bytes.Buffer, dump []byte, extensionSQL string) {
	const schema = "\nCREATE SCHEMA ctx_next;\n"
	const index = "\nCREATE INDEX idx_search_chunks_trgm ON ctx_next.search_chunks USING gin "
	before, after, found := bytes.Cut(dump, []byte(schema))
	if found && bytes.Contains(after, []byte(index)) {
		script.Write(before)
		script.WriteString(schema)
		script.WriteString(extensionSQL + ";\n")
		dump = after
	}
	script.Write(dump)
}
