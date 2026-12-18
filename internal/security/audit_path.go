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

	auditor := &pathAuditor{
		ctx:     ctx,
		absRoot: absRoot,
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
	return filepath.WalkDir(a.absRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if err := a.ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			a.addIssue(a.displayPath(p), "walk_error", walkErr.Error())
			return nil
		}
		if p == a.absRoot {
			return nil
		}
		if d.IsDir() && auditSkippedDirs[d.Name()] {
			return filepath.SkipDir
		}
		rel := a.displayPath(p)
		if d.Type()&os.ModeSymlink != 0 {
			if isDefaultAuditTarget(rel, true) {
				a.addIssue(rel, "skipped_symlink", "символическая ссылка пропущена при аудите")
			}
			return nil
		}
		if d.IsDir() || !isDefaultAuditTarget(rel, false) {
			return nil
		}
		info, err := os.Lstat(p)
		if err != nil {
			a.addIssue(rel, "stat_error", err.Error())
			return nil
		}
		return a.auditFile(p, info)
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

	if hasSym, err := a.hasSymlinkSegment(full); err != nil {
		return fmt.Errorf("цель аудита %q: %w", rawTarget, err)
	} else if hasSym {
		a.addIssue(a.displayPath(full), "skipped_symlink", "символическая ссылка пропущена при аудите")
		return nil
	}

	info, err := os.Lstat(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("цель аудита %q не найдена", rawTarget)
		}
		return fmt.Errorf("цель аудита %q: %w", rawTarget, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		a.addIssue(a.displayPath(full), "skipped_symlink", "символическая ссылка пропущена при аудите")
		return nil
	}
	if !info.IsDir() {
		return a.auditFile(full, info)
	}
	return a.walkTargetDir(full)
}

func (a *pathAuditor) walkTargetDir(full string) error {
	return filepath.WalkDir(full, func(p string, d fs.DirEntry, wErr error) error {
		if err := a.ctx.Err(); err != nil {
			return err
		}
		if wErr != nil {
			a.addIssue(a.displayPath(p), "walk_error", wErr.Error())
			return nil
		}
		if p != full && d.IsDir() && auditSkippedDirs[d.Name()] {
			return filepath.SkipDir
		}
		if d.Type()&os.ModeSymlink != 0 {
			a.addIssue(a.displayPath(p), "skipped_symlink", "символическая ссылка пропущена при аудите")
			return nil
		}
		if d.IsDir() {
			return nil
		}
		fi, err := os.Lstat(p)
		if err != nil {
			a.addIssue(a.displayPath(p), "stat_error", err.Error())
			return nil
		}
		return a.auditFile(p, fi)
	})
}

func (a *pathAuditor) auditFile(fullPath string, info fs.FileInfo) error {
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

	f, err := os.Open(cleanFull)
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

func (a *pathAuditor) hasSymlinkSegment(full string) (bool, error) {
	rel, err := filepath.Rel(a.absRoot, full)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return false, nil
	}
	cur := a.absRoot
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		fi, lstatErr := os.Lstat(cur)
		if lstatErr != nil {
			if errors.Is(lstatErr, os.ErrNotExist) {
				return false, nil
			}
			return false, lstatErr
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return true, nil
		}
	}
	return false, nil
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
