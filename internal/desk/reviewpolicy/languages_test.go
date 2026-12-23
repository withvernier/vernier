package reviewpolicy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParsePolicyLanguages(t *testing.T) {
	for _, tc := range []struct {
		name string
		yaml string
		want LanguagesConfig
	}{
		{"empty policy", "", LanguagesConfig{Enforce: "off"}},
		{"omitted section", "version: 1\n", LanguagesConfig{Enforce: "off"}},
		{"empty section", "languages: {}\n", LanguagesConfig{Enforce: "off"}},
		{"document only", "languages:\n  document: de-DE\n", LanguagesConfig{Document: "de", Enforce: "off"}},
		{"communication only", "languages:\n  communication: fr-CA\n  enforce: off\n", LanguagesConfig{Communication: "fr", Enforce: "off"}},
		{"independent locales", "languages:\n  document: zh_Hans\n  communication: pt_BR.UTF-8\n  enforce: block\n", LanguagesConfig{Document: "zh-CN", Communication: "pt-BR", Enforce: "block"}},
		{"warn", "languages:\n  enforce: ' WARN '\n", LanguagesConfig{Enforce: "warn"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy, err := ParsePolicyYAML([]byte(tc.yaml))
			if err != nil {
				t.Fatal(err)
			}
			if policy.Languages != tc.want {
				t.Errorf("Languages = %+v, want %+v", policy.Languages, tc.want)
			}
		})
	}
}

func TestParsePolicyLanguagesRejectsInvalidSettings(t *testing.T) {
	for _, tc := range []struct {
		setting   string
		wantError string
	}{
		{"document: it", "languages.document"},
		{"document: en-", "languages.document"},
		{"communication: invalid", "languages.communication"},
		{"enforce: true", "languages.enforce"},
		{"enforce: strict", "languages.enforce"},
		{"unknown: en", "field unknown"},
		{"document: [en, ru]", "cannot unmarshal"},
	} {
		t.Run(tc.setting, func(t *testing.T) {
			_, err := ParsePolicyYAML([]byte("languages:\n  " + tc.setting + "\n"))
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Errorf("ParsePolicyYAML() error = %v, want %q", err, tc.wantError)
			}
		})
	}
}

func TestLoadRepoPolicyLanguages(t *testing.T) {
	repo := t.TempDir()
	if got := LoadRepoPolicy(repo).Languages; got != (LanguagesConfig{Enforce: "off"}) {
		t.Fatalf("missing policy language defaults = %+v", got)
	}
	path := filepath.Join(repo, RepoPolicyRelPath)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("languages:\n  document: en\n  communication: ru\n  enforce: block\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := LoadRepoPolicy(repo); got.Invalid || got.Languages != (LanguagesConfig{Document: "en", Communication: "ru", Enforce: "block"}) {
		t.Fatalf("loaded language configuration = %+v, invalid = %v", got.Languages, got.Invalid)
	}
	if err := os.WriteFile(path, []byte("languages:\n  enforcement: block\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := LoadRepoPolicy(repo); !got.Invalid || !strings.Contains(got.ParseError, "field enforcement") {
		t.Errorf("invalid language configuration was not reported, got invalid = %v, error = %q", got.Invalid, got.ParseError)
	}
}
