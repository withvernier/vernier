package openspec

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/langast"
)

const maxReflexionSamples = 5

type componentPrefix struct {
	prefix    string
	component string
}

type edgeKey struct {
	from string
	to   string
}

type declaredEdge struct {
	label string
	via   string
}

type observedEdge struct {
	signals map[string]struct{}
	samples map[string]map[string]struct{}
}

func (e *observedEdge) add(signal, sample string) {
	if e.signals == nil {
		e.signals = make(map[string]struct{})
		e.samples = make(map[string]map[string]struct{})
	}
	e.signals[signal] = struct{}{}
	if sample == "" {
		return
	}
	if e.samples[signal] == nil {
		e.samples[signal] = make(map[string]struct{})
	}
	e.samples[signal][sample] = struct{}{}
}

func (e *observedEdge) hasAny(sigs ...string) bool {
	if e == nil {
		return false
	}
	for _, s := range sigs {
		if _, ok := e.signals[s]; ok {
			return true
		}
	}
	return false
}

func (e *observedEdge) collectSignals(include func(string) bool) ([]string, []string) {
	if e == nil || len(e.signals) == 0 {
		return nil, nil
	}
	var sigs []string
	sampleSet := make(map[string]struct{})
	for sig := range e.signals {
		if !include(sig) {
			continue
		}
		sigs = append(sigs, sig)
		for sample := range e.samples[sig] {
			sampleSet[sample] = struct{}{}
		}
	}
	slices.Sort(sigs)
	return sigs, sortedSamples(sampleSet, maxReflexionSamples)
}

func (e *observedEdge) collect(filter ...string) ([]string, []string) {
	return e.collectSignals(func(sig string) bool {
		return len(filter) == 0 || slices.Contains(filter, sig)
	})
}

func (e *observedEdge) collectExcept(allowed map[string]bool) ([]string, []string) {
	return e.collectSignals(func(sig string) bool { return !allowed[sig] })
}

type routeConsumer struct {
	comp   string
	file   string
	route  string
	signal string
}

type reflexionCollector struct {
	gaps                   map[string]map[string]string
	fsys                   fs.FS
	goModule               string
	prefixes               []componentPrefix
	observed               map[edgeKey]*observedEdge
	instrumentedComps      map[string]bool
	routeProviders         map[string]map[string]string
	providerComponents     map[string]bool
	routeConsumers         []routeConsumer
	messagingProviders     map[string]map[string]string
	messagingProviderComps map[string]bool
	messagingConsumers     []topicConsumer
	bridgeProviders        map[string]map[string]string
	bridgeProviderComps    map[string]bool
	bridgeConsumers        []bridgeConsumer
	tsResolver             *langast.TSResolver
	tsGraph                tsImportGraph
	jvmIdx                 *jvmTypeIndex
	javaFiles              []javaFileRecord
	ktFiles                []ktFileRecord
	swiftModules           map[string]string
	swiftFiles             []swiftFileRecord
	pyModules              map[string]string
	pyFiles                []pyFileRecord
	rsCrates               map[string]string
	rsFiles                []rsFileRecord
}

func newReflexionCollector(fsys fs.FS, goModule string, prefixes []componentPrefix) *reflexionCollector {
	return &reflexionCollector{
		gaps:                   make(map[string]map[string]string),
		fsys:                   fsys,
		goModule:               goModule,
		prefixes:               prefixes,
		observed:               make(map[edgeKey]*observedEdge),
		instrumentedComps:      make(map[string]bool),
		routeProviders:         make(map[string]map[string]string),
		providerComponents:     make(map[string]bool),
		messagingProviders:     make(map[string]map[string]string),
		messagingProviderComps: make(map[string]bool),
		bridgeProviders:        make(map[string]map[string]string),
		bridgeProviderComps:    make(map[string]bool),
		tsResolver:             langast.NewTSResolver(fsys),
		tsGraph:                tsImportGraph{},
		jvmIdx:                 newJVMTypeIndex(),
		swiftModules:           make(map[string]string),
		pyModules:              make(map[string]string),
		rsCrates:               make(map[string]string),
	}
}

// CheckReflexion compares declared component-to-component relations in arch
// against observed multi-language imports, //go:embed directives, HTTP/SSE routes,
// messaging topics, and native bridges under rootDir.
func CheckReflexion(rootDir string, arch Architecture) (ReflexionReport, error) {
	info, err := os.Stat(rootDir)
	if err != nil {
		return ReflexionReport{}, err
	}
	if !info.IsDir() {
		return ReflexionReport{}, fmt.Errorf("reflexion: %q is not a directory", rootDir)
	}
	return CheckReflexionFS(os.DirFS(rootDir), arch)
}

// CheckReflexionFS compares declared component-to-component relations in arch
// against observed multi-language imports, //go:embed directives, HTTP/SSE routes,
// messaging topics, and native bridges in fsys.
func CheckReflexionFS(fsys fs.FS, arch Architecture) (ReflexionReport, error) {
	if fsys == nil {
		return ReflexionReport{}, errors.New("reflexion: nil filesystem")
	}
	goModule, err := readGoModuleFS(fsys)
	if err != nil {
		return ReflexionReport{}, err
	}

	componentIDs, prefixes := buildComponentPrefixes(arch.Components)
	c := newReflexionCollector(fsys, goModule, prefixes)
	if err := c.collect(arch.Components); err != nil {
		return ReflexionReport{}, err
	}
	c.resolvePass2()

	return buildReflexionReport(arch.Relations, componentIDs, c), nil
}

func (c *reflexionCollector) resolvePass2() {
	c.resolveJavaPass2()
	c.resolveKotlinPass2()
	c.resolveSwiftPass2()
	c.resolvePythonPass2()
	c.resolveRustPass2()
	c.intersectRoutes()
	c.intersectMessaging()
	c.intersectBridges()
}

func buildComponentPrefixes(components []Component) (map[string]bool, []componentPrefix) {
	componentIDs := make(map[string]bool, len(components))
	var prefixes []componentPrefix
	for _, c := range components {
		componentIDs[c.ID] = true
		for _, raw := range c.Code {
			clean := normalizeRelPath(raw)
			if clean != "" {
				prefixes = append(prefixes, componentPrefix{prefix: clean, component: c.ID})
			}
		}
	}
	slices.SortFunc(prefixes, func(a, b componentPrefix) int {
		if c := cmp.Compare(len(b.prefix), len(a.prefix)); c != 0 {
			return c
		}
		if c := cmp.Compare(a.prefix, b.prefix); c != 0 {
			return c
		}
		return cmp.Compare(a.component, b.component)
	})
	return componentIDs, prefixes
}

func (c *reflexionCollector) record(from, to, signal, sample string) {
	if from == "" || to == "" || from == to {
		return
	}
	k := edgeKey{from: from, to: to}
	if c.observed[k] == nil {
		c.observed[k] = &observedEdge{}
	}
	c.observed[k].add(signal, sample)
}

func (c *reflexionCollector) recordProvider(comp, rel, route string) {
	recordKeyedProvider(c.routeProviders, c.providerComponents, comp, rel, route)
}

func (c *reflexionCollector) recordConsumer(comp, rel, route, signal string) {
	if comp != "" && route != "" {
		c.routeConsumers = append(c.routeConsumers, routeConsumer{comp: comp, file: rel, route: route, signal: signal})
	}
}

func (c *reflexionCollector) intersectRoutes() {
	for _, rc := range c.routeConsumers {
		providers := c.routeProviders[rc.route]
		if len(providers) == 0 || providers[rc.comp] != "" {
			continue
		}
		for toComp, provFile := range providers {
			if toComp != "" && toComp != rc.comp {
				c.record(rc.comp, toComp, rc.signal, rc.file+" ["+rc.route+"] -> "+provFile)
			}
		}
	}
}

func (c *reflexionCollector) collect(components []Component) error {
	visited := make(map[string]bool)
	for _, comp := range components {
		for _, raw := range comp.Code {
			clean := normalizeRelPath(raw)
			if clean == "" {
				continue
			}
			if _, statErr := fs.Stat(c.fsys, clean); statErr != nil {
				if errors.Is(statErr, fs.ErrNotExist) {
					continue
				}
				return statErr
			}
			walkErr := fs.WalkDir(c.fsys, clean, func(cur string, d fs.DirEntry, werr error) error {
				if werr != nil {
					if errors.Is(werr, fs.ErrNotExist) {
						return nil
					}
					return werr
				}
				if d.IsDir() {
					if langast.IsExcludedDir(d.Name()) {
						return fs.SkipDir
					}
					return nil
				}
				rel := normalizeRelPath(cur)
				if rel == "" || visited[rel] {
					return nil
				}
				visited[rel] = true
				c.dispatchFile(rel)
				return nil
			})
			if walkErr != nil {
				return walkErr
			}
		}
	}
	return nil
}

func (c *reflexionCollector) dispatchFile(rel string) {
	fromComp := matchComponentPrefix(c.prefixes, rel)
	if fromComp == "" || langast.IsTestPath(rel) {
		return
	}
	lang := langast.DetectByPath(rel)
	switch lang {
	case langast.LangGo:

		c.analyzeGoFile(rel, fromComp)
	case langast.LangTS, langast.LangTSX, langast.LangJS, langast.LangJSX:
		c.analyzeTSFile(rel, fromComp, lang)
	case langast.LangJava:
		c.indexJavaFile(rel, fromComp)
	case langast.LangSwift:
		c.indexSwiftFile(rel, fromComp)
	case langast.LangPython:
		c.indexPythonFile(rel, fromComp)
	case langast.LangKotlin:
		c.indexKotlinFile(rel, fromComp)
	case langast.LangRust:
		c.indexRustFile(rel, fromComp)
	}
}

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

func buildReflexionReport(relations []Relation, componentIDs map[string]bool, c *reflexionCollector) ReflexionReport {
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

func readGoModuleFS(fsys fs.FS) (string, error) {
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
		line := sc.Text()
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "module" {
			mod := fields[1]
			if unquoted, uerr := strconv.Unquote(mod); uerr == nil {
				mod = unquoted
			}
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

func matchComponentPrefix(prefixes []componentPrefix, rel string) string {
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
