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

var repoTestMarkers = []struct{ file, cmd string }{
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
	if wt := strings.TrimSpace(in.WorktreePath); wt != "" {
		if info, err := os.Stat(wt); err == nil && info.IsDir() {
			for _, m := range repoTestMarkers {
				if _, err := os.Stat(filepath.Join(wt, m.file)); err == nil {
					if m.cmd == "" {
						return goCmd()
					}
					return m.cmd
				}
			}
		}
	}
	if len(in.GoPackages) > 0 {
		return goCmd()
	}
	if cmd := detectTestCmdFromPaths(in.AllowedPaths); cmd != "" {
		return cmd
	}
	return goCmd()
}

func detectTestCmdFromPaths(paths []string) string {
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
				return rule.cmd
			}
		}
	}
	return ""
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
	return testCmd + " && vrn agent arch check -reflexion -strict && vrn agent arch check -erosion -base " + resolvePromptBaseRef(baseRef) + " && vrn agent test-guard -worktree"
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
