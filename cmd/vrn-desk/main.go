package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/alecthomas/kong"
	"gopkg.in/yaml.v3"
	"vernier/internal/coordinator"
	"vernier/internal/coordinator/acp"
	"vernier/internal/desk"
	"vernier/internal/desk/plugindesk"
	"vernier/internal/runtimeconfig"
)

var (
	buildVersion = "dev"
	buildCommit  = ""
	buildTime    = ""
)

func resolveDeskBuildInfo() desk.BuildInfo {
	info := desk.BuildInfo{
		Version:   strings.TrimSpace(buildVersion),
		Commit:    strings.TrimSpace(buildCommit),
		BuildTime: strings.TrimSpace(buildTime),
	}
	if info.Version == "" {
		info.Version = "dev"
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		dirty := false
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				if info.Commit == "" && s.Value != "" {
					info.Commit = s.Value[:min(len(s.Value), 12)]
				}
			case "vcs.time":
				info.BuildTime = cmp.Or(info.BuildTime, s.Value)
			case "vcs.modified":
				dirty = s.Value == "true"
			}
		}
		if dirty && info.Commit != "" && !strings.HasSuffix(info.Commit, "-dirty") {
			info.Commit += "-dirty"
		}
	}
	if exe, err := os.Executable(); err == nil {
		info.ExePath = exe
	}
	return info
}

const (
	errCodeProjectDirConflict  = "project_dir_conflict"
	exitCodeProjectDirConflict = 78
)

type structuredDeskError struct {
	Error   string `json:"vrn_error"`
	Message string `json:"message"`
}

func classifyServeError(err error) (string, int) {
	if err == nil {
		return "", 0
	}
	if strings.Contains(err.Error(), "каталог привязан к другому проекту") {
		return errCodeProjectDirConflict, exitCodeProjectDirConflict
	}
	return "", 1
}

func writeServeError(w io.Writer, err error) int {
	if err == nil {
		return 0
	}
	msg := desk.SanitizeDSN(err.Error())
	code, exitCode := classifyServeError(err)
	if code != "" {
		if payload, mErr := json.Marshal(structuredDeskError{Error: code, Message: msg}); mErr == nil {
			_, _ = fmt.Fprintln(w, string(payload))
		}
	}
	_, _ = fmt.Fprintln(w, msg)
	return exitCode
}

const backupUsage = `vrn-desk backup COMMAND
  backup create  -data DIR [-out DIR] [-backup DIR] [-file FILE] [-dsn DSN]
  backup verify  [-backup PATH | -file FILE] [PATH]
  backup restore [-backup PATH | -file FILE] [-data DIR] [--dry-run] [PATH]
  backup prune   [-dir DIR] [--keep N]`

type deskServeCLI struct {
	Data                  string `name:"data" help:"Отдельный каталог приложения"`
	Mode                  string `name:"mode" help:"Режим сервера: local (по умолчанию) или remote (или VRN_MODE)"`
	Listen                string `name:"listen" default:"127.0.0.1" help:"Интерфейс прослушивания HTTP (127.0.0.1 или 0.0.0.0 в Docker; любой IP в remote)"`
	Port                  int    `name:"port" default:"8791" help:"Локальный порт HTTP"`
	PublicHost            string `name:"public-host" help:"Ожидаемый заголовок Host (loopback в local, произвольный хост в remote)"`
	PublicURL             string `name:"public-url" help:"Публичный URL сервера, например https://desk.example.com (или VRN_PUBLIC_URL)"`
	TrustedProxies        string `name:"trusted-proxies" help:"Список доверенных reverse-proxy IP/CIDR через запятую (или VRN_TRUSTED_PROXIES)"`
	RAGAllowedRoots       string `name:"rag-allowed-roots" help:"Дополнительные разрешённые каталоги RAG в remote-режиме через запятую (или VRN_RAG_ALLOWED_ROOTS)"`
	RunnerAllowedBinaries string `name:"runner-allowed-binaries" help:"Белый список имён бинарников раннеров в remote-режиме через запятую (или VRN_RUNNER_ALLOWED_BINARIES)"`
	MCPAllowedOrigins     string `name:"mcp-allowed-origins" help:"Доверенные HTTPS origins MCP для ACP через запятую (или VRN_TRUSTED_MCP_ORIGINS)"`
	DatabaseURL           string `name:"database-url" help:"Строка подключения внешнего PostgreSQL 17+ (или VRN_DATABASE_URL / DATABASE_URL)"`
	DBMaxConns            int    `name:"db-max-conns" default:"0" help:"Максимальное число подключений к PostgreSQL (или VRN_DB_MAX_CONNS)"`
	ContainerMode         bool   `name:"container-mode" help:"Контейнерный режим прав доступа к каталогам и конфигам (или VRN_CONTAINER_MODE)"`
	Repo                  string `name:"repo" help:"Локальный Git-репозиторий для проверки своих задач"`
	Branch                string `name:"branch" help:"Локальная целевая ветка репозитория (по умолчанию автоопределение: origin/HEAD, main, master, develop или HEAD)"`
	Project               bool   `name:"project" help:"Рабочий режим без учебных данных, требуется -repo"`
	Maildir               string `name:"maildir" help:"Каталог входящих файлов .eml"`
	Notify                bool   `name:"notify" help:"Отправлять нативные Desktop-уведомления ОС о новых запросах L1–L3"`
	UIDir                 string `name:"ui-dir" help:"Каталог живых файлов UI на диске вместо встроенных ресурсов (или VRN_UI_DIR)"`
	PGMode                string `name:"pg-mode" help:"Режим PostgreSQL 17: auto, system или managed (или VRN_PG_MODE)"`
	PluginsDir            string `name:"plugins-dir" help:"Каталог официальных out-of-process плагинов (или VRN_PLUGINS_DIR)"`
	PluginsCustomDir      string `name:"plugins-custom-dir" help:"Каталог пользовательских плагинов (или VRN_PLUGINS_CUSTOM_DIR)"`
	PluginsPinsFile       string `name:"plugins-pins-file" help:"Файл закреплённых SHA-256 пинов плагинов (или VRN_PLUGIN_PINS_FILE)"`
	PluginsAllowCustom    bool   `name:"plugins-allow-custom" help:"Разрешить загрузку пользовательских плагинов (по умолчанию false в --mode=remote; или VRN_PLUGINS_ALLOW_CUSTOM)"`
}

type deskBackupCLI struct {
	Create struct {
		Data, Out, Backup, File, DSN string
		Extra                        []string `arg:"" optional:""`
	} `cmd:""`
	Verify struct {
		Backup, File string
		Args         []string `arg:"" optional:""`
	} `cmd:""`
	Restore struct {
		Backup, File, Data string
		DryRun             bool     `name:"dry-run"`
		Args               []string `arg:"" optional:""`
	} `cmd:""`
	Prune struct {
		Dir, Out string
		Keep     int      `default:"5"`
		Args     []string `arg:"" optional:""`
	} `cmd:""`
}

func hasDeskFlagExplicit(kctx *kong.Context, name string) bool {
	return kctx != nil && slices.ContainsFunc(kctx.Path, func(p *kong.Path) bool {
		return p != nil && p.Flag != nil && p.Flag.Name == name
	})
}

func normalizeDeskFlags(args []string, boolFlags map[string]bool) ([]string, error) {
	out := make([]string, 0, len(args))
	afterTerminator, expectValue, lastFlag := false, false, ""
	for _, arg := range args {
		if afterTerminator || expectValue {
			out, expectValue = append(out, arg), false
		} else if arg == "--" {
			afterTerminator, out = true, append(out, arg)
		} else if strings.HasPrefix(arg, "-") && arg != "-" && !strings.HasPrefix(arg, "---") {
			single := !strings.HasPrefix(arg, "--")
			stripped := strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-")
			name, _, hasEq := strings.Cut(stripped, "=")
			if single && len(name) > 1 {
				out = append(out, "--"+stripped)
			} else {
				out = append(out, arg)
			}
			if !hasEq && !boolFlags[name] {
				expectValue, lastFlag = true, name
			}
		} else {
			out = append(out, arg)
		}
	}
	if expectValue {
		return nil, fmt.Errorf("flag needs an argument: -%s", lastFlag)
	}
	return out, nil
}

func parseDeskSilentKong(name string, target any, args []string, boolFlags map[string]bool) (*kong.Context, error) {
	parser, err := kong.New(target, kong.Name(name), kong.Writers(io.Discard, io.Discard), kong.NoDefaultHelp(), kong.WithHyphenPrefixedParameters(true), kong.Exit(func(int) {}))
	if err != nil {
		return nil, err
	}
	norm, err := normalizeDeskFlags(args, boolFlags)
	if err != nil {
		return nil, err
	}
	return parser.Parse(norm)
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

func parseDeskServeFlags(home string, args []string, out, errOut io.Writer) (serveOptions, plugindesk.PluginConfig, string, bool, bool, error) {
	var cli deskServeCLI
	exited, exitCode := false, 0
	parser, err := kong.New(&cli, kong.Name("vrn-desk"), kong.Writers(out, errOut), kong.WithHyphenPrefixedParameters(true), kong.Exit(func(code int) { exited, exitCode = true, code }))
	if err != nil {
		return serveOptions{}, plugindesk.PluginConfig{}, "", false, false, err
	}
	boolFlags := map[string]bool{"h": true, "help": true, "container-mode": true, "project": true, "notify": true, "plugins-allow-custom": true}
	norm, err := normalizeDeskFlags(args, boolFlags)
	if err != nil {
		return serveOptions{}, plugindesk.PluginConfig{}, "", false, false, err
	}
	kctx, err := parser.Parse(norm)
	if exited {
		if exitCode == 0 {
			return serveOptions{}, plugindesk.PluginConfig{}, "", false, true, nil
		}
		return serveOptions{}, plugindesk.PluginConfig{}, "", false, false, errors.New("некорректные аргументы vrn-desk")
	}
	if err != nil {
		return serveOptions{}, plugindesk.PluginConfig{}, "", false, false, err
	}
	defaultDir := filepath.Join(home, ".vernier")
	if !hasDeskFlagExplicit(kctx, "data") {
		cli.Data = defaultDir
	}
	if !hasDeskFlagExplicit(kctx, "listen") {
		cli.Listen = ""
	}
	if !hasDeskFlagExplicit(kctx, "port") {
		if snap, loadErr := runtimeconfig.LoadSnapshot(runtimeconfig.LoadOptions{}); loadErr == nil && snap.Config.Server.Port > 0 {
			cli.Port = 0
		}
	}
	notifyExplicit, allowCustomExplicit := hasDeskFlagExplicit(kctx, "notify"), hasDeskFlagExplicit(kctx, "plugins-allow-custom")
	if !notifyExplicit {
		cli.Notify = desk.NotifyEnabledFromEnv()
	}
	if !cli.Project && cli.Data == defaultDir {
		cli.Data = filepath.Join(home, ".vernier-demo")
	}
	opts := serveOptions{
		Dir: cli.Data, Listen: cli.Listen, Port: cli.Port, Mode: strings.TrimSpace(cli.Mode),
		PublicHost: cli.PublicHost, PublicURL: strings.TrimSpace(cli.PublicURL),
		TrustedProxies: strings.TrimSpace(cli.TrustedProxies), RAGAllowedRoots: strings.TrimSpace(cli.RAGAllowedRoots),
		RunnerAllowedBinaries: strings.TrimSpace(cli.RunnerAllowedBinaries), MCPAllowedOrigins: strings.TrimSpace(cli.MCPAllowedOrigins),
		DatabaseURL: strings.TrimSpace(cli.DatabaseURL), DBMaxConns: cli.DBMaxConns, ContainerMode: cli.ContainerMode,
		Repo: cli.Repo, Branch: cli.Branch, Project: cli.Project, Maildir: cli.Maildir,
		Notify: cli.Notify, NotifyExplicit: notifyExplicit, UIDir: strings.TrimSpace(cli.UIDir),
	}
	pluginCfg := plugindesk.PluginConfig{
		PluginsDir: strings.TrimSpace(cli.PluginsDir), CustomDir: strings.TrimSpace(cli.PluginsCustomDir),
		PinsFile: strings.TrimSpace(cli.PluginsPinsFile), AllowCustom: cli.PluginsAllowCustom,
	}
	return opts, pluginCfg, strings.TrimSpace(cli.PGMode), allowCustomExplicit, false, nil
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "config" {
		if err := printRuntimeConfig(os.Stdout, os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(os.Args) > 1 && os.Args[1] == "backup" {
		if err := runBackup(ctx, os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "vrn-desk backup:", desk.SanitizeDSN(err.Error()))
			os.Exit(1)
		}
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	opts, pluginCfg, pgMode, allowCustomExplicit, helpShown, err := parseDeskServeFlags(home, os.Args[1:], os.Stdout, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if helpShown {
		return
	}
	if pgMode != "" {
		parsedMode, err := desk.ParsePGMode(pgMode)
		if err != nil {
			log.Fatal(err)
		}
		pgMode = string(parsedMode)
	}
	if err := serveWithPluginConfig(ctx, opts, pluginCfg, allowCustomExplicit, pgMode); err != nil {
		os.Exit(writeServeError(os.Stderr, err))
	}
}

func runBackup(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(backupUsage)
	}
	var cli deskBackupCLI
	kctx, err := parseDeskSilentKong("backup", &cli, args, map[string]bool{"dry-run": true})
	if err != nil {
		return errors.New(backupUsage)
	}
	var payload any
	switch kctx.Selected().Name {
	case "create":
		if len(cli.Create.Extra) != 0 {
			return errors.New(backupUsage)
		}
		if strings.TrimSpace(cli.Create.File) != "" && strings.TrimSpace(cli.Create.Backup) != "" {
			return errors.New("нельзя одновременно указывать -file и -backup")
		}
		payload, err = desk.BackupCreate(ctx, desk.BackupCreateOptions{
			DataDir: strings.TrimSpace(cli.Create.Data), OutDir: strings.TrimSpace(cli.Create.Out),
			BackupDir: strings.TrimSpace(cli.Create.Backup), ArchiveFile: strings.TrimSpace(cli.Create.File),
			DSN: strings.TrimSpace(cli.Create.DSN),
		})
	case "verify":
		target, targetErr := resolveBackupTarget(cli.Verify.Backup, cli.Verify.File, cli.Verify.Args)
		if targetErr != nil {
			return targetErr
		}
		if m, verifyErr := desk.BackupVerify(ctx, target); verifyErr != nil {
			err = verifyErr
		} else {
			payload = map[string]any{"valid": true, "manifest": m}
		}
	case "restore":
		target, targetErr := resolveBackupTarget(cli.Restore.Backup, cli.Restore.File, cli.Restore.Args)
		if targetErr != nil {
			return targetErr
		}
		payload, err = desk.BackupRestore(ctx, desk.BackupRestoreOptions{
			BackupDir: target, DataDir: strings.TrimSpace(cli.Restore.Data), DryRun: cli.Restore.DryRun,
		})
	case "prune":
		if len(cli.Prune.Args) > 1 {
			return errors.New(backupUsage)
		}
		pos := ""
		if len(cli.Prune.Args) == 1 {
			pos = strings.TrimSpace(cli.Prune.Args[0])
		}
		root := cmp.Or(strings.TrimSpace(cli.Prune.Dir), strings.TrimSpace(cli.Prune.Out), pos)
		if root == "" {
			return errors.New(backupUsage)
		}
		payload, err = desk.BackupPrune(ctx, root, cli.Prune.Keep)
	default:
		return errors.New(backupUsage)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(payload)
}

func resolveBackupTarget(backupFlag, fileFlag string, args []string) (string, error) {
	if len(args) > 1 {
		return "", errors.New(backupUsage)
	}
	b, f := strings.TrimSpace(backupFlag), strings.TrimSpace(fileFlag)
	if b != "" && f != "" {
		return "", errors.New("нельзя одновременно указывать -backup и -file")
	}
	pos := ""
	if len(args) == 1 {
		pos = strings.TrimSpace(args[0])
	}
	target := cmp.Or(b, f, pos)
	if target == "" {
		return "", errors.New(backupUsage)
	}
	return target, nil
}

func resolveServeAddresses(listen string, port int, publicHost string) (string, string, error) {
	resolved, err := resolveServeConfig(serveOptions{Listen: listen, Port: port, Mode: string(desk.ModeLocal), PublicHost: publicHost})
	if err != nil {
		return "", "", err
	}
	return resolved.BindAddr, resolved.ExpectedHost, nil
}

func serveWithOptions(ctx context.Context, opts serveOptions) error {
	return serveWithPluginConfig(ctx, opts, plugindesk.PluginConfig{}, false, "")
}

func serveWithPluginConfig(ctx context.Context, opts serveOptions, pluginCfg plugindesk.PluginConfig, allowCustomExplicit bool, pgMode string) error {
	resolved, err := resolveServeConfig(opts)
	if err != nil {
		return err
	}
	if resolved.Snapshot != nil {
		if pgMode != "" {
			updated := *resolved.Snapshot
			updated.Config.Database.Mode = pgMode
			runtimeconfig.SetCurrentSnapshot(&updated)
			resolved.Snapshot, resolved.DatabaseMode = &updated, pgMode
		}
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
	l, err := net.Listen(resolved.Network, resolved.BindAddr)
	if err != nil {
		return err
	}
	return serveOnListenerWithPlugins(ctx, opts, resolved, l, &pluginCfg)
}

func serveOnListener(ctx context.Context, opts serveOptions, resolved resolvedServeConfig, l net.Listener) error {
	return serveOnListenerWithPlugins(ctx, opts, resolved, l, nil)
}

func serveOnListenerWithPlugins(ctx context.Context, opts serveOptions, resolved resolvedServeConfig, l net.Listener, pluginCfg *plugindesk.PluginConfig) error {
	defer l.Close()
	expectedHost := resolved.ExpectedHost
	if expectedHost == "" {
		expectedHost = l.Addr().String()
	}
	deskOpts := desk.Options{
		DatabaseURL:   resolved.DatabaseURL,
		DBMaxConns:    resolved.DBMaxConns,
		ContainerMode: resolved.ContainerMode,
		RemoteMode:    resolved.ServerConfig.IsRemote(),
		Plugins:       pluginCfg,
	}
	var (
		app *desk.App
		err error
	)
	switch {
	case opts.Project:
		app, err = desk.OpenProjectWithOptions(ctx, opts.Dir, opts.Repo, opts.Branch, deskOpts)
	case (deskOpts.DatabaseURL != "" || resolved.ServerConfig.IsRemote()) && strings.TrimSpace(opts.Repo) != "":
		app, err = desk.OpenProjectWithOptions(ctx, opts.Dir, opts.Repo, opts.Branch, deskOpts)
	case deskOpts.DatabaseURL != "" || resolved.ServerConfig.IsRemote() || deskOpts.DBMaxConns > 0 || deskOpts.ContainerMode || deskOpts.Plugins != nil:
		app, err = desk.OpenWithOptions(ctx, opts.Dir, opts.Repo, opts.Branch, deskOpts)
	default:
		app, err = desk.Open(ctx, opts.Dir, opts.Repo, opts.Branch)
	}
	if err != nil {
		return err
	}
	defer app.Close()
	desk.ConfigureServer(app, resolved.ServerConfig)
	actualPort := opts.Port
	if addr, ok := l.Addr().(*net.TCPAddr); ok && addr.Port > 0 {
		actualPort = addr.Port
	}
	unregisterPort := app.RegisterRuntimePort(actualPort)
	defer unregisterPort()
	desk.SetBuildInfo(resolveDeskBuildInfo())
	if resolved.Notify {
		app.SetNotifier(desk.NewOSNotifier())
	}
	if trimmedUI := strings.TrimSpace(resolved.UIDir); trimmedUI != "" {
		app.SetUIDir(trimmedUI)
	}
	if opts.Project || (resolved.ServerConfig.IsRemote() && strings.TrimSpace(opts.Repo) != "") {
		watcher, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			app.WatchGit(watcher)
		}()
		defer func() { stop(); <-done }()
	}
	if resolved.ServerConfig.IsRemote() && (opts.Project || strings.TrimSpace(opts.Repo) != "") {
		stopGC := startWorktreeGCLoop(ctx, app, resolved.WorktreeGCInterval, resolved.WorktreeGCAge)
		defer stopGC()
	}
	if opts.Maildir != "" {
		watcher, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			ticker := time.NewTicker(15 * time.Second)
			defer ticker.Stop()
			last := ""
			for {
				count, problem := app.ImportMail(watcher, opts.Maildir)
				if watcher.Err() != nil {
					return
				}
				if count > 0 {
					log.Printf("Новых писем: %d", count)
				}
				if problem != nil {
					if problem.Error() != last {
						log.Print(problem)
					}
					last = problem.Error()
				} else {
					last = ""
				}
				select {
				case <-watcher.Done():
					return
				case <-ticker.C:
				}
			}
		}()
		defer func() { stop(); <-done }()
	}
	app.StartCoordinator()
	srv := newDeskHTTPServer(expectedHost, resolved, app) //nolint:contextcheck // App.Handler does not take context; internal prewarm listener binds to App's lifecycle context.
	done := make(chan error, 1)
	go func() { done <- srv.Serve(l) }()
	displayURL := resolved.PublicOrigin
	if displayURL == "" {
		displayURL = "http://" + expectedHost
	}
	log.Printf("Vernier [%s]  %s (listen %s)  |  %s", resolved.ServerConfig.NormalizedMode(), displayURL, l.Addr(), opts.Dir)
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		c, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_ = app.ShutdownEvents(c)
		return srv.Shutdown(c)
	}
}

// The server starts serving this probe after Desk has opened its database.
func withReadinessProbe(host string, next http.Handler) http.Handler {
	return withReadinessProbeConfig(host, nil, next)
}

func newDeskHTTPServer(expectedHost string, resolved resolvedServeConfig, app *desk.App) *http.Server {
	return &http.Server{
		Handler:           withReadinessProbeConfig(expectedHost, resolved.ServerConfig.TrustedProxies, app.Handler(expectedHost)),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      25 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}
