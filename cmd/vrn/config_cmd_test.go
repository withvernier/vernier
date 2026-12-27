package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/runtimeconfig"
)

func writePrivateRuntimeYAML(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "runtime.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestConfigShowProvenanceAndSecretRedaction(t *testing.T) {
	cfgPath := writePrivateRuntimeYAML(t, `
backup:
  keep: 7
logging:
  level: debug
projects:
  demo:
    backup:
      keep: 11
`)
	environ := []string{
		"VRN_DATABASE_URL=postgres://vrnuser:super-secret-pg-pass@db.internal:5432/vrn?sslmode=require",
		"VRN_RAG_EMBED_API_KEY=sk-embed-secret-val",
		"VRN_RERANK_API_KEY=sk-rerank-secret-val",
		"VRN_UNKNOWN_OPTION=1",
		"VRN_PORT=8791",
		"VRN_REPO=demo",
	}

	var jsonOut bytes.Buffer
	err := runConfigShow([]string{"--config", cfgPath, "--project", "demo", "--json"}, "", environ, &jsonOut)
	if err != nil {
		t.Fatalf("runConfigShow --json failed: %v", err)
	}
	rawJSON := jsonOut.String()
	for _, secret := range []string{"super-secret-pg-pass", "sk-embed-secret-val", "sk-rerank-secret-val"} {
		if strings.Contains(rawJSON, secret) {
			t.Fatalf("config show JSON leaked secret %q:\n%s", secret, rawJSON)
		}
	}

	var out configShowOutput
	if err := json.Unmarshal(jsonOut.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal config show JSON: %v\nraw:\n%s", err, rawJSON)
	}
	if out.ConfigPath != cfgPath || out.Project != "demo" {
		t.Fatalf("unexpected header metadata: path=%q project=%q", out.ConfigPath, out.Project)
	}
	if out.Config.Backup.Keep != 11 || out.Config.Logging.Level != "debug" {
		t.Fatalf("unexpected merged config values: keep=%d level=%q", out.Config.Backup.Keep, out.Config.Logging.Level)
	}
	if !strings.Contains(out.Config.Database.URL, "***") || !strings.Contains(out.Config.Database.URL, "db.internal") {
		t.Fatalf("expected sanitized DSN, got %q", out.Config.Database.URL)
	}
	if out.Config.RAG.EmbedAPIKey != runtimeconfig.RedactedPlaceholder || out.Config.RAG.RerankAPIKey != runtimeconfig.RedactedPlaceholder {
		t.Fatalf("expected redacted API keys, got embed=%q rerank=%q", out.Config.RAG.EmbedAPIKey, out.Config.RAG.RerankAPIKey)
	}

	provByKey := make(map[string]configProvenanceView, len(out.Provenance))
	for _, p := range out.Provenance {
		provByKey[p.Key] = p
	}
	if p := provByKey["logging.level"]; p.Kind != runtimeconfig.SourceFile {
		t.Fatalf("logging.level provenance = %+v, want runtime.yaml", p)
	}
	if p := provByKey["backup.keep"]; p.Kind != runtimeconfig.SourceProject || p.Source != "projects.demo" {
		t.Fatalf("backup.keep provenance = %+v, want projects.demo", p)
	}
	if p := provByKey["database.url"]; p.Kind != runtimeconfig.SourceEnv || p.EnvVar != "VRN_DATABASE_URL" || !p.Secret {
		t.Fatalf("database.url provenance = %+v, want secret env:VRN_DATABASE_URL", p)
	}
	if p := provByKey["rag.rerank_api_key"]; p.Kind != runtimeconfig.SourceEnv || !p.Deprecated || p.Replacement != "VRN_RAG_RERANK_API_KEY" || !p.Secret {
		t.Fatalf("rag.rerank_api_key provenance = %+v, want deprecated secret env", p)
	}
	if !slices.Equal(out.EnvAudit.Unknown, []string{"VRN_UNKNOWN_OPTION"}) {
		t.Fatalf("unexpected unknown env audit: %+v", out.EnvAudit.Unknown)
	}
	if len(out.Warnings) != 1 || out.Warnings[0].EnvVar != "VRN_RERANK_API_KEY" {
		t.Fatalf("unexpected compat warnings: %+v", out.Warnings)
	}

	// Verify default YAML and text formats also mask secrets and include provenance.
	for _, extraArgs := range [][]string{
		{"--config", cfgPath, "--project", "demo"},
		{"--config", cfgPath, "--project", "demo", "--format", "text"},
	} {
		var buf bytes.Buffer
		if err := runConfigShow(extraArgs, "", environ, &buf); err != nil {
			t.Fatalf("runConfigShow %v failed: %v", extraArgs, err)
		}
		text := buf.String()
		for _, secret := range []string{"super-secret-pg-pass", "sk-embed-secret-val", "sk-rerank-secret-val"} {
			if strings.Contains(text, secret) {
				t.Fatalf("config show %v leaked secret %q:\n%s", extraArgs, secret, text)
			}
		}
		if !strings.Contains(text, "logging.level") || !strings.Contains(text, "VRN_UNKNOWN_OPTION") {
			t.Fatalf("config show %v missing expected provenance/warnings:\n%s", extraArgs, text)
		}
	}
}

func TestConfigValidateSuccessStrictAndErrors(t *testing.T) {
	validPath := writePrivateRuntimeYAML(t, "logging:\n  level: info\n  format: json\n")

	// 1. Clean config + clean env passes including --strict.
	var cleanOut bytes.Buffer
	cleanEnv := []string{"VRN_PORT=8791", "VRN_REPO=myrepo", "VRN_LOG_LEVEL=warn"}
	if err := runConfigValidate([]string{"--config", validPath, "--strict", "--json"}, "", cleanEnv, &cleanOut); err != nil {
		t.Fatalf("expected clean strict validate to pass: %v\nout:\n%s", err, cleanOut.String())
	}
	var cleanRes configValidateOutput
	if err := json.Unmarshal(cleanOut.Bytes(), &cleanRes); err != nil {
		t.Fatalf("unmarshal clean validate JSON: %v", err)
	}
	if !cleanRes.OK || cleanRes.ProvenanceCount == 0 || len(cleanRes.UnknownEnv) != 0 || len(cleanRes.DeprecatedEnv) != 0 {
		t.Fatalf("unexpected clean validate output: %+v", cleanRes)
	}

	// 2. Deprecated + unknown VRN_* warns in normal mode and fails in --strict mode without leaking secrets.
	warnEnv := []string{
		"VRN_EMBED_KEY=sk-deprecated-secret-123",
		"VRN_TYPO_SETTING=yes",
	}
	var warnOut bytes.Buffer
	if err := runConfigValidate([]string{"--config", validPath, "--json"}, "", warnEnv, &warnOut); err != nil {
		t.Fatalf("non-strict validate with warnings should succeed: %v", err)
	}
	if strings.Contains(warnOut.String(), "sk-deprecated-secret-123") {
		t.Fatalf("validate output leaked secret:\n%s", warnOut.String())
	}
	var warnRes configValidateOutput
	if err := json.Unmarshal(warnOut.Bytes(), &warnRes); err != nil {
		t.Fatal(err)
	}
	if !warnRes.OK || !slices.Equal(warnRes.UnknownEnv, []string{"VRN_TYPO_SETTING"}) || len(warnRes.DeprecatedEnv) != 1 {
		t.Fatalf("unexpected warn validate output: %+v", warnRes)
	}

	var strictOut bytes.Buffer
	err := runConfigValidate([]string{"--config", validPath, "--strict", "--json"}, "", warnEnv, &strictOut)
	if err == nil {
		t.Fatalf("expected --strict validate to fail on unknown/deprecated env, out=%s", strictOut.String())
	}
	var strictRes configValidateOutput
	if uerr := json.Unmarshal(strictOut.Bytes(), &strictRes); uerr != nil || strictRes.OK || !strictRes.Strict {
		t.Fatalf("unexpected strict validate JSON: err=%v res=%+v", uerr, strictRes)
	}

	// 3. Invalid YAML fails fast with structured error.
	badPath := writePrivateRuntimeYAML(t, "unknown_root_key: true\n")
	var badOut bytes.Buffer
	if err := runConfigValidate([]string{"--config", badPath, "--json"}, "", nil, &badOut); err == nil {
		t.Fatalf("expected unknown YAML key to fail validation, out=%s", badOut.String())
	}
	var badRes configValidateOutput
	if err := json.Unmarshal(badOut.Bytes(), &badRes); err != nil || badRes.OK || badRes.Error == "" {
		t.Fatalf("unexpected invalid config JSON: err=%v res=%+v", err, badRes)
	}
}

func TestConfigRootCommandOfflineAndHelp(t *testing.T) {
	if !slices.Contains(publicRootCommands, "config") {
		t.Fatalf("publicRootCommands missing \"config\": %v", publicRootCommands)
	}

	var out, errOut bytes.Buffer
	if err := runWithProgram(t.Context(), "vrn", []string{"config", "--help"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn config --help failed: %v", err)
	}
	if !strings.Contains(out.String(), "show") || !strings.Contains(out.String(), "validate") {
		t.Fatalf("unexpected vrn config --help output:\n%s", out.String())
	}

	// End-to-end through root parser without any running Desk server.
	cfgPath := writePrivateRuntimeYAML(t, "logging:\n  level: warn\n")
	out.Reset()
	errOut.Reset()
	if err := runWithProgram(t.Context(), "vrn", []string{"config", "validate", "--config", cfgPath}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("vrn config validate failed: %v\nout:\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "Конфигурация валидна") {
		t.Fatalf("unexpected text output:\n%s", out.String())
	}

	// Unknown subcommand returns a clear error.
	if err := runWithProgram(t.Context(), "vrn", []string{"config", "bogus"}, strings.NewReader(""), &out, &errOut); err == nil {
		t.Fatal("expected error for unknown config subcommand")
	}
}
