//go:build pagesgen

package pagesgen

import (
	"fmt"
	"regexp"
	"strings"
)

func ruPlural(n int, one, few, many string) string {
	mod100 := n % 100
	if mod100 >= 11 && mod100 <= 14 {
		return fmt.Sprintf("%d %s", n, many)
	}
	switch n % 10 {
	case 1:
		return fmt.Sprintf("%d %s", n, one)
	case 2, 3, 4:
		return fmt.Sprintf("%d %s", n, few)
	default:
		return fmt.Sprintf("%d %s", n, many)
	}
}

func hasADRInContext(lctx LinkContext, id string) bool {
	for _, mapped := range lctx.ADRByFile {
		if mapped == id {
			return true
		}
	}
	return false
}

func buildVitePressHomeMD(arch archManifest, stats Stats, lctx LinkContext) string {
	repoURL := "https://github.com/" + lctx.GitHubRepo
	releasesURL := repoURL + "/releases"
	dossierCount := len(researchPageSpecs()) - 1

	var b strings.Builder
	writeVitePressHomeFrontmatter(&b, arch, stats, dossierCount, releasesURL)

	b.WriteString("## Четыре пространства Vernier\n\n")
	b.WriteString("На Столе вы принимаете решения, в Чате с Координатором управляете агентами, в Знаниях изучаете проект, а в Графе проверяете связи между задачами и кодом.\n\n")
	b.WriteString("<div class=\"vrn-concept-grid vrn-spaces-grid\">\n")
	b.WriteString("  <div class=\"vrn-concept-card tone-stream\">\n")
	b.WriteString("    <span class=\"vrn-concept-eyebrow\">01 · Стол (Sliding Desk)</span>\n")
	b.WriteString("    <div class=\"vrn-concept-title\">Поток решений, Якорь и сигнал <span class=\"vrn-pill vrn-pill-danger\">≠</span></div>\n")
	b.WriteString("    <p class=\"vrn-concept-body\"><strong>Ждут решения</strong> (A1–A4), <strong>Внешние сигналы</strong> в карантине (<code>ADR-0013</code>) и <strong>Недавно в main</strong>. Скользящие листы с невытесняемым Якорем (<code>ADR-0015</code>) и действиями <strong>Проверить / В план / Оспорить</strong>.</p>\n")
	b.WriteString("  </div>\n")
	b.WriteString("  <div class=\"vrn-concept-card tone-hq\">\n")
	b.WriteString("    <span class=\"vrn-concept-eyebrow\">02 · Чат с Координатором</span>\n")
	b.WriteString("    <div class=\"vrn-concept-title\">MWIS-волны и 3-контурный Chief of Staff</div>\n")
	b.WriteString("    <p class=\"vrn-concept-body\">Режимы <code>suggest / armed / paused</code>, изолированные CLI-воркеры (<code>codex</code>, <code>claude</code>, <code>agy</code>), <strong>Quarantined Intake Spoke</strong> (<code>0 тулов</code>) и редактируемые <strong>Action Cards</strong> (<code>ADR-0021</code>).</p>\n")
	b.WriteString("  </div>\n")
	b.WriteString("  <div class=\"vrn-concept-card tone-panes\">\n")
	b.WriteString("    <span class=\"vrn-concept-eyebrow\">03 · Знания (OpenSpec · ADR · C4)</span>\n")
	b.WriteString("    <div class=\"vrn-concept-title\">Живой контракт вместо забытой вики</div>\n")
	b.WriteString(fmt.Sprintf("    <p class=\"vrn-concept-body\">Версионированные спецификации (%s), реестр <code>ADR-0001..ADR-%04d</code>, интерактивная карта C4 (%s), гибридный поиск и зоны контекста.</p>\n",
		ruPlural(stats.SpecCount, "спецификация", "спецификации", "спецификаций"),
		stats.ADRCount,
		ruPlural(stats.ComponentCount, "компонент", "компонента", "компонентов")))
	b.WriteString("  </div>\n")
	b.WriteString("  <div class=\"vrn-concept-card tone-truth\">\n")
	b.WriteString("    <span class=\"vrn-concept-eyebrow\">04 · Граф (RealityGraph)</span>\n")
	b.WriteString("    <div class=\"vrn-concept-title\">Пять слоёв и две линзы по <code>G</code> / <code>V</code></div>\n")
	b.WriteString("    <p class=\"vrn-concept-body\">Двунаправленный граф (<code>ADR-0014</code>) с 4 эпистемическими уровнями (<code>≠</code>, <code>✓</code>, <code>◇</code>, <code>?</code>), радаром коллизий <code>concurrent_touch</code> (<code>ADR-0016</code>) и переключением «Горизонт стола | Карта слоёв».</p>\n")
	b.WriteString("  </div>\n")
	b.WriteString("</div>\n\n")

	b.WriteString("## Первый запуск\n\n")
	b.WriteString("Установите [CLI и локальный сервер](/ru/guide/downloads) или соберите [Vernier.app для macOS](/ru/guide/macos-app). Чтобы попробовать работу с задачами и диффами в отдельном учебном репозитории, запустите демо.\n\n")
	b.WriteString("```sh\nvrn demo --open\n```\n\n")
	b.WriteString("В [пошаговом руководстве](/ru/guide/getting-started) вы пройдёте путь от первой задачи до проверки результата.\n\n")

	b.WriteString("## Control Level и гейты участия A0–A4\n\n")
	b.WriteString("Обязательные проверки A0 всегда выполняются автоматически, а шкала Control Level A0–A4 определяет, какие решения выносятся в локальный Стол `vrn-desk` ([ADR-0012](/adr/ADR-0012)).\n\n")
	b.WriteString("| Уровень | Действие | Граница ответственности |\n")
	b.WriteString("| :--- | :--- | :--- |\n")
	b.WriteString("| **A0** | Обязательные автопроверки Git и кода | Детерминированные проверки `tree_sha`, области записи, секретов, OpenSpec, `Reflexion` и AST-guard без участия человека. |\n")
	b.WriteString("| **A1** | Уточнение контекста | Короткий вопрос с вариантами в треде или подтверждение неоднозначной привязки внешнего сигнала. |\n")
	b.WriteString("| **A2** | План и приёмка результата | Утверждение OpenSpec-плана, границ записи и независимая приёмка отдельных частей результата с доказательствами. |\n")
	b.WriteString("| **A3** | Критическое изменение | Отдельное письмо на изменение контракта, критерия или временный waiver с обязательной альтернативой (`foil`). |\n")
	b.WriteString("| **A4** | Локальное слияние в ветку | Личное подтверждение разработчиком fast-forward или бесконтактного 3-way `git merge-tree` в целевую ветку. |\n\n")

	adrHighlight := fmt.Sprintf("`ADR-0001..ADR-%04d`", stats.ADRCount)
	if hasADRInContext(lctx, "ADR-0020") && hasADRInContext(lctx, "ADR-0021") {
		adrHighlight += ", включая [ADR-0020](/adr/ADR-0020) и [ADR-0021](/adr/ADR-0021)"
	}

	b.WriteString("[Граф связей (ADR-0014)](/adr/ADR-0014) и [навигация по столу (ADR-0015)](/adr/ADR-0015)\n\n## Живые показатели репозитория\n\n")
	b.WriteString("Страницы портала синхронизируются напрямую из `openspec/` и `docs/` при каждой сборке.\n\n")
	b.WriteString("| Раздел | Актуальный срез | Переход |\n")
	b.WriteString("| :--- | :--- | :--- |\n")
	b.WriteString("| **Руководство** | Быстрый старт, `Vernier.app` (.dmg), 4 пространства Sliding Desk, Чат с Координатором, внешние сигналы, CLI и Releases | [Открыть руководство](/ru/guide/getting-started) |\n")
	b.WriteString("| **Концепции** | Ментальная модель, доверие/утверждения, RealityGraph, пространственная навигация и 3-контурный Chief of Staff | [Открыть концепции](/ru/concepts/overview) |\n")
	b.WriteString(fmt.Sprintf("| **Исследования** | %s (CaMeL, FIDES, Progent, Magentic-UI, Proactive Agent, Reflexion, IFC, HCI) | [Открыть исследования](/research/) |\n",
		ruPlural(dossierCount, "научное досье", "научных досье", "научных досье")))
	b.WriteString(fmt.Sprintf("| **Архитектура C4** | %s · %s · %s · %s код → тест | [Открыть карту C4](/architecture/) |\n",
		ruPlural(stats.ContainerCount, "контейнер", "контейнера", "контейнеров"),
		ruPlural(stats.ComponentCount, "компонент", "компонента", "компонентов"),
		ruPlural(stats.RelationCount, "связь", "связи", "связей"),
		ruPlural(stats.TraceCount, "трасса", "трассы", "трасс")))
	b.WriteString(fmt.Sprintf("| **Спецификации OpenSpec** | %s · %s · %s | [Каталог OpenSpec](/specs/) |\n",
		ruPlural(stats.SpecCount, "спецификация", "спецификации", "спецификаций"),
		ruPlural(stats.RequirementCount, "требование", "требования", "требований"),
		ruPlural(stats.ScenarioCount, "сценарий", "сценария", "сценариев")))
	b.WriteString(fmt.Sprintf("| **Реестр ADR** | %s (%d accepted · %d proposed): %s | [Все решения ADR](/adr/) |\n",
		ruPlural(stats.ADRCount, "решение", "решения", "решений"),
		stats.AcceptedADRCount, stats.ProposedADRCount, adrHighlight))
	b.WriteString("| **Справка CLI** | Операторский `vrn`, непривилегированный `vrn agent` и нативные хуки `vrn hook` | [Справка CLI](/ru/guide/cli) |\n")
	b.WriteString("| **Для разработчиков** | Карта кода, HTTP/SSE/Coordinator/MCP API, хуки, проверки A4, Web UI, модель данных (`sqlc`) | [Раздел «Разработка»](/dev/) |\n")

	return b.String()
}

func writeVitePressHomeFrontmatter(b *strings.Builder, arch archManifest, stats Stats, dossierCount int, releasesURL string) {
	b.WriteString("---\n")
	b.WriteString("layout: home\n")
	b.WriteString("title: Vernier\n")
	b.WriteString("titleTemplate: 4 пространства · Чат с Координатором · Vernier.app · SDD Harness\n")
	b.WriteString("hero:\n")
	b.WriteString("  name: Vernier\n")
	b.WriteString("  text: Рабочий стол для разработки с ИИ-агентами\n")
	b.WriteString("  tagline: Согласуйте план, выделите агентам отдельные рабочие копии Git и проверьте изменения вместе с результатами тестов до слияния.\n")
	b.WriteString("  actions:\n")
	b.WriteString("    - theme: brand\n")
	b.WriteString("      text: Быстрый старт\n")
	b.WriteString("      link: /ru/guide/getting-started\n")
	b.WriteString("    - theme: alt\n")
	b.WriteString("      text: Установка\n")
	b.WriteString("      link: /ru/guide/downloads\n")
	b.WriteString("    - theme: alt\n")
	b.WriteString("      text: GitHub Releases\n")
	b.WriteString("      link: " + yamlQuote(releasesURL) + "\n")
	b.WriteString("features:\n")
	features := []struct{ Title, Details, Link string }{
		{"Стол и задачи", "Сравните план с диффом и откройте результаты проверок прямо из карточки задачи.", "/ru/guide/sliding-desk"},
		{"Приложение macOS", "Соберите Vernier.app со встроенным сервером и PostgreSQL 17. Открывайте проекты из меню приложения.", "/ru/guide/macos-app"},
		{"Чат с Координатором", "Выберите профиль агента, проверьте предложенные действия и следите за параллельными запусками.", "/ru/guide/coordinator"},
		{"Граф связей", "Проследите путь от задачи до кода и узнайте, где пересекаются изменения разных агентов.", "/ru/concepts/reality-graph"},
		{"Исследования", fmt.Sprintf("Изучите основания проектных решений в подборке из %d исследовательских досье.", dossierCount), "/research/"},
		{fmt.Sprintf("Архитектура и %d ADR", stats.ADRCount), fmt.Sprintf("Узнайте, как устроена система %s и почему её компоненты разделены именно так.", arch.System.Name), "/adr/"},
	}
	for _, f := range features {
		b.WriteString("  - title: " + yamlQuote(f.Title) + "\n")
		b.WriteString("    details: " + yamlQuote(f.Details) + "\n")
		b.WriteString("    link: " + yamlQuote(f.Link) + "\n")
	}
	b.WriteString("---\n\n")
}

func buildVitePressGettingStartedMD(stats Stats, lctx LinkContext) string {

	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("title: Быстрый старт\n")
	b.WriteString("description: Установка Vernier, инициализация OpenSpec, диагностика окружения и первый рабочий цикл.\n")
	b.WriteString("---\n\n")
	b.WriteString("# Быстрый старт\n\n")
	b.WriteString("**Vernier** — локальный Spec-Driven Development (SDD) harness для агентной разработки. Он объединяет единый CLI (`vrn` / `vrn agent`), локальный сервер и PostgreSQL 17 (`vrn-desk`) и встроенный веб-интерфейс Decision Cockpit.\n\n")

	b.WriteString("## Требования\n\n")
	b.WriteString("- **Git** (рекомендуется 2.38+ для бесконтактного 3-way `git merge-tree`).\n")
	b.WriteString("- **PostgreSQL 17** с доступными в `PATH` утилитами `pg_config`, `initdb` и `pg_ctl`.\n")
	b.WriteString("- **Go 1.26+** — требуется только при сборке из исходников.\n\n")

	b.WriteString("## 1. Установка бинарников\n\n")
	b.WriteString("Для сборки из исходников или скачивания конкретных бинарников откройте [Загрузки и установка](/ru/guide/downloads).\n\n")

	b.WriteString("## 2. Первичная настройка окружения и проекта\n\n")
	b.WriteString("```sh\n")
	b.WriteString("# 1. Настроить навыки agy/codex, правила vrn.rules и бинарники в ~/.local/bin\n")
	b.WriteString("vrn setup\n\n")
	b.WriteString("# 2. Инициализировать OpenSpec и 5-событийные хуки в вашем репозитории\n")
	b.WriteString("cd /path/to/your-repo\n")
	b.WriteString("vrn init\n\n")
	b.WriteString("# 3. Проверить готовность PostgreSQL 17, Git, хуков и vrn-desk\n")
	b.WriteString("vrn doctor\n")
	b.WriteString("```\n\n")

	b.WriteString("## 3. Запуск локального рабочего стола (`vrn-desk`)\n\n")
	b.WriteString("```sh\n")
	b.WriteString("vrn desk start\n")
	b.WriteString("vrn open inbox\n")
	b.WriteString("```\n\n")
	b.WriteString("Локальный сервер `vrn-desk` по умолчанию слушает `http://127.0.0.1:8791/` и выдаёт браузеру оператора защищённую локальную сессию `ctx_operator_session` ([ADR-0013](/adr/ADR-0013)).\n\n")
	b.WriteString("Интерфейс построен как **рабочий стол со скользящими листами** без боковой панели:\n")
	b.WriteString("- **Поток** (первый лист) разделяет задачи на контуры **Ждут решения** (A1–A4), **Внешние сигналы** (письма/чаты в карантине) и **Недавно в main**.\n")
	b.WriteString("- Клик по задаче открывает её лист справа, а колонка **Связи** с живыми кривыми позволяет раскрывать рядом **Дифф**, **План**, **ADR** и **OpenSpec**.\n")
	b.WriteString("- Выделение любого фрагмента письма открывает панель действий **Проверить / В план / Оспорить**, а верхняя плавающая капсула быстро переключает **Обзор**, **Сегодня**, **Знания** и **Граф C4**.\n\n")

	b.WriteString("## 4. Рабочий цикл агента и оператора\n\n")
	b.WriteString("| Этап | Исполнитель | Команда / действие |\n")
	b.WriteString("| :--- | :--- | :--- |\n")
	b.WriteString("| **1. Контекст и сводка** | Агент | `vrn agent brief`, `vrn agent next VRN-N`, `vrn agent context VRN-N` |\n")
	b.WriteString("| **2. Согласование плана (A2)** | Агент → Оператор | `vrn agent plan VRN-N -rev R -change <slug> -row ... -path ...` → утверждение в Почте |\n")
	b.WriteString("| **3. Запуск и границы записи** | Агент | `vrn agent start`, перед каждой правкой `vrn agent check-write` |\n")
	b.WriteString("| **4. Независимая проверка (A0)** | Агент | `vrn agent spec validate`, `vrn agent arch check`, `vrn agent test-guard`, `vrn agent evaluate` |\n")
	b.WriteString("| **5. Предъявление и приёмка (A2)** | Агент → Оператор | `vrn agent submit ... -sha <HEAD>` → приёмка частей в Почте |\n")
	b.WriteString("| **6. Локальное слияние (A4)** | Оператор | Fast-forward или бесконтактный 3-way `git merge-tree` из Почты |\n\n")

	b.WriteString("## Что изучить дальше\n\n")
	b.WriteString(fmt.Sprintf("- [Архитектура C4](/architecture/) — %s, %s и %s.\n",
		ruPlural(stats.ContainerCount, "контейнер", "контейнера", "контейнеров"),
		ruPlural(stats.ComponentCount, "компонент", "компонента", "компонентов"),
		ruPlural(stats.TraceCount, "проверяемая трасса", "проверяемые трассы", "проверяемых трасс")))
	b.WriteString(fmt.Sprintf("- [Спецификации OpenSpec](/specs/) — %s с требованиями и сценариями.\n",
		ruPlural(stats.SpecCount, "базовая спецификация", "базовые спецификации", "базовых спецификаций")))
	b.WriteString(fmt.Sprintf("- [Реестр ADR](/adr/) — все %s (%d accepted, %d proposed), включая [ADR-0013](/adr/ADR-0013), [ADR-0014](/adr/ADR-0014) и [ADR-0015](/adr/ADR-0015).\n",
		ruPlural(stats.ADRCount, "архитектурное решение", "архитектурных решения", "архитектурных решений"),
		stats.AcceptedADRCount, stats.ProposedADRCount))
	b.WriteString("- [Справка CLI](/ru/guide/cli) — полный справочник операторских команд `vrn` и JSON-интерфейса `vrn agent`.\n")

	return b.String()
}

func buildVitePressCLIMD(agentMD string, lctx LinkContext) string {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("title: Справка CLI (vrn и vrn agent)\n")
	b.WriteString("description: Операторские команды vrn и непривилегированный неинтерактивный JSON-интерфейс ИИ-агента vrn agent.\n")
	b.WriteString("---\n\n")
	b.WriteString("# Справка CLI: `vrn` и `vrn agent`\n\n")
	b.WriteString("Операторские команды (верхний уровень `vrn`) строго отделены от непривилегированного неинтерактивного JSON-интерфейса ИИ-агентов (`vrn agent`) согласно [ADR-0006](/adr/ADR-0006).\n\n")

	b.WriteString("## Операторские команды `vrn`\n\n")
	b.WriteString("| Команда | Назначение |\n")
	b.WriteString("| :--- | :--- |\n")
	opCmds := [][2]string{
		{"vrn setup", "Настроить навыки agy/codex, правила vrn.rules и локальные бинарники"},
		{"vrn init", "Инициализировать OpenSpec и 5-событийные хуки безопасности в текущем репозитории"},
		{"vrn doctor", "Проверить PostgreSQL 17, Git, хуки, правила и состояние vrn-desk (`-brownfield` / `-garden`)"},
		{"vrn status", "Показать краткую сводку Почты, ожидающих решений A1–A4 и слияний"},
		{"vrn open [section]", "Открыть раздел Почты Vernier (`inbox`, `day`, `tasks`, `proposals`, `knowledge`, `threads`)"},
		{"vrn desk start|status", "Управление локальным сервером `vrn-desk`"},
		{"vrn close VRN-N ...", "Операторское закрытие задач (`-status cancelled|superseded`, `-by`, `-reason`)"},
		{"vrn backup create|verify|restore|prune", "Резервное копирование и восстановление PostgreSQL с проверкой контрольных сумм"},
		{"vrn worktree audit|prune", "Аудит и безопасная очистка рабочих деревьев Git под блокировкой `flock`"},
		{"vrn agent <cmd>", "Непривилегированный JSON-интерфейс ИИ-агента (`brief`, `next`, `inbox`, `plan`, `submit`, `evaluate`, `spec validate`, `arch check`)"},
	}
	for _, row := range opCmds {
		b.WriteString(fmt.Sprintf("| `%s` | %s |\n", row[0], row[1]))
	}
	b.WriteString("\n")

	if strings.TrimSpace(agentMD) != "" {
		b.WriteString("## Рабочий цикл `vrn agent` (`docs/agent.md`)\n\n")
		b.WriteString(rewriteMarkdownForVitePressLocale(stripFirstH1(agentMD), "docs/agent.md", "/ru", lctx))
		b.WriteString("\n")
	}

	return b.String()
}

// The DMG filename contains the tag, so both files need a versioned release URL.
var releaseHeading = regexp.MustCompile(`(?m)^## \[(v[0-9]+\.[0-9]+\.[0-9]+)\](?: - [0-9]{4}-[0-9]{2}-[0-9]{2})?[ \t\r]*$`)

func macOSDownload(releasesURL, changelogMD string) (name, url string) {
	match := releaseHeading.FindStringSubmatch(changelogMD)
	if match == nil {
		return "", ""
	}
	tag := match[1]
	name = "Vernier-" + tag + "-arm64.dmg"
	return name, releasesURL + "/download/" + tag + "/" + name
}

func buildVitePressDownloadsMD(repo, changelogMD string, lctx LinkContext) string {
	repoURL := "https://github.com/" + repo
	base := repoURL + "/releases/latest/download"
	releasesURL := repoURL + "/releases"

	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("title: Загрузки и установка\n")
	b.WriteString("description: Релизные бинарники vrn и vrn-desk, проверка SHA-256, установка на macOS/Linux и сборка из исходников.\n")
	b.WriteString("---\n\n")
	b.WriteString("# Загрузки и установка Vernier\n\n")
	b.WriteString(fmt.Sprintf("Релизные бинарники `vrn` и `vrn-desk` публикуются в [GitHub Releases](%s) вместе с контрольными суммами `checksums.txt` и установочными скриптами.\n\n", releasesURL))

	if name, url := macOSDownload(releasesURL, changelogMD); name != "" {
		b.WriteString("## Vernier для macOS (Apple Silicon)\n\n")
		fmt.Fprintf(&b, "Скачайте [%s](%s) и [файл SHA-256](%s.sha256) в одну папку.\n\n", name, url, url)
		fmt.Fprintf(&b, "В терминале перейдите в эту папку и выполните `shasum -a 256 -c %s.sha256`. Если увидите `OK`, [установите приложение](/ru/guide/macos-app).\n\n", name)
	}

	b.WriteString("## Установка CLI и сервера Desk {#установка}\n\n")
	b.WriteString("Скачайте установщик, проверьте его содержимое и только затем запустите. Для Windows используйте скрипт при наличии обоих файлов `.exe` для вашей архитектуры.\n\n")
	b.WriteString("::: code-group\n\n")
	b.WriteString("```sh [macOS / Linux (install.sh)]\n")
	fmt.Fprintf(&b, "curl -fsSLO %s/install.sh\nless ./install.sh\nsh ./install.sh\nexport PATH=\"$HOME/.local/bin:$PATH\"\nvrn setup\n", base)
	b.WriteString("```\n\n")
	b.WriteString("```powershell [Windows PowerShell (install.ps1)]\n")
	fmt.Fprintf(&b, "Invoke-WebRequest %s/install.ps1 -OutFile install.ps1\nGet-Content ./install.ps1\n./install.ps1\n", base)
	b.WriteString("```\n\n")
	b.WriteString("```sh [Из исходников (Go)]\n")
	b.WriteString(fmt.Sprintf("git clone %s.git\n", repoURL))
	b.WriteString("cd vernier\n")
	b.WriteString("make build\n")
	b.WriteString("./bin/vrn setup --install-bin\n")
	b.WriteString("```\n\n")
	b.WriteString(":::\n\n")

	b.WriteString("### Загрузка через GitHub CLI\n\n")
	b.WriteString("Войдите в GitHub CLI через `gh auth login`. В пустом каталоге скачайте оба бинарника, установщик и суммы из одного выпуска. В примере для macOS на Apple Silicon замените `darwin-arm64` на пару для своей платформы из таблицы ниже.\n\n")
	b.WriteString("```sh\n")
	fmt.Fprintf(&b, "gh release download --repo %s -p '*-darwin-arm64' -p checksums.txt -p install.sh\n", repo)
	b.WriteString("less ./install.sh\nVRN_BASE_URL=\"file://$PWD\" sh ./install.sh\n```\n\n")
	b.WriteString("Установщик проверит SHA-256 каждого бинарника по `checksums.txt` перед копированием в `~/.local/bin`. Добавьте этот каталог в `PATH`. Для Windows скачайте обе программы при наличии в выпуске и сверьте `Get-FileHash -Algorithm SHA256` с тем же манифестом.\n\n")

	b.WriteString("## Бинарники по платформам\n\n")
	b.WriteString("Ссылки ведут на последний опубликованный выпуск. Фактический набор файлов указан в разделе Assets на GitHub.\n\n")
	b.WriteString("| Платформа | Архитектура | CLI (`vrn`) | Сервер Desk (`vrn-desk`) |\n")
	b.WriteString("| :--- | :--- | :--- | :--- |\n")

	published := []struct{ Label, OS, Arch string }{
		{"macOS (Apple Silicon)", "darwin", "arm64"},
		{"macOS (Intel)", "darwin", "amd64"},
		{"Linux (x86_64)", "linux", "amd64"},
		{"Linux (ARM64)", "linux", "arm64"},
	}
	for _, p := range published {
		ctxAsset := fmt.Sprintf("vrn-%s-%s", p.OS, p.Arch)
		deskAsset := fmt.Sprintf("vrn-desk-%s-%s", p.OS, p.Arch)
		b.WriteString(fmt.Sprintf("| %s | `%s/%s` | [`%s`](%s/%s) | [`%s`](%s/%s) |\n",
			p.Label, p.OS, p.Arch, ctxAsset, base, ctxAsset, deskAsset, base, deskAsset))
	}
	b.WriteString("| Windows (x86_64) | `windows/amd64` | При наличии в выпуске | При наличии в выпуске |\n")
	b.WriteString("| Windows (ARM64) | `windows/arm64` | При наличии в выпуске | При наличии в выпуске |\n\n")

	b.WriteString(fmt.Sprintf("Дополнительные файлы релиза: [`checksums.txt`](%s/checksums.txt) · [`install.sh`](%s/install.sh) · [`install.ps1`](%s/install.ps1).\n\n",
		base, base, base))

	b.WriteString("Для сборки нативного приложения macOS **`Vernier.app`** и установочного образа `.dmg` со встроенным PostgreSQL 17 выполните `make macos-dmg` (см. [Нативное приложение macOS](/ru/guide/macos-app)).\n\n")
	b.WriteString("## Первые шаги после установки\n\n")
	b.WriteString("Откройте учебный стол командой `vrn demo --open`. Для настройки проекта следуйте [руководству](/ru/guide/getting-started). Все команды собраны в [справке CLI](/ru/guide/cli).\n\n")

	if strings.TrimSpace(changelogMD) != "" {
		b.WriteString("## История изменений (CHANGELOG)\n\n")
		b.WriteString(rewriteMarkdownForVitePressLocale(stripFirstH1(changelogMD), "CHANGELOG.md", "/ru", lctx))
		b.WriteString("\n")
	}

	return b.String()
}

func buildVitePressArchitectureMD(arch archManifest, adrs []adrDoc, c4MD string, lctx LinkContext) string {
	containerNames := make(map[string]string, len(arch.Containers))
	for _, c := range arch.Containers {
		containerNames[c.ID] = c.Name
	}
	adrsByComp := make(map[string][]adrDoc)
	for _, a := range adrs {
		for _, cid := range a.AffectsC4 {
			adrsByComp[cid] = append(adrsByComp[cid], a)
		}
	}

	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("title: Архитектура C4\n")
	b.WriteString(fmt.Sprintf("description: Диаграмма C4 Mermaid, %s, %s, связи и трассы кода к тестам из openspec/architecture.yaml.\n",
		ruPlural(len(arch.Containers), "контейнер", "контейнера", "контейнеров"),
		ruPlural(len(arch.Components), "компонент", "компонента", "компонентов")))
	b.WriteString("---\n\n")
	b.WriteString(fmt.Sprintf("# Архитектура C4 — %s\n\n", arch.System.Name))
	b.WriteString(fmt.Sprintf("Живой снимок манифеста `openspec/architecture.yaml`: **%s**, **%s**, **%s** и **%s** код → тест.\n\n",
		ruPlural(len(arch.Containers), "контейнер", "контейнера", "контейнеров"),
		ruPlural(len(arch.Components), "компонент", "компонента", "компонентов"),
		ruPlural(len(arch.Relations), "связь", "связи", "связей"),
		ruPlural(len(arch.Traces), "проверяемая трасса", "проверяемые трассы", "проверяемых трасс")))

	b.WriteString("## Диаграмма C4 (контейнеры, компоненты и связи)\n\n")
	b.WriteString("```mermaid\n")
	b.WriteString(buildMermaidC4Diagram(arch))
	b.WriteString("```\n\n")

	b.WriteString(fmt.Sprintf("## C3: Компоненты (%d)\n\n", len(arch.Components)))
	b.WriteString("| Компонент | Контейнер | Пути в коде | Возможности OpenSpec | ADR |\n")
	b.WriteString("| :--- | :--- | :--- | :--- | :--- |\n")
	for _, comp := range arch.Components {
		cname := containerNames[comp.Container]
		if cname == "" {
			cname = comp.Container
		}
		var codeLinks []string
		for _, cp := range comp.Code {
			blob := fmt.Sprintf("https://github.com/%s/blob/main/%s", lctx.GitHubRepo, cp)
			codeLinks = append(codeLinks, fmt.Sprintf("[`%s`](%s)", cp, blob))
		}
		var capLinks []string
		for _, capName := range comp.Capabilities {
			if lctx.SpecSet[capName] {
				capLinks = append(capLinks, fmt.Sprintf("[`%s`](/specs/%s)", capName, capName))
			} else {
				capLinks = append(capLinks, fmt.Sprintf("`%s`", capName))
			}
		}
		var adrLinks []string
		for _, a := range adrsByComp[comp.ID] {
			adrLinks = append(adrLinks, fmt.Sprintf("[%s](/adr/%s)", a.ID, a.ID))
		}
		b.WriteString(fmt.Sprintf("| **`%s`**<br/>%s | `%s`<br/>%s | %s | %s | %s |\n",
			comp.ID, escapeMDTableCell(comp.Name),
			comp.Container, escapeMDTableCell(cname),
			strings.Join(codeLinks, ", "),
			strings.Join(capLinks, ", "),
			strings.Join(adrLinks, ", ")))
	}
	b.WriteString("\n")

	b.WriteString(fmt.Sprintf("## Связи между элементами (%d)\n\n", len(arch.Relations)))
	b.WriteString("| Откуда | Куда | Назначение связи |\n")
	b.WriteString("| :--- | :--- | :--- |\n")
	for _, r := range arch.Relations {
		b.WriteString(fmt.Sprintf("| `%s` | `%s` | %s |\n", r.From, r.To, escapeMDTableCell(r.Label)))
	}
	b.WriteString("\n")

	b.WriteString(fmt.Sprintf("## C4: Трассы кода к тестам (%d)\n\n", len(arch.Traces)))
	b.WriteString("| Компонент | Файл | Символ | Тест |\n")
	b.WriteString("| :--- | :--- | :--- | :--- |\n")
	for _, tr := range arch.Traces {
		fileBlob := fmt.Sprintf("https://github.com/%s/blob/main/%s", lctx.GitHubRepo, tr.File)
		b.WriteString(fmt.Sprintf("| `%s` | [`%s`](%s) | `%s` | `%s` |\n",
			tr.Component, tr.File, fileBlob, tr.Symbol, tr.Test))
	}
	b.WriteString("\n")

	if strings.TrimSpace(c4MD) != "" {
		b.WriteString("## Как Vernier понимает изменение (`docs/c4.md`)\n\n")
		b.WriteString(rewriteMarkdownForVitePress(stripFirstH1(c4MD), "docs/c4.md", lctx))
		b.WriteString("\n")
	}

	return b.String()
}

func mermaidSafeID(prefix, raw string) string {
	var b strings.Builder
	b.WriteString(prefix)
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func mermaidSafeLabel(s string) string {
	s = strings.ReplaceAll(s, `"`, `'`)
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return strings.TrimSpace(s)
}

func buildMermaidC4Diagram(arch archManifest) string {
	var b strings.Builder
	b.WriteString("flowchart LR\n")

	containerIDs := make(map[string]bool, len(arch.Containers))
	compContainer := make(map[string]string, len(arch.Components))
	nodeRef := make(map[string]string)

	for _, c := range arch.Containers {
		containerIDs[c.ID] = true
		nodeRef[c.ID] = mermaidSafeID("sg_", c.ID)
	}
	for _, p := range arch.People {
		nodeRef[p.ID] = mermaidSafeID("p_", p.ID)
	}
	for _, e := range arch.External {
		nodeRef[e.ID] = mermaidSafeID("ext_", e.ID)
	}
	for _, comp := range arch.Components {
		compContainer[comp.ID] = comp.Container
		nodeRef[comp.ID] = mermaidSafeID("c_", comp.ID)
	}

	if len(arch.People) > 0 {
		b.WriteString("  subgraph sg_people[\"Участники\"]\n")
		b.WriteString("    direction TB\n")
		for _, p := range arch.People {
			b.WriteString(fmt.Sprintf("    %s[\"%s · %s\"]\n",
				nodeRef[p.ID], mermaidSafeLabel(p.ID), mermaidSafeLabel(p.Name)))
		}
		b.WriteString("  end\n")
	}

	for _, c := range arch.Containers {
		sgID := mermaidSafeID("sg_", c.ID)
		b.WriteString(fmt.Sprintf("  subgraph %s[\"%s · %s\"]\n",
			sgID, mermaidSafeLabel(c.ID), mermaidSafeLabel(c.Name)))
		b.WriteString("    direction TB\n")
		for _, comp := range arch.Components {
			if comp.Container != c.ID {
				continue
			}
			b.WriteString(fmt.Sprintf("    %s[\"%s\"]\n",
				nodeRef[comp.ID], mermaidSafeLabel(comp.ID)))
		}
		b.WriteString("  end\n")
	}

	if len(arch.External) > 0 {
		b.WriteString("  subgraph sg_external[\"Внешние системы\"]\n")
		b.WriteString("    direction TB\n")
		for _, e := range arch.External {
			b.WriteString(fmt.Sprintf("    %s[\"%s\"]\n",
				nodeRef[e.ID], mermaidSafeLabel(e.ID)))
		}
		b.WriteString("  end\n")
	}

	compContainerPairs := make(map[string]bool)
	for _, r := range arch.Relations {
		fc, fOK := compContainer[r.From]
		tc, tOK := compContainer[r.To]
		if fOK && tOK && fc != tc {
			compContainerPairs[fc+"->"+tc] = true
		}
	}

	for _, r := range arch.Relations {
		fromRef, ok1 := nodeRef[r.From]
		toRef, ok2 := nodeRef[r.To]
		if !ok1 || !ok2 {
			continue
		}
		if containerIDs[r.From] && containerIDs[r.To] && compContainerPairs[r.From+"->"+r.To] {
			continue
		}
		b.WriteString(fmt.Sprintf("  %s --> %s\n", fromRef, toRef))
	}

	b.WriteString("  classDef person fill:#17181c,stroke:#3b9a78,stroke-width:1.5px,color:#f6f5f2\n")
	b.WriteString("  classDef comp fill:#242730,stroke:#5d6b82,stroke-width:1.25px,color:#f4f4f6\n")
	b.WriteString("  classDef ext fill:#363a45,stroke:#7e8699,stroke-width:1.25px,color:#eceef2\n")
	for _, p := range arch.People {
		b.WriteString(fmt.Sprintf("  class %s person\n", nodeRef[p.ID]))
	}
	for _, comp := range arch.Components {
		b.WriteString(fmt.Sprintf("  class %s comp\n", nodeRef[comp.ID]))
	}
	for _, e := range arch.External {
		b.WriteString(fmt.Sprintf("  class %s ext\n", nodeRef[e.ID]))
	}
	for _, c := range arch.Containers {
		b.WriteString(fmt.Sprintf("  style %s fill:transparent,stroke:#7b8498,stroke-width:1.25px,stroke-dasharray:4 3\n", mermaidSafeID("sg_", c.ID)))
	}
	b.WriteString("  style sg_people fill:transparent,stroke:#3b9a78,stroke-width:1.25px\n")
	b.WriteString("  style sg_external fill:transparent,stroke:#8b92a3,stroke-width:1.25px,stroke-dasharray:4 3\n")

	return b.String()
}
