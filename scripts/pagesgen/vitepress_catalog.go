//go:build pagesgen

package pagesgen

import (
	"fmt"
	"strings"
)

func buildVitePressSpecsIndexMD(arch archManifest, specs []specDoc, adrs []adrDoc) string {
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

	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("title: Спецификации OpenSpec\n")
	b.WriteString("description: Каталог действующих спецификаций OpenSpec, требований и проверяемых сценариев Vernier.\n")
	b.WriteString("---\n\n")
	b.WriteString("# Спецификации OpenSpec\n\n")
	b.WriteString(fmt.Sprintf("Базовые спецификации из `openspec/specs/*/spec.md` (**%d спецификаций**). Каждое требование связано с проверяемыми сценариями, компонентами C4 и решениями ADR.\n\n", len(specs)))

	b.WriteString("| Спецификация | Требования / сценарии | Компоненты C4 | Связанные ADR |\n")
	b.WriteString("| :--- | :--- | :--- | :--- |\n")
	for _, s := range specs {
		var compLinks []string
		for _, cid := range compsByCap[s.Name] {
			compLinks = append(compLinks, fmt.Sprintf("[`%s`](/architecture/)", cid))
		}
		var adrLinks []string
		for _, a := range adrsByCap[s.Name] {
			adrLinks = append(adrLinks, fmt.Sprintf("[%s](/adr/%s)", a.ID, a.ID))
		}
		desc := ""
		if s.Purpose != "" {
			desc = "<br/>" + escapeMDTableCell(truncateText(s.Purpose, 130))
		}
		b.WriteString(fmt.Sprintf("| [**%s**](/specs/%s)%s | `%d` треб. · `%d` сцен. | %s | %s |\n",
			s.Name, s.Name, desc,
			s.RequirementCount, s.ScenarioCount,
			strings.Join(compLinks, ", "),
			strings.Join(adrLinks, ", ")))
	}
	b.WriteString("\n")
	return b.String()
}

func buildVitePressSpecDetailMD(s specDoc, arch archManifest, adrs []adrDoc, lctx LinkContext) string {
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

	blobURL := fmt.Sprintf("https://github.com/%s/blob/main/%s", lctx.GitHubRepo, s.SrcRel)

	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("title: " + yamlQuote(s.Title) + "\n")
	b.WriteString("description: " + yamlQuote(truncateText(s.Purpose, 180)) + "\n")
	b.WriteString("---\n\n")
	b.WriteString(fmt.Sprintf("# %s\n\n", s.Title))
	b.WriteString(fmt.Sprintf("<Badge type=\"tip\" text=\"%d требований\" /> <Badge type=\"info\" text=\"%d сценариев\" /> · [Исходник на GitHub](%s)\n\n",
		s.RequirementCount, s.ScenarioCount, blobURL))

	if len(comps) > 0 || len(relADRs) > 0 {
		if len(comps) > 0 {
			var links []string
			for _, cid := range comps {
				links = append(links, fmt.Sprintf("[`%s`](/architecture/)", cid))
			}
			b.WriteString("**Компоненты C4:** " + strings.Join(links, ", ") + "  \n")
		}
		if len(relADRs) > 0 {
			var links []string
			for _, a := range relADRs {
				links = append(links, fmt.Sprintf("[%s](/adr/%s)", a.ID, a.ID))
			}
			b.WriteString("**Связанные ADR:** " + strings.Join(links, ", ") + "\n")
		}
		b.WriteString("\n")
	}

	b.WriteString(rewriteMarkdownForVitePress(s.BodyMarkdown, s.SrcRel, lctx))
	b.WriteString("\n")
	return b.String()
}

func buildVitePressADRIndexMD(adrs []adrDoc, stats Stats, adrReadmeMD string, lctx LinkContext) string {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("title: Реестр ADR\n")
	b.WriteString("description: Архитектурные решения Vernier (accepted и proposed) с привязкой к компонентам C4 и OpenSpec.\n")
	b.WriteString("---\n\n")
	b.WriteString("# Архитектурные решения (ADR)\n\n")
	b.WriteString(fmt.Sprintf("Всего **%d** записей ADR: <Badge type=\"tip\" text=\"%d accepted\" /> <Badge type=\"warning\" text=\"%d proposed\" />. Каждое решение привязано к компонентам C4 и возможностям OpenSpec.\n\n",
		stats.ADRCount, stats.AcceptedADRCount, stats.ProposedADRCount))

	b.WriteString("| ADR | Статус | Компоненты C4 | Возможности OpenSpec |\n")
	b.WriteString("| :--- | :--- | :--- | :--- |\n")
	for _, a := range adrs {
		var compLinks []string
		for _, cid := range a.AffectsC4 {
			compLinks = append(compLinks, fmt.Sprintf("[`%s`](/architecture/)", cid))
		}
		var capLinks []string
		for _, capName := range a.Capabilities {
			if lctx.SpecSet[capName] {
				capLinks = append(capLinks, fmt.Sprintf("[`%s`](/specs/%s)", capName, capName))
			} else {
				capLinks = append(capLinks, fmt.Sprintf("`%s`", capName))
			}
		}
		summary := ""
		if a.Summary != "" {
			summary = "<br/>" + escapeMDTableCell(truncateText(a.Summary, 140))
		}
		b.WriteString(fmt.Sprintf("| [**%s**](/adr/%s)%s | <Badge type=\"%s\" text=\"%s\" /> | %s | %s |\n",
			escapeMDTableCell(a.Title), a.ID, summary,
			adrBadgeType(a.Status), a.Status,
			strings.Join(compLinks, ", "),
			strings.Join(capLinks, ", ")))
	}
	b.WriteString("\n")

	if sec := extractMarkdownSection(adrReadmeMD, "Когда создавать запись"); sec != "" {
		b.WriteString("## Когда создавать и обновлять ADR\n\n")
		b.WriteString(rewriteMarkdownForVitePress(sec, "docs/adr/README.md", lctx))
		b.WriteString("\n")
	}

	return b.String()
}

func buildVitePressADRDetailMD(a adrDoc, lctx LinkContext) string {
	blobURL := fmt.Sprintf("https://github.com/%s/blob/main/%s", lctx.GitHubRepo, a.SrcRel)

	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("title: " + yamlQuote(a.Title) + "\n")
	b.WriteString("description: " + yamlQuote(truncateText(a.Summary, 180)) + "\n")
	b.WriteString("---\n\n")
	b.WriteString(fmt.Sprintf("# %s\n\n", a.Title))
	b.WriteString(fmt.Sprintf("<Badge type=\"%s\" text=\"%s\" /> · [Исходник на GitHub](%s)\n\n",
		adrBadgeType(a.Status), a.Status, blobURL))

	if len(a.AffectsC4) > 0 || len(a.Capabilities) > 0 {
		if len(a.AffectsC4) > 0 {
			var links []string
			for _, cid := range a.AffectsC4 {
				links = append(links, fmt.Sprintf("[`%s`](/architecture/)", cid))
			}
			b.WriteString("**Компоненты C4:** " + strings.Join(links, ", ") + "  \n")
		}
		if len(a.Capabilities) > 0 {
			var links []string
			for _, capName := range a.Capabilities {
				if lctx.SpecSet[capName] {
					links = append(links, fmt.Sprintf("[`%s`](/specs/%s)", capName, capName))
				} else {
					links = append(links, fmt.Sprintf("`%s`", capName))
				}
			}
			b.WriteString("**OpenSpec:** " + strings.Join(links, ", ") + "\n")
		}
		b.WriteString("\n")
	}

	b.WriteString(rewriteMarkdownForVitePress(a.BodyMarkdown, a.SrcRel, lctx))
	b.WriteString("\n")
	return b.String()
}
