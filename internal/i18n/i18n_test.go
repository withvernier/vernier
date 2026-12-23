package i18n

import (
	"encoding/json"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var placeholderPattern = regexp.MustCompile(`\{([a-zA-Z0-9_.-]+)\}`)

func extractPlaceholders(s string) []string {
	matches := placeholderPattern.FindAllStringSubmatch(s, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if _, ok := seen[m[1]]; !ok {
			seen[m[1]] = struct{}{}
			out = append(out, m[1])
		}
	}
	slices.Sort(out)
	return out
}

func TestCatalogCompleteness(t *testing.T) {
	entries, err := fs.ReadDir(localesFS, "locales")
	if err != nil {
		t.Fatalf("read embedded locales dir: %v", err)
	}
	var embeddedFiles []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			embeddedFiles = append(embeddedFiles, strings.TrimSuffix(e.Name(), ".json"))
		}
	}
	slices.Sort(embeddedFiles)

	wantLocales := SupportedLocales()
	sortedWant := slices.Clone(wantLocales)
	slices.Sort(sortedWant)
	if !slices.Equal(embeddedFiles, sortedWant) {
		t.Fatalf("embedded locale files = %v, want %v", embeddedFiles, sortedWant)
	}

	baseRaw, err := fs.ReadFile(localesFS, path.Join("locales", DefaultLocale+".json"))
	if err != nil {
		t.Fatalf("read default catalog: %v", err)
	}
	var base map[string]string
	if err := json.Unmarshal(baseRaw, &base); err != nil {
		t.Fatalf("unmarshal default catalog: %v", err)
	}
	if len(base) == 0 {
		t.Fatal("default catalog en.json must not be empty")
	}

	for _, loc := range wantLocales {
		t.Run(loc, func(t *testing.T) {
			raw, err := fs.ReadFile(localesFS, path.Join("locales", loc+".json"))
			if err != nil {
				t.Fatalf("read %s.json: %v", loc, err)
			}
			var cat map[string]string
			if err := json.Unmarshal(raw, &cat); err != nil {
				t.Fatalf("unmarshal %s.json: %v", loc, err)
			}
			for key, baseVal := range base {
				val, ok := cat[key]
				if !ok {
					t.Errorf("%s.json missing key %q", loc, key)
					continue
				}
				if strings.TrimSpace(val) == "" {
					t.Errorf("%s.json has empty value for key %q", loc, key)
					continue
				}
				wantPH := extractPlaceholders(baseVal)
				gotPH := extractPlaceholders(val)
				if !slices.Equal(gotPH, wantPH) {
					t.Errorf("%s.json key %q placeholders = %v, want %v", loc, key, gotPH, wantPH)
				}
			}
			for key := range cat {
				if _, ok := base[key]; !ok {
					t.Errorf("%s.json has extra key %q not in en.json", loc, key)
				}
			}
		})
	}
}

func TestSupportedLocalesAndKeysDefensiveCopy(t *testing.T) {
	locs := SupportedLocales()
	if len(locs) != 9 || locs[0] != LocaleEN {
		t.Fatalf("unexpected supported locales: %v", locs)
	}
	locs[0] = "mutated"
	if SupportedLocales()[0] != LocaleEN {
		t.Fatal("SupportedLocales returned aliasing slice")
	}
	for _, loc := range SupportedLocales() {
		if !IsSupported(loc) {
			t.Fatalf("IsSupported(%q) = false, want true", loc)
		}
	}
	if IsSupported("xx") {
		t.Fatal("IsSupported(\"xx\") = true, want false")
	}
	keys := Keys()
	if len(keys) == 0 || !slices.IsSorted(keys) {
		t.Fatalf("Keys() must be non-empty and sorted, got len=%d", len(keys))
	}
}

func TestNormalizeAndMatchLocale(t *testing.T) {
	cases := []struct {
		raw      string
		wantNorm Locale
		wantOK   bool
	}{
		{"en", LocaleEN, true},
		{"en-US", LocaleEN, true},
		{"en_GB.UTF-8", LocaleEN, true},
		{"ru", LocaleRU, true},
		{"ru_RU.UTF-8", LocaleRU, true},
		{"ru_RU.UTF-8@cyrillic", LocaleRU, true},
		{"zh", LocaleZHCN, true},
		{"zh_CN", LocaleZHCN, true},
		{"zh-Hans", LocaleZHCN, true},
		{"zh-Hans-CN", LocaleZHCN, true},
		{"zh-TW", LocaleZHCN, true},
		{"ja", LocaleJA, true},
		{"ja_JP.UTF-8", LocaleJA, true},
		{"jp", LocaleJA, true},
		{"de", LocaleDE, true},
		{"de-AT", LocaleDE, true},
		{"es", LocaleES, true},
		{"es-MX", LocaleES, true},
		{"es-419", LocaleES, true},
		{"fr", LocaleFR, true},
		{"fr-CA", LocaleFR, true},
		{"ko", LocaleKO, true},
		{"ko_KR.UTF-8", LocaleKO, true},
		{"pt", LocalePTBR, true},
		{"pt_BR", LocalePTBR, true},
		{"pt-PT", LocalePTBR, true},
		{"C", LocaleEN, false},
		{"POSIX", LocaleEN, false},
		{"C.UTF-8", LocaleEN, false},
		{"", LocaleEN, false},
		{"it-IT", LocaleEN, false},
	}

	for _, tc := range cases {
		got, ok := MatchLocale(tc.raw)
		if ok != tc.wantOK {
			t.Errorf("MatchLocale(%q) ok = %v, want %v (got=%q)", tc.raw, ok, tc.wantOK, got)
		}
		if ok && got != tc.wantNorm {
			t.Errorf("MatchLocale(%q) = %q, want %q", tc.raw, got, tc.wantNorm)
		}
		if norm := NormalizeLocale(tc.raw); norm != tc.wantNorm {
			t.Errorf("NormalizeLocale(%q) = %q, want %q", tc.raw, norm, tc.wantNorm)
		}
	}
}

func TestFromEnvPrecedence(t *testing.T) {
	makeLookup := func(env map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := env[k]
			return v, ok
		}
	}

	cases := []struct {
		name string
		env  map[string]string
		want Locale
	}{
		{"empty_defaults_en", map[string]string{}, LocaleEN},
		{"vrn_lang_wins", map[string]string{"VRN_LANG": "ja_JP.UTF-8", "LC_ALL": "ru_RU.UTF-8", "LANG": "de_DE.UTF-8"}, LocaleJA},
		{"lc_all_over_lc_messages_and_lang", map[string]string{"LC_ALL": "fr_FR.UTF-8", "LC_MESSAGES": "ru_RU.UTF-8", "LANG": "es_ES.UTF-8"}, LocaleFR},
		{"lc_messages_over_lang", map[string]string{"LC_MESSAGES": "ko_KR.UTF-8", "LANG": "de_DE.UTF-8"}, LocaleKO},
		{"lang_used_when_others_empty", map[string]string{"VRN_LANG": "", "LANG": "pt_BR.UTF-8"}, LocalePTBR},
		{"posix_lc_all_forces_en", map[string]string{"LC_ALL": "C.UTF-8", "LANG": "ru_RU.UTF-8"}, LocaleEN},
		{"unknown_vrn_lang_falls_through_to_lang", map[string]string{"VRN_LANG": "xx-YY", "LANG": "ru_RU.UTF-8"}, LocaleRU},
		{"all_unknown_defaults_en", map[string]string{"VRN_LANG": "xx", "LANG": "yy"}, LocaleEN},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FromLookupEnv(makeLookup(tc.env)); got != tc.want {
				t.Fatalf("FromLookupEnv(%v) = %q, want %q", tc.env, got, tc.want)
			}
		})
	}

	t.Setenv("VRN_LANG", "zh-Hans")
	t.Setenv("LC_ALL", "ru_RU.UTF-8")
	if got := FromEnv(); got != LocaleZHCN {
		t.Fatalf("FromEnv() = %q, want %q", got, LocaleZHCN)
	}
}

func TestFromAcceptLanguage(t *testing.T) {
	cases := []struct {
		name   string
		header string
		want   Locale
	}{
		{"empty", "", LocaleEN},
		{"single_ru", "ru", LocaleRU},
		{"regional_zh", "zh-Hans-CN", LocaleZHCN},
		{"q_ordering", "en-US;q=0.5, ru-RU;q=0.9, ja;q=0.7", LocaleRU},
		{"tie_preserves_order", "de-DE;q=0.8, fr-FR;q=0.8", LocaleDE},
		{"skips_q_zero_and_unsupported", "it-IT, ru;q=0, ko-KR;q=0.6, en;q=0.4", LocaleKO},
		{"skips_invalid_q", "de;q=invalid, es-MX;q=0.5", LocaleES},
		{"wildcard_falls_back_en", "sv-SE, *;q=0.5", LocaleEN},
		{"all_unsupported_defaults_en", "nl-NL;q=0.9, sv;q=0.8", LocaleEN},
		{"pt_br_priority", "en;q=0.7, pt-BR;q=0.95", LocalePTBR},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FromAcceptLanguage(tc.header); got != tc.want {
				t.Fatalf("FromAcceptLanguage(%q) = %q, want %q", tc.header, got, tc.want)
			}
		})
	}
}

func TestTFormattingAndFallback(t *testing.T) {
	// Key-value pairs formatting across locales.
	gotEN := T(LocaleEN, "cli.error.operator_only", "cmd", "close")
	if gotEN != `command "close" is available only to the operator; use "vrn close"` {
		t.Fatalf("EN operator_only = %q", gotEN)
	}
	gotRU := T("ru_RU.UTF-8", "cli.error.operator_only", "cmd", "close")
	if gotRU != `команда "close" доступна только оператору; используйте "vrn close"` {
		t.Fatalf("RU operator_only = %q", gotRU)
	}

	// Map[string]string and map[string]any formatting.
	gotMap := T(LocaleJA, "desk.notify.submit_part", map[string]string{"task": "VRN-557", "part": "R1"})
	if gotMap != "VRN-557 · A2 結果 R1" {
		t.Fatalf("JA submit_part = %q", gotMap)
	}
	gotSubmitA2 := T(LocaleEN, "desk.notify.submit", map[string]string{"task": "VRN-562"})
	if gotSubmitA2 != "VRN-562 · A2 Result" {
		t.Fatalf("EN submit = %q", gotSubmitA2)
	}
	gotCritA3 := T(LocaleRU, "desk.notify.critical", "task", "VRN-562")
	if gotCritA3 != "VRN-562 · A3 Изменение" {
		t.Fatalf("RU critical = %q", gotCritA3)
	}
	gotAny := T(LocaleDE, "cli.i18n.catalog_keys", map[string]any{"count": 38})
	if gotAny != "Katalogschlüssel: 38" {
		t.Fatalf("DE catalog_keys = %q", gotAny)
	}

	// Non-recursive placeholder replacement: value containing another placeholder is untouched.
	gotNoRecurse := T(LocaleEN, "desk.notify.submit_part", "task", "{part}", "part", "R1")
	if gotNoRecurse != "{part} · A2 Result R1" {
		t.Fatalf("single-pass replacement failed: got %q", gotNoRecurse)
	}

	// Unknown locale falls back to EN; missing key falls back to key itself.
	if got := T("xx-YY", "cli.usage.label"); got != "Usage" {
		t.Fatalf("unknown locale fallback = %q, want Usage", got)
	}
	if got := T(LocaleRU, "nonexistent.key.xyz", "a", "b"); got != "nonexistent.key.xyz" {
		t.Fatalf("missing key fallback = %q", got)
	}
	if val, ok := Lookup(LocaleFR, "cli.usage.label"); !ok || val != "Utilisation" {
		t.Fatalf("Lookup(fr, cli.usage.label) = (%q, %v)", val, ok)
	}
	if _, ok := Lookup(LocaleFR, "nonexistent.key.xyz"); ok {
		t.Fatal("Lookup for missing key must return false")
	}
}

func TestInitHelpFlagsAndSubmitPartLevel(t *testing.T) {
	initHelpLocales := []Locale{LocaleEN, LocaleRU, LocaleJA, LocaleDE, LocaleES}
	for _, loc := range initHelpLocales {
		help := T(loc, "cli.help.init")
		if strings.Contains(help, "--force") {
			t.Errorf("%s cli.help.init must not mention unsupported --force flag: %q", loc, help)
		}
		if !strings.Contains(help, "--dry-run") {
			t.Errorf("%s cli.help.init must mention --dry-run flag: %q", loc, help)
		}
	}

	for _, loc := range SupportedLocales() {
		got := T(loc, "desk.notify.submit_part", "task", "VRN-7", "part", "R1")
		if !strings.Contains(got, "A2") {
			t.Errorf("%s desk.notify.submit_part must use A2 level, got %q", loc, got)
		}
		if strings.Contains(got, "L2") {
			t.Errorf("%s desk.notify.submit_part must not use legacy L2 level, got %q", loc, got)
		}
	}
}
