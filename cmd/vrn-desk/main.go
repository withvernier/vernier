package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"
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
		var dirty bool
		for _, setting := range bi.Settings {
			switch setting.Key {
			case "vcs.revision":
				if info.Commit == "" && setting.Value != "" {
					if len(setting.Value) > 12 {
						info.Commit = setting.Value[:12]
					} else {
						info.Commit = setting.Value
					}
				}
			case "vcs.time":
				if info.BuildTime == "" {
					info.BuildTime = setting.Value
				}
			case "vcs.modified":
				dirty = setting.Value == "true"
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

func printRuntimeConfig(out io.Writer, args []string) error {
	flags := flag.NewFlagSet("config", flag.ContinueOnError)
	data := flags.String("data", "", "Дополнительно проверить копии в каталоге данных")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 1 {
		return errors.New("vrn-desk config [-data DIR] [project-key]")
	}
	project := flags.Arg(0)
	cfg, err := runtimeconfig.LoadForProject(project)
	if err != nil {
		return err
	}
	var status *desk.BackupStatus
	if *data != "" {
		report, err := desk.InspectBackups(context.Background(), *data, cfg.Backup)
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
	dir := flag.String("data", filepath.Join(home, ".vernier"), "Отдельный каталог приложения")
	mode := flag.String("mode", strings.TrimSpace(os.Getenv("VRN_MODE")), "Режим сервера: local (по умолчанию) или remote (или VRN_MODE)")
	listen := flag.String("listen", "127.0.0.1", "Интерфейс прослушивания HTTP (127.0.0.1 или 0.0.0.0 в Docker; любой IP в remote)")
	port := flag.Int("port", 8791, "Локальный порт HTTP")
	publicHost := flag.String("public-host", os.Getenv("VRN_DOCKER_PUBLIC_HOST"), "Ожидаемый заголовок Host (loopback в local, произвольный хост в remote)")
	publicURL := flag.String("public-url", strings.TrimSpace(os.Getenv("VRN_PUBLIC_URL")), "Публичный URL сервера, например https://desk.example.com (или VRN_PUBLIC_URL)")
	trustedProxies := flag.String("trusted-proxies", strings.TrimSpace(os.Getenv("VRN_TRUSTED_PROXIES")), "Список доверенных reverse-proxy IP/CIDR через запятую (или VRN_TRUSTED_PROXIES)")
	ragAllowedRoots := flag.String("rag-allowed-roots", strings.TrimSpace(os.Getenv("VRN_RAG_ALLOWED_ROOTS")), "Дополнительные разрешённые каталоги RAG в remote-режиме через запятую (или VRN_RAG_ALLOWED_ROOTS)")
	runnerAllowedBinaries := flag.String("runner-allowed-binaries", strings.TrimSpace(os.Getenv("VRN_RUNNER_ALLOWED_BINARIES")), "Белый список имён бинарников раннеров в remote-режиме через запятую (или VRN_RUNNER_ALLOWED_BINARIES)")
	mcpAllowedOrigins := flag.String("mcp-allowed-origins", strings.TrimSpace(os.Getenv("VRN_TRUSTED_MCP_ORIGINS")), "Доверенные HTTPS origins MCP для ACP через запятую (или VRN_TRUSTED_MCP_ORIGINS)")
	databaseURL := flag.String("database-url", strings.TrimSpace(os.Getenv("VRN_DATABASE_URL")), "Строка подключения внешнего PostgreSQL 17+ (или VRN_DATABASE_URL / DATABASE_URL)")
	dbMaxConns := flag.Int("db-max-conns", 0, "Максимальное число подключений к PostgreSQL (или VRN_DB_MAX_CONNS)")
	containerMode := flag.Bool("container-mode", runtimeconfig.IsContainerMode(), "Контейнерный режим прав доступа к каталогам и конфигам (или VRN_CONTAINER_MODE)")
	repo := flag.String("repo", "", "Локальный Git-репозиторий для проверки своих задач")
	branch := flag.String("branch", "", "Локальная целевая ветка репозитория (по умолчанию автоопределение: origin/HEAD, main, master, develop или HEAD)")
	project := flag.Bool("project", false, "Рабочий режим без учебных данных, требуется -repo")
	maildir := flag.String("maildir", "", "Каталог входящих файлов .eml")
	notify := flag.Bool("notify", desk.NotifyEnabledFromEnv(), "Отправлять нативные Desktop-уведомления ОС о новых запросах L1–L3")
	uiDir := flag.String("ui-dir", strings.TrimSpace(os.Getenv("VRN_UI_DIR")), "Каталог живых файлов UI на диске вместо встроенных ресурсов (или VRN_UI_DIR)")
	pgMode := flag.String("pg-mode", strings.TrimSpace(os.Getenv("VRN_PG_MODE")), "Режим PostgreSQL 17: auto, system или managed (или VRN_PG_MODE)")
	pluginEnv := plugindesk.PluginConfigFromEnv()
	pluginsDir := flag.String("plugins-dir", pluginEnv.PluginsDir, "Каталог официальных out-of-process плагинов (или VRN_PLUGINS_DIR)")
	pluginsCustomDir := flag.String("plugins-custom-dir", pluginEnv.CustomDir, "Каталог пользовательских плагинов (или VRN_PLUGINS_CUSTOM_DIR)")
	pluginsPinsFile := flag.String("plugins-pins-file", pluginEnv.PinsFile, "Файл закреплённых SHA-256 пинов плагинов (или VRN_PLUGIN_PINS_FILE)")
	pluginsAllowCustom := flag.Bool("plugins-allow-custom", pluginEnv.AllowCustom, "Разрешить загрузку пользовательских плагинов (по умолчанию false в --mode=remote; или VRN_PLUGINS_ALLOW_CUSTOM)")
	flag.Parse()
	notifyExplicit := false
	allowCustomExplicit := false
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "notify":
			notifyExplicit = true
		case "plugins-allow-custom":
			allowCustomExplicit = true
		}
	})
	if strings.TrimSpace(*pgMode) != "" {
		parsedMode, err := desk.ParsePGMode(*pgMode)
		if err != nil {
			log.Fatal(err)
		}
		if err := os.Setenv("VRN_PG_MODE", string(parsedMode)); err != nil {
			log.Fatal(err)
		}
	}
	if !*project && *dir == filepath.Join(home, ".vernier") {
		*dir = filepath.Join(home, ".vernier-demo")
	}
	pluginCfg := plugindesk.PluginConfig{
		PluginsDir:  strings.TrimSpace(*pluginsDir),
		CustomDir:   strings.TrimSpace(*pluginsCustomDir),
		PinsFile:    strings.TrimSpace(*pluginsPinsFile),
		AllowCustom: *pluginsAllowCustom,
	}
	if err := serveWithPluginConfig(ctx, serveOptions{
		Dir:                   *dir,
		Listen:                *listen,
		Port:                  *port,
		Mode:                  *mode,
		PublicHost:            *publicHost,
		PublicURL:             *publicURL,
		TrustedProxies:        *trustedProxies,
		RAGAllowedRoots:       *ragAllowedRoots,
		RunnerAllowedBinaries: *runnerAllowedBinaries,
		MCPAllowedOrigins:     *mcpAllowedOrigins,
		DatabaseURL:           *databaseURL,
		DBMaxConns:            *dbMaxConns,
		ContainerMode:         *containerMode,
		Repo:                  *repo,
		Branch:                *branch,
		Project:               *project,
		Maildir:               *maildir,
		Notify:                *notify,
		NotifyExplicit:        notifyExplicit,
		UIDir:                 *uiDir,
	}, pluginCfg, allowCustomExplicit); err != nil {
		os.Exit(writeServeError(os.Stderr, err))
	}
}

func runBackup(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(backupUsage)
	}
	sub, rest := args[0], args[1:]
	newFlags := func(name string) *flag.FlagSet {
		f := flag.NewFlagSet("backup "+name, flag.ContinueOnError)
		f.SetOutput(io.Discard)
		return f
	}
	var payload any
	var err error
	switch sub {
	case "create":
		f := newFlags("create")
		dataDir := f.String("data", "", "")
		outDir := f.String("out", "", "")
		backupDir := f.String("backup", "", "")
		archiveFile := f.String("file", "", "")
		dsn := f.String("dsn", "", "")
		if f.Parse(rest) != nil || f.NArg() != 0 {
			return errors.New(backupUsage)
		}
		if strings.TrimSpace(*archiveFile) != "" && strings.TrimSpace(*backupDir) != "" {
			return errors.New("нельзя одновременно указывать -file и -backup")
		}
		payload, err = desk.BackupCreate(ctx, desk.BackupCreateOptions{
			DataDir:     strings.TrimSpace(*dataDir),
			OutDir:      strings.TrimSpace(*outDir),
			BackupDir:   strings.TrimSpace(*backupDir),
			ArchiveFile: strings.TrimSpace(*archiveFile),
			DSN:         strings.TrimSpace(*dsn),
		})
	case "verify":
		f := newFlags("verify")
		backupDir := f.String("backup", "", "")
		archiveFile := f.String("file", "", "")
		if f.Parse(rest) != nil || f.NArg() > 1 {
			return errors.New(backupUsage)
		}
		target, targetErr := resolveBackupTarget(*backupDir, *archiveFile, f.Args())
		if targetErr != nil {
			return targetErr
		}
		var m desk.BackupManifest
		m, err = desk.BackupVerify(ctx, target)
		if err == nil {
			payload = map[string]any{"valid": true, "manifest": m}
		}
	case "restore":
		f := newFlags("restore")
		backupDir := f.String("backup", "", "")
		archiveFile := f.String("file", "", "")
		dataDir := f.String("data", "", "")
		dryRun := f.Bool("dry-run", false, "")
		if f.Parse(rest) != nil || f.NArg() > 1 {
			return errors.New(backupUsage)
		}
		target, targetErr := resolveBackupTarget(*backupDir, *archiveFile, f.Args())
		if targetErr != nil {
			return targetErr
		}
		payload, err = desk.BackupRestore(ctx, desk.BackupRestoreOptions{
			BackupDir: target,
			DataDir:   strings.TrimSpace(*dataDir),
			DryRun:    *dryRun,
		})
	case "prune":
		f := newFlags("prune")
		dir := f.String("dir", "", "")
		outDir := f.String("out", "", "")
		keep := f.Int("keep", 5, "")
		if f.Parse(rest) != nil || f.NArg() > 1 {
			return errors.New(backupUsage)
		}
		root := strings.TrimSpace(*dir)
		if root == "" {
			root = strings.TrimSpace(*outDir)
		}
		if root == "" && f.NArg() == 1 {
			root = strings.TrimSpace(f.Arg(0))
		}
		if root == "" {
			return errors.New(backupUsage)
		}
		payload, err = desk.BackupPrune(ctx, root, *keep)
	default:
		return errors.New(backupUsage)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(payload)
}

func resolveBackupTarget(backupFlag, fileFlag string, args []string) (string, error) {
	b := strings.TrimSpace(backupFlag)
	f := strings.TrimSpace(fileFlag)
	if b != "" && f != "" {
		return "", errors.New("нельзя одновременно указывать -backup и -file")
	}
	target := b
	if target == "" {
		target = f
	}
	if target == "" && len(args) == 1 {
		target = strings.TrimSpace(args[0])
	}
	if target == "" {
		return "", errors.New(backupUsage)
	}
	return target, nil
}

func resolveServeAddresses(listen string, port int, publicHost string) (string, string, error) {
	resolved, err := resolveServeConfig(serveOptions{
		Listen:     listen,
		Port:       port,
		Mode:       string(desk.ModeLocal),
		PublicHost: publicHost,
	})
	if err != nil {
		return "", "", err
	}
	return resolved.BindAddr, resolved.ExpectedHost, nil
}

func serveWithOptions(ctx context.Context, opts serveOptions) error {
	return serveWithPluginConfig(ctx, opts, plugindesk.PluginConfigFromEnv(), false)
}

func serveWithPluginConfig(ctx context.Context, opts serveOptions, pluginCfg plugindesk.PluginConfig, allowCustomExplicit bool) error {
	resolved, err := resolveServeConfig(opts)
	if err != nil {
		return err
	}
	if resolved.ServerConfig.IsRemote() && !allowCustomExplicit && strings.TrimSpace(os.Getenv("VRN_PLUGINS_ALLOW_CUSTOM")) == "" {
		pluginCfg.AllowCustom = false
	}
	if len(resolved.ServerConfig.MCPAllowedOrigins) > 0 {
		_ = os.Setenv("VRN_TRUSTED_MCP_ORIGINS", strings.Join(resolved.ServerConfig.MCPAllowedOrigins, ","))
	}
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
	if trimmedUI := strings.TrimSpace(opts.UIDir); trimmedUI != "" {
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
