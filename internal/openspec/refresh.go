package openspec

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

// KnowledgeGaps compares an accepted bundle with documents from one target commit.
func KnowledgeGaps(b Bundle, files map[string]string) ([]string, error) {
	var live Architecture
	if err := decode(files[manifest], &live); err != nil || len(live.Components) == 0 {
		return nil, fmt.Errorf("не удалось прочитать карту C4 в Git")
	}
	approved, adrs, caps, changes, err := collectBundleGaps(b, files)
	if err != nil {
		return nil, err
	}
	components, compChanges := componentCapabilityGaps(approved, live, caps)
	changes = append(changes, compChanges...)
	changes = appendRelationGaps(approved, live, components, changes)
	return appendGapSummary(changes, caps, components, adrs), nil
}

func collectBundleGaps(b Bundle, files map[string]string) (Architecture, []ADR, []string, []string, error) {
	var approved Architecture
	var adrs []ADR
	var caps, changes []string
	for _, f := range b.Files {
		switch {
		case f.Path == manifest:
			if err := decode(f.Body, &approved); err != nil {
				return approved, nil, nil, nil, err
			}
		case decisionPath.MatchString(f.Path):
			adr, err := parseADR(f)
			if err != nil {
				return approved, nil, nil, nil, err
			}
			adrs = append(adrs, adr)
		case strings.HasSuffix(f.Path, "/spec.md"):
			cap, specChanges, err := specRequirementGaps(f, files)
			if err != nil {
				return approved, nil, nil, nil, err
			}
			caps = appendUnique(caps, cap)
			changes = append(changes, specChanges...)
		}
	}
	return approved, adrs, caps, changes, nil
}

func specRequirementGaps(f File, files map[string]string) (string, []string, error) {
	cap := path.Base(path.Dir(f.Path))
	target := "openspec/specs/" + cap + "/spec.md"
	if body, ok := files[target]; ok {
		if _, err := requirements(File{Path: target, Body: body}, false, nil); err != nil {
			return "", nil, err
		}
	}
	baseline := requirementBlocks(files[target])
	delta := requirementBlocks(f.Body)
	reqs, err := requirements(f, true, nil)
	if err != nil {
		return "", nil, err
	}
	var changes []string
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
	return cap, changes, nil
}

func componentCapabilityGaps(approved, live Architecture, caps []string) ([]string, []string) {
	var components, changes []string
	for _, c := range approved.Components {
		for _, cap := range c.Capabilities {
			if !slices.Contains(caps, cap) {
				continue
			}
			components = appendUnique(components, c.ID)
			if !hasLiveCapability(live.Components, c.ID, cap) {
				changes = append(changes, "Проверить связь C4 "+c.ID+" с "+cap+" в "+manifest)
			}
		}
	}
	return components, changes
}

func hasLiveCapability(components []Component, id, cap string) bool {
	return slices.ContainsFunc(components, func(other Component) bool {
		return other.ID == id && slices.Contains(other.Capabilities, cap)
	})
}

func appendRelationGaps(approved, live Architecture, components, changes []string) []string {
	for _, r := range approved.Relations {
		if !slices.Contains(components, r.From) && !slices.Contains(components, r.To) {
			continue
		}
		if !hasLiveRelation(live.Relations, r) {
			link := r.From + " -> " + r.To
			if via := strings.TrimSpace(r.Via); via != "" {
				link += " (" + via + ")"
			}
			changes = appendUnique(changes, "Проверить связь C4 "+link+" в "+manifest)
		}
	}
	return changes
}

func hasLiveRelation(relations []Relation, target Relation) bool {
	wantVia := strings.TrimSpace(target.Via)
	return slices.ContainsFunc(relations, func(other Relation) bool {
		return target.From == other.From &&
			target.To == other.To &&
			wantVia == strings.TrimSpace(other.Via)
	})
}

func appendGapSummary(changes, caps, components []string, adrs []ADR) []string {
	if len(changes) == 0 {
		return changes
	}
	var decisions []string
	for _, adr := range adrs {
		if adrMatchesGap(adr, caps, components) {
			decisions = appendUnique(decisions, adr.Path)
		}
	}
	if len(components) > 0 {
		changes = append(changes, "Затронутые компоненты C4: "+strings.Join(components, ", "))
	}
	if len(decisions) > 0 {
		changes = append(changes, "Кандидаты на пересмотр: "+strings.Join(decisions, ", "))
	}
	return changes
}

func adrMatchesGap(adr ADR, caps, components []string) bool {
	return slices.ContainsFunc(adr.Capabilities, func(cap string) bool { return slices.Contains(caps, cap) }) ||
		slices.ContainsFunc(adr.Affects, func(id string) bool { return slices.Contains(components, id) })
}

// Preserve normative text and examples. Test references are added during promotion.
func requirementBlocks(body string) map[string]string {
	blocks := map[string]string{}
	var lines []string
	var key string
	var fence fenceTracker
	finish := func() {
		if key != "" {
			blocks[key] = strings.Join(lines, "\n")
		}
		key = ""
		lines = nil
	}
	for _, line := range splitLines(body) {
		s := strings.TrimSpace(line)
		if !fence.step(s) {
			switch {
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
