//go:build pagesgen

package pagesgen

import (
	"fmt"
	"path/filepath"
	"strings"
)

func guidePageSpecs() []devPageSpec {
	return []devPageSpec{
		{
			SrcRel:        "docs/guide/getting-started.md",
			OutRel:        "guide/getting-started.md",
			SidebarText:   "Быстрый старт",
			Link:          "/guide/getting-started",
			FallbackTitle: "Быстрый старт",
			Description:   "Установка Vernier, zero-config vrn demo, инициализация OpenSpec и первый рабочий цикл.",
		},
		{
			SrcRel:        "docs/guide/macos-app.md",
			OutRel:        "guide/macos-app.md",
			SidebarText:   "Приложение macOS (Vernier.app)",
			Link:          "/guide/macos-app",
			FallbackTitle: "Нативное приложение macOS (Vernier.app и .dmg)",
			Description:   "Единый бандл Vernier.app (Swift 6 + WKWebView) со встроенным vrn-desk, PostgreSQL 17, .dmg и быстрым macos-sync (ADR-0020).",
		},
		{
			SrcRel:        "docs/guide/sliding-desk.md",
			OutRel:        "guide/sliding-desk.md",
			SidebarText:   "Рабочий стол и 4 пространства",
			Link:          "/guide/sliding-desk",
			FallbackTitle: "Рабочий стол со скользящими листами",
			Description:   "4 пространства Vernier (Стол, Чат с Координатором, Знания, Граф), невытесняемый Якорь, правый рельс «Связи», C4 и двухлинзовый Граф (G).",
		},
		{
			SrcRel:        "docs/guide/coordinator.md",
			OutRel:        "guide/coordinator.md",
			SidebarText:   "Чат с Координатором",
			Link:          "/guide/coordinator",
			FallbackTitle: "Встроенный Координатор и Чат с Координатором",
			Description:   "MWIS-планировщик, режимы suggest / armed / paused, логи и профили CLI-агентов (codex, claude, agy) и FailFastBreaker.",
		},
		{
			SrcRel:        "docs/guide/external-signals.md",
			OutRel:        "guide/external-signals.md",
			SidebarText:   "Внешние сигналы и карантин",
			Link:          "/guide/external-signals",
			FallbackTitle: "Внешние сигналы, карантин и утверждения",
			Description:   "Приём писем коллег и чужого ИИ в карантин, действия Проверить / В план / Оспорить и маркер расхождения ≠.",
		},
		{
			SrcRel:        "docs/remote-deployment.md",
			OutRel:        "guide/remote-deployment.md",
			SidebarText:   "Удалённый сервер (Remote Mode)",
			Link:          "/guide/remote-deployment",
			FallbackTitle: "Деплой headless-сервера Vernier (Remote Mode)",
			Description:   "Запуск vrn-desk в серверном режиме с внешним PostgreSQL 17, Caddy TLS, OAuth2/OIDC (GitHub/GitLab/Gitea) и тонкими клиентами (ADR-0050..0053).",
		},
	}
}

func conceptPageSpecs() []devPageSpec {
	return []devPageSpec{
		{
			SrcRel:        "docs/concepts/overview.md",
			OutRel:        "concepts/overview.md",
			SidebarText:   "Обзор концепций",
			Link:          "/concepts/overview",
			FallbackTitle: "Обзор концепций Vernier",
			Description:   "Сквозная ментальная модель Vernier: Control Level A0–A4 (с обязательным A0), карантин внешних сигналов, RealityGraph и Sliding Desk.",
		},
		{
			SrcRel:        "docs/concepts/trust-and-claims.md",
			OutRel:        "concepts/trust-and-claims.md",
			SidebarText:   "Доверие, карантин и утверждения",
			Link:          "/concepts/trust-and-claims",
			FallbackTitle: "Граница доверия, карантин и жизненный цикл утверждений",
			Description:   "Двумерный IFC (integrity × confidentiality), происхождение сообщений, утверждения (claim) и основания (ADR-0011, ADR-0013).",
		},
		{
			SrcRel:        "docs/concepts/reality-graph.md",
			OutRel:        "concepts/reality-graph.md",
			SidebarText:   "Граф реальности (RealityGraph)",
			Link:          "/concepts/reality-graph",
			FallbackTitle: "Единый двунаправленный граф реальности",
			Description:   "Пять слоёв контекста, четыре эпистемических уровня рёбер (≠, ✓, ◇, ?), Graph Firewall и анти-хаб прунинг (ADR-0014).",
		},
		{
			SrcRel:        "docs/concepts/spatial-navigation.md",
			OutRel:        "concepts/spatial-navigation.md",
			SidebarText:   "Пространственная навигация",
			Link:          "/concepts/spatial-navigation",
			FallbackTitle: "Пространственная навигация, Sliding Desk и двухлинзовый граф",
			Description:   "Вход с любой вершины графа, невытесняемый Якорь, правый рельс «Связи» и двухлинзовый Граф (ADR-0015).",
		},
		{
			SrcRel:        "docs/concepts/coordinator-agent.md",
			OutRel:        "concepts/coordinator-agent.md",
			SidebarText:   "Агент-Координатор (Chief of Staff)",
			Link:          "/concepts/coordinator-agent",
			FallbackTitle: "Трёхконтурный Агент-Координатор (Chief of Staff)",
			Description:   "Quarantined Intake Spoke (0 тулов, Map-Reduce), Event Coalescer, Per-Turn CLI Resume, Action Cards и детерминированный MWIS (ADR-0021).",
		},
	}
}

func researchPageSpecs() []devPageSpec {
	return []devPageSpec{
		{
			SrcRel:        "docs/research/README.md",
			OutRel:        "research/index.md",
			SidebarText:   "Обзор исследований",
			Link:          "/research/",
			FallbackTitle: "Исследовательская база Vernier",
			Description:   "Сводка 6 научных и инженерных досье, обосновывающих архитектурные решения ADR-0008–ADR-0021.",
		},
		{
			SrcRel:        "docs/research/reality-graph-reflexion-and-provenance.md",
			OutRel:        "research/reality-graph-reflexion-and-provenance.md",
			SidebarText:   "Граф реальности, Reflexion и Provenance",
			Link:          "/research/reality-graph-reflexion-and-provenance",
			FallbackTitle: "Граф реальности, Reflexion-модели и провенанс",
			Description:   "Научные основания двунаправленного графа, AST Reflexion, W3C PROV и эпистемических уровней рёбер (ADR-0014).",
		},
		{
			SrcRel:        "docs/research/ego-centric-and-stratified-graph-viz.md",
			OutRel:        "research/ego-centric-and-stratified-graph-viz.md",
			SidebarText:   "Эгоцентрические и слоистые графы",
			Link:          "/research/ego-centric-and-stratified-graph-viz",
			FallbackTitle: "Эгоцентрическая и стратифицированная визуализация графов",
			Description:   "Исследования когнитивных лимитов графов, демпфирования хабов и двухлинзовой визуализации (ADR-0014, ADR-0015).",
		},
		{
			SrcRel:        "docs/research/spatial-hypertext-trails-and-sensemaking.md",
			OutRel:        "research/spatial-hypertext-trails-and-sensemaking.md",
			SidebarText:   "Пространственный гипертекст и маршруты",
			Link:          "/research/spatial-hypertext-trails-and-sensemaking",
			FallbackTitle: "Пространственный гипертекст, маршруты и sensemaking",
			Description:   "Корни Sliding Panes, невытесняемого Якоря и предотвращения дезориентации в сложных системах (ADR-0015).",
		},
		{
			SrcRel:        "docs/research/human-ai-verification-and-criteria-drift.md",
			OutRel:        "research/human-ai-verification-and-criteria-drift.md",
			SidebarText:   "Верификация Human-AI и Criteria Drift",
			Link:          "/research/human-ai-verification-and-criteria-drift",
			FallbackTitle: "Человеко-машинная верификация, калибровка доверия и criteria drift",
			Description:   "Основания риск-пропорциональных гейтов Control Level A0–A4 и борьбы с автоматизационной предвзятостью (ADR-0012, ADR-0013).",
		},
		{
			SrcRel:        "docs/research/harness-eval-memory-and-ifc-foundations.md",
			OutRel:        "research/harness-eval-memory-and-ifc-foundations.md",
			SidebarText:   "Evaluator, память и 2D IFC",
			Link:          "/research/harness-eval-memory-and-ifc-foundations",
			FallbackTitle: "Основания изолированного Evaluator, би-темпоральной памяти и 2D IFC",
			Description:   "Исследовательская база ADR-0008–ADR-0011: защита от reward hacking, context folding и информационные потоки.",
		},
		{
			SrcRel:        "docs/research/coordinator-security-and-proactive-agents.md",
			OutRel:        "research/coordinator-security-and-proactive-agents.md",
			SidebarText:   "Координатор, IFC и проактивность",
			Link:          "/research/coordinator-security-and-proactive-agents",
			FallbackTitle: "Безопасность Агента-Координатора, изоляция потоков и проактивные интерфейсы",
			Description:   "6-е научное досье (ADR-0021): CaMeL, FIDES, Design Patterns for Securing LLM Agents, Progent/IsolateGPT, Magentic-UI и Proactive Agent.",
		},
	}
}

func portalRouteForRepoPath(resolved string) (string, bool) {
	switch resolved {
	case "docs/guide", "docs/guide/README.md", "docs/guide/index.md",
		"docs/en/guide", "docs/en/guide/README.md", "docs/en/guide/index.md":
		return "/guide/getting-started", true
	case "docs/guide/cli.md", "docs/en/guide/cli.md":
		return "/guide/cli", true
	case "docs/guide/downloads.md", "docs/en/guide/downloads.md":
		return "/guide/downloads", true
	case "docs/concepts", "docs/concepts/README.md", "docs/concepts/index.md",
		"docs/en/concepts", "docs/en/concepts/README.md", "docs/en/concepts/index.md":
		return "/concepts/overview", true
	case "docs/research", "docs/research/index.md":
		return "/research/", true
	case "docs/dev", "docs/dev/README.md":
		return "/dev/", true
	}

	if route, ok := devRouteForRepoPath(resolved); ok {
		return route, true
	}

	for _, group := range [][]devPageSpec{
		enGuidePageSpecs(),
		enConceptPageSpecs(),
		guidePageSpecs(),
		conceptPageSpecs(),
		researchPageSpecs(),
	} {
		for _, spec := range group {
			if resolved == spec.SrcRel {
				return spec.Link, true
			}
		}
	}
	return "", false
}

func resolveSectionSource(rootDir, primaryRel, fallbackRel string) (string, string) {
	if raw := readOptionalFile(filepath.Join(rootDir, filepath.FromSlash(primaryRel))); strings.TrimSpace(raw) != "" {
		return primaryRel, raw
	}
	if fallbackRel != "" {
		if raw := readOptionalFile(filepath.Join(rootDir, filepath.FromSlash(fallbackRel))); strings.TrimSpace(raw) != "" {
			return fallbackRel, raw
		}
	}
	return "", ""
}

func writeVitePressGuidePages(data *portalData) error {
	enSpecs := enGuidePageSpecs()
	ruSpecs := guidePageSpecs()
	data.guideSidebar = make([]VPSidebarItem, 0, len(enSpecs)+2)

	for i, spec := range enSpecs {
		fallbackRel := ""
		if i < len(ruSpecs) {
			fallbackRel = ruSpecs[i].SrcRel
		}
		srcRel, raw := resolveSectionSource(data.cfg.RootDir, spec.SrcRel, fallbackRel)
		if raw != "" {
			resolvedSpec := spec
			resolvedSpec.SrcRel = srcRel
			md := buildVitePressSectionPageMDLocale(resolvedSpec, "Guide", "tip", "Source", "", raw, data.lctx)
			if err := writeVitePressMD(data, spec.OutRel, md); err != nil {
				return err
			}
			data.guideSidebar = append(data.guideSidebar, VPSidebarItem{
				Text: spec.SidebarText,
				Link: spec.Link,
			})
			continue
		}
		if spec.OutRel == "guide/getting-started.md" {
			if err := writeVitePressMD(data, spec.OutRel, buildVitePressGettingStartedENMD(data.stats, data.lctx)); err != nil {
				return err
			}
			data.guideSidebar = append(data.guideSidebar, VPSidebarItem{
				Text: spec.SidebarText,
				Link: spec.Link,
			})
		}
	}

	if err := writeVitePressMD(data, "guide/cli.md", buildVitePressCLIENMD(data.agentMD, data.lctx)); err != nil {
		return err
	}
	data.guideSidebar = append(data.guideSidebar, VPSidebarItem{
		Text: "CLI Reference (vrn & vrn agent)",
		Link: "/guide/cli",
	})

	if err := writeVitePressMD(data, "guide/downloads.md", buildVitePressDownloadsENMD(data.cfg.GitHubRepo, data.changelogMD, data.lctx)); err != nil {
		return err
	}
	data.guideSidebar = append(data.guideSidebar, VPSidebarItem{
		Text: "Downloads & Releases",
		Link: "/guide/downloads",
	})

	return nil
}

func writeVitePressConceptPages(data *portalData) error {
	enSpecs := enConceptPageSpecs()
	ruSpecs := conceptPageSpecs()
	data.conceptsSidebar = make([]VPSidebarItem, 0, len(enSpecs))
	for i, spec := range enSpecs {
		fallbackRel := ""
		if i < len(ruSpecs) {
			fallbackRel = ruSpecs[i].SrcRel
		}
		srcRel, raw := resolveSectionSource(data.cfg.RootDir, spec.SrcRel, fallbackRel)
		if raw == "" {
			continue
		}
		resolvedSpec := spec
		resolvedSpec.SrcRel = srcRel
		md := buildVitePressSectionPageMDLocale(resolvedSpec, "Concepts", "info", "Source", "", raw, data.lctx)
		if err := writeVitePressMD(data, spec.OutRel, md); err != nil {
			return err
		}
		data.conceptsSidebar = append(data.conceptsSidebar, VPSidebarItem{
			Text: spec.SidebarText,
			Link: spec.Link,
		})
	}
	return nil
}

func writeVitePressResearchPages(data *portalData) error {
	specs := researchPageSpecs()
	data.researchSidebar = make([]VPSidebarItem, 0, len(specs))
	for _, spec := range specs {
		raw := readOptionalFile(filepath.Join(data.cfg.RootDir, filepath.FromSlash(spec.SrcRel)))
		if strings.TrimSpace(raw) == "" {
			continue
		}
		md := buildVitePressSectionPageMD(spec, "Исследования", "info", raw, data.lctx)
		if err := writeVitePressMD(data, spec.OutRel, md); err != nil {
			return err
		}
		data.researchSidebar = append(data.researchSidebar, VPSidebarItem{
			Text: spec.SidebarText,
			Link: spec.Link,
		})
	}
	return nil
}

func buildVitePressSectionPageMD(spec devPageSpec, badgeLabel, badgeType, rawMD string, lctx LinkContext) string {
	return buildVitePressSectionPageMDLocale(spec, badgeLabel, badgeType, "Исходник", "", rawMD, lctx)
}

func buildVitePressSectionPageMDLocale(spec devPageSpec, badgeLabel, badgeType, sourceWord, localePrefix, rawMD string, lctx LinkContext) string {
	fmTitle, fmDesc, contentNoFM := stripOptionalDocFrontmatter(rawMD)
	title := extractFirstHeading(contentNoFM)
	if title == "" {
		title = fmTitle
	}
	if title == "" {
		title = spec.FallbackTitle
	}
	body := stripFirstH1(contentNoFM)
	desc := fmDesc
	if desc == "" {
		desc = spec.Description
	}
	if desc == "" {
		desc = truncateText(extractFirstParagraph(body), 180)
	}
	blobURL := fmt.Sprintf("https://github.com/%s/blob/main/%s", lctx.GitHubRepo, spec.SrcRel)

	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("title: " + yamlQuote(title) + "\n")
	b.WriteString("description: " + yamlQuote(desc) + "\n")
	b.WriteString("---\n\n")
	b.WriteString("# " + title + "\n\n")
	linkText := fmt.Sprintf("%s `%s` on GitHub", sourceWord, spec.SrcRel)
	if sourceWord == "Исходник" {
		linkText = fmt.Sprintf("Исходник `%s` на GitHub", spec.SrcRel)
	}
	b.WriteString(fmt.Sprintf("<Badge type=%q text=%q /> · [%s](%s)\n\n", badgeType, badgeLabel, linkText, blobURL))
	b.WriteString(rewriteMarkdownForVitePressLocale(body, spec.SrcRel, localePrefix, lctx))
	b.WriteString("\n")
	return b.String()
}
