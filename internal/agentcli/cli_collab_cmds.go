package agentcli

import (
	"time"

	"vernier/internal/agentcli/contextpack"
	"vernier/internal/agentcli/deskcmd"
)

type ArtifactCmd struct {
	Attach ArtifactAttachCmd `cmd:"" help:"Загрузить файл доказательства (vrn agent artifact attach -kind KIND -file PATH)."`
}

type ArtifactAttachCmd struct {
	RunID     int64  `name:"run" help:"Идентификатор активного запуска."`
	RequestID int64  `name:"request" help:"Идентификатор запроса ревью."`
	Task      string `name:"task" help:"Ключ задачи VRN-N."`
	Part      string `name:"part" help:"Ключ части плана (например R1)."`
	Kind      string `name:"kind" help:"Вид: screenshot, command_log, http_trace или terminal_capture."`
	File      string `name:"file" help:"Путь к файлу доказательства."`
	Caption   string `name:"caption" help:"Подпись к доказательству."`
	Group     string `name:"group" help:"Ключ группы артефактов."`
	Variant   string `name:"variant" help:"Вариант: before, after, desktop или mobile."`
	Dir       string `name:"dir" default:"." help:"Каталог репозитория."`
}

func (c *ArtifactAttachCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunArtifactAttach(r.client.deskVal(), r.ctx, deskcmd.ArtifactAttachOptions{
		RunID:     c.RunID,
		RequestID: c.RequestID,
		Task:      c.Task,
		Part:      c.Part,
		Kind:      c.Kind,
		File:      c.File,
		Caption:   c.Caption,
		Group:     c.Group,
		Variant:   c.Variant,
		Dir:       c.Dir,
	})
	return r.writeJSON(res, err)
}

type ConsultCmd struct {
	Task   string `arg:"" optional:"" help:"Ключ задачи VRN-N."`
	Part   string `name:"part" help:"Ключ части плана."`
	To     string `name:"to" help:"Адресат консультации."`
	Rev    int64  `name:"rev" help:"Актуальная ревизия при отправке сообщения."`
	Body   string `name:"body" help:"Текст сообщения ('-' для stdin)."`
	Reply  int64  `name:"reply" help:"Номер письма для ответа."`
	Holder string `name:"holder" help:"Идентификатор отправителя."`
}

func (c *ConsultCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunConsult(r.client.deskVal(), r.ctx, deskcmd.ConsultOptions{
		Task:   c.Task,
		Part:   c.Part,
		To:     c.To,
		Rev:    c.Rev,
		Body:   c.Body,
		Reply:  c.Reply,
		Holder: c.Holder,
	}, r.in)
	return r.writeJSON(res, err)
}

type HandoffCmd struct {
	Watch   HandoffWatchCmd   `cmd:"" help:"Наблюдать за простоем и координировать передачу части."`
	Show    HandoffShowCmd    `cmd:"" help:"Показать сводку передачи без отправки предложения."`
	Offer   HandoffOfferCmd   `cmd:"" help:"Отправить предложение передачи запуска другому агенту."`
	Accept  HandoffAcceptCmd  `cmd:"" help:"Принять открытое предложение передачи запуска."`
	Decline HandoffDeclineCmd `cmd:"" help:"Отклонить открытое предложение передачи запуска."`
	Cancel  HandoffCancelCmd  `cmd:"" help:"Отменить собственное предложение передачи запуска."`
}

type HandoffWatchCmd struct {
	Task    string        `arg:"" optional:"" help:"Ключ задачи VRN-N."`
	RunID   int64         `name:"run" help:"Идентификатор активного запуска."`
	Part    string        `name:"part" help:"Ключ части плана."`
	Idle    time.Duration `name:"idle" default:"30m" help:"Интервал простоя."`
	Offer   bool          `name:"offer" help:"Автоматически отправить предложение передачи после простоя."`
	Accept  bool          `name:"accept" help:"Автоматически принять совпадающее предложение передачи."`
	Holder  string        `name:"holder" help:"Идентификатор текущего агента."`
	From    string        `name:"from" help:"Отправитель ожидаемого предложения (для -accept)."`
	To      string        `name:"to" help:"Получатель предложения (для -offer)."`
	Timeout time.Duration `name:"timeout" default:"8h" help:"Максимальное время наблюдения."`
}

func (c *HandoffWatchCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunHandoffWatch(r.client.deskVal(), r.ctx, deskcmd.HandoffWatchOptions{
		Task:    c.Task,
		RunID:   c.RunID,
		Part:    c.Part,
		Idle:    c.Idle,
		Offer:   c.Offer,
		Accept:  c.Accept,
		Holder:  c.Holder,
		From:    c.From,
		To:      c.To,
		Timeout: c.Timeout,
	})
	return r.writeJSON(res, err)
}

type HandoffShowCmd struct {
	Task   string `arg:"" optional:"" help:"Ключ задачи VRN-N."`
	RunID  int64  `name:"run" help:"Идентификатор запуска."`
	Part   string `name:"part" help:"Ключ части плана."`
	To     string `name:"to" help:"Получатель передачи."`
	Holder string `name:"holder" help:"Текущий владелец запуска."`
}

func (c *HandoffShowCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunHandoffPrepare(r.client.deskVal(), r.ctx, deskcmd.HandoffPrepareOptions{
		Sub:    "show",
		Task:   c.Task,
		RunID:  c.RunID,
		Part:   c.Part,
		To:     c.To,
		Holder: c.Holder,
	}, r.in)
	return r.writeJSON(res, err)
}

type HandoffOfferCmd struct {
	Task   string `arg:"" optional:"" help:"Ключ задачи VRN-N."`
	Rev    int64  `name:"rev" help:"Актуальная ревизия снимка."`
	RunID  int64  `name:"run" help:"Идентификатор запуска."`
	Part   string `name:"part" help:"Ключ части плана."`
	To     string `name:"to" help:"Получатель передачи."`
	Holder string `name:"holder" help:"Текущий владелец запуска."`
	Body   string `name:"body" help:"Пояснение передачи ('-' для stdin)."`
}

func (c *HandoffOfferCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunHandoffPrepare(r.client.deskVal(), r.ctx, deskcmd.HandoffPrepareOptions{
		Sub:    "offer",
		Task:   c.Task,
		Rev:    c.Rev,
		RunID:  c.RunID,
		Part:   c.Part,
		To:     c.To,
		Holder: c.Holder,
		Body:   c.Body,
	}, r.in)
	return r.writeJSON(res, err)
}

type HandoffAcceptCmd struct {
	Task      string `arg:"" optional:"" help:"Ключ задачи VRN-N."`
	Rev       int64  `name:"rev" help:"Актуальная ревизия снимка."`
	HandoffID int64  `name:"handoff" help:"Идентификатор предложения передачи."`
	Holder    string `name:"holder" help:"Получатель передачи."`
	Accept    bool   `name:"accept" help:"Явное подтверждение принятия передачи."`
	Body      string `name:"body" help:"Комментарий ('-' для stdin)."`
}

func (c *HandoffAcceptCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunHandoffAccept(r.client.deskVal(), r.ctx, deskcmd.HandoffAcceptOptions{
		Task:      c.Task,
		Rev:       c.Rev,
		HandoffID: c.HandoffID,
		Holder:    c.Holder,
		Accept:    c.Accept,
		Body:      c.Body,
	}, r.in)
	return r.writeJSON(res, err)
}

type HandoffDeclineCmd struct {
	Task      string `arg:"" optional:"" help:"Ключ задачи VRN-N."`
	Rev       int64  `name:"rev" help:"Актуальная ревизия снимка."`
	HandoffID int64  `name:"handoff" help:"Идентификатор предложения передачи."`
	Holder    string `name:"holder" help:"Идентификатор исполнителя."`
	Body      string `name:"body" help:"Комментарий ('-' для stdin)."`
}

func (c *HandoffDeclineCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunHandoffResolve(r.client.deskVal(), r.ctx, deskcmd.HandoffResolveOptions{
		Sub:       "decline",
		Task:      c.Task,
		Rev:       c.Rev,
		HandoffID: c.HandoffID,
		Holder:    c.Holder,
		Body:      c.Body,
	}, r.in)
	return r.writeJSON(res, err)
}

type HandoffCancelCmd struct {
	Task      string `arg:"" optional:"" help:"Ключ задачи VRN-N."`
	Rev       int64  `name:"rev" help:"Актуальная ревизия снимка."`
	HandoffID int64  `name:"handoff" help:"Идентификатор предложения передачи."`
	Holder    string `name:"holder" help:"Идентификатор исполнителя."`
	Body      string `name:"body" help:"Комментарий ('-' для stdin)."`
}

func (c *HandoffCancelCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunHandoffResolve(r.client.deskVal(), r.ctx, deskcmd.HandoffResolveOptions{
		Sub:       "cancel",
		Task:      c.Task,
		Rev:       c.Rev,
		HandoffID: c.HandoffID,
		Holder:    c.Holder,
		Body:      c.Body,
	}, r.in)
	return r.writeJSON(res, err)
}

type WaveCmd struct {
	Spawn  WaveSpawnCmd  `cmd:"" help:"Запустить волну воркеров."`
	Status WaveStatusCmd `cmd:"" help:"Показать статус волны воркеров."`
}

type WaveSpawnCmd struct {
	ParentRun   int64  `name:"parent-run" help:"Идентификатор родительского запуска."`
	Workers     string `name:"workers" help:"JSON-массив воркеров или '-' для stdin."`
	WorkersFile string `name:"workers-file" help:"Путь к JSON-файлу воркеров или '-' для stdin."`
}

func (c *WaveSpawnCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunWaveSpawn(r.client.deskVal(), r.ctx, c.ParentRun, c.Workers, c.WorkersFile, r.in)
	return r.writeJSON(res, err)
}

type WaveStatusCmd struct {
	Wave    string `name:"wave" help:"Идентификатор волны."`
	WaveArg string `arg:"" optional:"" name:"wave-id" help:"Идентификатор волны."`
}

func (c *WaveStatusCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunWaveStatus(r.client.deskVal(), r.ctx, c.Wave, c.WaveArg)
	return r.writeJSON(res, err)
}

type JournalCmd struct {
	List   JournalListCmd   `cmd:"" help:"Список записей дневника координатора."`
	Show   JournalShowCmd   `cmd:"" help:"Показать одну запись дневника по идентификатору."`
	Search JournalSearchCmd `cmd:"" help:"Полнотекстовый поиск по записям и ссылкам дневника."`
}

type JournalListCmd struct {
	Pinned bool   `name:"pinned" help:"Только закреплённые записи."`
	Kind   string `name:"kind" help:"Фильтр по типу записи."`
	Date   string `name:"date" help:"Фильтр по дате YYYY-MM-DD."`
	From   string `name:"from" help:"Начальная дата YYYY-MM-DD."`
	To     string `name:"to" help:"Конечная дата YYYY-MM-DD."`
	Limit  int    `name:"limit" help:"Максимальное число записей."`
}

func (c *JournalListCmd) Run(r *cliContext) error {
	res, err := contextpack.RunJournalList(r.ctx, r.client.deskVal(), contextpack.JournalListOptions{
		Pinned: c.Pinned,
		Kind:   c.Kind,
		Date:   c.Date,
		From:   c.From,
		To:     c.To,
		Limit:  c.Limit,
	})
	return r.writeJSON(res, err)
}

type JournalShowCmd struct {
	ID    int64  `name:"id" help:"Идентификатор записи дневника."`
	IDArg string `arg:"" optional:"" name:"entry-id" help:"Идентификатор записи дневника."`
}

func (c *JournalShowCmd) Run(r *cliContext) error {
	res, err := contextpack.RunJournalShow(r.ctx, r.client.deskVal(), c.ID, c.IDArg)
	return r.writeJSON(res, err)
}

type JournalSearchCmd struct {
	Pinned    bool     `name:"pinned" help:"Только закреплённые записи."`
	Kind      string   `name:"kind" help:"Фильтр по типу записи."`
	QueryFlag string   `name:"q" help:"Поисковый запрос."`
	Limit     int      `name:"limit" help:"Максимальное число записей."`
	Query     []string `arg:"" optional:"" help:"Поисковый запрос."`
}

func (c *JournalSearchCmd) Run(r *cliContext) error {
	res, err := contextpack.RunJournalSearch(r.ctx, r.client.deskVal(), contextpack.JournalSearchOptions{
		Pinned:    c.Pinned,
		Kind:      c.Kind,
		QueryFlag: c.QueryFlag,
		Limit:     c.Limit,
		QueryArgs: c.Query,
	})
	return r.writeJSON(res, err)
}

type RAGCmd struct {
	Sources RAGSourcesCmd `cmd:"" help:"Список подключённых источников RAG и статус эмбеддера."`
	Search  RAGSearchCmd  `cmd:"" help:"Гибридный поиск по базе знаний (vrn agent rag search <QUERY>)."`
	Read    RAGReadCmd    `cmd:"" help:"Чтение оглавления (-toc) или секции документа по rag:// URI."`
}

type RAGSourcesCmd struct{}

func (c *RAGSourcesCmd) Run(r *cliContext) error {
	res, err := contextpack.RunRAGSources(r.ctx, r.client.deskVal())
	return r.writeJSON(res, err)
}

type RAGSearchCmd struct {
	Source    string   `name:"source" help:"Ключ источника RAG."`
	Authority int      `name:"authority" help:"Уровень авторитетности источника (1..4)."`
	Limit     int      `name:"limit" default:"8" help:"Максимальное число результатов (1..50)."`
	Query     []string `arg:"" optional:"" help:"Поисковый запрос."`
}

func (c *RAGSearchCmd) Run(r *cliContext) error {
	res, err := contextpack.RunRAGSearch(r.ctx, r.client.deskVal(), contextpack.RAGSearchOptions{
		Source:    c.Source,
		Authority: c.Authority,
		Limit:     c.Limit,
		Query:     c.Query,
	})
	return r.writeJSON(res, err)
}

type RAGReadCmd struct {
	TOC      bool   `name:"toc" help:"Вернуть оглавление документа."`
	Section  string `name:"section" help:"Заголовок секции документа."`
	MaxBytes int    `name:"max-bytes" default:"12000" help:"Максимальный размер ответа в байтах."`
	URI      string `arg:"" optional:"" help:"URI документа rag://."`
}

func (c *RAGReadCmd) Run(r *cliContext) error {
	res, err := contextpack.RunRAGRead(r.ctx, r.client.deskVal(), contextpack.RAGReadOptions{
		TOC:      c.TOC,
		Section:  c.Section,
		MaxBytes: c.MaxBytes,
		URI:      c.URI,
	})
	return r.writeJSON(res, err)
}

type ResearchCmd struct {
	Search ResearchSearchCmd `cmd:"" help:"Поиск статей в arXiv/OpenAlex (vrn agent research search <QUERY>)."`
	Fetch  ResearchFetchCmd  `cmd:"" help:"Чтение метаданных статьи (vrn agent research fetch <ID>)."`
}

type ResearchSearchCmd struct {
	Sources string   `name:"sources" help:"Источники через запятую (arxiv,openalex)."`
	Limit   int      `name:"limit" default:"5" help:"Максимальное число результатов (1..20)."`
	Offline bool     `name:"offline" help:"Искать только в локальном кэше PG17."`
	Refresh bool     `name:"refresh" help:"Принудительно обновить кэш."`
	Query   []string `arg:"" optional:"" help:"Поисковый запрос."`
}

func (c *ResearchSearchCmd) Run(r *cliContext) error {
	res, err := contextpack.RunResearchSearch(r.ctx, r.client.deskVal(), contextpack.ResearchSearchOptions{
		Sources: c.Sources,
		Limit:   c.Limit,
		Offline: c.Offline,
		Refresh: c.Refresh,
		Query:   c.Query,
	})
	return r.writeJSON(res, err)
}

type ResearchFetchCmd struct {
	Offline bool   `name:"offline" help:"Читать только из локального кэша PG17."`
	Refresh bool   `name:"refresh" help:"Принудительно обновить кэш."`
	ID      string `arg:"" optional:"" help:"arXiv ID, OpenAlex ID (W...) или DOI."`
}

func (c *ResearchFetchCmd) Run(r *cliContext) error {
	res, err := contextpack.RunResearchFetch(r.ctx, r.client.deskVal(), contextpack.ResearchFetchOptions{
		ID:      c.ID,
		Offline: c.Offline,
		Refresh: c.Refresh,
	})
	return r.writeJSON(res, err)
}
