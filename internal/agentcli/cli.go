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
)

type cliContext struct {
	ctx    context.Context
	in     io.Reader
	out    io.Writer
	pretty bool
	client client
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
	s, err := r.client.read(r.ctx)
	if err != nil {
		return state{}, task{}, err
	}
	t, err := s.lookup(key)
	if err != nil {
		return state{}, task{}, err
	}
	return s, t, nil
}

// CLI defines the declarative Kong command tree for unprivileged `vrn agent` / `vrn-agent`.
// Operator commands (setup, init, hook, worktree prune, desk, backup, open, status, close) are
// intentionally excluded from this tree and exposed only on the root `vrn` CLI.
type CLI struct {
	Port   int    `default:"8791" env:"VRN_PORT" help:"Порт локального сервера vrn-desk (по умолчанию VRN_PORT или 8791)."`
	Pretty bool   `name:"pretty" help:"Форматировать JSON-вывод с отступами для чтения человеком."`
	Lang   string `name:"lang" env:"VRN_LANG" help:"Локаль CLI (en, ru, zh-CN, ja, de, es, fr, ko, pt-BR)."`

	// Read-only commands (cmd_read.go).
	Brief  BriefCmd  `cmd:"" help:"Сводка по задачам, письмам и очередям."`
	Show   ShowCmd   `cmd:"" help:"Показать карточку задачи."`
	Next   NextCmd   `cmd:"" help:"Показать следующий шаг по задаче."`
	Thread ThreadCmd `cmd:"" help:"Показать ветку переписки по письму."`
	Review ReviewCmd `cmd:"" help:"Показать запрос ревью."`
	Search SearchCmd `cmd:"" help:"Поиск по задачам и письмам."`

	// Write commands (cmd_write.go).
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
	Metrics    MetricsCmd    `cmd:"" help:"Сдачи и возвраты проекта, подтверждённые ответы оператора и затраты по профилям."`
	Inbox      InboxCmd      `cmd:"" passthrough:"" help:"Получить входящие события."`
	Watch      WatchCmd      `cmd:"" passthrough:"" help:"Ожидать новые события во входящих."`
	Ack        AckCmd        `cmd:"" passthrough:"" help:"Подтвердить курсор входящих событий."`
	Doctor     DoctorCmd     `cmd:"" passthrough:"" help:"Read-only диагностика окружения и vrn-desk."`
	Worktree   WorktreeCmd   `cmd:"" passthrough:"" help:"Read-only аудит Git worktree (без очистки)."`
	Spec       SpecCmd       `cmd:"" passthrough:"" help:"Работа со спецификациями OpenSpec."`
	ADR        ADRCmd        `cmd:"" name:"adr" passthrough:"" help:"Работа с архитектурными решениями ADR."`
	Arch       ArchCmd       `cmd:"" passthrough:"" help:"Трассировка и проверка архитектуры."`
	Code       CodeCmd       `cmd:"" passthrough:"" help:"Полиглотный AST-анализ кодовой базы (map, outline, refs, impact)."`
	Context    ContextCmd    `cmd:"" passthrough:"" help:"Сформировать контекстный пакет задачи."`
	Check      CheckCmd      `cmd:"" passthrough:"" help:"Отчитаться по входной проверке задачи."`
	CheckWrite CheckWriteCmd `cmd:"" name:"check-write" passthrough:"" help:"Проверить право записи по путям части плана."`
	TestGuard  TestGuardCmd  `cmd:"" name:"test-guard" passthrough:"" help:"Проверить защиту тестов от ослабления."`
	Evaluate   EvaluateCmd   `cmd:"" name:"evaluate" passthrough:"" help:"Запустить read-only проверки в изолированном detached worktree по tree_sha."`
	Artifact   ArtifactCmd   `cmd:"" passthrough:"" help:"Приложить доказательство приёмки (скриншот или лог) к запуску или запросу ревью."`
	Discovery  DiscoveryCmd  `cmd:"" help:"Локальный черновик аудита и публикация одной находки в Desk."`
	Audit      AuditCmd      `cmd:"" passthrough:"" help:"Локальный аудит безопасности файлов на скрытый Unicode, prompt-injection и секреты."`
	Consult    ConsultCmd    `cmd:"" passthrough:"" help:"Консультация с другим агентом по задаче."`
	Handoff    HandoffCmd    `cmd:"" passthrough:"" help:"Передача части задачи другому агенту."`
	Wait       WaitCmd       `cmd:"" passthrough:"" help:"Ожидать решения по письму или запросу."`
	Wave       WaveCmd       `cmd:"" passthrough:"" help:"Запуск и статус монотонных волн воркеров (spawn, status)."`
	Journal    JournalCmd    `cmd:"" passthrough:"" help:"Read-only чтение и поиск по дневнику координатора (list, show, search)."`
	RAG        RAGCmd        `cmd:"" name:"rag" passthrough:"" help:"Read-only поиск и чтение локальной базы знаний RAG (sources, search, read)."`
	Research   ResearchCmd   `cmd:"" name:"research" passthrough:"" help:"Read-only поиск и чтение научных статей arXiv/OpenAlex с IFC-санитизацией и кэшем PG17 (search, fetch)."`
	Friction    FrictionCmd    `cmd:"" passthrough:"" help:"Отправить безоценочный отчёт о трении или просмотреть открытые отчёты (list)."`
	MergeChecks MergeChecksCmd `cmd:"" name:"merge-checks" passthrough:"" help:"Read-only список зарегистрированных имён проверок A4 (list)."`
	MergeSync   MergeSyncCmd   `cmd:"" name:"merge-sync" help:"Безопасно влить целевую ветку в текущий Git worktree."`
}

// AfterApply resolves the project port from .vernier/port when neither an explicit
// CLI -port/--port flag nor VRN_PORT was provided.
func (c *CLI) AfterApply(kctx *kong.Context) error {
	if isKongFlagExplicit(kctx, "port") {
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

type InboxCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *InboxCmd) Run(r *cliContext) error {
	res, err := r.client.delivery(r.ctx, "inbox", c.Args)
	return r.writeJSON(res, err)
}

type WatchCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *WatchCmd) Run(r *cliContext) error {
	res, err := r.client.delivery(r.ctx, "watch", c.Args)
	return r.writeJSON(res, err)
}

type AckCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *AckCmd) Run(r *cliContext) error {
	res, err := r.client.delivery(r.ctx, "ack", c.Args)
	return r.writeJSON(res, err)
}

type InitCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *InitCmd) Run(r *cliContext) error {
	res, err := initCmd(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

type SetupCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *SetupCmd) Run(r *cliContext) error {
	res, err := setupCmd(c.Args)
	return r.writeJSON(res, err)
}

type DoctorCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *DoctorCmd) Run(r *cliContext) error {
	res, err := r.client.doctorCmd(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

type WorktreeCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *WorktreeCmd) Run(r *cliContext) error {
	res, err := r.client.worktreeCommand(r.ctx, c.Args, false)
	return r.writeJSON(res, err)
}

type SpecCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *SpecCmd) Run(r *cliContext) error {
	if len(c.Args) > 0 && c.Args[0] == "validate" {
		return runSpecValidateCLI(c.Args[1:], r.out, r.pretty)
	}
	res, err := catalogCommand("spec", c.Args)
	return r.writeJSON(res, err)
}

type ADRCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *ADRCmd) Run(r *cliContext) error {
	res, err := catalogCommand("adr", c.Args)
	return r.writeJSON(res, err)
}

type ArchCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *ArchCmd) Run(r *cliContext) error {
	res, err := catalogCommand("arch", c.Args)
	return r.writeJSON(res, err)
}

type CodeCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *CodeCmd) Run(r *cliContext) error {
	res, err := r.codeCommand(c.Args)
	return r.writeJSON(res, err)
}

type ContextCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *ContextCmd) Run(r *cliContext) error {
	res, err := r.client.taskContext(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

type CheckCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *CheckCmd) Run(r *cliContext) error {
	if len(c.Args) == 0 || !taskKey.MatchString(c.Args[0]) {
		return errors.New(usage)
	}
	s, t, err := r.readTask(c.Args[0])
	if err != nil {
		return err
	}
	res, err := r.client.checkCmd(r.ctx, s, t, c.Args[1:], r.in)
	return r.writeJSON(res, err)
}

type CheckWriteCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *CheckWriteCmd) Run(r *cliContext) error {
	if len(c.Args) == 0 || !taskKey.MatchString(c.Args[0]) {
		return errors.New(usage)
	}
	s, t, err := r.readTask(c.Args[0])
	if err != nil {
		return err
	}
	res, err := r.client.checkWrite(r.ctx, s, t, c.Args[1:])
	return r.writeJSON(res, err)
}

type TestGuardCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *TestGuardCmd) Run(r *cliContext) error {
	return r.runJSONWriter(func(out io.Writer) error {
		return testGuardCommand(r.ctx, c.Args, out)
	})
}

type EvaluateCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *EvaluateCmd) Run(r *cliContext) error {
	return r.runJSONWriter(func(out io.Writer) error {
		return r.client.evaluateCommand(r.ctx, c.Args, out)
	})
}

type ArtifactCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *ArtifactCmd) Run(r *cliContext) error {
	res, err := r.client.artifactCommand(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

type AuditCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *AuditCmd) Run(r *cliContext) error {
	return r.runJSONWriter(func(out io.Writer) error {
		return auditCommand(r.ctx, c.Args, out)
	})
}

type ConsultCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *ConsultCmd) Run(r *cliContext) error {
	res, err := r.client.consultCmd(r.ctx, c.Args, r.in)
	return r.writeJSON(res, err)
}

type HandoffCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *HandoffCmd) Run(r *cliContext) error {
	res, err := r.client.handoffCmd(r.ctx, c.Args, r.in)
	return r.writeJSON(res, err)
}

type WaitCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *WaitCmd) Run(r *cliContext) error {
	res, err := r.client.wait(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

type WaveCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *WaveCmd) Run(r *cliContext) error {
	res, err := r.client.waveCmd(r.ctx, c.Args, r.in)
	return r.writeJSON(res, err)
}

type JournalCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *JournalCmd) Run(r *cliContext) error {
	res, err := r.client.journalCommand(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

type RAGCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *RAGCmd) Run(r *cliContext) error {
	res, err := r.client.ragCommand(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

type ResearchCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *ResearchCmd) Run(r *cliContext) error {
	res, err := r.client.researchCommand(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

type FrictionCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *FrictionCmd) Run(r *cliContext) error {
	res, err := r.client.frictionCommand(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

type MergeChecksCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *MergeChecksCmd) Run(r *cliContext) error {
	res, err := r.client.mergeChecksCommand(r.ctx, c.Args)
	return r.writeJSON(res, err)
}

type HookCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *HookCmd) Run(r *cliContext) error {
	return r.client.hookCmd(r.ctx, c.Args, r.in, r.out)
}

var legacyBoolFlags = map[string]bool{
	"abort":      true,
	"accept":     true,
	"brownfield": true,
	"continue":   true,
	"dry-run":    true,
	"erosion":    true,
	"fail":       true,
	"force":      true,
	"help":       true,
	"local-only": true,
	"offline":    true,
	"pass":       true,
	"pinned":     true,
	"pretty":     true,
	"prune":      true,
	"refresh":    true,
	"replace":    true,
	"shadow":     true,
	"summary":    true,
	"tests":      true,
	"text":       true,
	"toc":        true,
	"warn-only":  true,
	"worktree":   true,
}

// normalizeLegacyFlags converts Go single-dash long flags (-port, -rev, -stale-after)
// into POSIX double-dash flags (--port, --rev, --stale-after) for Kong while preserving
// stdin "-", "-h", "--help", negative numbers, "--" terminators, and value tokens.
func normalizeLegacyFlags(args []string) []string {
	out := make([]string, len(args))
	stop := false
	expectValue := false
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
			out[i] = arg
			name, hasEq := splitFlagName(arg[2:])
			if !hasEq && name != "" && !legacyBoolFlags[name] {
				expectValue = true
			}
			continue
		}
		if name, hasEq, ok := parseLegacySingleDashFlag(arg); ok {
			out[i] = "--" + arg[1:]
			if !hasEq && !legacyBoolFlags[name] {
				expectValue = true
			}
			continue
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
