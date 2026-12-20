package codecheck

import (
	"fmt"
	"strconv"
	"strings"

	"vernier/internal/agentcli/deskclient"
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

func SpecListCommand(args []string) (object, error) {
	full, key, err := ParseCatalogFullArgs(args, false)
	if err != nil || key != "" {
		return nil, fmt.Errorf("%s", deskclient.UsageText)
	}
	catalog, err := openspec.Load(".")
	if err != nil {
		return nil, err
	}
	if full {
		return object{"specs": catalog.Specs, "changes": catalog.Changes}, nil
	}
	return object{"compact": true, "specs": CompactSpecs(catalog.Specs, true), "changes": catalog.Changes}, nil
}

func ParseCatalogFullArgs(args []string, allowKey bool) (full bool, key string, err error) {
	positionalOnly := false
	for _, arg := range args {
		if !positionalOnly {
			if arg == "--" {
				positionalOnly = true
				continue
			}
			if arg == "-full" || arg == "--full" {
				full = true
				continue
			}
			if strings.HasPrefix(arg, "-full=") || strings.HasPrefix(arg, "--full=") {
				_, val, _ := strings.Cut(arg, "=")
				parsed, perr := strconv.ParseBool(val)
				if perr != nil {
					return false, "", fmt.Errorf("%s", deskclient.UsageText)
				}
				full = parsed
				continue
			}
			if strings.HasPrefix(arg, "-") {
				return false, "", fmt.Errorf("%s", deskclient.UsageText)
			}
		}
		if !allowKey || key != "" {
			return false, "", fmt.Errorf("%s", deskclient.UsageText)
		}
		if arg == "" {
			return false, "", fmt.Errorf("укажите имя документа")
		}
		key = arg
	}
	return full, key, nil
}

func ParseArchTraceArgs(args []string) (full, includeTrace bool, key string, err error) {
	positionalOnly := false
	for _, arg := range args {
		if !positionalOnly {
			if arg == "--" {
				positionalOnly = true
				continue
			}
			if strings.HasPrefix(arg, "-") {
				name, val, hasEq := strings.Cut(strings.TrimLeft(arg, "-"), "=")
				parsed := true
				if hasEq {
					if parsed, err = strconv.ParseBool(val); err != nil {
						return false, false, "", fmt.Errorf("%s", deskclient.UsageText)
					}
				}
				switch name {
				case "full", "verbose":
					full = parsed
				case "request-trace":
					includeTrace = parsed
				default:
					return false, false, "", fmt.Errorf("%s", deskclient.UsageText)
				}
				continue
			}
		}
		if key != "" {
			return false, false, "", fmt.Errorf("%s", deskclient.UsageText)
		}
		if arg == "" {
			return false, false, "", fmt.Errorf("укажите имя документа")
		}
		key = arg
	}
	return full, includeTrace, key, nil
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
		return object{
			"ok":                 true,
			"observed_edges":     report.ObservedEdges,
			"convergences_count": len(report.Convergences),
			"divergences":        report.Divergences,
			"absences":           report.Absences,
			"uninstrumented":     report.Uninstrumented,
			"diagnostics":        report.Diagnostics,
		}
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
		out := object{
			"ok": true,
			"metrics": object{
				"files_checked":   report.Metrics.FilesChecked,
				"files_ignored":   report.Metrics.FilesIgnored,
				"files_generated": report.Metrics.FilesGenerated,
				"functions":       report.Metrics.Functions,
				"max_func_lines":  report.Metrics.MaxFuncLines,
				"max_file_lines":  report.Metrics.MaxFileLines,
				"clone_ratio":     report.Metrics.CloneRatio,
			},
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
