package agentcli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"vernier/internal/openspec"
)

const contextMaterialsLimit = 8

type contextMaterialsOptions struct {
	tier        string
	budgetBytes int
	now         time.Time
}

type deskMaterialHint struct {
	material openspec.Material
	extra    object
}

func shortRef(s string) string {
	if len(s) <= 12 {
		return s
	}
	return s[:12]
}

func currentPlanReview(t task) *review {
	if t.Request == 0 {
		return nil
	}
	for i := range t.History {
		r := &t.History[i]
		if r.Key == "" && t.current(*r) {
			return r
		}
	}
	return nil
}

func otherPartKeys(t task, active string) []string {
	var others []string
	for _, p := range t.Parts {
		if p.Key != active {
			others = append(others, p.Key)
		}
	}
	return others
}

// focusPart resolves the single part in focus: explicit --part, active checkout run,
// single active run, single unfinished part, or single review part.
func focusPart(t task, step object, requested string) (*part, []string, error) {
	if requested != "" {
		if !partKey.MatchString(requested) {
			return nil, nil, errors.New("укажите часть задачи в виде R1")
		}
		for i := range t.Parts {
			if t.Parts[i].Key == requested {
				p := t.Parts[i]
				return &p, otherPartKeys(t, p.Key), nil
			}
		}
		return nil, nil, fmt.Errorf("часть %s не найдена в %s", requested, t.key())
	}

	if resumeID, ok := step["resume"].(int64); ok && resumeID > 0 {
		for _, u := range t.Runs {
			if u.ID == resumeID {
				for i := range t.Parts {
					if t.Parts[i].Key == u.Part {
						p := t.Parts[i]
						return &p, otherPartKeys(t, p.Key), nil
					}
				}
			}
		}
	}

	if t.State == "needs_plan" || t.State == "plan_return" || t.State == "plan_review" || t.Kind == "group" {
		return nil, nil, nil
	}

	// Single unfinished part with an active run on the current plan.
	var runParts []part
	for _, p := range t.Parts {
		if !p.unfinished() {
			continue
		}
		if slices.ContainsFunc(t.Runs, func(u binding) bool { return u.Plan == t.Plan && u.Part == p.Key }) {
			runParts = append(runParts, p)
		}
	}
	if len(runParts) == 1 {
		p := runParts[0]
		return &p, otherPartKeys(t, p.Key), nil
	}

	// Single unfinished part overall (e.g. R1 accepted, R2 active).
	var unfinished []part
	for _, p := range t.Parts {
		if p.unfinished() {
			unfinished = append(unfinished, p)
		}
	}
	if len(unfinished) == 1 {
		p := unfinished[0]
		return &p, otherPartKeys(t, p.Key), nil
	}

	// If nothing is unfinished, focus a single part awaiting review.
	if len(unfinished) == 0 {
		var inReview []part
		for _, p := range t.Parts {
			if p.State == "review" {
				inReview = append(inReview, p)
			}
		}
		if len(inReview) == 1 {
			p := inReview[0]
			return &p, otherPartKeys(t, p.Key), nil
		}
	}

	if len(t.Parts) == 1 {
		p := t.Parts[0]
		return &p, nil, nil
	}
	return nil, nil, nil
}

func contextStage(t task, step object, focus *part) openspec.Stage {
	switch t.State {
	case "needs_plan", "plan_return", "plan_review":
		return openspec.StagePlanning
	case "checks_due", "merge_due", "evidence_complete":
		return openspec.StageReview
	}
	if t.Kind == "group" {
		return openspec.StagePlanning
	}
	if focus != nil {
		if focus.State == "review" || focus.State == "accepted" {
			return openspec.StageReview
		}
		if focus.unfinished() {
			return openspec.StageImplementation
		}
	}
	switch step["next"] {
	case "plan", "wait_plan", "children":
		return openspec.StagePlanning
	case "wait_result", "checks", "developer_merge", "done":
		return openspec.StageReview
	default:
		return openspec.StageImplementation
	}
}

func attachUsageSpecs(out object, lib *openspec.Library, components []string, version, tier string, budget, usedBytes int) int {
	if lib == nil || len(components) == 0 {
		return usedBytes
	}
	specs := lib.SelectUsageSpecs(components, version)
	if len(specs) == 0 {
		return usedBytes
	}
	rows := make([]object, 0, len(specs))
	for _, s := range specs {
		row := object{"id": s.ID, "dependency": s.Dependency, "title": s.Title, "path": s.Path, "summary": s.Summary}
		if s.DepVersion != "" {
			row["dependency_version"] = s.DepVersion
		}
		rem, gBytes, body := max(0, budget-usedBytes), 0, strings.TrimSpace(s.Body)
		for _, g := range s.Guidelines {
			gBytes += len(g)
		}
		useL2 := body != "" && (tier == openspec.TierL2 || (tier == openspec.TierAuto && len(s.Guidelines) == 0 && (budget <= 0 || len(body) <= rem)))
		useL1 := !useL2 && (tier == openspec.TierL1 || (tier == openspec.TierAuto && len(s.Guidelines) > 0 && (budget <= 0 || gBytes <= rem)))
		if useL2 || useL1 {
			row["components"], row["reason"], row["source"], row["version"] = s.Components, s.Reason, s.Source, s.Version
		}
		switch {
		case useL2:
			row["tier"], row["body"] = openspec.TierL2, body
			usedBytes += len(body)
		case useL1 && len(s.Guidelines) > 0:
			row["tier"], row["guidelines"] = openspec.TierL1, s.Guidelines
			usedBytes += gBytes
		case useL1 && body != "":
			ex := excerpt(body, 400)
			row["tier"], row["body"] = openspec.TierL1, ex
			usedBytes += len(ex)
		default:
			row["tier"] = openspec.TierL0
			usedBytes += len(s.Title) + len(s.Summary)
		}
		rows = append(rows, row)
	}
	out["usage_specs"] = rows
	return usedBytes
}

func materialObject(m openspec.Material) object {
	row := object{
		"kind":    m.Kind,
		"title":   m.Title,
		"reason":  m.Reason,
		"version": m.Version,
		"open":    m.Open,
	}
	if m.ID != "" {
		row["id"] = m.ID
	}
	if m.Path != "" {
		row["path"] = m.Path
	}
	if m.Component != "" {
		row["component"] = m.Component
	}
	if m.Container != "" {
		row["container"] = m.Container
	}
	if m.Symbol != "" {
		row["symbol"] = m.Symbol
	}
	if m.Tier != openspec.TierL0 {
		if len(m.Code) > 0 {
			row["code"] = m.Code
		}
		if len(m.Capabilities) > 0 {
			row["capabilities"] = m.Capabilities
		}
		if len(m.Relations) > 0 {
			row["relations"] = m.Relations
		}
		if len(m.Requirements) > 0 {
			row["requirements"] = m.Requirements
		}
	}
	if m.Requirement != "" {
		row["requirement"] = m.Requirement
	}
	if m.Scenario != "" {
		row["scenario"] = m.Scenario
	}
	if m.Status != "" {
		row["status"] = m.Status
	}
	if m.Verified != nil {
		row["verified"] = *m.Verified
	}
	if m.Note != "" {
		row["note"] = m.Note
	}
	if m.Tier != "" {
		row["tier"] = m.Tier
	}
	if m.Freshness != "" {
		row["freshness"] = m.Freshness
	}
	if m.Content != "" {
		row["content"] = m.Content
	}
	if m.Truncated {
		row["truncated"] = true
	}
	return row
}

func (c client) contextSourceHints(s state, t task, parts []part) []deskMaterialHint {
	var out []deskMaterialHint
	seen := map[string]bool{}
	for _, p := range parts {
		if p.Source == 0 {
			continue
		}
		key := fmt.Sprintf("%s:%d", p.Key, p.Source)
		if seen[key] {
			continue
		}
		seen[key] = true
		mat := openspec.Material{
			Kind:    "source",
			ID:      fmt.Sprintf("source-%d", p.Source),
			Title:   fmt.Sprintf("Источник #%d", p.Source),
			Reason:  fmt.Sprintf("закреплённый источник для части %s", p.Key),
			Version: "unavailable",
			Open:    fmt.Sprintf("show %s", t.key()),
			Pinned:  true,
		}
		available := false
		for _, src := range s.Data.Sources {
			if src.ID != p.Source {
				continue
			}
			available = true
			if strings.TrimSpace(src.Title) != "" {
				mat.Title = excerpt(src.Title, 140)
			}
			switch {
			case src.Revision != "" && src.Digest != "":
				mat.Version = fmt.Sprintf("source rev %s (%s)", src.Revision, shortRef(src.Digest))
			case src.Revision != "":
				mat.Version = fmt.Sprintf("source rev %s", src.Revision)
			case src.Digest != "":
				mat.Version = fmt.Sprintf("source %s", shortRef(src.Digest))
			default:
				mat.Version = fmt.Sprintf("source #%d", src.ID)
			}
			break
		}
		out = append(out, deskMaterialHint{
			material: mat,
			extra:    object{"part": p.Key, "available": available},
		})
	}
	return out
}

func (c client) contextEvidence(t task, git object, focus *part) []object {
	gitStatusByPart := map[string]string{}
	if commits, ok := git["commits"].([]object); ok {
		for _, row := range commits {
			partName, _ := row["part"].(string)
			status, _ := row["status"].(string)
			if partName != "" && status != "" {
				gitStatusByPart[partName] = status
			}
		}
	}

	var targets []part
	if focus != nil {
		targets = []part{*focus}
	} else {
		for _, p := range t.Parts {
			if p.State == "review" || p.State == "accepted" || p.Request > 0 {
				targets = append(targets, p)
			}
		}
	}

	evidence := []object{}
	for _, p := range targets {
		var rev *review
		for i := range t.History {
			r := &t.History[i]
			if r.Key == p.Key && r.ID == p.Request && t.current(*r) {
				rev = r
				break
			}
		}
		if rev != nil {
			sha := rev.Commits[t.Repo]
			if sha == "" {
				sha = p.Commits[t.Repo]
			}
			status := rev.Decision
			reason := fmt.Sprintf("записанная подача результата и решение приёмки части %s", p.Key)
			if status == "" {
				status = "pending"
				reason = fmt.Sprintf("записанная подача результата части %s (ожидает приёмки)", p.Key)
			}
			ver := fmt.Sprintf("plan v%d, review #%d", rev.Plan, rev.ID)
			if sha != "" {
				ver += ", git:" + shortRef(sha)
			}
			item := object{
				"kind":    "evidence",
				"part":    p.Key,
				"request": rev.ID,
				"title":   fmt.Sprintf("Подача %s (#review-%d)", p.Key, rev.ID),
				"status":  status,
				"reason":  reason,
				"version": ver,
				"open":    fmt.Sprintf("review %d", rev.ID),
				"url":     c.link("review", rev.ID),
			}
			if strings.TrimSpace(rev.Body) != "" {
				item["report"] = excerpt(rev.Body, 240)
			}
			if strings.TrimSpace(rev.Reason) != "" {
				item["decision_reason"] = excerpt(rev.Reason, 200)
			}
			if sha != "" {
				item["commit"] = sha
			}
			if strings.TrimSpace(rev.Proof) != "" {
				item["git_proof"] = rev.Proof
			}
			if gs := gitStatusByPart[p.Key]; gs != "" {
				item["git_status"] = gs
			}
			evidence = append(evidence, item)
			continue
		}
		if sha := p.Commits[t.Repo]; sha != "" {
			item := object{
				"kind":    "evidence",
				"part":    p.Key,
				"title":   fmt.Sprintf("Коммит %s (%s)", p.Key, shortRef(sha)),
				"status":  p.State,
				"commit":  sha,
				"reason":  fmt.Sprintf("записанный коммит части %s", p.Key),
				"version": "git:" + shortRef(sha),
				"open":    fmt.Sprintf("show %s", t.key()),
			}
			if gs := gitStatusByPart[p.Key]; gs != "" {
				item["git_status"] = gs
			}
			evidence = append(evidence, item)
		}
	}
	return evidence
}

func (c client) contextMaterials(s state, t task, step, git object, gitLib *openspec.Library, gitVersion, catalogWarning string, focus *part, otherParts []string) object {
	return c.contextMaterialsWithOptions(context.Background(), s, t, step, git, gitLib, gitVersion, catalogWarning, focus, otherParts, contextMaterialsOptions{
		tier: openspec.TierAuto,
	})
}

func (c client) contextMaterialsWithOptions(ctx context.Context, s state, t task, step, git object, gitLib *openspec.Library, gitVersion, catalogWarning string, focus *part, otherParts []string, opts contextMaterialsOptions) object {
	stage := contextStage(t, step, focus)
	tier := openspec.NormalizeTier(opts.tier)
	budget := opts.budgetBytes
	if budget <= 0 {
		budget = openspec.DefaultMaterialBudgetBytes
	}

	paths, sourceParts, partScoped := contextMaterialScope(t, focus)
	bundle := currentPlanBundle(t)
	scope := bundle.Scope()

	lib, libVersion := gitLib, gitVersion
	if lib == nil && bundle != nil {
		if bl, err := bundle.Library(); err == nil {
			lib = &bl
			libVersion = fmt.Sprintf("plan v%d", t.Plan)
		}
	}

	deskHints := c.buildDeskMaterialHints(s, t, stage, focus, sourceParts)
	total := len(deskHints)
	var catMats []openspec.Material
	var sel openspec.MaterialSelection
	if lib != nil {
		deskReserve := min(len(deskHints), 2)
		catLimit := contextMaterialsLimit - deskReserve
		if catLimit < 1 {
			catLimit = contextMaterialsLimit
		}
		sel = lib.SelectMaterials(openspec.MaterialQuery{
			Stage:        stage,
			Paths:        paths,
			Capabilities: scope.Capabilities,
			ADRs:         scope.ADRs,
			PartScoped:   partScoped,
			Version:      libVersion,
			Limit:        catLimit,
		})
		total += sel.Total
		catMats = append(catMats, sel.Items...)
	}

	// Supplement planning with bundle-only ADRs not yet on the target branch.
	if stage == openspec.StagePlanning && gitLib != nil && bundle != nil {
		catMats, total = appendBundlePlanningADRs(t, stage, bundle, paths, scope.Capabilities, scope.ADRs, partScoped, catMats, total)
	}

	selected, extraByKey := mergeContextMaterials(deskHints, catMats)
	repoRoot, gitHead := resolveContextRepoRoot(s, t, git)
	updatedAt := resolveMaterialUpdatedAt(ctx, repoRoot, gitHead, selected)
	tiered, usedBytes := openspec.ApplyMaterialTiers(selected, openspec.MaterialTierOptions{
		Tier:        tier,
		BudgetBytes: budget,
		UpdatedAt:   updatedAt,
		Now:         opts.now,
		UShaped:     true,
	})
	items, usedBytes := formatMaterialItems(tiered, extraByKey, tier, usedBytes)

	out := object{
		"stage":        string(stage),
		"tier":         tier,
		"budget_bytes": budget,
		"used_bytes":   usedBytes,
		"items":        items,
		"total":        total,
		"omitted":      max(0, total-len(items)),
	}
	if tier == openspec.TierL0 {
		out["index_only"] = true
	}
	if focus != nil {
		out["part"] = focus.Key
		if criterion := strings.TrimSpace(strings.ReplaceAll(focus.Text, "\r\n", "\n")); criterion != "" && tier != openspec.TierL0 {
			out["criterion"] = criterion
		}
		if len(focus.Paths) > 0 && tier != openspec.TierL0 {
			out["paths"] = focus.Paths
		}
	}
	if len(otherParts) > 0 {
		out["other_parts"] = otherParts
	}
	if len(sel.Components) > 0 {
		out["components"] = sel.Components
		usedBytes = attachUsageSpecsForTier(out, lib, sel.Components, libVersion, tier, budget, usedBytes)
		out["used_bytes"] = usedBytes
	}
	if libVersion != "" {
		out["source"] = libVersion
	} else {
		out["source"] = "desk"
	}
	if catalogWarning != "" {
		out["catalog_warning"] = catalogWarning
	}
	if stage == openspec.StageReview {
		out["evidence"] = formatContextEvidence(c.contextEvidence(t, git, focus), tier)
	}
	return out
}

func (c client) buildDeskMaterialHints(s state, t task, stage openspec.Stage, focus *part, sourceParts []part) []deskMaterialHint {
	var deskItems []deskMaterialHint
	switch stage {
	case openspec.StagePlanning:
		deskItems = c.contextSourceHints(s, t, sourceParts)
	case openspec.StageImplementation:
		if focus != nil && strings.TrimSpace(focus.Text) != "" {
			deskItems = append(deskItems, deskMaterialHint{
				material: openspec.Material{
					Kind:    "criterion",
					ID:      focus.Key,
					Title:   excerpt(focus.Text, 160),
					Body:    strings.TrimSpace(strings.ReplaceAll(focus.Text, "\r\n", "\n")),
					Reason:  fmt.Sprintf("критерий активной части %s", focus.Key),
					Version: fmt.Sprintf("plan v%d, %s v%d", t.Plan, focus.Key, focus.Version),
					Open:    fmt.Sprintf("show %s", t.key()),
					Pinned:  true,
				},
				extra: object{"part": focus.Key},
			})
		}
		deskItems = append(deskItems, c.contextSourceHints(s, t, sourceParts)...)
	}
	return deskItems
}

func appendBundlePlanningADRs(t task, stage openspec.Stage, bundle *openspec.Bundle, paths, capabilities, adrs []string, partScoped bool, items []openspec.Material, total int) ([]openspec.Material, int) {
	bl, err := bundle.Library()
	if err != nil {
		return items, total
	}
	extra := bl.SelectMaterials(openspec.MaterialQuery{
		Stage:        stage,
		Paths:        paths,
		Capabilities: capabilities,
		ADRs:         adrs,
		PartScoped:   partScoped,
		Version:      fmt.Sprintf("plan v%d", t.Plan),
	})
	existing := map[string]bool{}
	for _, it := range items {
		existing[it.Kind+":"+it.ID] = true
	}
	for _, m := range extra.Items {
		if m.Kind != "adr" {
			continue
		}
		k := m.Kind + ":" + m.ID
		if existing[k] {
			continue
		}
		existing[k] = true
		total++
		if len(items) < contextMaterialsLimit {
			items = append(items, m)
		}
	}
	return items, total
}
