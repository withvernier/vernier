package runtimeconfig

import (
	"fmt"
	"strings"
	"time"
)

func setConfigField(c *Config, key string, val any) error {
	if handled, err := setCoreField(c, key, val); handled {
		return err
	}
	if handled, err := setDatabaseRAGField(c, key, val); handled {
		return err
	}
	if handled, err := setRuntimeSubField(c, key, val); handled {
		return err
	}
	return fmt.Errorf("неизвестный ключ конфигурации %q", key)
}

func setCoreField(c *Config, key string, val any) (bool, error) {
	switch key {
	case "backup.directory":
		return assignString(&c.Backup.Directory, val)
	case "backup.interval":
		return assignDuration(&c.Backup.Interval, val)
	case "backup.keep":
		return assignInt(&c.Backup.Keep, val)
	case "backup.timeout":
		return assignDuration(&c.Backup.Timeout, val)
	case "startup.migration_idle_timeout":
		return assignDuration(&c.Startup.MigrationIdleTimeout, val)
	case "server.mode":
		return assignString(&c.Server.Mode, val)
	case "server.public_url":
		return assignString(&c.Server.PublicURL, val)
	case "server.public_host":
		return assignString(&c.Server.PublicHost, val)
	case "server.listen":
		return assignString(&c.Server.Listen, val)
	case "server.port":
		return assignInt(&c.Server.Port, val)
	case "server.ui_dir":
		return assignString(&c.Server.UIDir, val)
	case "server.container_mode":
		return assignBool(&c.Server.ContainerMode, val)
	case "server.trusted_proxies":
		return assignStrings(&c.Server.TrustedProxies, val)
	case "server.db_max_conns":
		return assignInt(&c.Server.DBMaxConns, val)
	case "server.worktree_gc_age":
		return assignDuration(&c.Server.WorktreeGCAge, val)
	case "server.worktree_gc_interval":
		return assignDuration(&c.Server.WorktreeGCInterval, val)
	case "server.rag_allowed_roots":
		return assignStrings(&c.Server.RAGAllowedRoots, val)
	case "server.runner_allowed_binaries":
		return assignStrings(&c.Server.RunnerAllowedBinaries, val)
	case "server.mcp_allowed_origins":
		return assignStrings(&c.Server.MCPAllowedOrigins, val)
	case "auth.session_ttl":
		return assignDuration(&c.Auth.SessionTTL, val)
	case "auth.allow_local_cookie":
		return assignBoolPtr(&c.Auth.AllowLocalCookie, val)
	case "auth.allowed_oauth_issuers":
		return assignStrings(&c.Auth.AllowedOAuthIssuers, val)
	case "auth.oauth_default_role":
		return assignString(&c.Auth.OAuthDefaultRole, val)
	case "auth.admin_logins":
		return assignStrings(&c.Auth.AdminLogins, val)
	default:
		return false, nil
	}
}

func setDatabaseRAGField(c *Config, key string, val any) (bool, error) {
	switch key {
	case "database.url":
		return assignString(&c.Database.URL, val)
	case "database.mode":
		return assignString(&c.Database.Mode, val)
	case "database.max_conns":
		return assignInt(&c.Database.MaxConns, val)
	case "database.statement_timeout_ms":
		return assignInt(&c.Database.StatementTimeoutMS, val)
	case "database.allow_insecure_tls":
		return assignBool(&c.Database.AllowInsecureTLS, val)
	case "database.auto_download":
		return assignBoolPtr(&c.Database.AutoDownload, val)
	case "database.bin":
		return assignString(&c.Database.Bin, val)
	case "database.mirror_url":
		return assignString(&c.Database.MirrorURL, val)
	case "database.cache_dir":
		return assignString(&c.Database.CacheDir, val)
	case "database.auto_backup":
		return assignBoolPtr(&c.Database.AutoBackup, val)
	case "rag.vector_backend":
		return assignString(&c.RAG.VectorBackend, val)
	case "rag.embed_provider":
		return assignString(&c.RAG.EmbedProvider, val)
	case "rag.embed_url":
		return assignString(&c.RAG.EmbedURL, val)
	case "rag.embed_model":
		return assignString(&c.RAG.EmbedModel, val)
	case "rag.embed_api_key":
		return assignString(&c.RAG.EmbedAPIKey, val)
	case "rag.embed_allow_insecure_http":
		return assignBool(&c.RAG.EmbedAllowInsecureHTTP, val)
	case "rag.rerank_provider":
		return assignString(&c.RAG.RerankProvider, val)
	case "rag.rerank_url":
		return assignString(&c.RAG.RerankURL, val)
	case "rag.rerank_model":
		return assignString(&c.RAG.RerankModel, val)
	case "rag.rerank_api_key":
		return assignString(&c.RAG.RerankAPIKey, val)
	case "rag.models_dir":
		return assignString(&c.RAG.ModelsDir, val)
	case "rag.llama_server_bin":
		return assignString(&c.RAG.LlamaServerBin, val)
	case "rag.llama_cache_dir":
		return assignString(&c.RAG.LlamaCacheDir, val)
	case "rag.llama_embed_model":
		return assignString(&c.RAG.LlamaEmbedModel, val)
	case "rag.llama_rerank_model":
		return assignString(&c.RAG.LlamaRerankModel, val)
	case "rag.llama_idle_ttl":
		return assignDuration(&c.RAG.LlamaIdleTTL, val)
	case "rag.allowed_roots":
		return assignStrings(&c.RAG.AllowedRoots, val)
	default:
		return false, nil
	}
}

func setRuntimeSubField(c *Config, key string, val any) (bool, error) {
	switch key {
	case "eval.temp_dir":
		return assignString(&c.Eval.TempDir, val)
	case "eval.no_shared_node_modules_symlink":
		return assignBool(&c.Eval.NoSharedNodeModulesSymlink, val)
	case "eval.worktree_copy_node_modules":
		return assignBool(&c.Eval.WorktreeCopyNodeModules, val)
	case "eval.gomaxprocs":
		return assignInt(&c.Eval.GoMaxProcs, val)
	case "eval.slots":
		return assignInt(&c.Eval.Slots, val)
	case "git.remote":
		return assignString(&c.Git.Remote, val)
	case "git.auto_fetch":
		return assignBoolPtr(&c.Git.AutoFetch, val)
	case "git.push_on_merge":
		return assignBoolPtr(&c.Git.PushOnMerge, val)
	case "git.structural_merge":
		return assignBool(&c.Git.StructuralMerge, val)
	case "git.mergiraf_bin":
		return assignString(&c.Git.MergirafBin, val)
	case "plugins.dir":
		return assignString(&c.Plugins.Dir, val)
	case "plugins.custom_dir":
		return assignString(&c.Plugins.CustomDir, val)
	case "plugins.allow_custom":
		return assignBoolPtr(&c.Plugins.AllowCustom, val)
	case "plugins.pins_file":
		return assignString(&c.Plugins.PinsFile, val)
	case "coordinator.config_dir":
		return assignString(&c.Coordinator.ConfigDir, val)
	case "coordinator.max_parallel":
		return assignInt(&c.Coordinator.MaxParallel, val)
	case "coordinator.idle_timeout":
		return assignDuration(&c.Coordinator.IdleTimeout, val)
	case "coordinator.chief_timeout":
		return assignDuration(&c.Coordinator.ChiefTimeout, val)
	case "coordinator.worker_gomaxprocs":
		return assignInt(&c.Coordinator.WorkerGoMaxProcs, val)
	case "coordinator.host_cli_max_parallel":
		return assignInt(&c.Coordinator.HostCLIMaxParallel, val)
	case "coordinator.host_cli_sem_dir":
		return assignString(&c.Coordinator.HostCLISemDir, val)
	case "coordinator.host_cli_sem_wait_timeout":
		return assignDuration(&c.Coordinator.HostCLISemWaitTimeout, val)
	case "coordinator.runner_allowed_binaries":
		return assignStrings(&c.Coordinator.RunnerAllowedBinaries, val)
	case "coordinator.trusted_mcp_origins":
		return assignStrings(&c.Coordinator.TrustedMCPOrigins, val)
	case "logging.level":
		return assignString(&c.Logging.Level, val)
	case "logging.format":
		return assignString(&c.Logging.Format, val)
	default:
		return false, nil
	}
}

func assignString(dst *string, val any) (bool, error) {
	s, ok := val.(string)
	if !ok {
		return true, fmt.Errorf("ожидается строка, получено %T", val)
	}
	*dst = s
	return true, nil
}

func assignInt(dst *int, val any) (bool, error) {
	n, ok := val.(int)
	if !ok {
		return true, fmt.Errorf("ожидается целое число, получено %T", val)
	}
	*dst = n
	return true, nil
}

func assignBool(dst *bool, val any) (bool, error) {
	b, ok := val.(bool)
	if !ok {
		return true, fmt.Errorf("ожидается логическое значение, получено %T", val)
	}
	*dst = b
	return true, nil
}

func assignBoolPtr(dst **bool, val any) (bool, error) {
	switch v := val.(type) {
	case bool:
		*dst = BoolPtr(v)
		return true, nil
	case *bool:
		*dst = v
		return true, nil
	default:
		return true, fmt.Errorf("ожидается логическое значение, получено %T", val)
	}
}

func assignDuration(dst *time.Duration, val any) (bool, error) {
	switch v := val.(type) {
	case time.Duration:
		*dst = v
		return true, nil
	case string:
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			return true, fmt.Errorf("ожидается длительность: %w", err)
		}
		*dst = d
		return true, nil
	default:
		return true, fmt.Errorf("ожидается длительность, получено %T", val)
	}
}

func assignStrings(dst *[]string, val any) (bool, error) {
	switch v := val.(type) {
	case []string:
		*dst = v
		return true, nil
	case string:
		*dst = splitCSV(v)
		return true, nil
	default:
		return true, fmt.Errorf("ожидается список строк, получено %T", val)
	}
}
