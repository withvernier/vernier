package reviewpolicy

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

const (
	LanguageEnforceOff   = "off"
	LanguageEnforceWarn  = "warn"
	LanguageEnforceBlock = "block"
)

// LanguagesConfig defines the languages section of .vernier/policy.yaml.
// An empty locale leaves that language to the caller's defaults.
type LanguagesConfig struct {
	Document      string `yaml:"document"`
	Communication string `yaml:"communication"`
	Enforce       string `yaml:"enforce"`
}

// DefaultLanguagesConfig preserves the caller's language defaults with enforcement off.
func DefaultLanguagesConfig() LanguagesConfig {
	return LanguagesConfig{Enforce: LanguageEnforceOff}
}

// ParseLanguagesConfig normalizes configured locales and validates the enforcement mode.
func ParseLanguagesConfig(raw LanguagesConfig) (LanguagesConfig, error) {
	cfg := DefaultLanguagesConfig()
	var err error
	if cfg.Document, err = parsePolicyLocale("document", raw.Document); err != nil {
		return LanguagesConfig{}, err
	}
	if cfg.Communication, err = parsePolicyLocale("communication", raw.Communication); err != nil {
		return LanguagesConfig{}, err
	}
	switch mode := strings.ToLower(strings.TrimSpace(raw.Enforce)); mode {
	case "":
	case LanguageEnforceOff, LanguageEnforceWarn, LanguageEnforceBlock:
		cfg.Enforce = mode
	default:
		return LanguagesConfig{}, fmt.Errorf("invalid languages.enforce %q (expected off, warn, or block)", raw.Enforce)
	}
	return cfg, nil
}

var policyLocaleTag = regexp.MustCompile(`^[a-z]{2}(?:[-_][a-z0-9]{2,8})*$`)

func parsePolicyLocale(field, raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	tag := policyLocaleWithoutSuffix(raw)
	if policyLocaleTag.MatchString(tag) {
		if locale, _ := matchPolicyLocale(tag); locale != "" {
			return locale, nil
		}
	}
	return "", fmt.Errorf("unsupported languages.%s locale %q", field, raw)
}

func policyLocaleWithoutSuffix(raw string) string {
	tag := strings.ToLower(strings.TrimSpace(raw))
	tag, _, _ = strings.Cut(tag, "@")
	tag, _, _ = strings.Cut(tag, ".")
	return tag
}

func matchPolicyLocale(tag string) (locale, displayName string) {
	primary, _, _ := strings.Cut(strings.ReplaceAll(tag, "_", "-"), "-")
	switch primary {
	case "en":
		return "en", "English"
	case "ru":
		return "ru", "Russian"
	case "zh":
		return "zh-CN", "Simplified Chinese"
	case "ja", "jp":
		return "ja", "Japanese"
	case "de":
		return "de", "German"
	case "es":
		return "es", "Spanish"
	case "fr":
		return "fr", "French"
	case "ko":
		return "ko", "Korean"
	case "pt":
		return "pt-BR", "Brazilian Portuguese"
	default:
		return "", ""
	}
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
	locale, displayName := matchPolicyLocale(strings.TrimSpace(policyLocaleWithoutSuffix(expectedLanguage)))
	if locale == "" {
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
		return fmt.Errorf("expected prose in %s (%s)", displayName, locale)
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
