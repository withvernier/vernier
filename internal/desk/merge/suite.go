package merge

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/mergepolicy"
	"vernier/internal/eval"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

type Suite struct {
	Timeout             time.Duration
	ID                  string
	Commands, Scenarios []string
	SkippedByPaths      []string
	AlwaysRunScenarios  []string
	VerifiedEvidence    []VerifiedScenarioProof
	SubmittedTreeSHA    string
	migrations          *migrationConfig
}

func validSHA(raw string) bool { return deskkit.IsCommitSHA(raw) }

func resolveDiffCommand(targetHead string, isBatch bool) (string, error) {
	if isBatch {
		if !deskkit.IsCommitSHA(targetHead) {
			return "", deskkit.Problem("Некорректный SHA целевой ветки для пакетной проверки.")
		}
		return "git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check " + targetHead + " HEAD --", nil
	}
	if deskkit.IsCommitSHA(targetHead) {
		return "git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check " + targetHead + " HEAD --", nil
	}
	return "git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check HEAD^1 HEAD --", nil
}

func resolvePlanDiffEndpoints(ctx context.Context, repo gitcheck.Repository, p gitcheck.Integration) (base, tip string) {
	tip = strings.TrimSpace(p.SyncHead)
	if tip == "" {
		tip = strings.TrimSpace(p.SHA)
	}
	base = strings.TrimSpace(p.TargetHead)
	if strings.TrimSpace(repo.Path) != "" && deskkit.IsCommitSHA(base) && deskkit.IsCommitSHA(tip) {
		if mbRaw, err := RunReadOnlyGit(ctx, repo.Path, "merge-base", base, tip); err == nil {
			if mb := strings.TrimSpace(mbRaw); deskkit.IsCommitSHA(mb) {
				base = mb
			}
		}
	}
	return base, tip
}

func collectChangedPaths(ctx context.Context, repo gitcheck.Repository, plans []gitcheck.Integration) ([]string, bool) {
	if strings.TrimSpace(repo.Path) == "" || len(plans) == 0 {
		return nil, false
	}
	seen := make(map[string]struct{})
	var paths []string
	for _, p := range plans {
		base, tip := resolvePlanDiffEndpoints(ctx, repo, p)
		stats, err := repo.DiffStats(ctx, base, tip)
		if err != nil {
			return nil, false
		}
		for _, changed := range stats.Paths {
			if _, ok := seen[changed]; ok {
				continue
			}
			seen[changed] = struct{}{}
			paths = append(paths, changed)
		}
	}
	slices.Sort(paths)
	return paths, true
}

func verifyDocsOnlyDiff(ctx context.Context, repo gitcheck.Repository, plans []gitcheck.Integration, missing func(string) error) error {
	if err := wrapMergeContextError(ctx, ctx.Err()); err != nil {
		return err
	}
	for _, p := range plans {
		base, tip := resolvePlanDiffEndpoints(ctx, repo, p)
		stats, err := repo.DiffStats(ctx, base, tip)
		if ctxErr := wrapMergeContextError(ctx, err); ctxErr != nil {
			return ctxErr
		}
		if err != nil || stats.Unknown {
			return deskkit.Problem("Не удалось определить состав проверки. Настройте VRN_MERGE_CHECKS.")
		}
		for _, path := range stats.Paths {
			if !strings.HasSuffix(path, ".txt") && !strings.HasSuffix(path, ".md") {
				return missing("*")
			}
		}
	}
	return nil
}

type checkPathRule struct {
	Name  string   `json:"name"`
	Paths []string `json:"paths"`
}

func buildSuiteID(
	approved map[string]mergepolicy.Check,
	candidates, names, skippedByPaths, commands, shas, verified, changedPaths []string,
	changedKnown, hasPathScoped bool,
	targetHead string,
	plans []gitcheck.Integration,
	isBatch bool,
	timeout mergepolicy.Seconds,
	migrationBlob string,
) string {
	var items []any
	if isBatch {
		sortedSHAs := slices.Clone(shas)
		slices.Sort(sortedSHAs)
		items = []any{"batch", names, commands, targetHead, sortedSHAs, approved["*"].AcceptVerified, verified}
	} else {
		items = []any{names, commands, plans[0].TargetHead, plans[0].SHA, approved["*"].AcceptVerified, verified}
	}
	if hasPathScoped {
		rules := make([]checkPathRule, 0, len(candidates))
		for _, name := range candidates {
			if len(approved[name].Paths) > 0 {
				rules = append(rules, checkPathRule{Name: name, Paths: approved[name].Paths})
			}
		}
		items = append(items, rules, skippedByPaths, changedKnown, changedPaths)
	}
	policy, _ := json.Marshal(items)
	if timeout != 0 {
		policy = fmt.Appendf(policy, "/timeout=%d", timeout)
	}
	if migrationBlob != "" {
		policy = fmt.Appendf(policy, "/migration-dirs=%s", migrationBlob)
	}
	return fmt.Sprintf("%x", sha256.Sum256(policy))
}

type resolvedSuiteChecks struct {
	names          []string
	skippedByPaths []string
	changedPaths   []string
	changedKnown   bool
	hasPathScoped  bool
}

func resolveSuiteChecks(
	ctx context.Context,
	repo gitcheck.Repository,
	plans []gitcheck.Integration,
	approved map[string]mergepolicy.Check,
	candidates []string,
) (resolvedSuiteChecks, error) {
	res := resolvedSuiteChecks{
		names:         candidates,
		hasPathScoped: HasPathScopedChecks(approved, candidates),
	}
	hasProtectedHoldout := HasProtectedHoldoutChecks(approved)
	if !res.hasPathScoped && !hasProtectedHoldout {
		return res, nil
	}
	if err := wrapMergeContextError(ctx, ctx.Err()); err != nil {
		return resolvedSuiteChecks{}, err
	}
	res.changedPaths, res.changedKnown = collectChangedPaths(ctx, repo, plans)
	if err := wrapMergeContextError(ctx, ctx.Err()); err != nil {
		return resolvedSuiteChecks{}, err
	}
	if hasProtectedHoldout {
		if !res.changedKnown {
			return resolvedSuiteChecks{}, deskkit.Problem("Не удалось определить изменённые файлы для проверки целостности защищённых путей holdout/canary.")
		}
		if err := CheckHoldoutIntegrity(approved, res.changedPaths); err != nil {
			return resolvedSuiteChecks{}, err
		}
	}
	if res.hasPathScoped {
		res.names, res.skippedByPaths = FilterChecksByPaths(approved, candidates, res.changedPaths)
		if len(res.skippedByPaths) > 0 {
			slog.DebugContext(ctx, "skipped merge checks by paths",
				"repo", repo.Key, "skipped_by_paths", res.skippedByPaths, "changed_files", len(res.changedPaths))
		}
	}
	return res, nil
}

func BuildIntegrationSuite[P any, R any](
	ctx context.Context,
	repo gitcheck.Repository,
	partData func(P, string) (string, []string), verify func(P, []R, string, string, string) (string, bool), missing func(string) error,
	targetHead string,
	plans []gitcheck.Integration,
	data json.RawMessage,
	isBatch bool,
) (Suite, error) {
	if err := wrapMergeContextError(ctx, ctx.Err()); err != nil {
		return Suite{}, err
	}
	if len(plans) == 0 {
		return Suite{}, deskkit.Problem("Не указаны ветки для проверки слияния.")
	}
	diffCmd, err := resolveDiffCommand(targetHead, isBatch)
	if err != nil {
		return Suite{}, err
	}
	var snapshot struct {
		Tasks []struct {
			Parts   []P
			History []R
		}
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return Suite{}, deskkit.BadRequest("Некорректный снимок состояния для проверки слияния.", err)
	}
	settings, err := LoadPolicy(repo)
	if err != nil {
		return Suite{}, err
	}
	approved := settings.Checks
	commitSet := make(map[string]struct{})
	shas := make([]string, 0, len(plans))
	for _, p := range plans {
		shas = append(shas, p.SHA)
		for _, c := range p.Commits {
			commitSet[c] = struct{}{}
		}
	}
	var names, verified []string
	commitTrees := make(map[string]string)
	for _, task := range snapshot.Tasks {
		for _, part := range task.Parts {
			partSHA, required := partData(part, repo.Key)
			if _, ok := commitSet[partSHA]; !ok {
				continue
			}
			for _, name := range required {
				switch MatchCheck(approved, name) {
				case CheckExact:
					names = append(names, name)
					continue
				case CheckMissing:
					return Suite{}, missing(name)
				}
				expectedTree, err := resolvePartTreeSHA(ctx, repo, partSHA, commitTrees)
				if err != nil {
					return Suite{}, err
				}
				key, ok := verify(part, task.History, repo.Key, name, expectedTree)
				if !ok {
					return Suite{}, deskkit.Problem(fmt.Sprintf("Нет успешной проверки «%s» на принятом коммите. Сверьте результат и версию.", name))
				}
				verified = append(verified, key)
			}
		}
	}
	slices.Sort(verified)
	if _, ok := approved["*"]; ok {
		names = append(names, "*")
	}
	names = append(names, PathScopedCheckNames(approved)...)
	names = append(names, AlwaysRunCheckNames(approved)...)
	slices.Sort(names)
	names = slices.Compact(names)
	candidates := slices.Clone(names)

	resolved, err := resolveSuiteChecks(ctx, repo, plans, approved, candidates)
	if err != nil {
		return Suite{}, err
	}
	if len(resolved.names) == 0 && len(resolved.skippedByPaths) == 0 {
		if err := verifyDocsOnlyDiff(ctx, repo, plans, missing); err != nil {
			return Suite{}, err
		}
	}
	commands := []string{diffCmd}
	scenarios := []string{"git diff --check"}
	for _, name := range resolved.names {
		commands = append(commands, approved[name].Command)
		scenarios = append(scenarios, name)
	}
	migrations, err := readMigrationConfig(ctx, repo, targetHead)
	if err != nil {
		return Suite{}, err
	}
	submittedTree, verifiedEvidence, err := resolveSuiteFastPathEvidence(ctx, repo, plans, data, approved["*"].AcceptVerified, isBatch, commitTrees)
	if err != nil {
		return Suite{}, err
	}
	id := buildSuiteID(
		approved, candidates, resolved.names, resolved.skippedByPaths,
		commands, shas, verified, resolved.changedPaths, resolved.changedKnown,
		resolved.hasPathScoped, targetHead, plans, isBatch, settings.ChecksTimeout, migrations.blob,
	)
	return Suite{
		Timeout:            settings.ChecksTimeout.Duration(),
		ID:                 id,
		Commands:           commands,
		Scenarios:          scenarios,
		SkippedByPaths:     resolved.skippedByPaths,
		AlwaysRunScenarios: alwaysRunSuiteScenarios(approved, resolved.names),
		VerifiedEvidence:   verifiedEvidence,
		SubmittedTreeSHA:   submittedTree,
		migrations:         &migrations,
	}, nil
}

func alwaysRunSuiteScenarios(approved map[string]mergepolicy.Check, names []string) []string {
	var out []string
	for _, name := range names {
		if mergepolicy.IsAlwaysRunCheck(approved[name]) {
			out = append(out, name)
		}
	}
	return out
}

func resolveSuiteFastPathEvidence(
	ctx context.Context,
	repo gitcheck.Repository,
	plans []gitcheck.Integration,
	data json.RawMessage,
	acceptVerified bool,
	isBatch bool,
	commitTrees map[string]string,
) (string, []VerifiedScenarioProof, error) {
	if isBatch || len(plans) != 1 {
		return "", nil, nil
	}
	submittedSHA := strings.TrimSpace(plans[0].SHA)
	if repo.Path == "" || !validSHA(submittedSHA) {
		return "", nil, nil
	}
	submittedTree, err := resolvePartTreeSHA(ctx, repo, submittedSHA, commitTrees)
	if err != nil {
		return "", nil, err
	}
	proofs := extractVerifiedScenarioProofs(data, repo.Key, submittedSHA, submittedTree, acceptVerified)
	return submittedTree, proofs, nil
}

func extractVerifiedScenarioProofs(
	data json.RawMessage,
	repoKey, submittedSHA, submittedTree string,
	acceptVerified bool,
) []VerifiedScenarioProof {
	if len(data) == 0 || !isValidGitOID(submittedTree) {
		return nil
	}
	var snap struct {
		Tasks []struct {
			Parts   []Part   `json:"parts"`
			History []Review `json:"history"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil
	}
	var out []VerifiedScenarioProof
	for _, task := range snap.Tasks {
		for _, part := range task.Parts {
			if part.State != "accepted" || part.Request <= 0 || len(part.Due) != 0 || part.Commits[repoKey] != submittedSHA {
				continue
			}
			for _, rev := range task.History {
				if rev.ID != part.Request || rev.Key != part.Key || rev.Decision != "approve" || rev.Commits[repoKey] != submittedSHA {
					continue
				}
				for _, ev := range rev.Evidence {
					if strings.TrimSpace(ev.Status) != openspec.EvidencePassed ||
						strings.TrimSpace(ev.SHA) != submittedSHA ||
						strings.TrimSpace(ev.TreeSHA) != submittedTree {
						continue
					}
					digest, err := eval.ValidateIsolatedScenarioReport(ev.Report, submittedSHA, submittedTree)
					if err != nil {
						continue
					}
					out = append(out, VerifiedScenarioProof{
						Scenario:       strings.TrimSpace(ev.Scenario),
						Command:        strings.TrimSpace(ev.Test),
						Status:         openspec.EvidencePassed,
						CommitSHA:      submittedSHA,
						TreeSHA:        submittedTree,
						EvidenceSHA256: digest,
						Dirty:          false,
						AcceptVerified: acceptVerified,
						Report:         strings.TrimSpace(ev.Report),
					})
				}
			}
		}
	}
	return out
}

func resolvePartTreeSHA(ctx context.Context, repo gitcheck.Repository, partSHA string, cache map[string]string) (string, error) {
	if repo.Path == "" || partSHA == "" {
		return "", nil
	}
	if tree, ok := cache[partSHA]; ok {
		return tree, nil
	}
	tree, err := repo.CommitTreeSHA(ctx, partSHA)
	if err != nil {
		if ctxErr := wrapMergeContextError(ctx, err); ctxErr != nil {
			return "", ctxErr
		}
		return "", deskkit.Problem("Не удалось определить tree_sha принятого коммита для сверки проверки.")
	}
	if tree == "" {
		return "", deskkit.Problem("Не удалось определить tree_sha принятого коммита для сверки проверки.")
	}
	cache[partSHA] = tree
	return tree, nil
}

type goTestPackageSpec struct {
	dir       string
	recursive bool
}

func splitSimpleShellCommand(raw string) ([]string, bool) {
	var args []string
	var cur strings.Builder
	inToken := false
	quote := byte(0)
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if quote == '\'' {
			if c == '\'' {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		if quote == '"' {
			if c == '"' {
				quote = 0
			} else if strings.ContainsRune("$`\\\n\r", rune(c)) {
				return nil, false
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		switch {
		case c == ' ' || c == '\t':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		case c == '\'' || c == '"':
			quote, inToken = c, true
		case strings.ContainsRune(";&|`$()<>\n\r*?[]~\\", rune(c)):
			return nil, false
		default:
			cur.WriteByte(c)
			inToken = true
		}
	}
	if quote != 0 {
		return nil, false
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args, len(args) > 0
}

func isSafeEnvAssignment(tok string) bool {
	k, v, ok := strings.Cut(tok, "=")
	if !ok || k == "" || k == "GOFLAGS" {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' || (i == 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && (c < '0' || c > '9') && !strings.ContainsRune("_-./:,", rune(c)) {
			return false
		}
	}
	return true
}

func goTestFlagSpec(flagName string) (takesValue, allowed bool) {
	switch flagName {
	case "-v", "-race", "-short", "-json", "-cover", "-failfast", "-fullpath", "-benchmem", "-trimpath":
		return false, true
	case "-run", "-skip", "-bench", "-count", "-timeout", "-p", "-parallel", "-cpu",
		"-vet", "-shuffle", "-list", "-fuzz", "-fuzztime", "-fuzzminimizetime",
		"-benchtime", "-covermode", "-mod":
		return true, true
	default:
		return false, false
	}
}

func parseGoTestPackageSpecs(cmd string) ([]goTestPackageSpec, bool) {
	tokens, ok := splitSimpleShellCommand(strings.TrimSpace(cmd))
	if !ok {
		return nil, false
	}
	idx := 0
	for idx < len(tokens) && isSafeEnvAssignment(tokens[idx]) {
		idx++
	}
	if idx+2 > len(tokens) || tokens[idx] != "go" || tokens[idx+1] != "test" {
		return nil, false
	}
	var specs []goTestPackageSpec
	for idx += 2; idx < len(tokens); {
		tok := tokens[idx]
		if tok == "--" || tok == "-args" {
			return nil, false
		}
		if strings.HasPrefix(tok, "-") {
			name, _, hasEq := strings.Cut(tok, "=")
			takesVal, allowed := goTestFlagSpec(name)
			if !allowed || (takesVal && !hasEq && idx+1 >= len(tokens)) {
				return nil, false
			}
			if takesVal && !hasEq {
				idx += 2
			} else {
				idx++
			}
			continue
		}
		spec, valid := parseRelativeGoPackageSpec(tok)
		if !valid {
			return nil, false
		}
		specs = append(specs, spec)
		idx++
	}
	return specs, len(specs) > 0
}

func parseRelativeGoPackageSpec(raw string) (goTestPackageSpec, bool) {
	if !strings.HasPrefix(raw, "./") || strings.Contains(raw, "\\") || strings.HasSuffix(raw, ".go") {
		return goTestPackageSpec{}, false
	}
	trimmed, recursive := strings.CutSuffix(raw, "/...")
	if !recursive && strings.Contains(trimmed, "...") {
		return goTestPackageSpec{}, false
	}
	cleaned := path.Clean(strings.TrimPrefix(trimmed, "./"))
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return goTestPackageSpec{}, false
	}
	return goTestPackageSpec{dir: cleaned, recursive: recursive}, true
}

func hasGlobalFastPathInvalidator(changedPaths []string) bool {
	for _, raw := range changedPaths {
		p := strings.TrimPrefix(path.Clean(strings.ReplaceAll(raw, "\\", "/")), "./")
		if p == "" || p == "." {
			continue
		}
		switch path.Base(p) {
		case "go.mod", "go.sum", "go.work", "go.work.sum":
			return true
		}
		if p == repoPolicyRelPath || strings.HasPrefix(p, ".vernier/") ||
			strings.HasPrefix(p, "sql/") || strings.Contains(p, "/sql/") || strings.HasSuffix(p, ".sql") ||
			p == "vendor" || strings.HasPrefix(p, "vendor/") {
			return true
		}
	}
	return false
}
