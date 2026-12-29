package agentcli

import (
	"errors"
	"io"
	"time"

	"github.com/alecthomas/kong"

	"vernier/internal/agentcli/codecheck"
	"vernier/internal/agentcli/contextpack"
	"vernier/internal/openspec"
)

type SpecCmd struct {
	List      SpecListCmd      `cmd:"" help:"Список спецификаций и активных изменений."`
	Show      SpecShowCmd      `cmd:"" help:"Показать спецификацию по имени."`
	Validate  SpecValidateCmd  `cmd:"" help:"Проверить спецификации и структуру изменения OpenSpec."`
	Archive   SpecArchiveCmd   `cmd:"" help:"Архивировать завершённое изменение OpenSpec."`
	Abstract  SpecAbstractCmd  `cmd:"" help:"Краткая сводка L0 по локальному ресурсу vernier:// (или viking://)."`
	Overview  SpecOverviewCmd  `cmd:"" help:"Обзорная структура L1 по локальному ресурсу vernier:// (или viking://)."`
	Read      SpecReadCmd      `cmd:"" help:"Полное содержимое L2 локального файла vernier:// (или viking://)."`
	Ls        SpecLsCmd        `cmd:"" help:"Список элементов локального каталога vernier:// (или viking://)."`
	Tree      SpecTreeCmd      `cmd:"" help:"Рекурсивное дерево локального каталога vernier:// (или viking://)."`
	Relations SpecRelationsCmd `cmd:"" hidden:""`
	Browse    SpecBrowseCmd    `cmd:"" help:"Навигация по локальным ресурсам vernier:// (поддерживается псевдоним viking://) с явным режимом."`
}

type SpecListCmd struct {
	Full bool `name:"full" help:"Показать полные спецификации вместо компактного списка."`
}

func (c *SpecListCmd) Run(r *cliContext) error {
	res, err := codecheck.RunSpecList(c.Full)
	return r.writeJSON(res, err)
}

type SpecShowCmd struct {
	Name string `arg:"" help:"Имя спецификации OpenSpec."`
}

func (c *SpecShowCmd) Run(r *cliContext) error {
	res, err := codecheck.RunSpecShow(c.Name)
	return r.writeJSON(res, err)
}

type SpecValidateCmd struct {
	Change string `arg:"" optional:"" help:"Необязательное имя изменения OpenSpec."`
	Text   bool   `name:"text" help:"Вывести текстовый отчёт вместо JSON."`
}

func (c *SpecValidateCmd) Run(r *cliContext) error {
	return codecheck.RunSpecValidate(c.Change, c.Text, r.out, r.pretty)
}

type SpecArchiveCmd struct {
	Slug   string `arg:"" optional:"" help:"Имя изменения OpenSpec (SLUG)."`
	DryRun bool   `name:"dry-run" help:"Проверить готовность к архивации без записи."`
	Dir    string `name:"dir" default:"." help:"Каталог репозитория."`
}

func (c *SpecArchiveCmd) Run(r *cliContext) error {
	res, err := codecheck.RunSpecArchive(c.Slug, c.Dir, c.DryRun)
	return r.writeJSON(res, err)
}

type SpecAbstractCmd struct {
	URI string `arg:"" optional:"" help:"URI ресурса vernier://resources/... (или legacy viking://resources/...)."`
}

func (c *SpecAbstractCmd) Run(r *cliContext) error {
	res, err := contextpack.VikingBrowseCommand([]string{"abstract", c.URI})
	return r.writeJSON(res, err)
}

type SpecOverviewCmd struct {
	URI string `arg:"" optional:"" help:"URI ресурса vernier://resources/... (или legacy viking://resources/...)."`
}

func (c *SpecOverviewCmd) Run(r *cliContext) error {
	res, err := contextpack.VikingBrowseCommand([]string{"overview", c.URI})
	return r.writeJSON(res, err)
}

type SpecReadCmd struct {
	URI string `arg:"" optional:"" help:"URI файла vernier://resources/... (или legacy viking://resources/...)."`
}

func (c *SpecReadCmd) Run(r *cliContext) error {
	res, err := contextpack.VikingBrowseCommand([]string{"read", c.URI})
	return r.writeJSON(res, err)
}

type SpecLsCmd struct {
	URI string `arg:"" optional:"" help:"URI каталога vernier://resources/... (или legacy viking://resources/...)."`
}

func (c *SpecLsCmd) Run(r *cliContext) error {
	res, err := contextpack.VikingBrowseCommand([]string{"ls", c.URI})
	return r.writeJSON(res, err)
}

type SpecTreeCmd struct {
	URI string `arg:"" optional:"" help:"URI каталога vernier://resources/... (или legacy viking://resources/...)."`
}

func (c *SpecTreeCmd) Run(r *cliContext) error {
	res, err := contextpack.VikingBrowseCommand([]string{"tree", c.URI})
	return r.writeJSON(res, err)
}

type SpecRelationsCmd struct {
	URI string `arg:"" optional:""`
}

func (c *SpecRelationsCmd) Run(r *cliContext) error {
	res, err := contextpack.VikingBrowseCommand([]string{"relations", c.URI})
	return r.writeJSON(res, err)
}

type SpecBrowseCmd struct {
	Abstract  string   `name:"abstract" help:"Краткая сводка L0 по URI."`
	Overview  string   `name:"overview" help:"Обзорная структура L1 по URI."`
	Read      string   `name:"read" help:"Полное содержимое L2 файла по URI."`
	Ls        string   `name:"ls" help:"Список элементов каталога по URI."`
	Tree      string   `name:"tree" help:"Рекурсивное дерево каталога по URI."`
	Relations string   `name:"relations" hidden:""`
	Args      []string `arg:"" optional:"" help:"Режим и URI ресурса vernier://resources/... (или legacy viking://resources/...)."`
}

func (c *SpecBrowseCmd) Run(r *cliContext) error {
	var modes [][2]string
	for _, pair := range [][2]string{
		{"abstract", c.Abstract},
		{"overview", c.Overview},
		{"read", c.Read},
		{"ls", c.Ls},
		{"tree", c.Tree},
		{"relations", c.Relations},
	} {
		if pair[1] != "" {
			modes = append(modes, pair)
		}
	}
	var args []string
	switch {
	case len(modes) > 1 || (len(modes) == 1 && len(c.Args) > 0):
		return errors.New("укажите ровно один режим навигации и URI ресурса vernier://resources/...")
	case len(modes) == 1:
		args = []string{"-" + modes[0][0], modes[0][1]}
	default:
		args = c.Args
	}
	res, err := contextpack.VikingBrowseCommand(args)
	return r.writeJSON(res, err)
}

type ADRCmd struct {
	List ADRListCmd `cmd:"" help:"Список архитектурных решений ADR."`
	Show ADRShowCmd `cmd:"" help:"Показать ADR по идентификатору ADR-NNNN."`
}

type ADRListCmd struct{}

func (c *ADRListCmd) Run(r *cliContext) error {
	res, err := codecheck.RunADRList()
	return r.writeJSON(res, err)
}

type ADRShowCmd struct {
	Name string `arg:"" help:"Идентификатор ADR-NNNN."`
}

func (c *ADRShowCmd) Run(r *cliContext) error {
	res, err := codecheck.RunADRShow(c.Name)
	return r.writeJSON(res, err)
}

type ArchCmd struct {
	Trace     ArchTraceCmd     `cmd:"" help:"Трассировка C4-архитектуры по capability, компоненту, ADR или файлу."`
	Check     ArchCheckCmd     `cmd:"" help:"Проверка reflexion, erosion и request-trace архитектуры."`
	Bootstrap ArchBootstrapCmd `cmd:"" help:"Сгенерировать начальные openspec/architecture.yaml и .vernier/policy.yaml."`
}

type ArchTraceCmd struct {
	Query        string `arg:"" optional:"" help:"CAPABILITY, COMPONENT, ADR-NNNN или путь к файлу."`
	Full         bool   `name:"full" help:"Показать полные ADR и сценарии без сжатия."`
	Verbose      bool   `name:"verbose" hidden:""`
	RequestTrace bool   `name:"request-trace" help:"Включить request-trace в вывод."`
}

func (c *ArchTraceCmd) Run(r *cliContext) error {
	res, err := codecheck.RunArchTrace(c.Full || c.Verbose, c.RequestTrace, c.Query)
	return r.writeJSON(res, err)
}

type ArchCheckCmd struct {
	Erosion                   bool     `name:"erosion" help:"Включить проверку эрозии кода."`
	Reflexion                 bool     `name:"reflexion" help:"Сверить фактические зависимости кода с C4-манифестом."`
	Strict                    bool     `name:"strict" help:"Завершать проверку с ошибкой при наличии divergences."`
	ReportOnly                bool     `name:"report-only" help:"Вывести отчёт без возврата ошибки."`
	IncludeBaseline           bool     `name:"include-baseline" help:"Включить базовые нарушения в вывод."`
	Full                      bool     `name:"full" help:"Полный вывод отчёта."`
	Verbose                   bool     `name:"verbose" help:"Подробный вывод отчёта."`
	Base                      string   `name:"base" help:"Базовый Git-коммит для режима ratchet."`
	Dir                       string   `name:"dir" default:"." help:"Корневой каталог проверки."`
	MaxFuncLines              int      `name:"max-func-lines" default:"120" help:"Лимит строк на функцию."`
	MaxFileLines              int      `name:"max-file-lines" default:"600" help:"Лимит строк на файл."`
	MaxCloneRatio             float64  `name:"max-clone-ratio" default:"0.15" help:"Допустимая доля дублирования кода."`
	MaxNesting                int      `name:"max-nesting" default:"0" help:"Лимит глубины вложенности управляющих конструкций (0 — отключено)."`
	MaxCognitiveComplexity    int      `name:"max-cognitive-complexity" default:"0" help:"Лимит когнитивной сложности функции (0 — отключено)."`
	RequestTrace              bool     `name:"request-trace" help:"Включить проверку request-trace."`
	Materials                 bool     `name:"materials" help:"Включить материалы трассировки."`
	Paths                     []string `name:"path" sep:"none" help:"Путь для request-trace (повторяемый)."`
	Stack                     string   `name:"stack" help:"Стек для request-trace."`
	CmdPaths                  []string `name:"cmd-path" sep:"none" help:"Путь cmd-точки входа для request-trace (повторяемый)."`
	ExposedSlugs              []string `name:"exposed-slug" sep:"none" help:"Опубликованный slug для request-trace (повторяемый)."`
	hasMaxFunc                bool
	hasMaxFile                bool
	hasMaxClone               bool
	hasMaxNesting             bool
	hasMaxCognitiveComplexity bool
}

func (c *ArchCheckCmd) AfterApply(kctx *kong.Context) error {
	c.hasMaxFunc = isKongFlagExplicit(kctx, "max-func-lines")
	c.hasMaxFile = isKongFlagExplicit(kctx, "max-file-lines")
	c.hasMaxClone = isKongFlagExplicit(kctx, "max-clone-ratio")
	c.hasMaxNesting = isKongFlagExplicit(kctx, "max-nesting")
	c.hasMaxCognitiveComplexity = isKongFlagExplicit(kctx, "max-cognitive-complexity")
	return nil
}

func (c *ArchCheckCmd) toOpts() codecheck.ArchCheckOptions {
	return codecheck.ArchCheckOptions{
		Erosion:         c.Erosion,
		Reflexion:       c.Reflexion,
		Strict:          c.Strict,
		ReportOnly:      c.ReportOnly,
		IncludeBaseline: c.IncludeBaseline,
		Full:            c.Full,
		Verbose:         c.Verbose,
		BaseRef:         c.Base,
		Dir:             c.Dir,
		MaxFuncLines:    c.MaxFuncLines,
		MaxFileLines:    c.MaxFileLines,
		MaxCloneRatio:   c.MaxCloneRatio,
		HasMaxFunc:      c.hasMaxFunc,
		HasMaxFile:      c.hasMaxFile,
		HasMaxClone:     c.hasMaxClone,
		RequestTrace:    c.RequestTrace,
		Materials:       c.Materials,
		Paths:           c.Paths,
		Stack:           c.Stack,
		CmdPaths:        c.CmdPaths,
		ExposedSlugs:    c.ExposedSlugs,
	}
}

func (c *ArchCheckCmd) Run(r *cliContext) error {
	res, err := codecheck.RunArchCheckWithErosionLimits(c.toOpts(), codecheck.ErosionExtraLimits{
		MaxNesting:                c.MaxNesting,
		HasMaxNesting:             c.hasMaxNesting,
		MaxCognitiveComplexity:    c.MaxCognitiveComplexity,
		HasMaxCognitiveComplexity: c.hasMaxCognitiveComplexity,
	})
	return r.writeJSON(res, err)
}

type ArchBootstrapCmd struct {
	Dir   string `name:"dir" default:"." help:"Корневой каталог репозитория."`
	Write bool   `name:"write" help:"Записать сгенерированные файлы на диск."`
	Force bool   `name:"force" help:"Перезаписать существующие файлы вместе с --write."`
}

func (c *ArchBootstrapCmd) Run(r *cliContext) error {
	res, err := codecheck.RunArchBootstrap(c.Dir, c.Write, c.Force)
	return r.writeJSON(res, err)
}

type ContextCmd struct {
	Task       string `arg:"" optional:"" help:"Необязательный ключ задачи VRN-N."`
	Part       string `name:"part" help:"Сфокусировать контекст на части плана R<N>."`
	Tier       string `name:"tier" default:"auto" help:"Уровень детализации материалов: auto (по умолчанию), l0 (строго индексный: метаданные и размер без тел материалов и писем), l1, l2."`
	Since      string `name:"since" help:"Показать только изменения после курсора."`
	Search     string `name:"search" help:"Выполнить поиск по контекстным источникам (работает и без VRN-N)."`
	WithCursor bool   `name:"with-cursor" help:"Сохранить cursor в ответе режима l0."`
}

func (c *ContextCmd) toOpts() contextpack.ContextOptions {
	tier := c.Tier
	if tier == "" {
		tier = openspec.TierAuto
	}
	return contextpack.ContextOptions{
		Task:       c.Task,
		Since:      c.Since,
		Search:     c.Search,
		Part:       c.Part,
		Tier:       tier,
		WithCursor: c.WithCursor,
	}
}

func (c *ContextCmd) Run(r *cliContext) error {
	res, err := contextpack.RunTaskContext(r.ctx, r.client.deskVal(), contextpack.ContextDeps{
		ProjectNext: r.client.projectNext,
		Show:        r.client.show,
	}, c.toOpts())
	return r.writeJSON(res, err)
}

type TestGuardCmd struct {
	Base     string `name:"base" help:"Базовый коммит для сравнения."`
	Head     string `name:"head" help:"Целевой коммит для сравнения."`
	Worktree bool   `name:"worktree" help:"Проверить незакоммиченные изменения рабочей копии."`
	Dir      string `name:"dir" default:"." help:"Каталог репозитория."`
}

func (c *TestGuardCmd) Run(r *cliContext) error {
	return r.runJSONWriter(func(out io.Writer) error {
		return codecheck.RunTestGuard(r.ctx, codecheck.TestGuardOptions{
			Base:     c.Base,
			Head:     c.Head,
			Worktree: c.Worktree,
			Dir:      c.Dir,
		}, out)
	})
}

func init() {
	legacyBoolFlags["mutate"] = true
}

type EvaluateCmd struct {
	Ref            string        `name:"ref" default:"HEAD" help:"Git-ссылка или SHA проверяемого результата."`
	Dir            string        `name:"dir" default:"." help:"Каталог репозитория."`
	Timeout        time.Duration `name:"timeout" default:"5m" help:"Тайм-аут выполнения проверок (автоувеличивается при большем -timeout внутри -cmd, если не задан явно)."`
	Base           string        `name:"base" help:"Базовая Git-ссылка или SHA."`
	CompareBase    bool          `name:"compare-base" help:"Сравнить код возврата -cmd с базовым коммитом."`
	Mutate         bool          `name:"mutate" help:"Включить diff-scoped мутационное тестирование после зелёного прогона."`
	MutateBase     string        `name:"mutate-base" help:"Базовый Git-ref для выделения изменённых строк при мутационном тестировании (по умолчанию <ref>~1 или HEAD~1)."`
	MutateMax      int           `name:"mutate-max" default:"16" help:"Максимальное число мутантов."`
	MutateMinScore float64       `name:"mutate-min-score" default:"0" help:"Минимальный порог mutation_score (0..1) для блокировки гейта."`
	Runner         string        `name:"runner" help:"Раннер регрессии: go, bun или junit."`
	Pkg            string        `name:"pkg" help:"Go-пакет или путь тестового файла для bun/junit."`
	Test           string        `name:"test" help:"Точное имя теста для регрессионного режима."`
	Scenario       []string      `name:"scenario" sep:"none" help:"Имя сценария для блока scenario_evidence/evidence (повторяемый)."`
	Cmd            []string      `name:"cmd" sep:"none" help:"Команда проверки (повторяемая)."`
	RunTrap        string        `name:"run" hidden:""`
	ExtraArgs      []string      `arg:"" optional:"" hidden:""`
	hasRunTrap      bool
	timeoutExplicit bool
}

func (c *EvaluateCmd) AfterApply(kctx *kong.Context) error {
	c.hasRunTrap = isKongFlagExplicit(kctx, "run")
	c.timeoutExplicit = isKongFlagExplicit(kctx, "timeout")
	return nil
}

func (c *EvaluateCmd) toOpts() codecheck.EvaluateOptions {
	return codecheck.EvaluateOptions{
		Ref:             c.Ref,
		Dir:             c.Dir,
		Timeout:         c.Timeout,
		TimeoutExplicit: c.timeoutExplicit,
		Base:            c.Base,
		CompareBase:     c.CompareBase,
		Mutate:          c.Mutate,
		MutateBase:      c.MutateBase,
		MutateMax:       c.MutateMax,
		MutateMinScore:  c.MutateMinScore,
		Runner:          c.Runner,
		Pkg:             c.Pkg,
		Test:            c.Test,
		Scenarios:       c.Scenario,
		Cmds:            c.Cmd,
		HasRunTrap:      c.hasRunTrap || c.RunTrap != "",
		ExtraArgs:       c.ExtraArgs,
	}
}

func (c *EvaluateCmd) Run(r *cliContext) error {
	return r.runJSONWriter(func(out io.Writer) error {
		return codecheck.RunEvaluate(r.ctx, r.client.deskVal(), codecheck.EvaluateHooks{
			RecordEvalArtifact:       r.client.recordEvalReportArtifact,
			RecordRegressionArtifact: r.client.recordRegressionReportArtifact,
		}, c.toOpts(), out)
	})
}

type AuditCmd struct {
	Dir      string   `name:"dir" default:"." help:"Каталог репозитория."`
	WarnOnly bool     `name:"warn-only" help:"Не возвращать ошибку при критичных находках."`
	Paths    []string `arg:"" optional:"" help:"Пути файлов или каталогов для проверки."`
}

func (c *AuditCmd) Run(r *cliContext) error {
	return r.runJSONWriter(func(out io.Writer) error {
		return codecheck.RunAudit(r.ctx, codecheck.AuditOptions{
			Dir:      c.Dir,
			WarnOnly: c.WarnOnly,
			Paths:    c.Paths,
		}, out)
	})
}
