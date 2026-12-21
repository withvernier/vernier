package runtime

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
)

// WaveConventionSpec defines the inputs for building a deterministic Shared Convention Block.
type WaveConventionSpec struct {
	Task             string
	Part             string
	ParentScope      []string
	SharedBoundaries []string
	Workers          []WaveWorkerSpec
}

// WaveOverlapKind classifies how two worker path declarations conflict.
type WaveOverlapKind string

const (
	WaveOverlapExact  WaveOverlapKind = "exact"
	WaveOverlapNested WaveOverlapKind = "nested"
	WaveOverlapGlob   WaveOverlapKind = "glob"
)

// WavePathOverlap describes a concrete path conflict between two wave workers.
type WavePathOverlap struct {
	LeftWorker  string          `json:"left_worker"`
	RightWorker string          `json:"right_worker"`
	LeftPath    string          `json:"left_path"`
	RightPath   string          `json:"right_path"`
	Conflict    string          `json:"conflict"`
	Kind        WaveOverlapKind `json:"kind"`
}

// WaveDiagnostic summarizes pre-launch parallelism readiness for a wave.
type WaveDiagnostic struct {
	Overlaps            []WavePathOverlap `json:"overlaps"`
	RecommendSequential bool              `json:"recommend_sequential"`
	Reason              string            `json:"reason,omitempty"`
	SuggestedLayers     [][]string        `json:"suggested_layers"`
	PackageCoupling     float64           `json:"package_coupling"`
}

// WavePlanSummary bundles the Shared Convention Block and parallelism diagnostic for a wave.
type WavePlanSummary struct {
	ConventionBlock string
	Diagnostic      WaveDiagnostic
}

type canonicalWorker struct {
	label  string
	holder string
	role   string
	branch string
	root   string
	paths  []string
}

// AnalyzeWaveSpec returns both the canonical Shared Convention Block and the pre-launch
// parallelism diagnostic for a wave specification without mutating repository or DB state.
func AnalyzeWaveSpec(spec WaveConventionSpec) WavePlanSummary {
	return WavePlanSummary{
		ConventionBlock: BuildSharedConventionBlock(spec),
		Diagnostic:      DiagnoseWaveParallelism(spec.Workers),
	}
}

// BuildSharedConventionBlock renders a canonical, stably sorted Shared Convention Block
// intended as a cache-friendly shared prefix across all workers in a parallel wave.
func BuildSharedConventionBlock(spec WaveConventionSpec) string {
	workers := canonicalizeWorkers(spec.Workers)
	parentScope := normalizeUniqueStrings(spec.ParentScope, normalizeConventionPath)
	sharedBoundaries := normalizeUniqueStrings(spec.SharedBoundaries, strings.TrimSpace)

	var spokes []string
	for _, w := range workers {
		if w.role == "quarantine_spoke" || len(w.paths) == 0 {
			spokes = append(spokes, w.label)
		}
	}

	var b strings.Builder
	b.WriteString("## Wave Shared Convention Block\n")
	if task := strings.TrimSpace(spec.Task); task != "" {
		fmt.Fprintf(&b, "- Task: %s\n", task)
	}
	if part := strings.TrimSpace(spec.Part); part != "" {
		fmt.Fprintf(&b, "- Part: %s\n", part)
	}
	fmt.Fprintf(&b, "- Workers: %d\n\n### Worker Path Ownership\n", len(workers))
	writeOwnershipTable(&b, workers)

	b.WriteString("\n### Shared Architectural Boundaries\n")
	if len(parentScope) > 0 {
		fmt.Fprintf(&b, "- Parent write scope (ADR-0011 monotonic narrowing ceiling): %s\n", strings.Join(parentScope, ", "))
	}
	if len(sharedBoundaries) > 0 {
		fmt.Fprintf(&b, "- Shared read-only contracts and boundaries: %s\n", strings.Join(sharedBoundaries, "; "))
	} else {
		b.WriteString("- Shared read-only contracts and boundaries: all files outside your assigned row remain strictly read-only.\n")
	}
	if len(spokes) > 0 {
		fmt.Fprintf(&b, "- Read-only quarantine spokes (no file writes): %s\n", strings.Join(spokes, ", "))
	}

	b.WriteString("\n### Cross-Worker Isolation Rules\n" +
		"- No cross-worker path intrusion: never create, edit, or delete files assigned to another worker in the table above.\n" +
		"- Do not modify shared integration files, generated contracts, or wiring outside your Allowed Paths; defer cross-cutting integration to a dedicated sequential step.\n" +
		"- Treat paths outside your assigned scope as read-only context and report any required out-of-scope change instead of editing directly.\n")
	return b.String()
}

func writeOwnershipTable(b *strings.Builder, workers []canonicalWorker) {
	if len(workers) == 0 {
		b.WriteString("(no workers assigned)\n")
		return
	}
	b.WriteString("| Worker | Role | Branch | Worktree | Allowed Paths |\n| --- | --- | --- | --- | --- |\n")
	for _, w := range workers {
		pathsCell := "(read-only)"
		if w.role != "quarantine_spoke" && len(w.paths) > 0 {
			pathsCell = strings.Join(w.paths, ", ")
		}
		fmt.Fprintf(b, "| %s | %s | %s | %s | %s |\n",
			escapeTableCell(w.label), escapeTableCell(w.role),
			escapeTableCell(nonEmptyOrDash(w.branch)),
			escapeTableCell(nonEmptyOrDash(w.root)),
			escapeTableCell(pathsCell),
		)
	}
}

// DiagnoseWaveParallelism checks a wave for path overlaps (exact, nested directory, glob prefix),
// evaluates tight package coupling for small tasks, and computes deterministic DAG execution layers.
func DiagnoseWaveParallelism(specs []WaveWorkerSpec) WaveDiagnostic {
	workers := canonicalizeWorkers(specs)
	if len(workers) == 0 {
		return WaveDiagnostic{}
	}
	labels := make([]string, len(workers))
	for i, w := range workers {
		labels[i] = w.label
	}

	overlaps, overlapEdges := detectWaveOverlaps(workers)
	coupling, coupledEdges, commonDirs, allSmall, avgPaths, writeCount := analyzePackageCoupling(workers)
	diag := WaveDiagnostic{Overlaps: overlaps, PackageCoupling: coupling}

	switch {
	case len(overlaps) > 0:
		diag.RecommendSequential = true
		diag.Reason = fmt.Sprintf(
			"обнаружены перекрытия путей (%d) между воркерами; разнесите конфликтующие задачи на последовательные слои DAG",
			len(overlaps),
		)
		diag.SuggestedLayers = buildSuggestedLayers(labels, overlapEdges)
	case writeCount >= 2 && allSmall && len(commonDirs) > 0:
		diag.RecommendSequential = true
		diag.Reason = fmt.Sprintf(
			"избыточный параллелизм: %d малых воркеров (<=2 файлов) работают в одном пакете (%s); рекомендуется последовательное выполнение",
			writeCount, strings.Join(commonDirs, ", "),
		)
		diag.SuggestedLayers = buildSuggestedLayers(labels, coupledEdges)
	case writeCount >= 2 && (coupling >= 0.75 || (coupling >= 0.5 && avgPaths <= 3.0)):
		diag.RecommendSequential = true
		diag.Reason = fmt.Sprintf(
			"высокая связанность пакетов (%.0f%% пар воркеров делят общие каталоги); рекомендуется разделить волну на последовательные слои DAG",
			coupling*100,
		)
		diag.SuggestedLayers = buildSuggestedLayers(labels, coupledEdges)
	default:
		diag.SuggestedLayers = buildSuggestedLayers(labels, nil)
	}
	return diag
}

// FormatSuggestedLayers formats DAG layers in a stable human-readable chain.
func FormatSuggestedLayers(layers [][]string) string {
	if len(layers) == 0 {
		return ""
	}
	parts := make([]string, len(layers))
	for i, layer := range layers {
		parts[i] = fmt.Sprintf("L%d: [%s]", i+1, strings.Join(layer, ", "))
	}
	return strings.Join(parts, " -> ")
}

// FormatWaveOverlapProblem renders a concise problem message from detected overlaps and DAG layers.
func FormatWaveOverlapProblem(diag WaveDiagnostic) string {
	if len(diag.Overlaps) == 0 {
		return ""
	}
	first := diag.Overlaps[0]
	var conflictPaths []string
	seen := make(map[string]bool)
	for _, ov := range diag.Overlaps {
		if ov.LeftWorker == first.LeftWorker && ov.RightWorker == first.RightWorker && !seen[ov.Conflict] {
			seen[ov.Conflict] = true
			conflictPaths = append(conflictPaths, ov.Conflict)
		}
	}
	msg := fmt.Sprintf("пересечение allowed_paths между воркерами %s и %s: %s",
		first.LeftWorker, first.RightWorker, deskkit.FormatOverlapPaths(conflictPaths))
	if extra := len(diag.Overlaps) - len(conflictPaths); extra > 0 {
		msg += fmt.Sprintf(" (и ещё %d конфликтов)", extra)
	}
	if layers := FormatSuggestedLayers(diag.SuggestedLayers); layers != "" {
		msg += fmt.Sprintf("; рекомендуемые последовательные слои DAG: %s", layers)
	}
	return msg
}

func canonicalizeWorkers(specs []WaveWorkerSpec) []canonicalWorker {
	out := make([]canonicalWorker, 0, len(specs))
	for _, s := range specs {
		role := strings.TrimSpace(s.Role)
		if role == "" {
			role = "wave_worker"
		}
		var paths []string
		if role != "quarantine_spoke" {
			paths = normalizeUniqueStrings(s.AllowedPaths, normalizeConventionPath)
		}
		out = append(out, canonicalWorker{
			holder: strings.TrimSpace(s.Holder),
			role:   role,
			branch: strings.TrimSpace(s.Branch),
			root:   strings.TrimSpace(s.Root),
			paths:  paths,
		})
	}
	slices.SortFunc(out, func(a, b canonicalWorker) int {
		return cmp.Or(
			strings.Compare(a.holder, b.holder),
			strings.Compare(a.branch, b.branch),
			strings.Compare(a.root, b.root),
			strings.Compare(a.role, b.role),
			strings.Compare(strings.Join(a.paths, "\x00"), strings.Join(b.paths, "\x00")),
		)
	})

	counts := make(map[string]int, len(out))
	for i := range out {
		base := out[i].holder
		if base == "" {
			base = fmt.Sprintf("worker-%d", i+1)
		}
		counts[base]++
		if counts[base] == 1 {
			out[i].label = base
		} else {
			out[i].label = fmt.Sprintf("%s#%d", base, counts[base])
		}
	}
	return out
}

func detectWaveOverlaps(workers []canonicalWorker) ([]WavePathOverlap, map[string]map[string]bool) {
	edges := make(map[string]map[string]bool)
	seen := make(map[WavePathOverlap]bool)
	var overlaps []WavePathOverlap

	for i := 0; i < len(workers); i++ {
		if len(workers[i].paths) == 0 {
			continue
		}
		for j := i + 1; j < len(workers); j++ {
			if len(workers[j].paths) == 0 {
				continue
			}
			for _, ov := range compareWorkerScopes(workers[i], workers[j]) {
				if seen[ov] {
					continue
				}
				seen[ov] = true
				overlaps = append(overlaps, ov)
				addConflictEdge(edges, ov.LeftWorker, ov.RightWorker)
			}
		}
	}
	slices.SortFunc(overlaps, func(a, b WavePathOverlap) int {
		return cmp.Or(
			strings.Compare(a.LeftWorker, b.LeftWorker),
			strings.Compare(a.RightWorker, b.RightWorker),
			strings.Compare(a.Conflict, b.Conflict),
			strings.Compare(a.LeftPath, b.LeftPath),
			strings.Compare(a.RightPath, b.RightPath),
			strings.Compare(string(a.Kind), string(b.Kind)),
		)
	})
	return overlaps, edges
}

func compareWorkerScopes(left, right canonicalWorker) []WavePathOverlap {
	var out []WavePathOverlap
	for _, lp := range left.paths {
		for _, rp := range right.paths {
			if conflict, kind, ok := detectPathOverlap(lp, rp); ok {
				out = append(out, WavePathOverlap{
					LeftWorker: left.label, RightWorker: right.label,
					LeftPath: lp, RightPath: rp, Conflict: conflict, Kind: kind,
				})
			}
		}
	}
	return out
}

func analyzePackageCoupling(workers []canonicalWorker) (coupling float64, edges map[string]map[string]bool, commonDirs []string, allSmall bool, avgPaths float64, writeCount int) {
	type writerInfo struct {
		label string
		dirs  map[string]bool
	}
	writers := make([]writerInfo, 0, len(workers))
	allSmall = true
	totalPaths := 0

	for _, w := range workers {
		if len(w.paths) == 0 {
			continue
		}
		dirs := make(map[string]bool, len(w.paths))
		for _, p := range w.paths {
			dirs[pathPackageDir(p)] = true
		}
		if len(w.paths) > 2 {
			allSmall = false
		}
		totalPaths += len(w.paths)
		writers = append(writers, writerInfo{label: w.label, dirs: dirs})
	}

	writeCount = len(writers)
	if writeCount < 2 {
		return 0, nil, nil, false, float64(totalPaths), writeCount
	}
	avgPaths = float64(totalPaths) / float64(writeCount)

	edges = make(map[string]map[string]bool)
	totalPairs, coupledPairs := 0, 0
	for i := 0; i < len(writers); i++ {
		for j := i + 1; j < len(writers); j++ {
			totalPairs++
			if shareAnyKey(writers[i].dirs, writers[j].dirs) {
				coupledPairs++
				addConflictEdge(edges, writers[i].label, writers[j].label)
			}
		}
	}
	coupling = float64(coupledPairs) / float64(totalPairs)

	for d := range writers[0].dirs {
		if !slices.ContainsFunc(writers[1:], func(w writerInfo) bool { return !w.dirs[d] }) {
			commonDirs = append(commonDirs, d)
		}
	}
	slices.Sort(commonDirs)
	return coupling, edges, commonDirs, allSmall, avgPaths, writeCount
}

func buildSuggestedLayers(labels []string, conflicts map[string]map[string]bool) [][]string {
	var layers [][]string
	for _, label := range labels {
		adj := conflicts[label]
		idx := slices.IndexFunc(layers, func(layer []string) bool {
			return !slices.ContainsFunc(layer, func(m string) bool { return adj[m] })
		})
		if idx >= 0 {
			layers[idx] = append(layers[idx], label)
		} else {
			layers = append(layers, []string{label})
		}
	}
	return layers
}

func addConflictEdge(edges map[string]map[string]bool, a, b string) {
	if a == b {
		return
	}
	if edges[a] == nil {
		edges[a] = make(map[string]bool)
	}
	if edges[b] == nil {
		edges[b] = make(map[string]bool)
	}
	edges[a][b] = true
	edges[b][a] = true
}

func detectPathOverlap(a, b string) (string, WaveOverlapKind, bool) {
	if !hasGlobMeta(a) && !hasGlobMeta(b) {
		details := gitcheck.OverlapDetails([]string{a}, []string{b})
		if len(details) == 0 {
			return "", "", false
		}
		kind := WaveOverlapNested
		if foldPath(a) == foldPath(b) {
			kind = WaveOverlapExact
		}
		return details[0].Path, kind, true
	}
	return detectGlobOverlap(a, b)
}

func detectGlobOverlap(a, b string) (string, WaveOverlapKind, bool) {
	switch aGlob, bGlob := hasGlobMeta(a), hasGlobMeta(b); {
	case aGlob && !bGlob && globMatchesConcrete(a, b):
		return b, WaveOverlapGlob, true
	case !aGlob && bGlob && globMatchesConcrete(b, a):
		return a, WaveOverlapGlob, true
	case aGlob && bGlob && globsOverlap(a, b):
		if la, lb := len(globLiteralPrefix(a)), len(globLiteralPrefix(b)); la != lb {
			if la > lb {
				return a, WaveOverlapGlob, true
			}
			return b, WaveOverlapGlob, true
		}
		return min(a, b), WaveOverlapGlob, true
	default:
		return "", "", false
	}
}

func globMatchesConcrete(pattern, target string) bool {
	p, t := foldPath(pattern), foldPath(target)
	if !strings.HasSuffix(t, "/") {
		return globsOverlap(p, t)
	}
	pDir := globBaseDir(p)
	if pDir == t || strings.HasPrefix(pDir, t) {
		return true
	}
	if !strings.HasPrefix(t, pDir) {
		return false
	}
	if strings.Contains(p, "**") {
		return true
	}
	pSegs, tSegs := strings.Split(strings.TrimSuffix(p, "/"), "/"), strings.Split(strings.TrimSuffix(t, "/"), "/")
	if len(pSegs) < len(tSegs) {
		return false
	}
	for i := range tSegs {
		if !matchGlobSegment(pSegs[i], tSegs[i]) {
			return false
		}
	}
	return true
}

func globsOverlap(a, b string) bool {
	pa, pb := foldPath(a), foldPath(b)
	if pa == pb {
		return true
	}
	aSegs := strings.Split(strings.TrimSuffix(pa, "/"), "/")
	bSegs := strings.Split(strings.TrimSuffix(pb, "/"), "/")
	dp := make([][]bool, len(aSegs)+1)
	for i := range dp {
		dp[i] = make([]bool, len(bSegs)+1)
	}
	dp[0][0] = true
	for i := 0; i <= len(aSegs); i++ {
		for j := 0; j <= len(bSegs); j++ {
			if i > 0 && aSegs[i-1] == "**" {
				dp[i][j] = dp[i][j] || dp[i-1][j] || (j > 0 && dp[i][j-1])
			}
			if j > 0 && bSegs[j-1] == "**" {
				dp[i][j] = dp[i][j] || dp[i][j-1] || (i > 0 && dp[i-1][j])
			}
			if i > 0 && j > 0 && dp[i-1][j-1] && globSegmentsOverlap(aSegs[i-1], bSegs[j-1]) {
				dp[i][j] = true
			}
		}
	}
	return dp[len(aSegs)][len(bSegs)]
}

func globSegmentsOverlap(a, b string) bool {
	aGlob, bGlob := hasGlobMeta(a), hasGlobMeta(b)
	switch {
	case !aGlob && !bGlob:
		return a == b
	case aGlob && !bGlob:
		return matchGlobSegment(a, b)
	case !aGlob && bGlob:
		return matchGlobSegment(b, a)
	default:
		preA, sufA := segmentLiteralEdges(a)
		preB, sufB := segmentLiteralEdges(b)
		return (strings.HasPrefix(preA, preB) || strings.HasPrefix(preB, preA)) &&
			(strings.HasSuffix(sufA, sufB) || strings.HasSuffix(sufB, sufA))
	}
}

func segmentLiteralEdges(seg string) (prefix, suffix string) {
	first := strings.IndexAny(seg, "*?[")
	if first < 0 {
		return seg, seg
	}
	last := max(strings.LastIndexAny(seg, "*?]"), first)
	return seg[:first], seg[last+1:]
}

func matchGlobSegment(pattern, value string) bool {
	ok, err := path.Match(pattern, value)
	return err == nil && ok
}

func hasGlobMeta(p string) bool { return strings.ContainsAny(p, "*?[") }

func globLiteralPrefix(p string) string {
	if idx := strings.IndexAny(p, "*?["); idx >= 0 {
		return p[:idx]
	}
	return p
}

func globBaseDir(p string) string {
	lit := globLiteralPrefix(p)
	if slash := strings.LastIndex(lit, "/"); slash >= 0 {
		return lit[:slash+1]
	}
	return ""
}

func pathPackageDir(p string) string {
	if hasGlobMeta(p) {
		return cmp.Or(strings.TrimSuffix(globBaseDir(p), "/"), ".")
	}
	if strings.HasSuffix(p, "/") {
		return cmp.Or(strings.TrimSuffix(p, "/"), ".")
	}
	return path.Dir(p)
}

func foldPath(p string) string { return norm.NFC.String(cases.Fold().String(p)) }

func normalizeConventionPath(raw string) string {
	p := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	for strings.HasPrefix(p, "./") {
		p = strings.TrimPrefix(p, "./")
	}
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	return p
}

func normalizeUniqueStrings(items []string, clean func(string) string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		s := clean(raw)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

func shareAnyKey(a, b map[string]bool) bool {
	for k := range a {
		if b[k] {
			return true
		}
	}
	return false
}

func escapeTableCell(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "|", "\\|"), "\n", " ")
}

func nonEmptyOrDash(s string) string { return cmp.Or(s, "-") }
