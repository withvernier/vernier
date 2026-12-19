//go:build pagesgen

package pagesgen

import (
	"fmt"
	stdhtml "html"
	"html/template"
	"strings"
)

func buildHomePage(arch archManifest, specs []specDoc, adrs []adrDoc, stats Stats, readmeMD string, lctx LinkContext) template.HTML {
	var b strings.Builder
	repoURL := "https://github.com/" + lctx.GitHubRepo
	releasesURL := repoURL + "/releases"
	installCmd := fmt.Sprintf("curl -fsSLO %s/releases/latest/download/install.sh\nless ./install.sh\nsh ./install.sh", repoURL)

	b.WriteString(`<section class="hero">`)
	b.WriteString(`<div class="hero-kicker">OpenSpec · ADR · C4 · Risk-Proportional Decision Cockpit</div>`)
	b.WriteString(`<h1>Vernier</h1>`)
	b.WriteString(`<p class="hero-lead">Локальный пульт принятия решений и защитный harness для агентной разработки: версионированные спецификации OpenSpec, трассируемая архитектура C4, раздельный CLI <code>vrn</code> / <code>vrn agent</code> и проверяемые в Git доказательства приёмки L0–L4.</p>`)
	b.WriteString(`<div class="hero-actions">`)
	b.WriteString(`<a class="btn btn-primary" href="downloads/index.html">Установить Vernier</a>`)
	b.WriteString(`<a class="btn btn-secondary" href="architecture/index.html">Карта C4</a>`)
	b.WriteString(`<a class="btn btn-secondary" href="specs/index.html">Спецификации OpenSpec</a>`)
	b.WriteString(fmt.Sprintf(`<a class="btn btn-ghost" href="%s" target="_blank" rel="noopener">GitHub Releases ↗</a>`, stdhtml.EscapeString(releasesURL)))
	b.WriteString(`</div>`)
	b.WriteString(`</section>`)

	// Live metrics grid
	b.WriteString(`<section class="stats-grid" aria-label="Живые показатели репозитория">`)
	writeStatCard(&b, fmt.Sprintf("%d", stats.ComponentCount), "Компонентов C4", fmt.Sprintf("%d контейнера · %d связей", stats.ContainerCount, stats.RelationCount), "architecture/index.html")
	writeStatCard(&b, fmt.Sprintf("%d", stats.SpecCount), "Спецификаций OpenSpec", fmt.Sprintf("%d требований · %d сценария", stats.RequirementCount, stats.ScenarioCount), "specs/index.html")
	writeStatCard(&b, fmt.Sprintf("%d", stats.ADRCount), "Решений ADR", fmt.Sprintf("%d accepted · %d proposed", stats.AcceptedADRCount, stats.ProposedADRCount), "adr/index.html")
	writeStatCard(&b, fmt.Sprintf("%d", stats.TraceCount), "Трасс код → тест", "Проверяется vrn agent arch check", "architecture/index.html#traces")
	b.WriteString(`</section>`)

	// Quick start
	b.WriteString(`<section class="panel quickstart">`)
	b.WriteString(`<div class="section-head"><div><h2>Установка из публичного выпуска</h2><p>Один скрипт ставит <code>vrn</code> и <code>vrn-desk</code> со строгой проверкой SHA-256 по <code>checksums.txt</code>.</p></div><a class="text-link" href="downloads/index.html">Все платформы →</a></div>`)
	b.WriteString(renderCodeBlock("sh", installCmd+"\nvrn setup\nvrn init\nvrn doctor"))
	b.WriteString(`</section>`)

	// L0-L4 participation gates
	b.WriteString(`<section class="panel">`)
	b.WriteString(`<div class="section-head"><div><h2>Гейты участия L0–L4 и Decision Cockpit</h2><p>Рутинные проверки автоматизированы, а критические и необратимые решения выводятся в локальную Почту <code>vrn-desk</code>.</p></div><a class="text-link" href="adr/ADR-0012/index.html">ADR-0012 →</a></div>`)
	b.WriteString(`<div class="gates-grid">`)
	gates := []struct{ Level, Title, Desc string }{
		{"L0", "Автопроверки Git и кода", "Детерминированные проверки tree_sha, scope, секретов, OpenSpec и AST-guard без участия человека."},
		{"L1", "Уточнение контекста", "Локальный вопрос в треде Почты или подтверждение неоднозначной привязки письма к задаче."},
		{"L2", "План и приёмка результата", "Утверждение OpenSpec-плана, допустимых путей записи и приёмка отдельных частей результата с доказательствами."},
		{"L3", "Критическое изменение", "Отдельное письмо на изменение контракта, критерия или временный waiver с явным контрастом рисков."},
		{"L4", "Локальное слияние в ветку", "Подтверждение разработчиком fast-forward или бесконтактного 3-way merge в целевую ветку Git."},
	}
	for _, g := range gates {
		b.WriteString(fmt.Sprintf(`<div class="gate-card"><span class="badge badge-level">%s</span><h3>%s</h3><p>%s</p></div>`,
			stdhtml.EscapeString(g.Level), stdhtml.EscapeString(g.Title), stdhtml.EscapeString(g.Desc)))
	}
	b.WriteString(`</div></section>`)

	// Navigation cards
	b.WriteString(`<section class="panel">`)
	b.WriteString(`<div class="section-head"><div><h2>Разделы портала документации</h2><p>Все страницы собираются напрямую из актуальных файлов репозитория <code>openspec/</code> и <code>docs/</code>.</p></div></div>`)
	b.WriteString(`<div class="cards-grid">`)
	writeSectionCard(&b, "Архитектура C4", fmt.Sprintf("Система %s: %d контейнера, %d компонентов, %d связей и %d трасс из openspec/architecture.yaml.", arch.System.Name, stats.ContainerCount, stats.ComponentCount, stats.RelationCount, stats.TraceCount), "architecture/index.html", "Открыть карту C4 →")
	writeSectionCard(&b, "Спецификации OpenSpec", fmt.Sprintf("Все %d базовых спецификаций (%d требований и %d проверяемых сценариев).", stats.SpecCount, stats.RequirementCount, stats.ScenarioCount), "specs/index.html", "Перейти к OpenSpec →")
	writeSectionCard(&b, "Архитектурные решения (ADR)", fmt.Sprintf("Полный реестр из %d ADR (%d accepted, %d proposed) со статусами и привязкой к C4.", stats.ADRCount, stats.AcceptedADRCount, stats.ProposedADRCount), "adr/index.html", "Открыть реестр ADR →")
	writeSectionCard(&b, "CLI: vrn и vrn agent", "Операторские команды (setup, init, doctor, desk, backup) и непривилегированный JSON-контур агента.", "cli/index.html", "Читать справку CLI →")
	writeSectionCard(&b, "Загрузки и Releases", "Установщики install.sh / install.ps1, матрица платформ macOS/Linux/Windows и контрольные суммы.", "downloads/index.html", "Скачать релиз →")
	b.WriteString(`</div></section>`)

	// Highlighted ADRs & Specs preview
	b.WriteString(`<section class="two-col">`)
	b.WriteString(`<div class="panel">`)
	b.WriteString(`<div class="section-head"><div><h2>Спецификации</h2></div><a class="text-link" href="specs/index.html">Все 6 →</a></div>`)
	b.WriteString(`<ul class="compact-list">`)
	for _, s := range specs {
		b.WriteString(fmt.Sprintf(`<li><a href="specs/%s/index.html"><strong>%s</strong><span>%d треб. · %d сцен.</span></a></li>`,
			stdhtml.EscapeString(s.Name), stdhtml.EscapeString(s.Name), s.RequirementCount, s.ScenarioCount))
	}
	b.WriteString(`</ul></div>`)

	b.WriteString(`<div class="panel">`)
	b.WriteString(`<div class="section-head"><div><h2>Последние ADR</h2></div><a class="text-link" href="adr/index.html">Все 12 →</a></div>`)
	b.WriteString(`<ul class="compact-list">`)
	start := 0
	if len(adrs) > 6 {
		start = len(adrs) - 6
	}
	for _, a := range adrs[start:] {
		b.WriteString(fmt.Sprintf(`<li><a href="adr/%s/index.html"><strong>%s</strong><span class="badge %s">%s</span></a></li>`,
			stdhtml.EscapeString(a.ID), stdhtml.EscapeString(shortADRTitle(a)), statusBadgeClass(a.Status), stdhtml.EscapeString(a.Status)))
	}
	b.WriteString(`</ul></div>`)
	b.WriteString(`</section>`)

	if sec := extractMarkdownSection(readmeMD, "Что работает"); sec != "" {
		b.WriteString(`<section class="panel prose">`)
		b.WriteString(`<h2>Что уже работает в Vernier</h2>`)
		b.WriteString(RenderMarkdown(sec, "README.md", "", lctx))
		b.WriteString(`</section>`)
	}

	return template.HTML(b.String())
}

func buildArchitecturePage(arch archManifest, adrs []adrDoc, c4MD string, lctx LinkContext) template.HTML {
	var b strings.Builder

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

	b.WriteString(`<header class="page-header">`)
	b.WriteString(`<div class="breadcrumb"><a href="../index.html">Главная</a> / <span>Архитектура C4</span></div>`)
	b.WriteString(fmt.Sprintf(`<h1>Архитектура C4 — %s</h1>`, stdhtml.EscapeString(arch.System.Name)))
	b.WriteString(fmt.Sprintf(`<p class="page-lead">Живой снимок манифеста <code>openspec/architecture.yaml</code>: %d контейнера, %d компонентов, %d связей и %d проверяемых трасс код → тест.</p>`,
		len(arch.Containers), len(arch.Components), len(arch.Relations), len(arch.Traces)))
	b.WriteString(`</header>`)

	writeArchContainersHTML(&b, arch)
	writeArchComponentsHTML(&b, arch, containerNames, adrsByComp, lctx)
	writeArchRelationsAndTracesHTML(&b, arch, lctx)

	if strings.TrimSpace(c4MD) != "" {
		b.WriteString(`<section class="panel prose">`)
		b.WriteString(`<h2 id="c4-guide">Как Vernier понимает изменение (docs/c4.md)</h2>`)
		b.WriteString(RenderMarkdown(stripFirstH1(c4MD), "docs/c4.md", "../", lctx))
		b.WriteString(`</section>`)
	}

	return template.HTML(b.String())
}

func writeArchContainersHTML(b *strings.Builder, arch archManifest) {
	b.WriteString(`<section class="panel">`)
	b.WriteString(`<h2 id="containers">C1/C2: Контекст и контейнеры</h2>`)
	b.WriteString(`<div class="cards-grid">`)
	for _, c := range arch.Containers {
		count := 0
		for _, comp := range arch.Components {
			if comp.Container == c.ID {
				count++
			}
		}
		b.WriteString(fmt.Sprintf(`<div class="card"><div class="card-meta"><code>%s</code> · %d комп.</div><h3>%s</h3></div>`,
			stdhtml.EscapeString(c.ID), count, stdhtml.EscapeString(c.Name)))
	}
	b.WriteString(`</div>`)

	b.WriteString(`<div class="two-col compact-mt">`)
	b.WriteString(`<div class="subpanel"><h3>Участники (People)</h3><ul class="tag-list">`)
	for _, p := range arch.People {
		b.WriteString(fmt.Sprintf(`<li><code>%s</code> — %s</li>`, stdhtml.EscapeString(p.ID), stdhtml.EscapeString(p.Name)))
	}
	b.WriteString(`</ul></div>`)
	b.WriteString(`<div class="subpanel"><h3>Внешние системы (External)</h3><ul class="tag-list">`)
	for _, e := range arch.External {
		b.WriteString(fmt.Sprintf(`<li><code>%s</code> — %s</li>`, stdhtml.EscapeString(e.ID), stdhtml.EscapeString(e.Name)))
	}
	b.WriteString(`</ul></div>`)
	b.WriteString(`</div></section>`)
}

func writeArchComponentsHTML(b *strings.Builder, arch archManifest, containerNames map[string]string, adrsByComp map[string][]adrDoc, lctx LinkContext) {
	b.WriteString(`<section class="panel">`)
	b.WriteString(fmt.Sprintf(`<h2 id="components">C3: Компоненты (%d)</h2>`, len(arch.Components)))
	b.WriteString(`<div class="table-wrap"><table><thead><tr><th>Компонент</th><th>Контейнер</th><th>Пути кода</th><th>Возможности OpenSpec</th><th>ADR</th></tr></thead><tbody>`)
	for _, comp := range arch.Components {
		b.WriteString(fmt.Sprintf(`<tr id="comp-%s">`, stdhtml.EscapeString(comp.ID)))
		b.WriteString(fmt.Sprintf(`<td><strong><code>%s</code></strong><div class="cell-sub">%s</div></td>`,
			stdhtml.EscapeString(comp.ID), stdhtml.EscapeString(comp.Name)))
		cname := containerNames[comp.Container]
		if cname == "" {
			cname = comp.Container
		}
		b.WriteString(fmt.Sprintf(`<td><span class="badge badge-neutral">%s</span><div class="cell-sub">%s</div></td>`,
			stdhtml.EscapeString(comp.Container), stdhtml.EscapeString(cname)))

		b.WriteString(`<td><div class="chip-stack">`)
		for _, cp := range comp.Code {
			blob := fmt.Sprintf("https://github.com/%s/blob/main/%s", lctx.GitHubRepo, cp)
			b.WriteString(fmt.Sprintf(`<a class="code-chip" href="%s" target="_blank" rel="noopener"><code>%s</code></a>`,
				stdhtml.EscapeString(blob), stdhtml.EscapeString(cp)))
		}
		b.WriteString(`</div></td>`)

		b.WriteString(`<td><div class="chip-stack">`)
		for _, capName := range comp.Capabilities {
			if lctx.SpecSet[capName] {
				b.WriteString(fmt.Sprintf(`<a class="badge badge-link" href="../specs/%s/index.html">%s</a>`,
					stdhtml.EscapeString(capName), stdhtml.EscapeString(capName)))
			} else {
				b.WriteString(fmt.Sprintf(`<span class="badge badge-neutral">%s</span>`, stdhtml.EscapeString(capName)))
			}
		}
		b.WriteString(`</div></td>`)

		b.WriteString(`<td><div class="chip-stack">`)
		for _, a := range adrsByComp[comp.ID] {
			b.WriteString(fmt.Sprintf(`<a class="badge %s" href="../adr/%s/index.html">%s</a>`,
				statusBadgeClass(a.Status), stdhtml.EscapeString(a.ID), stdhtml.EscapeString(a.ID)))
		}
		b.WriteString(`</div></td>`)
		b.WriteString(`</tr>`)
	}
	b.WriteString(`</tbody></table></div></section>`)
}

func writeArchRelationsAndTracesHTML(b *strings.Builder, arch archManifest, lctx LinkContext) {
	b.WriteString(`<section class="panel">`)
	b.WriteString(fmt.Sprintf(`<h2 id="relations">Связи между элементами (%d)</h2>`, len(arch.Relations)))
	b.WriteString(`<div class="table-wrap"><table><thead><tr><th>Откуда</th><th>Куда</th><th>Назначение связи</th></tr></thead><tbody>`)
	for _, r := range arch.Relations {
		b.WriteString(fmt.Sprintf(`<tr><td><code>%s</code></td><td><code>%s</code></td><td>%s</td></tr>`,
			stdhtml.EscapeString(r.From), stdhtml.EscapeString(r.To), stdhtml.EscapeString(r.Label)))
	}
	b.WriteString(`</tbody></table></div></section>`)

	b.WriteString(`<section class="panel">`)
	b.WriteString(fmt.Sprintf(`<h2 id="traces">C4: Трассы кода к тестам (%d)</h2>`, len(arch.Traces)))
	b.WriteString(`<div class="table-wrap"><table><thead><tr><th>Компонент</th><th>Файл</th><th>Символ</th><th>Тест</th></tr></thead><tbody>`)
	for _, tr := range arch.Traces {
		fileBlob := fmt.Sprintf("https://github.com/%s/blob/main/%s", lctx.GitHubRepo, tr.File)
		b.WriteString(fmt.Sprintf(`<tr><td><a class="badge badge-link" href="#comp-%s">%s</a></td><td><a href="%s" target="_blank" rel="noopener"><code>%s</code></a></td><td><code>%s</code></td><td><code>%s</code></td></tr>`,
			stdhtml.EscapeString(tr.Component), stdhtml.EscapeString(tr.Component),
			stdhtml.EscapeString(fileBlob), stdhtml.EscapeString(tr.File),
			stdhtml.EscapeString(tr.Symbol), stdhtml.EscapeString(tr.Test)))
	}
	b.WriteString(`</tbody></table></div></section>`)
}

func buildCLIPage(agentMD string, lctx LinkContext) template.HTML {
	var b strings.Builder
	b.WriteString(`<header class="page-header">`)
	b.WriteString(`<div class="breadcrumb"><a href="../index.html">Главная</a> / <span>CLI</span></div>`)
	b.WriteString(`<h1>Справка CLI: <code>vrn</code> и <code>vrn agent</code></h1>`)
	b.WriteString(`<p class="page-lead">Операторские команды (верхний уровень <code>vrn</code>) отделены от непривилегированного неинтерактивного JSON-интерфейса ИИ-агентов (<code>vrn agent</code>) согласно <a href="../adr/ADR-0006/index.html">ADR-0006</a>.</p>`)
	b.WriteString(`</header>`)

	b.WriteString(`<section class="panel">`)
	b.WriteString(`<h2>Операторские команды <code>vrn</code></h2>`)
	b.WriteString(`<div class="table-wrap"><table><thead><tr><th>Команда</th><th>Назначение</th></tr></thead><tbody>`)
	opCmds := [][2]string{
		{"vrn setup", "Настроить навыки agy/codex, правила vrn.rules и локальные бинарники"},
		{"vrn init", "Инициализировать OpenSpec и хуки безопасности в текущем репозитории"},
		{"vrn doctor", "Проверить PostgreSQL 17, Git, хуки, правила и состояние vrn-desk (-brownfield / -garden)"},
		{"vrn status", "Показать краткую сводку Почты, ожидающих решений L1–L4 и слияний"},
		{"vrn open [section]", "Открыть раздел Почты Vernier (inbox, tasks, proposals, knowledge, threads)"},
		{"vrn desk start|status", "Управление локальным сервером vrn-desk"},
		{"vrn backup create|verify|restore|prune", "Резервное копирование и восстановление PostgreSQL с проверкой контрольных сумм"},
		{"vrn worktree audit|prune", "Аудит и безопасная очистка рабочих деревьев Git"},
		{"vrn agent <cmd>", "Непривилегированный JSON-интерфейс ИИ-агента (brief, next, inbox, plan, submit, spec validate, arch check)"},
	}
	for _, row := range opCmds {
		b.WriteString(fmt.Sprintf(`<tr><td><code>%s</code></td><td>%s</td></tr>`, stdhtml.EscapeString(row[0]), stdhtml.EscapeString(row[1])))
	}
	b.WriteString(`</tbody></table></div></section>`)

	if strings.TrimSpace(agentMD) != "" {
		b.WriteString(`<section class="panel prose">`)
		b.WriteString(`<h2>Рабочий цикл <code>vrn agent</code> (docs/agent.md)</h2>`)
		b.WriteString(RenderMarkdown(stripFirstH1(agentMD), "docs/agent.md", "../", lctx))
		b.WriteString(`</section>`)
	}

	return template.HTML(b.String())
}

func buildDownloadsPage(repo, changelogMD string, lctx LinkContext) template.HTML {
	var b strings.Builder
	base := fmt.Sprintf("https://github.com/%s/releases/latest/download", repo)
	releasesURL := fmt.Sprintf("https://github.com/%s/releases", repo)

	b.WriteString(`<header class="page-header">`)
	b.WriteString(`<div class="breadcrumb"><a href="../index.html">Главная</a> / <span>Загрузки</span></div>`)
	b.WriteString(`<h1>Загрузки и установка Vernier</h1>`)
	b.WriteString(fmt.Sprintf(`<p class="page-lead">Кросс-платформенные релизные бинарники <code>vrn</code> и <code>vrn-desk</code> публикуются через GitHub Releases вместе с <code>checksums.txt</code> и установочными скриптами. <a href="%s" target="_blank" rel="noopener">Открыть все релизы на GitHub ↗</a></p>`, stdhtml.EscapeString(releasesURL)))
	b.WriteString(`</header>`)

	if name, url := macOSDownload(releasesURL, changelogMD); name != "" {
		b.WriteString(`<section class="panel"><h2>Vernier для macOS (Apple Silicon)</h2>`)
		fmt.Fprintf(&b, `<p>Скачайте <a href="%s">%s</a> и <a href="%s.sha256">файл SHA-256</a> в одну папку.</p>`,
			stdhtml.EscapeString(url), stdhtml.EscapeString(name), stdhtml.EscapeString(url))
		fmt.Fprintf(&b, `<p>В терминале перейдите в эту папку и выполните <code>shasum -a 256 -c %s.sha256</code>. Открывайте образ только после сообщения <code>OK</code>.</p>`, stdhtml.EscapeString(name))
		b.WriteString(`</section>`)
	}

	b.WriteString(`<section class="two-col">`)
	b.WriteString(`<div class="panel">`)
	b.WriteString(`<h2>macOS и Linux (install.sh)</h2>`)
	b.WriteString(`<p>Скачивает <code>vrn</code> и <code>vrn-desk</code>, строго сверяет SHA-256 по <code>checksums.txt</code> и устанавливает в <code>~/.local/bin</code>.</p>`)
	b.WriteString(renderCodeBlock("sh", fmt.Sprintf("curl -fsSLO %s/install.sh\nless ./install.sh\nsh ./install.sh", base)))
	b.WriteString(`<p class="muted">Переменные: <code>VRN_VERSION=latest</code>, <code>VRN_INSTALL_DIR=~/.local/bin</code>, <code>VRN_REPO=owner/repo</code>.</p>`)
	b.WriteString(`</div>`)

	b.WriteString(`<div class="panel">`)
	b.WriteString(`<h2>Windows PowerShell (install.ps1, при наличии .exe в выпуске)</h2>`)
	b.WriteString(`<p>Скачивает <code>vrn.exe</code> и <code>vrn-desk.exe</code>, проверяет <code>Get-FileHash -Algorithm SHA256</code> и добавляет каталог в User PATH.</p>`)
	b.WriteString(renderCodeBlock("powershell", fmt.Sprintf("Invoke-WebRequest %s/install.ps1 -OutFile install.ps1\nGet-Content ./install.ps1\n./install.ps1", base)))
	b.WriteString(`<p class="muted">Переменные: <code>$env:VRN_VERSION</code>, <code>$env:VRN_INSTALL_DIR</code>, <code>$env:VRN_REPO</code>.</p>`)
	b.WriteString(`</div>`)
	b.WriteString(`</section>`)

	b.WriteString(`<section class="panel">`)
	b.WriteString(`<h2>Матрица бинарников</h2>`)
	b.WriteString(`<div class="table-wrap"><table><thead><tr><th>Платформа</th><th>Архитектура</th><th>CLI (<code>vrn</code>)</th><th>Сервер Почты (<code>vrn-desk</code>)</th></tr></thead><tbody>`)
	platforms := []struct{ OS, Arch, Suffix, Label string }{
		{"darwin", "arm64", "", "macOS (Apple Silicon)"},
		{"darwin", "amd64", "", "macOS (Intel)"},
		{"linux", "amd64", "", "Linux (x86_64)"},
		{"linux", "arm64", "", "Linux (ARM64)"},
		{"windows", "amd64", ".exe", "Windows (x86_64)"},
		{"windows", "arm64", ".exe", "Windows (ARM64)"},
	}
	for _, p := range platforms {
		ctxAsset := fmt.Sprintf("vrn-%s-%s%s", p.OS, p.Arch, p.Suffix)
		deskAsset := fmt.Sprintf("vrn-desk-%s-%s%s", p.OS, p.Arch, p.Suffix)
		if p.Suffix != "" {
			fmt.Fprintf(&b, `<tr><td>%s</td><td><code>%s/%s</code></td><td>%s (при наличии)</td><td>%s (при наличии)</td></tr>`, p.Label, p.OS, p.Arch, ctxAsset, deskAsset)
			continue
		}
		b.WriteString(fmt.Sprintf(`<tr><td>%s</td><td><code>%s/%s</code></td><td><a href="%s/%s"><code>%s</code></a></td><td><a href="%s/%s"><code>%s</code></a></td></tr>`,
			stdhtml.EscapeString(p.Label),
			stdhtml.EscapeString(p.OS), stdhtml.EscapeString(p.Arch),
			stdhtml.EscapeString(base), stdhtml.EscapeString(ctxAsset), stdhtml.EscapeString(ctxAsset),
			stdhtml.EscapeString(base), stdhtml.EscapeString(deskAsset), stdhtml.EscapeString(deskAsset)))
	}
	b.WriteString(`</tbody></table></div>`)
	b.WriteString(fmt.Sprintf(`<p class="muted compact-mt">Контрольные суммы SHA-256: <a href="%s/checksums.txt"><code>checksums.txt</code></a> · Скрипты: <a href="%s/install.sh"><code>install.sh</code></a>, <a href="%s/install.ps1"><code>install.ps1</code></a>.</p>`,
		stdhtml.EscapeString(base), stdhtml.EscapeString(base), stdhtml.EscapeString(base)))
	b.WriteString(`</section>`)

	b.WriteString(`<section class="panel prose">`)
	b.WriteString(`<h2>Первые шаги после установки</h2>`)
	b.WriteString(`<p>Для локального запуска Почты <code>vrn-desk</code> требуются Git и PostgreSQL 17 (<code>pg_config</code>, <code>initdb</code>, <code>pg_ctl</code>).</p>`)
	b.WriteString(renderCodeBlock("sh", "# 1. Настроить окружение, навыки и правила\nvrn setup\n\n# 2. Инициализировать OpenSpec и хуки в вашем репозитории\ncd /path/to/your-repo\nvrn init\n\n# 3. Проверить готовность PostgreSQL, Git и хуков\nvrn doctor\n\n# 4. Запустить локальную Почту и открыть в браузере\nvrn desk start\nvrn open inbox"))
	b.WriteString(`<p>Подробная справка по всем командам: <a href="../cli/index.html">CLI: vrn и vrn agent</a>.</p>`)
	b.WriteString(`</section>`)

	if strings.TrimSpace(changelogMD) != "" {
		b.WriteString(`<section class="panel prose">`)
		b.WriteString(`<h2>История изменений (CHANGELOG)</h2>`)
		b.WriteString(RenderMarkdown(stripFirstH1(changelogMD), "CHANGELOG.md", "../", lctx))
		b.WriteString(`</section>`)
	}

	return template.HTML(b.String())
}

func writeStatCard(b *strings.Builder, value, label, sub, href string) {
	b.WriteString(fmt.Sprintf(`<a class="stat-card" href="%s"><div class="stat-value">%s</div><div class="stat-label">%s</div><div class="stat-sub">%s</div></a>`,
		stdhtml.EscapeString(href), stdhtml.EscapeString(value), stdhtml.EscapeString(label), stdhtml.EscapeString(sub)))
}

func writeSectionCard(b *strings.Builder, title, desc, href, cta string) {
	b.WriteString(fmt.Sprintf(`<a class="card link-card" href="%s"><h3>%s</h3><p>%s</p><span class="text-link">%s</span></a>`,
		stdhtml.EscapeString(href), stdhtml.EscapeString(title), stdhtml.EscapeString(desc), stdhtml.EscapeString(cta)))
}
