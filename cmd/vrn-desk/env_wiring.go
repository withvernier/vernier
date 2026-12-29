package main

import (
	"cmp"
	"context"
	"errors"
	"io"
	"maps"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
	"vernier/internal/coordinator"
	"vernier/internal/coordinator/acp"
	"vernier/internal/desk"
	"vernier/internal/desk/plugindesk"
	"vernier/internal/runtimeconfig"
)

func resolveServeRuntime(opts serveOptions, pluginCfg plugindesk.PluginConfig, allowCustomExplicit bool, pgMode string) (resolvedServeConfig, plugindesk.PluginConfig, error) {
	normalizedPGMode := ""
	if trimmed := strings.TrimSpace(pgMode); trimmed != "" {
		parsedMode, err := desk.ParsePGMode(trimmed)
		if err != nil {
			return resolvedServeConfig{}, plugindesk.PluginConfig{}, err
		}
		normalizedPGMode = string(parsedMode)
	}
	resolved, err := resolveServeConfig(opts)
	if err != nil {
		return resolvedServeConfig{}, plugindesk.PluginConfig{}, err
	}
	wiredPlugins, err := applyRuntimeEnvWiring(&resolved, pluginCfg, allowCustomExplicit, normalizedPGMode)
	if err != nil {
		return resolvedServeConfig{}, plugindesk.PluginConfig{}, err
	}
	return resolved, wiredPlugins, nil
}

func applyRuntimeEnvWiring(resolved *resolvedServeConfig, pluginCfg plugindesk.PluginConfig, allowCustomExplicit bool, pgMode string) (plugindesk.PluginConfig, error) {
	normalizedPGMode := ""
	if trimmed := strings.TrimSpace(pgMode); trimmed != "" {
		parsedMode, err := desk.ParsePGMode(trimmed)
		if err != nil {
			return plugindesk.PluginConfig{}, err
		}
		normalizedPGMode = string(parsedMode)
	}
	if resolved.Snapshot != nil {
		if normalizedPGMode != "" {
			updated := *resolved.Snapshot
			updated.Config.Database.Mode = normalizedPGMode
			prov := maps.Clone(resolved.Snapshot.Provenance)
			if prov == nil {
				prov = make(map[string]runtimeconfig.Provenance, 1)
			}
			prov["database.mode"] = runtimeconfig.Provenance{
				Key:    "database.mode",
				Kind:   runtimeconfig.SourceFlag,
				Source: "flag:--pg-mode",
			}
			updated.Provenance = prov
			resolved.Snapshot, resolved.DatabaseMode = &updated, normalizedPGMode
		}
		runtimeconfig.SetCurrentSnapshot(resolved.Snapshot)
		rcPlugins := plugindesk.PluginConfigFromRuntimeConfig(resolved.Snapshot.Config.Plugins)
		pluginCfg.PluginsDir = cmp.Or(strings.TrimSpace(pluginCfg.PluginsDir), rcPlugins.PluginsDir)
		pluginCfg.CustomDir = cmp.Or(strings.TrimSpace(pluginCfg.CustomDir), rcPlugins.CustomDir)
		pluginCfg.PinsFile = cmp.Or(strings.TrimSpace(pluginCfg.PinsFile), rcPlugins.PinsFile)
		if !allowCustomExplicit {
			pluginCfg.AllowCustom = runtimeconfig.BoolValue(resolved.Snapshot.Config.Plugins.AllowCustom, false)
		}
		promptsDir := ""
		if cfgDir := strings.TrimSpace(resolved.Snapshot.Config.Coordinator.ConfigDir); cfgDir != "" {
			promptsDir = filepath.Join(cfgDir, "prompts")
		}
		coordinator.SetDefaultPromptsDir(promptsDir)
	} else if resolved.ServerConfig.IsRemote() && !allowCustomExplicit {
		pluginCfg.AllowCustom = false
	}
	acp.SetDefaultTrustedMCPOrigins(resolved.ServerConfig.MCPAllowedOrigins)
	return pluginCfg, nil
}

func buildDeskOptions(resolved resolvedServeConfig, pluginCfg *plugindesk.PluginConfig) desk.Options {
	var rtCfg *runtimeconfig.Config
	if resolved.Snapshot != nil {
		cfgCopy := resolved.Snapshot.Config
		rtCfg = &cfgCopy
	}
	return desk.Options{
		DatabaseURL:   resolved.DatabaseURL,
		DBMaxConns:    resolved.DBMaxConns,
		ContainerMode: resolved.ContainerMode,
		RemoteMode:    resolved.ServerConfig.IsRemote(),
		Plugins:       pluginCfg,
		RuntimeConfig: rtCfg,
	}
}

func hasConfiguredServePort(configPath string) bool {
	snap, err := runtimeconfig.LoadSnapshot(runtimeconfig.LoadOptions{ConfigPath: strings.TrimSpace(configPath)})
	return err == nil && snap.Config.Server.Port > 0
}

func printRuntimeConfig(out io.Writer, args []string) error {
	var cli struct {
		Data    string   `name:"data" help:"Дополнительно проверить копии в каталоге данных"`
		Project []string `arg:"" optional:""`
	}
	if _, err := parseDeskSilentKong("config", &cli, args, nil); err != nil {
		return err
	}
	if len(cli.Project) > 1 {
		return errors.New("vrn-desk config [-data DIR] [project-key]")
	}
	project := ""
	if len(cli.Project) == 1 {
		project = cli.Project[0]
	}
	cfg, err := runtimeconfig.LoadForProject(project)
	if err != nil {
		return err
	}
	var status *desk.BackupStatus
	if cli.Data != "" {
		report, err := desk.InspectBackups(context.Background(), cli.Data, cfg.Backup)
		if err != nil {
			return err
		}
		status = &report
	}
	enc := yaml.NewEncoder(out)
	defer enc.Close()
	enc.SetIndent(2)
	return enc.Encode(struct {
		Config     runtimeconfig.Config `yaml:"settings"`
		Sources    map[string]string    `yaml:"overrides"`
		AutoBackup bool                 `yaml:"auto_backup"`
		Status     *desk.BackupStatus   `yaml:"backup_status,omitempty"`
	}{cfg, cfg.Sources, desk.AutoBackupEnabled(), status})
}
