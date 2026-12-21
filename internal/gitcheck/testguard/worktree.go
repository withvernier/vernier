package testguard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/scanner"
	"go/token"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"vernier/internal/gitcheck/gitcmd"
)

// CheckWorktreeTestWeakening compares supported test files between base commit and the live working tree.
func CheckWorktreeTestWeakening(ctx context.Context, r gitcmd.Repo, base, worktreeRoot string) (TestWeakeningReport, error) {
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
	wt := gitcmd.Repo{Path: worktreeRoot, Branch: r.Branch, Timeout: r.Timeout}
	if err := wt.CheckCommit(ctx, base); err != nil {
		return report, err
	}

	candidates, prodCandidates, deletedProdDirs, err := collectWorktreeCandidates(ctx, wt, base)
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
	deletedIdx := make([]int, 0)
	testSources := map[string][]byte{}
	for _, name := range paths {
		if !gitcmd.ValidPath(name) {
			return report, fmt.Errorf("недопустимый путь %q в рабочем дереве", name)
		}
		c := candidates[name]
		if c.isSymlink {
			return report, fmt.Errorf("изменение символической ссылки %q запрещено", name)
		}
		report.FilesChecked = append(report.FilesChecked, name)

		var beforeSrc []byte
		if c.hasBefore {
			beforeSrc, err = wt.Blob(ctx, base, name)
			if err != nil {
				return report, err
			}
		}
		afterSrc, err := readWorktreeRegularFile(rootFS, name)
		if err != nil {
			return report, err
		}
		if len(afterSrc) > 0 {
			testSources[name] = afterSrc
		}
		beforeTests, err := analyzeTestSource(name, beforeSrc)
		if err != nil {
			return report, err
		}
		afterTests, err := analyzeTestSource(name, afterSrc)
		if err != nil {
			return report, err
		}
		if c.isDeleted && afterSrc == nil {
			deletedIdx = append(deletedIdx, len(analyzed))
		}
		analyzed = append(analyzed, analyzedTestFile{
			path:        name,
			lang:        classifyTestFile(name),
			beforeTests: beforeTests,
			afterTests:  afterTests,
		})
	}

	prodChanges, err := loadWorktreeProdChanges(ctx, wt, base, rootFS, prodCandidates)
	if err != nil {
		return report, err
	}

	markRemovedPackageTests(analyzed, deletedIdx, deletedProdDirs, worktreeHasRemainingProdFiles(worktreeRoot))
	report.Findings = compareAnalyzedTestFiles(analyzed)
	if len(prodChanges) > 0 {
		report.Findings = append(report.Findings, analyzeProdDiffChanges(prodChanges, testSources, worktreeSiblingTestsLoader(worktreeRoot, rootFS))...)
	}
	finalizeTestWeakeningReport(&report)
	return report, nil
}

type worktreeTestCandidate struct {
	hasBefore bool
	isSymlink bool
	isDeleted bool
}

func collectWorktreeCandidates(ctx context.Context, r gitcmd.Repo, base string) (testMap, prodMap map[string]worktreeTestCandidate, deletedProdDirs map[dirLangKey]bool, err error) {
	raw, err := r.Raw(ctx, "diff", "--raw", "--no-renames", "-z",
		"--no-ext-diff", "--no-textconv", "--no-relative", "--no-color", "--ignore-submodules=none",
		base, "--")
	if err != nil {
		return nil, nil, nil, errors.New("не удалось сравнить рабочее дерево с базовым коммитом Git")
	}
	diffEntries, err := parseRawDiffZ(raw)
	if err != nil {
		return nil, nil, nil, err
	}

	deletedProdDirs = collectDeletedProdDirs(diffEntries)
	testMap = map[string]worktreeTestCandidate{}
	prodMap = map[string]worktreeTestCandidate{}
	for _, e := range diffEntries {
		cand := worktreeTestCandidate{
			hasBefore: e.status != "A" && e.oldMode != "000000",
			isSymlink: e.newMode == "120000",
			isDeleted: e.status == "D" || e.newMode == "000000",
		}
		if classifyTestFile(e.path) != langNone {
			testMap[e.path] = cand
			continue
		}
		if classifyProdFile(e.path) != prodLangNone && !cand.isDeleted {
			prodMap[e.path] = cand
		}
	}

	untrackedRaw, err := r.Raw(ctx, "ls-files", "--others", "--exclude-standard", "-z", "--")
	if err != nil {
		return nil, nil, nil, errors.New("не удалось получить список неотслеживаемых файлов Git")
	}
	for name := range strings.SplitSeq(string(untrackedRaw), "\x00") {
		if name == "" {
			continue
		}
		if classifyTestFile(name) != langNone {
			if _, exists := testMap[name]; !exists {
				testMap[name] = worktreeTestCandidate{hasBefore: false}
			}
			continue
		}
		if classifyProdFile(name) != prodLangNone {
			if _, exists := prodMap[name]; !exists {
				prodMap[name] = worktreeTestCandidate{hasBefore: false}
			}
		}
	}
	return testMap, prodMap, deletedProdDirs, nil
}

func worktreeHasRemainingProdFiles(worktreeRoot string) func(dir string, lang prodLang) bool {
	return func(dir string, lang prodLang) bool {
		fullDir := worktreeRoot
		if dir != "" && dir != "." {
			fullDir = filepath.Join(worktreeRoot, filepath.FromSlash(dir))
		}
		entries, err := os.ReadDir(fullDir)
		if errors.Is(err, os.ErrNotExist) {
			return false
		}
		if err != nil {
			// Fail-closed: if directory cannot be inspected, assume prod files remain.
			return true
		}
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			rel := ent.Name()
			if dir != "" && dir != "." {
				rel = dir + "/" + rel
			}
			if classifyProdFile(rel) == lang {
				return true
			}
		}
		return false
	}
}

func loadWorktreeProdChanges(ctx context.Context, wt gitcmd.Repo, base string, rootFS *os.Root, prodCandidates map[string]worktreeTestCandidate) ([]ProdFileChange, error) {
	paths := make([]string, 0, len(prodCandidates))
	for name := range prodCandidates {
		paths = append(paths, name)
	}
	slices.Sort(paths)
	changes := make([]ProdFileChange, 0, len(paths))
	for _, name := range paths {
		c := prodCandidates[name]
		if c.isSymlink || !gitcmd.ValidPath(name) {
			continue
		}
		afterSrc, err := readWorktreeRegularFile(rootFS, name)
		if err != nil || len(afterSrc) == 0 {
			continue
		}
		var beforeSrc []byte
		if c.hasBefore {
			beforeSrc, err = wt.Blob(ctx, base, name)
			if err != nil {
				return nil, err
			}
		}
		changes = append(changes, ProdFileChange{
			Path:      name,
			BeforeSrc: beforeSrc,
			AfterSrc:  afterSrc,
		})
	}
	return changes, nil
}

func worktreeSiblingTestsLoader(worktreeRoot string, rootFS *os.Root) func(dir string) map[string][]byte {
	return func(dir string) map[string][]byte {
		fullDir := worktreeRoot
		if dir != "" && dir != "." {
			fullDir = filepath.Join(worktreeRoot, filepath.FromSlash(dir))
		}
		entries, err := os.ReadDir(fullDir)
		if err != nil {
			return nil
		}
		out := map[string][]byte{}
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			rel := ent.Name()
			if dir != "" && dir != "." {
				rel = dir + "/" + rel
			}
			if classifyTestFile(rel) == langNone || !gitcmd.ValidPath(rel) {
				continue
			}
			if data, rerr := readWorktreeRegularFile(rootFS, rel); rerr == nil && len(data) > 0 {
				out[rel] = data
			}
		}
		return out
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
			if gitcmd.HasNestedGit(rootFS, current) {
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

var (
	genericStringRe = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'`)
	dottedIdentRe   = regexp.MustCompile(`^[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+){2,}$`)
)

func stripSourceComments(src []byte, hashComments bool) (codeLines, noStrLines []string) {
	var codeBuf, noStrBuf bytes.Buffer
	codeBuf.Grow(len(src))
	noStrBuf.Grow(len(src))

	var quote byte
	inLineComment, inBlockComment := false, false
	for i := 0; i < len(src); i++ {
		c := src[i]
		var next byte
		if i+1 < len(src) {
			next = src[i+1]
		}
		if c == '\n' {
			inLineComment = false
			if quote != '`' {
				quote = 0
			}
			codeBuf.WriteByte('\n')
			noStrBuf.WriteByte('\n')
			continue
		}
		if inLineComment {
			continue
		}
		if inBlockComment {
			if c == '*' && next == '/' {
				inBlockComment = false
				i++
			}
			continue
		}
		if quote != 0 {
			codeBuf.WriteByte(c)
			if c == '\\' && i+1 < len(src) {
				i++
				codeBuf.WriteByte(src[i])
				noStrBuf.WriteString("  ")
				continue
			}
			if c == quote {
				quote = 0
				noStrBuf.WriteByte(c)
			} else {
				noStrBuf.WriteByte(' ')
			}
			continue
		}
		if hashComments && c == '#' {
			inLineComment = true
			continue
		}
		if !hashComments && c == '/' && next == '/' {
			inLineComment = true
			i++
			continue
		}
		if !hashComments && c == '/' && next == '*' {
			inBlockComment = true
			i++
			continue
		}
		if c == '"' || c == '\'' || (!hashComments && c == '`') {
			quote = c
			codeBuf.WriteByte(c)
			noStrBuf.WriteByte(c)
			continue
		}
		codeBuf.WriteByte(c)
		noStrBuf.WriteByte(c)
	}
	return strings.Split(codeBuf.String(), "\n"), strings.Split(noStrBuf.String(), "\n")
}

func isSuspiciousOverlapLiteral(s string) bool {
	if len(s) < minOverlapLiteralLen || len(s) > maxOverlapLiteralLen || strings.ContainsAny(s, "\r\n") {
		return false
	}
	trimmed := strings.TrimSpace(s)
	if len(trimmed) < minOverlapLiteralLen || isSingleRepeatedByte(trimmed) {
		return false
	}
	lower := strings.ToLower(trimmed)
	if strings.Contains(lower, "://") || strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "urn:") {
		return false
	}
	if strings.HasPrefix(trimmed, "^") && strings.HasSuffix(trimmed, "$") {
		return false
	}
	if looksLikePathLiteral(trimmed) || looksLikeFormatLiteral(trimmed) || dottedIdentRe.MatchString(trimmed) {
		return false
	}
	for _, prefix := range []string{
		"eval:", "err:", "error:", "warn:", "warning:", "failed to ",
		"cannot ", "invalid ", "unknown ", "test-guard.",
		"application/", "text/", "multipart/", "content-type", "authorization",
	} {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	return true
}

func isSingleRepeatedByte(s string) bool {
	for i := 1; i < len(s); i++ {
		if s[i] != s[0] {
			return false
		}
	}
	return true
}

func looksLikePathLiteral(s string) bool {
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") {
		return true
	}
	if strings.Contains(s, " ") || !strings.Contains(s, "/") {
		return false
	}
	if strings.Count(s, "/") >= 2 {
		return true
	}
	switch strings.ToLower(path.Ext(s)) {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".py", ".java", ".json", ".yaml", ".yml", ".xml", ".sql", ".md":
		return true
	}
	return false
}

func looksLikeFormatLiteral(s string) bool {
	for _, tok := range []string{"%s", "%d", "%v", "%q", "%w", "%f", "%t", "%x", "${", "{{", "{0}"} {
		if strings.Contains(s, tok) {
			return true
		}
	}
	return false
}

func extractTestStringLiterals(filePath string, src []byte) []string {
	if len(src) == 0 {
		return nil
	}
	var out []string
	if strings.HasSuffix(strings.ToLower(filePath), ".go") {
		fset := token.NewFileSet()
		file := fset.AddFile(filePath, fset.Base(), len(src))
		var sc scanner.Scanner
		sc.Init(file, src, nil, 0)
		for {
			_, tok, lit := sc.Scan()
			if tok == token.EOF {
				break
			}
			if tok != token.STRING {
				continue
			}
			if val, err := strconv.Unquote(lit); err == nil && isSuspiciousOverlapLiteral(val) {
				out = append(out, val)
			}
		}
		return out
	}
	codeLines, _ := stripSourceComments(src, strings.HasSuffix(strings.ToLower(filePath), ".py"))
	for _, line := range codeLines {
		for _, m := range genericStringRe.FindAllString(line, -1) {
			val := unquoteLooseString(m)
			if isSuspiciousOverlapLiteral(val) {
				out = append(out, val)
			}
		}
	}
	return out
}

func unquoteLooseString(raw string) string {
	if len(raw) < 2 {
		return raw
	}
	if raw[0] == '"' {
		if s, err := strconv.Unquote(raw); err == nil {
			return s
		}
	}
	inner := raw[1 : len(raw)-1]
	inner = strings.ReplaceAll(inner, `\'`, `'`)
	inner = strings.ReplaceAll(inner, `\"`, `"`)
	inner = strings.ReplaceAll(inner, `\\`, `\`)
	return inner
}

func truncateLiteralPreview(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
