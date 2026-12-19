package agentcli

import (
	"flag"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"vernier/internal/openspec"
)

type archRequestTraceFlags struct {
	enabled      bool
	materials    bool
	paths        multiFlag
	stack        string
	cmdPaths     multiFlag
	exposedSlugs multiFlag
}

func (rt *archRequestTraceFlags) bind(f *flag.FlagSet) {
	f.BoolVar(&rt.enabled, "request-trace", false, "")
	f.BoolVar(&rt.materials, "materials", false, "")
	f.Var(&rt.paths, "path", "")
	f.StringVar(&rt.stack, "stack", "", "")
	f.Var(&rt.cmdPaths, "cmd-path", "")
	f.Var(&rt.exposedSlugs, "exposed-slug", "")
}

func (rt archRequestTraceFlags) active() bool {
	return rt.enabled ||
		rt.materials ||
		len(rt.paths) > 0 ||
		strings.TrimSpace(rt.stack) != "" ||
		len(rt.cmdPaths) > 0 ||
		len(rt.exposedSlugs) > 0
}

func (rt archRequestTraceFlags) validate() error {
	for _, raw := range rt.paths {
		if _, err := cleanRequestTracePath(raw); err != nil {
			return err
		}
	}
	for _, raw := range rt.cmdPaths {
		if _, err := cleanRequestTracePath(raw); err != nil {
			return err
		}
	}
	return nil
}

func (rt archRequestTraceFlags) query(ref *openspec.ReflexionReport) openspec.RequestTraceQuery {
	paths := make([]string, 0, len(rt.paths))
	for _, raw := range rt.paths {
		if p, err := cleanRequestTracePath(raw); err == nil {
			paths = append(paths, p)
		}
	}
	cmdPaths := make([]string, 0, len(rt.cmdPaths))
	for _, raw := range rt.cmdPaths {
		if p, err := cleanRequestTracePath(raw); err == nil {
			cmdPaths = append(cmdPaths, p)
		}
	}
	return openspec.RequestTraceQuery{
		Paths:        paths,
		CmdPaths:     cmdPaths,
		ExposedSlugs: slices.Clone(rt.exposedSlugs),
		Stack:        strings.TrimSpace(rt.stack),
		Reflexion:    ref,
	}
}

func cleanRequestTracePath(raw string) (string, error) {
	p := filepath.ToSlash(strings.TrimSpace(raw))
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimSuffix(p, "/")
	if p == "" || !fs.ValidPath(p) || strings.Contains("/"+p+"/", "/.worktrees/") {
		return "", fmt.Errorf("проверьте путь проекта %q", raw)
	}
	return p, nil
}

func requestTraceObject(report openspec.RequestTraceReport) object {
	files := report.Files
	if files == nil {
		files = []string{}
	}
	codeSymbols := report.CodeSymbols
	if codeSymbols == nil {
		codeSymbols = []openspec.TraceCodeSymbol{}
	}
	diWirings := report.DIWirings
	if diWirings == nil {
		diWirings = []openspec.TraceDIWiring{}
	}
	callEdges := report.CallEdges
	if callEdges == nil {
		callEdges = []openspec.TraceCallEdge{}
	}
	resolutions := report.Resolutions
	if resolutions == nil {
		resolutions = []openspec.TraceResolution{}
	}
	gaps := report.Gaps
	if gaps == nil {
		gaps = []openspec.TraceGap{}
	}
	out := object{
		"ok":                    report.OK,
		"stack":                 report.Stack,
		"files":                 files,
		"code_symbols":          codeSymbols,
		"di_wiring":             diWirings,
		"call_edges":            callEdges,
		"resolutions":           resolutions,
		"gaps":                  gaps,
		"reflexion_proves_call": false,
	}
	if len(report.CmdEntries) > 0 {
		out["cmd_entries"] = report.CmdEntries
	}
	if len(report.ExposedSpecs) > 0 {
		out["exposed_specs"] = report.ExposedSpecs
	}
	return out
}

func archCheckRequestTrace(dir string, strict bool, rt archRequestTraceFlags) (object, error) {
	if err := rt.validate(); err != nil {
		return nil, err
	}
	catalog, err := openspec.Load(dir)
	if err != nil {
		rem := openspec.RemediationForSpecValidate("", err)
		return object{"ok": false, "error": err.Error(), "remediation": rem}, openspec.WrapRemediation(err, rem)
	}
	q := rt.query(nil)
	report, err := openspec.TraceRequest(dir, catalog.Architecture, q)
	if err != nil {
		return nil, err
	}
	out := object{
		"ok":            report.OK,
		"request_trace": requestTraceObject(report),
	}
	if rt.materials {
		out["materials"] = buildImplementationMaterialsObject(catalogToLibrary(catalog), q.Paths, "catalog", report)
	}
	if rem := remediationForRequestTrace(report); rem != nil {
		out["remediation"] = rem
	}
	if strict && !report.OK {
		return out, formatRequestTraceError(report)
	}
	return out, nil
}

func archCheckReflexionWithTrace(dir string, strict bool, rt archRequestTraceFlags) (object, error) {
	if err := rt.validate(); err != nil {
		return nil, err
	}
	catalog, err := openspec.Load(dir)
	if err != nil {
		rem := openspec.RemediationForSpecValidate("", err)
		return object{"ok": false, "error": err.Error(), "remediation": rem}, openspec.WrapRemediation(err, rem)
	}
	refReport, err := openspec.CheckReflexion(dir, catalog.Architecture)
	if err != nil {
		return nil, err
	}
	q := rt.query(&refReport)
	traceReport, err := openspec.TraceRequest(dir, catalog.Architecture, q)
	if err != nil {
		return nil, err
	}
	out := object{
		"ok":             refReport.OK && traceReport.OK,
		"reflexion_ok":   refReport.OK,
		"observed_edges": refReport.ObservedEdges,
		"convergences":   refReport.Convergences,
		"divergences":    refReport.Divergences,
		"absences":       refReport.Absences,
		"uninstrumented": refReport.Uninstrumented,
		"request_trace":  requestTraceObject(traceReport),
	}
	if rt.materials {
		out["materials"] = buildImplementationMaterialsObject(catalogToLibrary(catalog), q.Paths, "catalog", traceReport)
	}
	if violations := openspec.ViolationsFromReflexion(catalog.Architecture, refReport); len(violations) > 0 {
		out["violations"] = violations
		out["remediation"] = violations[0].Remediation
	} else if rem := remediationForRequestTrace(traceReport); rem != nil {
		out["remediation"] = rem
	}
	if strict && !refReport.OK {
		return out, fmt.Errorf("обнаружены расхождения архитектуры (divergences): %d", len(refReport.Divergences))
	}
	if strict && !traceReport.OK {
		return out, formatRequestTraceError(traceReport)
	}
	return out, nil
}

func validateArchCheckFlags(erosion, reflexion bool, baseRef string) error {
	if erosion && reflexion {
		return fmt.Errorf("используйте -erosion и -reflexion раздельно")
	}
	if strings.TrimSpace(baseRef) != "" && !erosion && !reflexion {
		return fmt.Errorf("флаг -base поддерживается только вместе с -erosion или -reflexion")
	}
	return nil
}

func hasRequestTraceFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		name := strings.TrimLeft(arg, "-")
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			name = name[:eq]
		}
		switch name {
		case "request-trace", "materials", "path", "stack", "cmd-path", "exposed-slug":
			return true
		}
	}
	return false
}

func maybeArchCheckRequestTrace(args []string) (object, bool, error) {
	if !hasRequestTraceFlag(args) {
		return nil, false, nil
	}
	f := flags("arch check")
	erosion := f.Bool("erosion", false, "")
	reflexion := f.Bool("reflexion", false, "")
	strict := f.Bool("strict", false, "")
	baseRef := f.String("base", "", "")
	maxFunc := f.Int("max-func-lines", openspec.DefaultMaxFuncLines, "")
	maxFile := f.Int("max-file-lines", openspec.DefaultMaxFileLines, "")
	maxClone := f.Float64("max-clone-ratio", openspec.DefaultMaxCloneRatio, "")
	dir := f.String("dir", ".", "")
	var rt archRequestTraceFlags
	rt.bind(f)
	if err := f.Parse(args); err != nil || f.NArg() != 0 {
		return nil, true, fmt.Errorf("%s", usage)
	}
	if *erosion {
		return nil, true, fmt.Errorf("используйте -erosion и -request-trace раздельно")
	}
	if strings.TrimSpace(*baseRef) != "" {
		return nil, true, fmt.Errorf("флаг -base поддерживается только вместе с -erosion")
	}
	if *maxFunc <= 0 || *maxFile <= 0 || *maxClone <= 0 || *maxClone > 1 {
		return nil, true, fmt.Errorf("проверьте лимиты erosion: -max-func-lines > 0, -max-file-lines > 0, 0 < -max-clone-ratio <= 1")
	}
	if !rt.active() {
		return nil, false, nil
	}
	if *reflexion {
		out, err := archCheckReflexionWithTrace(*dir, *strict, rt)
		return out, true, err
	}
	out, err := archCheckRequestTrace(*dir, *strict, rt)
	return out, true, err
}

func requestTraceSummaryObject(report openspec.RequestTraceReport) object {
	out := object{
		"ok":                report.OK,
		"stack":             report.Stack,
		"files_count":       len(report.Files),
		"symbols_count":     len(report.CodeSymbols),
		"di_wiring_count":   len(report.DIWirings),
		"call_edges_count":  len(report.CallEdges),
		"resolutions_count": len(report.Resolutions),
		"gaps_count":        len(report.Gaps),
	}
	if len(report.CmdEntries) > 0 {
		out["cmd_entries_count"] = len(report.CmdEntries)
	}
	if len(report.ExposedSpecs) > 0 {
		out["exposed_specs_count"] = len(report.ExposedSpecs)
	}
	return out
}

func traceViewWithRequestTrace(out object, arch openspec.Architecture, key, query string, includeFull bool) object {
	if !strings.Contains(key, "/") {
		return out
	}
	report, err := openspec.TraceRequest(".", arch, openspec.RequestTraceQuery{Paths: []string{query}})
	if err != nil {
		return out
	}
	if includeFull {
		out["request_trace"] = requestTraceObject(report)
		return out
	}
	out["request_trace_summary"] = requestTraceSummaryObject(report)
	if report.OK && len(report.Files) <= 4 && len(report.CallEdges) <= 8 && len(report.Gaps) == 0 && len(report.CodeSymbols) <= 8 {
		edges := report.CallEdges
		if edges == nil {
			edges = []openspec.TraceCallEdge{}
		}
		out["request_trace"] = object{
			"ok":                    report.OK,
			"stack":                 report.Stack,
			"call_edges":            edges,
			"reflexion_proves_call": false,
		}
	}
	return out
}

// AttachImplementationRequestTrace attaches a Go request trace to an implementation-stage
// materials payload without conflating it with reflexion convergence or altering other stages.
func AttachImplementationRequestTrace(materials object, rootDir string, arch openspec.Architecture, query openspec.RequestTraceQuery) (object, error) {
	if materials == nil {
		return nil, nil
	}
	stage, _ := materials["stage"].(string)
	if stage != string(openspec.StageImplementation) {
		return materials, nil
	}
	if len(query.Paths) == 0 {
		query.Paths = stringSliceFromAny(materials["paths"])
	}
	if len(query.Paths) == 0 && strings.TrimSpace(query.Stack) == "" && len(query.CmdPaths) == 0 && len(query.ExposedSlugs) == 0 {
		return materials, nil
	}
	report, err := openspec.TraceRequest(rootDir, arch, query)
	if err != nil {
		return materials, err
	}
	materials["request_trace"] = requestTraceObject(report)
	return materials, nil
}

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

func (c client) contextMaterialsWithRequestTrace(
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
	mat := c.contextMaterials(s, t, step, git, gitLib, gitVersion, catalogWarning, focus, otherParts)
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
		Limit:      contextMaterialsLimit,
	})
	items := make([]object, 0, len(sel.Items))
	for _, m := range sel.Items {
		items = append(items, materialObject(m))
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

func catalogToLibrary(c openspec.Catalog) openspec.Library {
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
