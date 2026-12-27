package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/alecthomas/kong"

	"vernier/internal/agentcli"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/i18n"
)

type ctxRunEnv struct {
	ctx            context.Context
	port           int
	portExplicit   bool
	target         deskclient.TargetConfig
	targetErr      error
	rawServer      string
	serverExplicit bool
	rawProject     string
	rawToken       string
	rawCACert      string
	rawProfile     string
	locale         i18n.Locale
	langExplicit   bool
	in             io.Reader
	out            io.Writer
	errOut         io.Writer
}

// CLI defines the root Kong command tree for `vrn`.
// Operator commands live at the top level (not allowed by default in Codex/AGY rules),
// while unprivileged AI agent commands live strictly under `vrn agent`.
type CLI struct {
	Port        int         `default:"8791" env:"VRN_PORT" help:"Порт локального сервера vrn-desk (по умолчанию VRN_PORT или 8791)."`
	Server      string      `name:"server" env:"VRN_SERVER_URL" help:"URL удалённого сервера vrn-desk (например https://desk.example.com)."`
	Project     string      `name:"project" env:"VRN_PROJECT" help:"Local project ID, name or slug, or remote project (/p/<project>)."`
	Repo        string      `name:"repo" env:"VRN_REPO" help:"Select a live local Desk by full repository name, path or repo hash."`
	Token       string      `name:"token" env:"VRN_TOKEN" help:"Bearer-токен аутентификации (перекрывает credentials.json)."`
	CACert      string      `name:"ca-cert" env:"VRN_CA_CERT" help:"Путь к PEM-файлу дополнительного корневого CA-сертификата."`
	Profile     string      `name:"profile" env:"VRN_PROFILE" help:"Имя профиля из ~/.config/vernier/config.yaml."`
	Lang        string      `name:"lang" env:"VRN_LANG" help:"Локаль CLI (en, ru, zh-CN, ja, de, es, fr, ko, pt-BR)."`
	VersionFlag versionFlag `name:"version" short:"V" help:"Показать версию сборки vrn и выйти."`

	// Operator commands (require human intent; excluded from `vrn agent`).
	Login    LoginCmd    `cmd:"" group:"Операторские команды:" help:"Войти на удалённый сервер vrn-desk и сохранить токен в credentials.json."`
	Logout   LogoutCmd   `cmd:"" group:"Операторские команды:" help:"Удалить сохранённый токен удалённого сервера vrn-desk."`
	Setup    SetupCmd    `cmd:"" group:"Операторские команды:" help:"Настроить навыки agy/codex, правила vrn.rules и окружение."`
	Init     InitCmd     `cmd:"" passthrough:"" group:"Операторские команды:" help:"Инициализировать OpenSpec и хуки agy/codex в репозитории."`
	Doctor   DoctorCmd   `cmd:"" passthrough:"" group:"Операторские команды:" help:"Проверить состояние среды, хуков, правил и vrn-desk."`
	Status   StatusCmd   `cmd:"" group:"Операторские команды:" help:"Показать краткую сводку Почты, решений и слияний."`
	Open     OpenCmd     `cmd:"" group:"Операторские команды:" help:"Открыть раздел Почты или сущность (VRN-N, review-N, msg-N) в браузере."`
	Desk     DeskCmd     `cmd:"" passthrough:"" group:"Операторские команды:" help:"Управление локальным сервером vrn-desk (start, stop, restart, status)."`
	Config   ConfigCmd   `cmd:"" name:"config" passthrough:"" group:"Операторские команды:" help:"Диагностика и проверка конфигурации runtime.yaml (show, validate)."`
	Demo     DemoCmd     `cmd:"" group:"Операторские команды:" help:"Zero-config запуск учебного Sliding Desk без ручной настройки PostgreSQL 17."`
	Backup   BackupCmd   `cmd:"" passthrough:"" group:"Операторские команды:" help:"Резервное копирование PostgreSQL через vrn-desk backup."`
	Worktree WorktreeCmd `cmd:"" passthrough:"" group:"Операторские команды:" help:"Аудит и безопасная очистка Git worktree (audit, prune)."`
	Pair     PairCmd     `cmd:"" passthrough:"" group:"Операторские команды:" help:"Интерактивный операторский режим pair fast-track (start, finish, abort)."`
	Close    CloseCmd    `cmd:"" group:"Операторские команды:" help:"Закрыть одну или несколько задач (cancelled или superseded)."`
	Journal  JournalCmd  `cmd:"" passthrough:"" group:"Операторские команды:" help:"Экспорт Дневника Координатора в Markdown/JSON (export)."`
	Metrics  MetricsCmd  `cmd:"" passthrough:"" group:"Операторские команды:" help:"Метрики оптимизации харнеса и скилла (skill_sha), FPY и экспорт OTel GenAI JSONL."`
	RAG      RAGCmd      `cmd:"" name:"rag" passthrough:"" group:"Операторские команды:" help:"Управление локальной базой знаний RAG (mount, unmount, reindex, status)."`
	Plugin   PluginCmd   `cmd:"" name:"plugin" passthrough:"" group:"Операторские команды:" help:"Управление плагинами Vernier (list, status, inspect, enable, disable, trust, config, secret, test, install, remove, doctor)."`
	Trace    TraceCmd    `cmd:"" group:"Операторские команды:" help:"Import scrubbed local agent traces."`

	// Diagnostics and shell helpers.
	MCP        MCPCmd        `cmd:"" name:"mcp" group:"Диагностика и оболочка:" help:"Локальный stdio-прокси MCP (JSON-RPC 2.0 -> POST <BaseURL>/mcp)."`
	Version    VersionCmd    `cmd:"" group:"Диагностика и оболочка:" help:"Показать версию, коммит и параметры сборки vrn."`
	Completion CompletionCmd `cmd:"" group:"Диагностика и оболочка:" help:"Сгенерировать скрипт автодополнения для bash, zsh или fish."`
	I18n       I18nCmd       `cmd:"" name:"i18n" group:"Диагностика и оболочка:" help:"Показать активную локаль CLI и встроенные каталоги локализации."`

	// Unprivileged AI agent interface.
	Agent AgentCmd `cmd:"" passthrough:"" group:"Для ИИ-агентов:" help:"Непривилегированный неинтерактивный JSON-интерфейс ИИ-агента (vrn agent ...)."`

	// Hidden runtime hook handler invoked by AGY / Codex harnesses.
	Hook HookCmd `cmd:"" hidden:"" passthrough:"" help:"Системный обработчик хуков жизненного цикла agy/codex."`
}

type SetupCmd struct {
	DryRun     bool `name:"dry-run" help:"Показать план изменений без записи файлов."`
	Force      bool `name:"force" help:"Перезаписать локально изменённые файлы эталоном."`
	InstallBin bool `name:"install-bin" help:"Создать симлинки vrn и vrn-desk в ~/.local/bin."`
	Diff       bool `name:"diff" help:"Показать построчный diff для локально изменённых файлов."`
}

func (c *SetupCmd) Run(env *ctxRunEnv) error {
	var args []string
	if c.DryRun {
		args = append(args, "-dry-run")
	}
	if c.Force {
		args = append(args, "-force")
	}
	if c.InstallBin {
		args = append(args, "-install-bin")
	}
	if c.Diff {
		args = append(args, "-diff")
	}
	return agentcli.RunOperatorSetup(args, env.out)
}

type InitCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *InitCmd) Run(env *ctxRunEnv) error {
	if agentcli.WantsHelp(c.Args) {
		return printOperatorHelpLocalized(env.out, env.locale, "init")
	}
	initArgs := c.Args
	if env.portExplicit && !hasPortFlag(initArgs) {
		initArgs = append([]string{"-port", fmt.Sprintf("%d", env.port)}, initArgs...)
	}
	return agentcli.RunOperatorInit(env.ctx, initArgs, env.out)
}

type DoctorCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *DoctorCmd) Run(env *ctxRunEnv) error {
	if agentcli.WantsHelp(c.Args) {
		return printOperatorHelpLocalized(env.out, env.locale, "doctor")
	}
	return agentcli.RunOperatorDoctor(env.ctx, env.port, c.Args, env.out)
}

type StatusCmd struct {
	JSON bool `name:"json" help:"Вывести сводку в формате JSON."`
}

func (c *StatusCmd) Run(env *ctxRunEnv) error {
	return agentcli.RunOperatorStatus(env.ctx, env.port, c.JSON, env.out)
}

type OpenCmd struct {
	Section string `arg:"" optional:"" default:"inbox" help:"Раздел или сущность Почты (inbox, tasks, proposals, knowledge, threads, mail, day, activity, VRN-N, review-N, msg-N) либо URI ресурса Vernier."`
	Print   bool   `name:"print" help:"Только вывести URL без запуска браузера."`
}

func (c *OpenCmd) Run(env *ctxRunEnv) error {
	url, err := mailSectionURLForBase(env.baseURL(), c.Section)
	if err != nil {
		return err
	}
	fmt.Fprintln(env.out, url)
	if c.Print {
		return nil
	}
	return openBrowserURLFn(env.ctx, url)
}

type DeskCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *DeskCmd) Run(env *ctxRunEnv) error {
	if agentcli.WantsHelp(c.Args) {
		return printOperatorHelpLocalized(env.out, env.locale, "desk")
	}
	return runDeskCommandEnv(env, c.Args)
}

type BackupCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *BackupCmd) Run(env *ctxRunEnv) error {
	if agentcli.WantsHelp(c.Args) {
		return printOperatorHelpLocalized(env.out, env.locale, "backup")
	}
	return runBackupCommand(env.ctx, c.Args, env.in, env.out, env.errOut)
}

type WorktreeCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *WorktreeCmd) Run(env *ctxRunEnv) error {
	if agentcli.WantsHelp(c.Args) {
		return printOperatorHelpLocalized(env.out, env.locale, "worktree")
	}
	return agentcli.RunOperatorWorktree(env.ctx, c.Args, env.out, env.port)
}

type PairCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *PairCmd) Run(env *ctxRunEnv) error {
	return agentcli.RunOperatorPair(env.ctx, env.port, c.Args, env.out)
}

type CloseCmd struct {
	Status string   `name:"status" help:"Статус закрытия: cancelled или superseded."`
	By     string   `name:"by" help:"Основная задача VRN-N (для статуса superseded)."`
	Reason string   `name:"reason" help:"Причина закрытия задачи."`
	Tasks  []string `arg:"" optional:"" name:"tasks" help:"Идентификаторы закрываемых задач (VRN-N)."`
}

func (c *CloseCmd) Run(env *ctxRunEnv) error {
	var args []string
	if c.Status != "" {
		args = append(args, "-status", c.Status)
	}
	if c.By != "" {
		args = append(args, "-by", c.By)
	}
	if c.Reason != "" {
		args = append(args, "-reason", c.Reason)
	}
	args = append(args, c.Tasks...)
	return agentcli.RunOperatorClose(env.ctx, env.port, args, env.out)
}

type AgentCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *AgentCmd) Run(env *ctxRunEnv) error {
	forwarded := make([]string, 0, len(c.Args)+10)
	forwarded = append(forwarded, "agent")
	if env.langExplicit && !hasLangFlag(c.Args) {
		forwarded = append(forwarded, "--lang", env.locale)
	}
	if len(c.Args) > 0 && !isTopLevelHelpArg(c.Args) {
		forwarded = appendForwardedRemoteFlags(forwarded, env, c.Args)
		if env.portExplicit && !env.serverExplicit && !hasPortFlag(c.Args) && !hasNamedFlag(c.Args, "server") {
			forwarded = append(forwarded, "-port", fmt.Sprintf("%d", env.port))
		}
	}
	return runAgent(env.ctx, "vrn", forwarded, c.Args, env.in, env.out)
}

// The inner agent parser already accepts --project before a command. Extract
// --repo there without consuming command-specific options such as merge-checks
// list --repo or inbox --project. Brief also accepts both selectors after it.
func runAgent(ctx context.Context, prog string, prefix, args []string, in io.Reader, out io.Writer) error {
	brief := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			prefix = append(prefix, args[i:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") {
			if arg != "brief" || brief {
				prefix = append(prefix, args[i:]...)
				break
			}
			brief = true
			prefix = append(prefix, arg)
			continue
		}
		key, value, inline := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-"), "=")
		if key == "repo" || key == "project" {
			if !inline && i+1 < len(args) {
				i++
				value = args[i]
			}
			if strings.TrimSpace(value) == "" || strings.HasPrefix(value, "-") {
				return fmt.Errorf("--%s requires a selector", key)
			}
			if key == "repo" {
				_ = deskclient.PushActiveTarget(deskclient.ActiveTarget{Repo: value})
			} else {
				prefix = append(prefix, "--remote-project="+value)
			}
			continue
		}
		prefix = append(prefix, arg)
		switch key {
		case "pretty", "help", "ready", "schedule", "full", "compact":
			continue
		}
		if !inline && i+1 < len(args) {
			i++
			prefix = append(prefix, args[i])
		}
	}
	return agentcli.RunAgent(ctx, prog, prefix, in, out)
}

func isTopLevelHelpArg(args []string) bool {
	return len(args) > 0 && (args[0] == "-h" || args[0] == "--help")
}

type HookCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *HookCmd) Run(env *ctxRunEnv) error {
	return agentcli.RunOperatorHook(env.ctx, env.port, c.Args, env.in, env.out)
}

func hasPortFlag(args []string) bool {
	for _, a := range args {
		if a == "-port" || a == "--port" || strings.HasPrefix(a, "-port=") || strings.HasPrefix(a, "--port=") {
			return true
		}
	}
	return false
}

func hasLangFlag(args []string) bool {
	return agentcli.HasLeadingLangFlag(args)
}

func runWithProgram(ctx context.Context, prog string, args []string, in io.Reader, out, errOut io.Writer) error {
	if filepath.Base(prog) == "vrn-agent" {
		// Like the standalone agent parser, leave its selected profile active
		// for subsequent client construction in the same process.
		_ = deskclient.PushActiveTarget(deskclient.ActiveTarget{Actor: "agent"})
		return runAgent(ctx, prog, nil, args, in, out)
	}
	if len(args) == 0 {
		args = []string{"--help"}
	}
	norm := normalizeTopFlags(args)
	explicitLang := extractRootLangFlag(norm)
	loc := agentcli.ResolveCLILocale(explicitLang)
	if cmd, rest, leadingMeta := splitRootCommandAndArgs(norm); !leadingMeta && cmd == "i18n" && agentcli.WantsHelp(rest) {
		return printOperatorHelpLocalized(out, loc, cmd)
	}
	var cli CLI
	exited := false
	exitCode := 0
	parser, err := kong.New(
		&cli,
		kong.Name("vrn"),
		kong.Description(i18n.T(loc, "cli.root.description")),
		kong.Writers(out, errOut),
		kong.WithHyphenPrefixedParameters(true),
		kong.Help(localizedRootKongHelp(loc)),
		kong.ConfigureHelp(kong.HelpOptions{
			Compact:             true,
			NoExpandSubcommands: true,
		}),
		kong.Exit(func(code int) {
			exited = true
			exitCode = code
		}),
	)
	if err != nil {
		return err
	}
	kctx, err := parser.Parse(norm)
	if exited {
		if exitCode == 0 {
			return nil
		}
		return errors.New(i18n.T(loc, "cli.error.invalid_args"))
	}
	if err != nil {
		if cmd := firstRootCommandToken(args); cmd != "" {
			if suggestion := agentcli.SuggestCommand(cmd, publicRootCommands); suggestion != "" {
				return fmt.Errorf("%w; %s", err, i18n.T(loc, "cli.error.did_you_mean", "suggestion", suggestion))
			}
		}
		return err
	}
	langExplicit := explicitLang != "" || hasKongFlagExplicit(kctx, "lang")
	if hasKongFlagExplicit(kctx, "lang") {
		loc = agentcli.ResolveCLILocale(cli.Lang)
	}
	if kctx.Selected().Name == "metrics" && isRunnerReplay(cli.Metrics.Args) {
		return cli.Metrics.Run(&ctxRunEnv{out: out})
	}
	if cli.Port < 1 || cli.Port > 65535 {
		return errors.New(i18n.T(loc, "cli.error.invalid_port"))
	}
	if hasKongFlagExplicit(kctx, "repo") && strings.TrimSpace(cli.Repo) == "" {
		return errors.New("--repo requires a selector")
	}
	if hasKongFlagExplicit(kctx, "project") && strings.TrimSpace(cli.Project) == "" {
		return errors.New("--project requires a selector")
	}
	portExplicit := hasExplicitPortFlag(args) && hasKongFlagExplicit(kctx, "port")
	serverExplicit := hasNamedFlag(args, "server") && hasKongFlagExplicit(kctx, "server")
	opts := deskclient.TargetOptions{
		Server: cli.Server, ServerExplicit: serverExplicit,
		Project: cli.Project, Repo: cli.Repo, Token: cli.Token,
		CACert: cli.CACert, Profile: cli.Profile,
		Port: cli.Port, PortExplicit: portExplicit,
		Actor: "agent",
	}
	if kctx.Selected().Name == "open" && isOpenURI(cli.Open.Section) {
		return cli.Open.runURI(ctx, opts, out)
	}
	// Agent flags and hook work directories are only known inside their
	// handlers. Offline commands and server-start paths skip or tolerate
	// missing live Desk discovery so they never fail on default 8791.
	resolvedPort, target, targetErr, err := resolveRootTarget(kctx.Selected().Name, &cli, opts)
	if err != nil {
		return err
	}
	restoreTarget := deskclient.PushActiveTarget(deskclient.ActiveTarget(opts))
	defer restoreTarget()
	if !serverExplicit {
		cli.Server = ""
	}

	return kctx.Run(&ctxRunEnv{
		ctx:            ctx,
		port:           resolvedPort,
		portExplicit:   portExplicit,
		target:         target,
		targetErr:      targetErr,
		rawServer:      cli.Server,
		serverExplicit: serverExplicit,
		rawProject:     cli.Project,
		rawToken:       cli.Token,
		rawCACert:      cli.CACert,
		rawProfile:     cli.Profile,
		locale:         loc,
		langExplicit:   langExplicit,
		in:             in,
		out:            out,
		errOut:         errOut,
	})
}

func skipRootTargetResolution(name string, cli *CLI) bool {
	switch name {
	case "agent", "hook", "setup", "init", "backup", "demo", "login", "logout", "version", "completion", "i18n", "config":
		return true
	case "desk":
		return agentcli.WantsHelp(cli.Desk.Args)
	case "doctor":
		return agentcli.WantsHelp(cli.Doctor.Args)
	case "worktree":
		return agentcli.WantsHelp(cli.Worktree.Args)
	case "pair":
		return agentcli.WantsHelp(cli.Pair.Args)
	case "journal":
		return agentcli.WantsHelp(cli.Journal.Args)
	case "metrics":
		return agentcli.WantsHelp(cli.Metrics.Args)
	case "rag":
		return agentcli.WantsHelp(cli.RAG.Args)
	case "plugin":
		return isPluginOfflineCommand(cli.Plugin.Args)
	default:
		return false
	}
}

func resolveRootTarget(name string, cli *CLI, opts deskclient.TargetOptions) (int, deskclient.TargetConfig, error, error) {
	if skipRootTargetResolution(name, cli) {
		return cli.Port, deskclient.TargetConfig{}, nil, nil
	}
	target, err := deskclient.ResolveTarget(opts)
	if err != nil {
		if errors.Is(err, deskclient.ErrNoLiveDesk) && (name == "desk" || name == "doctor" || name == "worktree" || name == "plugin") {
			return cli.Port, deskclient.TargetConfig{}, err, nil
		}
		return 0, deskclient.TargetConfig{}, nil, err
	}
	if !target.Remote {
		return target.Port, target, nil, nil
	}
	return cli.Port, target, nil, nil
}

func hasKongFlagExplicit(kctx *kong.Context, name string) bool {
	if kctx == nil {
		return false
	}
	for _, p := range kctx.Path {
		if p != nil && p.Flag != nil && p.Flag.Name == name {
			return true
		}
	}
	return false
}

func firstRootCommandToken(args []string) string {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return ""
		}
		if _, hasEq, ok := isRootValueFlag(arg); ok {
			if !hasEq {
				i++
			}
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		return arg
	}
	return ""
}

// normalizeTopFlags converts single-dash top-level flags (like -port, -server) before the subcommand
// while leaving passthrough subcommand arguments untouched for their own parsers.
func normalizeTopFlags(args []string) []string {
	out := make([]string, len(args))
	copy(out, args)
	for i := 0; i < len(out); i++ {
		arg := out[i]
		if arg == "-repo" || arg == "--repo" {
			out[i] = "--repo"
			i++
			continue
		}
		if strings.HasPrefix(arg, "-repo=") {
			out[i] = "-" + arg
			continue
		}
		if canon, hasEq, ok := isRootValueFlag(arg); ok {
			out[i] = canon
			if !hasEq {
				i++
			}
			continue
		}
		if arg == "-version" {
			out[i] = "--version"
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			// Subcommand reached; normalize single-dash flags for structured subcommands
			// while leaving passthrough subcommand arguments untouched.
			if valueFlags, boolFlags, ok := structuredSubcommandFlagSpecs(arg); ok {
				normalizeStructuredSubcommandFlags(out[i+1:], valueFlags, boolFlags)
			}
			break
		}
	}
	return out
}

func normalizeStructuredSubcommandFlags(args []string, valueFlags, boolFlags map[string]bool) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if !strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "--") || len(arg) < 3 {
			continue
		}
		name := arg[1:]
		hasEq := false
		if k, _, ok := strings.Cut(name, "="); ok {
			name = k
			hasEq = true
		}
		if boolFlags[name] {
			args[i] = "--" + arg[1:]
			continue
		}
		if valueFlags[name] {
			args[i] = "--" + arg[1:]
			if !hasEq {
				i++
			}
		}
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := runWithProgram(ctx, os.Args[0], os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		if code, stderr, ok := agentcli.IsHookExit(err); ok {
			if stderr != "" {
				fmt.Fprintln(os.Stderr, stderr)
			}
			os.Exit(code)
		}
		prefix := "vrn:"
		if filepath.Base(os.Args[0]) == "vrn-agent" {
			prefix = "vrn-agent:"
		}
		fmt.Fprintln(os.Stderr, prefix, err)
		os.Exit(1)
	}
}
