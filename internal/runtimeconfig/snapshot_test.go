package runtimeconfig

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func envLookupFromMap(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func writeUnifiedTestConfig(t *testing.T) string {
	t.Helper()
	cfgDir := filepath.Join(t.TempDir(), "cfg")
	if err := os.Mkdir(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(cfgDir, "runtime.yaml")
	raw := []byte(`
backup:
  keep: 8
database:
  mode: system
  max_conns: 24
  statement_timeout_ms: 15000
  allow_insecure_tls: false
  auto_download: false
rag:
  vector_backend: pgvector
  embed_provider: openai
  embed_url: https://api.example.com/v1
  embed_model: text-embedding-3-small
  embed_api_key: sk-secret-embed
  rerank_provider: http
  rerank_url: https://rerank.example.com/v1
  rerank_api_key: sk-secret-rerank
  llama_idle_ttl: 5m
  allowed_roots:
    - /srv/docs
eval:
  temp_dir: /tmp/vrn-eval
  no_shared_node_modules_symlink: true
  gomaxprocs: 4
  slots: 2
git:
  remote: upstream
  auto_fetch: true
  push_on_merge: false
  structural_merge: true
  mergiraf_bin: /usr/local/bin/mergiraf
plugins:
  dir: /opt/vernier/plugins
  allow_custom: false
  pins_file: /etc/vernier/pins.json
coordinator:
  max_parallel: 6
  idle_timeout: 10m
  chief_timeout: 20m
  worker_gomaxprocs: 2
  host_cli_max_parallel: 3
  host_cli_sem_wait_timeout: 30s
  runner_allowed_binaries:
    - claude
    - codex
  trusted_mcp_origins:
    - https://mcp.example.com
logging:
  level: debug
  format: json
projects:
  proj-a:
    backup:
      keep: 14
`)
	if err := os.WriteFile(cfgPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return cfgPath
}

func TestUnifiedSchemaLoadSnapshotAndProvenance(t *testing.T) {
	cfgPath := writeUnifiedTestConfig(t)
	env := map[string]string{
		"VRN_DATABASE_URL": "postgres://vrn:supersecret@db.internal:5432/vernier?sslmode=require",
		"VRN_LOG_LEVEL":    "warn",
		"VRN_BACKUP_KEEP":  "19",
		"VRN_EVAL_SLOTS":   "4",
	}
	flags := map[string]FlagOverride{
		"logging.level": {Flag: "--log-level", Value: "error"},
		"server.mode":   {Flag: "--mode", Value: "remote"},
	}

	snap, err := LoadSnapshot(LoadOptions{
		ConfigPath: cfgPath,
		Project:    "proj-a",
		LookupEnv:  envLookupFromMap(env),
		Flags:      flags,
	})
	if err != nil {
		t.Fatalf("LoadSnapshot failed: %v", err)
	}
	assertUnifiedSnapshotValues(t, snap)
	assertUnifiedProvenanceAndRedaction(t, snap)
}

func assertUnifiedSnapshotValues(t *testing.T, snap *ConfigSnapshot) {
	t.Helper()
	if snap.Config.Backup.Keep != 19 {
		t.Fatalf("expected env to override project backup.keep=14 -> 19, got %d", snap.Config.Backup.Keep)
	}
	if snap.Config.Logging.Level != "error" || snap.Config.Logging.Format != "json" {
		t.Fatalf("unexpected logging config: %+v", snap.Config.Logging)
	}
	if snap.Config.Database.Mode != "system" || snap.Config.Database.MaxConns != 24 || snap.Config.Server.DBMaxConns != 24 {
		t.Fatalf("unexpected database config: %+v / server.db_max_conns=%d", snap.Config.Database, snap.Config.Server.DBMaxConns)
	}
	if BoolValue(snap.Config.Database.AutoDownload, true) {
		t.Fatal("expected database.auto_download=false")
	}
	if snap.Config.RAG.VectorBackend != "pgvector" || snap.Config.RAG.LlamaIdleTTL != 5*time.Minute {
		t.Fatalf("unexpected rag config: %+v", snap.Config.RAG)
	}
	if snap.Config.Eval.Slots != 4 || snap.Config.Eval.GoMaxProcs != 4 || snap.Config.Eval.TempDir != "/tmp/vrn-eval" {
		t.Fatalf("unexpected eval config: %+v", snap.Config.Eval)
	}
	if snap.Config.Git.Remote != "upstream" || !snap.Config.Git.StructuralMerge || !BoolValue(snap.Config.Git.AutoFetch, false) || BoolValue(snap.Config.Git.PushOnMerge, true) {
		t.Fatalf("unexpected git config: %+v", snap.Config.Git)
	}
	if snap.Config.Plugins.PinsFile != "/etc/vernier/pins.json" || BoolValue(snap.Config.Plugins.AllowCustom, true) {
		t.Fatalf("unexpected plugins config: %+v", snap.Config.Plugins)
	}
	if snap.Config.Coordinator.MaxParallel != 6 || snap.Config.Coordinator.ChiefTimeout != 20*time.Minute {
		t.Fatalf("unexpected coordinator config: %+v", snap.Config.Coordinator)
	}
}

func assertUnifiedProvenanceAndRedaction(t *testing.T, snap *ConfigSnapshot) {
	t.Helper()
	if p := snap.ProvenanceFor("backup.interval"); p.Kind != SourceDefault || p.Source != "default" {
		t.Fatalf("expected default provenance for backup.interval, got %+v", p)
	}
	if p := snap.ProvenanceFor("database.mode"); p.Kind != SourceFile || p.Source != "runtime.yaml" {
		t.Fatalf("expected runtime.yaml provenance for database.mode, got %+v", p)
	}
	if p := snap.ProvenanceFor("database.url"); p.Kind != SourceEnv || p.EnvVar != "VRN_DATABASE_URL" || !p.Secret {
		t.Fatalf("expected secret env provenance for database.url, got %+v", p)
	}
	if p := snap.ProvenanceFor("logging.level"); p.Kind != SourceFlag || p.Source != "flag:--log-level" {
		t.Fatalf("expected flag provenance for logging.level, got %+v", p)
	}
	view := snap.EffectiveView()
	if strings.Contains(view.Config.Database.URL, "supersecret") {
		t.Fatalf("database.url password leaked in EffectiveView: %q", view.Config.Database.URL)
	}
	if !strings.Contains(view.Config.Database.URL, "***") {
		t.Fatalf("expected masked DSN in EffectiveView, got %q", view.Config.Database.URL)
	}
	if view.Config.RAG.EmbedAPIKey != RedactedPlaceholder || view.Config.RAG.RerankAPIKey != RedactedPlaceholder {
		t.Fatalf("expected RAG API keys to be redacted, got embed=%q rerank=%q", view.Config.RAG.EmbedAPIKey, view.Config.RAG.RerankAPIKey)
	}
}

func TestCompatEnvRegistryAliasesAndAudit(t *testing.T) {
	testHome(t)

	// Deprecated aliases apply when canonical vars are absent and emit warnings.
	snap, err := LoadSnapshot(LoadOptions{
		LookupEnv: envLookupFromMap(map[string]string{
			"DATABASE_URL":         "postgres://u:pass@localhost:5432/db",
			"VRN_PG_NO_DOWNLOAD":   "true",
			"VRN_EMBED_PROVIDER":   "ollama",
			"VRN_EMBED_URL":        "http://127.0.0.1:11434",
			"VRN_PLUGIN_PINS_FILE": "/tmp/legacy-pins.json",
		}),
	})
	if err != nil {
		t.Fatalf("LoadSnapshot with deprecated aliases failed: %v", err)
	}
	if snap.Config.Database.URL == "" || BoolValue(snap.Config.Database.AutoDownload, true) {
		t.Fatalf("expected DATABASE_URL and inverted VRN_PG_NO_DOWNLOAD=true -> auto_download=false, got %+v", snap.Config.Database)
	}
	if snap.Config.RAG.EmbedProvider != "ollama" || snap.Config.Plugins.PinsFile != "/tmp/legacy-pins.json" {
		t.Fatalf("deprecated RAG/plugins aliases not applied: rag=%+v plugins=%+v", snap.Config.RAG, snap.Config.Plugins)
	}
	if p := snap.ProvenanceFor("plugins.pins_file"); !p.Deprecated || p.Replacement != "VRN_PLUGINS_PINS_FILE" {
		t.Fatalf("expected deprecated provenance for plugins.pins_file, got %+v", p)
	}
	if len(snap.Warnings) != 5 {
		t.Fatalf("expected 5 compat warnings, got %d: %+v", len(snap.Warnings), snap.Warnings)
	}

	// Canonical env var takes precedence over deprecated alias and marks warning as shadowed.
	snap2, err := LoadSnapshot(LoadOptions{
		LookupEnv: envLookupFromMap(map[string]string{
			"VRN_PLUGINS_PINS_FILE": "/tmp/canonical-pins.json",
			"VRN_PLUGIN_PINS_FILE":  "/tmp/legacy-pins.json",
		}),
	})
	if err != nil {
		t.Fatalf("LoadSnapshot canonical+deprecated failed: %v", err)
	}
	if snap2.Config.Plugins.PinsFile != "/tmp/canonical-pins.json" {
		t.Fatalf("canonical var must win, got %q", snap2.Config.Plugins.PinsFile)
	}
	if len(snap2.Warnings) != 1 || !snap2.Warnings[0].Shadowed {
		t.Fatalf("expected 1 shadowed warning, got %+v", snap2.Warnings)
	}

	// AuditEnvironment detects unknown VRN_* and deprecated aliases while ignoring IPC/bootstrap keys.
	report := AuditEnvironment([]string{
		"VRN_MODE=local",
		"VRN_TYPO_SETTING=1",
		"VRN_PLUGIN_PINS_FILE=/tmp/p.json",
		"VRN_PORT=8791",
		"VRN_MASTER_KEY=abc",
		"VRN_TEST_CUSTOM=1",
		"PATH=/usr/bin",
	}, AuditOptions{KnownIPC: []string{"VRN_PORT"}})
	if len(report.Unknown) != 1 || report.Unknown[0] != "VRN_TYPO_SETTING" {
		t.Fatalf("unexpected unknown vars: %+v", report.Unknown)
	}
	if len(report.Deprecated) != 1 || report.Deprecated[0].EnvVar != "VRN_PLUGIN_PINS_FILE" {
		t.Fatalf("unexpected deprecated vars: %+v", report.Deprecated)
	}
}

func TestSubconfigFailFastValidationAndCache(t *testing.T) {
	testHome(t)
	badYAMLs := []string{
		"database: {mode: invalid}",
		"database: {max_conns: 500}",
		"database: {statement_timeout_ms: -1}",
		"database: {mirror_url: ftp://bad}",
		"rag: {vector_backend: faiss}",
		"rag: {embed_provider: unknown}",
		"rag: {llama_idle_ttl: 500ms}",
		"eval: {temp_dir: relative/path}",
		"eval: {slots: 999}",
		"plugins: {pins_file: relative/pins.json}",
		"coordinator: {max_parallel: 999}",
		"coordinator: {trusted_mcp_origins: [http://insecure.example.com]}",
		"logging: {level: trace}",
		"logging: {format: xml}",
	}
	for _, raw := range badYAMLs {
		if _, err := parse([]byte(raw), ""); err == nil {
			t.Errorf("expected fail-fast validation error for %q", raw)
		}
	}

	// Bad env values fail fast instead of silently falling back.
	if _, err := LoadSnapshot(LoadOptions{LookupEnv: envLookupFromMap(map[string]string{"VRN_EVAL_SLOTS": "not-an-int"})}); err == nil {
		t.Fatal("expected error for invalid VRN_EVAL_SLOTS")
	}
	if _, err := LoadSnapshot(LoadOptions{LookupEnv: envLookupFromMap(map[string]string{"VRN_PG_AUTO_DOWNLOAD": "maybe"})}); err == nil {
		t.Fatal("expected error for invalid VRN_PG_AUTO_DOWNLOAD")
	}
	if _, err := LoadSnapshot(LoadOptions{ConfigPath: "relative/runtime.yaml"}); err == nil {
		t.Fatal("expected error for relative --config")
	}

	// Concurrent atomic snapshot cache safety under -race.
	ResetCurrentSnapshot()
	defer ResetCurrentSnapshot()
	if CurrentSnapshot() != nil {
		t.Fatal("expected nil snapshot after reset")
	}
	snap, err := LoadAndCache(LoadOptions{LookupEnv: envLookupFromMap(map[string]string{"VRN_LOG_LEVEL": "debug"})})
	if err != nil {
		t.Fatalf("LoadAndCache failed: %v", err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				if cur := CurrentSnapshot(); cur == nil || cur.Config.Logging.Level != "debug" {
					t.Errorf("unexpected cached snapshot: %+v", cur)
				}
			}
		}()
	}
	SetCurrentSnapshot(snap)
	wg.Wait()
}
