package openspec

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

// KnowledgeGaps compares an accepted bundle with documents from one target commit.
func KnowledgeGaps(b Bundle, files map[string]string) ([]string, error) {
	var approved, live Architecture
	if err := decode(files[manifest], &live); err != nil || len(live.Components) == 0 {
		return nil, fmt.Errorf("не удалось прочитать карту C4 в Git")
	}
	var changes, caps, components, decisions []string
	var adrs []ADR
	for _, f := range b.Files {
		switch {
		case f.Path == manifest:
			if err := decode(f.Body, &approved); err != nil {
				return nil, err
			}
		case decisionPath.MatchString(f.Path):
			adr, err := parseADR(f)
			if err != nil {
				return nil, err
			}
			adrs = append(adrs, adr)
		case strings.HasSuffix(f.Path, "/spec.md"):
			cap := path.Base(path.Dir(f.Path))
			caps = appendUnique(caps, cap)
			target := "openspec/specs/" + cap + "/spec.md"
			if body, ok := files[target]; ok {
				if _, err := requirements(File{Path: target, Body: body}, false, nil); err != nil {
					return nil, err
				}
			}
			baseline := requirementBlocks(files[target])
			delta := requirementBlocks(f.Body)
			reqs, err := requirements(f, true, nil)
			if err != nil {
				return nil, err
			}
			for _, req := range reqs {
				before, after := baseline[req.Name], delta[req.Name]
				if before == after {
					continue
				}
				action := "Добавить"
				if before != "" {
					action = "Сверить редакцию"
				}
				changes = append(changes, fmt.Sprintf("%s «%s» в %s", action, req.Name, target))
				if before != "" {
					changes = append(changes, DiffSummary(before, after)...)
				}
			}
		}
	}
	for _, c := range approved.Components {
		for _, cap := range c.Capabilities {
			if !slices.Contains(caps, cap) {
				continue
			}
			components = appendUnique(components, c.ID)
			if !slices.ContainsFunc(live.Components, func(other Component) bool {
				return other.ID == c.ID && slices.Contains(other.Capabilities, cap)
			}) {
				changes = append(changes, "Проверить связь C4 "+c.ID+" с "+cap+" в "+manifest)
			}
		}
	}
	for _, r := range approved.Relations {
		if !slices.Contains(components, r.From) && !slices.Contains(components, r.To) {
			continue
		}
		if !slices.ContainsFunc(live.Relations, func(other Relation) bool { return r.From == other.From && r.To == other.To }) {
			changes = appendUnique(changes, "Проверить связь C4 "+r.From+" -> "+r.To+" в "+manifest)
		}
	}
	if len(changes) > 0 {
		for _, adr := range adrs {
			if slices.ContainsFunc(adr.Capabilities, func(cap string) bool { return slices.Contains(caps, cap) }) ||
				slices.ContainsFunc(adr.Affects, func(id string) bool { return slices.Contains(components, id) }) {
				decisions = appendUnique(decisions, adr.Path)
			}
		}
		if len(components) > 0 {
			changes = append(changes, "Затронутые компоненты C4: "+strings.Join(components, ", "))
		}
		if len(decisions) > 0 {
			changes = append(changes, "Кандидаты на пересмотр: "+strings.Join(decisions, ", "))
		}
	}
	return changes, nil
}

// Preserve normative text and examples. Test references are added during promotion.
func requirementBlocks(body string) map[string]string {
	blocks := map[string]string{}
	var lines []string
	var key, fence string
	finish := func() {
		if key != "" {
			blocks[key] = strings.Join(lines, "\n")
		}
		key = ""
		lines = nil
	}
	for _, line := range splitLines(body) {
		s := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(s, fence) {
				fence = ""
			}
		} else {
			switch {
			case strings.HasPrefix(s, "~~~"), strings.HasPrefix(s, "```"):
				fence = s[:3]
			case strings.HasPrefix(s, "## "):
				finish()
				continue
			case strings.HasPrefix(s, "### Requirement:"):
				finish()
				key = strings.TrimSpace(strings.TrimPrefix(s, "### Requirement:"))
				continue
			case s == "", strings.HasPrefix(s, "- Test: "):
				continue
			}
		}
		if key != "" {
			lines = append(lines, strings.TrimRight(line, " \t"))
		}
	}
	finish()
	return blocks
}

// Only flag known process claims, never whole files or historical comparisons.
func GuideWarnings(files map[string]string, changes []string) []string {
	var warnings []string
	for _, rule := range []struct{ file, claim, requires string }{
		{"docs/diagrams/atlas.html", "в next реализовано сравнение без записи", ""},
		{"docs/diagrams/README.md", "первый прототип next только читает и сравнивает состояния", ""},
		{"docs/diagrams/03-execution.md", "атомарная передача прав другому исполнителю на схеме 14 пока проектируется", "consult-vs-handoff-run"},
		{"docs/diagrams/atlas.html", "схема показывает предложенную передачу с согласием получателя", "consult-vs-handoff-run"},
	} {
		if rule.requires != "" && !slices.Contains(changes, rule.requires) {
			continue
		}
		text := strings.ToLower(files[rule.file])
		if i := strings.Index(text, rule.claim); i >= 0 {
			warnings = append(warnings, fmt.Sprintf("Проверить описание в %s, строка %d: «%s»", rule.file, 1+strings.Count(text[:i], "\n"), rule.claim))
		}
	}
	return warnings
}
