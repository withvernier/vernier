package agentcli

import (
	"bytes"
	"strings"
	"testing"

	"vernier/internal/i18n"
)

func TestResolveCLILocaleAndLangFlag(t *testing.T) {
	t.Setenv("VRN_LANG", "")
	if got := ResolveCLILocale(""); got != i18n.LocaleRU {
		t.Fatalf("default CLI locale without VRN_LANG = %q, want %q", got, i18n.LocaleRU)
	}
	if got := ResolveCLILocale("en-US"); got != i18n.LocaleEN {
		t.Fatalf("explicit en-US = %q, want %q", got, i18n.LocaleEN)
	}

	t.Setenv("VRN_LANG", "ja_JP.UTF-8")
	if got := ResolveCLILocale(""); got != i18n.LocaleJA {
		t.Fatalf("VRN_LANG=ja_JP.UTF-8 = %q, want %q", got, i18n.LocaleJA)
	}
	if got := ResolveCLILocale("de"); got != i18n.LocaleDE {
		t.Fatalf("explicit --lang overrides VRN_LANG: got %q, want %q", got, i18n.LocaleDE)
	}

	if got := ExtractLangFlag([]string{"--lang", "fr", "brief"}); got != "fr" {
		t.Fatalf("ExtractLangFlag --lang fr = %q", got)
	}
	if got := ExtractLangFlag([]string{"-port", "8791", "-lang=zh-Hans", "brief"}); got != "zh-Hans" {
		t.Fatalf("ExtractLangFlag -lang=zh-Hans = %q", got)
	}
	if got := ExtractLangFlag([]string{"brief", "--lang", "en"}); got != "" {
		t.Fatalf("ExtractLangFlag after command = %q, want empty", got)
	}
}

func TestAgentCLILocalizedHelpAndErrors(t *testing.T) {
	t.Setenv("VRN_LANG", "en")

	var out bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "--help"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("vrn agent --help: %v", err)
	}
	if !strings.Contains(out.String(), "Unprivileged AI agent CLI") {
		t.Fatalf("expected English agent description, got:\n%s", out.String())
	}

	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "plan", "--help"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("vrn agent plan --help: %v", err)
	}
	if !strings.HasPrefix(out.String(), "Usage:") {
		t.Fatalf("expected English Usage: header in passthrough help, got:\n%s", out.String())
	}

	err := RunAgent(t.Context(), "vrn", []string{"agent", "close", "VRN-1"}, strings.NewReader(""), &out)
	if err == nil || !strings.Contains(err.Error(), "available only to the operator") {
		t.Fatalf("expected English operator-only error, got %v", err)
	}

	err = RunAgent(t.Context(), "vrn", []string{"agent", "breif"}, strings.NewReader(""), &out)
	if err == nil || !strings.Contains(err.Error(), `did you mean "brief"?`) {
		t.Fatalf("expected English typo suggestion, got %v", err)
	}

	// Explicit --lang overrides VRN_LANG=en.
	err = RunAgent(t.Context(), "vrn", []string{"agent", "--lang", "de", "close", "VRN-1"}, strings.NewReader(""), &out)
	if err == nil || !strings.Contains(err.Error(), "nur für den Operator") {
		t.Fatalf("expected German operator-only error via --lang de, got %v", err)
	}

	// subcommandUsageError honors VRN_LANG.
	usageErr := subcommandUsageError("start", "")
	if !strings.Contains(usageErr.Error(), "invalid command parameters") || !strings.Contains(usageErr.Error(), "\nUsage: vrn agent start") {
		t.Fatalf("expected English subcommandUsageError, got %q", usageErr.Error())
	}
}
