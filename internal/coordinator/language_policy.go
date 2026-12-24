package coordinator

import (
	"fmt"
	"strings"

	"vernier/internal/desk/reviewpolicy"
)

// FormatDualLanguageDirective builds prompt guidance for the supplied documentation and
// communication locales. Empty or unsupported locales omit the corresponding rule.
func FormatDualLanguageDirective(documentLanguage, communicationLanguage string) string {
	var rules []string
	if locale, ok := matchChiefLocale(normalizeChiefLocaleTag(documentLanguage)); ok {
		rules = append(rules, fmt.Sprintf("- Write project documentation (ADRs, OpenSpec, and other docs) in %s (%s) as required by document_language.", chiefLanguageDisplayName(locale), locale))
	}
	if locale, ok := matchChiefLocale(normalizeChiefLocaleTag(communicationLanguage)); ok {
		rules = append(rules, fmt.Sprintf("- Use %s (%s) for replies, submit reports, questions, progress updates, and plan rows as required by communication_language.", chiefLanguageDisplayName(locale), locale))
	}
	if len(rules) == 0 {
		return ""
	}
	return strings.Join(append(rules, "- Keep code identifiers, file paths, CLI flags, and structured field names unchanged."), "\n")
}

// CheckTextLanguage delegates the Markdown prose check to the shared review policy.
func CheckTextLanguage(input, expectedLanguage string) error {
	return reviewpolicy.CheckTextLanguage(input, expectedLanguage)
}
