package coordinator

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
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

var (
	languageMarkdownParser = goldmark.DefaultParser()
	languageURL            = regexp.MustCompile(`(?i)(?:[a-z][a-z0-9+.-]*://|mailto:|www\.)[^\s<>]+`)
	languageToken          = regexp.MustCompile(`-{0,2}[\pL\pM\pN_]+(?:[./-][\pL\pM\pN_]+)*`)
)

// CheckTextLanguage reports a likely script mismatch in Markdown prose. It accepts
// mixed text containing the expected script and text with too few letters to judge.
// Languages sharing a script are indistinguishable by this check. An empty locale
// disables the check, and an unsupported locale returns an error.
func CheckTextLanguage(input, expectedLanguage string) error {
	if strings.TrimSpace(expectedLanguage) == "" {
		return nil
	}
	locale, ok := matchChiefLocale(normalizeChiefLocaleTag(expectedLanguage))
	if !ok {
		return fmt.Errorf("unsupported expected language %q", expectedLanguage)
	}
	script := languageScript(locale)
	source := []byte(input)
	root := languageMarkdownParser.Parse(text.NewReader(source))
	var expected, other int
	_ = ast.Walk(root, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := node.(type) {
		case *ast.CodeBlock, *ast.FencedCodeBlock, *ast.CodeSpan, *ast.AutoLink, *ast.RawHTML, *ast.HTMLBlock:
			return ast.WalkSkipChildren, nil
		case *ast.Text:
			matches, others := countLanguageLetters(string(n.Value(source)), script)
			expected += matches
			other += others
		}
		if expected > 0 {
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	const minLettersForMismatch = 3
	if expected == 0 && other >= minLettersForMismatch {
		return fmt.Errorf("expected prose in %s (%s)", chiefLanguageDisplayName(locale), locale)
	}
	return nil
}

func languageScript(locale string) []*unicode.RangeTable {
	switch locale {
	case "ru":
		return []*unicode.RangeTable{unicode.Cyrillic}
	case "zh-CN":
		return []*unicode.RangeTable{unicode.Han}
	case "ja":
		return []*unicode.RangeTable{unicode.Han, unicode.Hiragana, unicode.Katakana}
	case "ko":
		return []*unicode.RangeTable{unicode.Hangul}
	default:
		return []*unicode.RangeTable{unicode.Latin}
	}
}

func countLanguageLetters(prose string, script []*unicode.RangeTable) (expected, other int) {
	prose = languageURL.ReplaceAllString(prose, " ")
	for _, token := range languageToken.FindAllString(prose, -1) {
		if isLanguageIdentifier(token) {
			continue
		}
		for _, r := range token {
			if !unicode.IsLetter(r) {
				continue
			}
			if unicode.IsOneOf(script, r) {
				expected++
			} else {
				other++
			}
		}
	}
	return expected, other
}

func isLanguageIdentifier(token string) bool {
	if strings.HasPrefix(token, "-") || strings.ContainsAny(token, "_./") {
		return true
	}
	var last rune
	allUpperLatin := len(token) > 1
	for _, r := range token {
		if unicode.IsNumber(r) || (unicode.IsLower(last) && unicode.IsUpper(r)) {
			return true
		}
		allUpperLatin = allUpperLatin && unicode.Is(unicode.Latin, r) && unicode.IsUpper(r)
		last = r
	}
	return allUpperLatin
}
