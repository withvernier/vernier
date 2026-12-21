package reflexion

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"

	"vernier/internal/langast"
	"vernier/internal/openspec/core"
)

const maxReflexionSamples = 5

type ComponentPrefix struct {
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
	prefixes               []ComponentPrefix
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
	internalLeaks          map[edgeKey]map[string]struct{}
	tsFacadeCache          map[string]bool
	goFacadeCache          map[string]bool
}

func newReflexionCollector(fsys fs.FS, goModule string, prefixes []ComponentPrefix) *reflexionCollector {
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
		internalLeaks:          make(map[edgeKey]map[string]struct{}),
		tsFacadeCache:          make(map[string]bool),
		goFacadeCache:          make(map[string]bool),
	}
}

// CheckReflexion compares declared component-to-component relations in arch
// against observed multi-language imports, //go:embed directives, HTTP/SSE routes,
// messaging topics, and native bridges under rootDir.
func CheckReflexion(rootDir string, arch core.Architecture) (ReflexionReport, error) {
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
func CheckReflexionFS(fsys fs.FS, arch core.Architecture) (ReflexionReport, error) {
	if fsys == nil {
		return ReflexionReport{}, errors.New("reflexion: nil filesystem")
	}
	goModule, err := ReadGoModuleFS(fsys)
	if err != nil {
		return ReflexionReport{}, err
	}

	componentIDs, prefixes := BuildComponentPrefixes(arch.Components)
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

func BuildComponentPrefixes(components []core.Component) (map[string]bool, []ComponentPrefix) {
	componentIDs := make(map[string]bool, len(components))
	var prefixes []ComponentPrefix
	for _, c := range components {
		componentIDs[c.ID] = true
		for _, raw := range c.Code {
			clean := normalizeRelPath(raw)
			if clean != "" {
				prefixes = append(prefixes, ComponentPrefix{prefix: clean, component: c.ID})
			}
		}
	}
	slices.SortFunc(prefixes, func(a, b ComponentPrefix) int {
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

func (c *reflexionCollector) collect(components []core.Component) error {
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
	fromComp := MatchComponentPrefix(c.prefixes, rel)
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

// Collector exposes the reflexion file collector for observation testing.
type Collector = reflexionCollector

// NewCollector creates a reflexion collector bound to fsys, goModule, and component prefixes.
func NewCollector(fsys fs.FS, goModule string, prefixes []ComponentPrefix) *Collector {
	return newReflexionCollector(fsys, goModule, prefixes)
}

// AnalyzeGoFile parses and records signals for one Go file.
func (c *reflexionCollector) AnalyzeGoFile(rel, fromComp string) {
	c.analyzeGoFile(rel, fromComp)
}

// Gaps returns the collector's per-component observation gap map.
func (c *reflexionCollector) Gaps() map[string]map[string]string {
	return c.gaps
}

// InstrumentedComps returns the collector's per-component instrumentation map.
func (c *reflexionCollector) InstrumentedComps() map[string]bool {
	return c.instrumentedComps
}

// ObservedEdgeSummary represents one sorted inter-component dependency discovered during Pass 1+2.
type ObservedEdgeSummary struct {
	From string
	To   string
	obs  *observedEdge
}

// HasAny reports whether any of sigs was observed on this edge.
func (e ObservedEdgeSummary) HasAny(sigs ...string) bool {
	return e.obs != nil && e.obs.hasAny(sigs...)
}

// CollectObservedEdges runs reflexion Pass 1 and Pass 2 over fsys and returns sorted observed edges.
func CollectObservedEdges(fsys fs.FS, components []core.Component) ([]ObservedEdgeSummary, error) {
	goModule, err := ReadGoModuleFS(fsys)
	if err != nil {
		return nil, err
	}
	_, prefixes := BuildComponentPrefixes(components)
	collector := newReflexionCollector(fsys, goModule, prefixes)
	if err := collector.collect(components); err != nil {
		return nil, err
	}
	collector.resolvePass2()
	keys := slices.SortedFunc(maps.Keys(collector.observed), func(a, b edgeKey) int {
		return cmp.Or(cmp.Compare(a.from, b.from), cmp.Compare(a.to, b.to))
	})
	out := make([]ObservedEdgeSummary, 0, len(keys))
	for _, k := range keys {
		out = append(out, ObservedEdgeSummary{From: k.from, To: k.to, obs: collector.observed[k]})
	}
	return out, nil
}
