package rag

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"
)

const (
	// DefaultMaxFileSize is the default upper bound for scanned files (10 MiB).
	DefaultMaxFileSize int64 = 10 * 1024 * 1024
)

var (
	// ErrInvalidRoot indicates the scan root path is invalid or inaccessible.
	ErrInvalidRoot = errors.New("rag: invalid root path")
	// ErrUnsafePath indicates a path violates root confinement, symlink, or secret rules.
	ErrUnsafePath = errors.New("rag: unsafe or excluded path")
	// ErrFileTooLarge indicates a file exceeds the configured byte limit.
	ErrFileTooLarge = errors.New("rag: file exceeds max size")
)

var excludedDirNames = map[string]struct{}{
	".git":         {},
	".worktrees":   {},
	"node_modules": {},
	"build":        {},
	"target":       {},
}

var defaultSupportedExts = map[string]struct{}{
	".md":   {},
	".yaml": {},
	".yml":  {},
	".json": {},
	".sql":  {},
	".puml": {},
	".xsd":  {},
	".xml":  {},
	".txt":  {},
	".csv":  {},
	".html": {},
	".htm":  {},
	".xlsx": {},
	".docx": {},
	".pdf":  {},
}

// ScanOptions configures safe directory scanning.
type ScanOptions struct {
	IncludeGlobs []string
	ExcludeGlobs []string
	MaxFileSize  int64
}

// ScannedFile holds deterministic metadata for one discovered document.
type ScannedFile struct {
	RelPath       string    `json:"rel_path"`
	Ext           string    `json:"ext"`
	SizeBytes     int64     `json:"size_bytes"`
	ModTime       time.Time `json:"mod_time"`
	ContentSHA256 string    `json:"content_sha256"`
}

// ScanResult contains all accepted files in deterministic RelPath order.
type ScanResult struct {
	RootPath        string        `json:"root_path"`
	Files           []ScannedFile `json:"files"`
	Skipped         int           `json:"skipped"`
	SkippedTooLarge int           `json:"skipped_too_large"`
}

// IsSupportedExt reports whether ext (with leading dot) is in the default allowlist.
func IsSupportedExt(ext string) bool {
	_, ok := defaultSupportedExts[strings.ToLower(ext)]
	return ok
}

// IsExcludedDirName reports whether a directory name is hardcoded-excluded.
func IsExcludedDirName(name string) bool {
	_, ok := excludedDirNames[name]
	return ok
}

// IsExcludedFileName reports whether a file base name matches secret or junk rules.
func IsExcludedFileName(name string) bool {
	if name == ".DS_Store" {
		return true
	}
	lower := strings.ToLower(name)
	if lower == ".env" || strings.HasPrefix(lower, ".env.") {
		return true
	}
	if strings.Contains(lower, "token") {
		return true
	}
	for _, suffix := range []string{".key", ".pem", ".p12", ".jks"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

// ScanDir walks rootPath strictly inside an os.OpenRoot sandbox, rejecting symlinks,
// secret/junk files, oversized files, and paths outside IncludeGlobs.
func ScanDir(ctx context.Context, rootPath string, opts ScanOptions) (*ScanResult, error) {
	if strings.TrimSpace(rootPath) == "" {
		return nil, ErrInvalidRoot
	}
	absRoot, err := filepath.Abs(rootPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRoot, err)
	}
	root, err := os.OpenRoot(absRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRoot, err)
	}
	defer root.Close()

	maxSize := opts.MaxFileSize
	if maxSize <= 0 {
		maxSize = DefaultMaxFileSize
	}

	res := &ScanResult{RootPath: absRoot}
	walker := &rootWalker{
		root:    root,
		opts:    opts,
		maxSize: maxSize,
		res:     res,
	}
	if err := walker.walkDir(ctx, "."); err != nil {
		return nil, err
	}

	sort.Slice(res.Files, func(i, j int) bool {
		return res.Files[i].RelPath < res.Files[j].RelPath
	})
	return res, nil
}

type rootWalker struct {
	root    *os.Root
	opts    ScanOptions
	maxSize int64
	res     *ScanResult
}

func (w *rootWalker) walkDir(ctx context.Context, relDir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dirFile, err := w.root.Open(relDir)
	if err != nil {
		return err
	}
	entries, readErr := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if readErr != nil {
		return readErr
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		relPath := name
		if relDir != "." {
			relPath = relDir + "/" + name
		}

		if entry.Type()&os.ModeSymlink != 0 {
			w.res.Skipped++
			continue
		}

		info, err := w.root.Lstat(relPath)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			w.res.Skipped++
			continue
		}

		if info.IsDir() {
			if IsExcludedDirName(name) || matchesAnyGlob(w.opts.ExcludeGlobs, relPath) {
				w.res.Skipped++
				continue
			}
			if err := w.walkDir(ctx, relPath); err != nil {
				return err
			}
			continue
		}

		if !info.Mode().IsRegular() {
			w.res.Skipped++
			continue
		}

		if err := w.processFile(relPath, name, info); err != nil {
			return err
		}
	}
	return nil
}

func (w *rootWalker) processFile(relPath, name string, info os.FileInfo) error {
	if IsExcludedFileName(name) {
		w.res.Skipped++
		return nil
	}
	if matchesAnyGlob(w.opts.ExcludeGlobs, relPath) {
		w.res.Skipped++
		return nil
	}

	ext := strings.ToLower(path.Ext(name))
	if len(w.opts.IncludeGlobs) > 0 {
		if !matchesAnyGlob(w.opts.IncludeGlobs, relPath) {
			w.res.Skipped++
			return nil
		}
	} else if !IsSupportedExt(ext) {
		w.res.Skipped++
		return nil
	}

	if info.Size() > w.maxSize {
		w.res.Skipped++
		w.res.SkippedTooLarge++
		return nil
	}
	hashHex, size, err := hashRootFile(w.root, relPath, w.maxSize)
	if err != nil {
		if errors.Is(err, ErrFileTooLarge) || errors.Is(err, ErrUnsafePath) {
			w.res.Skipped++
			if errors.Is(err, ErrFileTooLarge) {
				w.res.SkippedTooLarge++
			}
			return nil
		}
		return err
	}

	w.res.Files = append(w.res.Files, ScannedFile{
		RelPath:       relPath,
		Ext:           ext,
		SizeBytes:     size,
		ModTime:       info.ModTime().UTC(),
		ContentSHA256: hashHex,
	})
	return nil
}

func hashRootFile(root *os.Root, relPath string, maxSize int64) (string, int64, error) {
	f, err := root.Open(relPath)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	if !st.Mode().IsRegular() {
		return "", 0, ErrUnsafePath
	}
	if st.Size() > maxSize {
		return "", 0, ErrFileTooLarge
	}

	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxSize+1))
	if err != nil {
		return "", 0, err
	}
	if n > maxSize {
		return "", 0, ErrFileTooLarge
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// ReadFileSafe reads a single file inside rootPath using os.OpenRoot, rejecting symlinks,
// path traversal, secret/junk names, and oversized payloads.
func ReadFileSafe(rootPath, relPath string, maxBytes int64) ([]byte, error) {
	cleanRel, err := sanitizeRelPath(relPath)
	if err != nil {
		return nil, err
	}
	if hasExcludedSegment(cleanRel) {
		return nil, ErrUnsafePath
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFileSize
	}

	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRoot, err)
	}
	defer root.Close()

	if err := rejectSymlinkChain(root, cleanRel); err != nil {
		return nil, err
	}

	info, err := root.Lstat(cleanRel)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrUnsafePath
	}
	if info.Size() > maxBytes {
		return nil, ErrFileTooLarge
	}

	f, err := root.Open(cleanRel)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrFileTooLarge
	}
	return data, nil
}

func sanitizeRelPath(relPath string) (string, error) {
	if strings.TrimSpace(relPath) == "" {
		return "", ErrUnsafePath
	}
	slashed := filepath.ToSlash(relPath)
	if strings.HasPrefix(slashed, "/") || strings.Contains(slashed, "\x00") {
		return "", ErrUnsafePath
	}
	cleaned := path.Clean(slashed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", ErrUnsafePath
	}
	return cleaned, nil
}

func hasExcludedSegment(cleanRel string) bool {
	parts := strings.Split(cleanRel, "/")
	for i, part := range parts {
		if i < len(parts)-1 && IsExcludedDirName(part) {
			return true
		}
		if i == len(parts)-1 && IsExcludedFileName(part) {
			return true
		}
	}
	return false
}

func rejectSymlinkChain(root *os.Root, cleanRel string) error {
	parts := strings.Split(cleanRel, "/")
	cur := ""
	for _, part := range parts {
		if cur == "" {
			cur = part
		} else {
			cur += "/" + part
		}
		info, err := root.Lstat(cur)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return ErrUnsafePath
		}
	}
	return nil
}

func matchesAnyGlob(globs []string, relPath string) bool {
	for _, pattern := range globs {
		p := strings.TrimSpace(pattern)
		if p == "" {
			continue
		}
		ok, err := doublestar.Match(p, relPath)
		if err == nil && ok {
			return true
		}
	}
	return false
}
