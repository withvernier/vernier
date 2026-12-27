package runtimeconfig

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

// Database configures PostgreSQL 17 connection, pool, and managed/system runtime settings.
type Database struct {
	URL                string `yaml:"url,omitempty" koanf:"url" json:"url,omitempty"`
	Mode               string `yaml:"mode,omitempty" koanf:"mode" json:"mode,omitempty"`
	MaxConns           int    `yaml:"max_conns,omitempty" koanf:"max_conns" json:"max_conns,omitempty"`
	StatementTimeoutMS int    `yaml:"statement_timeout_ms,omitempty" koanf:"statement_timeout_ms" json:"statement_timeout_ms,omitempty"`
	AllowInsecureTLS   bool   `yaml:"allow_insecure_tls,omitempty" koanf:"allow_insecure_tls" json:"allow_insecure_tls,omitempty"`
	AutoDownload       *bool  `yaml:"auto_download,omitempty" koanf:"auto_download" json:"auto_download,omitempty"`
	Bin                string `yaml:"bin,omitempty" koanf:"bin" json:"bin,omitempty"`
	MirrorURL          string `yaml:"mirror_url,omitempty" koanf:"mirror_url" json:"mirror_url,omitempty"`
	CacheDir           string `yaml:"cache_dir,omitempty" koanf:"cache_dir" json:"cache_dir,omitempty"`
	AutoBackup         *bool  `yaml:"auto_backup,omitempty" koanf:"auto_backup" json:"auto_backup,omitempty"`
}

// RAG configures vector backend, embeddings, reranking, and local llama.cpp runtime settings.
type RAG struct {
	VectorBackend          string        `yaml:"vector_backend,omitempty" koanf:"vector_backend" json:"vector_backend,omitempty"`
	EmbedProvider          string        `yaml:"embed_provider,omitempty" koanf:"embed_provider" json:"embed_provider,omitempty"`
	EmbedURL               string        `yaml:"embed_url,omitempty" koanf:"embed_url" json:"embed_url,omitempty"`
	EmbedModel             string        `yaml:"embed_model,omitempty" koanf:"embed_model" json:"embed_model,omitempty"`
	EmbedAPIKey            string        `yaml:"embed_api_key,omitempty" koanf:"embed_api_key" json:"embed_api_key,omitempty"`
	EmbedAllowInsecureHTTP bool          `yaml:"embed_allow_insecure_http,omitempty" koanf:"embed_allow_insecure_http" json:"embed_allow_insecure_http,omitempty"`
	RerankProvider         string        `yaml:"rerank_provider,omitempty" koanf:"rerank_provider" json:"rerank_provider,omitempty"`
	RerankURL              string        `yaml:"rerank_url,omitempty" koanf:"rerank_url" json:"rerank_url,omitempty"`
	RerankModel            string        `yaml:"rerank_model,omitempty" koanf:"rerank_model" json:"rerank_model,omitempty"`
	RerankAPIKey           string        `yaml:"rerank_api_key,omitempty" koanf:"rerank_api_key" json:"rerank_api_key,omitempty"`
	ModelsDir              string        `yaml:"models_dir,omitempty" koanf:"models_dir" json:"models_dir,omitempty"`
	LlamaServerBin         string        `yaml:"llama_server_bin,omitempty" koanf:"llama_server_bin" json:"llama_server_bin,omitempty"`
	LlamaCacheDir          string        `yaml:"llama_cache_dir,omitempty" koanf:"llama_cache_dir" json:"llama_cache_dir,omitempty"`
	LlamaEmbedModel        string        `yaml:"llama_embed_model,omitempty" koanf:"llama_embed_model" json:"llama_embed_model,omitempty"`
	LlamaRerankModel       string        `yaml:"llama_rerank_model,omitempty" koanf:"llama_rerank_model" json:"llama_rerank_model,omitempty"`
	LlamaIdleTTL           time.Duration `yaml:"llama_idle_ttl,omitempty" koanf:"llama_idle_ttl" json:"llama_idle_ttl,omitempty"`
	AllowedRoots           []string      `yaml:"allowed_roots,omitempty" koanf:"allowed_roots" json:"allowed_roots,omitempty"`
}

// Eval configures isolated evaluation workspace and concurrency settings.
type Eval struct {
	TempDir                    string `yaml:"temp_dir,omitempty" koanf:"temp_dir" json:"temp_dir,omitempty"`
	NoSharedNodeModulesSymlink bool   `yaml:"no_shared_node_modules_symlink,omitempty" koanf:"no_shared_node_modules_symlink" json:"no_shared_node_modules_symlink,omitempty"`
	WorktreeCopyNodeModules    bool   `yaml:"worktree_copy_node_modules,omitempty" koanf:"worktree_copy_node_modules" json:"worktree_copy_node_modules,omitempty"`
	GoMaxProcs                 int    `yaml:"gomaxprocs,omitempty" koanf:"gomaxprocs" json:"gomaxprocs,omitempty"`
	Slots                      int    `yaml:"slots,omitempty" koanf:"slots" json:"slots,omitempty"`
}

// Git configures remote synchronization and optional structural merge settings.
type Git struct {
	Remote          string `yaml:"remote,omitempty" koanf:"remote" json:"remote,omitempty"`
	AutoFetch       *bool  `yaml:"auto_fetch,omitempty" koanf:"auto_fetch" json:"auto_fetch,omitempty"`
	PushOnMerge     *bool  `yaml:"push_on_merge,omitempty" koanf:"push_on_merge" json:"push_on_merge,omitempty"`
	StructuralMerge bool   `yaml:"structural_merge,omitempty" koanf:"structural_merge" json:"structural_merge,omitempty"`
	MergirafBin     string `yaml:"mergiraf_bin,omitempty" koanf:"mergiraf_bin" json:"mergiraf_bin,omitempty"`
}

// Plugins configures out-of-process plugin discovery, custom directory, and trust pins.
type Plugins struct {
	Dir         string `yaml:"dir,omitempty" koanf:"dir" json:"dir,omitempty"`
	CustomDir   string `yaml:"custom_dir,omitempty" koanf:"custom_dir" json:"custom_dir,omitempty"`
	AllowCustom *bool  `yaml:"allow_custom,omitempty" koanf:"allow_custom" json:"allow_custom,omitempty"`
	PinsFile    string `yaml:"pins_file,omitempty" koanf:"pins_file" json:"pins_file,omitempty"`
}

// Coordinator configures coordinator process-level defaults and execution bounds.
type Coordinator struct {
	ConfigDir             string        `yaml:"config_dir,omitempty" koanf:"config_dir" json:"config_dir,omitempty"`
	MaxParallel           int           `yaml:"max_parallel,omitempty" koanf:"max_parallel" json:"max_parallel,omitempty"`
	IdleTimeout           time.Duration `yaml:"idle_timeout,omitempty" koanf:"idle_timeout" json:"idle_timeout,omitempty"`
	ChiefTimeout          time.Duration `yaml:"chief_timeout,omitempty" koanf:"chief_timeout" json:"chief_timeout,omitempty"`
	WorkerGoMaxProcs      int           `yaml:"worker_gomaxprocs,omitempty" koanf:"worker_gomaxprocs" json:"worker_gomaxprocs,omitempty"`
	HostCLIMaxParallel    int           `yaml:"host_cli_max_parallel,omitempty" koanf:"host_cli_max_parallel" json:"host_cli_max_parallel,omitempty"`
	HostCLISemDir         string        `yaml:"host_cli_sem_dir,omitempty" koanf:"host_cli_sem_dir" json:"host_cli_sem_dir,omitempty"`
	HostCLISemWaitTimeout time.Duration `yaml:"host_cli_sem_wait_timeout,omitempty" koanf:"host_cli_sem_wait_timeout" json:"host_cli_sem_wait_timeout,omitempty"`
	RunnerAllowedBinaries []string      `yaml:"runner_allowed_binaries,omitempty" koanf:"runner_allowed_binaries" json:"runner_allowed_binaries,omitempty"`
	TrustedMCPOrigins     []string      `yaml:"trusted_mcp_origins,omitempty" koanf:"trusted_mcp_origins" json:"trusted_mcp_origins,omitempty"`
}

// Logging configures structured logging verbosity and output format.
type Logging struct {
	Level  string `yaml:"level,omitempty" koanf:"level" json:"level,omitempty"`
	Format string `yaml:"format,omitempty" koanf:"format" json:"format,omitempty"`
}

// BoolPtr returns a pointer to v for optional boolean config fields.
func BoolPtr(v bool) *bool { return &v }

// BoolValue dereferences p or returns fallback when p is nil.
func BoolValue(p *bool, fallback bool) bool {
	if p == nil {
		return fallback
	}
	return *p
}

func validateSubconfigs(c Config) error {
	if err := checkDatabase(c.Database); err != nil {
		return err
	}
	if err := checkRAG(c.RAG); err != nil {
		return err
	}
	if err := checkEval(c.Eval); err != nil {
		return err
	}
	if err := checkGit(c.Git); err != nil {
		return err
	}
	if err := checkPlugins(c.Plugins); err != nil {
		return err
	}
	if err := checkCoordinator(c.Coordinator); err != nil {
		return err
	}
	return checkLogging(c.Logging)
}

func checkDatabase(d Database) error {
	mode := strings.ToLower(strings.TrimSpace(d.Mode))
	if mode != "" && mode != "auto" && mode != "system" && mode != "managed" {
		return errors.New("database.mode: ожидается auto, system или managed")
	}
	if d.MaxConns != 0 && (d.MaxConns < 1 || d.MaxConns > 256) {
		return errors.New("database.max_conns: от 1 до 256")
	}
	if d.StatementTimeoutMS < 0 || d.StatementTimeoutMS > 3600000 {
		return errors.New("database.statement_timeout_ms: от 0 до 3600000")
	}
	if d.MirrorURL != "" {
		if err := validateHTTPOrHTTPSURL(d.MirrorURL, "database.mirror_url"); err != nil {
			return err
		}
	}
	return nil
}

func checkRAG(r RAG) error {
	backend := strings.ToLower(strings.TrimSpace(r.VectorBackend))
	if backend != "" && backend != "auto" && backend != "hnsw" && backend != "local" && backend != "memory" && backend != "pgvector" {
		return errors.New("rag.vector_backend: ожидается auto, hnsw или pgvector")
	}
	if ep := strings.ToLower(strings.TrimSpace(r.EmbedProvider)); ep != "" {
		switch ep {
		case "auto", "none", "off", "disabled", "openai", "ollama", "llama":
		default:
			return fmt.Errorf("rag.embed_provider: неподдерживаемый провайдер %q", r.EmbedProvider)
		}
	}
	if rp := strings.ToLower(strings.TrimSpace(r.RerankProvider)); rp != "" {
		switch rp {
		case "auto", "none", "off", "disabled", "openai", "cohere", "http", "llama":
		default:
			return fmt.Errorf("rag.rerank_provider: неподдерживаемый провайдер %q", r.RerankProvider)
		}
	}
	if r.EmbedURL != "" {
		if err := validateHTTPOrHTTPSURL(r.EmbedURL, "rag.embed_url"); err != nil {
			return err
		}
	}
	if r.RerankURL != "" {
		if err := validateHTTPOrHTTPSURL(r.RerankURL, "rag.rerank_url"); err != nil {
			return err
		}
	}
	if r.LlamaIdleTTL != 0 && (r.LlamaIdleTTL < time.Second || r.LlamaIdleTTL > 24*time.Hour) {
		return errors.New("rag.llama_idle_ttl: от 1s до 24h")
	}
	return nil
}

func checkEval(e Eval) error {
	if e.TempDir != "" && !filepath.IsAbs(e.TempDir) {
		return errors.New("eval.temp_dir: ожидается абсолютный путь")
	}
	if e.GoMaxProcs < 0 || e.GoMaxProcs > 1024 {
		return errors.New("eval.gomaxprocs: от 0 до 1024")
	}
	if e.Slots < 0 || e.Slots > 64 {
		return errors.New("eval.slots: от 0 до 64")
	}
	return nil
}

func checkGit(g Git) error {
	if strings.ContainsAny(g.Remote, " \t\r\n") {
		return errors.New("git.remote: недопустимые пробельные символы")
	}
	return nil
}

func checkPlugins(p Plugins) error {
	if p.PinsFile != "" && !filepath.IsAbs(p.PinsFile) {
		return errors.New("plugins.pins_file: ожидается абсолютный путь")
	}
	return nil
}

func checkCoordinator(c Coordinator) error {
	if c.MaxParallel < 0 || c.MaxParallel > 128 {
		return errors.New("coordinator.max_parallel: от 0 до 128")
	}
	if c.IdleTimeout < 0 || c.IdleTimeout > 24*time.Hour {
		return errors.New("coordinator.idle_timeout: от 0 до 24h")
	}
	if c.ChiefTimeout < 0 || c.ChiefTimeout > 24*time.Hour {
		return errors.New("coordinator.chief_timeout: от 0 до 24h")
	}
	if c.WorkerGoMaxProcs < 0 || c.WorkerGoMaxProcs > 1024 {
		return errors.New("coordinator.worker_gomaxprocs: от 0 до 1024")
	}
	if c.HostCLIMaxParallel < 0 || c.HostCLIMaxParallel > 128 {
		return errors.New("coordinator.host_cli_max_parallel: от 0 до 128")
	}
	if c.HostCLISemWaitTimeout < 0 || c.HostCLISemWaitTimeout > time.Hour {
		return errors.New("coordinator.host_cli_sem_wait_timeout: от 0 до 1h")
	}
	for _, origin := range c.TrustedMCPOrigins {
		if !validHTTPSOrigin(origin) {
			return fmt.Errorf("coordinator.trusted_mcp_origins: ожидается HTTPS origin без авторизации, запроса и фрагмента: %q", origin)
		}
	}
	return nil
}

func checkLogging(l Logging) error {
	level := strings.ToLower(strings.TrimSpace(l.Level))
	if level != "" && level != "debug" && level != "info" && level != "warn" && level != "error" {
		return errors.New("logging.level: ожидается debug, info, warn или error")
	}
	format := strings.ToLower(strings.TrimSpace(l.Format))
	if format != "" && format != "text" && format != "json" {
		return errors.New("logging.format: ожидается text или json")
	}
	return nil
}

func validateHTTPOrHTTPSURL(raw, field string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("%s: ожидается корректный HTTP/HTTPS URL", field)
	}
	return nil
}
