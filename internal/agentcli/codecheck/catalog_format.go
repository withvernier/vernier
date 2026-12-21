package codecheck

import (
	"context"
	"fmt"
	"strings"

	"vernier/internal/openspec"
)

type CompactSpec struct {
	Name              string   `json:"name"`
	Path              string   `json:"path"`
	RequirementsCount int      `json:"requirements_count"`
	ScenariosCount    int      `json:"scenarios_count"`
	Requirements      []string `json:"requirements,omitempty"`
}

type CompactADR struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status,omitempty"`
	Path   string `json:"path"`
}

type CompactComponent struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Container    string   `json:"container"`
	Capabilities []string `json:"capabilities"`
	CodeCount    int      `json:"code_count"`
	TracesCount  int      `json:"traces_count"`
}

type CompactArchitecture struct {
	System         openspec.Entity    `json:"system"`
	People         []openspec.Entity  `json:"people"`
	External       []openspec.Entity  `json:"external"`
	Containers     []openspec.Entity  `json:"containers"`
	Components     []CompactComponent `json:"components"`
	RelationsCount int                `json:"relations_count"`
	TracesCount    int                `json:"traces_count"`
}

func CompactSpecs(specs []openspec.Spec, includeRequirements bool) []CompactSpec {
	out := make([]CompactSpec, 0, len(specs))
	for _, s := range specs {
		var names []string
		if includeRequirements {
			names = make([]string, 0, len(s.Requirements))
		}
		scenarios := 0
		for _, r := range s.Requirements {
			if includeRequirements {
				names = append(names, r.Name)
			}
			scenarios += len(r.Scenarios)
		}
		out = append(out, CompactSpec{Name: s.Name, Path: s.Path, RequirementsCount: len(s.Requirements), ScenariosCount: scenarios, Requirements: names})
	}
	return out
}

func CompactArchitectureView(arch openspec.Architecture) CompactArchitecture {
	traceCounts := make(map[string]int, len(arch.Components))
	for _, t := range arch.Traces {
		traceCounts[t.Component]++
	}
	comps := make([]CompactComponent, 0, len(arch.Components))
	for _, c := range arch.Components {
		comps = append(comps, CompactComponent{ID: c.ID, Name: c.Name, Container: c.Container, Capabilities: c.Capabilities, CodeCount: len(c.Code), TracesCount: traceCounts[c.ID]})
	}
	return CompactArchitecture{
		System: arch.System, People: arch.People, External: arch.External, Containers: arch.Containers,
		Components: comps, RelationsCount: len(arch.Relations), TracesCount: len(arch.Traces),
	}
}

func CompactTraceADRs(adrs []openspec.ADR) []object {
	out := make([]object, 0, len(adrs))
	compactTitles := len(adrs) <= 8
	for _, a := range adrs {
		row := object{"id": a.ID, "status": a.Status}
		if compactTitles && a.Title != "" {
			row["title"] = excerpt(a.Title, 80)
		}
		out = append(out, row)
	}
	return out
}

func FormatReflexionOutput(arch openspec.Architecture, report openspec.ReflexionReport, strict, full bool) object {
	if strict && report.OK && !full {
		out := object{
			"ok":                 true,
			"observed_edges":     report.ObservedEdges,
			"convergences_count": len(report.Convergences),
			"divergences":        report.Divergences,
			"absences":           report.Absences,
			"uninstrumented":     report.Uninstrumented,
			"diagnostics":        report.Diagnostics,
		}
		if len(report.StructuralDiagnostics) > 0 {
			out["structural_diagnostics_count"] = len(report.StructuralDiagnostics)
		}
		return out
	}
	out := object{
		"ok":             report.OK,
		"observed_edges": report.ObservedEdges,
		"convergences":   report.Convergences,
		"divergences":    report.Divergences,
		"absences":       report.Absences,
		"uninstrumented": report.Uninstrumented,
		"diagnostics":    report.Diagnostics,
	}
	if len(report.StructuralDiagnostics) > 0 {
		out["structural_diagnostics"] = report.StructuralDiagnostics
	}
	if violations := openspec.ViolationsFromReflexion(arch, report); len(violations) > 0 {
		out["violations"], out["remediation"] = violations, violations[0].Remediation
	}
	return out
}

func FormatErosionOutput(report openspec.ErosionReport, includeBaseline, full bool) object {
	if full || includeBaseline {
		out := object{"ok": report.OK, "budget": report.Budget, "metrics": report.Metrics, "breakdown": report.Breakdown, "violations": report.Violations}
		if report.Base != nil {
			out["base"], out["baseline_violations"] = report.Base, report.BaselineViolations
		}
		if report.Remediation != nil {
			out["remediation"] = report.Remediation
		}
		return out
	}
	if report.OK {
		metrics := object{
			"files_checked":   report.Metrics.FilesChecked,
			"files_ignored":   report.Metrics.FilesIgnored,
			"files_generated": report.Metrics.FilesGenerated,
			"functions":       report.Metrics.Functions,
			"max_func_lines":  report.Metrics.MaxFuncLines,
			"max_file_lines":  report.Metrics.MaxFileLines,
			"max_nesting":     report.Metrics.MaxNesting,
			"clone_ratio":     report.Metrics.CloneRatio,
		}
		if report.Metrics.MaxCognitiveComplexity > 0 {
			metrics["max_cognitive_complexity"] = report.Metrics.MaxCognitiveComplexity
		}
		out := object{
			"ok":      true,
			"metrics": metrics,
		}
		if report.Base != nil {
			out["base"] = report.Base
			out["baseline_violations_count"] = len(report.BaselineViolations)
		}
		return out
	}
	violations := make([]openspec.ErosionViolation, len(report.Violations))
	for i, v := range report.Violations {
		v.Remediation = nil
		violations[i] = v
	}
	out := object{"ok": false, "budget": report.Budget, "metrics": report.Metrics, "breakdown": report.Breakdown, "violations": violations}
	if report.Base != nil {
		out["base"] = report.Base
		out["baseline_violations_count"] = len(report.BaselineViolations)
	}
	if report.Remediation != nil {
		out["remediation"] = report.Remediation
	}
	return out
}

// ErosionExtraLimits carries optional CLI erosion overrides beyond ArchCheckOptions.
type ErosionExtraLimits struct {
	MaxNesting                int
	HasMaxNesting             bool
	MaxCognitiveComplexity    int
	HasMaxCognitiveComplexity bool
}

// RunArchCheckWithMaxNesting runs arch check while applying an explicit -max-nesting erosion limit.
func RunArchCheckWithMaxNesting(opts ArchCheckOptions, maxNesting int, hasMaxNesting bool) (object, error) {
	return RunArchCheckWithErosionLimits(opts, ErosionExtraLimits{
		MaxNesting:    maxNesting,
		HasMaxNesting: hasMaxNesting,
	})
}

// RunArchCheckWithErosionLimits runs arch check while applying explicit erosion limit overrides.
func RunArchCheckWithErosionLimits(opts ArchCheckOptions, extra ErosionExtraLimits) (object, error) {
	if !extra.HasMaxNesting && !extra.HasMaxCognitiveComplexity {
		return RunArchCheck(opts)
	}
	if extra.HasMaxNesting && extra.MaxNesting < 0 {
		return nil, fmt.Errorf("проверьте лимиты erosion: -max-nesting >= 0")
	}
	if extra.HasMaxCognitiveComplexity && extra.MaxCognitiveComplexity < 0 {
		return nil, fmt.Errorf("проверьте лимиты erosion: -max-cognitive-complexity >= 0")
	}
	rt := archRequestTraceFlags{
		enabled: opts.RequestTrace, materials: opts.Materials, paths: opts.Paths,
		stack: opts.Stack, cmdPaths: opts.CmdPaths, exposedSlugs: opts.ExposedSlugs,
	}
	if rt.active() || !opts.Erosion || opts.Reflexion {
		return RunArchCheck(opts)
	}
	if opts.Dir == "" {
		opts.Dir = "."
	}
	if !opts.HasMaxFunc && opts.MaxFuncLines == 0 {
		opts.MaxFuncLines = openspec.DefaultMaxFuncLines
	}
	if !opts.HasMaxFile && opts.MaxFileLines == 0 {
		opts.MaxFileLines = openspec.DefaultMaxFileLines
	}
	if !opts.HasMaxClone && opts.MaxCloneRatio == 0 {
		opts.MaxCloneRatio = openspec.DefaultMaxCloneRatio
	}
	if opts.Strict && opts.ReportOnly {
		return nil, fmt.Errorf("флаги -strict и -report-only взаимоисключающие")
	}
	if opts.MaxFuncLines <= 0 || opts.MaxFileLines <= 0 || opts.MaxCloneRatio <= 0 || opts.MaxCloneRatio > 1 {
		return nil, fmt.Errorf("проверьте лимиты erosion: -max-func-lines > 0, -max-file-lines > 0, 0 < -max-clone-ratio <= 1")
	}
	budget, err := openspec.ProjectErosionBudget(opts.Dir)
	if err != nil {
		return nil, err
	}
	if opts.HasMaxFunc {
		budget.MaxFuncLines = opts.MaxFuncLines
	}
	if opts.HasMaxFile {
		budget.MaxFileLines = opts.MaxFileLines
	}
	if opts.HasMaxClone {
		budget.MaxCloneRatio = opts.MaxCloneRatio
	}
	if extra.HasMaxNesting {
		budget.MaxNesting = extra.MaxNesting
	}
	if extra.HasMaxCognitiveComplexity {
		budget.MaxCognitiveComplexity = extra.MaxCognitiveComplexity
	}
	ref := strings.TrimSpace(opts.BaseRef)
	var report openspec.ErosionReport
	if ref != "" {
		report, err = checkErosionAgainstBase(context.Background(), opts.Dir, ref, budget)
	} else {
		report, err = openspec.CheckErosion(opts.Dir, budget)
	}
	if err != nil {
		return nil, err
	}
	out := FormatErosionOutput(report, opts.IncludeBaseline, opts.Full || opts.Verbose)
	if !report.OK {
		return out, formatErosionError(report, ref != "")
	}
	return out, nil
}
