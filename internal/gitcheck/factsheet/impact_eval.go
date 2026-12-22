package factsheet

import (
	"encoding/json"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"

	"vernier/internal/langast"
)

type impactPlan struct {
	changedPkgs    []string
	goImportToPkg  map[string]string
	tsStemToFile   map[string]string
	depToManifest  map[string][]int // token -> indices into state.manifestDeltas
	literalTokens  []string
}

type pkgJSONManifest struct {
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
}

func computeManifestDeltas(files []changedFile) []ManifestDelta {
	var deltas []ManifestDelta
	for i := range files {
		cf := &files[i]
		base := path.Base(cf.path)
		switch base {
		case "go.mod":
			if d, ok := diffGoMod(cf.path, cf.beforeSrc, cf.afterSrc); ok {
				deltas = append(deltas, d)
			}
		case "package.json":
			if d, ok := diffPackageJSON(cf.path, cf.beforeSrc, cf.afterSrc); ok {
				deltas = append(deltas, d)
			}
		}
	}
	slices.SortFunc(deltas, func(a, b ManifestDelta) int {
		return strings.Compare(a.File, b.File)
	})
	return deltas
}

func diffGoMod(filePath string, beforeSrc, afterSrc []byte) (ManifestDelta, bool) {
	beforeMod, _ := modfile.Parse(filePath, beforeSrc, nil)
	afterMod, _ := modfile.Parse(filePath, afterSrc, nil)
	if beforeMod == nil && afterMod == nil {
		return ManifestDelta{}, false
	}
	d := ManifestDelta{File: filePath}
	beforeGo, afterGo := "", ""
	if beforeMod != nil && beforeMod.Go != nil {
		beforeGo = beforeMod.Go.Version
	}
	if afterMod != nil && afterMod.Go != nil {
		afterGo = afterMod.Go.Version
	}
	if beforeGo != afterGo && (beforeGo != "" || afterGo != "") {
		d.ModuleWide = true
	}

	beforeReqs := goModRequires(beforeMod)
	afterReqs := goModRequires(afterMod)
	d.AddedDeps, d.RemovedDeps, d.ChangedDeps = diffDepMaps(beforeReqs, afterReqs)
	if !d.ModuleWide && len(d.AddedDeps) == 0 && len(d.RemovedDeps) == 0 && len(d.ChangedDeps) == 0 {
		return ManifestDelta{}, false
	}
	return d, true
}

func goModRequires(f *modfile.File) map[string]string {
	out := map[string]string{}
	if f == nil {
		return out
	}
	for _, r := range f.Require {
		if r != nil && r.Mod.Path != "" {
			out[r.Mod.Path] = r.Mod.Version
		}
	}
	return out
}

func diffPackageJSON(filePath string, beforeSrc, afterSrc []byte) (ManifestDelta, bool) {
	beforeDeps := parsePackageJSONDeps(beforeSrc)
	afterDeps := parsePackageJSONDeps(afterSrc)
	added, removed, changed := diffDepMaps(beforeDeps, afterDeps)
	if len(added) == 0 && len(removed) == 0 && len(changed) == 0 {
		return ManifestDelta{}, false
	}
	return ManifestDelta{
		File:        filePath,
		AddedDeps:   added,
		RemovedDeps: removed,
		ChangedDeps: changed,
	}, true
}

func parsePackageJSONDeps(src []byte) map[string]string {
	out := map[string]string{}
	if len(src) == 0 {
		return out
	}
	var m pkgJSONManifest
	if err := json.Unmarshal(src, &m); err != nil {
		return out
	}
	for k, v := range m.Dependencies {
		out[k] = v
	}
	for k, v := range m.DevDependencies {
		if _, exists := out[k]; !exists {
			out[k] = v
		}
	}
	return out
}

func diffDepMaps(before, after map[string]string) (added, removed, changed []string) {
	for k, afterVer := range after {
		beforeVer, existed := before[k]
		if !existed {
			added = append(added, k)
		} else if beforeVer != afterVer {
			changed = append(changed, k)
		}
	}
	for k := range before {
		if _, exists := after[k]; !exists {
			removed = append(removed, k)
		}
	}
	slices.Sort(added)
	slices.Sort(removed)
	slices.Sort(changed)
	return added, removed, changed
}

func planImpactChecks(state *diffState) impactPlan {
	plan := impactPlan{
		goImportToPkg: map[string]string{},
		tsStemToFile:  map[string]string{},
		depToManifest: map[string][]int{},
	}
	changedSet := map[string]bool{}
	for i := range state.files {
		cf := &state.files[i]
		if cf.isGenerated || !isGoOrTS(cf.lang) {
			continue
		}
		dir := path.Dir(cf.path)
		changedSet[dir] = true
		if !cf.isTest {
			registerDownstreamProbe(cf, dir, state.goModule, &plan)
		}
	}
	plan.changedPkgs = mapKeysSorted(changedSet)
	for idx, md := range state.manifestDeltas {
		for _, dep := range mergeUniqueStrings(md.AddedDeps, md.RemovedDeps, md.ChangedDeps) {
			plan.depToManifest[dep] = append(plan.depToManifest[dep], idx)
			plan.literalTokens = append(plan.literalTokens, dep)
		}
	}
	return plan
}

func registerDownstreamProbe(cf *changedFile, dir, goModule string, plan *impactPlan) {
	if cf.lang == langast.LangGo && goModule != "" {
		imp := goModule
		if dir != "." {
			imp = goModule + "/" + dir
		}
		tok := `"` + imp + `"`
		if _, exists := plan.goImportToPkg[tok]; !exists {
			plan.goImportToPkg[tok] = dir
			plan.literalTokens = append(plan.literalTokens, tok)
		}
		return
	}
	if !isTSLang(cf.lang) {
		return
	}
	stem := tsImportStem(cf.path)
	if len(stem) < 3 {
		return
	}
	tok := "/" + stem
	if _, exists := plan.tsStemToFile[tok]; !exists {
		plan.tsStemToFile[tok] = cf.path
		plan.literalTokens = append(plan.literalTokens, tok)
	}
}

func tsImportStem(rel string) string {
	base := path.Base(rel)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if strings.EqualFold(stem, "index") {
		parent := path.Base(path.Dir(rel))
		if parent != "." && parent != "/" {
			return parent
		}
		return ""
	}
	return stem
}

func resolveImpactAndEval(
	state *diffState,
	plan impactPlan,
	literalHits map[string]map[string]int,
	outcomes []EvalOutcomeInput,
	sheet *FactSheet,
) {
	changedSet := make(map[string]bool, len(plan.changedPkgs))
	for _, p := range plan.changedPkgs {
		changedSet[p] = true
	}
	downstreamSet := collectDownstreamPackages(plan, literalHits, changedSet)
	deltas := slices.Clone(state.manifestDeltas)
	resolveManifestAffectedPackages(deltas, plan.depToManifest, literalHits, changedSet, downstreamSet)
	state.manifestDeltas = deltas

	evaluated := collectEvaluatedPackages(outcomes, state.goModule)
	downstream := mapKeysSorted(downstreamSet)

	sheet.ImpactEval = ImpactEvalReport{
		ChangedPackages:               plan.changedPkgs,
		DownstreamPackages:            downstream,
		EvaluatedPackages:             evaluated,
		UnevaluatedChangedPackages:    filterUnevaluated(plan.changedPkgs, evaluated),
		UnevaluatedDownstreamPackages: filterUnevaluated(downstream, evaluated),
		ManifestDeltas:                deltas,
		ManifestChangesUnevaluated:    collectUnevaluatedManifests(deltas, evaluated),
	}
}

func collectDownstreamPackages(plan impactPlan, literalHits map[string]map[string]int, changedSet map[string]bool) map[string]bool {
	downstream := map[string]bool{}
	addHits := func(tokens map[string]string, allow func(langast.Language) bool) {
		for tok := range tokens {
			for file := range literalHits[tok] {
				if !allow(langast.DetectByPath(file)) || langast.IsGeneratedPath(file) {
					continue
				}
				if dir := path.Dir(file); !changedSet[dir] {
					downstream[dir] = true
				}
			}
		}
	}
	addHits(plan.goImportToPkg, func(l langast.Language) bool { return l == langast.LangGo })
	addHits(plan.tsStemToFile, isTSLang)
	return downstream
}

func resolveManifestAffectedPackages(
	deltas []ManifestDelta,
	depToManifest map[string][]int,
	literalHits map[string]map[string]int,
	changedSet, downstreamSet map[string]bool,
) {
	for dep, indices := range depToManifest {
		files := literalHits[dep]
		for _, idx := range indices {
			applyManifestDepHits(&deltas[idx], files, changedSet, downstreamSet)
		}
	}
}

func applyManifestDepHits(md *ManifestDelta, files map[string]int, changedSet, downstreamSet map[string]bool) {
	isGoMod := path.Base(md.File) == "go.mod"
	manifestDir := path.Dir(md.File)
	affected := make(map[string]bool, len(md.AffectedPkgs))
	for _, p := range md.AffectedPkgs {
		affected[p] = true
	}
	for file := range files {
		if !manifestFileMatches(file, isGoMod, manifestDir) {
			continue
		}
		dir := path.Dir(file)
		affected[dir] = true
		if !changedSet[dir] {
			downstreamSet[dir] = true
		}
	}
	md.AffectedPkgs = mapKeysSorted(affected)
}

func manifestFileMatches(file string, isGoMod bool, manifestDir string) bool {
	if langast.IsGeneratedPath(file) {
		return false
	}
	lang := langast.DetectByPath(file)
	if isGoMod {
		return lang == langast.LangGo
	}
	if !isTSLang(lang) {
		return false
	}
	return manifestDir == "." || strings.HasPrefix(file, manifestDir+"/")
}

func filterUnevaluated(pkgs, evaluated []string) []string {
	var out []string
	for _, pkg := range pkgs {
		if !isPackageEvaluated(pkg, evaluated) {
			out = append(out, pkg)
		}
	}
	return out
}

func collectUnevaluatedManifests(deltas []ManifestDelta, evaluated []string) []string {
	var out []string
	for _, md := range deltas {
		if isManifestUnevaluated(md, evaluated) {
			out = append(out, md.File)
		}
	}
	return out
}

func isManifestUnevaluated(md ManifestDelta, evaluated []string) bool {
	if md.ModuleWide {
		return !slices.Contains(evaluated, "...")
	}
	if len(md.AffectedPkgs) > 0 {
		for _, pkg := range md.AffectedPkgs {
			if !isPackageEvaluated(pkg, evaluated) {
				return true
			}
		}
		return false
	}
	dir := path.Dir(md.File)
	return !isPackageEvaluated(dir, evaluated)
}

func collectEvaluatedPackages(outcomes []EvalOutcomeInput, goModule string) []string {
	set := map[string]bool{}
	for _, out := range outcomes {
		if !out.Passed {
			continue
		}
		hasAuthoritativePkgs := false
		for _, pkg := range out.Packages {
			if norm := normalizeEvalPattern(pkg, goModule); norm != "" {
				set[norm] = true
				hasAuthoritativePkgs = true
			}
		}
		for _, pkg := range parseCommandPackagesWithMode(out.Command, goModule, hasAuthoritativePkgs) {
			if norm := normalizeEvalPattern(pkg, goModule); norm != "" {
				set[norm] = true
			}
		}
	}
	return mapKeysSorted(set)
}

func normalizeEvalPattern(raw, goModule string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if goModule != "" {
		if s == goModule {
			return "."
		}
		if rest, ok := strings.CutPrefix(s, goModule+"/"); ok {
			s = rest
		}
	}
	if s == "./..." || s == "..." {
		return "..."
	}
	s = strings.TrimPrefix(s, "./")
	s = strings.TrimSuffix(s, "/")
	if s == "" {
		return "."
	}
	return s
}

func isPackageEvaluated(pkg string, patterns []string) bool {
	for _, pat := range patterns {
		if pat == "..." || pat == pkg {
			return true
		}
		if prefix, ok := strings.CutSuffix(pat, "/..."); ok {
			if pkg == prefix || strings.HasPrefix(pkg, prefix+"/") {
				return true
			}
		}
		if isSourceOrTestFilePattern(pat) && path.Dir(pat) == pkg {
			return true
		}
	}
	return false
}

func isSourceOrTestFilePattern(pat string) bool {
	ext := strings.ToLower(filepath.Ext(pat))
	if ext == "" || ext == "." {
		return false
	}
	switch ext {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".mts", ".cts",
		".py", ".java", ".kt", ".scala", ".rs", ".swift", ".rb", ".php",
		".c", ".cc", ".cpp", ".h", ".hpp", ".cs":
		return true
	default:
		return false
	}
}

func mapKeysSorted(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
