package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"vernier/internal/i18n"
)

func TestVrnI18nCommandAndLocalizedHelp(t *testing.T) {
	t.Setenv("VRN_LANG", "en")

	var out, errOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"--help"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn --help failed: %v", err)
	}
	if !strings.Contains(out.String(), "Unified Vernier CLI") || !strings.Contains(out.String(), "i18n") {
		t.Fatalf("expected English root description and i18n command in help:\n%s", out.String())
	}

	// Operator passthrough help localized via VRN_LANG=en.
	for _, cmd := range []string{"init", "doctor", "desk", "backup", "worktree"} {
		out.Reset()
		if err := runWithProgram(t.Context(), "vrn", []string{cmd, "--help"}, strings.NewReader(""), &out, &errOut); err != nil {
			t.Fatalf("vrn %s --help failed: %v", cmd, err)
		}
		if !strings.HasPrefix(out.String(), "Usage:") {
			t.Fatalf("vrn %s --help expected English Usage:, got:\n%s", cmd, out.String())
		}
	}

	// Explicit --lang ja overrides VRN_LANG=en.
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"--lang", "ja", "desk", "--help"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn --lang ja desk --help failed: %v", err)
	}
	if !strings.HasPrefix(out.String(), "使用法:") {
		t.Fatalf("expected Japanese help header, got:\n%s", out.String())
	}

	// `vrn i18n --json` reports stable machine fields and all 9 locales.
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"--lang", "pt-BR", "i18n", "--json"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn --lang pt-BR i18n --json failed: %v", err)
	}
	var payload struct {
		Locale           string   `json:"locale"`
		EnvLocale        string   `json:"env_locale"`
		DefaultLocale    string   `json:"default_locale"`
		SupportedLocales []string `json:"supported_locales"`
		CatalogKeys      int      `json:"catalog_keys"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("decode i18n json: %v\nraw=%s", err, out.String())
	}
	if payload.Locale != i18n.LocalePTBR || payload.EnvLocale != i18n.LocaleEN || payload.DefaultLocale != i18n.LocaleEN {
		t.Fatalf("unexpected i18n payload: %+v", payload)
	}
	if len(payload.SupportedLocales) != 9 || payload.CatalogKeys == 0 {
		t.Fatalf("unexpected supported locales / key count: %+v", payload)
	}

	// Plain `vrn i18n` localized output.
	out.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"i18n"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn i18n failed: %v", err)
	}
	if !strings.Contains(out.String(), "Active locale: en") || !strings.Contains(out.String(), "Supported locales:") {
		t.Fatalf("unexpected vrn i18n text output:\n%s", out.String())
	}

	// Root --lang forwards to `vrn agent`.
	err := runWithProgram(t.Context(), "vrn", []string{"--lang", "fr", "agent", "close", "VRN-1"}, strings.NewReader(""), &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "réservée à l'opérateur") {
		t.Fatalf("expected French operator-only error via root --lang fr, got %v", err)
	}

	// Root typo suggestion localized.
	err = runWithProgram(t.Context(), "vrn", []string{"statu"}, strings.NewReader(""), &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), `did you mean "status"?`) {
		t.Fatalf("expected English typo suggestion on root vrn, got %v", err)
	}
}
