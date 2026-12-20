package codecheck

import (
	"fmt"
	"slices"
	"strings"

	"vernier/internal/agentcli/contextpack"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/openspec"
)

// BuildImplementationMaterialsWithTrace selects implementation-stage materials from lib
// and attaches the separate Go request trace report from rootDir.
func BuildImplementationMaterialsWithTrace(lib openspec.Library, rootDir string, paths []string, version string, query openspec.RequestTraceQuery) (object, error) {
	if len(query.Paths) == 0 {
		query.Paths = slices.Clone(paths)
	}
	report, err := openspec.TraceRequest(rootDir, lib.Architecture, query)
	if err != nil {
		return nil, err
	}
	return buildImplementationMaterialsObject(lib, query.Paths, version, report), nil
}

func ContextMaterialsWithRequestTrace(c deskclient.Client,
	s state,
	t task,
	step, git object,
	gitLib *openspec.Library,
	gitVersion, catalogWarning string,
	focus *part,
	otherParts []string,
	rootDir, stack string,
	reflexion *openspec.ReflexionReport,
) (object, error) {
	mat := contextpack.ContextMaterials(c, s, t, step, git, gitLib, gitVersion, catalogWarning, focus, otherParts)
	stage, _ := mat["stage"].(string)
	if stage != string(openspec.StageImplementation) {
		return mat, nil
	}
	if strings.TrimSpace(rootDir) == "" {
		if co, ok := git["checkout"].(object); ok {
			rootDir, _ = co["root"].(string)
		}
	}
	if strings.TrimSpace(rootDir) == "" {
		return mat, nil
	}
	var arch openspec.Architecture
	if gitLib != nil {
		arch = gitLib.Architecture
	} else if cat, err := openspec.Load(rootDir); err == nil {
		arch = cat.Architecture
	}
	var paths []string
	if focus != nil {
		paths = slices.Clone(focus.Paths)
	} else {
		paths = stringSliceFromAny(mat["paths"])
	}
	return AttachImplementationRequestTrace(mat, rootDir, arch, openspec.RequestTraceQuery{
		Paths:     paths,
		Stack:     strings.TrimSpace(stack),
		Reflexion: reflexion,
	})
}

func buildImplementationMaterialsObject(lib openspec.Library, paths []string, version string, report openspec.RequestTraceReport) object {
	if strings.TrimSpace(version) == "" {
		version = "catalog"
	}
	sel := lib.SelectMaterials(openspec.MaterialQuery{
		Stage:      openspec.StageImplementation,
		Paths:      paths,
		PartScoped: len(paths) > 0,
		Version:    version,
		Limit:      contextpack.ContextMaterialsLimit,
	})
	items := make([]object, 0, len(sel.Items))
	for _, m := range sel.Items {
		items = append(items, contextpack.MaterialObject(m))
	}
	out := object{
		"stage":         string(openspec.StageImplementation),
		"items":         items,
		"total":         sel.Total,
		"omitted":       sel.Omitted,
		"source":        version,
		"request_trace": requestTraceObject(report),
	}
	if len(paths) > 0 {
		out["paths"] = slices.Clone(paths)
	}
	if len(sel.Components) > 0 {
		out["components"] = sel.Components
	}
	return out
}

func CatalogToLibrary(c openspec.Catalog) openspec.Library {
	lib := openspec.Library{Architecture: c.Architecture}
	for _, s := range c.Specs {
		lib.Specs = append(lib.Specs, openspec.SpecDocument{Spec: s})
	}
	for _, a := range c.ADRs {
		lib.ADRs = append(lib.ADRs, openspec.DecisionDocument{ADR: a})
	}
	return lib
}

func remediationForRequestTrace(report openspec.RequestTraceReport) *openspec.Remediation {
	if report.OK || len(report.Gaps) == 0 {
		return nil
	}
	g := report.Gaps[0]
	rem := openspec.Remediation{
		Violation: g.Reason,
		NextCmd:   "vrn agent arch check -request-trace",
	}
	switch g.Kind {
	case openspec.TraceGapMissingDIWiring:
		rem.RuleID = "arch.request-trace.missing-di-wiring"
		rem.AllowedBoundary = "code_symbol + di_wiring -> call_edge (reflexion/import resolution does not prove a call)"
		rem.RemediationHint = "Bind the interface field in a composite literal using a constructor call or pointer to a concrete implementation."
	case openspec.TraceGapUnsupportedStack:
		rem.RuleID = "arch.request-trace.unsupported-stack"
		rem.AllowedBoundary = "stack=go for Go AST request trace"
		rem.RemediationHint = "Go AST request tracing applies only to Go production files; non-Go stacks report an explicit gap without guessing."
	case openspec.TraceGapCmdPackageMain:
		rem.RuleID = "arch.request-trace.cmd-package-main"
		rem.AllowedBoundary = "cmd/<entry>/*.go must declare package main"
		rem.RemediationHint = "Declare package main in the cmd entrypoint directory or remove the invalid cmd path."
	case openspec.TraceGapMissingExposedSpec:
		rem.RuleID = "arch.request-trace.missing-exposed-spec"
		rem.AllowedBoundary = "openspec/specs/<exposed-slug>/spec.md"
		rem.RemediationHint = "Add a non-empty spec file for the exposed capability slug under openspec/specs/<slug>/spec.md."
	default:
		rem.RuleID = "arch.request-trace.gap"
		rem.AllowedBoundary = "complete request trace without gaps"
		rem.RemediationHint = "Resolve the reported request_trace gap and re-run `vrn agent arch check -request-trace`."
	}
	return &rem
}

func formatRequestTraceError(report openspec.RequestTraceReport) error {
	if len(report.Gaps) == 0 {
		return fmt.Errorf("обнаружены пробелы следа запроса (request_trace)")
	}
	g := report.Gaps[0]
	return fmt.Errorf("обнаружены пробелы следа запроса (request_trace): %d (%s: %s)", len(report.Gaps), g.Kind, g.Reason)
}

func stringSliceFromAny(v any) []string {
	switch xs := v.(type) {
	case []string:
		return slices.Clone(xs)
	case []any:
		out := make([]string, 0, len(xs))
		for _, item := range xs {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}
