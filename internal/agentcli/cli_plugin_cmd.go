package agentcli

import "vernier/internal/agentcli/deskcmd"

type PluginCmd struct {
	List    PluginListCmd    `cmd:"" help:"Показать список доступных плагинов (read-only метаданные)."`
	Tools   PluginToolsCmd   `cmd:"" help:"Показать список инструментов плагина через ToolsBridge (/api/agent/plugins/{id}/tools)."`
	Call    PluginCallCmd    `cmd:"" help:"Вызвать инструмент плагина через ToolsBridge (/api/agent/plugins/{id}/tools/call)."`
	Sources PluginSourcesCmd `cmd:"" help:"Показать список источников плагина через ToolsBridge (/api/agent/plugins/{id}/sources)."`
	Fetch   PluginFetchCmd   `cmd:"" help:"Загрузить источник плагина по URI через ToolsBridge (/api/agent/plugins/{id}/sources/fetch)."`
}

type PluginListCmd struct {
	All bool `name:"all" help:"Включить декларативные плагины из .vernier/plugins.yaml при локальном поиске."`
}

func (c *PluginListCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunPluginList(r.client.deskVal(), r.ctx, c.All)
	return r.writeJSON(res, err)
}

type PluginToolsCmd struct {
	Plugin string `arg:"" name:"plugin" help:"Идентификатор плагина."`
}

func (c *PluginToolsCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunPluginTools(r.client.deskVal(), r.ctx, c.Plugin)
	return r.writeJSON(res, err)
}

type PluginCallCmd struct {
	Plugin         string `arg:"" name:"plugin" help:"Идентификатор плагина."`
	Tool           string `arg:"" name:"tool" help:"Имя инструмента плагина."`
	Args           string `name:"args" help:"JSON-объект аргументов инструмента (или '-' для чтения из stdin)."`
	ArgsFile       string `name:"args-file" help:"Путь к JSON-файлу с объектом аргументов инструмента."`
	ApprovalDigest string `name:"approval-digest" help:"Криптографический дайджест одобрения для write-инструментов (опционально)."`
}

func (c *PluginCallCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunPluginCall(r.client.deskVal(), r.ctx, deskcmd.PluginCallOptions{
		PluginID:       c.Plugin,
		ToolName:       c.Tool,
		Args:           c.Args,
		ArgsFile:       c.ArgsFile,
		ApprovalDigest: c.ApprovalDigest,
	}, r.in)
	return r.writeJSON(res, err)
}

type PluginSourcesCmd struct {
	Plugin string `arg:"" name:"plugin" help:"Идентификатор плагина."`
	Prefix string `name:"prefix" help:"Префикс URI источника для фильтрации."`
	Cursor string `name:"cursor" help:"Курсор пагинации."`
	Limit  int    `name:"limit" help:"Максимальное число источников (>= 0)."`
}

func (c *PluginSourcesCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunPluginSources(r.client.deskVal(), r.ctx, deskcmd.PluginSourcesOptions{
		PluginID: c.Plugin,
		Prefix:   c.Prefix,
		Cursor:   c.Cursor,
		Limit:    c.Limit,
	})
	return r.writeJSON(res, err)
}

type PluginFetchCmd struct {
	Plugin   string `arg:"" name:"plugin" help:"Идентификатор плагина."`
	URI      string `arg:"" name:"uri" help:"URI источника плагина."`
	MaxBytes int64  `name:"max-bytes" help:"Максимальный размер загружаемого содержимого в байтах (>= 0)."`
}

func (c *PluginFetchCmd) Run(r *cliContext) error {
	res, err := deskcmd.RunPluginFetch(r.client.deskVal(), r.ctx, deskcmd.PluginFetchOptions{
		PluginID: c.Plugin,
		URI:      c.URI,
		MaxBytes: c.MaxBytes,
	})
	return r.writeJSON(res, err)
}
