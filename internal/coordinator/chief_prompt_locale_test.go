package coordinator

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestResolveChiefLocaleFromEnv(t *testing.T) {
	t.Parallel()
	lookupOf := func(m map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := m[k]
			return v, ok
		}
	}

	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{name: "empty defaults to en", env: map[string]string{}, want: "en"},
		{name: "VRN_LANG beats LANG", env: map[string]string{"VRN_LANG": "ja", "LANG": "ru_RU.UTF-8"}, want: "ja"},
		{name: "LC_ALL beats LANG", env: map[string]string{"LC_ALL": "ru_RU.UTF-8", "LANG": "de_DE.UTF-8"}, want: "ru"},
		{name: "LC_MESSAGES beats LANG", env: map[string]string{"LC_MESSAGES": "pt_BR.UTF-8", "LANG": "fr_FR.UTF-8"}, want: "pt-BR"},
		{name: "POSIX C resets to en", env: map[string]string{"VRN_LANG": "C.UTF-8", "LANG": "ru_RU.UTF-8"}, want: "en"},
		{name: "Chinese script tag normalizes to zh-CN", env: map[string]string{"VRN_LANG": "zh-Hans"}, want: "zh-CN"},
		{name: "unknown tag falls through to next env var", env: map[string]string{"VRN_LANG": "xx-YY", "LANG": "es_ES.UTF-8"}, want: "es"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ResolveChiefLocaleFromEnv(lookupOf(tc.env)); got != tc.want {
				t.Fatalf("ResolveChiefLocaleFromEnv() = %q, want %q", got, tc.want)
			}
		})
	}
	if got := ResolveChiefLocaleFromEnv(nil); got != "en" {
		t.Fatalf("ResolveChiefLocaleFromEnv(nil) = %q, want en", got)
	}
}

func TestBuildChiefPromptLanguageAdaptationAndEnglishSchemaContract(t *testing.T) {
	defaultPrompt := BuildChiefPromptForLocale([]byte(`{"instruction":"check queue"}`), false, "en")
	for _, want := range []string{
		"Language policy:",
		"Reply in English by default",
		"match the operator's language",
		"Keep all `vrn-actions` JSON keys, `kind`, `risk_level`, and `proposed_action.action` enums strictly in English.",
	} {
		if !strings.Contains(defaultPrompt, want) {
			t.Fatalf("default prompt missing %q:\n%s", want, defaultPrompt)
		}
	}

	ruPrompt := BuildChiefPromptForLocale([]byte(`{"instruction":"проверь очередь"}`), false, "ru_RU.UTF-8")
	for _, want := range []string{
		"Preferred operator locale is Russian (ru)",
		"reply in Russian unless the operator explicitly writes in another language",
		"Keep all `vrn-actions` JSON keys, `kind`, `risk_level`, and `proposed_action.action` enums strictly in English.",
	} {
		if !strings.Contains(ruPrompt, want) {
			t.Fatalf("ru prompt missing %q:\n%s", want, ruPrompt)
		}
	}

	// Verify VRN_LANG is respected by BuildChiefPrompt and BuildJournalDigestPrompt.
	t.Setenv("VRN_LANG", "ja")
	envPrompt := BuildChiefPrompt([]byte(`{}`), true)
	if !strings.Contains(envPrompt, "Preferred operator locale is Japanese (ja)") {
		t.Fatalf("BuildChiefPrompt did not pick up VRN_LANG=ja:\n%s", envPrompt)
	}
	digestPrompt := BuildJournalDigestPrompt("2026-12-18", JournalKindDailyDigest, []byte(`{"tasks":1}`))
	for _, want := range []string{
		"Generate a concise daily digest (daily_digest)",
		"Japanese (ja)",
		"keep JSON keys strictly in English",
		"```vrn-journal",
	} {
		if !strings.Contains(digestPrompt, want) {
			t.Fatalf("digest prompt missing %q:\n%s", want, digestPrompt)
		}
	}

	// Verify English default digest prompt and compaction summary labels.
	t.Setenv("VRN_LANG", "en")
	enDigest := BuildJournalDigestPrompt("2026-12-18", JournalKindWaveSummary, []byte(`{}`))
	if !strings.Contains(enDigest, "wave summary (wave_summary)") || !strings.Contains(enDigest, "in English by default") {
		t.Fatalf("unexpected en digest prompt:\n%s", enDigest)
	}
	emptyHandoff := BuildCompactionSummary(nil, ChiefScheduleProjection{}, "")
	if !strings.Contains(emptyHandoff, "Chief Coordinator session handoff") {
		t.Fatalf("unexpected empty compaction summary: %q", emptyHandoff)
	}
}

func TestBuildChiefPromptIncludesPlanGranularityRule(t *testing.T) {
	t.Parallel()

	wantTokens := []string{
		"monolithic R1",
		"<= 8 production files",
		"R1..Rk",
		`"Depends":["R1"]`,
		"security/SQL",
		"structural refactoring",
		"i18n/docs",
	}

	for _, locale := range []string{"en", "ru_RU.UTF-8"} {
		prompt := BuildChiefPromptForLocale([]byte(`{"instruction":"plan task"}`), false, locale)
		for _, want := range wantTokens {
			if !strings.Contains(prompt, want) {
				t.Fatalf("main prompt (locale=%q) missing plan granularity clause %q:\n%s", locale, want, prompt)
			}
		}
	}

	intakePrompt := BuildChiefPromptForLocale([]byte(`{"instruction":"triage"}`), true, "en")
	if strings.Contains(intakePrompt, "monolithic R1") {
		t.Fatalf("ephemeral intake prompt must not include main-mode plan granularity instructions:\n%s", intakePrompt)
	}
}

func TestBuildChiefPromptIncludesClarifyGateAndVerificationRule(t *testing.T) {
	t.Parallel()

	wantTokens := []string{
		"Clarify Gate & Verification:",
		"verifiable acceptance criterion",
		"control case (what must not break)",
		"Out-of-Scope",
		"via ask (1-3 concrete questions)",
		"code impact/refs",
		"end-to-end verification of the real module chain over isolated mocks",
	}

	localeCases := []struct {
		locale       string
		wantGuidance string
	}{
		{locale: "en", wantGuidance: "Reply in English by default"},
		{locale: "ru_RU.UTF-8", wantGuidance: "Preferred operator locale is Russian (ru)"},
	}

	maxPacket := []byte(`{"instruction":"` + strings.Repeat("a", MaxChiefTurnPacketBytes-32) + `"}`)
	if len(maxPacket) > MaxChiefTurnPacketBytes {
		t.Fatalf("test fixture packet %d exceeds %d", len(maxPacket), MaxChiefTurnPacketBytes)
	}

	for _, tc := range localeCases {
		prompt := BuildChiefPromptForLocale([]byte(`{"instruction":"plan task"}`), false, tc.locale)
		if !utf8.ValidString(prompt) {
			t.Fatalf("main prompt (locale=%q) is not valid UTF-8", tc.locale)
		}
		if len(prompt) > 8*1024 {
			t.Fatalf("main prompt static overhead (locale=%q) = %d bytes, want <= 8192", tc.locale, len(prompt))
		}
		if !strings.Contains(prompt, tc.wantGuidance) {
			t.Fatalf("main prompt (locale=%q) missing locale guidance %q", tc.locale, tc.wantGuidance)
		}
		for _, want := range wantTokens {
			if !strings.Contains(prompt, want) {
				t.Fatalf("main prompt (locale=%q) missing clarify gate clause %q:\n%s", tc.locale, want, prompt)
			}
		}

		fullPrompt := BuildChiefPromptForLocale(maxPacket, false, tc.locale)
		if len(fullPrompt) > MaxDispatchPromptBytes {
			t.Fatalf("full main prompt with max packet (locale=%q) = %d bytes, exceeds %d", tc.locale, len(fullPrompt), MaxDispatchPromptBytes)
		}

		intakePrompt := BuildChiefPromptForLocale([]byte(`{"instruction":"triage"}`), true, tc.locale)
		if strings.Contains(intakePrompt, "Clarify Gate & Verification:") {
			t.Fatalf("ephemeral intake prompt (locale=%q) must not include main-mode clarify gate instructions:\n%s", tc.locale, intakePrompt)
		}
	}
}
