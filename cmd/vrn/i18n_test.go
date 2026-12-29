package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"vernier/internal/desk"
	"vernier/internal/errx"
	gitmerge "vernier/internal/gitcheck/merge"
	"vernier/internal/i18n"
	"vernier/internal/schedule"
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

type stubParamError struct {
	err    error
	params map[string]string
}

func (e stubParamError) Error() string                  { return e.err.Error() }
func (e stubParamError) Unwrap() error                  { return e.err }
func (e stubParamError) ErrorParams() map[string]string { return e.params }

func TestI18nLocalizeCLIError(t *testing.T) {
	t.Run("nil_and_typed_nil", func(t *testing.T) {
		var typedNil *errx.Error
		if got := localizeCLIError(nil); got != "" {
			t.Fatalf("localizeCLIError(nil) = %q, want empty", got)
		}
		if got := localizeCLIError(typedNil); got != "" {
			t.Fatalf("localizeCLIError(typedNil) = %q, want empty", got)
		}
	})

	t.Run("env_locale_and_catalog_lookup", func(t *testing.T) {
		wrapped := fmt.Errorf("request failed: %w", errx.Conflict(
			"desk.error.stale_snapshot",
			"fallback stale text",
			errors.New("pq: secret internal detail"),
		))

		for _, loc := range []i18n.Locale{i18n.LocaleEN, i18n.LocaleRU, i18n.LocaleFR, i18n.LocaleJA} {
			t.Setenv("VRN_LANG", loc)
			got := localizeCLIError(wrapped)
			want := i18n.T(loc, "desk.error.stale_snapshot")
			if got != want {
				t.Fatalf("loc=%s: localizeCLIError = %q, want %q", loc, got, want)
			}
			if strings.Contains(got, "secret internal detail") {
				t.Fatalf("loc=%s: leaked internal cause in %q", loc, got)
			}
		}
	})

	t.Run("structured_params_substitution", func(t *testing.T) {
		paramErr := stubParamError{
			err:    errx.BadRequest("cli.error.unsupported_shell", "unsupported shell"),
			params: map[string]string{"shell": "tcsh"},
		}
		if got := localizeCLIErrorForLocale(i18n.LocaleEN, paramErr); got != i18n.T(i18n.LocaleEN, "cli.error.unsupported_shell", "shell", "tcsh") {
			t.Fatalf("en params = %q", got)
		}
		if got := localizeCLIErrorForLocale(i18n.LocaleRU, paramErr); got != i18n.T(i18n.LocaleRU, "cli.error.unsupported_shell", "shell", "tcsh") {
			t.Fatalf("ru params = %q", got)
		}
	})

	t.Run("domain_sentinels_localized_across_locales", func(t *testing.T) {
		sentinels := []*errx.Error{
			schedule.ErrLocalBranchCommitRequired,
			schedule.ErrMissingRepoPath,
			schedule.ErrBranchesChanged,
			desk.ErrDataDirProjectMismatch,
			gitmerge.ErrBranchHeadsChanged,
		}
		for _, s := range sentinels {
			wrapped := errx.WrapSentinel(s, errors.New("raw git stderr secret"))
			for _, loc := range i18n.SupportedLocales() {
				got := localizeCLIErrorForLocale(loc, wrapped)
				want := i18n.T(loc, s.Code)
				if want == s.Code {
					t.Fatalf("missing catalog translation for sentinel code %q in locale %s", s.Code, loc)
				}
				if got != want {
					t.Fatalf("sentinel %s loc=%s: got %q, want %q", s.Code, loc, got, want)
				}
				if strings.Contains(got, "raw git stderr secret") {
					t.Fatalf("sentinel %s leaked cause: %q", s.Code, got)
				}
			}
		}
	})

	t.Run("fail_closed_internal_and_unclassified_and_kind_fallback", func(t *testing.T) {
		secret := "pq: relation auth_tokens does not exist"
		internalErr := errx.Internal("desk.error.stale_snapshot", "should not leak", errors.New(secret))
		unclassifiedErr := errors.New(secret)
		for _, loc := range []i18n.Locale{i18n.LocaleEN, i18n.LocaleRU, i18n.LocaleFR} {
			wantInternal := i18n.T(loc, i18n.KeyErrorInternal)
			for _, err := range []error{internalErr, unclassifiedErr} {
				got := localizeCLIErrorForLocale(loc, err)
				if got != wantInternal || strings.Contains(got, secret) {
					t.Fatalf("loc=%s err=%v: got %q, want fail-closed %q", loc, err, got, wantInternal)
				}
			}
		}

		noPubNotFound := errx.NotFound("unknown.missing.key", "")
		if got := localizeCLIErrorForLocale(i18n.LocaleFR, noPubNotFound); got != i18n.T(i18n.LocaleFR, "desk.error.not_found") {
			t.Fatalf("kind fallback not_found fr = %q, want %q", got, i18n.T(i18n.LocaleFR, "desk.error.not_found"))
		}
	})
}
