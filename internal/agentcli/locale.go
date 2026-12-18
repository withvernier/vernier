package agentcli

import (
	"os"
	"strings"

	"vernier/internal/i18n"
)

// ResolveCLILocale determines the active CLI locale from an explicit flag value or VRN_LANG.
// When neither is set, it preserves the existing Russian CLI default for backward compatibility.
func ResolveCLILocale(explicit string) i18n.Locale {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return i18n.NormalizeLocale(trimmed)
	}
	if envLang := strings.TrimSpace(os.Getenv("VRN_LANG")); envLang != "" {
		return i18n.NormalizeLocale(envLang)
	}
	return i18n.LocaleRU
}

// ExtractLangFlag scans leading CLI flags (before the first command token or "--")
// and returns the value of -lang / --lang if present.
func ExtractLangFlag(args []string) string {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return ""
		}
		if arg == "-lang" || arg == "--lang" {
			if i+1 < len(args) {
				return args[i+1]
			}
			return ""
		}
		if val, ok := strings.CutPrefix(arg, "-lang="); ok {
			return val
		}
		if val, ok := strings.CutPrefix(arg, "--lang="); ok {
			return val
		}
		if arg == "-port" || arg == "--port" {
			i++
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			return ""
		}
	}
	return ""
}

// LocalizeUsageHeader replaces the default Russian "Использование:" header in help text
// with the localized usage label for loc.
func LocalizeUsageHeader(loc i18n.Locale, text string) string {
	if loc == i18n.LocaleRU {
		return text
	}
	const ruHeader = "Использование:"
	if strings.HasPrefix(text, ruHeader) {
		return i18n.T(loc, "cli.usage.label") + ":" + strings.TrimPrefix(text, ruHeader)
	}
	return text
}
