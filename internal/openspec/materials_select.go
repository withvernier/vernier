package openspec

import (
	"fmt"
	"strings"
	"time"
)

const (
	embeddedDeskUIPath = "internal/desk/ui"
	uiDeskComponentID  = "ui-desk"
	mailUIComponentID  = "mail-ui"
)

func isWithinOrEqual(child, parent string) bool {
	cc, cp := cleanRelPath(child), cleanRelPath(parent)
	if cc == "" || cp == "" {
		return false
	}
	return cc == cp || strings.HasPrefix(cc, cp+"/")
}

func isEmbeddedDeskUIPath(p string) bool {
	return isWithinOrEqual(p, embeddedDeskUIPath)
}

func (l Library) hasComponent(id string) bool {
	for _, c := range l.Architecture.Components {
		if c.ID == id {
			return true
		}
	}
	return false
}

type pathCompCandidate struct {
	compID    string
	info      compMatchInfo
	contained bool
	specLen   int
}

func (l Library) matchComponentsForPath(p string) map[string]compMatchInfo {
	cleanP := cleanRelPath(p)
	if cleanP == "" {
		return nil
	}
	if isEmbeddedDeskUIPath(cleanP) {
		for _, id := range []string{uiDeskComponentID, mailUIComponentID} {
			if l.hasComponent(id) {
				return map[string]compMatchInfo{
					id: {
						partPath: p,
						codePath: embeddedDeskUIPath,
						exact:    cleanP == embeddedDeskUIPath,
					},
				}
			}
		}
	}

	var candidates []pathCompCandidate
	maxContainedLen := 0
	for _, c := range l.Architecture.Components {
		for _, code := range c.Code {
			cleanCode := cleanRelPath(code)
			if !pathOverlaps(cleanP, cleanCode) {
				continue
			}
			contained := isWithinOrEqual(cleanP, cleanCode)
			specLen := 0
			if contained {
				specLen = len(cleanCode)
				if specLen > maxContainedLen {
					maxContainedLen = specLen
				}
			}
			candidates = append(candidates, pathCompCandidate{
				compID: c.ID,
				info: compMatchInfo{
					partPath: p,
					codePath: code,
					exact:    cleanP == cleanCode,
				},
				contained: contained,
				specLen:   specLen,
			})
		}
	}
	for _, tr := range l.Architecture.Traces {
		if !l.hasComponent(tr.Component) {
			continue
		}
		testFile, _, _ := strings.Cut(strings.TrimSpace(tr.Test), "#")
		for _, rawCand := range []string{tr.File, testFile} {
			cleanCand := cleanRelPath(rawCand)
			if cleanCand == "" || cleanCand != cleanP {
				continue
			}
			if len(cleanCand) > maxContainedLen {
				maxContainedLen = len(cleanCand)
			}
			candidates = append(candidates, pathCompCandidate{
				compID: tr.Component,
				info: compMatchInfo{
					partPath: p,
					codePath: cleanCand,
					exact:    true,
				},
				contained: true,
				specLen:   len(cleanCand),
			})
		}
	}

	matched := make(map[string]compMatchInfo, len(candidates))
	for _, cand := range candidates {
		// When a path falls inside nested component roots (e.g. internal/desk and internal/desk/sql),
		// keep only the most specific containing root(s) rather than dragging in broader ancestors.
		if cand.contained && cand.specLen < maxContainedLen {
			continue
		}
		prev, exists := matched[cand.compID]
		if !exists || (!prev.exact && cand.info.exact) {
			matched[cand.compID] = cand.info
		}
	}
	return matched
}

type selectionScope struct {
	comps map[string]string
	caps  map[string]string
	adrs  map[string]string
}

func newSelectionScope() selectionScope {
	return selectionScope{
		comps: map[string]string{},
		caps:  map[string]string{},
		adrs:  map[string]string{},
	}
}

func (s selectionScope) addComp(id, reason string) {
	if _, ok := s.comps[id]; !ok {
		s.comps[id] = reason
	}
}

func (s selectionScope) addCap(name, reason string) {
	if _, ok := s.caps[name]; !ok {
		s.caps[name] = reason
	}
}

func (s selectionScope) addADR(id, reason string) {
	if _, ok := s.adrs[id]; !ok {
		s.adrs[id] = reason
	}
}

type materialQueryCtx struct {
	stage       Stage
	version     string
	paths       []string
	reqCaps     []string
	reqADRs     []string
	reqCapSet   map[string]bool
	reqADRSet   map[string]bool
	directCaps  map[string]string
	directADRs  map[string]string
	compMatch   map[string]compMatchInfo
	adrByID     map[string]DecisionDocument
	strictPaths bool
}

func (l Library) buildMaterialQueryCtx(q MaterialQuery) materialQueryCtx {
	stage := NormalizeStage(string(q.Stage))
	version := strings.TrimSpace(q.Version)
	if version == "" {
		version = "catalog"
	}
	paths := uniqueClean(q.Paths)
	reqCaps := uniqueClean(q.Capabilities)
	reqADRs := uniqueClean(q.ADRs)
	reqCapSet := make(map[string]bool, len(reqCaps))
	for _, c := range reqCaps {
		reqCapSet[c] = true
	}
	reqADRSet := make(map[string]bool, len(reqADRs))
	for _, id := range reqADRs {
		reqADRSet[id] = true
	}

	directCaps := map[string]string{}
	directADRs := map[string]string{}
	for _, p := range paths {
		if capName := specFromPath(p); capName != "" {
			directCaps[capName] = p
		}
		if adrID := adrFromPath(p); adrID != "" {
			directADRs[adrID] = p
		}
	}

	compMatch := map[string]compMatchInfo{}
	for _, p := range paths {
		for compID, info := range l.matchComponentsForPath(p) {
			prev, exists := compMatch[compID]
			if !exists || (!prev.exact && info.exact) {
				compMatch[compID] = info
			}
		}
	}

	adrByID := make(map[string]DecisionDocument, len(l.ADRs))
	for _, a := range l.ADRs {
		adrByID[a.ID] = a
	}

	hasPaths := len(paths) > 0
	return materialQueryCtx{
		stage:       stage,
		version:     version,
		paths:       paths,
		reqCaps:     reqCaps,
		reqADRs:     reqADRs,
		reqCapSet:   reqCapSet,
		reqADRSet:   reqADRSet,
		directCaps:  directCaps,
		directADRs:  directADRs,
		compMatch:   compMatch,
		adrByID:     adrByID,
		strictPaths: hasPaths && (q.PartScoped || stage != StagePlanning || (len(reqCaps) == 0 && len(reqADRs) == 0)),
	}
}

// SelectMaterials picks stage-appropriate specs, ADRs, C4 components/symbols, or test declarations from Library.
// Test references are always marked verified=false because a catalog link is not proof that a test passed.
func (l Library) SelectMaterials(q MaterialQuery) MaterialSelection {
	qc := l.buildMaterialQueryCtx(q)
	scope := l.resolveSelectionScope(qc)

	var compIDs []string
	for _, c := range l.Architecture.Components {
		if _, ok := scope.comps[c.ID]; ok {
			compIDs = append(compIDs, c.ID)
		}
	}

	sel := MaterialSelection{
		Stage:      qc.stage,
		Version:    qc.version,
		Components: compIDs,
		Items:      []Material{},
	}

	switch qc.stage {
	case StagePlanning:
		specs := l.selectSpecs(scope.caps, qc.directCaps, qc.reqCapSet, qc.compMatch, qc.version)
		adrs := l.selectADRs(scope.adrs, qc.directADRs, qc.reqADRSet, qc.compMatch, qc.version)
		sel.Items, sel.Total, sel.Omitted = balanceAndLimit(specs, adrs, q.Limit)

	case StageImplementation:
		comps := l.selectComponents(scope.comps, qc.compMatch, qc.version)
		symbols := l.selectSymbols(scope.comps, qc.compMatch, qc.paths, qc.version)
		sel.Items, sel.Total, sel.Omitted = balanceAndLimit(comps, symbols, q.Limit)

	case StageReview:
		tests := l.selectTests(scope.comps, scope.caps, qc.directCaps, qc.reqCapSet, qc.compMatch, qc.paths, qc.version)
		sel.Total = len(tests)
		if q.Limit > 0 && len(tests) > q.Limit {
			sel.Omitted = len(tests) - q.Limit
			tests = tests[:q.Limit]
		}
		sel.Items = tests
	}

	if sel.Items == nil {
		sel.Items = []Material{}
	}
	applySelectionTiering(&sel, q)
	return sel
}

func applySelectionTiering(sel *MaterialSelection, q MaterialQuery) {
	if q.Tier == "" && q.BudgetBytes <= 0 && !q.UShaped {
		if q.UpdatedAt != nil {
			for i := range sel.Items {
				if ts, ok := lookupMaterialTime(sel.Items[i], q.UpdatedAt); ok {
					sel.Items[i].Freshness = ClassifyFreshness(ts, q.Now)
				} else if sel.Items[i].Path != "" || sel.Items[i].Kind == "component" {
					sel.Items[i].Freshness = ClassifyFreshness(time.Time{}, q.Now)
				}
			}
		}
		return
	}
	tier := NormalizeTier(q.Tier)
	budget := q.BudgetBytes
	if budget == 0 && (strings.TrimSpace(q.Tier) != "" || q.UShaped) {
		budget = DefaultMaterialBudgetBytes
	}
	sel.Tier = tier
	sel.BudgetBytes = budget
	before := len(sel.Items)
	sel.Items, sel.UsedBytes = ApplyMaterialTiers(sel.Items, MaterialTierOptions{
		Tier:        tier,
		BudgetBytes: budget,
		UpdatedAt:   q.UpdatedAt,
		Now:         q.Now,
		UShaped:     q.UShaped || q.Tier != "",
	})
	sel.Omitted += before - len(sel.Items)
}

func (l Library) resolveSelectionScope(qc materialQueryCtx) selectionScope {
	scope := newSelectionScope()
	hasPaths := len(qc.paths) > 0
	switch {
	case hasPaths && len(qc.compMatch) > 0:
		l.selectScopeByMatchedPaths(scope, qc)
	case hasPaths && len(qc.compMatch) == 0:
		l.selectScopeByUnmatchedPaths(scope, qc)
	case len(qc.reqCaps) > 0 || len(qc.reqADRs) > 0:
		l.selectScopeByRequested(scope, qc)
	default:
		// Unscoped project-level fallback (e.g. initial planning before parts or OpenSpec bundle exist).
		for _, c := range l.Architecture.Components {
			scope.addComp(c.ID, "компонент из карты C4 проекта")
		}
		for _, s := range l.Specs {
			scope.addCap(s.Name, "спецификация из каталога OpenSpec проекта")
		}
		for _, a := range l.ADRs {
			scope.addADR(a.ID, "архитектурное решение из каталога проекта")
		}
	}
	return scope
}

func (l Library) selectScopeByMatchedPaths(scope selectionScope, qc materialQueryCtx) {
	for _, c := range l.Architecture.Components {
		info, ok := qc.compMatch[c.ID]
		if !ok {
			continue
		}
		scope.addComp(c.ID, fmt.Sprintf("путь части %s совпадает с кодом компонента C4 %s (%s)", info.partPath, c.ID, info.codePath))
		for _, capName := range c.Capabilities {
			if qc.reqCapSet[capName] {
				scope.addCap(capName, fmt.Sprintf("спецификация %s из плана OpenSpec и компонента C4 %s (путь %s)", capName, c.ID, info.partPath))
			} else {
				scope.addCap(capName, fmt.Sprintf("компонент C4 %s (путь %s) реализует %s", c.ID, info.partPath, capName))
			}
		}
	}
	for capName, p := range qc.directCaps {
		scope.caps[capName] = fmt.Sprintf("путь части %s указывает на спецификацию %s", p, capName)
	}
	for adrID, p := range qc.directADRs {
		scope.adrs[adrID] = fmt.Sprintf("путь части %s указывает на %s", p, adrID)
	}
	for _, c := range l.Architecture.Components {
		for _, capName := range c.Capabilities {
			if p, ok := qc.directCaps[capName]; ok {
				scope.addComp(c.ID, fmt.Sprintf("компонент C4 реализует спецификацию %s (путь части %s)", capName, p))
				break
			}
		}
	}
	for adrID, p := range qc.directADRs {
		if a, ok := qc.adrByID[adrID]; ok {
			for _, compID := range a.Affects {
				scope.addComp(compID, fmt.Sprintf("компонент C4 указан в %s (путь части %s)", adrID, p))
			}
		}
	}
	if !qc.strictPaths {
		for _, capName := range qc.reqCaps {
			scope.addCap(capName, "спецификация указана в плане OpenSpec")
		}
		for _, adrID := range qc.reqADRs {
			scope.addADR(adrID, "ADR указан в предложении OpenSpec")
		}
	}
	for _, a := range l.ADRs {
		for _, compID := range a.Affects {
			if info, ok := qc.compMatch[compID]; ok {
				if qc.reqADRSet[a.ID] {
					scope.adrs[a.ID] = fmt.Sprintf("указан в предложении OpenSpec и затрагивает компонент C4 %s (путь %s)", compID, info.partPath)
				} else {
					scope.addADR(a.ID, fmt.Sprintf("затрагивает компонент C4 %s (путь %s)", compID, info.partPath))
				}
				break
			}
		}
		for _, capName := range a.Capabilities {
			if _, ok := scope.caps[capName]; ok {
				if qc.reqADRSet[a.ID] {
					scope.addADR(a.ID, fmt.Sprintf("указан в предложении OpenSpec и связан со спецификацией %s", capName))
				} else {
					scope.addADR(a.ID, fmt.Sprintf("связан со спецификацией %s", capName))
				}
				break
			}
		}
	}
}

func (l Library) selectScopeByUnmatchedPaths(scope selectionScope, qc materialQueryCtx) {
	for capName, p := range qc.directCaps {
		scope.addCap(capName, fmt.Sprintf("путь части %s указывает на спецификацию %s", p, capName))
	}
	for adrID, p := range qc.directADRs {
		scope.addADR(adrID, fmt.Sprintf("путь части %s указывает на %s", p, adrID))
	}
	if !qc.strictPaths {
		for _, capName := range qc.reqCaps {
			scope.addCap(capName, "спецификация указана в плане OpenSpec")
		}
		for _, adrID := range qc.reqADRs {
			scope.addADR(adrID, "ADR указан в предложении OpenSpec")
		}
	}
	for _, a := range l.ADRs {
		if _, ok := scope.adrs[a.ID]; ok {
			for _, compID := range a.Affects {
				scope.addComp(compID, fmt.Sprintf("компонент C4 указан в %s", a.ID))
			}
		}
		for _, capName := range a.Capabilities {
			if _, ok := scope.caps[capName]; ok {
				scope.addADR(a.ID, fmt.Sprintf("связан со спецификацией %s", capName))
				break
			}
		}
	}
	for _, c := range l.Architecture.Components {
		for _, capName := range c.Capabilities {
			if _, ok := scope.caps[capName]; ok {
				scope.addComp(c.ID, fmt.Sprintf("компонент C4 реализует спецификацию %s", capName))
				break
			}
		}
	}
}

func (l Library) selectScopeByRequested(scope selectionScope, qc materialQueryCtx) {
	for _, capName := range qc.reqCaps {
		scope.addCap(capName, "спецификация указана в плане OpenSpec")
	}
	for _, adrID := range qc.reqADRs {
		scope.addADR(adrID, "ADR указан в предложении OpenSpec")
		if a, ok := qc.adrByID[adrID]; ok {
			for _, compID := range a.Affects {
				scope.addComp(compID, fmt.Sprintf("компонент C4 затронут решением %s", adrID))
			}
			if len(qc.reqCaps) == 0 {
				for _, capName := range a.Capabilities {
					scope.addCap(capName, fmt.Sprintf("спецификация связана с %s", adrID))
				}
			}
		}
	}
	for _, c := range l.Architecture.Components {
		for _, capName := range c.Capabilities {
			if _, ok := scope.caps[capName]; ok {
				scope.addComp(c.ID, fmt.Sprintf("компонент C4 реализует спецификацию %s", capName))
				break
			}
		}
	}
	for _, a := range l.ADRs {
		for _, capName := range a.Capabilities {
			if _, ok := scope.caps[capName]; ok {
				scope.addADR(a.ID, fmt.Sprintf("связан со спецификацией %s", capName))
				break
			}
		}
		for _, compID := range a.Affects {
			if _, ok := scope.comps[compID]; ok {
				scope.addADR(a.ID, fmt.Sprintf("затрагивает компонент C4 %s", compID))
				break
			}
		}
	}
}
