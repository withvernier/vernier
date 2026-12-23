package contextpack

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/openspec"
)

const ContextMaterialsLimit = 8

type MaterialsOptions struct {
	Tier        string
	BudgetBytes int
	Now         time.Time
}

type deskMaterialHint struct {
	material  openspec.Material
	extra     object
	bodyBytes int
	hasBody   bool
}

type deskMaterialMeta struct {
	extra     object
	bodyBytes int
	hasBody   bool
}

func ShortRef(s string) string {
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
		if r.Key == "" && t.Current(*r) {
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
func FocusPart(t task, step object, requested string) (*part, []string, error) {
	if requested != "" {
		if !deskclient.PartKey.MatchString(requested) {
			return nil, nil, errors.New("укажите часть задачи в виде R1")
		}
		for i := range t.Parts {
			if t.Parts[i].Key == requested {
				p := t.Parts[i]
				return &p, otherPartKeys(t, p.Key), nil
			}
		}
		return nil, nil, fmt.Errorf("часть %s не найдена в %s", requested, t.Key())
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
		if !p.Unfinished() {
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
		if p.Unfinished() {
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

func ContextStage(t task, step object, focus *part) openspec.Stage {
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
		if focus.Unfinished() {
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
		if tier == openspec.TierL2 {
			if body != "" {
				res := openspec.SelectTieredBody(s.Title, body, openspec.TierL2, rem, budget, len(rows), false)
				if !res.OK {
					continue
				}
				row["components"], row["reason"], row["source"], row["version"] = s.Components, s.Reason, s.Source, s.Version
				row["tier"], row["body"] = res.Tier, res.Body
				if res.Truncated {
					row["truncated"] = true
				}
				usedBytes += len(res.Body)
				rows = append(rows, row)
				continue
			}
			l0Bytes := len(s.Title) + len(s.Summary)
			if budget > 0 && l0Bytes > rem {
				continue
			}
			row["tier"] = openspec.TierL0
			usedBytes += l0Bytes
			rows = append(rows, row)
			continue
		}
		for _, g := range s.Guidelines {
			gBytes += len(g)
		}
		ex := ""
		if body != "" {
			ex = excerpt(body, 400)
		}
		useL2 := body != "" && tier == openspec.TierAuto && len(s.Guidelines) == 0 && (budget <= 0 || len(body) <= rem)
		useL1 := !useL2 && ((tier == openspec.TierL1 && (len(s.Guidelines) > 0 && (budget <= 0 || gBytes <= rem) || len(s.Guidelines) == 0 && ex != "" && (budget <= 0 || len(ex) <= rem))) ||
			(tier == openspec.TierAuto && len(s.Guidelines) > 0 && (budget <= 0 || gBytes <= rem)))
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
		case useL1 && ex != "":
			row["tier"], row["body"] = openspec.TierL1, ex
			usedBytes += len(ex)
		default:
			row["tier"] = openspec.TierL0
			usedBytes += len(s.Title) + len(s.Summary)
		}
		rows = append(rows, row)
	}
	if len(rows) > 0 {
		out["usage_specs"] = rows
	}
	return usedBytes
}

func MaterialObject(m openspec.Material) object {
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

func ContextMaterials(c deskclient.Client, s state, t task, step, git object, gitLib *openspec.Library, gitVersion, catalogWarning string, focus *part, otherParts []string) object {
	return ContextMaterialsWithOptions(c, context.Background(), s, t, step, git, gitLib, gitVersion, catalogWarning, focus, otherParts, MaterialsOptions{
		Tier: openspec.TierAuto,
	})
}

func ContextMaterialsWithOptions(c deskclient.Client, ctx context.Context, s state, t task, step, git object, gitLib *openspec.Library, gitVersion, catalogWarning string, focus *part, otherParts []string, opts MaterialsOptions) object {
	stage := ContextStage(t, step, focus)
	tier := openspec.NormalizeTier(opts.Tier)
	budget := opts.BudgetBytes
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

	deskHints := buildDeskMaterialHints(c, s, t, stage, focus, sourceParts)
	total := len(deskHints)
	var catMats []openspec.Material
	var sel openspec.MaterialSelection
	if lib != nil {
		deskReserve := min(len(deskHints), 2)
		catLimit := ContextMaterialsLimit - deskReserve
		if catLimit < 1 {
			catLimit = ContextMaterialsLimit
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
		Now:         opts.Now,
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
	items, usedBytes, addedInvariants := attachDomainInvariants(out, items, paths, tier, budget, usedBytes)
	out["used_bytes"] = usedBytes
	if addedInvariants > 0 {
		total += addedInvariants
		out["total"] = total
		out["omitted"] = max(0, total-len(items))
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
		out["evidence"] = formatContextEvidence(contextEvidence(c, t, git, focus), tier)
	}
	return out
}

func buildDeskMaterialHints(c deskclient.Client, s state, t task, stage openspec.Stage, focus *part, sourceParts []part) []deskMaterialHint {
	var deskItems []deskMaterialHint
	switch stage {
	case openspec.StagePlanning:
		deskItems = contextSourceHints(c, s, t, sourceParts)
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
					Open:    fmt.Sprintf("show %s", t.Key()),
					Pinned:  true,
				},
				extra: object{"part": focus.Key},
			})
		}
		deskItems = append(deskItems, contextSourceHints(c, s, t, sourceParts)...)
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
		if len(items) < ContextMaterialsLimit {
			items = append(items, m)
		}
	}
	return items, total
}
