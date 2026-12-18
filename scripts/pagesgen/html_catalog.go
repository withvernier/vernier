//go:build pagesgen

package pagesgen

import (
	"fmt"
	stdhtml "html"
	"html/template"
	"strings"
)

func buildSpecsIndexPage(arch archManifest, specs []specDoc, adrs []adrDoc) template.HTML {
	var b strings.Builder
	compsByCap := make(map[string][]string)
	for _, c := range arch.Components {
		for _, capName := range c.Capabilities {
			compsByCap[capName] = append(compsByCap[capName], c.ID)
		}
	}
	adrsByCap := make(map[string][]adrDoc)
	for _, a := range adrs {
		for _, capName := range a.Capabilities {
			adrsByCap[capName] = append(adrsByCap[capName], a)
		}
	}

	b.WriteString(`<header class="page-header">`)
	b.WriteString(`<div class="breadcrumb"><a href="../index.html">Главная</a> / <span>Спецификации OpenSpec</span></div>`)
	b.WriteString(`<h1>Спецификации OpenSpec</h1>`)
	b.WriteString(fmt.Sprintf(`<p class="page-lead">Базовые спецификации из <code>openspec/specs/*/spec.md</code> (%d спецификаций). Каждое требование связано с проверяемыми сценариями и C4-компонентами.</p>`, len(specs)))
	b.WriteString(`</header>`)

	b.WriteString(`<section class="cards-grid cards-grid-2">`)
	for _, s := range specs {
		b.WriteString(`<article class="card spec-card">`)
		b.WriteString(fmt.Sprintf(`<div class="card-meta"><span class="badge badge-level">%d треб.</span> <span class="badge badge-neutral">%d сцен.</span></div>`, s.RequirementCount, s.ScenarioCount))
		b.WriteString(fmt.Sprintf(`<h2><a href="%s/index.html">%s</a></h2>`, stdhtml.EscapeString(s.Name), stdhtml.EscapeString(s.Name)))
		if s.Purpose != "" {
			b.WriteString(fmt.Sprintf(`<p>%s</p>`, stdhtml.EscapeString(s.Purpose)))
		}
		if comps := compsByCap[s.Name]; len(comps) > 0 {
			b.WriteString(`<div class="chip-row"><span class="chip-label">C4:</span>`)
			for _, cid := range comps {
				b.WriteString(fmt.Sprintf(`<a class="badge badge-link" href="../architecture/index.html#comp-%s">%s</a>`, stdhtml.EscapeString(cid), stdhtml.EscapeString(cid)))
			}
			b.WriteString(`</div>`)
		}
		if relADRs := adrsByCap[s.Name]; len(relADRs) > 0 {
			b.WriteString(`<div class="chip-row"><span class="chip-label">ADR:</span>`)
			for _, a := range relADRs {
				b.WriteString(fmt.Sprintf(`<a class="badge %s" href="../adr/%s/index.html">%s</a>`, statusBadgeClass(a.Status), stdhtml.EscapeString(a.ID), stdhtml.EscapeString(a.ID)))
			}
			b.WriteString(`</div>`)
		}
		b.WriteString(fmt.Sprintf(`<div class="card-footer"><a class="text-link" href="%s/index.html">Читать спецификацию →</a></div>`, stdhtml.EscapeString(s.Name)))
		b.WriteString(`</article>`)
	}
	b.WriteString(`</section>`)

	return template.HTML(b.String())
}

func buildSpecDetailPage(s specDoc, arch archManifest, adrs []adrDoc, prev, next *specDoc, lctx LinkContext) template.HTML {
	var b strings.Builder

	b.WriteString(`<header class="page-header">`)
	b.WriteString(`<div class="breadcrumb"><a href="../../index.html">Главная</a> / <a href="../index.html">OpenSpec</a> / <span>` + stdhtml.EscapeString(s.Name) + `</span></div>`)
	b.WriteString(fmt.Sprintf(`<h1>%s</h1>`, stdhtml.EscapeString(s.Title)))
	b.WriteString(`<div class="meta-bar">`)
	b.WriteString(fmt.Sprintf(`<span class="badge badge-level">%d требований</span>`, s.RequirementCount))
	b.WriteString(fmt.Sprintf(`<span class="badge badge-neutral">%d сценариев</span>`, s.ScenarioCount))
	blobURL := fmt.Sprintf("https://github.com/%s/blob/main/%s", lctx.GitHubRepo, s.SrcRel)
	b.WriteString(fmt.Sprintf(`<a class="badge badge-link" href="%s" target="_blank" rel="noopener">Исходник на GitHub ↗</a>`, stdhtml.EscapeString(blobURL)))
	b.WriteString(`</div>`)

	var comps []string
	for _, c := range arch.Components {
		for _, capName := range c.Capabilities {
			if capName == s.Name {
				comps = append(comps, c.ID)
				break
			}
		}
	}
	var relADRs []adrDoc
	for _, a := range adrs {
		for _, capName := range a.Capabilities {
			if capName == s.Name {
				relADRs = append(relADRs, a)
				break
			}
		}
	}
	if len(comps) > 0 || len(relADRs) > 0 {
		b.WriteString(`<div class="relations-strip">`)
		if len(comps) > 0 {
			b.WriteString(`<div class="chip-row"><span class="chip-label">Компоненты C4:</span>`)
			for _, cid := range comps {
				b.WriteString(fmt.Sprintf(`<a class="badge badge-link" href="../../architecture/index.html#comp-%s">%s</a>`, stdhtml.EscapeString(cid), stdhtml.EscapeString(cid)))
			}
			b.WriteString(`</div>`)
		}
		if len(relADRs) > 0 {
			b.WriteString(`<div class="chip-row"><span class="chip-label">Связанные ADR:</span>`)
			for _, a := range relADRs {
				b.WriteString(fmt.Sprintf(`<a class="badge %s" href="../../adr/%s/index.html">%s</a>`, statusBadgeClass(a.Status), stdhtml.EscapeString(a.ID), stdhtml.EscapeString(a.ID)))
			}
			b.WriteString(`</div>`)
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`</header>`)

	b.WriteString(`<article class="panel prose">`)
	b.WriteString(RenderMarkdown(s.BodyMarkdown, s.SrcRel, "../../", lctx))
	b.WriteString(`</article>`)

	b.WriteString(`<nav class="pager" aria-label="Навигация по спецификациям">`)
	if prev != nil {
		b.WriteString(fmt.Sprintf(`<a class="pager-link" href="../%s/index.html"><span>← Предыдущая</span><strong>%s</strong></a>`, stdhtml.EscapeString(prev.Name), stdhtml.EscapeString(prev.Name)))
	} else {
		b.WriteString(`<span></span>`)
	}
	if next != nil {
		b.WriteString(fmt.Sprintf(`<a class="pager-link pager-next" href="../%s/index.html"><span>Следующая →</span><strong>%s</strong></a>`, stdhtml.EscapeString(next.Name), stdhtml.EscapeString(next.Name)))
	}
	b.WriteString(`</nav>`)

	return template.HTML(b.String())
}

func buildADRIndexPage(adrs []adrDoc, stats Stats, adrReadmeMD string, lctx LinkContext) template.HTML {
	var b strings.Builder
	b.WriteString(`<header class="page-header">`)
	b.WriteString(`<div class="breadcrumb"><a href="../index.html">Главная</a> / <span>Реестр ADR</span></div>`)
	b.WriteString(`<h1>Архитектурные решения (ADR)</h1>`)
	b.WriteString(fmt.Sprintf(`<p class="page-lead">Всего %d записей ADR: <span class="badge badge-accepted">%d accepted</span> и <span class="badge badge-proposed">%d proposed</span>. Каждое решение привязано к компонентам C4 и возможностям OpenSpec.</p>`,
		stats.ADRCount, stats.AcceptedADRCount, stats.ProposedADRCount))
	b.WriteString(`</header>`)

	b.WriteString(`<section class="panel">`)
	b.WriteString(`<div class="table-wrap"><table><thead><tr><th>ADR</th><th>Статус</th><th>Компоненты C4</th><th>Возможности OpenSpec</th></tr></thead><tbody>`)
	for _, a := range adrs {
		b.WriteString(`<tr>`)
		b.WriteString(fmt.Sprintf(`<td><a class="row-title" href="%s/index.html"><strong>%s</strong></a><div class="cell-sub">%s</div></td>`,
			stdhtml.EscapeString(a.ID), stdhtml.EscapeString(a.Title), stdhtml.EscapeString(truncateText(a.Summary, 160))))
		b.WriteString(fmt.Sprintf(`<td><span class="badge %s">%s</span></td>`, statusBadgeClass(a.Status), stdhtml.EscapeString(a.Status)))

		b.WriteString(`<td><div class="chip-stack">`)
		for _, cid := range a.AffectsC4 {
			b.WriteString(fmt.Sprintf(`<a class="badge badge-link" href="../architecture/index.html#comp-%s">%s</a>`, stdhtml.EscapeString(cid), stdhtml.EscapeString(cid)))
		}
		b.WriteString(`</div></td>`)

		b.WriteString(`<td><div class="chip-stack">`)
		for _, capName := range a.Capabilities {
			if lctx.SpecSet[capName] {
				b.WriteString(fmt.Sprintf(`<a class="badge badge-link" href="../specs/%s/index.html">%s</a>`, stdhtml.EscapeString(capName), stdhtml.EscapeString(capName)))
			} else {
				b.WriteString(fmt.Sprintf(`<span class="badge badge-neutral">%s</span>`, stdhtml.EscapeString(capName)))
			}
		}
		b.WriteString(`</div></td>`)
		b.WriteString(`</tr>`)
	}
	b.WriteString(`</tbody></table></div></section>`)

	if sec := extractMarkdownSection(adrReadmeMD, "Когда создавать запись"); sec != "" {
		b.WriteString(`<section class="panel prose">`)
		b.WriteString(`<h2>Когда создавать и обновлять ADR</h2>`)
		b.WriteString(RenderMarkdown(sec, "docs/adr/README.md", "../", lctx))
		b.WriteString(`</section>`)
	}

	return template.HTML(b.String())
}

func buildADRDetailPage(a adrDoc, prev, next *adrDoc, lctx LinkContext) template.HTML {
	var b strings.Builder

	b.WriteString(`<header class="page-header">`)
	b.WriteString(`<div class="breadcrumb"><a href="../../index.html">Главная</a> / <a href="../index.html">ADR</a> / <span>` + stdhtml.EscapeString(a.ID) + `</span></div>`)
	b.WriteString(fmt.Sprintf(`<h1>%s</h1>`, stdhtml.EscapeString(a.Title)))
	b.WriteString(`<div class="meta-bar">`)
	b.WriteString(fmt.Sprintf(`<span class="badge %s">%s</span>`, statusBadgeClass(a.Status), stdhtml.EscapeString(a.Status)))
	blobURL := fmt.Sprintf("https://github.com/%s/blob/main/%s", lctx.GitHubRepo, a.SrcRel)
	b.WriteString(fmt.Sprintf(`<a class="badge badge-link" href="%s" target="_blank" rel="noopener">Исходник на GitHub ↗</a>`, stdhtml.EscapeString(blobURL)))
	b.WriteString(`</div>`)

	if len(a.AffectsC4) > 0 || len(a.Capabilities) > 0 {
		b.WriteString(`<div class="relations-strip">`)
		if len(a.AffectsC4) > 0 {
			b.WriteString(`<div class="chip-row"><span class="chip-label">Компоненты C4:</span>`)
			for _, cid := range a.AffectsC4 {
				b.WriteString(fmt.Sprintf(`<a class="badge badge-link" href="../../architecture/index.html#comp-%s">%s</a>`, stdhtml.EscapeString(cid), stdhtml.EscapeString(cid)))
			}
			b.WriteString(`</div>`)
		}
		if len(a.Capabilities) > 0 {
			b.WriteString(`<div class="chip-row"><span class="chip-label">OpenSpec:</span>`)
			for _, capName := range a.Capabilities {
				if lctx.SpecSet[capName] {
					b.WriteString(fmt.Sprintf(`<a class="badge badge-link" href="../../specs/%s/index.html">%s</a>`, stdhtml.EscapeString(capName), stdhtml.EscapeString(capName)))
				} else {
					b.WriteString(fmt.Sprintf(`<span class="badge badge-neutral">%s</span>`, stdhtml.EscapeString(capName)))
				}
			}
			b.WriteString(`</div>`)
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`</header>`)

	b.WriteString(`<article class="panel prose">`)
	b.WriteString(RenderMarkdown(a.BodyMarkdown, a.SrcRel, "../../", lctx))
	b.WriteString(`</article>`)

	b.WriteString(`<nav class="pager" aria-label="Навигация по ADR">`)
	if prev != nil {
		b.WriteString(fmt.Sprintf(`<a class="pager-link" href="../%s/index.html"><span>← Предыдущий</span><strong>%s</strong></a>`, stdhtml.EscapeString(prev.ID), stdhtml.EscapeString(prev.ID)))
	} else {
		b.WriteString(`<span></span>`)
	}
	if next != nil {
		b.WriteString(fmt.Sprintf(`<a class="pager-link pager-next" href="../%s/index.html"><span>Следующий →</span><strong>%s</strong></a>`, stdhtml.EscapeString(next.ID), stdhtml.EscapeString(next.ID)))
	}
	b.WriteString(`</nav>`)

	return template.HTML(b.String())
}

func statusBadgeClass(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "accepted":
		return "badge-accepted"
	case "proposed":
		return "badge-proposed"
	default:
		return "badge-neutral"
	}
}

func shortADRTitle(a adrDoc) string {
	if len([]rune(a.Title)) <= 72 {
		return a.Title
	}
	return truncateText(a.Title, 72)
}

func truncateText(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	return strings.TrimSpace(string(r[:maxRunes-1])) + "…"
}

func extractMarkdownSection(md, heading string) string {
	lines := strings.Split(md, "\n")
	target := strings.ToLower(strings.TrimSpace(heading))
	inSec := false
	var out []string
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "## ") {
			h := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trim, "## ")))
			if inSec {
				break
			}
			if h == target {
				inSec = true
				continue
			}
		}
		if inSec {
			out = append(out, line)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
