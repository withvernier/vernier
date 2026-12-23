package reviewpolicy

import (
	"fmt"
	"regexp"
	"strings"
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
	tag := strings.ToLower(strings.TrimSpace(raw))
	if tag == "" {
		return "", nil
	}
	tag, _, _ = strings.Cut(tag, "@")
	tag, _, _ = strings.Cut(tag, ".")
	if policyLocaleTag.MatchString(tag) {
		primary, _, _ := strings.Cut(strings.ReplaceAll(tag, "_", "-"), "-")
		switch primary {
		case "en", "ru", "de", "es", "fr", "ko":
			return primary, nil
		case "zh":
			return "zh-CN", nil
		case "ja", "jp":
			return "ja", nil
		case "pt":
			return "pt-BR", nil
		}
	}
	return "", fmt.Errorf("unsupported languages.%s locale %q", field, raw)
}
