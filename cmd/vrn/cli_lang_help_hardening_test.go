package main

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/alecthomas/kong"

	"vernier/internal/agentcli"
	"vernier/internal/i18n"
)

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

func containsCyrillic(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Cyrillic, r) {
			return true
		}
	}
	return false
}

func TestAgentLangFlagSurvivesGlobalValueFlags(t *testing.T) {
	t.Setenv("VRN_LANG", "en")

	cases := []struct {
		name     string
		args     []string
		wantLang string
		wantHead string
	}{
		{
			name:     "separate remote-project value before lang",
			args:     []string{"--remote-project", "demo", "--lang", "fr", "plan", "--help"},
			wantLang: "fr",
			wantHead: "Utilisation:",
		},
		{
			name:     "inline remote-project value before lang",
			args:     []string{"--remote-project=demo", "--lang", "fr", "plan", "--help"},
			wantLang: "fr",
			wantHead: "Utilisation:",
		},
		{
			name:     "separate remote-profile value before lang",
			args:     []string{"--remote-profile", "prod", "--lang", "fr", "plan", "--help"},
			wantLang: "fr",
			wantHead: "Utilisation:",
		},
		{
			name:     "port server and remote-project before lang",
			args:     []string{"--port", "8791", "--server", "https://desk.example", "--remote-project", "demo", "--lang", "de", "plan", "--help"},
			wantLang: "de",
			wantHead: "Verwendung:",
		},
		{
			name:     "global value looking like lang flag is skipped",
			args:     []string{"--remote-project", "--lang=ja", "--lang", "fr", "plan", "--help"},
			wantLang: "fr",
			wantHead: "Utilisation:",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := agentcli.ExtractLeadingLangFlag(tc.args); got != tc.wantLang {
				t.Fatalf("ExtractLeadingLangFlag(%v) = %q, want %q", tc.args, got, tc.wantLang)
			}
			var out bytes.Buffer
			if err := agentcli.RunAgent(t.Context(), "vrn-agent", tc.args, strings.NewReader(""), &out); err != nil {
				t.Fatalf("RunAgent(%v) failed: %v", tc.args, err)
			}
			if head := firstLine(out.String()); head != tc.wantHead {
				t.Fatalf("RunAgent(%v) header = %q, want %q\nfull:\n%s", tc.args, head, tc.wantHead, out.String())
			}
		})
	}
}

func TestAgentUsageErrorPreservesExplicitLang(t *testing.T) {
	cases := []struct {
		name      string
		envLang   string
		args      []string
		wantLabel string
		forbid    string
	}{
		{
			name:      "explicit french overrides english env on unknown flag",
			envLang:   "en",
			args:      []string{"--lang", "fr", "brief", "--nonesuch"},
			wantLabel: "\nUtilisation: vrn agent brief",
			forbid:    "\nUsage:",
		},
		{
			name:      "explicit english overrides russian env on unknown flag",
			envLang:   "ru",
			args:      []string{"--lang", "en", "brief", "--nonesuch"},
			wantLabel: "\nUsage: vrn agent brief",
			forbid:    "\nИспользование:",
		},
		{
			name:      "explicit french overrides english env on runtime usage error",
			envLang:   "en",
			args:      []string{"--lang", "fr", "brief", "VRN-7"},
			wantLabel: "\nUtilisation: vrn agent brief",
			forbid:    "\nUsage:",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("VRN_LANG", tc.envLang)
			var out bytes.Buffer
			err := agentcli.RunAgent(t.Context(), "vrn-agent", tc.args, strings.NewReader(""), &out)
			if err == nil {
				t.Fatalf("expected error for %v, got nil", tc.args)
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.wantLabel) {
				t.Fatalf("error %q missing expected localized usage label %q", msg, tc.wantLabel)
			}
			if strings.Contains(msg, tc.forbid) {
				t.Fatalf("error %q leaked env locale label %q", msg, tc.forbid)
			}
		})
	}
}

func TestPassthroughPlanAndProposalHelpLocalizedBody(t *testing.T) {
	t.Setenv("VRN_LANG", "ru")

	for _, cmd := range []string{"plan", "proposal"} {
		t.Run(cmd, func(t *testing.T) {
			var enOut, ruOut, frOut bytes.Buffer
			if err := agentcli.RunAgent(t.Context(), "vrn-agent", []string{"--lang", "en", cmd, "--help"}, strings.NewReader(""), &enOut); err != nil {
				t.Fatalf("en %s --help: %v", cmd, err)
			}
			if err := agentcli.RunAgent(t.Context(), "vrn-agent", []string{"--lang", "ru", cmd, "--help"}, strings.NewReader(""), &ruOut); err != nil {
				t.Fatalf("ru %s --help: %v", cmd, err)
			}
			if err := agentcli.RunAgent(t.Context(), "vrn-agent", []string{"--lang", "fr", cmd, "--help"}, strings.NewReader(""), &frOut); err != nil {
				t.Fatalf("fr %s --help: %v", cmd, err)
			}

			enHead, enBody, _ := strings.Cut(enOut.String(), "\n")
			ruHead, ruBody, _ := strings.Cut(ruOut.String(), "\n")
			frHead, frBody, _ := strings.Cut(frOut.String(), "\n")

			if enHead != "Usage:" {
				t.Fatalf("en %s header = %q, want Usage:", cmd, enHead)
			}
			if ruHead != "Использование:" {
				t.Fatalf("ru %s header = %q, want Использование:", cmd, ruHead)
			}
			if frHead != "Utilisation:" {
				t.Fatalf("fr %s header = %q, want Utilisation:", cmd, frHead)
			}
			if containsCyrillic(enBody) {
				t.Fatalf("en %s --help body still contains Cyrillic:\n%s", cmd, enBody)
			}
			if containsCyrillic(frBody) {
				t.Fatalf("fr %s --help body still contains Cyrillic:\n%s", cmd, frBody)
			}
			if enBody == ruBody {
				t.Fatalf("en and ru %s --help bodies must differ", cmd)
			}
			if !containsCyrillic(ruBody) {
				t.Fatalf("ru %s --help body should remain Russian:\n%s", cmd, ruBody)
			}
		})
	}
}

func TestSuggestCommandDoesNotReplaceExactMatch(t *testing.T) {
	t.Setenv("VRN_LANG", "en")

	candidates := []string{"show", "stop"}
	if got := agentcli.SuggestCommand("show", candidates); got != "" {
		t.Fatalf("SuggestCommand exact match \"show\" = %q, want empty", got)
	}
	if got := agentcli.SuggestCommand("shwo", candidates); got != "show" {
		t.Fatalf("SuggestCommand typo \"shwo\" = %q, want \"show\"", got)
	}

	for _, args := range [][]string{
		{"show", "--nonesuch"},
		{"show", "VRN-7", "--nonesuch"},
	} {
		var out bytes.Buffer
		err := agentcli.RunAgent(t.Context(), "vrn-agent", args, strings.NewReader(""), &out)
		if err == nil {
			t.Fatalf("expected error for %v", args)
		}
		if strings.Contains(err.Error(), "did you mean") || strings.Contains(err.Error(), `"stop"`) {
			t.Fatalf("valid command with bad flag %v must not suggest another command, got %q", args, err.Error())
		}
	}

	var out bytes.Buffer
	err := agentcli.RunAgent(t.Context(), "vrn-agent", []string{"shwo"}, strings.NewReader(""), &out)
	if err == nil || !strings.Contains(err.Error(), `"show"`) {
		t.Fatalf("typo shwo should suggest show, got %v", err)
	}

	var rootOut, rootErr bytes.Buffer
	err = runWithProgram(t.Context(), "vrn", []string{"status", "--nonesuch"}, strings.NewReader(""), &rootOut, &rootErr)
	if err == nil {
		t.Fatal("expected error for vrn status --nonesuch")
	}
	if strings.Contains(err.Error(), "did you mean") {
		t.Fatalf("valid root command status with bad flag must not suggest replacement, got %q", err.Error())
	}
}

func TestRootAgentLangForwardingIgnoresPlanRowFlagText(t *testing.T) {
	t.Setenv("VRN_LANG", "en")

	var directOut bytes.Buffer
	cmd := AgentCmd{Args: []string{"plan", "VRN-7", "-row", "--lang=ja", "--help"}}
	err := cmd.Run(&ctxRunEnv{
		ctx:          t.Context(),
		langExplicit: true,
		locale:       "fr",
		port:         8791,
		in:           strings.NewReader(""),
		out:          &directOut,
		errOut:       io.Discard,
	})
	if err != nil {
		t.Fatalf("AgentCmd.Run failed: %v", err)
	}
	if head := firstLine(directOut.String()); head != "Utilisation:" {
		t.Fatalf("plan -row --lang=ja --help header = %q, want Utilisation:\n%s", head, directOut.String())
	}

	var rootOut, rootErr bytes.Buffer
	if err := runWithProgram(
		t.Context(),
		"vrn",
		[]string{"--lang", "fr", "agent", "plan", "VRN-7", "-row", "--lang=ja", "--help"},
		strings.NewReader(""),
		&rootOut,
		&rootErr,
	); err != nil {
		t.Fatalf("vrn --lang fr agent plan -row --lang=ja --help failed: %v", err)
	}
	if head := firstLine(rootOut.String()); head != "Utilisation:" {
		t.Fatalf("root forwarded plan help header = %q, want Utilisation:\n%s", head, rootOut.String())
	}

	// Explicit leading agent --lang still overrides outer root --lang.
	rootOut.Reset()
	if err := runWithProgram(
		t.Context(),
		"vrn",
		[]string{"--lang", "fr", "agent", "--lang", "de", "plan", "--help"},
		strings.NewReader(""),
		&rootOut,
		&rootErr,
	); err != nil {
		t.Fatalf("vrn --lang fr agent --lang de plan --help failed: %v", err)
	}
	if head := firstLine(rootOut.String()); head != "Verwendung:" {
		t.Fatalf("inner leading --lang de header = %q, want Verwendung:\n%s", head, rootOut.String())
	}
}

func TestRootI18nHelpUsesLocalizedCatalog(t *testing.T) {
	t.Setenv("VRN_LANG", "en")

	cases := []struct {
		name    string
		args    []string
		wantLoc i18n.Locale
	}{
		{
			name:    "leading french lang flag",
			args:    []string{"--lang", "fr", "i18n", "--help"},
			wantLoc: i18n.LocaleFR,
		},
		{
			name:    "leading english lang flag",
			args:    []string{"--lang", "en", "i18n", "--help"},
			wantLoc: i18n.LocaleEN,
		},
		{
			name:    "leading russian lang flag",
			args:    []string{"--lang", "ru", "i18n", "--help"},
			wantLoc: i18n.LocaleRU,
		},
		{
			name:    "trailing french lang flag after i18n",
			args:    []string{"i18n", "--lang", "fr", "--help"},
			wantLoc: i18n.LocaleFR,
		},
		{
			name:    "trailing single-dash lang flag with short help",
			args:    []string{"i18n", "-lang=de", "-h"},
			wantLoc: i18n.LocaleDE,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got, want bytes.Buffer
			if err := runWithProgram(t.Context(), "vrn", tc.args, strings.NewReader(""), &got, io.Discard); err != nil {
				t.Fatalf("vrn %v failed: %v", tc.args, err)
			}
			if err := printOperatorHelpLocalized(&want, tc.wantLoc, "i18n"); err != nil {
				t.Fatalf("printOperatorHelpLocalized: %v", err)
			}
			if got.String() != want.String() {
				t.Fatalf("vrn %v help mismatch:\ngot:\n%s\nwant:\n%s", tc.args, got.String(), want.String())
			}
		})
	}
}

func TestRootLangAfterSubcommandAppliesToErrorsAndOutput(t *testing.T) {
	t.Setenv("VRN_LANG", "en")
	wantPortFR := i18n.T(i18n.LocaleFR, "cli.error.invalid_port")

	for _, args := range [][]string{
		{"--port", "0", "--lang", "fr", "i18n"},
		{"--port", "0", "i18n", "--lang", "fr"},
		{"--port", "0", "i18n", "-lang", "fr"},
		{"--port", "0", "i18n", "--lang=fr"},
	} {
		err := runWithProgram(t.Context(), "vrn", args, strings.NewReader(""), io.Discard, io.Discard)
		if err == nil || err.Error() != wantPortFR {
			t.Fatalf("vrn %v error = %v, want %q", args, err, wantPortFR)
		}
	}

	// Structured subcommand value flag containing --lang=ja must not hijack locale.
	wantPortEN := i18n.T(i18n.LocaleEN, "cli.error.invalid_port")
	err := runWithProgram(t.Context(), "vrn", []string{"--port", "0", "close", "--reason", "--lang=ja"}, strings.NewReader(""), io.Discard, io.Discard)
	if err == nil || err.Error() != wantPortEN {
		t.Fatalf("vrn --port 0 close --reason --lang=ja error = %v, want %q", err, wantPortEN)
	}

	// Trailing --lang also applies to normal subcommand output.
	var out bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"i18n", "-lang", "fr", "--json"}, strings.NewReader(""), &out, io.Discard); err != nil {
		t.Fatalf("vrn i18n -lang fr --json failed: %v", err)
	}
	var payload struct {
		Locale string `json:"locale"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal i18n json: %v\nraw=%s", err, out.String())
	}
	if payload.Locale != i18n.LocaleFR {
		t.Fatalf("vrn i18n -lang fr --json locale = %q, want %q", payload.Locale, i18n.LocaleFR)
	}

	// Trailing --lang applies to completion subcommand errors too.
	wantShellFR := i18n.T(i18n.LocaleFR, "cli.error.unsupported_shell", "shell", "tcsh")
	err = runWithProgram(t.Context(), "vrn", []string{"completion", "tcsh", "--lang", "fr"}, strings.NewReader(""), io.Discard, io.Discard)
	if err == nil || err.Error() != wantShellFR {
		t.Fatalf("vrn completion tcsh --lang fr error = %v, want %q", err, wantShellFR)
	}
}

func TestNormalizeLegacyBoolFlagNoPushPreservesFollowingFlags(t *testing.T) {
	raw := []string{"submit", "VRN-1", "-part", "R1", "-no-push", "-rev", "12", "-body", "done"}
	got := agentcli.NormalizeLegacyFlags(raw)
	want := []string{"submit", "VRN-1", "--part", "R1", "--no-push", "--rev", "12", "--body", "done"}
	if !slices.Equal(got, want) {
		t.Fatalf("NormalizeLegacyFlags(%v) = %v, want %v", raw, got, want)
	}

	var cli agentcli.CLI
	parser, err := kong.New(
		&cli,
		kong.Writers(io.Discard, io.Discard),
		kong.WithHyphenPrefixedParameters(true),
		kong.Exit(func(int) {}),
	)
	if err != nil {
		t.Fatalf("kong.New: %v", err)
	}
	if _, err := parser.Parse(got); err != nil {
		t.Fatalf("Kong failed to parse normalized submit flags %v: %v", got, err)
	}
	if !cli.Submit.NoPush || cli.Submit.Rev != 12 || cli.Submit.Part != "R1" {
		t.Fatalf("unexpected parsed submit struct: noPush=%v rev=%d part=%q", cli.Submit.NoPush, cli.Submit.Rev, cli.Submit.Part)
	}

	evalRaw := []string{"evaluate", "-mutate", "-ref", "HEAD", "-cmd", "echo ok"}
	evalNorm := agentcli.NormalizeLegacyFlags(evalRaw)
	evalWant := []string{"evaluate", "--mutate", "--ref", "HEAD", "--cmd", "echo ok"}
	if !slices.Equal(evalNorm, evalWant) {
		t.Fatalf("NormalizeLegacyFlags(%v) = %v, want %v", evalRaw, evalNorm, evalWant)
	}
}
