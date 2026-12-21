package reflexion

import (
	"cmp"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"slices"
	"strings"
)

const (
	concentrationMinEdges         = 4
	concentrationDegreeLimit      = 6
	concentrationShareMinDeg      = 4
	concentrationShareRatio       = 0.5
	hubAutonomyMinFanIn           = 3
	hubAutonomyMinFanOut          = 3
	hubAutonomyMinDegree          = 7
	overFragmentationMinCodePaths = 4
	overFragmentationMaxDegree    = 1
)

// StructuralDiagnostic describes an informational architectural smell detected
// on the observed component dependency graph (concentration, hub_autonomy_risk,
// internal_leak, over_fragmentation).
// Structural diagnostics are non-blocking and do not affect ReflexionReport.OK.
type StructuralDiagnostic struct {
	Kind      string   `json:"kind"`
	Component string   `json:"component,omitempty"`
	From      string   `json:"from,omitempty"`
	To        string   `json:"to,omitempty"`
	FanIn     int      `json:"fan_in,omitempty"`
	FanOut    int      `json:"fan_out,omitempty"`
	Share     float64  `json:"share,omitempty"`
	Detail    string   `json:"detail,omitempty"`
	Samples   []string `json:"samples,omitempty"`
}

func (c *reflexionCollector) recordInternalLeak(from, to, sample string) {
	if from == "" || to == "" || from == to {
		return
	}
	k := edgeKey{from: from, to: to}
	if c.internalLeaks[k] == nil {
		c.internalLeaks[k] = make(map[string]struct{})
	}
	if sample != "" {
		c.internalLeaks[k][sample] = struct{}{}
	}
}

func (c *reflexionCollector) checkGoInternalLeak(rel, fromComp, targetRel, toComp string) {
	cp, ok := matchComponentPrefixEntry(c.prefixes, targetRel)
	if !ok || cp.component != toComp {
		return
	}
	target := normalizeRelPath(targetRel)
	if target == "" || target == cp.prefix {
		return
	}
	subPath, cut := strings.CutPrefix(target, cp.prefix+"/")
	if !cut || subPath == "" {
		return
	}
	if hasInternalSegment(subPath) || c.hasGoFacade(cp.prefix) {
		c.recordInternalLeak(fromComp, toComp, rel+" -> "+target)
	}
}

func (c *reflexionCollector) checkTSInternalLeak(rel, fromComp, targetPath, toComp string) {
	cp, ok := matchTSComponentEntry(c.prefixes, targetPath)
	if !ok || cp.component != toComp {
		return
	}
	target := normalizeRelPath(targetPath)
	if target == "" || target == cp.prefix {
		return
	}
	subPath, cut := strings.CutPrefix(target, cp.prefix+"/")
	if !cut || subPath == "" {
		return
	}
	if hasInternalSegment(subPath) {
		c.recordInternalLeak(fromComp, toComp, rel+" -> "+target)
		return
	}
	if !isTSRootFacade(subPath) && c.hasTSFacade(cp.prefix) {
		c.recordInternalLeak(fromComp, toComp, rel+" -> "+target)
	}
}

func (c *reflexionCollector) hasTSFacade(compPrefix string) bool {
	if cached, ok := c.tsFacadeCache[compPrefix]; ok {
		return cached
	}
	found := false
	for _, name := range []string{"index.ts", "index.tsx", "index.js", "index.jsx", "index.mts", "index.mjs"} {
		if info, err := fs.Stat(c.fsys, compPrefix+"/"+name); err == nil && !info.IsDir() {
			found = true
			break
		}
	}
	c.tsFacadeCache[compPrefix] = found
	return found
}

func (c *reflexionCollector) hasGoFacade(compPrefix string) bool {
	if cached, ok := c.goFacadeCache[compPrefix]; ok {
		return cached
	}
	found := false
	if entries, err := fs.ReadDir(c.fsys, compPrefix); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() && isProdGoFile(entry.Name()) {
				found = true
				break
			}
		}
	}
	c.goFacadeCache[compPrefix] = found
	return found
}

func isTSRootFacade(subPath string) bool {
	if strings.Contains(subPath, "/") {
		return false
	}
	switch strings.ToLower(subPath) {
	case "index", "index.ts", "index.tsx", "index.js", "index.jsx", "index.mts", "index.mjs":
		return true
	}
	return false
}

func hasInternalSegment(subPath string) bool {
	for _, seg := range strings.Split(strings.ToLower(subPath), "/") {
		switch seg {
		case "internal", "private", "_internal", "_private", "__internal__", "__private__":
			return true
		}
	}
	return false
}

func matchComponentPrefixEntry(prefixes []ComponentPrefix, rel string) (ComponentPrefix, bool) {
	rel = normalizeRelPath(rel)
	if rel == "" {
		return ComponentPrefix{}, false
	}
	for _, cp := range prefixes {
		if rel == cp.prefix || strings.HasPrefix(rel, cp.prefix+"/") {
			return cp, true
		}
	}
	return ComponentPrefix{}, false
}

func matchTSComponentEntry(prefixes []ComponentPrefix, resolved string) (ComponentPrefix, bool) {
	if cp, ok := matchComponentPrefixEntry(prefixes, resolved); ok {
		return cp, true
	}
	base := resolved
	for _, ext := range []string{".js", ".mjs", ".cjs"} {
		if trimmed, ok := strings.CutSuffix(resolved, ext); ok {
			base = trimmed
			break
		}
	}
	for _, suffix := range []string{".ts", ".tsx", ".js", ".jsx", "/index.ts", "/index.tsx", "/index.js", "/index.jsx"} {
		if cp, ok := matchComponentPrefixEntry(prefixes, base+suffix); ok {
			return cp, true
		}
	}
	return ComponentPrefix{}, false
}

func (c *reflexionCollector) buildStructuralDiagnostics(report *ReflexionReport) {
	var diags []StructuralDiagnostic
	fanIn, fanOut, neighbors := c.computeComponentDegrees()
	diags = append(diags, c.collectConcentrationDiagnostics(fanIn, fanOut, neighbors)...)
	diags = append(diags, c.collectHubAutonomyRiskDiagnostics(fanIn, fanOut, neighbors)...)
	diags = append(diags, c.collectOverFragmentationDiagnostics(fanIn, fanOut)...)
	diags = append(diags, c.collectInternalLeakDiagnostics()...)
	if len(diags) == 0 {
		return
	}
	sortStructuralDiagnostics(diags)
	report.StructuralDiagnostics = diags
}

func (c *reflexionCollector) computeComponentDegrees() (map[string]int, map[string]int, map[string]map[string]struct{}) {
	fanIn := make(map[string]int)
	fanOut := make(map[string]int)
	neighbors := make(map[string]map[string]struct{})
	addNeighbor := func(comp, label string) {
		if neighbors[comp] == nil {
			neighbors[comp] = make(map[string]struct{})
		}
		neighbors[comp][label] = struct{}{}
	}
	for k := range c.observed {
		fanOut[k.from]++
		fanIn[k.to]++
		addNeighbor(k.from, "-> "+k.to)
		addNeighbor(k.to, "<- "+k.from)
	}
	return fanIn, fanOut, neighbors
}

func (c *reflexionCollector) collectConcentrationDiagnostics(
	fanIn, fanOut map[string]int,
	neighbors map[string]map[string]struct{},
) []StructuralDiagnostic {
	totalEdges := len(c.observed)
	if totalEdges < concentrationMinEdges {
		return nil
	}
	var out []StructuralDiagnostic
	for _, comp := range slices.Sorted(maps.Keys(neighbors)) {
		in := fanIn[comp]
		outDeg := fanOut[comp]
		share := math.Round((float64(in+outDeg)/float64(totalEdges))*10000) / 10000
		highDegree := in >= concentrationDegreeLimit || outDeg >= concentrationDegreeLimit
		highShare := (in >= concentrationShareMinDeg || outDeg >= concentrationShareMinDeg) && share >= concentrationShareRatio
		if !highDegree && !highShare {
			continue
		}
		out = append(out, StructuralDiagnostic{
			Kind:      "concentration",
			Component: comp,
			FanIn:     in,
			FanOut:    outDeg,
			Share:     share,
			Detail:    fmt.Sprintf("component %q concentrates dependencies (fan_in=%d, fan_out=%d, share=%.2f of %d observed edges)", comp, in, outDeg, share, totalEdges),
			Samples:   sortedSamples(neighbors[comp], maxReflexionSamples),
		})
	}
	return out
}

func (c *reflexionCollector) collectHubAutonomyRiskDiagnostics(
	fanIn, fanOut map[string]int,
	neighbors map[string]map[string]struct{},
) []StructuralDiagnostic {
	totalEdges := len(c.observed)
	if totalEdges < concentrationMinEdges {
		return nil
	}
	var out []StructuralDiagnostic
	for _, comp := range slices.Sorted(maps.Keys(neighbors)) {
		in := fanIn[comp]
		outDeg := fanOut[comp]
		if in < hubAutonomyMinFanIn || outDeg < hubAutonomyMinFanOut {
			continue
		}
		share := math.Round((float64(in+outDeg)/float64(totalEdges))*10000) / 10000
		if in+outDeg < hubAutonomyMinDegree && share < concentrationShareRatio {
			continue
		}
		out = append(out, StructuralDiagnostic{
			Kind:      "hub_autonomy_risk",
			Component: comp,
			FanIn:     in,
			FanOut:    outDeg,
			Share:     share,
			Detail:    fmt.Sprintf("component %q combines high fan-in and fan-out (fan_in=%d, fan_out=%d, share=%.2f of %d observed edges): autonomous edits carry elevated cascade risk", comp, in, outDeg, share, totalEdges),
			Samples:   sortedSamples(neighbors[comp], maxReflexionSamples),
		})
	}
	return out
}

func (c *reflexionCollector) collectOverFragmentationDiagnostics(fanIn, fanOut map[string]int) []StructuralDiagnostic {
	totalPrefixes := len(c.prefixes)
	if totalPrefixes < overFragmentationMinCodePaths {
		return nil
	}
	pathsByComp := make(map[string]map[string]struct{})
	for _, cp := range c.prefixes {
		if cp.component == "" || cp.prefix == "" {
			continue
		}
		if pathsByComp[cp.component] == nil {
			pathsByComp[cp.component] = make(map[string]struct{})
		}
		pathsByComp[cp.component][cp.prefix] = struct{}{}
	}
	var out []StructuralDiagnostic
	for _, comp := range slices.Sorted(maps.Keys(pathsByComp)) {
		paths := pathsByComp[comp]
		if len(paths) < overFragmentationMinCodePaths {
			continue
		}
		in := fanIn[comp]
		outDeg := fanOut[comp]
		if in+outDeg > overFragmentationMaxDegree {
			continue
		}
		share := math.Round((float64(len(paths))/float64(totalPrefixes))*10000) / 10000
		out = append(out, StructuralDiagnostic{
			Kind:      "over_fragmentation",
			Component: comp,
			FanIn:     in,
			FanOut:    outDeg,
			Share:     share,
			Detail:    fmt.Sprintf("component %q is fragmented across %d code paths with low connectivity (fan_in=%d, fan_out=%d)", comp, len(paths), in, outDeg),
			Samples:   sortedSamples(paths, maxReflexionSamples),
		})
	}
	return out
}

func (c *reflexionCollector) collectInternalLeakDiagnostics() []StructuralDiagnostic {
	if len(c.internalLeaks) == 0 {
		return nil
	}
	keys := slices.SortedFunc(maps.Keys(c.internalLeaks), func(a, b edgeKey) int {
		return cmp.Or(cmp.Compare(a.from, b.from), cmp.Compare(a.to, b.to))
	})
	out := make([]StructuralDiagnostic, 0, len(keys))
	for _, k := range keys {
		out = append(out, StructuralDiagnostic{
			Kind:    "internal_leak",
			From:    k.from,
			To:      k.to,
			Detail:  fmt.Sprintf("component %q imports internal module of %q", k.from, k.to),
			Samples: sortedSamples(c.internalLeaks[k], maxReflexionSamples),
		})
	}
	return out
}

func sortStructuralDiagnostics(list []StructuralDiagnostic) {
	slices.SortFunc(list, func(a, b StructuralDiagnostic) int {
		return cmp.Or(
			cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(a.Component, b.Component),
			cmp.Compare(a.From, b.From),
			cmp.Compare(a.To, b.To),
			cmp.Compare(a.Detail, b.Detail),
		)
	})
}
