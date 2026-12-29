package coordinator

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

func resolvePromptBaseRef(baseRef string) string {
	if clean := sanitizeInline(baseRef); clean != "" {
		return clean
	}
	return "main"
}

func testCmdStyleHint(testCmd string) string {
	if strings.HasPrefix(testCmd, "go vet") {
		return "fast local vet; heavy go test runs once in evaluate"
	}
	if strings.HasPrefix(testCmd, "go test") {
		return "quiet go test -race, no -v on pass"
	}
	return "quiet project tests"
}

type repoTestMarker struct {
	file string
	cmd  string
	kind string
}

type moduleKey struct {
	dir string
	cmd string
}

type matchedTestModule struct {
	dir    string
	marker repoTestMarker
	order  int
	paths  []string
}

type pathTestRule struct {
	cmd     string
	kind    string
	order   int
	matches func(string) bool
}

const neutralTestCmdFallback = "git diff --check"

var repoTestMarkers = []repoTestMarker{
	{"go.mod", "", "go"},
	{"gradlew", "./gradlew test", "jvm"},
	{"build.gradle", "gradle test", "jvm"},
	{"build.gradle.kts", "gradle test", "jvm"},
	{"pom.xml", "mvn test", "jvm"},
	{"Package.swift", "swift test", "swift"},
	{"Cargo.toml", "cargo test", "rust"},
	{"pyproject.toml", "pytest", "python"},
	{"pytest.ini", "pytest", "python"},
	{"bun.lock", "bun test", "js"},
	{"bun.lockb", "bun test", "js"},
	{"package.json", "npm test", "js"},
}

var pathTestRules = []pathTestRule{
	{"", "go", 0, func(p string) bool {
		base := path.Base(p)
		return strings.HasSuffix(p, ".go") || base == "go.mod" || base == "go.sum"
	}},
	{"./gradlew test", "jvm", 1, func(p string) bool {
		return strings.HasSuffix(p, ".java") || strings.HasSuffix(p, ".kt") || strings.HasSuffix(p, ".kts") || isGradleFile(p)
	}},
	{"mvn test", "jvm", 4, func(p string) bool { return path.Base(p) == "pom.xml" }},
	{"swift test", "swift", 5, func(p string) bool { return strings.HasSuffix(p, ".swift") || path.Base(p) == "package.swift" }},
	{"cargo test", "rust", 6, func(p string) bool {
		base := path.Base(p)
		return strings.HasSuffix(p, ".rs") || base == "cargo.toml" || base == "cargo.lock"
	}},
	{"pytest", "python", 7, func(p string) bool {
		base := path.Base(p)
		return strings.HasSuffix(p, ".py") || base == "pyproject.toml" || base == "pytest.ini"
	}},
	{"bun test", "js", 9, func(p string) bool {
		base := path.Base(p)
		return strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".tsx") || strings.HasSuffix(p, ".mts") || strings.HasSuffix(p, ".cts") ||
			strings.HasSuffix(p, ".js") || strings.HasSuffix(p, ".jsx") || strings.HasSuffix(p, ".mjs") || strings.HasSuffix(p, ".cjs") ||
			base == "package.json" || base == "bun.lock" || base == "bun.lockb"
	}},
}

func resolveProjectTestCmd(in PromptInput) string {
	if explicit := sanitizeInline(in.TestCmd); explicit != "" {
		return explicit
	}
	goCmd := func() string { return "go test -race " + strings.Join(resolveGoTestTargets(in.GoPackages, in.AllowedPaths), " ") }
	wt := strings.TrimSpace(in.WorktreePath)
	hasWorktreeDir := false
	if wt != "" {
		if info, err := os.Stat(wt); err == nil && info.IsDir() {
			hasWorktreeDir = true
			if cmd := resolveWorktreeTestCmd(wt, in.AllowedPaths, in.GoPackages); cmd != "" {
				return cmd
			}
		}
	}
	if len(in.GoPackages) > 0 {
		return goCmd()
	}
	if cmd, ok := detectTestCmdFromPaths(in.AllowedPaths, goCmd); ok {
		return cmd
	}
	if hasWorktreeDir || len(in.AllowedPaths) > 0 {
		return neutralTestCmdFallback
	}
	return goCmd()
}

func resolveWorktreeTestCmd(wt string, allowedPaths, goPackages []string) string {
	if len(allowedPaths) > 0 {
		modules := make(map[moduleKey]*matchedTestModule)
		var unmatched []string
		for _, raw := range allowedPaths {
			modDir, rel, marker, order, ok := findClosestManifest(wt, raw)
			if !ok {
				if clean, _, valid := cleanWorktreeRelPath(raw); valid {
					unmatched = append(unmatched, clean)
				}
				continue
			}
			key := moduleKey{dir: modDir, cmd: marker.cmd}
			mod := modules[key]
			if mod == nil {
				mod = &matchedTestModule{dir: modDir, marker: marker, order: order}
				modules[key] = mod
			}
			mod.paths = append(mod.paths, rel)
		}
		appendUnmatchedPathModules(modules, unmatched)
		if len(modules) > 0 {
			return formatModuleTestCommands(modules, goPackages)
		}
	}
	if marker, _, ok := detectMarkerInDir(wt, ".", ""); ok {
		if marker.cmd == "" {
			return "go test -race " + strings.Join(resolveGoTestTargets(goPackages, allowedPaths), " ")
		}
		return marker.cmd
	}
	return ""
}

func appendUnmatchedPathModules(modules map[moduleKey]*matchedTestModule, unmatched []string) {
	for _, rel := range unmatched {
		rule, ok := matchPathTestRule(rel)
		if !ok {
			continue
		}
		key := moduleKey{dir: ".", cmd: rule.cmd}
		mod := modules[key]
		if mod == nil {
			mod = &matchedTestModule{
				dir:    ".",
				marker: repoTestMarker{cmd: rule.cmd, kind: rule.kind},
				order:  rule.order,
			}
			modules[key] = mod
		}
		mod.paths = append(mod.paths, rel)
	}
}

func findClosestManifest(wt, rawPath string) (string, string, repoTestMarker, int, bool) {
	rel, isDirHint, ok := cleanWorktreeRelPath(rawPath)
	if !ok {
		return "", "", repoTestMarker{}, -1, false
	}
	startDir := rel
	isDir := isDirHint || rel == "."
	if !isDir {
		if info, err := os.Stat(filepath.Join(wt, filepath.FromSlash(rel))); err == nil && info.IsDir() {
			isDir = true
		} else {
			startDir = path.Dir(rel)
		}
	}
	kind := ""
	if !isDir {
		kind = detectPathKind(rel)
	}
	for dir := startDir; ; {
		if marker, order, found := detectMarkerInDir(wt, dir, kind); found {
			return dir, rel, marker, order, true
		}
		if dir == "." || dir == "/" || dir == "" {
			return "", "", repoTestMarker{}, -1, false
		}
		next := path.Dir(dir)
		if next == dir {
			return "", "", repoTestMarker{}, -1, false
		}
		dir = next
	}
}

func detectMarkerInDir(wt, dir, kind string) (repoTestMarker, int, bool) {
	base := wt
	if dir != "." && dir != "" {
		base = filepath.Join(wt, filepath.FromSlash(dir))
	}
	for i, m := range repoTestMarkers {
		if kind != "" && m.kind != kind {
			continue
		}
		if info, err := os.Stat(filepath.Join(base, m.file)); err == nil && !info.IsDir() {
			return m, i, true
		}
	}
	return repoTestMarker{}, -1, false
}

func isGradleFile(p string) bool {
	if strings.HasSuffix(p, "/") {
		return false
	}
	base := path.Base(p)
	if strings.HasSuffix(base, ".gradle") || strings.HasSuffix(base, ".gradle.kts") {
		return true
	}
	switch base {
	case "build.gradle", "build.gradle.kts",
		"settings.gradle", "settings.gradle.kts",
		"gradlew", "gradlew.bat",
		"gradle.properties", "gradle-wrapper.properties", "gradle-wrapper.jar":
		return true
	default:
		return false
	}
}

func matchPathTestRule(cleanPath string) (pathTestRule, bool) {
	p := strings.ToLower(cleanPath)
	for _, rule := range pathTestRules {
		if rule.matches(p) {
			return rule, true
		}
	}
	return pathTestRule{}, false
}

func detectPathKind(cleanPath string) string {
	if rule, ok := matchPathTestRule(cleanPath); ok {
		return rule.kind
	}
	return ""
}

func cleanWorktreeRelPath(raw string) (string, bool, bool) {
	trimmed := strings.ReplaceAll(sanitizeInline(raw), "\\", "/")
	if trimmed == "" {
		return "", false, false
	}
	isDirHint := strings.HasSuffix(trimmed, "/")
	clean := path.Clean(trimmed)
	if clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return "", false, false
	}
	return clean, isDirHint, true
}

func formatModuleTestCommands(modules map[moduleKey]*matchedTestModule, goPackages []string) string {
	mods := make([]*matchedTestModule, 0, len(modules))
	goModDirs := make([]string, 0, len(modules))
	for _, mod := range modules {
		mods = append(mods, mod)
		if mod.marker.cmd == "" {
			goModDirs = append(goModDirs, mod.dir)
		}
	}
	slices.SortFunc(mods, func(a, b *matchedTestModule) int {
		if a.dir != b.dir {
			if a.dir == "." {
				return -1
			}
			if b.dir == "." {
				return 1
			}
			return strings.Compare(a.dir, b.dir)
		}
		if a.order != b.order {
			return a.order - b.order
		}
		return strings.Compare(a.marker.cmd, b.marker.cmd)
	})

	multi := len(mods) > 1
	seen := make(map[string]struct{}, len(mods))
	cmds := make([]string, 0, len(mods))
	for _, mod := range mods {
		baseCmd := mod.marker.cmd
		if baseCmd == "" {
			modGoPkgs := filterGoPackagesForModule(goPackages, mod.dir, goModDirs)
			modPaths := rebasePathsForModule(mod.paths, mod.dir)
			baseCmd = "go test -race " + strings.Join(resolveGoTestTargets(modGoPkgs, modPaths), " ")
		}
		cmd := baseCmd
		if mod.dir != "." {
			cmd = formatSubdirTestCmd(mod.dir, baseCmd, multi)
		}
		if _, dup := seen[cmd]; dup {
			continue
		}
		seen[cmd] = struct{}{}
		cmds = append(cmds, cmd)
	}
	return strings.Join(cmds, " && ")
}

func filterGoPackagesForModule(goPackages []string, modDir string, allDirs []string) []string {
	if len(goPackages) == 0 {
		return nil
	}
	var out []string
	for _, raw := range goPackages {
		pkg := sanitizeInline(raw)
		if pkg == "" {
			continue
		}
		rel := strings.TrimPrefix(pkg, "./")
		if modDir == "." {
			if isUnderDeeperSubdir(rel, ".", allDirs) {
				continue
			}
			out = append(out, pkg)
			continue
		}
		if isUnderDeeperSubdir(rel, modDir, allDirs) {
			continue
		}
		if rel == modDir {
			out = append(out, ".")
		} else if strings.HasPrefix(rel, modDir+"/") {
			out = append(out, "./"+strings.TrimPrefix(rel, modDir+"/"))
		}
	}
	return out
}

func isUnderDeeperSubdir(rel, modDir string, dirs []string) bool {
	for _, d := range dirs {
		if d == "." || d == modDir {
			continue
		}
		if modDir != "." && !strings.HasPrefix(d, modDir+"/") {
			continue
		}
		if rel == d || strings.HasPrefix(rel, d+"/") {
			return true
		}
	}
	return false
}

func rebasePathsForModule(paths []string, modDir string) []string {
	if modDir == "." {
		return paths
	}
	prefix := modDir + "/"
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if strings.HasPrefix(p, prefix) {
			out = append(out, strings.TrimPrefix(p, prefix))
		} else if p != modDir {
			out = append(out, p)
		}
	}
	return out
}

func formatSubdirTestCmd(dir, baseCmd string, subshell bool) string {
	cdTarget := dir
	if !isSimpleShellToken(dir) {
		cdTarget = shellSingleQuote(dir)
	}
	cmd := "cd " + cdTarget + " && " + baseCmd
	if subshell {
		return "(" + cmd + ")"
	}
	return cmd
}

func isSimpleShellToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '.', '_', '/', '-', '+', '@':
		default:
			return false
		}
	}
	return true
}

func detectTestCmdFromPaths(paths []string, goCmd func() string) (string, bool) {
	matched := make(map[int]string)
	for _, raw := range paths {
		clean := strings.ReplaceAll(sanitizeInline(raw), "\\", "/")
		if clean == "" {
			continue
		}
		rule, ok := matchPathTestRule(clean)
		if !ok {
			continue
		}
		if _, exists := matched[rule.order]; exists {
			continue
		}
		if rule.cmd == "" {
			matched[rule.order] = goCmd()
		} else {
			matched[rule.order] = rule.cmd
		}
	}
	if len(matched) == 0 {
		return "", false
	}
	orders := make([]int, 0, len(matched))
	for ord := range matched {
		orders = append(orders, ord)
	}
	slices.Sort(orders)
	cmds := make([]string, 0, len(orders))
	for _, ord := range orders {
		cmds = append(cmds, matched[ord])
	}
	return strings.Join(cmds, " && "), true
}

func resolveGoTestTargets(explicit, allowedPaths []string) []string {
	seen, out := make(map[string]struct{}), []string(nil)
	add := func(pkg string) {
		if pkg = sanitizeInline(pkg); pkg != "" {
			if _, ok := seen[pkg]; !ok {
				seen[pkg] = struct{}{}
				out = append(out, pkg)
			}
		}
	}
	for _, pkg := range explicit {
		add(pkg)
	}
	if len(out) > 0 {
		return out
	}
	for _, raw := range allowedPaths {
		if clean := sanitizeInline(raw); strings.HasSuffix(clean, ".go") {
			if dir := path.Dir(strings.ReplaceAll(clean, "\\", "/")); dir == "." || dir == "/" || dir == "" {
				add(".")
			} else {
				add("./" + strings.TrimPrefix(dir, "./"))
			}
		}
	}
	if len(out) == 0 {
		return []string{"./..."}
	}
	slices.Sort(out)
	return out
}

func shouldIncludeReflexionCheck(worktreePath string) bool {
	wt := strings.TrimSpace(worktreePath)
	if wt == "" {
		return true
	}
	info, err := os.Stat(wt)
	if err != nil || !info.IsDir() {
		return true
	}
	openSpecInfo, err := os.Stat(filepath.Join(wt, "openspec"))
	return err == nil && openSpecInfo.IsDir()
}

func formatLocalVerifyChainCmd(testCmd, baseRef, worktreePath string) string {
	chained := testCmd
	if strings.HasPrefix(chained, "cd ") {
		chained = "(" + chained + ")"
	}
	parts := []string{chained}
	if shouldIncludeReflexionCheck(worktreePath) {
		parts = append(parts, "vrn agent arch check -reflexion -strict")
	}
	parts = append(parts,
		"vrn agent arch check -erosion -base "+resolvePromptBaseRef(baseRef),
		"vrn agent test-guard -worktree",
	)
	return strings.Join(parts, " && ")
}

func formatEvaluateScenarioCmd(taskKey, partKey string, requiredChecks []string, testCmd string) string {
	raw := sanitizeSlice(requiredChecks)
	checks := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, chk := range raw {
		if _, dup := seen[chk]; dup {
			continue
		}
		seen[chk] = struct{}{}
		checks = append(checks, chk)
	}
	if len(checks) == 0 {
		checks = []string{fmt.Sprintf("%s %s verification", taskKey, partKey)}
	}
	timeout := resolvePromptEvaluateTimeout(testCmd)
	if len(checks) == 1 {
		return fmt.Sprintf("EV=$(vrn agent evaluate -ref HEAD -timeout %s -scenario %s -cmd %s | jq -c '[.scenario_evidence]')",
			timeout, shellSingleQuote(checks[0]), shellSingleQuote(testCmd))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "EV=$(vrn agent evaluate -ref HEAD -timeout %s", timeout)
	for _, chk := range checks {
		fmt.Fprintf(&b, " -scenario %s", shellSingleQuote(chk))
	}
	fmt.Fprintf(&b, " -cmd %s | jq -c '.evidence')", shellSingleQuote(testCmd))
	return b.String()
}

func formatBatchCheckWriteCmd(taskKey, partKey string, runID int64, allowedPaths []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "vrn agent check-write %s", taskKey)
	if runID > 0 {
		fmt.Fprintf(&b, " -run %d", runID)
	}
	fmt.Fprintf(&b, " -part %s", partKey)
	added := 0
	for _, p := range allowedPaths {
		if clean := sanitizeInline(p); clean != "" {
			fmt.Fprintf(&b, " -path %s", clean)
			added++
		}
	}
	if added == 0 {
		b.WriteString(" -path <PATH1> -path <PATH2>")
	}
	return b.String()
}

func formatSubmitWithEvidenceCmd(taskKey, partKey string, runID, _ int64) string {
	runArg := ""
	if runID > 0 {
		runArg = fmt.Sprintf(" -run %d", runID)
	}
	refreshRev := fmt.Sprintf(`NEXT=$(vrn agent next %s) && `+
		`REV=$(printf '%%s' "$NEXT" | jq -er '.rev | select(type == "number" and . > 0)')`, taskKey)
	submit := fmt.Sprintf(`printf '%%s' "$EV" | vrn agent submit %s -rev "$REV" -part %s%s `+
		`-sha "$(git rev-parse HEAD)" -evidence - -body <SUMMARY>`, taskKey, partKey, runArg)
	return refreshRev + " && " + submit
}

func shellSingleQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
