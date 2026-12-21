package reflexion

import (
	"bufio"
	"cmp"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"vernier/internal/langast"
	"vernier/internal/openspec/core"
)

func allowedSignalsForVia(via string) []string {
	switch via {
	case "http":
		return []string{"http", "sse"}
	case "embed":
		return []string{"go_embed", "go_import"}
	case "messaging":
		return []string{"messaging"}
	case "bridge":
		return []string{"bridge"}
	case "import":
		return []string{"go_import", "ts_import", "java_import", "swift_import", "py_import", "kt_import", "rs_import"}
	case "runtime":
		return nil
	default:
		return []string{"go_import", "ts_import", "java_import", "swift_import", "py_import", "kt_import", "rs_import", "go_embed"}
	}
}

func combineDeclaredMeta(decls []declaredEdge) (via, label string) {
	if len(decls) == 1 {
		return decls[0].via, decls[0].label
	}
	var vias, labels []string
	for _, d := range decls {
		if d.via != "" && !slices.Contains(vias, d.via) {
			vias = append(vias, d.via)
		}
		if d.label != "" && !slices.Contains(labels, d.label) {
			labels = append(labels, d.label)
		}
	}
	slices.Sort(vias)
	return strings.Join(vias, ","), strings.Join(labels, "; ")
}

func buildReflexionReport(relations []core.Relation, componentIDs map[string]bool, c *reflexionCollector) ReflexionReport {
	declared := make(map[edgeKey][]declaredEdge)
	skippedNonComponent := 0
	for _, r := range relations {
		if !componentIDs[r.From] || !componentIDs[r.To] {
			skippedNonComponent++
			continue
		}
		if r.From == r.To {
			continue
		}
		k := edgeKey{from: r.From, to: r.To}
		if !slices.ContainsFunc(declared[k], func(prev declaredEdge) bool { return prev.via == r.Via }) {
			declared[k] = append(declared[k], declaredEdge{label: r.Label, via: r.Via})
		}
	}

	report := ReflexionReport{
		ObservedEdges:       len(c.observed),
		SkippedNonComponent: skippedNonComponent,
		Convergences:        []ReflexionEdge{},
		Divergences:         []ReflexionEdge{},
		Absences:            []ReflexionEdge{},
		Uninstrumented:      []ReflexionEdge{},
	}

	for k, decls := range declared {
		obs := c.observed[k]
		unionAllowed := make(map[string]bool)
		for _, d := range decls {
			for _, sig := range allowedSignalsForVia(d.via) {
				unionAllowed[sig] = true
			}
		}
		disallowedSigs, disallowedSamples := obs.collectExcept(unionAllowed)
		if len(disallowedSigs) > 0 {
			via, label := combineDeclaredMeta(decls)
			report.Divergences = append(report.Divergences, ReflexionEdge{
				From: k.from, To: k.to, Label: label, Via: via, Signals: disallowedSigs, Samples: disallowedSamples,
			})
		}
		for _, decl := range decls {
			classifyDeclaredEdge(k, decl, obs, len(disallowedSigs) > 0, len(decls) > 1, c, &report)
		}
	}

	for k, obs := range c.observed {
		if _, ok := declared[k]; ok {
			continue
		}
		sigs, samples := obs.collect()
		report.Divergences = append(report.Divergences, ReflexionEdge{From: k.from, To: k.to, Signals: sigs, Samples: samples})
	}

	c.annotateCoverage(&report)
	c.tsGraph.annotate(report.Convergences, report.Divergences)
	c.buildStructuralDiagnostics(&report)
	sortReflexionEdges(report.Convergences)
	sortReflexionEdges(report.Divergences)
	sortReflexionEdges(report.Absences)
	sortReflexionEdges(report.Uninstrumented)
	report.OK = len(report.Divergences) == 0
	return report
}

func classifyDeclaredEdge(
	k edgeKey,
	decl declaredEdge,
	obs *observedEdge,
	hasDisallowed bool,
	multiVia bool,
	c *reflexionCollector,
	report *ReflexionReport,
) {
	base := ReflexionEdge{From: k.from, To: k.to, Label: decl.label, Via: decl.via}
	emitMissing := func(instrumented bool) {
		if instrumented {
			report.Absences = append(report.Absences, base)
		} else {
			report.Uninstrumented = append(report.Uninstrumented, base)
		}
	}
	switch decl.via {
	case "http":
		classifyTransportEdge(base, obs, hasDisallowed, multiVia, c.providerComponents[k.to] && c.instrumentedComps[k.from], report, "http", "sse")
	case "messaging":
		classifyTransportEdge(base, obs, hasDisallowed, multiVia, c.messagingProviderComps[k.to] && c.instrumentedComps[k.from], report, "messaging")
	case "bridge":
		classifyTransportEdge(base, obs, hasDisallowed, multiVia, c.bridgeProviderComps[k.to] && c.instrumentedComps[k.from], report, "bridge")
	case "embed":
		if obs.hasAny("go_embed") {
			base.Signals, base.Samples = obs.collect("go_embed", "go_import")
			report.Convergences = append(report.Convergences, base)
		} else {
			emitMissing(c.instrumentedComps[k.from])
		}
	case "runtime":
		if !hasDisallowed {
			report.Uninstrumented = append(report.Uninstrumented, base)
		}
	default:
		allowed := allowedSignalsForVia(decl.via)
		if obs.hasAny(allowed...) {
			base.Signals, base.Samples = obs.collect(allowed...)
			report.Convergences = append(report.Convergences, base)
		} else {
			emitMissing(c.instrumentedComps[k.from] && c.instrumentedComps[k.to])
		}
	}
}

func classifyTransportEdge(base ReflexionEdge, obs *observedEdge, hasDisallowed, multiVia, instrumented bool, report *ReflexionReport, sigs ...string) {
	if obs.hasAny(sigs...) {
		if !hasDisallowed || multiVia {
			base.Signals, base.Samples = obs.collect(sigs...)
			report.Convergences = append(report.Convergences, base)
		}
	} else if !hasDisallowed || multiVia {
		if instrumented {
			report.Absences = append(report.Absences, base)
		} else {
			report.Uninstrumented = append(report.Uninstrumented, base)
		}
	}
}

func ReadGoModuleFS(fsys fs.FS) (string, error) {
	f, err := fsys.Open("go.mod")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	defer f.Close()
	if info, serr := f.Stat(); serr != nil {
		return "", serr
	} else if info.IsDir() {
		return "", errors.New("reflexion: go.mod is a directory")
	}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if mod := langast.GoModulePath(sc.Bytes()); mod != "" {
			return strings.TrimSuffix(mod, "/"), nil
		}
	}
	return "", sc.Err()
}

func normalizeRelPath(p string) string {
	p = filepath.ToSlash(strings.TrimSpace(p))
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimSuffix(p, "/")
	if p == "" || p == "." {
		return ""
	}
	return p
}

func MatchComponentPrefix(prefixes []ComponentPrefix, rel string) string {
	rel = normalizeRelPath(rel)
	if rel == "" {
		return ""
	}
	for _, cp := range prefixes {
		if rel == cp.prefix || strings.HasPrefix(rel, cp.prefix+"/") {
			return cp.component
		}
	}
	return ""
}

func isProdGoFile(rel string) bool {
	return strings.HasSuffix(rel, ".go") && !strings.HasSuffix(rel, "_test.go")
}

func sortedSamples(set map[string]struct{}, limit int) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	slices.Sort(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func sortReflexionEdges(edges []ReflexionEdge) {
	slices.SortFunc(edges, func(a, b ReflexionEdge) int {
		if c := cmp.Compare(a.From, b.From); c != 0 {
			return c
		}
		if c := cmp.Compare(a.To, b.To); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Via, b.Via); c != 0 {
			return c
		}
		return cmp.Compare(a.Label, b.Label)
	})
}
