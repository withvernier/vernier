package pgops

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const (
	BackupArchiveExt        = ".vrnbak"
	maxArchiveManifestBytes = 64 << 10
	maxArchiveDumpBytes     = 512 << 20
	dumpHeaderProbeBytes    = 4096
)

func isBackupArchiveFilename(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.HasSuffix(lower, BackupArchiveExt) ||
		strings.HasSuffix(lower, ".tar.gz") ||
		strings.HasSuffix(lower, ".tgz")
}

func isValidArchiveEntryName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, 0) {
		return false
	}
	return path.Clean(name) == name && filepath.Base(name) == name
}

func validateManifestMetadata(m BackupManifest) error {
	if m.Version != BackupManifestVersion {
		return fmt.Errorf("неподдерживаемая версия манифеста %d (ожидается %d)", m.Version, BackupManifestVersion)
	}
	if m.SchemaVersion != SupportedSchemaVersion {
		return fmt.Errorf("несовместимая schema_version %d (поддерживается %d)", m.SchemaVersion, SupportedSchemaVersion)
	}
	if !isValidArchiveEntryName(m.DumpFile) || m.DumpFile == BackupManifestFile {
		return fmt.Errorf("некорректное имя файла дампа %q", m.DumpFile)
	}
	if !sha256HexPattern.MatchString(m.SHA256) {
		return errors.New("некорректный формат SHA-256 в манифесте")
	}
	if hasUnsanitizedDSN(m.SanitizedDSN) {
		return errors.New("манифест содержит несанитизированный секрет в DSN")
	}
	return nil
}

// CreateRunningBackupArchive dumps a running local PostgreSQL server into a
// single gzipped tar archive (.vrnbak) containing manifest.json and dump.sql.
func CreateRunningBackupArchive(ctx context.Context, absRoot, pgDumpBin string, opts BackupCreateOptions) (BackupCreateResult, error) {
	if err := ctx.Err(); err != nil {
		return BackupCreateResult{}, err
	}
	archivePath := strings.TrimSpace(opts.ArchiveFile)
	if archivePath == "" {
		return BackupCreateResult{}, errors.New("укажите путь к файлу архива резервной копии")
	}
	absArchive, err := filepath.Abs(archivePath)
	if err != nil {
		return BackupCreateResult{}, err
	}
	if err := os.MkdirAll(filepath.Dir(absArchive), 0700); err != nil {
		return BackupCreateResult{}, err
	}

	schemaVersion, project, err := readLocalSchemaMeta(ctx, absRoot)
	if err != nil {
		return BackupCreateResult{}, err
	}

	tmpDumpFile, err := os.CreateTemp(filepath.Dir(absArchive), ".vrnbak-dump-*.sql")
	if err != nil {
		return BackupCreateResult{}, err
	}
	tmpDump := tmpDumpFile.Name()
	if err := tmpDumpFile.Close(); err != nil {
		_ = os.Remove(tmpDump)
		return BackupCreateResult{}, err
	}
	defer func() { _ = os.Remove(tmpDump) }()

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

	digest, size, err := hashFileSHA256(tmpDump)
	if err != nil {
		return BackupCreateResult{}, err
	}
	now := time.Now().UTC()
	manifest := buildBackupManifest(absRoot, opts.DSN, schemaVersion, project, digest, size, now)
	manifestBytes, err := marshalBackupManifest(manifest)
	if err != nil {
		return BackupCreateResult{}, err
	}
	if err := writeBackupArchiveAtomic(absArchive, manifestBytes, tmpDump, size, now); err != nil {
		return BackupCreateResult{}, err
	}
	return BackupCreateResult{File: absArchive, Manifest: manifest}, nil
}

func buildBackupManifest(absRoot, rawDSN string, schemaVersion int, project, digest string, size int64, now time.Time) BackupManifest {
	dsn := strings.TrimSpace(rawDSN)
	if dsn == "" {
		dsn = "host=" + absRoot + " " + LocalDSN
	}
	return BackupManifest{
		Version:       BackupManifestVersion,
		CreatedAt:     now.Format(time.RFC3339Nano),
		SchemaVersion: schemaVersion,
		DumpFile:      BackupDumpFile,
		SHA256:        digest,
		SizeBytes:     size,
		SanitizedDSN:  SanitizeDSN(dsn),
		Project:       project,
	}
}

func marshalBackupManifest(m BackupManifest) ([]byte, error) {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func writeBackupArchiveAtomic(archivePath string, manifestBytes []byte, dumpPath string, dumpSize int64, now time.Time) error {
	tmpArchive := archivePath + ".tmp"
	outFile, err := os.OpenFile(tmpArchive, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpArchive)
		}
	}()

	writeErr := writeArchiveEntries(outFile, manifestBytes, dumpPath, dumpSize, now)
	syncErr := outFile.Sync()
	closeErr := outFile.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	if err := os.Rename(tmpArchive, archivePath); err != nil {
		return err
	}
	cleanupTmp = false
	return nil
}

func writeArchiveEntries(dst io.Writer, manifestBytes []byte, dumpPath string, dumpSize int64, now time.Time) error {
	gz := gzip.NewWriter(dst)
	tw := tar.NewWriter(gz)

	if err := tw.WriteHeader(&tar.Header{
		Name:     BackupManifestFile,
		Mode:     0600,
		Size:     int64(len(manifestBytes)),
		ModTime:  now,
		Typeflag: tar.TypeReg,
	}); err != nil {
		_ = tw.Close()
		_ = gz.Close()
		return err
	}
	if _, err := tw.Write(manifestBytes); err != nil {
		_ = tw.Close()
		_ = gz.Close()
		return err
	}

	dumpFile, err := os.Open(dumpPath)
	if err != nil {
		_ = tw.Close()
		_ = gz.Close()
		return err
	}
	defer func() { _ = dumpFile.Close() }()

	if err := tw.WriteHeader(&tar.Header{
		Name:     BackupDumpFile,
		Mode:     0600,
		Size:     dumpSize,
		ModTime:  now,
		Typeflag: tar.TypeReg,
	}); err != nil {
		_ = tw.Close()
		_ = gz.Close()
		return err
	}
	if _, err := io.CopyN(tw, dumpFile, dumpSize); err != nil {
		_ = tw.Close()
		_ = gz.Close()
		return err
	}
	if err := tw.Close(); err != nil {
		_ = gz.Close()
		return err
	}
	return gz.Close()
}

// BackupVerifyArchive validates a single-file gzipped tar backup archive (.vrnbak)
// without writing anything to disk.
func BackupVerifyArchive(ctx context.Context, archivePath string) (BackupManifest, error) {
	manifest, _, err := inspectBackupArchive(ctx, archivePath, nil)
	return manifest, err
}

// ExtractVerifiedArchiveDump validates a single-file backup archive and returns
// its verified manifest together with the extracted SQL dump payload.
func ExtractVerifiedArchiveDump(ctx context.Context, archivePath string) (BackupManifest, []byte, error) {
	var dumpBuf bytes.Buffer
	manifest, _, err := inspectBackupArchive(ctx, archivePath, &dumpBuf)
	if err != nil {
		return BackupManifest{}, nil, err
	}
	return manifest, dumpBuf.Bytes(), nil
}

// VerifyArchiveForRestore validates a single-file backup archive, verifies its SQL dump
// contains no unsafe psql meta-commands, and checks that a compatible psql client with \restrict is available.
func VerifyArchiveForRestore(ctx context.Context, primaryBin, archivePath string) (BackupManifest, error) {
	manifest, _, err := inspectBackupArchive(ctx, archivePath, nil)
	if err != nil {
		return BackupManifest{}, err
	}
	if _, err := resolveRestrictedPGRestoreClient(ctx, primaryBin); err != nil {
		return BackupManifest{}, err
	}
	return manifest, nil
}

type archiveScanState struct {
	hasManifest   bool
	manifestRaw   []byte
	hasDump       bool
	dumpEntryName string
	dumpSHA       string
	dumpSize      int64
	dumpHeader    []byte
	dumpScanErr   error
	seen          map[string]struct{}
}

func inspectBackupArchive(ctx context.Context, archivePath string, dumpSink io.Writer) (BackupManifest, []byte, error) {
	if err := ctx.Err(); err != nil {
		return BackupManifest{}, nil, err
	}
	trimmed := strings.TrimSpace(archivePath)
	if trimmed == "" {
		return BackupManifest{}, nil, errors.New("укажите путь к файлу резервной копии")
	}
	absPath, err := filepath.Abs(trimmed)
	if err != nil {
		return BackupManifest{}, nil, err
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return BackupManifest{}, nil, err
	}
	if !info.Mode().IsRegular() {
		return BackupManifest{}, nil, fmt.Errorf("архив %q должен быть обычным файлом", filepath.Base(absPath))
	}

	file, err := os.Open(absPath)
	if err != nil {
		return BackupManifest{}, nil, err
	}
	defer func() { _ = file.Close() }()

	gz, err := gzip.NewReader(file)
	if err != nil {
		return BackupManifest{}, nil, fmt.Errorf("чтение gzip-архива: %w", err)
	}
	state, scanErr := scanBackupTarEntries(ctx, tar.NewReader(gz), dumpSink)
	if scanErr != nil {
		_ = gz.Close()
		return BackupManifest{}, nil, scanErr
	}
	if err := drainAndCloseGzip(gz); err != nil {
		return BackupManifest{}, nil, err
	}
	manifest, err := verifyScannedArchive(state)
	if err != nil {
		return BackupManifest{}, nil, err
	}
	return manifest, state.dumpHeader, nil
}

func drainAndCloseGzip(gz *gzip.Reader) error {
	// Drain trailing tar zero blocks so gzip verifies its CRC32 and ISIZE trailer.
	if _, err := io.Copy(io.Discard, io.LimitReader(gz, 1<<20)); err != nil {
		_ = gz.Close()
		return fmt.Errorf("проверка целостности gzip-архива: %w", err)
	}
	var extra [1]byte
	if n, err := gz.Read(extra[:]); n > 0 || (err != nil && !errors.Is(err, io.EOF)) {
		_ = gz.Close()
		return errors.New("обнаружены повреждённые или посторонние данные в конце gzip-архива")
	}
	if err := gz.Close(); err != nil {
		return fmt.Errorf("проверка целостности gzip-архива: %w", err)
	}
	return nil
}

func scanBackupTarEntries(ctx context.Context, tr *tar.Reader, dumpSink io.Writer) (archiveScanState, error) {
	state := archiveScanState{seen: make(map[string]struct{}, 2)}
	for {
		if err := ctx.Err(); err != nil {
			return state, err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return state, nil
		}
		if err != nil {
			return state, fmt.Errorf("чтение tar-архива: %w", err)
		}
		if err := validateTarHeader(hdr, state.seen); err != nil {
			return state, err
		}
		state.seen[hdr.Name] = struct{}{}
		if err := readTarEntry(tr, hdr, &state, dumpSink); err != nil {
			return state, err
		}
	}
}

func validateTarHeader(hdr *tar.Header, seen map[string]struct{}) error {
	if hdr.Typeflag != tar.TypeReg {
		return fmt.Errorf("недопустимый тип записи %q в архиве: допускаются только обычные файлы", hdr.Name)
	}
	if !isValidArchiveEntryName(hdr.Name) {
		return fmt.Errorf("недопустимое имя записи %q в архиве", hdr.Name)
	}
	if _, dup := seen[hdr.Name]; dup {
		return fmt.Errorf("дубликат записи %q в архиве", hdr.Name)
	}
	if len(seen) >= 2 {
		return fmt.Errorf("посторонний файл %q в архиве резервной копии", hdr.Name)
	}
	if hdr.Size < 0 {
		return fmt.Errorf("некорректный размер записи %q в архиве", hdr.Name)
	}
	return nil
}

func readTarEntry(tr *tar.Reader, hdr *tar.Header, state *archiveScanState, dumpSink io.Writer) error {
	if hdr.Name == BackupManifestFile {
		if hdr.Size > maxArchiveManifestBytes {
			return fmt.Errorf("%s превышает допустимый лимит %d байт", BackupManifestFile, maxArchiveManifestBytes)
		}
		raw, err := io.ReadAll(io.LimitReader(tr, maxArchiveManifestBytes+1))
		if err != nil {
			return fmt.Errorf("чтение %s из архива: %w", BackupManifestFile, err)
		}
		if len(raw) > maxArchiveManifestBytes {
			return fmt.Errorf("%s превышает допустимый лимит %d байт", BackupManifestFile, maxArchiveManifestBytes)
		}
		state.hasManifest = true
		state.manifestRaw = raw
		return nil
	}
	if state.hasDump {
		return fmt.Errorf("посторонний файл %q в архиве резервной копии", hdr.Name)
	}
	if hdr.Size > maxArchiveDumpBytes {
		return fmt.Errorf("файл дампа %q превышает допустимый лимит %d байт", hdr.Name, maxArchiveDumpBytes)
	}
	digest, size, header, scanErr, err := streamArchiveDump(tr, dumpSink)
	if err != nil {
		return err
	}
	state.hasDump = true
	state.dumpEntryName = hdr.Name
	state.dumpSHA = digest
	state.dumpSize = size
	state.dumpHeader = header
	state.dumpScanErr = scanErr
	return nil
}

func streamArchiveDump(r io.Reader, dumpSink io.Writer) (string, int64, []byte, error, error) {
	hasher := sha256.New()
	headerCap := &cappedBuffer{limit: dumpHeaderProbeBytes}
	scanner := newDumpSafetyScanner(nil)
	writers := []io.Writer{hasher, headerCap, scanner}
	if dumpSink != nil {
		writers = append(writers, dumpSink)
	}
	n, err := io.Copy(io.MultiWriter(writers...), io.LimitReader(r, maxArchiveDumpBytes+1))
	if err != nil {
		return "", 0, nil, nil, fmt.Errorf("чтение дампа из архива: %w", err)
	}
	if n > maxArchiveDumpBytes {
		return "", 0, nil, nil, fmt.Errorf("распакованный дамп превышает допустимый лимит %d байт", maxArchiveDumpBytes)
	}
	return hex.EncodeToString(hasher.Sum(nil)), n, headerCap.buf.Bytes(), scanner.Finish(), nil
}

type cappedBuffer struct {
	limit int
	buf   bytes.Buffer
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	rem := c.limit - c.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			_, _ = c.buf.Write(p)
		} else {
			_, _ = c.buf.Write(p[:rem])
		}
	}
	return len(p), nil
}

func verifyScannedArchive(state archiveScanState) (BackupManifest, error) {
	if !state.hasManifest {
		return BackupManifest{}, fmt.Errorf("в архиве отсутствует %s", BackupManifestFile)
	}
	if !state.hasDump {
		return BackupManifest{}, errors.New("в архиве отсутствует файл дампа")
	}
	var m BackupManifest
	if err := json.Unmarshal(state.manifestRaw, &m); err != nil {
		return BackupManifest{}, fmt.Errorf("разбор %s: %w", BackupManifestFile, err)
	}
	if err := validateManifestMetadata(m); err != nil {
		return BackupManifest{}, err
	}
	if state.dumpEntryName != m.DumpFile {
		return BackupManifest{}, fmt.Errorf("посторонний файл %q в архиве (ожидается %q)", state.dumpEntryName, m.DumpFile)
	}
	if subtle.ConstantTimeCompare([]byte(state.dumpSHA), []byte(m.SHA256)) != 1 {
		return BackupManifest{}, fmt.Errorf("несовпадение SHA-256 дампа: ожидалось %s, получено %s", m.SHA256, state.dumpSHA)
	}
	if state.dumpSize != m.SizeBytes {
		return BackupManifest{}, fmt.Errorf("несовпадение размера дампа: ожидалось %d, получено %d", m.SizeBytes, state.dumpSize)
	}
	if state.dumpScanErr != nil {
		return BackupManifest{}, state.dumpScanErr
	}
	return m, nil
}
