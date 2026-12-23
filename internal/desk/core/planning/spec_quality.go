package planning

import (
	"fmt"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"vernier/internal/desk/core/action"
	"vernier/internal/openspec"
	"vernier/internal/openspec/erosion"
)

const (
	// MinLargePartProdPaths is the production-path threshold at which a plan
	// part is treated as large for advisory spec-quality diagnostics.
	MinLargePartProdPaths = 4
	// MinSpecTextRunes is the minimum trimmed rune count for an acceptable
	// high-risk or large plan part description.
	MinSpecTextRunes = 24

	SpecQualityReasonVagueText     = "vague_or_short_text"
	SpecQualityReasonMissingChecks = "missing_required_checks"
)

// SpecQualityWarning describes a non-blocking advisory gap in a plan part's
// specification wording or verification checks.
type SpecQualityWarning struct {
	Code       string   `json:"code"`
	Part       string   `json:"part"`
	Path       string   `json:"path"`
	Message    string   `json:"message"`
	Suggestion string   `json:"suggestion"`
	Reasons    []string `json:"reasons,omitempty"`
	ProdPaths  int      `json:"prod_paths,omitempty"`
	HighRisk   bool     `json:"high_risk,omitempty"`
	Blocking   bool     `json:"blocking"`
}

// ToPreflightWarning converts the advisory warning into the shared preflight format.
func (w SpecQualityWarning) ToPreflightWarning() openspec.PlanPreflightWarning {
	return openspec.PlanPreflightWarning{
		Code:       w.Code,
		Part:       w.Part,
		Path:       w.Path,
		Message:    w.Message,
		Suggestion: w.Suggestion,
		FileCount:  w.ProdPaths,
	}
}

// EvaluatePlanSpecQuality checks high-risk and large plan parts for vague or
// underspecified descriptions and missing -check commands.
func EvaluatePlanSpecQuality(rows []action.Criteria) []SpecQualityWarning {
	if len(rows) == 0 {
		return nil
	}
	var warnings []SpecQualityWarning
	for i, row := range rows {
		prodPaths, firstRiskPath := collectProdPaths(row.Paths)
		isLarge := len(prodPaths) >= MinLargePartProdPaths
		isHighRisk := firstRiskPath != ""
		if !isLarge && !isHighRisk {
			continue
		}

		vagueText := isVagueOrShortSpecText(row.Text)
		missingChecks := !hasVerifiableChecks(row.RequiredChecks)
		if !vagueText && !missingChecks {
			continue
		}

		partKey := "R" + strconv.Itoa(i+1)
		targetPath := firstRiskPath
		if targetPath == "" && len(prodPaths) > 0 {
			targetPath = prodPaths[0]
		}
		reasons := buildSpecQualityReasons(vagueText, missingChecks)
		warnings = append(warnings, SpecQualityWarning{
			Code:       SpecQualityGapCode,
			Part:       partKey,
			Path:       targetPath,
			Message:    formatSpecQualityMessage(partKey, len(prodPaths), isLarge, isHighRisk, vagueText, missingChecks),
			Suggestion: formatSpecQualitySuggestion(vagueText, missingChecks),
			Reasons:    reasons,
			ProdPaths:  len(prodPaths),
			HighRisk:   isHighRisk,
			Blocking:   false,
		})
	}
	return warnings
}

// SpecQualityPreflightWarnings evaluates plan spec quality and converts all
// advisory findings into openspec.PlanPreflightWarning entries.
func SpecQualityPreflightWarnings(rows []action.Criteria) []openspec.PlanPreflightWarning {
	findings := EvaluatePlanSpecQuality(rows)
	if len(findings) == 0 {
		return nil
	}
	out := make([]openspec.PlanPreflightWarning, len(findings))
	for i, w := range findings {
		out[i] = w.ToPreflightWarning()
	}
	return out
}

func collectProdPaths(rawPaths []string) (prodPaths []string, firstRiskPath string) {
	seen := make(map[string]bool, len(rawPaths))
	for _, raw := range rawPaths {
		clean := normalizeSpecPath(raw)
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		if erosion.ClassifyScope(clean) == "test" {
			continue
		}
		prodPaths = append(prodPaths, clean)
		if firstRiskPath == "" && isSecurityPerimeterPath(clean) {
			firstRiskPath = clean
		}
	}
	return prodPaths, firstRiskPath
}

func normalizeSpecPath(raw string) string {
	norm := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if norm == "" {
		return ""
	}
	norm = strings.TrimSuffix(norm, "/")
	if norm == "" || norm == "." {
		return ""
	}
	clean := path.Clean(norm)
	if clean == "." || clean == "/" {
		return ""
	}
	return strings.TrimPrefix(clean, "./")
}

func isSecurityPerimeterPath(clean string) bool {
	lower := strings.ToLower(clean)
	wrapped := "/" + strings.Trim(lower, "/") + "/"
	for _, segment := range []string{
		"/auth/",
		"/routes/",
		"/hook/",
		"/pgops/",
		"/testguard/",
		"/knowledge/",
	} {
		if strings.Contains(wrapped, segment) {
			return true
		}
	}
	return strings.Contains(lower, "backup")
}

func hasVerifiableChecks(checks []string) bool {
	for _, raw := range checks {
		if strings.TrimSpace(raw) != "" {
			return true
		}
	}
	return false
}

func isVagueOrShortSpecText(raw string) bool {
	text := collapseWhitespace(raw)
	if utf8.RuneCountInString(text) < MinSpecTextRunes {
		return true
	}
	lower := strings.ToLower(text)
	tokens := tokenizeWords(lower)
	if !containsVagueTerm(tokens) {
		return false
	}
	return !hasObservableCriterion(lower, tokens)
}

func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func tokenizeWords(lower string) []string {
	return strings.FieldsFunc(lower, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

var vagueTokenPrefixes = []string{
	"улучш",
	"почин",
	"поправ",
	"исправ",
	"рефактор",
	"отрефактор",
	"доработ",
	"оптимиз",
	"обнов",
	"причес",
	"очист",
}

var vagueExactTokens = map[string]struct{}{
	"improve":      {},
	"improved":     {},
	"improving":    {},
	"improvement":  {},
	"improvements": {},
	"fix":          {},
	"fixed":        {},
	"fixing":       {},
	"fixes":        {},
	"bugfix":       {},
	"refactor":     {},
	"refactored":   {},
	"refactoring":  {},
	"cleanup":      {},
	"clean":        {},
	"optimize":     {},
	"optimizing":   {},
	"optimization": {},
	"enhance":      {},
	"enhancing":    {},
	"enhancement":  {},
	"update":       {},
	"updating":     {},
	"tweak":        {},
	"polish":       {},
	"rework":       {},
	"adjust":       {},
}

func containsVagueTerm(tokens []string) bool {
	for _, tok := range tokens {
		if _, ok := vagueExactTokens[tok]; ok {
			return true
		}
		for _, prefix := range vagueTokenPrefixes {
			if strings.HasPrefix(tok, prefix) {
				return true
			}
		}
	}
	return false
}

var observableSubstrings = []string{
	"->",
	"=>",
	"<=",
	">=",
	"==",
	"!=",
	"out-of-scope",
	"out of scope",
	"вне области",
	"вне скоупа",
	"не допуска",
	"exit code",
}

var observableTokenPrefixes = []string{
	"возвраща",
	"отклоня",
	"запреща",
	"запрет",
	"разреша",
	"разреш",
	"блокиру",
	"блокир",
	"проверя",
	"валидир",
	"гарантир",
	"выдаёт",
	"выдает",
	"выдавать",
	"сохраня",
	"логиру",
	"критери",
	"сценари",
	"ожидаем",
	"должен",
	"должна",
	"должны",
	"должно",
	"тест",
}

var observableExactTokens = map[string]struct{}{
	"returns":   {},
	"return":    {},
	"rejects":   {},
	"reject":    {},
	"denies":    {},
	"deny":      {},
	"allows":    {},
	"allow":     {},
	"blocks":    {},
	"block":     {},
	"verifies":  {},
	"verify":    {},
	"validates": {},
	"validate":  {},
	"ensures":   {},
	"ensure":    {},
	"must":      {},
	"should":    {},
	"expect":    {},
	"expected":  {},
	"assert":    {},
	"test":      {},
	"tests":     {},
	"when":      {},
	"then":      {},
	"given":     {},
}

func hasObservableCriterion(lower string, tokens []string) bool {
	for _, marker := range observableSubstrings {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	for _, r := range lower {
		if unicode.IsDigit(r) {
			return true
		}
	}
	for _, tok := range tokens {
		if _, ok := observableExactTokens[tok]; ok {
			return true
		}
		for _, prefix := range observableTokenPrefixes {
			if strings.HasPrefix(tok, prefix) {
				return true
			}
		}
	}
	return false
}

func buildSpecQualityReasons(vagueText, missingChecks bool) []string {
	var reasons []string
	if vagueText {
		reasons = append(reasons, SpecQualityReasonVagueText)
	}
	if missingChecks {
		reasons = append(reasons, SpecQualityReasonMissingChecks)
	}
	return reasons
}

func formatSpecQualityMessage(partKey string, prodCount int, isLarge, isHighRisk, vagueText, missingChecks bool) string {
	var triggers []string
	if isHighRisk {
		triggers = append(triggers, "периметр безопасности")
	}
	if isLarge {
		triggers = append(triggers, fmt.Sprintf("крупный объём: %d prod-путей", prodCount))
	}
	var gaps []string
	if vagueText {
		gaps = append(gaps, "формулировка слишком короткая или расплывчатая без наблюдаемого критерия")
	}
	if missingChecks {
		gaps = append(gaps, "отсутствуют проверяемые команды -check")
	}
	return fmt.Sprintf(
		"Проверка качества постановки: часть %s (%s) — %s",
		partKey,
		strings.Join(triggers, "; "),
		strings.Join(gaps, " и "),
	)
}

func formatSpecQualitySuggestion(vagueText, missingChecks bool) string {
	switch {
	case vagueText && missingChecks:
		return "Укажите наблюдаемый критерий приёмки, контрольный случай, границы Out-of-Scope и добавьте проверяемые команды -check."
	case vagueText:
		return "Уточните формулировку части: укажите наблюдаемый критерий приёмки, контрольный случай и границы Out-of-Scope."
	default:
		return "Добавьте проверяемые команды -check и убедитесь, что в описании зафиксированы наблюдаемый критерий приёмки, контрольный случай и границы Out-of-Scope."
	}
}
