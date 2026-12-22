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
	if strings.HasPrefix(testCmd, "go test") {
		return "quiet go test -race, no -v on pass"
	}
	return "quiet project tests"
}

type repoTestMarker struct {
	file string
	cmd  string
}

type matchedTestModule struct {
	dir    string
	marker repoTestMarker
	paths  []string
}

const neutralTestCmdFallback = "git diff --check"

var repoTestMarkers = []repoTestMarker{
	{"go.mod", ""}, {"gradlew", "./gradlew test"}, {"build.gradle", "gradle test"},
	{"build.gradle.kts", "gradle test"}, {"pom.xml", "mvn test"}, {"Package.swift", "swift test"},
	{"Cargo.toml", "cargo test"}, {"pyproject.toml", "pytest"}, {"pytest.ini", "pytest"},
	{"bun.lock", "bun test"}, {"bun.lockb", "bun test"}, {"package.json", "npm test"},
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
		modules := make(map[string]*matchedTestModule)
		for _, raw := range allowedPaths {
			modDir, rel, marker, ok := findClosestManifest(wt, raw)
			if !ok {
				continue
			}
			mod := modules[modDir]
			if mod == nil {
				mod = &matchedTestModule{dir: modDir, marker: marker}
				modules[modDir] = mod
			}
			mod.paths = append(mod.paths, rel)
		}
		if len(modules) > 0 {
			return formatModuleTestCommands(modules, goPackages)
		}
	}
	if marker, ok := detectMarkerInDir(wt, "."); ok {
		if marker.cmd == "" {
			return "go test -race " + strings.Join(resolveGoTestTargets(goPackages, allowedPaths), " ")
		}
		return marker.cmd
	}
	return ""
}

func findClosestManifest(wt, rawPath string) (string, string, repoTestMarker, bool) {
	rel, isDirHint, ok := cleanWorktreeRelPath(rawPath)
	if !ok {
		return "", "", repoTestMarker{}, false
	}
	startDir := rel
	if !isDirHint && rel != "." {
		if info, err := os.Stat(filepath.Join(wt, filepath.FromSlash(rel))); err != nil || !info.IsDir() {
			startDir = path.Dir(rel)
		}
	}
	for dir := startDir; ; {
		if marker, found := detectMarkerInDir(wt, dir); found {
			return dir, rel, marker, true
		}
		if dir == "." || dir == "/" || dir == "" {
			return "", "", repoTestMarker{}, false
		}
		next := path.Dir(dir)
		if next == dir {
			return "", "", repoTestMarker{}, false
		}
		dir = next
	}
}

func detectMarkerInDir(wt, dir string) (repoTestMarker, bool) {
	base := wt
	if dir != "." && dir != "" {
		base = filepath.Join(wt, filepath.FromSlash(dir))
	}
	for _, m := range repoTestMarkers {
		if info, err := os.Stat(filepath.Join(base, m.file)); err == nil && !info.IsDir() {
			return m, true
		}
	}
	return repoTestMarker{}, false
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

func formatModuleTestCommands(modules map[string]*matchedTestModule, goPackages []string) string {
	dirs := make([]string, 0, len(modules))
	for dir := range modules {
		dirs = append(dirs, dir)
	}
	slices.SortFunc(dirs, func(a, b string) int {
		if a == "." && b != "." {
			return -1
		}
		if b == "." && a != "." {
			return 1
		}
		return strings.Compare(a, b)
	})

	multi := len(dirs) > 1
	seen := make(map[string]struct{}, len(dirs))
	cmds := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		mod := modules[dir]
		baseCmd := mod.marker.cmd
		if baseCmd == "" {
			modGoPkgs := filterGoPackagesForModule(goPackages, dir, dirs)
			modPaths := rebasePathsForModule(mod.paths, dir)
			baseCmd = "go test -race " + strings.Join(resolveGoTestTargets(modGoPkgs, modPaths), " ")
		}
		cmd := baseCmd
		if dir != "." {
			cmd = formatSubdirTestCmd(dir, baseCmd, multi)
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
	order := []struct {
		cmd     string
		matches func(string) bool
	}{
		{"", func(p string) bool { return strings.HasSuffix(p, ".go") || path.Base(p) == "go.mod" }},
		{"./gradlew test", func(p string) bool {
			return strings.HasSuffix(p, ".java") || strings.HasSuffix(p, ".kt") || strings.HasSuffix(p, ".kts") || strings.Contains(p, "gradle")
		}},
		{"mvn test", func(p string) bool { return path.Base(p) == "pom.xml" }},
		{"swift test", func(p string) bool { return strings.HasSuffix(p, ".swift") || path.Base(p) == "package.swift" }},
		{"pytest", func(p string) bool { return strings.HasSuffix(p, ".py") || path.Base(p) == "pyproject.toml" }},
		{"cargo test", func(p string) bool { return strings.HasSuffix(p, ".rs") || path.Base(p) == "cargo.toml" }},
		{"bun test", func(p string) bool {
			return strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".tsx") || strings.HasSuffix(p, ".js") || strings.HasSuffix(p, ".jsx") || path.Base(p) == "package.json"
		}},
	}
	for _, rule := range order {
		for _, raw := range paths {
			if rule.matches(strings.ToLower(sanitizeInline(raw))) {
				if rule.cmd == "" {
					return goCmd(), true
				}
				return rule.cmd, true
			}
		}
	}
	return "", false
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

func formatLocalVerifyChainCmd(testCmd, baseRef string) string {
	chained := testCmd
	if strings.HasPrefix(chained, "cd ") {
		chained = "(" + chained + ")"
	}
	return chained + " && vrn agent arch check -reflexion -strict && vrn agent arch check -erosion -base " + resolvePromptBaseRef(baseRef) + " && vrn agent test-guard -worktree"
}

func formatEvaluateScenarioCmd(taskKey, partKey string, requiredChecks []string, testCmd string) string {
	checks := sanitizeSlice(requiredChecks)
	if len(checks) == 0 {
		checks = []string{fmt.Sprintf("%s %s verification", taskKey, partKey)}
	}
	if len(checks) == 1 {
		return fmt.Sprintf("EV=$(vrn agent evaluate -ref HEAD -scenario %s -cmd %s | jq -c '[.scenario_evidence]')",
			shellSingleQuote(checks[0]), shellSingleQuote(testCmd))
	}
	parts := make([]string, 0, len(checks))
	for _, chk := range checks {
		parts = append(parts, fmt.Sprintf("vrn agent evaluate -ref HEAD -scenario %s -cmd %s",
			shellSingleQuote(chk), shellSingleQuote(testCmd)))
	}
	return fmt.Sprintf("EV=$({ %s; } | jq -sc '[.[].scenario_evidence]')", strings.Join(parts, "; "))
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

func formatSubmitWithEvidenceCmd(taskKey, partKey string, runID, deskRev int64) string {
	revArg := "<REV>"
	if deskRev > 0 {
		revArg = fmt.Sprintf("%d", deskRev)
	}
	if runID > 0 {
		return fmt.Sprintf(`printf '%%s' "$EV" | vrn agent submit %s -rev %s -part %s -run %d -sha "$(git rev-parse HEAD)" -evidence - -body <SUMMARY>`, taskKey, revArg, partKey, runID)
	}
	return fmt.Sprintf(`printf '%%s' "$EV" | vrn agent submit %s -rev %s -part %s -sha "$(git rev-parse HEAD)" -evidence - -body <SUMMARY>`, taskKey, revArg, partKey)
}

func shellSingleQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
