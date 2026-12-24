package coordinator

import (
	"strings"
	"testing"
)

func TestFormatDualLanguageDirective(t *testing.T) {
	got := FormatDualLanguageDirective("en_US", "ru_RU.UTF-8")
	for _, want := range []string{
		"Write project documentation (ADRs, OpenSpec, and other docs) in English (en) as required by document_language.",
		"Use Russian (ru) for replies, submit reports, questions, progress updates, and plan rows as required by communication_language.",
		"Keep code identifiers, file paths, CLI flags, and structured field names unchanged.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("directive is missing %q in %q", want, got)
		}
	}
	if got := FormatDualLanguageDirective("", "invalid"); got != "" {
		t.Errorf("directive for unset and unsupported locales = %q, want empty", got)
	}
	if got := FormatDualLanguageDirective("ru", ""); strings.Contains(got, "communication_language") || !strings.Contains(got, "document_language") {
		t.Errorf("documentation-only directive = %q", got)
	}
	if got := FormatDualLanguageDirective("", "en"); strings.Contains(got, "document_language") || !strings.Contains(got, "communication_language") {
		t.Errorf("communication-only directive = %q", got)
	}
}

func TestLanguageLocaleNormalization(t *testing.T) {
	for _, tc := range []struct {
		input, display, prose string
	}{
		{"en-GB", "English (en)", "The tests passed."},
		{" ru_RU.UTF-8 ", "Russian (ru)", "Проверки прошли."},
		{"zh-Hans", "Simplified Chinese (zh-CN)", "所有测试都通过了。"},
		{"JP", "Japanese (ja)", "テストが完了しました。"},
		{"de-DE", "German (de)", "Alle Prüfungen waren erfolgreich."},
		{"es_MX", "Spanish (es)", "Las pruebas pasaron."},
		{"fr@euro", "French (fr)", "Les vérifications sont terminées."},
		{"ko-KR", "Korean (ko)", "테스트가 통과했습니다."},
		{" pt_br ", "Brazilian Portuguese (pt-BR)", "Os testes passaram."},
	} {
		t.Run(tc.input, func(t *testing.T) {
			if directive := FormatDualLanguageDirective(tc.input, tc.input); strings.Count(directive, tc.display) != 2 {
				t.Errorf("expected %q for both languages in %q", tc.display, directive)
			}
			if err := CheckTextLanguage(tc.prose, tc.input); err != nil {
				t.Errorf("CheckTextLanguage() rejected expected prose: %v", err)
			}
		})
	}
}

func TestCheckTextLanguage(t *testing.T) {
	for _, tc := range []struct {
		name, locale, prose, wantError string
	}{
		{"English report", "ru", "All tests passed and the branch is ready.", "Russian (ru)"},
		{"English question", "ru", "Can we merge this?", "Russian (ru)"},
		{"Russian report", "en", "Все проверки успешно завершены.", "English (en)"},
		{"Russian question", "en", "Можно завершить задачу?", "English (en)"},
		{"short report", "ru", "Done.", "Russian (ru)"},
		{"Latin script in Korean", "ko", "Ready for review.", "Korean (ko)"},
		{"Hangul in Chinese", "zh-CN", "테스트가 통과했습니다.", "Simplified Chinese (zh-CN)"},
		{"Latin script shared across locales", "fr", "Ready for review.", ""},
		{"Han shared across locales", "ja", "動作確認済", ""},
		{"mixed prose", "ru", "Исправил обработку очереди. See logs for the complete trace.", ""},
		{"no letter evidence", "ru", "OK ✅ #1596", ""},
		{"empty locale", "", "All tests passed.", ""},
		{"invalid locale", "invalid", "All tests passed.", "unsupported expected language"},
		{"code and identifiers only", "ru", "`internal/coordinator/prompt.go` VRN-1076 RunTests getResult result_id api.Check -race --force\n\n> ~~~go\n> package coordinator\n> ~~~", ""},
		{"indented code only", "ru", "    return errors.New(message)\n", ""},
		{"URLs only", "ru", "https://example.test/english <https://example.test/english> www.example.test/path", ""},
		{"linked prose", "ru", "[Tests passed](https://example.test/результаты)", "Russian (ru)"},
		{"foreign snippets cannot satisfy the check", "en", "`English prose` https://example.test/passed\n\n```text\nAll tests passed.\n```\n\nПроверки прошли.", "English (en)"},
		{"URL script cannot satisfy the check", "ru", "Ready for review. https://example.test/результаты", "Russian (ru)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := CheckTextLanguage(tc.prose, tc.locale)
			if tc.wantError == "" {
				if err != nil {
					t.Errorf("CheckTextLanguage() error = %v, want nil", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Errorf("CheckTextLanguage() error = %v, want %q", err, tc.wantError)
			}
		})
	}
}
