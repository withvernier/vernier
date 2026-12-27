package runtimeconfig

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// EnvValueType describes the expected value representation for a registered env var.
type EnvValueType string

const (
	EnvTypeString       EnvValueType = "string"
	EnvTypeInt          EnvValueType = "int"
	EnvTypeBool         EnvValueType = "bool"
	EnvTypeInvertedBool EnvValueType = "inverted_bool"
	EnvTypeDuration     EnvValueType = "duration"
	EnvTypeCSV          EnvValueType = "csv"
)

// EnvStatus marks whether an environment variable is active or deprecated.
type EnvStatus string

const (
	EnvStatusActive     EnvStatus = "active"
	EnvStatusDeprecated EnvStatus = "deprecated"
)

// EnvSpec declaratively registers a supported environment variable in the compat registry.
type EnvSpec struct {
	EnvVar       string       `json:"env_var"`
	CanonicalKey string       `json:"canonical_key"`
	Type         EnvValueType `json:"type"`
	Status       EnvStatus    `json:"status"`
	Replacement  string       `json:"replacement,omitempty"`
	Secret       bool         `json:"secret,omitempty"`
	HotReload    bool         `json:"hot_reload,omitempty"`
}

// CompatWarning reports a deprecated environment variable encountered during config loading.
type CompatWarning struct {
	EnvVar       string `json:"env_var"`
	CanonicalKey string `json:"canonical_key"`
	Replacement  string `json:"replacement"`
	Shadowed     bool   `json:"shadowed,omitempty"`
	Message      string `json:"message"`
}

// AuditOptions configures AuditEnvironment when inspecting process environment variables.
type AuditOptions struct {
	// KnownIPC lists internal IPC variable names (e.g. from processenv.AllIPCKeys())
	// that should not be reported as unknown VRN_* variables.
	KnownIPC []string
	// ExtraAllowed lists additional known non-config VRN_* variables (such as bootstrap/CLI keys).
	ExtraAllowed []string
}

// EnvAuditReport summarizes unknown and deprecated VRN_* variables in a process environment.
type EnvAuditReport struct {
	Unknown    []string        `json:"unknown,omitempty"`
	Deprecated []CompatWarning `json:"deprecated,omitempty"`
}

// envRegistry declares every operator environment variable supported by internal/runtimeconfig.
// Active specs are evaluated after deprecated aliases so canonical variables always take precedence.
var envRegistry = []EnvSpec{
	// Backup & startup.
	{EnvVar: "VRN_BACKUP_INTERVAL", CanonicalKey: "backup.interval", Type: EnvTypeDuration, Status: EnvStatusActive, HotReload: true},
	{EnvVar: "VRN_BACKUP_KEEP", CanonicalKey: "backup.keep", Type: EnvTypeInt, Status: EnvStatusActive, HotReload: true},
	{EnvVar: "VRN_BACKUP_TIMEOUT", CanonicalKey: "backup.timeout", Type: EnvTypeDuration, Status: EnvStatusActive, HotReload: true},
	{EnvVar: "VRN_MIGRATION_IDLE_TIMEOUT", CanonicalKey: "startup.migration_idle_timeout", Type: EnvTypeDuration, Status: EnvStatusActive},

	// Server & auth.
	{EnvVar: "VRN_MODE", CanonicalKey: "server.mode", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_PUBLIC_URL", CanonicalKey: "server.public_url", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_DOCKER_PUBLIC_HOST", CanonicalKey: "server.public_host", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_CONTAINER_MODE", CanonicalKey: "server.container_mode", Type: EnvTypeBool, Status: EnvStatusActive},
	{EnvVar: "VRN_TRUSTED_PROXIES", CanonicalKey: "server.trusted_proxies", Type: EnvTypeCSV, Status: EnvStatusActive},
	{EnvVar: "VRN_DB_MAX_CONNS", CanonicalKey: "server.db_max_conns", Type: EnvTypeInt, Status: EnvStatusActive},
	{EnvVar: "VRN_UI_DIR", CanonicalKey: "server.ui_dir", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_AUTH_SESSION_TTL", CanonicalKey: "auth.session_ttl", Type: EnvTypeDuration, Status: EnvStatusActive},
	{EnvVar: "VRN_OAUTH_ISSUER_ALLOWLIST", CanonicalKey: "auth.allowed_oauth_issuers", Type: EnvTypeCSV, Status: EnvStatusActive},
	{EnvVar: "VRN_OAUTH_DEFAULT_ROLE", CanonicalKey: "auth.oauth_default_role", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_ADMIN_LOGINS", CanonicalKey: "auth.admin_logins", Type: EnvTypeCSV, Status: EnvStatusActive},

	// Database.
	{EnvVar: "VRN_DATABASE_URL", CanonicalKey: "database.url", Type: EnvTypeString, Status: EnvStatusActive, Secret: true},
	{EnvVar: "DATABASE_URL", CanonicalKey: "database.url", Type: EnvTypeString, Status: EnvStatusDeprecated, Replacement: "VRN_DATABASE_URL", Secret: true},
	{EnvVar: "VRN_PG_MODE", CanonicalKey: "database.mode", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_DB_STATEMENT_TIMEOUT_MS", CanonicalKey: "database.statement_timeout_ms", Type: EnvTypeInt, Status: EnvStatusActive},
	{EnvVar: "VRN_DB_ALLOW_INSECURE_TLS", CanonicalKey: "database.allow_insecure_tls", Type: EnvTypeBool, Status: EnvStatusActive},
	{EnvVar: "VRN_PG_AUTO_DOWNLOAD", CanonicalKey: "database.auto_download", Type: EnvTypeBool, Status: EnvStatusActive},
	{EnvVar: "VRN_PG_NO_DOWNLOAD", CanonicalKey: "database.auto_download", Type: EnvTypeInvertedBool, Status: EnvStatusDeprecated, Replacement: "VRN_PG_AUTO_DOWNLOAD"},
	{EnvVar: "VRN_PG_BIN", CanonicalKey: "database.bin", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_PG_MIRROR_URL", CanonicalKey: "database.mirror_url", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_PG_CACHE_DIR", CanonicalKey: "database.cache_dir", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_AUTO_BACKUP", CanonicalKey: "database.auto_backup", Type: EnvTypeBool, Status: EnvStatusActive, HotReload: true},

	// RAG.
	{EnvVar: "VRN_RAG_VECTOR_BACKEND", CanonicalKey: "rag.vector_backend", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_RAG_EMBED_PROVIDER", CanonicalKey: "rag.embed_provider", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_EMBED_PROVIDER", CanonicalKey: "rag.embed_provider", Type: EnvTypeString, Status: EnvStatusDeprecated, Replacement: "VRN_RAG_EMBED_PROVIDER"},
	{EnvVar: "VRN_RAG_EMBED_URL", CanonicalKey: "rag.embed_url", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_EMBED_URL", CanonicalKey: "rag.embed_url", Type: EnvTypeString, Status: EnvStatusDeprecated, Replacement: "VRN_RAG_EMBED_URL"},
	{EnvVar: "VRN_RAG_EMBED_MODEL", CanonicalKey: "rag.embed_model", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_EMBED_MODEL", CanonicalKey: "rag.embed_model", Type: EnvTypeString, Status: EnvStatusDeprecated, Replacement: "VRN_RAG_EMBED_MODEL"},
	{EnvVar: "VRN_RAG_EMBED_API_KEY", CanonicalKey: "rag.embed_api_key", Type: EnvTypeString, Status: EnvStatusActive, Secret: true},
	{EnvVar: "VRN_EMBED_KEY", CanonicalKey: "rag.embed_api_key", Type: EnvTypeString, Status: EnvStatusDeprecated, Replacement: "VRN_RAG_EMBED_API_KEY", Secret: true},
	{EnvVar: "VRN_EMBED_ALLOW_INSECURE_HTTP", CanonicalKey: "rag.embed_allow_insecure_http", Type: EnvTypeBool, Status: EnvStatusActive},
	{EnvVar: "VRN_RAG_RERANK_PROVIDER", CanonicalKey: "rag.rerank_provider", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_RERANK_PROVIDER", CanonicalKey: "rag.rerank_provider", Type: EnvTypeString, Status: EnvStatusDeprecated, Replacement: "VRN_RAG_RERANK_PROVIDER"},
	{EnvVar: "VRN_RAG_RERANK_URL", CanonicalKey: "rag.rerank_url", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_RERANK_URL", CanonicalKey: "rag.rerank_url", Type: EnvTypeString, Status: EnvStatusDeprecated, Replacement: "VRN_RAG_RERANK_URL"},
	{EnvVar: "VRN_RAG_RERANK_MODEL", CanonicalKey: "rag.rerank_model", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_RERANK_MODEL", CanonicalKey: "rag.rerank_model", Type: EnvTypeString, Status: EnvStatusDeprecated, Replacement: "VRN_RAG_RERANK_MODEL"},
	{EnvVar: "VRN_RAG_RERANK_API_KEY", CanonicalKey: "rag.rerank_api_key", Type: EnvTypeString, Status: EnvStatusActive, Secret: true},
	{EnvVar: "VRN_RERANK_API_KEY", CanonicalKey: "rag.rerank_api_key", Type: EnvTypeString, Status: EnvStatusDeprecated, Replacement: "VRN_RAG_RERANK_API_KEY", Secret: true},
	{EnvVar: "VRN_RAG_MODELS_DIR", CanonicalKey: "rag.models_dir", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_LLAMA_SERVER_BIN", CanonicalKey: "rag.llama_server_bin", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_LLAMA_CACHE_DIR", CanonicalKey: "rag.llama_cache_dir", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_RAG_LLAMA_EMBED_MODEL", CanonicalKey: "rag.llama_embed_model", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_RAG_LLAMA_RERANK_MODEL", CanonicalKey: "rag.llama_rerank_model", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_RAG_LLAMA_IDLE_TTL", CanonicalKey: "rag.llama_idle_ttl", Type: EnvTypeDuration, Status: EnvStatusActive},
	{EnvVar: "VRN_RAG_ALLOWED_ROOTS", CanonicalKey: "rag.allowed_roots", Type: EnvTypeCSV, Status: EnvStatusActive},

	// Eval.
	{EnvVar: "VRN_TMPDIR", CanonicalKey: "eval.temp_dir", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_NO_SHARED_NODE_MODULES_SYMLINK", CanonicalKey: "eval.no_shared_node_modules_symlink", Type: EnvTypeBool, Status: EnvStatusActive},
	{EnvVar: "VRN_WORKTREE_COPY_NODE_MODULES", CanonicalKey: "eval.worktree_copy_node_modules", Type: EnvTypeBool, Status: EnvStatusActive},
	{EnvVar: "VRN_EVAL_GOMAXPROCS", CanonicalKey: "eval.gomaxprocs", Type: EnvTypeInt, Status: EnvStatusActive},
	{EnvVar: "VRN_EVAL_SLOTS", CanonicalKey: "eval.slots", Type: EnvTypeInt, Status: EnvStatusActive},

	// Git.
	{EnvVar: "VRN_GIT_REMOTE", CanonicalKey: "git.remote", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_GIT_AUTO_FETCH", CanonicalKey: "git.auto_fetch", Type: EnvTypeBool, Status: EnvStatusActive},
	{EnvVar: "VRN_GIT_PUSH_ON_MERGE", CanonicalKey: "git.push_on_merge", Type: EnvTypeBool, Status: EnvStatusActive},
	{EnvVar: "VRN_STRUCTURAL_MERGE", CanonicalKey: "git.structural_merge", Type: EnvTypeBool, Status: EnvStatusActive},
	{EnvVar: "VRN_MERGIRAF_BIN", CanonicalKey: "git.mergiraf_bin", Type: EnvTypeString, Status: EnvStatusActive},

	// Plugins.
	{EnvVar: "VRN_PLUGINS_DIR", CanonicalKey: "plugins.dir", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_PLUGINS_CUSTOM_DIR", CanonicalKey: "plugins.custom_dir", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_PLUGINS_ALLOW_CUSTOM", CanonicalKey: "plugins.allow_custom", Type: EnvTypeBool, Status: EnvStatusActive},
	{EnvVar: "VRN_PLUGINS_PINS_FILE", CanonicalKey: "plugins.pins_file", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_PLUGIN_PINS_FILE", CanonicalKey: "plugins.pins_file", Type: EnvTypeString, Status: EnvStatusDeprecated, Replacement: "VRN_PLUGINS_PINS_FILE"},

	// Coordinator.
	{EnvVar: "VRN_COORDINATOR_CONFIG_DIR", CanonicalKey: "coordinator.config_dir", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_COORDINATOR_MAX_PARALLEL", CanonicalKey: "coordinator.max_parallel", Type: EnvTypeInt, Status: EnvStatusActive},
	{EnvVar: "VRN_COORDINATOR_IDLE_TIMEOUT", CanonicalKey: "coordinator.idle_timeout", Type: EnvTypeDuration, Status: EnvStatusActive},
	{EnvVar: "VRN_COORDINATOR_CHIEF_TIMEOUT", CanonicalKey: "coordinator.chief_timeout", Type: EnvTypeDuration, Status: EnvStatusActive},
	{EnvVar: "VRN_WORKER_GOMAXPROCS", CanonicalKey: "coordinator.worker_gomaxprocs", Type: EnvTypeInt, Status: EnvStatusActive},
	{EnvVar: "VRN_HOST_CLI_MAX_PARALLEL", CanonicalKey: "coordinator.host_cli_max_parallel", Type: EnvTypeInt, Status: EnvStatusActive},
	{EnvVar: "VRN_HOST_CLI_SEM_DIR", CanonicalKey: "coordinator.host_cli_sem_dir", Type: EnvTypeString, Status: EnvStatusActive},
	{EnvVar: "VRN_HOST_CLI_SEM_WAIT_TIMEOUT", CanonicalKey: "coordinator.host_cli_sem_wait_timeout", Type: EnvTypeDuration, Status: EnvStatusActive},
	{EnvVar: "VRN_RUNNER_ALLOWED_BINARIES", CanonicalKey: "coordinator.runner_allowed_binaries", Type: EnvTypeCSV, Status: EnvStatusActive},
	{EnvVar: "VRN_TRUSTED_MCP_ORIGINS", CanonicalKey: "coordinator.trusted_mcp_origins", Type: EnvTypeCSV, Status: EnvStatusActive},

	// Logging.
	{EnvVar: "VRN_LOG_LEVEL", CanonicalKey: "logging.level", Type: EnvTypeString, Status: EnvStatusActive, HotReload: true},
	{EnvVar: "VRN_LOG_FORMAT", CanonicalKey: "logging.format", Type: EnvTypeString, Status: EnvStatusActive, HotReload: true},
}

// bootstrapKnownVRNKeys lists bootstrap/CLI/secret VRN_* env vars that are valid
// outside the runtimeconfig schema (e.g. VRN_CONFIG_FILE, VRN_DATA_DIR, VRN_MASTER_KEY).
var bootstrapKnownVRNKeys = map[string]bool{
	"VRN_CONFIG_FILE":               true,
	"VRN_DATA_DIR":                  true,
	"VRN_DEMO_DATA_DIR":             true,
	"VRN_DESK_BIN":                  true,
	"VRN_MASTER_KEY":                true,
	"VRN_SESSION_SECRET":            true,
	"VRN_OPERATOR_TOKEN":            true,
	"VRN_CONNECTOR_TOKEN":           true,
	"VRN_SERVER_URL":                true,
	"VRN_TOKEN":                     true,
	"VRN_PROJECT":                   true,
	"VRN_PROJECTS_FILE":             true,
	"VRN_CA_CERT":                   true,
	"VRN_LANG":                      true,
	"VRN_NOTIFY":                    true,
	"VRN_PR_TOKEN":                  true,
	"VRN_JIRA_URL":                  true,
	"VRN_JIRA_TOKEN":                true,
	"VRN_OAUTH_GITHUB_CLIENT_ID":    true,
	"VRN_OAUTH_GITHUB_CLIENT_SECRET": true,
	"VRN_OAUTH_GITHUB_URL":          true,
	"VRN_OAUTH_GITHUB_API_URL":      true,
	"VRN_OAUTH_GITLAB_CLIENT_ID":    true,
	"VRN_OAUTH_GITLAB_CLIENT_SECRET": true,
	"VRN_OAUTH_GITLAB_URL":          true,
	"VRN_OAUTH_GITEA_CLIENT_ID":     true,
	"VRN_OAUTH_GITEA_CLIENT_SECRET": true,
	"VRN_OAUTH_GITEA_URL":           true,
}

var envRegistryByName = func() map[string]EnvSpec {
	m := make(map[string]EnvSpec, len(envRegistry))
	for _, spec := range envRegistry {
		m[spec.EnvVar] = spec
	}
	return m
}()

var secretCanonicalKeys = func() map[string]bool {
	m := make(map[string]bool)
	for _, spec := range envRegistry {
		if spec.Secret {
			m[spec.CanonicalKey] = true
		}
	}
	return m
}()

// EnvRegistry returns a copy of all environment variables registered in the compat registry.
func EnvRegistry() []EnvSpec {
	out := make([]EnvSpec, len(envRegistry))
	copy(out, envRegistry)
	return out
}

// LookupEnvSpec returns the EnvSpec for name if registered in the compat registry.
func LookupEnvSpec(name string) (EnvSpec, bool) {
	spec, ok := envRegistryByName[strings.TrimSpace(name)]
	return spec, ok
}

// IsSecretKey reports whether canonicalKey holds sensitive secret material.
func IsSecretKey(canonicalKey string) bool {
	return secretCanonicalKeys[strings.TrimSpace(canonicalKey)]
}

// AuditEnvironment inspects environ (KEY=VALUE entries) for unknown VRN_* variables
// and deprecated compat-registry aliases.
func AuditEnvironment(environ []string, opts AuditOptions) EnvAuditReport {
	known := make(map[string]bool, len(opts.KnownIPC)+len(opts.ExtraAllowed))
	for _, k := range opts.KnownIPC {
		known[strings.TrimSpace(k)] = true
	}
	for _, k := range opts.ExtraAllowed {
		known[strings.TrimSpace(k)] = true
	}

	present := make(map[string]bool, len(environ))
	for _, entry := range environ {
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		present[k] = true
	}

	var report EnvAuditReport
	for k := range present {
		if spec, ok := envRegistryByName[k]; ok {
			if spec.Status == EnvStatusDeprecated {
				shadowed := spec.Replacement != "" && present[spec.Replacement]
				report.Deprecated = append(report.Deprecated, makeCompatWarning(spec, shadowed))
			}
			continue
		}
		if !strings.HasPrefix(k, "VRN_") {
			continue
		}
		if bootstrapKnownVRNKeys[k] || known[k] || strings.HasPrefix(k, "VRN_TEST_") {
			continue
		}
		report.Unknown = append(report.Unknown, k)
	}
	slices.Sort(report.Unknown)
	slices.SortFunc(report.Deprecated, func(a, b CompatWarning) int {
		return strings.Compare(a.EnvVar, b.EnvVar)
	})
	return report
}

func makeCompatWarning(spec EnvSpec, shadowed bool) CompatWarning {
	msg := fmt.Sprintf("переменная %s устарела (используйте %s или ключ %s в runtime.yaml)", spec.EnvVar, spec.Replacement, spec.CanonicalKey)
	if shadowed {
		msg = fmt.Sprintf("переменная %s устарела и перекрыта канонической %s", spec.EnvVar, spec.Replacement)
	}
	return CompatWarning{
		EnvVar:       spec.EnvVar,
		CanonicalKey: spec.CanonicalKey,
		Replacement:  spec.Replacement,
		Shadowed:     shadowed,
		Message:      msg,
	}
}

func applyEnvOverrides(c *Config, prov map[string]Provenance, lookup func(string) (string, bool)) ([]CompatWarning, error) {
	var warnings []CompatWarning
	activePresent := make(map[string]bool)
	for _, spec := range envRegistry {
		if spec.Status != EnvStatusActive {
			continue
		}
		if raw, ok := lookup(spec.EnvVar); ok && shouldApplyEnv(spec, raw) {
			activePresent[spec.CanonicalKey] = true
		}
	}

	// Pass 1: deprecated aliases (skipped if canonical env var is already set, still emits warning).
	for _, spec := range envRegistry {
		if spec.Status != EnvStatusDeprecated {
			continue
		}
		raw, ok := lookup(spec.EnvVar)
		if !ok || !shouldApplyEnv(spec, raw) {
			continue
		}
		if activePresent[spec.CanonicalKey] {
			warnings = append(warnings, makeCompatWarning(spec, true))
			continue
		}
		warnings = append(warnings, makeCompatWarning(spec, false))
		if err := applyEnvSpec(c, prov, spec, raw); err != nil {
			return nil, err
		}
	}

	// Pass 2: active canonical variables.
	for _, spec := range envRegistry {
		if spec.Status != EnvStatusActive {
			continue
		}
		raw, ok := lookup(spec.EnvVar)
		if !ok || !shouldApplyEnv(spec, raw) {
			continue
		}
		if err := applyEnvSpec(c, prov, spec, raw); err != nil {
			return nil, err
		}
	}
	syncSharedFields(c, prov)
	return warnings, nil
}

func shouldApplyEnv(spec EnvSpec, raw string) bool {
	trimmed := strings.TrimSpace(raw)
	switch spec.EnvVar {
	case "VRN_DB_MAX_CONNS", "VRN_AUTH_SESSION_TTL":
		return trimmed != ""
	default:
		if spec.Type == EnvTypeString && trimmed == "" {
			// Empty string env vars for optional strings are ignored unless explicitly meaningful.
			return false
		}
		if spec.Type == EnvTypeCSV && trimmed == "" {
			return false
		}
		return true
	}
}

func applyEnvSpec(c *Config, prov map[string]Provenance, spec EnvSpec, raw string) error {
	val, err := parseEnvValue(spec, raw)
	if err != nil {
		return err
	}
	if err := setConfigField(c, spec.CanonicalKey, val); err != nil {
		return fmt.Errorf("%s: %w", spec.EnvVar, err)
	}
	c.Sources[spec.CanonicalKey] = spec.EnvVar
	if prov != nil {
		prov[spec.CanonicalKey] = Provenance{
			Key:         spec.CanonicalKey,
			Kind:        SourceEnv,
			Source:      "env:" + spec.EnvVar,
			EnvVar:      spec.EnvVar,
			Deprecated:  spec.Status == EnvStatusDeprecated,
			Replacement: spec.Replacement,
			Secret:      spec.Secret,
		}
	}
	return nil
}

func parseEnvValue(spec EnvSpec, raw string) (any, error) {
	trimmed := strings.TrimSpace(raw)
	switch spec.Type {
	case EnvTypeString:
		if spec.CanonicalKey == "server.mode" || spec.CanonicalKey == "database.mode" || spec.CanonicalKey == "logging.level" || spec.CanonicalKey == "logging.format" {
			return strings.ToLower(trimmed), nil
		}
		return trimmed, nil
	case EnvTypeInt:
		n, err := strconv.Atoi(trimmed)
		if err != nil {
			return nil, fmt.Errorf("%s: ожидается целое число", spec.EnvVar)
		}
		return n, nil
	case EnvTypeBool, EnvTypeInvertedBool:
		v, ok := parseEnvBool(trimmed)
		if !ok {
			return nil, fmt.Errorf("%s: ожидается 1/0 или true/false", spec.EnvVar)
		}
		if spec.Type == EnvTypeInvertedBool {
			v = !v
		}
		return v, nil
	case EnvTypeDuration:
		d, err := time.ParseDuration(trimmed)
		if err != nil {
			return nil, fmt.Errorf("%s: ожидается длительность с единицей времени", spec.EnvVar)
		}
		return d, nil
	case EnvTypeCSV:
		return splitCSV(raw), nil
	default:
		return nil, fmt.Errorf("%s: неподдерживаемый тип %q", spec.EnvVar, spec.Type)
	}
}

func syncSharedFields(c *Config, prov map[string]Provenance) {
	// Keep server.db_max_conns and database.max_conns synchronized.
	if c.Server.DBMaxConns > 0 && c.Database.MaxConns == 0 {
		c.Database.MaxConns = c.Server.DBMaxConns
		if p, ok := prov["server.db_max_conns"]; ok {
			p.Key = "database.max_conns"
			prov["database.max_conns"] = p
		}
	} else if c.Database.MaxConns > 0 && c.Server.DBMaxConns == 0 {
		c.Server.DBMaxConns = c.Database.MaxConns
		if p, ok := prov["database.max_conns"]; ok {
			p.Key = "server.db_max_conns"
			prov["server.db_max_conns"] = p
		}
	}
	if len(c.RAG.AllowedRoots) > 0 && len(c.Server.RAGAllowedRoots) == 0 {
		c.Server.RAGAllowedRoots = slices.Clone(c.RAG.AllowedRoots)
	} else if len(c.Server.RAGAllowedRoots) > 0 && len(c.RAG.AllowedRoots) == 0 {
		c.RAG.AllowedRoots = slices.Clone(c.Server.RAGAllowedRoots)
	}
	if len(c.Coordinator.RunnerAllowedBinaries) > 0 && len(c.Server.RunnerAllowedBinaries) == 0 {
		c.Server.RunnerAllowedBinaries = slices.Clone(c.Coordinator.RunnerAllowedBinaries)
	} else if len(c.Server.RunnerAllowedBinaries) > 0 && len(c.Coordinator.RunnerAllowedBinaries) == 0 {
		c.Coordinator.RunnerAllowedBinaries = slices.Clone(c.Server.RunnerAllowedBinaries)
	}
	if len(c.Coordinator.TrustedMCPOrigins) > 0 && len(c.Server.MCPAllowedOrigins) == 0 {
		c.Server.MCPAllowedOrigins = slices.Clone(c.Coordinator.TrustedMCPOrigins)
	} else if len(c.Server.MCPAllowedOrigins) > 0 && len(c.Coordinator.TrustedMCPOrigins) == 0 {
		c.Coordinator.TrustedMCPOrigins = slices.Clone(c.Server.MCPAllowedOrigins)
	}
}
