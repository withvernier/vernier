package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
)

//go:embed locales/*.json
var localesFS embed.FS

// Locale identifies a canonical Vernier catalog language tag.
type Locale = string

const (
	LocaleEN   Locale = "en"
	LocaleRU   Locale = "ru"
	LocaleZHCN Locale = "zh-CN"
	LocaleJA   Locale = "ja"
	LocaleDE   Locale = "de"
	LocaleES   Locale = "es"
	LocaleFR   Locale = "fr"
	LocaleKO   Locale = "ko"
	LocalePTBR Locale = "pt-BR"

	// DefaultLocale is the canonical fallback locale for all catalogs.
	DefaultLocale Locale = LocaleEN
)

var supportedOrder = []Locale{
	LocaleEN,
	LocaleRU,
	LocaleZHCN,
	LocaleJA,
	LocaleDE,
	LocaleES,
	LocaleFR,
	LocaleKO,
	LocalePTBR,
}

var catalogs map[Locale]map[string]string

func init() {
	loaded, err := loadEmbeddedCatalogs(localesFS)
	if err != nil {
		panic("i18n: load embedded catalogs: " + err.Error())
	}
	catalogs = loaded
}

func loadEmbeddedCatalogs(fsys fs.FS) (map[Locale]map[string]string, error) {
	out := make(map[Locale]map[string]string, len(supportedOrder))
	for _, loc := range supportedOrder {
		raw, err := fs.ReadFile(fsys, path.Join("locales", loc+".json"))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", loc, err)
		}
		var entries map[string]string
		if err := json.Unmarshal(raw, &entries); err != nil {
			return nil, fmt.Errorf("parse %s: %w", loc, err)
		}
		out[loc] = entries
	}
	return out, nil
}

// SupportedLocales returns a copy of the canonical supported locale list.
func SupportedLocales() []Locale {
	out := make([]Locale, len(supportedOrder))
	copy(out, supportedOrder)
	return out
}

// IsSupported reports whether loc is one of the canonical supported locales.
func IsSupported(loc Locale) bool {
	return slices.Contains(supportedOrder, loc)
}

// Keys returns the sorted list of canonical message keys from the default catalog.
func Keys() []string {
	base := catalogs[DefaultLocale]
	keys := make([]string, 0, len(base))
	for k := range base {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// Lookup returns a message directly from the requested (or normalized) locale without fallback.
func Lookup(locale Locale, key string) (string, bool) {
	cat, ok := catalogs[locale]
	if !ok {
		cat = catalogs[NormalizeLocale(locale)]
	}
	val, exists := cat[key]
	if !exists || val == "" {
		return "", false
	}
	return val, true
}

// MatchLocale maps raw locale tags (such as "ru_RU.UTF-8", "zh-Hans", "pt_BR", "en-US")
// to a canonical supported Locale. Returns ("", false) for empty, POSIX, or unknown tags.
func MatchLocale(raw string) (Locale, bool) {
	tag := cleanLocaleTag(raw)
	if tag == "" || tag == "c" || tag == "posix" {
		return "", false
	}
	primary, _, _ := strings.Cut(tag, "-")
	switch primary {
	case "en":
		return LocaleEN, true
	case "ru":
		return LocaleRU, true
	case "zh":
		return LocaleZHCN, true
	case "ja", "jp":
		return LocaleJA, true
	case "de":
		return LocaleDE, true
	case "es":
		return LocaleES, true
	case "fr":
		return LocaleFR, true
	case "ko":
		return LocaleKO, true
	case "pt":
		return LocalePTBR, true
	default:
		return "", false
	}
}

// NormalizeLocale maps raw to a canonical supported Locale, falling back to DefaultLocale.
func NormalizeLocale(raw string) Locale {
	if loc, ok := MatchLocale(raw); ok {
		return loc
	}
	return DefaultLocale
}

// FromEnv resolves the active locale from environment variables in precedence order:
// VRN_LANG -> LC_ALL -> LC_MESSAGES -> LANG -> DefaultLocale.
func FromEnv() Locale {
	return FromLookupEnv(os.LookupEnv)
}

// FromLookupEnv resolves a locale using a custom environment lookup function.
func FromLookupEnv(lookup func(string) (string, bool)) Locale {
	if lookup == nil {
		return DefaultLocale
	}
	for _, envName := range []string{"VRN_LANG", "LC_ALL", "LC_MESSAGES", "LANG"} {
		raw, ok := lookup(envName)
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if isPOSIXTag(trimmed) {
			return DefaultLocale
		}
		if loc, matched := MatchLocale(trimmed); matched {
			return loc
		}
	}
	return DefaultLocale
}

type acceptCandidate struct {
	tag string
	q   float64
}

// FromAcceptLanguage selects the highest-priority supported locale from an HTTP Accept-Language header.
func FromAcceptLanguage(header string) Locale {
	if strings.TrimSpace(header) == "" {
		return DefaultLocale
	}
	var candidates []acceptCandidate
	for part := range strings.SplitSeq(header, ",") {
		cand, ok := parseAcceptItem(part)
		if ok {
			candidates = append(candidates, cand)
		}
	}
	if len(candidates) == 0 {
		return DefaultLocale
	}
	slices.SortStableFunc(candidates, func(a, b acceptCandidate) int {
		switch {
		case a.q > b.q:
			return -1
		case a.q < b.q:
			return 1
		default:
			return 0
		}
	})
	for _, cand := range candidates {
		if cand.tag == "*" {
			return DefaultLocale
		}
		if loc, ok := MatchLocale(cand.tag); ok {
			return loc
		}
	}
	return DefaultLocale
}

// T translates key for locale with optional {name} placeholder substitution.
// Args may be a single map[string]string, a single map[string]any, or alternating key/value pairs.
// Falls back deterministically to DefaultLocale ("en") and finally to key itself.
func T(locale Locale, key string, args ...any) string {
	tmpl := resolveTemplate(locale, key)
	if len(args) == 0 || !strings.Contains(tmpl, "{") {
		return tmpl
	}
	params := collectParams(args)
	if len(params) == 0 {
		return tmpl
	}
	return formatPlaceholders(tmpl, params)
}

func resolveTemplate(locale Locale, key string) string {
	cat, ok := catalogs[locale]
	if !ok {
		cat = catalogs[NormalizeLocale(locale)]
	}
	if msg, exists := cat[key]; exists && msg != "" {
		return msg
	}
	if fallback, exists := catalogs[DefaultLocale][key]; exists && fallback != "" {
		return fallback
	}
	return key
}

func collectParams(args []any) map[string]string {
	if len(args) == 1 {
		switch m := args[0].(type) {
		case map[string]string:
			return m
		case map[string]any:
			out := make(map[string]string, len(m))
			for k, v := range m {
				out[k] = fmt.Sprint(v)
			}
			return out
		default:
			return nil
		}
	}
	out := make(map[string]string, len(args)/2)
	for i := 0; i+1 < len(args); i += 2 {
		k, ok := args[i].(string)
		if !ok || k == "" {
			continue
		}
		out[k] = fmt.Sprint(args[i+1])
	}
	return out
}

func formatPlaceholders(tmpl string, params map[string]string) string {
	var b strings.Builder
	b.Grow(len(tmpl) + 16)
	for i := 0; i < len(tmpl); {
		open := strings.IndexByte(tmpl[i:], '{')
		if open < 0 {
			b.WriteString(tmpl[i:])
			break
		}
		b.WriteString(tmpl[i : i+open])
		start := i + open
		closeRel := strings.IndexByte(tmpl[start+1:], '}')
		if closeRel < 0 {
			b.WriteString(tmpl[start:])
			break
		}
		name := tmpl[start+1 : start+1+closeRel]
		if val, ok := params[name]; ok {
			b.WriteString(val)
		} else {
			b.WriteString(tmpl[start : start+1+closeRel+1])
		}
		i = start + 1 + closeRel + 1
	}
	return b.String()
}

func cleanLocaleTag(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if cut, _, ok := strings.Cut(s, "@"); ok {
		s = cut
	}
	if cut, _, ok := strings.Cut(s, "."); ok {
		s = cut
	}
	s = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), "_", "-")
	return s
}

func isPOSIXTag(raw string) bool {
	tag := cleanLocaleTag(raw)
	return tag == "c" || tag == "posix"
}

func parseAcceptItem(part string) (acceptCandidate, bool) {
	part = strings.TrimSpace(part)
	if part == "" {
		return acceptCandidate{}, false
	}
	segments := strings.Split(part, ";")
	tag := strings.TrimSpace(segments[0])
	if tag == "" {
		return acceptCandidate{}, false
	}
	q := 1.0
	for _, param := range segments[1:] {
		k, v, ok := strings.Cut(param, "=")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(k), "q") {
			parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed < 0 || parsed > 1 {
				return acceptCandidate{}, false
			}
			q = parsed
		}
	}
	if q <= 0 {
		return acceptCandidate{}, false
	}
	return acceptCandidate{tag: tag, q: q}, true
}
