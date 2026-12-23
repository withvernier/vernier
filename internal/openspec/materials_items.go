package openspec

import (
	"fmt"
	"slices"
	"strings"

	"github.com/yuin/goldmark/ast"
)

func (l Library) selectSpecs(selectedCaps, directCaps map[string]string, reqCapSet map[string]bool, compMatch map[string]compMatchInfo, version string) []Material {
	var ranked []rankedMaterial
	for _, s := range l.Specs {
		reason, ok := selectedCaps[s.Name]
		if !ok {
			continue
		}
		rank := 2
		if _, direct := directCaps[s.Name]; direct {
			rank = 0
		} else if reqCapSet[s.Name] {
			rank = 0
			if len(compMatch) > 0 && !strings.Contains(reason, "компонента C4") {
				rank = 1
			}
		}
		var reqNames []string
		for _, r := range s.Requirements {
			reqNames = append(reqNames, r.Name)
			if len(reqNames) == 6 {
				break
			}
		}
		if len(reqNames) == 0 && strings.TrimSpace(s.Body) != "" {
			reqNames = materialExtractSpecRequirements(s.Body, 6)
		}
		ranked = append(ranked, rankedMaterial{
			rank: rank,
			item: Material{
				Kind:         "spec",
				ID:           s.Name,
				Title:        "Спецификация " + s.Name,
				Path:         s.Path,
				Requirements: reqNames,
				Reason:       reason,
				Version:      version,
				Open:         "spec show " + s.Name,
				Body:         s.Body,
			},
		})
	}
	return sortRanked(ranked)
}

func (l Library) selectADRs(selectedADRs, directADRs map[string]string, reqADRSet map[string]bool, compMatch map[string]compMatchInfo, version string) []Material {
	var ranked []rankedMaterial
	for _, raw := range l.ADRs {
		reason, ok := selectedADRs[raw.ID]
		if !ok {
			continue
		}
		a := materialResolveADRDoc(raw)
		affectsMatched := slices.ContainsFunc(a.Affects, func(id string) bool { _, ok := compMatch[id]; return ok })
		rank := 3
		switch {
		case directADRs[a.ID] != "":
			rank = 0
		case reqADRSet[a.ID] && affectsMatched:
			rank = 0
		case reqADRSet[a.ID]:
			rank = 1
		case affectsMatched:
			rank = 2
		}
		ranked = append(ranked, rankedMaterial{
			rank: rank,
			item: Material{
				Kind:         "adr",
				ID:           a.ID,
				Title:        a.ID + ": " + a.Title,
				Path:         a.Path,
				Status:       a.Status,
				Capabilities: slices.Clone(a.Capabilities),
				Reason:       reason,
				Version:      version,
				Open:         "adr show " + a.ID,
				Body:         a.Body,
			},
		})
	}
	return sortRanked(ranked)
}

func (l Library) selectComponents(selectedComps map[string]string, compMatch map[string]compMatchInfo, version string) []Material {
	var ranked []rankedMaterial
	for _, c := range l.Architecture.Components {
		reason, ok := selectedComps[c.ID]
		if !ok {
			continue
		}
		var rels []string
		for _, r := range l.Architecture.Relations {
			if r.From == c.ID || r.To == c.ID {
				rels = append(rels, materialFormatRelation(r))
				if len(rels) == 6 {
					break
				}
			}
		}
		rank := 1
		if info, matched := compMatch[c.ID]; matched && info.exact {
			rank = 0
		}
		ranked = append(ranked, rankedMaterial{
			rank: rank,
			item: Material{
				Kind:         "component",
				ID:           c.ID,
				Title:        c.ID + " — " + c.Name,
				Component:    c.ID,
				Container:    c.Container,
				Code:         slices.Clone(c.Code),
				Capabilities: slices.Clone(c.Capabilities),
				Relations:    rels,
				Reason:       reason,
				Version:      version,
				Open:         "arch trace " + c.ID,
			},
		})
	}
	return sortRanked(ranked)
}

func materialFormatRelation(r Relation) string {
	via := strings.TrimSpace(r.Via)
	if via != "" {
		return fmt.Sprintf("%s -> %s [%s]: %s", r.From, r.To, via, r.Label)
	}
	return fmt.Sprintf("%s -> %s: %s", r.From, r.To, r.Label)
}

func materialMergeTestMetadata(dst *Material, src Material) {
	if dst.Component == "" && src.Component != "" {
		dst.Component = src.Component
	}
	if dst.Requirement == "" && src.Requirement != "" {
		dst.Requirement = src.Requirement
	}
	if dst.Scenario == "" && src.Scenario != "" {
		dst.Scenario = src.Scenario
	}
}

func (l Library) selectSymbols(selectedComps map[string]string, compMatch map[string]compMatchInfo, paths []string, version string) []Material {
	var ranked []rankedMaterial
	for _, tr := range l.Architecture.Traces {
		if _, ok := selectedComps[tr.Component]; !ok {
			continue
		}
		rank := 1
		reason := fmt.Sprintf("трасса C4 компонента %s", tr.Component)
		if info, matched := compMatch[tr.Component]; matched {
			reason = fmt.Sprintf("трасса C4 компонента %s (путь части %s)", tr.Component, info.partPath)
		}
		for _, p := range paths {
			if isEmbeddedDeskUIPath(p) && tr.Component != mailUIComponentID {
				continue
			}
			if pathOverlaps(p, tr.File) {
				rank = 0
				reason = fmt.Sprintf("трасса C4 компонента %s: файл %s совпадает с путём части %s", tr.Component, tr.File, p)
				break
			}
		}
		ranked = append(ranked, rankedMaterial{
			rank: rank,
			item: Material{
				Kind:      "symbol",
				ID:        tr.File + "#" + tr.Symbol,
				Title:     tr.Symbol + " (" + tr.File + ")",
				Path:      tr.File,
				Component: tr.Component,
				Symbol:    tr.Symbol,
				Reason:    reason,
				Version:   version,
				Open:      tr.File,
			},
		})
	}
	sorted := sortRanked(ranked)
	seen := make(map[string]bool, len(sorted))
	dedup := make([]Material, 0, len(sorted))
	for _, item := range sorted {
		if seen[item.ID] {
			continue
		}
		seen[item.ID] = true
		dedup = append(dedup, item)
	}
	return dedup
}

func (l Library) selectTests(selectedComps, selectedCaps, directCaps map[string]string, reqCapSet map[string]bool, compMatch map[string]compMatchInfo, paths []string, version string) []Material {
	ranked := l.selectTraceTests(selectedComps, paths, version)
	ranked = append(ranked, l.selectSpecTests(selectedComps, selectedCaps, directCaps, reqCapSet, compMatch, paths, version)...)

	sorted := sortRanked(ranked)
	indexByID := make(map[string]int, len(sorted))
	dedup := make([]Material, 0, len(sorted))
	for _, item := range sorted {
		if idx, exists := indexByID[item.ID]; exists {
			materialMergeTestMetadata(&dedup[idx], item)
			continue
		}
		indexByID[item.ID] = len(dedup)
		dedup = append(dedup, item)
	}
	return dedup
}

func findOverlappingPath(paths []string, file string) (string, bool) {
	for _, p := range paths {
		if pathOverlaps(p, file) {
			return p, true
		}
	}
	return "", false
}

func (l Library) selectTraceTests(selectedComps map[string]string, paths []string, version string) []rankedMaterial {
	var ranked []rankedMaterial
	for _, tr := range l.Architecture.Traces {
		if _, ok := selectedComps[tr.Component]; !ok || strings.TrimSpace(tr.Test) == "" {
			continue
		}
		file, _, _ := strings.Cut(tr.Test, "#")
		rank := 1
		reason := fmt.Sprintf("ссылка на тест в трассе C4 компонента %s (%s#%s)", tr.Component, tr.File, tr.Symbol)
		if p, ok := findOverlappingPath(paths, tr.File); ok {
			rank = 0
			reason = fmt.Sprintf("ссылка на тест в трассе C4 для %s#%s (путь части %s)", tr.File, tr.Symbol, p)
		} else if p, ok := findOverlappingPath(paths, file); ok {
			rank = 0
			reason = fmt.Sprintf("ссылка на тест в трассе C4 компонента %s (путь части %s)", tr.Component, p)
		}
		ranked = append(ranked, rankedMaterial{
			rank: rank,
			item: Material{
				Kind:      "test",
				ID:        tr.Test,
				Title:     tr.Test,
				Path:      file,
				Component: tr.Component,
				Verified:  new(false),
				Note:      unverifiedTestNote,
				Reason:    reason,
				Version:   version,
				Open:      file,
			},
		})
	}
	return ranked
}

func (l Library) selectSpecTests(selectedComps, selectedCaps, directCaps map[string]string, reqCapSet map[string]bool, compMatch map[string]compMatchInfo, paths []string, version string) []rankedMaterial {
	ownedByUnmatched := func(file string) bool {
		if len(compMatch) == 0 {
			return false
		}
		if _, ok := findOverlappingPath(paths, file); ok {
			return false
		}
		owners := l.matchComponentsForPath(file)
		if len(owners) == 0 {
			return false
		}
		for compID := range owners {
			if _, ok := selectedComps[compID]; ok {
				return false
			}
		}
		return true
	}

	var ranked []rankedMaterial
	for _, s := range l.Specs {
		if _, ok := selectedCaps[s.Name]; !ok {
			continue
		}
		_, directSpec := directCaps[s.Name]
		for _, req := range s.Requirements {
			for _, sc := range req.Scenarios {
				for _, ref := range sc.Tests {
					file, _, _ := strings.Cut(ref, "#")
					if !directSpec && ownedByUnmatched(file) {
						continue
					}
					_, inPaths := findOverlappingPath(paths, file)
					rank := 5
					switch {
					case reqCapSet[s.Name] && inPaths:
						rank = 2
					case inPaths:
						rank = 3
					case reqCapSet[s.Name]:
						rank = 4
					}
					ranked = append(ranked, rankedMaterial{
						rank: rank,
						item: Material{
							Kind:        "test",
							ID:          ref,
							Title:       ref,
							Path:        file,
							Requirement: req.Name,
							Scenario:    sc.Name,
							Verified:    new(false),
							Note:        unverifiedTestNote,
							Reason:      fmt.Sprintf("ссылка на тест в сценарии OpenSpec %s: %s / %s", s.Name, req.Name, sc.Name),
							Version:     version,
							Open:        file,
						},
					})
				}
			}
		}
	}
	return ranked
}

func materialExtractSpecRequirements(body string, limit int) []string {
	if limit <= 0 {
		return nil
	}
	doc := materialParseMarkdown(body, true)
	var out []string
	seen := make(map[string]bool)
	inReqs := false
	for node := doc.root.FirstChild(); node != nil; node = node.NextSibling() {
		h, ok := node.(*ast.Heading)
		if !ok {
			continue
		}
		text := materialHeadingLinesText(h, doc.src)
		switch h.Level {
		case 1:
			inReqs = false
		case 2:
			inReqs = text == "Requirements" || text == "ADDED Requirements" || text == "MODIFIED Requirements"
		case 3:
			if !inReqs {
				continue
			}
			name, hasPrefix := strings.CutPrefix(text, "Requirement:")
			name = strings.TrimSpace(name)
			if !hasPrefix || name == "" || seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, name)
			if len(out) == limit {
				return out
			}
		}
	}
	return out
}

func materialResolveADRDoc(a DecisionDocument) DecisionDocument {
	if strings.TrimSpace(a.Body) == "" ||
		(strings.TrimSpace(a.Title) != "" && strings.TrimSpace(a.Status) != "" && len(a.Capabilities) > 0 && len(a.Affects) > 0) {
		return a
	}
	parsed, err := materialParseADRBody(a.ID, a.Body)
	if err != nil {
		return a
	}
	if strings.TrimSpace(a.Title) == "" {
		a.Title = parsed.Title
	}
	if strings.TrimSpace(a.Status) == "" {
		a.Status = parsed.Status
	}
	if len(a.Capabilities) == 0 {
		a.Capabilities = parsed.Capabilities
	}
	if len(a.Affects) == 0 {
		a.Affects = parsed.Affects
	}
	return a
}
