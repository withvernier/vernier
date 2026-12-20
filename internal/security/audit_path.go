package security

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

var auditSkippedDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	".worktrees":   true,
}

type pathAuditor struct {
	ctx     context.Context
	absRoot string
	root    *os.Root
	report  AuditReport
	scanned map[string]bool
}

// AuditPath scans explicit targets or default repository locations (openspec, docs, README.md,
// *SKILL.md, *.eml) under rootDir, skipping .git, node_modules, .worktrees, symlinks,
// oversized (>2MiB), and binary files.
func AuditPath(ctx context.Context, rootDir string, targets ...string) (AuditReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return AuditReport{}, err
	}
	if strings.TrimSpace(rootDir) == "" {
		rootDir = "."
	}
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return AuditReport{}, fmt.Errorf("resolve audit root: %w", err)
	}
	rootInfo, err := os.Stat(absRoot)
	if err != nil {
		return AuditReport{}, fmt.Errorf("audit root %q: %w", rootDir, err)
	}
	if !rootInfo.IsDir() {
		return AuditReport{}, fmt.Errorf("audit root %q is not a directory", rootDir)
	}
	root, err := os.OpenRoot(absRoot)
	if err != nil {
		return AuditReport{}, fmt.Errorf("open audit root %q: %w", rootDir, err)
	}
	defer root.Close()

	auditor := &pathAuditor{
		ctx:     ctx,
		absRoot: absRoot,
		root:    root,
		report: AuditReport{
			OK:       true,
			Findings: []AuditFinding{},
			Issues:   []AuditIssue{},
		},
		scanned: map[string]bool{},
	}

	if len(targets) == 0 {
		if err := auditor.walkDefaults(); err != nil {
			return AuditReport{}, err
		}
		finalizeAuditReport(&auditor.report)
		return auditor.report, nil
	}

	for _, rawTarget := range targets {
		if err := auditor.auditTarget(rawTarget); err != nil {
			return AuditReport{}, err
		}
	}

	finalizeAuditReport(&auditor.report)
	return auditor.report, nil
}

func (a *pathAuditor) displayPath(fullPath string) string {
	if rel, err := filepath.Rel(a.absRoot, fullPath); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(filepath.Clean(fullPath))
}

func (a *pathAuditor) addIssue(path, code, msg string) {
	a.report.Issues = append(a.report.Issues, AuditIssue{
		Path:    path,
		Code:    code,
		Message: msg,
	})
}

func (a *pathAuditor) walkDefaults() error {
	return fs.WalkDir(a.root.FS(), ".", func(p string, d fs.DirEntry, walkErr error) error {
		if err := a.ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			a.addIssue(p, "walk_error", walkErr.Error())
			return nil
		}
		if p == "." {
			return nil
		}
		if d.IsDir() && auditSkippedDirs[d.Name()] {
			return fs.SkipDir
		}
		if d.Type()&os.ModeSymlink != 0 {
			if isDefaultAuditTarget(p, true) {
				a.addIssue(p, "skipped_symlink", "символическая ссылка пропущена при аудите")
			}
			return nil
		}
		if d.IsDir() || !isDefaultAuditTarget(p, false) {
			return nil
		}
		info, err := a.root.Lstat(p)
		if err != nil {
			a.addIssue(p, "stat_error", err.Error())
			return nil
		}
		fullPath := filepath.Join(a.absRoot, filepath.FromSlash(p))
		return a.auditRootFile(a.root, p, fullPath, info)
	})
}

func (a *pathAuditor) auditTarget(rawTarget string) error {
	if err := a.ctx.Err(); err != nil {
		return err
	}
	t := strings.TrimSpace(rawTarget)
	if t == "" {
		return nil
	}
	full := t
	if !filepath.IsAbs(full) {
		full = filepath.Join(a.absRoot, full)
	}
	full = filepath.Clean(full)

	rel, relErr := filepath.Rel(a.absRoot, full)
	if relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return a.auditInRootTarget(rawTarget, full, filepath.ToSlash(rel))
	}
	return a.auditOutOfRootTarget(rawTarget, full)
}

func formatTargetErr(rawTarget string, err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("цель аудита %q не найдена", rawTarget)
	}
	return fmt.Errorf("цель аудита %q: %w", rawTarget, err)
}

func (a *pathAuditor) auditInRootTarget(rawTarget, full, relSlash string) error {
	if relSlash == "." {
		return a.walkRootDir(a.root, a.absRoot)
	}
	parts := strings.Split(relSlash, "/")
	cur := a.root
	var opened []*os.Root
	defer func() {
		for i := len(opened) - 1; i >= 0; i-- {
			_ = opened[i].Close()
		}
	}()

	for _, seg := range parts[:len(parts)-1] {
		fi, err := cur.Lstat(seg)
		if err != nil {
			return formatTargetErr(rawTarget, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			a.addIssue(a.displayPath(full), "skipped_symlink", "символическая ссылка пропущена при аудите")
			return nil
		}
		next, err := cur.OpenRoot(seg)
		if err != nil {
			return fmt.Errorf("цель аудита %q: %w", rawTarget, err)
		}
		opened = append(opened, next)
		cur = next
	}

	base := parts[len(parts)-1]
	info, err := cur.Lstat(base)
	if err != nil {
		return formatTargetErr(rawTarget, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		a.addIssue(a.displayPath(full), "skipped_symlink", "символическая ссылка пропущена при аудите")
		return nil
	}
	if !info.IsDir() {
		return a.auditRootFile(cur, base, full, info)
	}
	subRoot, err := cur.OpenRoot(base)
	if err != nil {
		return fmt.Errorf("цель аудита %q: %w", rawTarget, err)
	}
	defer subRoot.Close()
	return a.walkRootDir(subRoot, full)
}

func (a *pathAuditor) auditOutOfRootTarget(rawTarget, full string) error {
	info, err := os.Lstat(full)
	if err != nil {
		return formatTargetErr(rawTarget, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		a.addIssue(a.displayPath(full), "skipped_symlink", "символическая ссылка пропущена при аудите")
		return nil
	}
	dirPath := full
	if !info.IsDir() {
		dirPath = filepath.Dir(full)
	}
	targetRoot, err := os.OpenRoot(dirPath)
	if err != nil {
		return fmt.Errorf("цель аудита %q: %w", rawTarget, err)
	}
	defer targetRoot.Close()
	if !info.IsDir() {
		return a.auditRootFile(targetRoot, filepath.Base(full), full, info)
	}
	return a.walkRootDir(targetRoot, full)
}

func (a *pathAuditor) walkRootDir(root *os.Root, baseFull string) error {
	return fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, wErr error) error {
		if err := a.ctx.Err(); err != nil {
			return err
		}
		fullPath := baseFull
		if p != "." {
			fullPath = filepath.Join(baseFull, filepath.FromSlash(p))
		}
		if wErr != nil {
			a.addIssue(a.displayPath(fullPath), "walk_error", wErr.Error())
			return nil
		}
		if p != "." && d.IsDir() && auditSkippedDirs[d.Name()] {
			return fs.SkipDir
		}
		if d.Type()&os.ModeSymlink != 0 {
			a.addIssue(a.displayPath(fullPath), "skipped_symlink", "символическая ссылка пропущена при аудите")
			return nil
		}
		if d.IsDir() {
			return nil
		}
		fi, err := root.Lstat(p)
		if err != nil {
			a.addIssue(a.displayPath(fullPath), "stat_error", err.Error())
			return nil
		}
		return a.auditRootFile(root, p, fullPath, fi)
	})
}

func (a *pathAuditor) auditRootFile(root *os.Root, relInRoot, fullPath string, info fs.FileInfo) error {
	if err := a.ctx.Err(); err != nil {
		return err
	}
	cleanFull := filepath.Clean(fullPath)
	if a.scanned[cleanFull] {
		return nil
	}
	a.scanned[cleanFull] = true
	rel := a.displayPath(cleanFull)

	if info.Mode()&os.ModeSymlink != 0 {
		a.addIssue(rel, "skipped_symlink", "символическая ссылка пропущена при аудите")
		return nil
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	if info.Size() > maxAuditFileBytes {
		a.addIssue(rel, "skipped_oversized", fmt.Sprintf("файл превышает лимит аудита (%d байт > %d байт) и пропущен", info.Size(), maxAuditFileBytes))
		return nil
	}

	f, err := root.Open(relInRoot)
	if err != nil {
		a.addIssue(rel, "read_error", fmt.Sprintf("не удалось открыть файл: %v", err))
		return nil
	}
	openedInfo, statErr := f.Stat()
	if statErr != nil {
		_ = f.Close()
		a.addIssue(rel, "stat_error", statErr.Error())
		return nil
	}
	if !os.SameFile(info, openedInfo) || !openedInfo.Mode().IsRegular() {
		_ = f.Close()
		a.addIssue(rel, "skipped_symlink", "символическая ссылка пропущена при аудите")
		return nil
	}
	data, readErr := io.ReadAll(io.LimitReader(f, maxAuditFileBytes+1))
	_ = f.Close()
	if readErr != nil {
		a.addIssue(rel, "read_error", fmt.Sprintf("не удалось прочитать файл: %v", readErr))
		return nil
	}
	if len(data) > maxAuditFileBytes {
		a.addIssue(rel, "skipped_oversized", fmt.Sprintf("файл превышает лимит аудита (%d байт) и пропущен", maxAuditFileBytes))
		return nil
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		a.addIssue(rel, "skipped_binary", "бинарный или не-UTF-8 файл пропущен при аудите")
		return nil
	}

	fileReport, err := AuditText(a.ctx, rel, string(data))
	if err != nil {
		return err
	}
	a.report.ScannedFiles++
	a.report.Findings = append(a.report.Findings, fileReport.Findings...)
	a.report.Issues = append(a.report.Issues, fileReport.Issues...)
	return nil
}

func isDefaultAuditTarget(relSlash string, isSymlink bool) bool {
	if relSlash == "" {
		return false
	}
	if relSlash == "README.md" {
		return true
	}
	if relSlash == "openspec" || strings.HasPrefix(relSlash, "openspec/") {
		return true
	}
	if relSlash == "docs" || strings.HasPrefix(relSlash, "docs/") {
		return true
	}
	base := relSlash
	if idx := strings.LastIndexByte(relSlash, '/'); idx >= 0 {
		base = relSlash[idx+1:]
	}
	if strings.HasSuffix(base, "SKILL.md") {
		return true
	}
	if strings.EqualFold(filepath.Ext(base), ".eml") {
		return true
	}
	_ = isSymlink
	return false
}
