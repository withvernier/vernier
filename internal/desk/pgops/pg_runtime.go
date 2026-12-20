package pgops

import (
	"archive/tar"
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ulikunitz/xz"
)

// ResolveLocal finds an installed server without downloading a managed runtime.
func ResolveLocal(ctx context.Context) (PGResolution, error) {
	return resolvePGBinDir(ctx, pgResolveOptions{Mode: PGModeAuto})
}

func resolvePGBinDir(ctx context.Context, opts pgResolveOptions) (PGResolution, error) {
	opts = normalizePGResolveOptions(opts)
	major, err := localPGClusterMajor(opts.DataDir)
	if err != nil {
		return PGResolution{}, err
	}

	if opts.BinOverride != "" {
		if err := checkPGServer(ctx, opts.BinOverride, major); err != nil {
			return PGResolution{}, fmt.Errorf("VRN_PG_BIN=%q: %w", opts.BinOverride, err)
		}
		return PGResolution{BinDir: opts.BinOverride, Source: "env"}, nil
	}

	if opts.Mode == PGModeAuto && opts.GOOS == "darwin" {
		if bin := bundledPGBinDir(opts.ExecutablePath); bin != "" && checkPGServer(ctx, bin, major) == nil {
			return PGResolution{BinDir: bin, Source: "bundle"}, nil
		}
	}

	if opts.Mode != PGModeManaged {
		for bin := range pgPathCandidates(ctx, opts.PathEnv) {
			if checkPGServer(ctx, bin, major) == nil {
				return PGResolution{BinDir: bin, Source: "path"}, nil
			}
		}
		if opts.Mode == PGModeSystem {
			return PGResolution{}, fmt.Errorf("требуется совместимый PostgreSQL %d в PATH или VRN_PG_BIN при VRN_PG_MODE=system", major)
		}
		localDirs := opts.LocalSearchDirs
		if localDirs == nil {
			localDirs = defaultLocalPGDirs(opts.GOOS, major)
		}
		for _, dir := range localDirs {
			if checkPGServer(ctx, dir, major) == nil {
				return PGResolution{BinDir: dir, Source: "local"}, nil
			}
		}
	}

	if major != defaultPGMajor {
		return PGResolution{}, fmt.Errorf("для существующего кластера требуется PostgreSQL %d; укажите совместимый VRN_PG_BIN (встроенный runtime: PostgreSQL %d)", major, defaultPGMajor)
	}
	artifact, err := selectPGPortableArtifact(opts)
	if err != nil {
		return PGResolution{}, fmt.Errorf("PostgreSQL %d не найден в PATH и локальных каталогах (%w); установите PostgreSQL %d или задайте VRN_PG_BIN", major, err, major)
	}
	cachedBin := managedPGBinDir(opts.CacheDir, artifact)
	if checkPGServer(ctx, cachedBin, major) == nil {
		return PGResolution{BinDir: cachedBin, Source: "cache", Version: artifact.Version}, nil
	}

	if !opts.AllowManagedDownload || pgNoDownloadFromEnv() {
		return PGResolution{}, fmt.Errorf("требуется совместимый PostgreSQL %d; запустите `vrn demo`, задайте VRN_PG_BIN или установите PostgreSQL %d", major, major)
	}

	binDir, err := ensureManagedPGRuntime(ctx, opts, artifact)
	if err != nil {
		return PGResolution{}, err
	}
	return PGResolution{BinDir: binDir, Source: "managed", Version: artifact.Version}, nil
}

func bundledPGBinDir(executable string) string {
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	helpers := filepath.Dir(executable)
	contents := filepath.Dir(helpers)
	if filepath.Base(helpers) != "Helpers" || filepath.Base(contents) != "Contents" || filepath.Ext(filepath.Dir(contents)) != ".app" {
		return ""
	}
	return filepath.Join(helpers, "postgres", "bin")
}

func pgPathCandidates(ctx context.Context, pathEnv string) iter.Seq[string] {
	return func(yield func(string) bool) {
		seen := map[string]bool{}
		for _, dir := range filepath.SplitList(pathEnv) {
			if !filepath.IsAbs(dir) || ctx.Err() != nil {
				continue
			}
			configDir := pgConfigBinDir(ctx, dir, pathEnv)
			for _, bin := range []string{configDir, dir} {
				if !filepath.IsAbs(bin) || seen[bin] {
					continue
				}
				seen[bin] = true
				if !yield(bin) {
					return
				}
			}
		}
	}
}

func pgConfigBinDir(ctx context.Context, dir, pathEnv string) string {
	pgConfig := filepath.Join(dir, "pg_config")
	if !isExecutableFile(pgConfig) {
		return ""
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, pgConfig, "--bindir")
	cmd.Env = []string{"PATH=" + pathEnv, "HOME=" + os.Getenv("HOME"), "LC_ALL=C"}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func isExecutableFile(path string) bool {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return false
	}
	return fi.Mode()&0111 != 0
}

func ensureManagedPGRuntime(ctx context.Context, opts pgResolveOptions, art pgPortableArtifact) (string, error) {
	if err := os.MkdirAll(opts.CacheDir, 0700); err != nil {
		return "", fmt.Errorf("создание кэша PostgreSQL (%s): %w", opts.CacheDir, err)
	}
	lockPath := filepath.Join(opts.CacheDir, fmt.Sprintf("pg-%s-%s.lock", art.Version, art.Platform))
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return "", fmt.Errorf("блокировка кэша PostgreSQL: %w", err)
	}
	defer lockFile.Close()
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX); err != nil {
		return "", fmt.Errorf("flock кэша PostgreSQL: %w", err)
	}
	defer func() { _ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN) }()

	finalRoot := managedPGRootDir(opts.CacheDir, art)
	finalBin := filepath.Join(finalRoot, "bin")
	if checkPGServer(ctx, finalBin, defaultPGMajor) == nil {
		return finalBin, nil
	}

	jarPath, err := downloadVerifiedPGArchive(ctx, opts, art)
	if err != nil {
		return "", err
	}
	defer os.Remove(jarPath)

	tmpDir, err := os.MkdirTemp(opts.CacheDir, ".pg-extract-*")
	if err != nil {
		return "", err
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.RemoveAll(tmpDir)
		}
	}()
	if err := os.Chmod(tmpDir, 0700); err != nil {
		return "", err
	}
	if err := extractPGArchive(jarPath, tmpDir); err != nil {
		return "", err
	}
	if err := checkPGServer(ctx, filepath.Join(tmpDir, "bin"), defaultPGMajor); err != nil {
		return "", fmt.Errorf("несовместимые утилиты распакованного runtime: %w", err)
	}
	_ = os.RemoveAll(finalRoot)
	if err := os.Rename(tmpDir, finalRoot); err != nil {
		return "", fmt.Errorf("публикация кэша PostgreSQL 17: %w", err)
	}
	cleanupTmp = false
	return finalBin, nil
}

func downloadVerifiedPGArchive(ctx context.Context, opts pgResolveOptions, art pgPortableArtifact) (string, error) {
	artifactName := fmt.Sprintf("embedded-postgres-binaries-%s", art.Platform)
	archiveURL := fmt.Sprintf("%s/%s/%s/%s-%s.jar", opts.MirrorBaseURL, artifactName, art.Version, artifactName, art.Version)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, archiveURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := opts.HTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("не удалось загрузить портативный PostgreSQL 17 (%s): %w; установите PostgreSQL 17 или задайте VRN_PG_BIN", archiveURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ошибка загрузки портативного PostgreSQL 17 (%s): HTTP %d", archiveURL, resp.StatusCode)
	}

	tmpFile, err := os.CreateTemp(opts.CacheDir, ".pg-download-*.jar")
	if err != nil {
		return "", err
	}
	tmpPath := tmpFile.Name()
	ok := false
	defer func() {
		_ = tmpFile.Close()
		if !ok {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	limited := io.LimitReader(resp.Body, maxPGArchiveBytes+1)
	written, err := io.Copy(io.MultiWriter(tmpFile, hasher), limited)
	if err != nil {
		return "", fmt.Errorf("чтение архива PostgreSQL 17: %w", err)
	}
	if written > maxPGArchiveBytes {
		return "", errors.New("архив PostgreSQL 17 превышает допустимый размер")
	}
	gotSHA := hex.EncodeToString(hasher.Sum(nil))
	wantSHA := strings.ToLower(strings.TrimSpace(art.SHA256))
	if wantSHA == "" || gotSHA != wantSHA {
		return "", fmt.Errorf("контрольная сумма SHA-256 архива PostgreSQL 17 не совпала (получено %s, ожидалось %s)", gotSHA, wantSHA)
	}
	if err := tmpFile.Close(); err != nil {
		return "", err
	}
	ok = true
	return tmpPath, nil
}

func extractPGArchive(jarPath, destDir string) error {
	zr, err := zip.OpenReader(jarPath)
	if err != nil {
		return fmt.Errorf("открытие JAR архива PostgreSQL 17: %w", err)
	}
	defer zr.Close()

	var txzFile *zip.File
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, ".txz") {
			txzFile = f
			break
		}
	}
	if txzFile == nil {
		return errors.New("в архиве PostgreSQL 17 отсутствует .txz payload")
	}
	rc, err := txzFile.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	xzr, err := xz.NewReader(rc)
	if err != nil {
		return fmt.Errorf("декомпрессия .txz PostgreSQL 17: %w", err)
	}
	return extractSafeTar(tar.NewReader(xzr), destDir)
}

func extractSafeTar(tr *tar.Reader, destDir string) error {
	cleanDest := filepath.Clean(destDir)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("чтение tar PostgreSQL 17: %w", err)
		}
		target, err := safeTarTarget(cleanDest, hdr.Name)
		if err != nil {
			return err
		}
		if target == cleanDest {
			continue
		}
		if err := writeTarEntry(tr, hdr, cleanDest, target); err != nil {
			return err
		}
	}
}

func safeTarTarget(cleanDest, entryName string) (string, error) {
	cleaned := filepath.Clean(strings.TrimPrefix(entryName, "./"))
	if cleaned == "." {
		return cleanDest, nil
	}
	if filepath.IsAbs(cleaned) || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("небезопасный путь в архиве PostgreSQL 17: %q", entryName)
	}
	target := filepath.Join(cleanDest, cleaned)
	if target != cleanDest && !strings.HasPrefix(target, cleanDest+string(os.PathSeparator)) {
		return "", fmt.Errorf("выход за пределы каталога при распаковке: %q", entryName)
	}
	return target, nil
}

func writeTarEntry(tr *tar.Reader, hdr *tar.Header, cleanDest, target string) error {
	switch hdr.Typeflag {
	case tar.TypeDir:
		return os.MkdirAll(target, 0700)
	case tar.TypeReg:
		if hdr.Size < 0 || hdr.Size > maxPGTarEntryBytes {
			return fmt.Errorf("недопустимый размер файла %q в архиве", hdr.Name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		mode := (os.FileMode(hdr.Mode) & 0700) | 0600
		f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(f, io.LimitReader(tr, hdr.Size))
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	case tar.TypeSymlink:
		resolved := hdr.Linkname
		if !filepath.IsAbs(resolved) {
			resolved = filepath.Clean(filepath.Join(filepath.Dir(target), resolved))
		}
		if resolved != cleanDest && !strings.HasPrefix(resolved, cleanDest+string(os.PathSeparator)) {
			return fmt.Errorf("небезопасный symlink %q -> %q в архиве PostgreSQL 17", hdr.Name, hdr.Linkname)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		_ = os.Remove(target)
		return os.Symlink(hdr.Linkname, target)
	case tar.TypeLink:
		linkTarget, err := safeTarTarget(cleanDest, hdr.Linkname)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		_ = os.Remove(target)
		return os.Link(linkTarget, target)
	default:
		return nil
	}
}
