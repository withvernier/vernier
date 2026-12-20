//go:build pagesgen

package pagesgen

import (
	"fmt"
	"path/filepath"
	"strings"
)

type devPageSpec struct {
	SrcRel        string
	OutRel        string
	SidebarText   string
	Link          string
	FallbackTitle string
	Description   string
}

func devPageSpecs() []devPageSpec {
	return []devPageSpec{
		{
			SrcRel:        "docs/dev/index.md",
			OutRel:        "dev/index.md",
			SidebarText:   "Обзор разработчика",
			Link:          "/dev/",
			FallbackTitle: "Руководство разработчика Vernier",
			Description:   "Инженерный обзор Vernier, Mermaid-диаграмма жизненного цикла задачи и навигация по руководствам.",
		},
		{
			SrcRel:        "docs/dev/codebase.md",
			OutRel:        "dev/codebase.md",
			SidebarText:   "Карта кодовой базы",
			Link:          "/dev/codebase",
			FallbackTitle: "Карта кодовой базы Vernier",
			Description:   "Модульная структура cmd/, internal/, scripts/pagesgen/, skills/vernier/, web/src/ и docs-site/.",
		},
		{
			SrcRel:        "docs/dev/development.md",
			OutRel:        "dev/development.md",
			SidebarText:   "Локальная разработка",
			Link:          "/dev/development",
			FallbackTitle: "Повседневный цикл разработки",
			Description:   "PostgreSQL 17, цели Makefile, тесты Go -race, сборка Web UI и VitePress, headless Chrome CDP и arch check -erosion.",
		},
		{
			SrcRel:        "docs/dev/api-and-mcp.md",
			OutRel:        "dev/api-and-mcp.md",
			SidebarText:   "HTTP API, SSE и MCP",
			Link:          "/dev/api-and-mcp",
			FallbackTitle: "HTTP API, SSE и MCP в vrn-desk",
			Description:   "Маршруты Huma v2 + Chi, ResolvePrincipal (ADR-0013), /api/ingest, /api/claims, разделённый SSE /api/events и 6 инструментов Streamable HTTP MCP.",
		},
		{
			SrcRel:        "docs/dev/security-and-hooks.md",
			OutRel:        "dev/security-and-hooks.md",
			SidebarText:   "Безопасность и хуки",
			Link:          "/dev/security-and-hooks",
			FallbackTitle: "Безопасность, 5-событийные хуки и верификация",
			Description:   "Протокол vrn hook (agy и codex), токенизатор shell, CoEdit, test-guard AST, internal/security и vrn agent evaluate.",
		},
		{
			SrcRel:        "docs/dev/merge-checks.md",
			OutRel:        "dev/merge-checks.md",
			SidebarText:   "Проверки слияния (L4)",
			Link:          "/dev/merge-checks",
			FallbackTitle: "Проверки слияния в локальном проекте",
			Description:   "Настройка ~/.vernier/merge-checks/<project>.json для 3-way слияния L4, строгий режим и accept_verified_scenarios.",
		},
		{
			SrcRel:        "docs/dev/web-ui.md",
			OutRel:        "dev/web-ui.md",
			SidebarText:   "Веб-интерфейс (Web UI)",
			Link:          "/dev/web-ui",
			FallbackTitle: "Веб-интерфейс Sliding Panes Desk",
			Description:   "React 19 + Vite 6 + Tailwind v4 OKLCH (web/), скользящие листы, Поток реальности, колонка Связей с кривыми, SelectionToolbar и ADR-0013.",
		},
		{
			SrcRel:        "docs/data-model.md",
			OutRel:        "dev/data-model.md",
			SidebarText:   "Модель данных",
			Link:          "/dev/data-model",
			FallbackTitle: "Модель данных Vernier",
			Description:   "Схема PostgreSQL 17, миграции goose/v3, таблицы Почты, ревизия desk_meta.rev и курсоры.",
		},
		{
			SrcRel:        "docs/libraries.md",
			OutRel:        "dev/libraries.md",
			SidebarText:   "Библиотеки и стек",
			Link:          "/dev/libraries",
			FallbackTitle: "Библиотеки и зависимости Vernier",
			Description:   "Зависимости Go, Decision Cockpit UI, VitePress + Mermaid и встроенный гибридный RAG / BM25.",
		},
		{
			SrcRel:        "CONTRIBUTING.md",
			OutRel:        "dev/contributing.md",
			SidebarText:   "Участие в разработке",
			Link:          "/dev/contributing",
			FallbackTitle: "Руководство для разработчиков (CONTRIBUTING)",
			Description:   "Требования, быстрый старт, работа в worktree, строгий write-scope и гейты качества.",
		},
		{
			SrcRel:        "SECURITY.md",
			OutRel:        "dev/security.md",
			SidebarText:   "Политика безопасности",
			Link:          "/dev/security",
			FallbackTitle: "Политика безопасности (SECURITY)",
			Description:   "Local-first модель угроз, разделение привилегий ADR-0006, 2D IFC зоны ADR-0011 и Evaluator ADR-0008.",
		},
	}
}

func devRouteForRepoPath(resolved string) (string, bool) {
	for _, spec := range devPageSpecs() {
		if resolved == spec.SrcRel {
			return spec.Link, true
		}
	}
	return "", false
}

func buildVitePressDevSidebar() []VPSidebarItem {
	specs := devPageSpecs()
	items := make([]VPSidebarItem, 0, len(specs))
	for _, spec := range specs {
		items = append(items, VPSidebarItem{
			Text: spec.SidebarText,
			Link: spec.Link,
		})
	}
	return items
}

func writeVitePressDevPages(data *portalData) error {
	for _, spec := range devPageSpecs() {
		raw := readOptionalFile(filepath.Join(data.cfg.RootDir, filepath.FromSlash(spec.SrcRel)))
		if strings.TrimSpace(raw) == "" {
			return fmt.Errorf("missing developer doc source %s", spec.SrcRel)
		}
		md := buildVitePressDevPageMD(spec, raw, data.lctx)
		if err := writeVitePressMD(data, spec.OutRel, md); err != nil {
			return err
		}
	}
	return nil
}

func buildVitePressDevPageMD(spec devPageSpec, rawMD string, lctx LinkContext) string {
	return buildVitePressSectionPageMD(spec, "Для разработчиков", "info", rawMD, lctx)
}
