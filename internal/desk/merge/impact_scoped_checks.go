package merge

import (
	"context"
	"log/slog"
	"path"
	"slices"
	"strings"

	"vernier/internal/eval"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

// ImpactScope classifies a task diff into affected zones or fail-closed FullRun.
type ImpactScope struct {
	FullRun, DocsOnly, WebTouched               bool
	FullRunReason                               string
	ChangedPaths, GoPackages, ReverseDependents []string
	AffectedGoPkgs, Plugins                     []string
}

// CheckDomain classifies the repository domain targeted by a merge check command.
type CheckDomain string

const (
	CheckDomainUnknown CheckDomain = "unknown"
	CheckDomainDiff    CheckDomain = "diff"
	CheckDomainGo      CheckDomain = "go"
	CheckDomainWeb     CheckDomain = "web"
	CheckDomainPlugin  CheckDomain = "plugin"
)

var failClosedPrefixes = [][2]string{
	{"pkg", "shared pkg/ package"}, {"vendor", "vendor directory"},
	{"sql", "sql directory"}, {"migrations", "migrations directory"},
	{".vernier", "vernier policy/config"}, {".vrn", "vrn checks/config"},
	{".agents", "agent hook perimeter"}, {".codex", "agent hook perimeter"},
	{".git", "git hook perimeter"}, {".githooks", "git hook perimeter"},
	{"internal/security", "security perimeter"}, {"internal/eval", "eval harness perimeter"},
	{"internal/desk/mergepolicy", "merge policy perimeter"}, {"internal/gitcheck", "gitcheck A4 perimeter"},
	{"Makefile", "build Makefile"}, {"GNUmakefile", "build Makefile"}, {"mk", "build Makefile"},
	{"scripts", "build/ci scripts"}, {".github", "build/ci scripts"},
}

var webManifestPaths = map[string]struct{}{
	"web/package.json": {}, "web/bun.lock": {}, "web/bun.lockb": {},
	"web/package-lock.json": {}, "web/pnpm-lock.yaml": {}, "web/yarn.lock": {}, "web/tsconfig.json": {},
}

func normalizeImpactPath(raw string) string {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if trimmed == "" {
		return ""
	}
	cleaned := strings.TrimPrefix(path.Clean(trimmed), "./")
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return ""
	}
	return cleaned
}

func ImpactFailClosedReason(relPath string) string {
	p := normalizeImpactPath(relPath)
	if p == "" {
		return "invalid path"
	}
	switch path.Base(p) {
	case "go.mod", "go.sum", "go.work", "go.work.sum":
		return "go module metadata"
	case "sqlc.yaml", "sqlc.yml", "migrations.go":
		return "sql/migration config"
	}
	if strings.HasSuffix(strings.ToLower(p), ".sql") || strings.Contains(p, "/sql/") || strings.Contains(p, "/migrations/") {
		return "sql migration or schema"
	}
	for _, r := range failClosedPrefixes {
		if p == r[0] || strings.HasPrefix(p, r[0]+"/") {
			return r[1]
		}
	}
	if _, ok := webManifestPaths[p]; ok || strings.HasPrefix(p, "web/vite.config.") || strings.HasPrefix(p, "web/orval.config.") {
		return "web toolchain manifest"
	}
	return ""
}

func isDocFilePath(p string) bool {
	ext := strings.ToLower(path.Ext(p))
	return ext == ".md" || ext == ".txt" || ext == ".rst" || ext == ".adoc"
}

func isSafePluginName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	for i := 0; i < len(name); i++ {
		if c := name[i]; (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

// ClassifyImpact classifies changedPaths at commit into Go packages + direct
// reverse dependents, web/*, and plugins/<name>/*, failing closed on sensitive paths.
func ClassifyImpact(ctx context.Context, repoDir, commit string, changedPaths []string) (ImpactScope, error) {
	scope, _, err := classifyImpactWithIndex(ctx, repoDir, commit, changedPaths, nil)
	return scope, err
}

func classifyImpactWithIndex(
	ctx context.Context, repoDir, commit string, changedPaths []string, cachedIdx *commitGoIndex,
) (ImpactScope, *commitGoIndex, error) {
	if len(changedPaths) == 0 {
		return ImpactScope{FullRun: true, FullRunReason: "empty diff"}, cachedIdx, nil
	}
	normalized := make([]string, 0, len(changedPaths))
	for _, raw := range changedPaths {
		p := normalizeImpactPath(raw)
		if p == "" {
			return ImpactScope{FullRun: true, FullRunReason: "invalid changed path"}, cachedIdx, nil
		}
		normalized = append(normalized, p)
	}
	slices.Sort(normalized)
	normalized = slices.Compact(normalized)

	var webTouched, sawDoc bool
	pluginSet := make(map[string]struct{})
	var needsGoInspect, pluginGoCandidates []string
	for _, p := range normalized {
		if reason := ImpactFailClosedReason(p); reason != "" {
			return ImpactScope{FullRun: true, FullRunReason: reason + ": " + p, ChangedPaths: normalized}, cachedIdx, nil
		}
		switch {
		case strings.HasPrefix(p, "web/"):
			webTouched = true
		case strings.HasPrefix(p, "plugins/"):
			pluginName, sub, hasSlash := strings.Cut(strings.TrimPrefix(p, "plugins/"), "/")
			if !hasSlash && isDocFilePath(p) {
				sawDoc = true
				continue
			}
			if !hasSlash || !isSafePluginName(pluginName) {
				return ImpactScope{FullRun: true, FullRunReason: "unclassified plugins path: " + p, ChangedPaths: normalized}, cachedIdx, nil
			}
			pluginSet[pluginName] = struct{}{}
			if strings.HasSuffix(sub, ".go") {
				pluginGoCandidates = append(pluginGoCandidates, p)
			}
		case isDocFilePath(p) && (!strings.Contains(p, "/") || strings.HasPrefix(p, "docs/") || strings.HasPrefix(p, "openspec/")):
			sawDoc = true
		default:
			needsGoInspect = append(needsGoInspect, p)
		}
	}
	plugins := sortedSetKeys(pluginSet)
	if len(needsGoInspect) == 0 && len(pluginGoCandidates) == 0 {
		if !webTouched && len(plugins) == 0 && !sawDoc {
			return ImpactScope{FullRun: true, FullRunReason: "unclassified diff", ChangedPaths: normalized}, cachedIdx, nil
		}
		return ImpactScope{DocsOnly: sawDoc && !webTouched && len(plugins) == 0, ChangedPaths: normalized, WebTouched: webTouched, Plugins: plugins}, cachedIdx, nil
	}
	return resolveGoImpactScope(ctx, repoDir, commit, normalized, needsGoInspect, pluginGoCandidates, webTouched, sawDoc, plugins, cachedIdx)
}

func resolveGoImpactScope(
	ctx context.Context, repoDir, commit string, normalized, needsGoInspect, pluginGoCandidates []string,
	webTouched, sawDoc bool, plugins []string, cachedIdx *commitGoIndex,
) (ImpactScope, *commitGoIndex, error) {
	idx := cachedIdx
	if idx == nil {
		if strings.TrimSpace(repoDir) == "" || !isValidGitOID(commit) {
			return ImpactScope{FullRun: true, FullRunReason: "missing git context for Go impact analysis", ChangedPaths: normalized}, nil, nil
		}
		loaded, ok, err := loadCommitGoIndex(ctx, repoDir, commit)
		if err != nil || !ok {
			return ImpactScope{FullRun: true, FullRunReason: "unable to load Go module index", ChangedPaths: normalized}, nil, err
		}
		idx = loaded
	}
	goPkgSet, docExtra, failReason, err := idx.classifyGoPaths(ctx, needsGoInspect, pluginGoCandidates)
	if err != nil || failReason != "" {
		return ImpactScope{FullRun: true, FullRunReason: failReason, ChangedPaths: normalized}, idx, err
	}
	goPkgs := sortedSetKeys(goPkgSet)
	var revDeps, affected []string
	if len(goPkgs) > 0 {
		var ok bool
		if revDeps, ok, err = idx.findDirectReverseDependents(ctx, goPkgs); err != nil || !ok {
			return ImpactScope{FullRun: true, FullRunReason: "unable to resolve direct reverse dependents", ChangedPaths: normalized}, idx, err
		}
		affected = slices.Compact(func() []string { s := append(slices.Clone(goPkgs), revDeps...); slices.Sort(s); return s }())
	}
	docsOnly := (sawDoc || docExtra) && !webTouched && len(plugins) == 0 && len(affected) == 0
	if !docsOnly && !webTouched && len(plugins) == 0 && len(affected) == 0 {
		return ImpactScope{FullRun: true, FullRunReason: "no classified impact targets", ChangedPaths: normalized}, idx, nil
	}
	return ImpactScope{DocsOnly: docsOnly, ChangedPaths: normalized, GoPackages: goPkgs, ReverseDependents: revDeps, AffectedGoPkgs: affected, WebTouched: webTouched, Plugins: plugins}, idx, nil
}

func (idx *commitGoIndex) classifyGoPaths(
	ctx context.Context, needsGoInspect, pluginGoCandidates []string,
) (map[string]struct{}, bool, string, error) {
	goPkgSet := make(map[string]struct{})
	for _, p := range pluginGoCandidates {
		dir := path.Dir(p)
		if dir == "." {
			return nil, false, "invalid plugin go file: " + p, nil
		}
		if !idx.hasNestedGoMod(dir) {
			if _, exists := idx.allPkgDirs[dir]; !exists {
				return nil, false, "deleted Go package: " + dir, nil
			}
			goPkgSet[dir] = struct{}{}
		}
	}
	sawDoc := false
	for _, p := range needsGoInspect {
		if strings.HasSuffix(p, ".go") {
			dir := path.Dir(p)
			if dir == "." || dir == "" || idx.hasNestedGoMod(dir) {
				return nil, false, "unsupported Go package file: " + p, nil
			}
			if _, exists := idx.allPkgDirs[dir]; !exists {
				return nil, false, "deleted Go package: " + dir, nil
			}
			goPkgSet[dir] = struct{}{}
			continue
		}
		ownerDir := ""
		for cur := path.Dir(p); cur != "" && cur != "."; cur = path.Dir(cur) {
			if _, ok := idx.allPkgDirs[cur]; ok {
				ownerDir = cur
				break
			}
		}
		inTestdata := strings.HasPrefix(p, "testdata/") || strings.Contains(p, "/testdata/")
		if ownerDir == "" {
			if isDocFilePath(p) && !inTestdata {
				sawDoc = true
				continue
			}
			return nil, false, "unclassified path: " + p, nil
		}
		if idx.hasNestedGoMod(ownerDir) {
			return nil, false, "nested Go module asset: " + p, nil
		}
		if isDocFilePath(p) && !inTestdata {
			ok, err := idx.loadBatchImports(ctx, []string{ownerDir}, map[string]struct{}{ownerDir: {}})
			if err != nil || !ok {
				return nil, false, "unable to inspect embeds for package: " + ownerDir, err
			}
			if !idx.parsedImports[cacheKeyForPkg(ownerDir, true)].hasEmbed {
				sawDoc = true
				continue
			}
		}
		goPkgSet[ownerDir] = struct{}{}
	}
	return goPkgSet, sawDoc, "", nil
}

func (idx *commitGoIndex) findDirectReverseDependents(ctx context.Context, changedPkgs []string) ([]string, bool, error) {
	changedSet := make(map[string]struct{}, len(changedPkgs))
	for _, pkg := range changedPkgs {
		changedSet[pkg] = struct{}{}
	}
	candidates, targetSet := make([]string, 0, len(idx.allPkgDirs)), make(map[string]struct{}, len(idx.allPkgDirs))
	for dir := range idx.allPkgDirs {
		if !isIgnoredGoPatternDir(dir) && !idx.hasNestedGoMod(dir) {
			candidates, targetSet[dir] = append(candidates, dir), struct{}{}
		}
	}
	slices.Sort(candidates)
	if ok, err := idx.loadBatchImports(ctx, candidates, targetSet); err != nil || !ok {
		return nil, false, err
	}
	var revDeps []string
	for _, dir := range candidates {
		if _, isChanged := changedSet[dir]; isChanged {
			continue
		}
		for _, dep := range idx.parsedImports[cacheKeyForPkg(dir, true)].localDeps {
			if _, hit := changedSet[dep]; hit {
				if dir == "" {
					return nil, false, nil
				}
				revDeps = append(revDeps, dir)
				break
			}
		}
	}
	slices.Sort(revDeps)
	return revDeps, true, nil
}

func sortedSetKeys(m map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// PlanImpactScopedCommands narrows commands/scenarios for scope while keeping
// git diff --check, alwaysRun scenarios, unknown commands, and full suites on FullRun.
func PlanImpactScopedCommands(
	scope ImpactScope, commands, scenarios, alwaysRun []string, goPkgHasTests map[string]bool,
) (plannedCmds, plannedScenarios []string) {
	if scope.FullRun || len(commands) == 0 {
		return commands, scenarios
	}
	for i, cmd := range commands {
		sc := ""
		if i < len(scenarios) {
			sc = scenarios[i]
		}
		if nextCmd, keep := narrowSingleCommandByImpact(scope, cmd, sc, alwaysRun, goPkgHasTests); keep {
			plannedCmds = append(plannedCmds, nextCmd)
			if len(scenarios) > 0 {
				plannedScenarios = append(plannedScenarios, sc)
			}
		}
	}
	return plannedCmds, plannedScenarios
}

func narrowSingleCommandByImpact(
	scope ImpactScope, cmd, scenario string, alwaysRun []string, goPkgHasTests map[string]bool,
) (string, bool) {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" || isDiffCheckCommand(trimmed, scenario) || isAlwaysRunCommand(scenario, trimmed, alwaysRun) {
		return cmd, true
	}
	if nextCmd, handled, keep := narrowGoCommandByImpact(scope, trimmed, goPkgHasTests); handled {
		return nextCmd, keep
	}
	switch domain, pluginName := classifyNonGoCheckCommand(trimmed); domain {
	case CheckDomainWeb:
		return cmd, scope.WebTouched
	case CheckDomainPlugin:
		return cmd, (pluginName == "" && len(scope.Plugins) > 0) || (pluginName != "" && slices.Contains(scope.Plugins, pluginName))
	case CheckDomainGo:
		return cmd, len(scope.AffectedGoPkgs) > 0
	default:
		return cmd, true
	}
}

func narrowGoCommandByImpact(scope ImpactScope, cmd string, goPkgHasTests map[string]bool) (string, bool, bool) {
	tokens, ok := splitSimpleShellCommand(cmd)
	if !ok {
		return cmd, false, true
	}
	idx := 0
	for idx < len(tokens) && isSafeEnvAssignment(tokens[idx]) {
		idx++
	}
	if idx+2 > len(tokens) || tokens[idx] != "go" || (tokens[idx+1] != "test" && tokens[idx+1] != "vet") {
		return cmd, false, true
	}
	subcmd, prefixEnd := tokens[idx+1], idx+2
	var flagTokens, pkgArgs []string
	hasTestFilter := false
	for i := prefixEnd; i < len(tokens); i++ {
		tok := tokens[i]
		if tok == "--" || tok == "-args" {
			return cmd, false, true
		}
		if !strings.HasPrefix(tok, "-") {
			pkgArgs = append(pkgArgs, tok)
			continue
		}
		name, _, hasEq := strings.Cut(tok, "=")
		takesVal, allowed := false, false
		if subcmd == "test" {
			takesVal, allowed = goTestFlagSpec(name)
			hasTestFilter = hasTestFilter || name == "-run" || name == "-bench" || name == "-fuzz"
		} else {
			takesVal, allowed = name == "-mod", name == "-v" || name == "-json" || name == "-mod"
		}
		if !allowed || (takesVal && !hasEq && i+1 >= len(tokens)) {
			return cmd, false, true
		}
		flagTokens = append(flagTokens, tok)
		if takesVal && !hasEq {
			i++
			flagTokens = append(flagTokens, tokens[i])
		}
	}
	if len(pkgArgs) == 0 {
		return cmd, false, true
	}
	if len(pkgArgs) == 1 && pkgArgs[0] == "./..." {
		return narrowRepoWideGoCommand(scope, cmd, subcmd, tokens[:prefixEnd], flagTokens, hasTestFilter, goPkgHasTests)
	}
	specs := make([]goTestPackageSpec, 0, len(pkgArgs))
	for _, arg := range pkgArgs {
		spec, valid := parseRelativeGoPackageSpec(arg)
		if !valid {
			return cmd, false, true
		}
		specs = append(specs, spec)
	}
	return cmd, true, specsMatchImpactScope(specs, scope)
}

func narrowRepoWideGoCommand(
	scope ImpactScope, origCmd, subcmd string, prefixTokens, flagTokens []string, hasTestFilter bool, goPkgHasTests map[string]bool,
) (string, bool, bool) {
	if len(scope.AffectedGoPkgs) == 0 {
		return "", true, false
	}
	if subcmd == "test" && (hasTestFilter || (goPkgHasTests != nil && !slices.ContainsFunc(scope.AffectedGoPkgs, func(p string) bool { return goPkgHasTests[p] }))) {
		return origCmd, true, true
	}
	parts := append(slices.Clone(prefixTokens), flagTokens...)
	for _, pkg := range scope.AffectedGoPkgs {
		if pkg == "" || pkg == "." || pkg == ".." || strings.HasPrefix(pkg, "/") || strings.HasPrefix(pkg, "../") ||
			strings.ContainsAny(pkg, " \t\n\r;&|`$()<>\"'*?[]~\\") {
			return origCmd, true, true
		}
		parts = append(parts, "./"+pkg)
	}
	return strings.Join(parts, " "), true, true
}

func specsMatchImpactScope(specs []goTestPackageSpec, scope ImpactScope) bool {
	for _, spec := range specs {
		if rest, ok := strings.CutPrefix(spec.dir, "plugins/"); ok {
			if name, _, _ := strings.Cut(rest, "/"); slices.Contains(scope.Plugins, name) {
				return true
			}
		}
		for _, pkg := range scope.AffectedGoPkgs {
			if pkg == spec.dir || (spec.recursive && strings.HasPrefix(pkg, spec.dir+"/")) {
				return true
			}
		}
	}
	return false
}

func classifyNonGoCheckCommand(cmd string) (CheckDomain, string) {
	trimmed := strings.TrimSpace(cmd)
	escapes := func(s string) bool {
		s = strings.TrimSpace(s)
		return s == "" || strings.ContainsAny(s, "\n\r;") || strings.Contains(s, "cd ..") || strings.Contains(s, "cd /") || strings.Contains(s, "cd\t")
	}
	if rest, ok := strings.CutPrefix(trimmed, "cd web &&"); ok && !escapes(rest) {
		return CheckDomainWeb, ""
	}
	if rest, ok := strings.CutPrefix(trimmed, "cd plugins/"); ok {
		pluginName, sub, found := strings.Cut(rest, " &&")
		if pluginName = strings.TrimSpace(pluginName); found && isSafePluginName(pluginName) && !escapes(sub) {
			return CheckDomainPlugin, pluginName
		}
	}
	tokens, ok := splitSimpleShellCommand(trimmed)
	if !ok {
		return CheckDomainUnknown, ""
	}
	idx := 0
	for idx < len(tokens) && isSafeEnvAssignment(tokens[idx]) {
		idx++
	}
	if idx >= len(tokens) {
		return CheckDomainUnknown, ""
	}
	args := tokens[idx+1:]
	hasDir := func(flags ...string) bool {
		for i, a := range args {
			for _, f := range flags {
				if (a == f && i+1 < len(args) && args[i+1] == "web") || a == f+"=web" {
					return true
				}
			}
		}
		return false
	}
	switch tokens[idx] {
	case "make":
		return classifyMakeCommand(args)
	case "bun", "yarn":
		if hasDir("--cwd") {
			return CheckDomainWeb, ""
		}
	case "npm":
		if hasDir("--prefix") {
			return CheckDomainWeb, ""
		}
	case "pnpm":
		if hasDir("--dir", "-C") {
			return CheckDomainWeb, ""
		}
	}
	return CheckDomainUnknown, ""
}

func classifyMakeCommand(args []string) (CheckDomain, string) {
	var targets []string
	for i := 0; i < len(args); i++ {
		if args[i] == "-f" {
			if i++; i >= len(args) {
				return CheckDomainUnknown, ""
			}
		} else if !strings.HasPrefix(args[i], "-") && !isSafeEnvAssignment(args[i]) {
			targets = append(targets, args[i])
		}
	}
	if len(targets) != 1 {
		return CheckDomainUnknown, ""
	}
	switch targets[0] {
	case "test-web", "web-build", "web-deps":
		return CheckDomainWeb, ""
	case "test-plugins", "build-plugins":
		return CheckDomainPlugin, ""
	case "test-go":
		return CheckDomainGo, ""
	}
	return CheckDomainUnknown, ""
}

func (s Suite) hasValidImpactVerifiedEvidence(policyBlob string) bool {
	if len(s.VerifiedEvidence) == 0 {
		return false
	}
	for _, ev := range s.VerifiedEvidence {
		evTree, digest := strings.TrimSpace(ev.TreeSHA), strings.TrimSpace(ev.EvidenceSHA256)
		if !ev.AcceptVerified || strings.TrimSpace(ev.Status) != openspec.EvidencePassed || ev.Dirty || !isValidGitOID(evTree) || !isHexSHA256(digest) {
			return false
		}
		if evPolicy := strings.TrimSpace(ev.PolicyBlob); evPolicy != "" && evPolicy != policyBlob {
			return false
		}
		if report := strings.TrimSpace(ev.Report); report != "" {
			if d, err := eval.ValidateIsolatedScenarioReport(report, strings.TrimSpace(ev.CommitSHA), evTree); err != nil || d != digest {
				return false
			}
		}
	}
	return true
}

func (s Suite) narrowCommandsByImpact(
	ctx context.Context, repo gitcheck.Repository, commit, targetHead, policyBlob string,
	verifiedThreeWayParent bool, extraChangedPaths, commands, scenarios []string, cachedIdx *commitGoIndex,
) ([]string, []string, error) {
	if len(commands) == 0 || !s.hasValidImpactVerifiedEvidence(policyBlob) || strings.TrimSpace(repo.Path) == "" || !isValidGitOID(commit) || !isValidGitOID(targetHead) {
		return commands, scenarios, nil
	}
	if err := wrapMergeContextError(ctx, ctx.Err()); err != nil {
		return commands, scenarios, err
	}
	if blob, err := resolvePolicyBlob(ctx, repo, commit); err != nil || blob != policyBlob {
		return commands, scenarios, err
	}
	if submitted := strings.TrimSpace(s.SubmittedTreeSHA); submitted != "" && !verifiedThreeWayParent {
		if commitTree, err := repo.CommitTreeSHA(ctx, commit); err != nil || commitTree != submitted {
			return commands, scenarios, wrapMergeContextError(ctx, err)
		}
	}
	allChanged, ok, err := readGitDiffPaths(ctx, repo.Path, targetHead, commit)
	if err != nil || !ok {
		return commands, scenarios, err
	}
	if len(extraChangedPaths) > 0 {
		allChanged = slices.Compact(func() []string { s := append(slices.Clone(allChanged), extraChangedPaths...); slices.Sort(s); return s }())
	}
	scope, idx, err := classifyImpactWithIndex(ctx, repo.Path, commit, allChanged, cachedIdx)
	if err != nil || scope.FullRun {
		return commands, scenarios, err
	}
	var hasTests map[string]bool
	if idx != nil && len(scope.AffectedGoPkgs) > 0 {
		hasTests = make(map[string]bool, len(scope.AffectedGoPkgs))
		for _, p := range scope.AffectedGoPkgs {
			hasTests[p] = len(idx.pkgTestFiles[p]) > 0
		}
	}
	narrowedCmds, narrowedScenarios := PlanImpactScopedCommands(scope, commands, scenarios, s.AlwaysRunScenarios, hasTests)
	if !slices.Equal(narrowedCmds, commands) {
		slog.InfoContext(ctx, "narrowed merge A4 checks by impact scope",
			"repo", repo.Key, "commit", commit, "orig_cmds", len(commands), "narrowed_cmds", len(narrowedCmds),
			"go_pkgs", len(scope.AffectedGoPkgs), "web", scope.WebTouched, "plugins", len(scope.Plugins), "docs_only", scope.DocsOnly)
	}
	return narrowedCmds, narrowedScenarios, nil
}
