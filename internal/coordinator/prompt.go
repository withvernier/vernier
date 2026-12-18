package coordinator

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

const (
	// MaxDispatchPromptBytes caps rendered prompt size to keep stdin delivery bounded.
	MaxDispatchPromptBytes = 32 * 1024
	maxExtraContextRunes   = 4000
	maxCriterionRunes      = 2000
	maxDiffCommentsInPrompt = 20
	defaultMaxFileLines    = 600
	defaultMaxFuncLines    = 120
)

// FileLineBudget reports the current line count of an allowed file against erosion limits.
type FileLineBudget struct {
	Path    string
	Lines   int
	New     bool
	MaxFile int
	MaxFunc int
}

// DiffCommentContext carries an inline review remark attached to a returned part.
type DiffCommentContext struct {
	FilePath   string
	LineNumber int
	CommitSHA  string
	Body       string
	Author     string
}

// ComponentBoundary summarizes an owning C4 component and its allowed outgoing dependencies.
type ComponentBoundary struct {
	ID              string
	Name            string
	Container       string
	MatchedPaths    []string
	AllowedOutgoing []string
}

// PromptInput carries structured task metadata used to build a safe dispatch prompt.
type PromptInput struct {
	TaskKey        string
	TaskTitle      string
	PartKey        string
	PlanVersion    int64
	WorkRunID      int64
	DeskRev        int64
	Holder         string
	Branch         string
	BaseRef        string
	WorktreePath   string
	Criterion      string
	ReturnReason   string
	DiffComments   []DiffCommentContext
	AllowedPaths   []string
	FileBudgets    []FileLineBudget
	Components     []ComponentBoundary
	GoPackages     []string
	TestCmd        string
	RequiredChecks []string
	ExtraContext   string
}

// BuildDispatchPrompt builds a sanitized agent instruction prompt for one dispatched part.
func BuildDispatchPrompt(in PromptInput) (string, error) {
	return BuildDispatchPromptWithRedactions(in)
}

// BuildDispatchPromptWithRedactions builds a sanitized prompt and strips any supplied secret literals.
func BuildDispatchPromptWithRedactions(in PromptInput, secretLiterals ...string) (string, error) {
	taskKey := sanitizeInline(in.TaskKey)
	partKey := sanitizeInline(in.PartKey)
	if taskKey == "" {
		return "", fmt.Errorf("prompt requires non-empty task_key")
	}
	if partKey == "" {
		return "", fmt.Errorf("prompt requires non-empty part_key")
	}

	var b strings.Builder
	writePromptHeader(&b, in, taskKey, partKey)
	writePromptCriterion(&b, in.Criterion)
	writePromptReturnFeedback(&b, in.ReturnReason, in.DiffComments)
	writePromptAllowedPaths(&b, in.AllowedPaths, in.FileBudgets)
	writePromptComponents(&b, in.Components)
	writePromptRequiredChecks(&b, in.RequiredChecks)
	testCmd := resolveProjectTestCmd(in)
	baseRef := resolvePromptBaseRef(in.BaseRef)
	writePromptWorkflowCommands(&b, in, taskKey, partKey, testCmd, baseRef)
	writePromptFrictionSection(&b, taskKey)

	b.WriteString("\nSafety & efficiency rules:\n- Work only inside the assigned worktree and allowed paths.\n- Never access operator/connector tokens, hook configs, or run operator-only vrn commands.\n- Do not read SKILL.md or references/* unless a vrn command fails and you need troubleshooting.\n")
	if strings.HasPrefix(testCmd, "go test") {
		b.WriteString("- Keep `go test -race` quiet (omit `-v` unless debugging a failure) and chain checks with `&&`.\n")
	} else {
		b.WriteString("- Keep test output concise and chain verification commands with `&&`.\n")
	}
	if extra := truncateRunes(sanitizeMultiline(in.ExtraContext), maxExtraContextRunes); extra != "" {
		b.WriteString("\nAdditional context:\n" + extra + "\n")
	}

	return finalizePrompt(b.String(), secretLiterals), nil
}

// ResumePromptInput carries context needed to resume an interrupted or failed dispatch in its worktree.
type ResumePromptInput struct {
	PromptInput
	HasProviderSession   bool
	PreviousStatus       string
	PreviousError        string
	InterruptedByRestart bool
	GitStatusSummary     string
	OperatorNote         string
}

// BuildResumePrompt builds a sanitized prompt for resuming a dispatch in its preserved worktree.
func BuildResumePrompt(in ResumePromptInput) (string, error) {
	return BuildResumePromptWithRedactions(in)
}

// BuildResumePromptWithRedactions builds a sanitized resume prompt and strips any supplied secret literals.
func BuildResumePromptWithRedactions(in ResumePromptInput, secretLiterals ...string) (string, error) {
	taskKey := sanitizeInline(in.TaskKey)
	partKey := sanitizeInline(in.PartKey)
	if taskKey == "" {
		return "", fmt.Errorf("resume prompt requires non-empty task_key")
	}
	if partKey == "" {
		return "", fmt.Errorf("resume prompt requires non-empty part_key")
	}

	var resumeBlock strings.Builder
	resumeBlock.WriteString("Resume notice:\n")
	if in.InterruptedByRestart {
		resumeBlock.WriteString("- Previous worker process was interrupted by a vrn-desk restart.\n")
	} else if st := sanitizeInline(in.PreviousStatus); st != "" {
		fmt.Fprintf(&resumeBlock, "- Previous dispatch ended with status: %s.\n", st)
	} else {
		resumeBlock.WriteString("- Continuing previously interrupted or failed work in the preserved worktree.\n")
	}
	if prevErr := sanitizeInline(in.PreviousError); prevErr != "" {
		fmt.Fprintf(&resumeBlock, "- Previous error: %s\n", prevErr)
	}
	if in.WorkRunID > 0 {
		fmt.Fprintf(&resumeBlock, "- Active Run ID for this resumed session: %d (use -run %d for check-write and submit).\n", in.WorkRunID, in.WorkRunID)
	}
	if wt := sanitizeInline(in.WorktreePath); wt != "" {
		fmt.Fprintf(&resumeBlock, "- Preserved worktree: %s\n", wt)
	}
	if branch := sanitizeInline(in.Branch); branch != "" {
		fmt.Fprintf(&resumeBlock, "- Preserved branch: %s\n", branch)
	}
	resumeBlock.WriteString("- Inspect `git status`, `git diff`, and `git log` first; preserve valid work already done and finish remaining steps.\n")
	if gs := sanitizeMultiline(in.GitStatusSummary); gs != "" {
		runes := []rune(gs)
		if len(runes) > maxExtraContextRunes/2 {
			gs = string(runes[:maxExtraContextRunes/2]) + "..."
		}
		resumeBlock.WriteString("\nCurrent worktree git status:\n")
		resumeBlock.WriteString(gs)
		resumeBlock.WriteString("\n")
	}
	if note := sanitizeMultiline(in.OperatorNote); note != "" {
		resumeBlock.WriteString("\nOperator instruction:\n")
		resumeBlock.WriteString(note)
		resumeBlock.WriteString("\n")
	}

	if in.HasProviderSession {
		var b strings.Builder
		fmt.Fprintf(&b, "Resume Task: %s (%s, plan v%d)\n", taskKey, partKey, max(in.PlanVersion, 1))
		if in.DeskRev > 0 {
			fmt.Fprintf(&b, "Desk Rev: %d\n", in.DeskRev)
		}
		b.WriteString("\n" + resumeBlock.String())
		writePromptReturnFeedback(&b, in.ReturnReason, in.DiffComments)
		if len(in.FileBudgets) > 0 {
			writePromptAllowedPaths(&b, in.AllowedPaths, in.FileBudgets)
		}
		testCmd, baseRef := resolveProjectTestCmd(in.PromptInput), resolvePromptBaseRef(in.BaseRef)
		fmt.Fprintf(&b, "\nUpdated workflow commands:\n- Refresh context if needed: vrn agent context %s --part %s --tier l0\n- Batch check-write (once; PreToolUse enforces AllowedPaths): %s\n- Verify in one chain (%s): %s\n- Evaluate HEAD and submit with -evidence:\n  %s\n  %s\n- Do not re-read SKILL.md or references/* unless a vrn command fails.\n",
			taskKey, partKey, formatBatchCheckWriteCmd(taskKey, partKey, in.WorkRunID, in.AllowedPaths),
			testCmdStyleHint(testCmd), formatLocalVerifyChainCmd(testCmd, baseRef),
			formatEvaluateScenarioCmd(taskKey, partKey, in.RequiredChecks, testCmd),
			formatSubmitWithEvidenceCmd(taskKey, partKey, in.WorkRunID, in.DeskRev))
		return finalizePrompt(b.String(), secretLiterals), nil
	}

	fallbackIn := in.PromptInput
	extra := resumeBlock.String()
	if existing := sanitizeMultiline(fallbackIn.ExtraContext); existing != "" {
		extra = extra + "\n" + existing
	}
	fallbackIn.ExtraContext = extra
	return BuildDispatchPromptWithRedactions(fallbackIn, secretLiterals...)
}

func writePromptHeader(b *strings.Builder, in PromptInput, taskKey, partKey string) {
	fmt.Fprintf(b, "Task: %s (%s, plan v%d)\n", taskKey, partKey, max(in.PlanVersion, 1))
	if title := sanitizeInline(in.TaskTitle); title != "" {
		fmt.Fprintf(b, "Title: %s\n", title)
	}
	for _, n := range []struct {
		k string
		v int64
	}{{"Run ID", in.WorkRunID}, {"Desk Rev", in.DeskRev}} {
		if n.v > 0 {
			fmt.Fprintf(b, "%s: %d\n", n.k, n.v)
		}
	}
	for _, f := range []struct{ k, v string }{{"Holder", in.Holder}, {"Worktree", in.WorktreePath}, {"Branch", in.Branch}, {"Base Ref", in.BaseRef}} {
		if v := sanitizeInline(f.v); v != "" {
			fmt.Fprintf(b, "%s: %s\n", f.k, v)
		}
	}
}

func writePromptCriterion(b *strings.Builder, rawCriterion string) {
	if criterion := truncateRunes(sanitizeMultiline(rawCriterion), maxCriterionRunes); criterion != "" {
		b.WriteString("\nPart criterion:\n" + criterion + "\n")
	}
}

func writePromptReturnFeedback(b *strings.Builder, rawReason string, comments []DiffCommentContext) {
	reason := truncateRunes(sanitizeMultiline(rawReason), maxCriterionRunes/2)
	if reason == "" && len(comments) == 0 {
		return
	}
	b.WriteString("\nReturn feedback (address before submitting):\n")
	if reason != "" {
		fmt.Fprintf(b, "Reason: %s\n", reason)
	}
	shown := 0
	for _, dc := range comments {
		if shown >= maxDiffCommentsInPrompt {
			fmt.Fprintf(b, "- ... +%d more diff comments\n", len(comments)-shown)
			break
		}
		fp := sanitizeInline(dc.FilePath)
		body := sanitizeInline(dc.Body)
		if fp == "" && body == "" {
			continue
		}
		loc := fp
		if dc.LineNumber > 0 {
			loc = fmt.Sprintf("%s:%d", fp, dc.LineNumber)
		}
		meta := ""
		if sha := sanitizeInline(dc.CommitSHA); sha != "" {
			if len(sha) > 7 {
				sha = sha[:7]
			}
			meta += " [" + sha + "]"
		}
		if author := sanitizeInline(dc.Author); author != "" {
			meta += " (" + author + ")"
		}
		fmt.Fprintf(b, "- %s%s: %s\n", loc, meta, body)
		shown++
	}
}

func writePromptAllowedPaths(b *strings.Builder, allowedPaths []string, budgets []FileLineBudget) {
	if len(budgets) > 0 {
		maxFile, maxFunc := budgets[0].MaxFile, budgets[0].MaxFunc
		if maxFile <= 0 {
			maxFile = defaultMaxFileLines
		}
		if maxFunc <= 0 {
			maxFunc = defaultMaxFuncLines
		}
		fmt.Fprintf(b, "\nAllowed paths & erosion line budget (max %d lines/file, max %d lines/func — do not edit outside these paths):\n", maxFile, maxFunc)
		fmt.Fprintf(b, "| File | Lines | Budget (%d/%d) |\n| --- | ---: | --- |\n", maxFile, maxFunc)
		for _, fb := range budgets {
			p := sanitizeInline(fb.Path)
			if p == "" {
				continue
			}
			limit := fb.MaxFile
			if limit <= 0 {
				limit = maxFile
			}
			rem := limit - fb.Lines
			switch {
			case fb.New:
				fmt.Fprintf(b, "| %s | new | %d remaining (of %d) |\n", p, limit, limit)
			case rem < 0:
				fmt.Fprintf(b, "| %s | %d | over %d by +%d (ratchet: do not grow) |\n", p, fb.Lines, limit, -rem)
			case rem <= 50:
				fmt.Fprintf(b, "| %s | %d | %d remaining (of %d; tight) |\n", p, fb.Lines, rem, limit)
			default:
				fmt.Fprintf(b, "| %s | %d | %d remaining (of %d) |\n", p, fb.Lines, rem, limit)
			}
		}
		return
	}
	b.WriteString("\nAllowed paths (strict scope — do not edit outside these paths):\n")
	if len(allowedPaths) == 0 {
		b.WriteString("- (inspect approved plan via vrn agent context)\n")
		return
	}
	for _, p := range allowedPaths {
		if clean := sanitizeInline(p); clean != "" {
			fmt.Fprintf(b, "- %s\n", clean)
		}
	}
}

func writePromptComponents(b *strings.Builder, components []ComponentBoundary) {
	if len(components) == 0 {
		return
	}
	b.WriteString("\nC4 architecture boundaries (openspec/architecture.yaml):\n")
	for _, comp := range components {
		id := sanitizeInline(comp.ID)
		if id == "" {
			continue
		}
		header := id
		if cont := sanitizeInline(comp.Container); cont != "" {
			header += " (" + cont + ")"
		}
		if name := sanitizeInline(comp.Name); name != "" {
			header += " — " + name
		}
		fmt.Fprintf(b, "- %s\n", header)
		if matched := sanitizeSlice(comp.MatchedPaths); len(matched) > 0 {
			fmt.Fprintf(b, "  Paths: %s\n", strings.Join(matched, ", "))
		}
		if outgoing := sanitizeSlice(comp.AllowedOutgoing); len(outgoing) > 0 {
			fmt.Fprintf(b, "  Allowed outgoing: %s\n", strings.Join(outgoing, "; "))
		} else {
			b.WriteString("  Allowed outgoing: none declared (do not add new cross-component imports)\n")
		}
	}
}

func writePromptRequiredChecks(b *strings.Builder, checks []string) {
	if clean := sanitizeSlice(checks); len(clean) > 0 {
		b.WriteString("\nRequired checks (must be verified and reported as evidence on submit):\n")
		for _, chk := range clean {
			fmt.Fprintf(b, "- %s\n", chk)
		}
	}
}

func writePromptWorkflowCommands(b *strings.Builder, in PromptInput, taskKey, partKey, testCmd, baseRef string) {
	ctxStep := "Read compact task context"
	if sanitizeInline(in.Criterion) != "" {
		ctxStep = "Context is pre-computed above; refresh only if needed"
	}
	fmt.Fprintf(b, "\nWorkflow commands:\n1. %s: vrn agent context %s --part %s --tier l0\n2. Check write scope once in batch (PreToolUse hook already enforces AllowedPaths): %s\n3. Run tests & verify in one chain (%s): %s\n4. Commit one clean commit, evaluate HEAD, and submit with -evidence:\n   %s\n   %s\n",
		ctxStep, taskKey, partKey, formatBatchCheckWriteCmd(taskKey, partKey, in.WorkRunID, in.AllowedPaths),
		testCmdStyleHint(testCmd), formatLocalVerifyChainCmd(testCmd, baseRef),
		formatEvaluateScenarioCmd(taskKey, partKey, in.RequiredChecks, testCmd),
		formatSubmitWithEvidenceCmd(taskKey, partKey, in.WorkRunID, in.DeskRev))
}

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

func sanitizeSlice(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if clean := sanitizeInline(item); clean != "" {
			out = append(out, clean)
		}
	}
	return out
}

func truncateRunes(s string, maxRunes int) string {
	if runes := []rune(s); maxRunes > 0 && len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "..."
	}
	return s
}

func finalizePrompt(raw string, secretLiterals []string) string {
	rendered := redactPromptSecrets(raw, secretLiterals)
	if len(rendered) > MaxDispatchPromptBytes {
		rendered = rendered[:MaxDispatchPromptBytes]
	}
	return rendered
}

func sanitizeInline(s string) string { return sanitizePromptText(s, false) }

func sanitizeMultiline(s string) string { return sanitizePromptText(s, true) }

func sanitizePromptText(s string, multiline bool) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r == '\r':
			if !multiline {
				b.WriteByte(' ')
			}
		case r == '\n' || r == '\t':
			if multiline {
				b.WriteRune(r)
			} else {
				b.WriteByte(' ')
			}
		case r != 0 && !unicode.IsControl(r):
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

func redactPromptSecrets(text string, secretLiterals []string) string {
	out := text
	for _, secret := range secretLiterals {
		s := strings.TrimSpace(secret)
		if len(s) >= 6 {
			out = strings.ReplaceAll(out, s, "[REDACTED]")
		}
	}
	// Strip any inline KEY=VALUE assignment for forbidden operator/connector env vars.
	lines := strings.Split(out, "\n")
	for i, line := range lines {
		for key := range alwaysStrippedEnvKeys {
			if idx := strings.Index(line, key+"="); idx >= 0 {
				lines[i] = line[:idx] + key + "=[REDACTED]"
				line = lines[i]
			}
		}
	}
	return strings.Join(lines, "\n")
}
