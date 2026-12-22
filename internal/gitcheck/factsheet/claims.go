package factsheet

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/gitcheck/gitcmd"
	"vernier/internal/langast"
)

const ClaimKindNonexistentPath = "nonexistent_path_claim"

var (
	backtickTokenRe = regexp.MustCompile("`([^`\r\n]{2,120})`")
	pathClaimRe     = regexp.MustCompile(`(?:^|[\s(` + "`" + `"'])([A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)+\.(?:go|ts|tsx|js|jsx|mjs|cjs|py|java|kt|swift|rs|sql|json|yaml|yml|md|mod|toml))`)
	symbolClaimRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)?$`)

	testCountPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b(\d+)\s+(?:unit\s+)?tests?\s+(?:passed|passing|green|ok)\b`),
		regexp.MustCompile(`(?i)\bpassed\s+(\d+)\s+(?:unit\s+)?tests?\b`),
		regexp.MustCompile(`(?i)\b(\d+)\s*/\s*\d+\s+tests?\s+(?:passed|ok)\b`),
		regexp.MustCompile(`(?i)прошл[оиа]\s+(\d+)\s+тест(?:ов|а)?\b`),
		regexp.MustCompile(`(?i)\b(\d+)\s+тест(?:ов|а)?\s+прошл[оиа]\b`),
	}
	broadTestClaimRe = regexp.MustCompile(`(?i)(?:все\s+тесты\s+(?:прошли|зелёные|зеленые|пройдены|успешны)|прошли\s+все\s+тесты|полный\s+прогон\s+тестов|all\s+(?:unit\s+)?tests?\s+pass(?:ed)?|full\s+test\s+suite\s+pass(?:ed)?)`)
	apiUnchangedRe   = regexp.MustCompile(`(?i)(?:api\s+не\s+менял(?:ся|ось)|api\s+не\s+изменял(?:ся|ось)|без\s+изменений\s+api|публичный\s+api\s+без\s+изменений|обратная\s+совместимость\s+сохранена|api\s+unchanged|no\s+(?:public\s+)?api\s+changes?|non-breaking|no\s+breaking\s+changes?|backwards?[\s-]+compatible)`)
)

func analyzeClaims(
	ctx context.Context,
	repo gitcmd.Repo,
	head string,
	body string,
	state *diffState,
	outcomes []EvalOutcomeInput,
	sheet *FactSheet,
) error {
	if strings.TrimSpace(body) == "" {
		return nil
	}

	// 1. Nonexistent path claims.
	pathMismatches, err := checkPathClaims(ctx, repo, head, body, state)
	if err != nil {
		return err
	}
	sheet.Claims = append(sheet.Claims, pathMismatches...)

	// 2. Backticked symbols not present in diff.
	sheet.Claims = append(sheet.Claims, checkSymbolClaims(body, state)...)

	// 3. Test count claim > actually passed tests.
	sheet.Claims = append(sheet.Claims, checkTestCountClaims(body, outcomes)...)

	// 4. Broad "all tests passed" claim with unevaluated changed packages.
	if len(sheet.ImpactEval.UnevaluatedChangedPackages) > 0 {
		if m := broadTestClaimRe.FindString(body); m != "" {
			sheet.Claims = append(sheet.Claims, ClaimMismatch{
				Kind:   "broad_test_claim_narrow_eval",
				Claim:  strings.TrimSpace(m),
				Detail: fmt.Sprintf("unevaluated changed packages: %s", strings.Join(sheet.ImpactEval.UnevaluatedChangedPackages, ", ")),
			})
		}
	}

	// 5. "API unchanged / non-breaking" claim contradicted by removed/signature_changed exports.
	if sheet.Surface.HasBreaking {
		if m := apiUnchangedRe.FindString(body); m != "" {
			sheet.Claims = append(sheet.Claims, ClaimMismatch{
				Kind:   "api_unchanged_contradicted",
				Claim:  strings.TrimSpace(m),
				Detail: "diff contains removed or signature-changed exported symbols",
			})
		}
	}

	slices.SortFunc(sheet.Claims, func(a, b ClaimMismatch) int {
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		return strings.Compare(a.Claim, b.Claim)
	})
	return nil
}

func checkPathClaims(ctx context.Context, repo gitcmd.Repo, head, body string, state *diffState) ([]ClaimMismatch, error) {
	claimed := extractClaimedPaths(body)
	if len(claimed) == 0 {
		return nil, nil
	}
	var toVerify []string
	for _, p := range claimed {
		if _, inDiff := state.fileByPath[p]; inDiff {
			continue
		}
		toVerify = append(toVerify, p)
	}
	if len(toVerify) == 0 {
		return nil, nil
	}
	args := append([]string{"ls-tree", "-z", "--name-only", head, "--"}, toVerify...)
	raw, err := gitCommandBytes(ctx, repo, args...)
	if err != nil {
		return nil, fmt.Errorf("factsheet: git ls-tree for claim paths failed: %w", err)
	}
	existing := map[string]bool{}
	for name := range strings.SplitSeq(string(raw), "\x00") {
		if name != "" {
			existing[name] = true
		}
	}
	var out []ClaimMismatch
	for _, p := range toVerify {
		if existing[p] {
			continue
		}
		out = append(out, ClaimMismatch{
			Kind:   ClaimKindNonexistentPath,
			Claim:  p,
			Detail: fmt.Sprintf("path %q does not exist in commit %s or its diff", p, shortSHA(head)),
		})
	}
	return out, nil
}

func extractClaimedPaths(body string) []string {
	matches := pathClaimRe.FindAllStringSubmatch(body, -1)
	seen := map[string]bool{}
	var out []string
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		p := strings.TrimPrefix(m[1], "./")
		if strings.Contains(p, "://") || !gitcmd.ValidPath(p) || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func checkSymbolClaims(body string, state *diffState) []ClaimMismatch {
	candidates := extractBacktickSymbols(body)
	if len(candidates) == 0 {
		return nil
	}
	diffCorpus := buildDiffSymbolCorpus(state)
	var out []ClaimMismatch
	for _, sym := range candidates {
		if symbolPresentInDiff(sym, diffCorpus) {
			continue
		}
		out = append(out, ClaimMismatch{
			Kind:   "symbol_not_in_diff",
			Claim:  sym,
			Detail: fmt.Sprintf("symbol %q was not found in changed files of the diff", sym),
		})
	}
	return out
}

func extractBacktickSymbols(body string) []string {
	matches := backtickTokenRe.FindAllStringSubmatch(body, -1)
	seen := map[string]bool{}
	var out []string
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		tok := strings.TrimSpace(m[1])
		tok = strings.TrimSuffix(tok, "()")
		if !looksLikeCodeSymbol(tok) || seen[tok] {
			continue
		}
		seen[tok] = true
		out = append(out, tok)
	}
	slices.Sort(out)
	return out
}

func looksLikeCodeSymbol(tok string) bool {
	if len(tok) < 3 || !symbolClaimRe.MatchString(tok) {
		return false
	}
	if isKnownFileExt(tok) {
		return false
	}
	// Require CamelCase, PascalCase, or qualified Type.Member to avoid flagging plain prose/flags/env vars.
	hasUpper := false
	hasLower := false
	for i := range len(tok) {
		c := tok[i]
		if c >= 'A' && c <= 'Z' {
			hasUpper = true
		} else if c >= 'a' && c <= 'z' {
			hasLower = true
		}
	}
	if hasUpper && hasLower {
		return true
	}
	return strings.Contains(tok, ".") && hasLower
}

func isKnownFileExt(tok string) bool {
	switch strings.ToLower(path.Ext(tok)) {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".py", ".java", ".kt", ".swift", ".rs", ".sql", ".json", ".yaml", ".yml", ".md", ".mod", ".toml":
		return true
	default:
		return false
	}
}

type diffSymbolCorpus struct {
	knownSymbols map[string]bool
	texts        []string
}

func buildDiffSymbolCorpus(state *diffState) diffSymbolCorpus {
	corpus := diffSymbolCorpus{
		knownSymbols: map[string]bool{},
		texts:        make([]string, 0, len(state.files)*2),
	}
	addOutline := func(out langast.FileOutline) {
		var walk func([]langast.SymbolOutline)
		walk = func(list []langast.SymbolOutline) {
			for _, s := range list {
				if s.Name != "" {
					corpus.knownSymbols[s.Name] = true
				}
				if s.Qualified != "" {
					corpus.knownSymbols[s.Qualified] = true
				}
				walk(s.Children)
			}
		}
		walk(out.Symbols)
	}
	for i := range state.files {
		cf := &state.files[i]
		if cf.hasBeforeOutline {
			addOutline(cf.beforeOutline)
		}
		if cf.hasAfterOutline {
			addOutline(cf.afterOutline)
		}
		if len(cf.beforeSrc) > 0 && !isBinaryBytes(cf.beforeSrc) {
			corpus.texts = append(corpus.texts, string(cf.beforeSrc))
		}
		if len(cf.afterSrc) > 0 && !isBinaryBytes(cf.afterSrc) {
			corpus.texts = append(corpus.texts, string(cf.afterSrc))
		}
	}
	return corpus
}

func symbolPresentInDiff(sym string, corpus diffSymbolCorpus) bool {
	if corpus.knownSymbols[sym] {
		return true
	}
	_, member, hasDot := strings.Cut(sym, ".")
	if hasDot && corpus.knownSymbols[member] {
		return true
	}
	for _, txt := range corpus.texts {
		if countWordOccurrences(txt, sym) > 0 {
			return true
		}
		if hasDot && member != "" && countWordOccurrences(txt, member) > 0 {
			return true
		}
	}
	return false
}

func checkTestCountClaims(body string, outcomes []EvalOutcomeInput) []ClaimMismatch {
	passedByKey := make(map[string]int, len(outcomes))
	hasMeasuredTests := false
	for _, out := range outcomes {
		if out.TestsPassed > 0 || out.TestsRun > 0 {
			hasMeasuredTests = true
		}
		passed := 0
		if out.TestsPassed > 0 {
			passed = out.TestsPassed
		} else if out.Passed && out.TestsRun > 0 && out.TestsFailed == 0 {
			passed = max(out.TestsRun-out.TestsSkipped, 0)
		}
		key := evalOutcomeDedupKey(out)
		if passed > passedByKey[key] {
			passedByKey[key] = passed
		}
	}
	if !hasMeasuredTests {
		return nil
	}
	actualPassed := 0
	for _, n := range passedByKey {
		actualPassed += n
	}
	maxClaimed := 0
	maxPhrase := ""
	for _, re := range testCountPatterns {
		for _, m := range re.FindAllStringSubmatch(body, -1) {
			if len(m) < 2 {
				continue
			}
			n, err := strconv.Atoi(m[1])
			if err == nil && n > maxClaimed {
				maxClaimed = n
				maxPhrase = strings.TrimSpace(m[0])
			}
		}
	}
	if maxClaimed > actualPassed {
		return []ClaimMismatch{{
			Kind:   "test_count_mismatch",
			Claim:  maxPhrase,
			Detail: fmt.Sprintf("body claims %d passed tests, but recorded evaluations passed %d", maxClaimed, actualPassed),
		}}
	}
	return nil
}

func evalOutcomeDedupKey(out EvalOutcomeInput) string {
	cmd := strings.Join(strings.Fields(out.Command), " ")
	var pkgs []string
	if len(out.Packages) > 0 {
		pkgs = make([]string, 0, len(out.Packages))
		for _, p := range out.Packages {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				pkgs = append(pkgs, trimmed)
			}
		}
		slices.Sort(pkgs)
		pkgs = slices.Compact(pkgs)
	}
	return cmd + "\x00" + strings.Join(pkgs, "\x00")
}

// FilterNonexistentPathClaims separates nonexistent_path_claim entries that correspond
// to confirmed deleted prototype files from remaining claim mismatches.
func FilterNonexistentPathClaims(claims []ClaimMismatch, deletedNewPaths map[string]bool) (remaining, suppressed []ClaimMismatch) {
	if len(claims) == 0 {
		return nil, nil
	}
	for _, c := range claims {
		if c.Kind == ClaimKindNonexistentPath && deletedNewPaths[strings.TrimPrefix(strings.TrimSpace(c.Claim), "./")] {
			suppressed = append(suppressed, c)
			continue
		}
		remaining = append(remaining, c)
	}
	return remaining, suppressed
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
