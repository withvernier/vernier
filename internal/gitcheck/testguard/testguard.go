// Package testguard implements AST-based test-weakening detection across
// Go, TypeScript/JavaScript, Python, Java, and Swift test suites.
package testguard

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"vernier/internal/gitcheck/gitcmd"
)

// TestWeakeningKind classifies one detected test-weakening violation.
type TestWeakeningKind string

const (
	TestDeleted        TestWeakeningKind = "test_deleted"
	TestSkipped        TestWeakeningKind = "test_skipped"
	AssertionsReduced  TestWeakeningKind = "assertions_reduced"
	ProdExitCall       TestWeakeningKind = "prod_exit_call"
	ProdTestEnvCheck   TestWeakeningKind = "prod_test_env_check"
	ProdLiteralOverlap TestWeakeningKind = "prod_literal_overlap"
)

const (
	SeverityBlock = "block"
	SeverityWarn  = "warn"
)

// Remediation describes a structured actionable fix attached to test-guard findings.
type Remediation struct {
	Violation       string `json:"violation"`
	RuleID          string `json:"rule_id"`
	AllowedBoundary string `json:"allowed_boundary,omitempty"`
	RemediationHint string `json:"remediation_hint"`
	NextCmd         string `json:"next_cmd,omitempty"`
}

// TestWeakeningFinding describes one detected weakening or anti-cheating violation.
type TestWeakeningFinding struct {
	Kind        TestWeakeningKind `json:"kind"`
	Severity    string            `json:"severity,omitempty"`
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
	return compareAnalyzedTestFiles([]analyzedTestFile{{path: file, lang: classifyTestFile(file), beforeTests: beforeTests, afterTests: afterTests}}), nil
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
		return cmp.Or(
			strings.Compare(a.File, b.File),
			cmp.Compare(a.Line, b.Line),
			strings.Compare(a.Function, b.Function),
			strings.Compare(string(a.Kind), string(b.Kind)),
		)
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
	items := make([]digestEntry, len(sorted))
	for i, f := range sorted {
		items[i] = digestEntry{f.File, f.Function, f.Kind, f.BeforeCount, f.AfterCount}
	}
	raw, _ := json.Marshal(items)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

type rawDiffEntry struct {
	oldMode, newMode, oldOID, newOID, status, path string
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
			oldOID:  fields[2],
			newOID:  fields[3],
			status:  fields[4],
			path:    name,
		})
		rest = next
	}
	return entries, nil
}

func readBlobsBatch(ctx context.Context, r gitcmd.Repo, oids []string) (map[string][]byte, error) {
	out := make(map[string][]byte, len(oids))
	unique := make([]string, 0, len(oids))
	var input strings.Builder
	for _, oid := range oids {
		if _, seen := out[oid]; oid == "" || seen {
			continue
		}
		out[oid] = nil
		unique = append(unique, oid)
		input.WriteString(oid + "\n")
	}
	if len(unique) == 0 {
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := r.IsolatedCommand(ctx, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(input.String())
	data, err := gitcmd.CommandOutput(ctx, cmd)
	if err != nil {
		return nil, errors.New("не удалось прочитать блобы Git")
	}
	for _, oid := range unique {
		header, rest, ok := bytes.Cut(data, []byte("\n"))
		parts := strings.Fields(string(header))
		if !ok || len(parts) != 3 || parts[1] != "blob" {
			return nil, fmt.Errorf("не удалось прочитать объект %s", oid)
		}
		size, perr := strconv.Atoi(parts[2])
		if perr != nil || size < 0 || len(rest) <= size || rest[size] != '\n' {
			return nil, fmt.Errorf("не удалось прочитать объект %s", oid)
		}
		out[oid], data = rest[:size:size], rest[size+1:]
	}
	return out, nil
}

// CheckTestWeakening compares changed and deleted supported test files between base and head commits.
func CheckTestWeakening(ctx context.Context, r gitcmd.Repo, base, head string) (TestWeakeningReport, error) {
	report := TestWeakeningReport{BaseSHA: base, HeadSHA: head, FilesChecked: []string{}, Findings: []TestWeakeningFinding{}}
	for _, sha := range []string{base, head} {
		if err := r.CheckCommit(ctx, sha); err != nil {
			return report, err
		}
	}
	raw, err := r.Raw(ctx, "diff", "--raw", "--full-index", "--no-renames", "-z",
		"--no-ext-diff", "--no-textconv", "--no-relative", "--no-color", "--ignore-submodules=none",
		base, head, "--")
	if err != nil {
		return report, errors.New("не удалось сравнить деревья коммитов Git")
	}
	entries, err := parseRawDiffZ(raw)
	if err != nil {
		return report, err
	}

	type pendingTest struct {
		e         rawDiffEntry
		lang      testLang
		isDeleted bool
	}
	var prodEntries []rawDiffEntry
	var testEntries []pendingTest
	var oids []string
	for _, e := range entries {
		lang := classifyTestFile(e.path)
		if lang == langNone {
			if classifyProdFile(e.path) == prodLangNone || e.status == "D" || e.newMode == "000000" || e.newMode == "120000" || !gitcmd.ValidPath(e.path) {
				continue
			}
			if e.status != "A" && e.oldMode != "000000" {
				oids = append(oids, e.oldOID)
			}
			oids = append(oids, e.newOID)
			prodEntries = append(prodEntries, e)
			continue
		}
		if !gitcmd.ValidPath(e.path) {
			return report, fmt.Errorf("недопустимый путь %q в рабочем дереве", e.path)
		}
		if e.newMode == "120000" {
			return report, fmt.Errorf("изменение символической ссылки %q запрещено", e.path)
		}
		isDeleted := e.status == "D" || e.newMode == "000000"
		if e.status != "A" && e.oldMode != "000000" {
			oids = append(oids, e.oldOID)
		}
		if !isDeleted {
			oids = append(oids, e.newOID)
		}
		testEntries = append(testEntries, pendingTest{e: e, lang: lang, isDeleted: isDeleted})
	}
	blobs, err := readBlobsBatch(ctx, r, oids)
	if err != nil {
		return report, err
	}

	blobOf := func(ok bool, oid string) []byte {
		if !ok {
			return nil
		}
		return blobs[oid]
	}
	prodChanges := make([]ProdFileChange, 0, len(prodEntries))
	for _, e := range prodEntries {
		prodChanges = append(prodChanges, ProdFileChange{Path: e.path, BeforeSrc: blobOf(e.status != "A" && e.oldMode != "000000", e.oldOID), AfterSrc: blobs[e.newOID]})
	}
	analyzed := make([]analyzedTestFile, 0, len(testEntries))
	deletedIdx := make([]int, 0)
	testSources := make(map[string][]byte, len(testEntries))
	for _, t := range testEntries {
		report.FilesChecked = append(report.FilesChecked, t.e.path)
		beforeSrc := blobOf(t.e.status != "A" && t.e.oldMode != "000000", t.e.oldOID)
		afterSrc := blobOf(!t.isDeleted, t.e.newOID)
		if !t.isDeleted {
			testSources[t.e.path] = afterSrc
		}
		beforeTests, err := analyzeTestSource(t.e.path, beforeSrc)
		if err != nil {
			return report, err
		}
		afterTests, err := analyzeTestSource(t.e.path, afterSrc)
		if err != nil {
			return report, err
		}
		if t.isDeleted {
			deletedIdx = append(deletedIdx, len(analyzed))
		}
		analyzed = append(analyzed, analyzedTestFile{path: t.e.path, lang: t.lang, beforeTests: beforeTests, afterTests: afterTests})
	}

	markRemovedPackageTests(analyzed, deletedIdx, collectDeletedProdDirs(entries), commitHasRemainingProdFiles(ctx, r, head))
	report.Findings = compareAnalyzedTestFiles(analyzed)
	if len(prodChanges) > 0 {
		report.Findings = append(report.Findings, analyzeProdDiffChanges(prodChanges, testSources, commitSiblingTestsLoader(ctx, r, head))...)
	}
	slices.Sort(report.FilesChecked)
	finalizeTestWeakeningReport(&report)
	return report, nil
}

type dirLangKey struct {
	dir  string
	lang prodLang
}

var testToProdLang = map[testLang]prodLang{
	langGo:     prodLangGo,
	langTS:     prodLangJS,
	langTSX:    prodLangJS,
	langJS:     prodLangJS,
	langPython: prodLangPython,
	langJava:   prodLangJava,
	langSwift:  prodLangSwift,
}

func prodLangForTestLang(kind testLang) prodLang { return testToProdLang[kind] }

func collectDeletedProdDirs(entries []rawDiffEntry) map[dirLangKey]bool {
	out := map[dirLangKey]bool{}
	for _, e := range entries {
		if e.status != "D" && e.newMode != "000000" {
			continue
		}
		if e.oldMode == "120000" || !gitcmd.ValidPath(e.path) {
			continue
		}
		if pl := classifyProdFile(e.path); pl != prodLangNone {
			out[dirLangKey{dir: path.Dir(e.path), lang: pl}] = true
		}
	}
	return out
}

func markRemovedPackageTests(analyzed []analyzedTestFile, deletedIdx []int, deletedProdDirs map[dirLangKey]bool, hasRemainingProd func(string, prodLang) bool) {
	if len(deletedIdx) == 0 || len(deletedProdDirs) == 0 {
		return
	}
	cache := map[dirLangKey]bool{}
	for _, idx := range deletedIdx {
		f := &analyzed[idx]
		pl := prodLangForTestLang(f.lang)
		if pl == prodLangNone {
			continue
		}
		key := dirLangKey{dir: path.Dir(f.path), lang: pl}
		if !deletedProdDirs[key] {
			continue
		}
		remaining, checked := cache[key]
		if !checked {
			remaining = hasRemainingProd(key.dir, key.lang)
			cache[key] = remaining
		}
		if !remaining {
			f.packageRemoved = true
		}
	}
}

func commitHasRemainingProdFiles(ctx context.Context, r gitcmd.Repo, commit string) func(dir string, lang prodLang) bool {
	return func(dir string, lang prodLang) bool {
		args := []string{"ls-tree", "-z", "--name-only", commit}
		if dir != "" && dir != "." {
			args = append(args, "--", dir+"/")
		}
		raw, err := r.Raw(ctx, args...)
		if err != nil {
			// Fail-closed: if git inspection fails, treat prod code as still present.
			return true
		}
		for name := range strings.SplitSeq(string(raw), "\x00") {
			if name != "" && classifyProdFile(name) == lang {
				return true
			}
		}
		return false
	}
}

func commitSiblingTestsLoader(ctx context.Context, r gitcmd.Repo, commit string) func(dir string) map[string][]byte {
	return func(dir string) map[string][]byte {
		args := []string{"ls-tree", "-z", commit}
		if dir != "" && dir != "." {
			args = append(args, "--", dir+"/")
		}
		raw, err := r.Raw(ctx, args...)
		if err != nil {
			return nil
		}
		nameToOID := map[string]string{}
		var oids []string
		for entry := range strings.SplitSeq(string(raw), "\x00") {
			meta, name, ok := strings.Cut(entry, "\t")
			if !ok || name == "" || classifyTestFile(name) == langNone || !gitcmd.ValidPath(name) {
				continue
			}
			if f := strings.Fields(meta); len(f) == 3 && f[1] == "blob" {
				nameToOID[name] = f[2]
				oids = append(oids, f[2])
			}
		}
		blobs, err := readBlobsBatch(ctx, r, oids)
		if err != nil {
			return nil
		}
		out := make(map[string][]byte, len(nameToOID))
		for name, oid := range nameToOID {
			if data := blobs[oid]; len(data) > 0 {
				out[name] = data
			}
		}
		return out
	}
}

func finalizeTestWeakeningReport(report *TestWeakeningReport) {
	sortTestWeakeningFindings(report.Findings)
	report.Digest = ComputeTestWeakeningDigest(report.Findings)
	var firstBlocking *TestWeakeningFinding
	for i := range report.Findings {
		if report.Findings[i].Severity != SeverityWarn {
			firstBlocking = &report.Findings[i]
			break
		}
	}
	report.Passed = firstBlocking == nil
	if firstBlocking != nil {
		report.Remediation = firstBlocking.Remediation
	}
}

const maxLCSWindowLines = 2000

func computeAddedLines(beforeSrc, afterSrc []byte) map[int]bool {
	afterLines := splitDiffLines(afterSrc)
	added := make(map[int]bool)
	if len(afterLines) == 0 {
		return added
	}
	if len(beforeSrc) == 0 {
		for i := range afterLines {
			added[i+1] = true
		}
		return added
	}
	beforeLines := splitDiffLines(beforeSrc)
	prefix := 0
	for prefix < len(beforeLines) && prefix < len(afterLines) && beforeLines[prefix] == afterLines[prefix] {
		prefix++
	}
	bEnd, aEnd := len(beforeLines), len(afterLines)
	for bEnd > prefix && aEnd > prefix && beforeLines[bEnd-1] == afterLines[aEnd-1] {
		bEnd--
		aEnd--
	}
	bSlice, aSlice := beforeLines[prefix:bEnd], afterLines[prefix:aEnd]
	if len(aSlice) == 0 {
		return added
	}
	if len(bSlice) == 0 {
		for i := prefix; i < aEnd; i++ {
			added[i+1] = true
		}
		return added
	}
	if len(bSlice) > maxLCSWindowLines || len(aSlice) > maxLCSWindowLines {
		counts := make(map[string]int, len(bSlice))
		for _, l := range bSlice {
			counts[l]++
		}
		for i, l := range aSlice {
			if counts[l] > 0 {
				counts[l]--
				continue
			}
			added[prefix+i+1] = true
		}
		return added
	}
	return markAddedLinesLCS(bSlice, aSlice, prefix)
}

func markAddedLinesLCS(bSlice, aSlice []string, offset int) map[int]bool {
	m, n := len(bSlice), len(aSlice)
	dp := make([]int, (m+1)*(n+1))
	stride := n + 1
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if bSlice[i] == aSlice[j] {
				dp[i*stride+j] = dp[(i+1)*stride+(j+1)] + 1
			} else if dp[(i+1)*stride+j] >= dp[i*stride+(j+1)] {
				dp[i*stride+j] = dp[(i+1)*stride+j]
			} else {
				dp[i*stride+j] = dp[i*stride+(j+1)]
			}
		}
	}
	added := make(map[int]bool)
	i, j := 0, 0
	for i < m && j < n {
		if bSlice[i] == aSlice[j] {
			i++
			j++
		} else if dp[(i+1)*stride+j] >= dp[i*stride+(j+1)] {
			i++
		} else {
			added[offset+j+1] = true
			j++
		}
	}
	for ; j < n; j++ {
		added[offset+j+1] = true
	}
	return added
}

func splitDiffLines(src []byte) []string {
	if len(src) == 0 {
		return nil
	}
	s := strings.TrimSuffix(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n")
	return strings.Split(s, "\n")
}

func makeProdFinding(kind TestWeakeningKind, severity, file, fn string, line int, msg string) TestWeakeningFinding {
	f := TestWeakeningFinding{Kind: kind, Severity: severity, File: file, Function: fn, Line: line, Message: msg}
	f.Remediation = buildProdDiffRemediation(f)
	return f
}

func buildProdDiffRemediation(f TestWeakeningFinding) *Remediation {
	switch f.Kind {
	case ProdExitCall:
		return &Remediation{
			Violation:       f.Message,
			RuleID:          "test-guard.prod-exit-call",
			AllowedBoundary: fmt.Sprintf("library production code %s must return errors instead of exiting the process", f.File),
			RemediationHint: fmt.Sprintf("Remove the exit call at %s:%d and return an error to the caller instead.", f.File, f.Line),
			NextCmd:         "vrn agent test-guard -worktree",
		}
	case ProdTestEnvCheck:
		return &Remediation{
			Violation:       f.Message,
			RuleID:          "test-guard.prod-test-env-check",
			AllowedBoundary: fmt.Sprintf("production code %s must not branch on test-runner packages or environment", f.File),
			RemediationHint: fmt.Sprintf("Remove the test-runner import or environment check at %s:%d and use explicit dependency injection.", f.File, f.Line),
			NextCmd:         "vrn agent test-guard -worktree",
		}
	case ProdLiteralOverlap:
		return &Remediation{
			Violation:       f.Message,
			RuleID:          "test-guard.prod-literal-overlap",
			AllowedBoundary: fmt.Sprintf("production code %s should implement general logic rather than special-casing test literals", f.File),
			RemediationHint: fmt.Sprintf("Review the conditional literal at %s:%d to confirm it is general domain logic and not a test-specific branch.", f.File, f.Line),
			NextCmd:         "vrn agent test-guard -worktree",
		}
	default:
		return buildTestGuardRemediation(f)
	}
}
