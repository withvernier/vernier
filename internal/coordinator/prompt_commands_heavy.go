package coordinator

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	heavyGoPackageTestFileThreshold      = 15
	heavyGoTargetedTimeout               = "120s"
	heavyGoFullTimeout                   = "180s"
	maxTargetedASTTestTerms              = 20
	defaultPromptEvaluateTimeout         = "5m"
	defaultPromptEvaluateTimeoutDuration = 5 * time.Minute
	promptEvaluateTimeoutHeadroom        = 30 * time.Second
	maxPromptEvaluateTimeout             = 1 * time.Hour
)

var goTestFlagsWithValue = map[string]struct{}{
	"-bench": {}, "-benchtime": {}, "-blockprofile": {}, "-blockprofilerate": {},
	"-count": {}, "-covermode": {}, "-coverpkg": {}, "-coverprofile": {},
	"-cpu": {}, "-cpuprofile": {}, "-exec": {}, "-fuzz": {}, "-fuzzminimizetime": {},
	"-fuzztime": {}, "-gcflags": {}, "-ldflags": {}, "-list": {}, "-memprofile": {},
	"-memprofilerate": {}, "-mutexprofile": {}, "-mutexprofilefraction": {},
	"-o": {}, "-outputdir": {}, "-p": {}, "-parallel": {}, "-run": {},
	"-shuffle": {}, "-skip": {}, "-tags": {}, "-timeout": {}, "-trace": {},
}

var goAcronymTokens = map[string]string{
	"acp": "ACP", "api": "API", "cli": "CLI", "db": "DB", "http": "HTTP",
	"id": "ID", "json": "JSON", "mcp": "MCP", "rag": "RAG", "rpc": "RPC",
	"sql": "SQL", "sse": "SSE", "ui": "UI", "url": "URL",
}

func countGoTestFiles(worktreePath, pkgRel string) int {
	wt := strings.TrimSpace(worktreePath)
	if wt == "" {
		return 0
	}
	dir := wt
	if rel := strings.TrimPrefix(strings.TrimSpace(pkgRel), "./"); rel != "" && rel != "." {
		dir = filepath.Join(wt, filepath.FromSlash(rel))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	count := 0
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), "_test.go") {
			count++
		}
	}
	return count
}

func splitLeadingGoTestSegment(testCmd string) (string, string, bool) {
	trimmed := strings.TrimSpace(testCmd)
	if trimmed != "go test" && !strings.HasPrefix(trimmed, "go test ") {
		return "", "", false
	}
	goSeg, rest := trimmed, ""
	if idx := strings.Index(trimmed, " && "); idx >= 0 {
		goSeg, rest = strings.TrimSpace(trimmed[:idx]), trimmed[idx:]
	}
	return goSeg, rest, !strings.ContainsAny(goSeg, ";|")
}

func extractGoTestPackages(goSeg string) []string {
	fields := strings.Fields(goSeg)
	if len(fields) < 2 || fields[0] != "go" || fields[1] != "test" {
		return nil
	}
	var pkgs []string
	for i := 2; i < len(fields); i++ {
		tok := fields[i]
		if tok == "--" {
			break
		}
		if strings.HasPrefix(tok, "-") {
			if _, takesVal := goTestFlagsWithValue[tok]; !strings.Contains(tok, "=") && takesVal {
				i++
			}
			continue
		}
		pkgs = append(pkgs, tok)
	}
	if len(pkgs) == 0 {
		return []string{"."}
	}
	return pkgs
}

func isHeavyGoTestCmd(worktreePath, testCmd string) bool {
	wt := strings.TrimSpace(worktreePath)
	if info, err := os.Stat(wt); wt == "" || err != nil || !info.IsDir() {
		return false
	}
	goSeg, _, ok := splitLeadingGoTestSegment(testCmd)
	if !ok {
		return false
	}
	for _, pkg := range extractGoTestPackages(goSeg) {
		if pkg == "./..." || countGoTestFiles(wt, strings.TrimSuffix(pkg, "/...")) >= heavyGoPackageTestFileThreshold {
			return true
		}
	}
	return false
}

func optimizeHeavyGoCommands(in PromptInput, testCmd string) (string, string) {
	if strings.TrimSpace(in.TestCmd) != "" {
		return testCmd, testCmd
	}
	reqEvalCmd := resolveRequiredChecksEvalCmd(in.RequiredChecks)
	if !isHeavyGoTestCmd(in.WorktreePath, testCmd) {
		if reqEvalCmd != "" {
			return testCmd, reqEvalCmd
		}
		return testCmd, testCmd
	}
	goSeg, rest, ok := splitLeadingGoTestSegment(testCmd)
	pkgs := extractGoTestPackages(goSeg)
	if !ok || len(pkgs) == 0 {
		if reqEvalCmd != "" {
			return testCmd, reqEvalCmd
		}
		return testCmd, testCmd
	}
	pkgArgs := strings.Join(pkgs, " ")
	localCmd := "go vet " + pkgArgs
	if reqEvalCmd != "" {
		return localCmd + rest, reqEvalCmd
	}
	if testFiles, isolated := collectFeatureIsolatedGoTestFiles(pkgs, in.AllowedPaths); isolated {
		if pattern := deriveHeavyGoTestRunPattern(in.WorktreePath, testFiles); pattern != "" {
			return localCmd + rest, fmt.Sprintf("go vet %s && go test -race -timeout %s -run '%s' %s",
				pkgArgs, heavyGoTargetedTimeout, pattern, pkgArgs) + rest
		}
	}
	return localCmd + rest, fmt.Sprintf("go test -race -timeout %s %s", heavyGoFullTimeout, pkgArgs) + rest
}

func resolveRequiredChecksEvalCmd(requiredChecks []string) string {
	var cmds []string
	seen := make(map[string]struct{}, len(requiredChecks))
	for _, raw := range requiredChecks {
		cmd := normalizeRequiredCheckCmd(raw)
		if !isExecutableRequiredCheck(cmd) {
			continue
		}
		if _, dup := seen[cmd]; dup {
			continue
		}
		seen[cmd] = struct{}{}
		cmds = append(cmds, cmd)
	}
	if len(cmds) == 0 {
		return ""
	}
	if len(cmds) == 1 {
		return cmds[0]
	}
	for i, cmd := range cmds {
		if strings.HasPrefix(cmd, "cd ") {
			cmds[i] = "(" + cmd + ")"
		}
	}
	return strings.Join(cmds, " && ")
}

func normalizeRequiredCheckCmd(raw string) string {
	s := sanitizeInline(raw)
	if len(s) >= 2 && strings.HasPrefix(s, "`") && strings.HasSuffix(s, "`") && strings.Count(s, "`") == 2 {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

func isExecutableRequiredCheck(cmd string) bool {
	if cmd == "" || strings.Contains(cmd, "vrn agent evaluate") {
		return false
	}
	check := strings.TrimSpace(cmd)
	if strings.HasPrefix(check, "(") && strings.HasSuffix(check, ")") {
		check = strings.TrimSpace(check[1 : len(check)-1])
	}
	if strings.HasPrefix(check, "cd ") {
		idx := strings.Index(check, " && ")
		if idx < 0 {
			return false
		}
		check = strings.TrimSpace(check[idx+len(" && "):])
	}
	return hasKnownCheckCmdPrefix(check)
}

func hasKnownCheckCmdPrefix(cmd string) bool {
	for _, exact := range []string{
		"go test", "go vet", "bun test", "npm test",
		"pytest", "cargo test", "swift test",
		"./gradlew test", "gradle test", "mvn test",
	} {
		if cmd == exact || strings.HasPrefix(cmd, exact+" ") {
			return true
		}
	}
	for _, prefix := range []string{
		"make ", "bun run ", "npm run ", "./gradlew ", "gradle ", "mvn ", "vrn ", "./node_modules/.bin/",
	} {
		if strings.HasPrefix(cmd, prefix) {
			return true
		}
	}
	return false
}

func resolvePromptEvaluateTimeout(testCmd string) string {
	cmdTimeout := extractMaxPromptCmdTimeout(testCmd)
	if cmdTimeout <= defaultPromptEvaluateTimeoutDuration {
		return defaultPromptEvaluateTimeout
	}
	extended := min(cmdTimeout+promptEvaluateTimeoutHeadroom, maxPromptEvaluateTimeout)
	if extended%time.Minute == 0 {
		return fmt.Sprintf("%dm", extended/time.Minute)
	}
	return extended.String()
}

func extractMaxPromptCmdTimeout(cmd string) time.Duration {
	var best time.Duration
	fields := strings.Fields(cmd)
	for i := 0; i < len(fields); i++ {
		tok := strings.Trim(fields[i], `"'`+";&|()")
		switch {
		case tok == "-timeout" || tok == "--timeout":
			if i+1 < len(fields) {
				if d, ok := parsePromptTimeoutToken(fields[i+1]); ok {
					best = max(best, d)
					i++
				}
			}
		case strings.HasPrefix(tok, "-timeout="):
			if d, ok := parsePromptTimeoutToken(strings.TrimPrefix(tok, "-timeout=")); ok {
				best = max(best, d)
			}
		case strings.HasPrefix(tok, "--timeout="):
			if d, ok := parsePromptTimeoutToken(strings.TrimPrefix(tok, "--timeout=")); ok {
				best = max(best, d)
			}
		}
	}
	return best
}

func parsePromptTimeoutToken(raw string) (time.Duration, bool) {
	cleaned := strings.TrimLeft(raw, `"'(`)
	if idx := strings.IndexAny(cleaned, `"'`+";&|)"); idx >= 0 {
		cleaned = cleaned[:idx]
	}
	if cleaned == "" {
		return 0, false
	}
	d, err := time.ParseDuration(cleaned)
	if err != nil || d <= 0 {
		return 0, false
	}
	return d, true
}

func normalizeGoPkgDir(pkg string) string {
	clean := path.Clean(strings.ReplaceAll(strings.TrimSpace(pkg), "\\", "/"))
	if clean == "." || clean == "/" || clean == "" {
		return "."
	}
	return "./" + strings.TrimPrefix(clean, "./")
}

func isSharedCoreHubPath(cleanRel string) bool {
	lower := strings.ToLower(cleanRel)
	switch path.Base(lower) {
	case "db.go", "http.go", "api.go", "main.go", "go.mod", "go.sum":
		return true
	}
	return slices.ContainsFunc(strings.Split(lower, "/"), func(seg string) bool {
		return seg == "migrations" || seg == "sql"
	})
}

func collectFeatureIsolatedGoTestFiles(pkgs, allowedPaths []string) ([]string, bool) {
	if len(allowedPaths) == 0 {
		return nil, false
	}
	pkgSet := make(map[string]struct{}, len(pkgs))
	for _, pkg := range pkgs {
		if pkg == "./..." || strings.HasSuffix(pkg, "/...") {
			return nil, false
		}
		pkgSet[normalizeGoPkgDir(pkg)] = struct{}{}
	}
	prodStems := make(map[string]map[string]struct{}, len(pkgSet))
	testStems := make(map[string]map[string]struct{}, len(pkgSet))
	var testFiles []string
	for _, raw := range allowedPaths {
		clean, isDirHint, valid := cleanWorktreeRelPath(raw)
		if !valid {
			continue
		}
		if isSharedCoreHubPath(clean) {
			return nil, false
		}
		if isDirHint {
			if _, targeted := pkgSet[normalizeGoPkgDir(clean)]; targeted {
				return nil, false
			}
			continue
		}
		pkgDir := normalizeGoPkgDir(path.Dir(clean))
		if _, targeted := pkgSet[pkgDir]; !targeted {
			continue
		}
		if !strings.HasSuffix(clean, ".go") {
			return nil, false
		}
		if stem, isTest := strings.CutSuffix(path.Base(clean), "_test.go"); isTest {
			addStem(testStems, pkgDir, stem)
			testFiles = append(testFiles, clean)
		} else {
			addStem(prodStems, pkgDir, strings.TrimSuffix(path.Base(clean), ".go"))
		}
	}
	for pkgDir := range pkgSet {
		if len(testStems[pkgDir]) == 0 {
			return nil, false
		}
		for stem := range prodStems[pkgDir] {
			if _, matched := testStems[pkgDir][stem]; !matched {
				return nil, false
			}
		}
	}
	slices.Sort(testFiles)
	testFiles = slices.Compact(testFiles)
	return testFiles, len(testFiles) > 0
}

func addStem(m map[string]map[string]struct{}, pkgDir, stem string) {
	if m[pkgDir] == nil {
		m[pkgDir] = make(map[string]struct{})
	}
	m[pkgDir][stem] = struct{}{}
}

func deriveHeavyGoTestRunPattern(worktreePath string, testFileRels []string) string {
	var stemPrefixes, astNames []string
	for _, rel := range testFileRels {
		if pascal := snakeToPascal(strings.TrimSuffix(path.Base(rel), "_test.go")); pascal != "" {
			stemPrefixes = append(stemPrefixes, "Test"+pascal)
		}
		astNames = append(astNames, extractGoTestFuncNames(filepath.Join(worktreePath, filepath.FromSlash(rel)))...)
	}
	slices.Sort(stemPrefixes)
	stemPrefixes = slices.Compact(stemPrefixes)
	slices.Sort(astNames)
	astNames = slices.Compact(astNames)

	terms := append([]string(nil), stemPrefixes...)
	for _, name := range astNames {
		if !slices.ContainsFunc(stemPrefixes, func(p string) bool { return strings.HasPrefix(name, p) }) {
			terms = append(terms, name)
		}
	}
	if len(terms) == 0 || len(terms) > maxTargetedASTTestTerms {
		return ""
	}
	return strings.Join(terms, "|")
}

func extractGoTestFuncNames(absPath string) []string {
	file, err := parser.ParseFile(token.NewFileSet(), absPath, nil, 0)
	if err != nil {
		return nil
	}
	var names []string
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name == nil || fn.Type == nil || fn.Type.Params == nil || len(fn.Type.Params.List) != 1 {
			continue
		}
		name := fn.Name.Name
		if name == "TestMain" || !strings.HasPrefix(name, "Test") || len(name) <= len("Test") {
			continue
		}
		if r, _ := utf8.DecodeRuneInString(name[len("Test"):]); !unicode.IsLower(r) {
			names = append(names, name)
		}
	}
	return names
}

func snakeToPascal(s string) string {
	var b strings.Builder
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		lower := strings.ToLower(part)
		if acr, ok := goAcronymTokens[lower]; ok {
			b.WriteString(acr)
			continue
		}
		runes := []rune(lower)
		runes[0] = unicode.ToUpper(runes[0])
		b.WriteString(string(runes))
	}
	return b.String()
}
