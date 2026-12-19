package gitcheck

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// TestWeakeningKind classifies one detected test-weakening violation.
type TestWeakeningKind string

const (
	TestDeleted       TestWeakeningKind = "test_deleted"
	TestSkipped       TestWeakeningKind = "test_skipped"
	AssertionsReduced TestWeakeningKind = "assertions_reduced"
)

// Remediation describes a structured actionable fix attached to test-guard findings.
type Remediation struct {
	Violation       string `json:"violation"`
	RuleID          string `json:"rule_id"`
	AllowedBoundary string `json:"allowed_boundary,omitempty"`
	RemediationHint string `json:"remediation_hint"`
	NextCmd         string `json:"next_cmd,omitempty"`
}

// TestWeakeningFinding describes one detected weakening inside a Go test file.
type TestWeakeningFinding struct {
	Kind        TestWeakeningKind `json:"kind"`
	File        string            `json:"file"`
	Function    string            `json:"function"`
	Line        int               `json:"line"`
	BeforeCount int               `json:"before_count"`
	AfterCount  int               `json:"after_count"`
	Message     string            `json:"message"`
	Remediation *Remediation      `json:"remediation,omitempty"`
}

// TestWeakeningReport summarizes AST test-weakening checks across changed test files.
type TestWeakeningReport struct {
	BaseSHA      string                 `json:"base"`
	HeadSHA      string                 `json:"head"`
	FilesChecked []string               `json:"files_checked"`
	Findings     []TestWeakeningFinding `json:"findings"`
	Digest       string                 `json:"digest"`
	Passed       bool                   `json:"passed"`
	Remediation  *Remediation           `json:"remediation,omitempty"`
}

type testFuncSummary struct {
	name       string
	line       int
	assertions int
	skipLines  []int
	bodyHash   string
	moveBody   goMoveBody
}

type helperSummary struct {
	assertions int
	skips      int
}

func analyzeTestSource(filename string, src []byte) (map[string]testFuncSummary, error) {
	switch kind := classifyTestFile(filename); kind {
	case langGo:
		return analyzeGoTestSource(filename, src)
	case langTS, langTSX, langJS:
		return analyzeJSTestSource(kind, filename, src)
	case langPython:
		return analyzePythonTestSource(filename, src)
	case langJava:
		return analyzeJavaTestSource(filename, src)
	case langSwift:
		return analyzeSwiftTestSource(filename, src)
	default:
		return map[string]testFuncSummary{}, nil
	}
}

// AnalyzeTestPair compares the AST of one supported test file (Go, TS/TSX/JS, Python, Java, Swift) before and after a change.
func AnalyzeTestPair(file string, beforeSrc, afterSrc []byte) ([]TestWeakeningFinding, error) {
	beforeTests, err := analyzeTestSource(file, beforeSrc)
	if err != nil {
		return nil, err
	}
	afterTests, err := analyzeTestSource(file, afterSrc)
	if err != nil {
		return nil, err
	}
	return compareAnalyzedTestFiles([]analyzedTestFile{{
		path:        file,
		lang:        classifyTestFile(file),
		beforeTests: beforeTests,
		afterTests:  afterTests,
	}}), nil
}

func firstNewSkipLine(beforeLines, afterLines []int) int {
	if len(afterLines) == 0 {
		return 0
	}
	if len(beforeLines) == 0 {
		return afterLines[0]
	}
	remaining := map[int]int{}
	for _, line := range beforeLines {
		remaining[line]++
	}
	for _, line := range afterLines {
		if remaining[line] > 0 {
			remaining[line]--
			continue
		}
		return line
	}
	if len(beforeLines) < len(afterLines) {
		return afterLines[len(beforeLines)]
	}
	return afterLines[len(afterLines)-1]
}

func sortTestWeakeningFindings(findings []TestWeakeningFinding) {
	slices.SortFunc(findings, func(a, b TestWeakeningFinding) int {
		if a.File != b.File {
			return strings.Compare(a.File, b.File)
		}
		if a.Line != b.Line {
			return a.Line - b.Line
		}
		if a.Function != b.Function {
			return strings.Compare(a.Function, b.Function)
		}
		return strings.Compare(string(a.Kind), string(b.Kind))
	})
}

type digestEntry struct {
	File        string            `json:"file"`
	Function    string            `json:"function"`
	Kind        TestWeakeningKind `json:"kind"`
	BeforeCount int               `json:"before_count"`
	AfterCount  int               `json:"after_count"`
}

// ComputeTestWeakeningDigest returns a deterministic SHA-256 hex digest of findings.
func ComputeTestWeakeningDigest(findings []TestWeakeningFinding) string {
	sorted := append([]TestWeakeningFinding(nil), findings...)
	sortTestWeakeningFindings(sorted)
	items := make([]digestEntry, 0, len(sorted))
	for _, f := range sorted {
		items = append(items, digestEntry{
			File:        f.File,
			Function:    f.Function,
			Kind:        f.Kind,
			BeforeCount: f.BeforeCount,
			AfterCount:  f.AfterCount,
		})
	}
	raw, _ := json.Marshal(items)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (r Repository) gitRaw(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := r.gitCommand(ctx, append([]string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
	}, args...)...)
	cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	return cmd.Output()
}

func (r Repository) gitBlob(ctx context.Context, rev, path string) ([]byte, error) {
	out, err := r.gitRaw(ctx, "cat-file", "blob", rev+":"+path)
	if err != nil {
		return nil, fmt.Errorf("не удалось прочитать %s из коммита %s", path, rev)
	}
	return out, nil
}

type rawDiffEntry struct {
	oldMode string
	newMode string
	status  string
	path    string
}

func parseRawDiffZ(raw []byte) ([]rawDiffEntry, error) {
	var entries []rawDiffEntry
	for rest := string(raw); rest != ""; {
		header, tail, okHeader := strings.Cut(rest, "\x00")
		name, next, okPath := strings.Cut(tail, "\x00")
		fields := strings.Fields(header)
		if !okHeader || !okPath || len(fields) != 5 || !strings.HasPrefix(header, ":") {
			return nil, errors.New("не удалось разобрать список изменений Git")
		}
		entries = append(entries, rawDiffEntry{
			oldMode: strings.TrimPrefix(fields[0], ":"),
			newMode: fields[1],
			status:  fields[4],
			path:    name,
		})
		rest = next
	}
	return entries, nil
}

// CheckTestWeakening compares changed and deleted supported test files between base and head commits.
func (r Repository) CheckTestWeakening(ctx context.Context, base, head string) (TestWeakeningReport, error) {
	report := TestWeakeningReport{
		BaseSHA:      base,
		HeadSHA:      head,
		FilesChecked: []string{},
		Findings:     []TestWeakeningFinding{},
	}
	for _, sha := range []string{base, head} {
		if err := r.CheckCommit(ctx, sha); err != nil {
			return report, err
		}
	}
	raw, err := r.gitRaw(ctx, "diff", "--raw", "--no-renames", "-z",
		"--no-ext-diff", "--no-textconv", "--no-relative", "--no-color", "--ignore-submodules=none",
		base, head, "--")
	if err != nil {
		return report, errors.New("не удалось сравнить деревья коммитов Git")
	}
	entries, err := parseRawDiffZ(raw)
	if err != nil {
		return report, err
	}

	analyzed := make([]analyzedTestFile, 0, len(entries))
	for _, e := range entries {
		lang := classifyTestFile(e.path)
		if lang == langNone {
			continue
		}
		if !validPath(e.path) {
			return report, fmt.Errorf("недопустимый путь %q в рабочем дереве", e.path)
		}
		if e.newMode == "120000" {
			return report, fmt.Errorf("изменение символической ссылки %q запрещено", e.path)
		}
		report.FilesChecked = append(report.FilesChecked, e.path)

		var beforeSrc, afterSrc []byte
		if e.status != "A" && e.oldMode != "000000" {
			beforeSrc, err = r.gitBlob(ctx, base, e.path)
			if err != nil {
				return report, err
			}
		}
		if e.status != "D" && e.newMode != "000000" {
			afterSrc, err = r.gitBlob(ctx, head, e.path)
			if err != nil {
				return report, err
			}
		}
		beforeTests, err := analyzeTestSource(e.path, beforeSrc)
		if err != nil {
			return report, err
		}
		afterTests, err := analyzeTestSource(e.path, afterSrc)
		if err != nil {
			return report, err
		}
		analyzed = append(analyzed, analyzedTestFile{
			path:        e.path,
			lang:        lang,
			beforeTests: beforeTests,
			afterTests:  afterTests,
		})
	}

	report.Findings = compareAnalyzedTestFiles(analyzed)
	slices.Sort(report.FilesChecked)
	finalizeTestWeakeningReport(&report)
	return report, nil
}

// CheckWorktreeTestWeakening compares supported test files between base commit and the live working tree.
func (r Repository) CheckWorktreeTestWeakening(ctx context.Context, base, worktreeRoot string) (TestWeakeningReport, error) {
	if worktreeRoot == "" {
		worktreeRoot = r.Path
	}
	report := TestWeakeningReport{
		BaseSHA:      base,
		HeadSHA:      "worktree",
		FilesChecked: []string{},
		Findings:     []TestWeakeningFinding{},
	}
	rootInfo, err := os.Lstat(worktreeRoot)
	if !filepath.IsAbs(worktreeRoot) || filepath.Clean(worktreeRoot) != worktreeRoot || err != nil || !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return report, errors.New("не удалось подтвердить корень рабочего дерева")
	}
	wt := Repository{Path: worktreeRoot, Branch: r.Branch}
	if err := wt.CheckCommit(ctx, base); err != nil {
		return report, err
	}

	candidates, err := wt.collectWorktreeTestCandidates(ctx, base)
	if err != nil {
		return report, err
	}

	rootFS, err := os.OpenRoot(worktreeRoot)
	if err != nil {
		return report, errors.New("не удалось открыть корень рабочего дерева")
	}
	defer rootFS.Close()

	paths := make([]string, 0, len(candidates))
	for name := range candidates {
		paths = append(paths, name)
	}
	slices.Sort(paths)

	analyzed := make([]analyzedTestFile, 0, len(paths))
	for _, name := range paths {
		if !validPath(name) {
			return report, fmt.Errorf("недопустимый путь %q в рабочем дереве", name)
		}
		c := candidates[name]
		if c.isSymlink {
			return report, fmt.Errorf("изменение символической ссылки %q запрещено", name)
		}
		report.FilesChecked = append(report.FilesChecked, name)

		var beforeSrc []byte
		if c.hasBefore {
			beforeSrc, err = wt.gitBlob(ctx, base, name)
			if err != nil {
				return report, err
			}
		}
		afterSrc, err := readWorktreeRegularFile(rootFS, name)
		if err != nil {
			return report, err
		}
		beforeTests, err := analyzeTestSource(name, beforeSrc)
		if err != nil {
			return report, err
		}
		afterTests, err := analyzeTestSource(name, afterSrc)
		if err != nil {
			return report, err
		}
		analyzed = append(analyzed, analyzedTestFile{
			path:        name,
			lang:        classifyTestFile(name),
			beforeTests: beforeTests,
			afterTests:  afterTests,
		})
	}

	report.Findings = compareAnalyzedTestFiles(analyzed)
	finalizeTestWeakeningReport(&report)
	return report, nil
}

type worktreeTestCandidate struct {
	hasBefore bool
	isSymlink bool
}

func (r Repository) collectWorktreeTestCandidates(ctx context.Context, base string) (map[string]worktreeTestCandidate, error) {
	raw, err := r.gitRaw(ctx, "diff", "--raw", "--no-renames", "-z",
		"--no-ext-diff", "--no-textconv", "--no-relative", "--no-color", "--ignore-submodules=none",
		base, "--")
	if err != nil {
		return nil, errors.New("не удалось сравнить рабочее дерево с базовым коммитом Git")
	}
	diffEntries, err := parseRawDiffZ(raw)
	if err != nil {
		return nil, err
	}

	candidates := map[string]worktreeTestCandidate{}
	for _, e := range diffEntries {
		if classifyTestFile(e.path) == langNone {
			continue
		}
		candidates[e.path] = worktreeTestCandidate{
			hasBefore: e.status != "A" && e.oldMode != "000000",
			isSymlink: e.newMode == "120000",
		}
	}

	untrackedRaw, err := r.gitRaw(ctx, "ls-files", "--others", "--exclude-standard", "-z", "--")
	if err != nil {
		return nil, errors.New("не удалось получить список неотслеживаемых файлов Git")
	}
	for name := range strings.SplitSeq(string(untrackedRaw), "\x00") {
		if name == "" || classifyTestFile(name) == langNone {
			continue
		}
		if _, exists := candidates[name]; !exists {
			candidates[name] = worktreeTestCandidate{hasBefore: false}
		}
	}
	return candidates, nil
}

func finalizeTestWeakeningReport(report *TestWeakeningReport) {
	sortTestWeakeningFindings(report.Findings)
	report.Digest = ComputeTestWeakeningDigest(report.Findings)
	report.Passed = len(report.Findings) == 0
	if !report.Passed && len(report.Findings) > 0 {
		report.Remediation = report.Findings[0].Remediation
	}
}

func readWorktreeRegularFile(rootFS *os.Root, rel string) ([]byte, error) {
	parts := strings.Split(rel, "/")
	var current string
	for i, part := range parts {
		if current == "" {
			current = part
		} else {
			current += "/" + part
		}
		info, err := rootFS.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("не удалось проверить путь %q", rel)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("путь %q содержит символическую ссылку", rel)
		}
		if i < len(parts)-1 {
			if !info.IsDir() {
				return nil, fmt.Errorf("часть пути %q не является каталогом", rel)
			}
			if hasNestedGit(rootFS, current) {
				return nil, fmt.Errorf("не удалось исключить вложенный репозиторий в пути %q", rel)
			}
			continue
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("путь %q не является обычным файлом", rel)
		}
		f, err := rootFS.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return nil, fmt.Errorf("не удалось прочитать файл %q", rel)
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil || !os.SameFile(info, fi) || !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("путь %q не является обычным файлом", rel)
		}
		return io.ReadAll(f)
	}
	return nil, nil
}
