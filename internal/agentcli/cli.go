package agentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/alecthomas/kong"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/deskcmd"
)

type cliContext struct {
	ctx    context.Context
	in     io.Reader
	out    io.Writer
	pretty bool
	client client
}

func (r *cliContext) deskCtx() *deskcmd.Context {
	return &deskcmd.Context{
		Ctx:    r.ctx,
		In:     r.in,
		Out:    r.out,
		Pretty: r.pretty,
		Client: r.client.desk(),
	}
}

func encodeJSON(w io.Writer, v any, pretty bool) error {
	enc := json.NewEncoder(w)
	if pretty {
		enc.SetIndent("", "  ")
	}
	return enc.Encode(v)
}

func (r *cliContext) writeJSON(result object, err error) error {
	if err != nil {
		if result != nil {
			_ = encodeJSON(r.out, result, r.pretty)
		}
		return err
	}
	return encodeJSON(r.out, result, r.pretty)
}

func (r *cliContext) runJSONWriter(fn func(out io.Writer) error) error {
	if !r.pretty {
		return fn(r.out)
	}
	var buf bytes.Buffer
	runErr := fn(&buf)
	raw := bytes.TrimSpace(buf.Bytes())
	if len(raw) > 0 {
		var indented bytes.Buffer
		if err := json.Indent(&indented, raw, "", "  "); err == nil {
			indented.WriteByte('\n')
			_, _ = r.out.Write(indented.Bytes())
		} else {
			_, _ = r.out.Write(buf.Bytes())
		}
	}
	return runErr
}

func (r *cliContext) readTask(key string) (state, task, error) {
	if !taskKey.MatchString(key) {
		return state{}, task{}, errors.New(usage)
	}
	return r.client.desk().ReadTaskSummary(r.ctx, key)
}

// CLI defines the declarative Kong command tree for unprivileged `vrn agent` / `vrn-agent`.
// Operator commands (setup, init, hook, worktree prune, desk, backup, open, status, close) are
// intentionally excluded from this tree and exposed only on the root `vrn` CLI.
type CLI struct {
	Port       int    `default:"8791" env:"VRN_PORT" help:"Порт локального сервера vrn-desk (по умолчанию VRN_PORT или 8791)."`
	Server     string `name:"server" placeholder:"URL" env:"VRN_SERVER_URL" help:"URL удалённого сервера vrn-desk (например https://desk.example.com)."`
	RemoteProj string `name:"remote-project" placeholder:"ID" env:"VRN_PROJECT" help:"Идентификатор или slug проекта на удалённом сервере (/p/<project>)."`
	Token      string `name:"token" placeholder:"TOK" env:"VRN_TOKEN" help:"Bearer-токен аутентификации (перекрывает credentials.json)."`
	CACert     string `name:"ca-cert" placeholder:"FILE" env:"VRN_CA_CERT" help:"Путь к PEM-файлу дополнительного корневого CA-сертификата."`
	Profile    string `name:"remote-profile" placeholder:"NAME" env:"VRN_PROFILE" help:"Имя профиля из ~/.config/vernier/config.yaml."`
	Pretty     bool   `name:"pretty" help:"Форматировать JSON-вывод с отступами для чтения человеком."`
	Lang       string `name:"lang" env:"VRN_LANG" help:"Локаль CLI (en, ru, zh-CN, ja, de, es, fr, ko, pt-BR)."`

	// Read-only commands (deskcmd).
	Brief  BriefCmd  `cmd:"" help:"Сводка по задачам, письмам и очередям."`
	Show   ShowCmd   `cmd:"" help:"Показать карточку задачи."`
	Next   NextCmd   `cmd:"" help:"Показать следующий шаг по задаче."`
	Thread ThreadCmd `cmd:"" help:"Показать ветку переписки по письму."`
	Review ReviewCmd `cmd:"" help:"Показать запрос ревью."`
	Search SearchCmd `cmd:"" help:"Поиск по задачам и письмам."`

	// Write commands (deskcmd).
	Proposal ProposalCmd `cmd:"" passthrough:"" help:"Создать новое предложение (опционально с планом R1)."`
	Discover DiscoverCmd `cmd:"" help:"Зафиксировать находку вне write-scope как новое предложение со ссылкой на исходный запуск."`
	Progress ProgressCmd `cmd:"" help:"Отправить сообщение о ходе работы или ответ в ветку."`
	Ask      AskCmd      `cmd:"" help:"Задать вопрос с вариантами выбора."`
	Critical CriticalCmd `cmd:"" help:"Запросить решение A3 по критичному изменению."`
	Plan     PlanCmd     `cmd:"" passthrough:"" help:"Предложить или заменить план задачи."`
	Start    StartCmd    `cmd:"" help:"Начать выполнение части плана."`
	Stop     StopCmd     `cmd:"" help:"Остановить активный запуск части плана."`
	Submit   SubmitCmd   `cmd:"" help:"Сдать результат части плана на приёмку."`

	// Delegated commands with dedicated modules (strictly agent-safe).
	Metrics     MetricsCmd     `cmd:"" help:"Сдачи и возвраты проекта, подтверждённые ответы оператора и затраты по профилям."`
	Inbox       InboxCmd       `cmd:"" help:"Получить входящие события."`
	Watch       WatchCmd       `cmd:"" help:"Ожидать новые события во входящих."`
	Ack         AckCmd         `cmd:"" help:"Подтвердить курсор входящих событий."`
	Doctor      DoctorCmd      `cmd:"" help:"Read-only диагностика окружения и vrn-desk."`
	Worktree    WorktreeCmd    `cmd:"" help:"Read-only аудит Git worktree (без очистки)."`
	Spec        SpecCmd        `cmd:"" help:"Работа со спецификациями OpenSpec и локальная навигация vernier:// (поддерживается псевдоним viking://)."`
	URI         deskcmd.URICmd `cmd:"" name:"uri" help:"Разобрать, собрать, проверить или нормализовать URI ресурса Vernier."`
	ADR         ADRCmd         `cmd:"" name:"adr" help:"Работа с архитектурными решениями ADR."`
	Arch        ArchCmd        `cmd:"" help:"Трассировка и проверка архитектуры."`
	Code        CodeCmd        `cmd:"" help:"Полиглотный AST-анализ кодовой базы (map, outline, refs, http, impact)."`
	Context     ContextCmd     `cmd:"" help:"Сформировать контекстный пакет задачи."`
	Check       CheckCmd       `cmd:"" help:"Отчитаться по входной проверке задачи."`
	CheckWrite  CheckWriteCmd  `cmd:"" name:"check-write" help:"Проверить право записи по путям части плана."`
	TestGuard   TestGuardCmd   `cmd:"" name:"test-guard" help:"Проверить защиту тестов от ослабления."`
	Evaluate    EvaluateCmd    `cmd:"" name:"evaluate" help:"Запустить read-only проверки в изолированном detached worktree по tree_sha."`
	Artifact    ArtifactCmd    `cmd:"" help:"Приложить доказательство приёмки (vrn agent artifact attach)."`
	Discovery   DiscoveryCmd   `cmd:"" help:"Локальный черновик аудита и публикация одной находки в Desk."`
	Audit       AuditCmd       `cmd:"" help:"Локальный аудит безопасности файлов на скрытый Unicode, prompt-injection и секреты."`
	Consult     ConsultCmd     `cmd:"" help:"Консультация с другим агентом по задаче."`
	Handoff     HandoffCmd     `cmd:"" help:"Передача части задачи другому агенту."`
	Wait        WaitCmd        `cmd:"" help:"Ожидать решения по письму или запросу."`
	Wave        WaveCmd        `cmd:"" help:"Запуск и статус монотонных волн воркеров (spawn, status)."`
	Journal     JournalCmd     `cmd:"" help:"Read-only чтение и поиск по дневнику координатора (list, show, search)."`
	Attention   AttentionCmd   `cmd:"" help:"Чтение и закрытие обязательств task_attention по письмам треда задачи (list, resolve)."`
	RAG         RAGCmd         `cmd:"" name:"rag" help:"Read-only доступ к локальной базе знаний RAG (vrn agent rag sources|search|read)."`
	Research    ResearchCmd    `cmd:"" name:"research" help:"Read-only поиск и чтение научных статей (vrn agent research search, vrn agent research fetch)."`
	Friction    FrictionCmd    `cmd:"" help:"Отправить безоценочный отчёт о трении (vrn agent friction -category ... или -category none; hook_false_positive и др.) или list."`
	MergeChecks MergeChecksCmd `cmd:"" name:"merge-checks" help:"Read-only список зарегистрированных имён проверок A4 (vrn agent merge-checks list)."`
	MergeSync   MergeSyncCmd   `cmd:"" name:"merge-sync" help:"Безопасно влить целевую ветку в текущий Git worktree."`
	Intake      IntakeCmd      `cmd:"" help:"Read-only доступ агента к санитизированным публичным IntakeBrief (list, show)."`
	Fleet       FleetCmd       `cmd:"" help:"Read-only доступ агента к статусу флота воркеров и хвосту логов (status, logs)."`
	Plugin      PluginCmd      `cmd:"" name:"plugin" help:"Доступ агента к инструментам и источникам плагинов через ToolsBridge (list, tools, call, sources, fetch)."`
}

// AfterApply resolves the project port from .vernier/port when neither an explicit
// CLI -port/--port flag nor VRN_PORT nor remote server configuration was provided.
func (c *CLI) AfterApply(kctx *kong.Context) error {
	portExplicit := isKongFlagExplicit(kctx, "port")
	serverExplicit := isKongFlagExplicit(kctx, "server")
	profileExplicit := isKongFlagExplicit(kctx, "remote-profile")
	if serverExplicit || c.Server != "" || c.RemoteProj != "" || c.Token != "" || c.CACert != "" || profileExplicit || c.Profile != "" || portExplicit {
		_ = deskclient.PushActiveTarget(deskclient.ActiveTarget{
			Server:         c.Server,
			ServerExplicit: serverExplicit,
			Project:        c.RemoteProj,
			Token:          c.Token,
			CACert:         c.CACert,
			Profile:        c.Profile,
			Port:           c.Port,
			PortExplicit:   portExplicit,
		})
	}
	if serverExplicit || strings.TrimSpace(c.Server) != "" || profileExplicit || strings.TrimSpace(c.Profile) != "" {
		return nil
	}
	if portExplicit {
		return nil
	}
	if _, hasEnv := os.LookupEnv("VRN_PORT"); hasEnv && (c.Port < 1 || c.Port > 65535) {
		return nil
	}
	c.Port = ResolveProjectPort(".", c.Port, false)
	return nil
}

func isKongFlagExplicit(kctx *kong.Context, name string) bool {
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

// NormalizeLegacyFlags converts single-dash long flags (-port, -rev, -dry-run) to double-dash flags.
func NormalizeLegacyFlags(args []string) []string {
	return normalizeLegacyFlags(args)
}

// ExtractLeadingLangFlag scans leading CLI flags before the first command token or "--"
// and returns the explicit -lang / --lang value, skipping values of all global value flags.
func ExtractLeadingLangFlag(args []string) string {
	lang, _ := scanLeadingLangFlag(args)
	return lang
}

// HasLeadingLangFlag reports whether args explicitly sets -lang / --lang before the first command token or "--".
func HasLeadingLangFlag(args []string) bool {
	_, found := scanLeadingLangFlag(args)
	return found
}

func scanLeadingLangFlag(args []string) (value string, found bool) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return value, found
		}
		if arg == "-lang" || arg == "--lang" {
			found = true
			if i+1 < len(args) {
				value = args[i+1]
				i++
			} else {
				value = ""
			}
			continue
		}
		if val, ok := strings.CutPrefix(arg, "-lang="); ok {
			value, found = val, true
			continue
		}
		if val, ok := strings.CutPrefix(arg, "--lang="); ok {
			value, found = val, true
			continue
		}
		if takesNext, matched := matchGlobalValueFlag(arg); matched {
			if takesNext {
				i++
			}
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			return value, found
		}
	}
	return value, found
}

var legacyBoolFlags = map[string]bool{
	"abort":            true,
	"accept":           true,
	"all":              true,
	"brownfield":       true,
	"compact":          true,
	"compare-base":     true,
	"continue":         true,
	"dry-run":          true,
	"erosion":          true,
	"fail":             true,
	"force":            true,
	"full":             true,
	"garden":           true,
	"help":             true,
	"include-baseline": true,
	"local-only":       true,
	"materials":        true,
	"mutate":           true,
	"no-push":          true,
	"offer":            true,
	"offline":          true,
	"pass":             true,
	"pinned":           true,
	"pretty":           true,
	"prune":            true,
	"ready":            true,
	"reflexion":        true,
	"refresh":          true,
	"replace":          true,
	"report-only":      true,
	"request-trace":    true,
	"schedule":         true,
	"shadow":           true,
	"strict":           true,
	"summary":          true,
	"tests":            true,
	"text":             true,
	"toc":              true,
	"verbose":          true,
	"warn-only":        true,
	"with-cursor":      true,
	"worktree":         true,
	"write":            true,
}

func parseSubcmdKong(target any, args []string) (*kong.Context, error) {
	parser, err := kong.New(
		target,
		kong.Writers(io.Discard, io.Discard),
		kong.WithHyphenPrefixedParameters(true),
		kong.Exit(func(int) {}),
	)
	if err != nil {
		return nil, err
	}
	return parser.Parse(normalizeLegacyFlags(args))
}

func normalizeLegacyFlags(args []string) []string {
	out := make([]string, len(args))
	stop := false
	expectValue := false
	seenSubcommand := false
	for i, arg := range args {
		if stop {
			out[i] = arg
			continue
		}
		if expectValue {
			out[i] = arg
			expectValue = false
			continue
		}
		if arg == "--" {
			out[i] = arg
			stop = true
			continue
		}
		if strings.HasPrefix(arg, "--") {
			name, hasEq := splitFlagName(arg[2:])
			if !seenSubcommand && (name == "project" || name == "profile") {
				if hasEq {
					out[i] = "--remote-" + arg[2:]
				} else {
					out[i] = "--remote-" + name
					expectValue = true
				}
				continue
			}
			out[i] = arg
			if !hasEq && name != "" && !legacyBoolFlags[name] {
				expectValue = true
			}
			continue
		}
		if name, hasEq, ok := parseLegacySingleDashFlag(arg); ok {
			if !seenSubcommand && (name == "project" || name == "profile") {
				if hasEq {
					out[i] = "--remote-" + arg[1:]
				} else {
					out[i] = "--remote-" + name
					expectValue = true
				}
				continue
			}
			out[i] = "--" + arg[1:]
			if !hasEq && !legacyBoolFlags[name] {
				expectValue = true
			}
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			seenSubcommand = true
		}
		out[i] = arg
	}
	return out
}

func splitFlagName(s string) (name string, hasEq bool) {
	if idx := strings.IndexByte(s, '='); idx >= 0 {
		return s[:idx], true
	}
	return s, false
}

func parseLegacySingleDashFlag(arg string) (name string, hasEq bool, ok bool) {
	if len(arg) < 3 || arg[0] != '-' || arg[1] == '-' {
		return "", false, false
	}
	name, hasEq = splitFlagName(arg[1:])
	if len(name) < 2 || !isASCIILetter(name[0]) {
		return "", false, false
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if !isASCIILetter(c) && (c < '0' || c > '9') && c != '-' && c != '_' {
			return "", false, false
		}
	}
	return name, hasEq, true
}

func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
