package agentcli

import "vernier/internal/agentcli/codecheck"

type CodeCmd struct {
	Map     CodeMapCmd     `cmd:"" help:"Построить компактную карту репозитория RepoMap (vrn agent code map)."`
	Outline CodeOutlineCmd `cmd:"" help:"Показать AST-структуру файла или каталога с номерами строк."`
	Refs    CodeRefsCmd    `cmd:"" help:"Найти определения и ссылки на символ."`
	HTTP    CodeHTTPCmd    `cmd:"" name:"http" help:"Построить и сравнить реестр HTTP-маршрутов."`
	Impact  CodeImpactCmd  `cmd:"" help:"Оценить влияние изменений по путям или символам."`
}

type CodeMapCmd struct {
	SubDir string `arg:"" optional:"" help:"Необязательный подкаталог для карты."`
	Dir    string `name:"dir" default:"." help:"Корневой каталог репозитория."`
	Budget int    `name:"budget" default:"8192" help:"Бюджет вывода в байтах."`
	Tests  bool   `name:"tests" help:"Включить тестовые файлы в карту."`
}

func (c *CodeMapCmd) Run(r *cliContext) error {
	res, err := codecheck.RunCodeMap(c.Dir, c.SubDir, c.Budget, c.Tests)
	return r.writeJSON(res, err)
}

type CodeOutlineCmd struct {
	Path string `arg:"" optional:"" help:"Путь к файлу или каталогу."`
	Dir  string `name:"dir" default:"." help:"Корневой каталог репозитория."`
}

func (c *CodeOutlineCmd) Run(r *cliContext) error {
	res, err := codecheck.RunCodeOutline(c.Dir, c.Path)
	return r.writeJSON(res, err)
}

type CodeRefsCmd struct {
	Symbol string `arg:"" optional:"" help:"Имя символа для поиска."`
	SubDir string `arg:"" optional:"" help:"Необязательный подкаталог поиска."`
	Dir    string `name:"dir" default:"." help:"Корневой каталог репозитория."`
	Limit  int    `name:"limit" default:"200" help:"Максимальное число ссылок."`
}

func (c *CodeRefsCmd) Run(r *cliContext) error {
	res, err := codecheck.RunCodeRefs(c.Dir, c.Symbol, c.SubDir, c.Limit)
	return r.writeJSON(res, err)
}

type CodeHTTPCmd struct {
	Dir      string `name:"dir" default:"." help:"Корневой каталог репозитория."`
	Snapshot string `name:"snapshot" help:"Путь к файлу снимка маршрутов."`
	Base     string `name:"base" help:"Базовая Git-ссылка для сравнения маршрутов."`
}

func (c *CodeHTTPCmd) Run(r *cliContext) error {
	res, err := codecheck.RunCodeHTTP(r.ctx, c.Dir, c.Snapshot, c.Base)
	return r.writeJSON(res, err)
}

type CodeImpactCmd struct {
	Targets []string `arg:"" optional:"" help:"Пути или символы для анализа влияния."`
	Dir     string   `name:"dir" default:"." help:"Корневой каталог репозитория."`
}

func (c *CodeImpactCmd) Run(r *cliContext) error {
	res, err := codecheck.RunCodeImpact(r.ctx, r.client.deskVal(), c.Dir, c.Targets)
	return r.writeJSON(res, err)
}
