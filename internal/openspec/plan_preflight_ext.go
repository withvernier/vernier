package openspec

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	genPagesTestPath        = "scripts/gen_pages_test.go"
	maxReverseWebTestFanout = 20
	maxArchRefADRFanout     = 6
	maxArchRefSpecFanout    = 4
	maxGoPkgImporterFanout  = 25
	maxGoPkgScanFiles       = 2000
)

var tsImportSpecRe = regexp.MustCompile(`(?m)(?:(?:\b(?:from|import)\s+)|(?:\b(?:import|require)\s*\(\s*)|(?:\b(?:mock\.module|vi\.mock|jest\.mock)\s*\(\s*))["']([^"'\n]+)["']`)

func analyzeExtendedPlanDependencies(ctx *depAnalysisCtx, clean string, isDir bool, planned []normalizedPlannedPath) []depReason {
	var deps []depReason
	if !isDir && isWebSourceModulePath(clean) && ctx.hasFile(clean) {
		deps = append(deps, analyzeReverseWebTestDeps(ctx, clean)...)
	}
	if isArchOrADRPlanPath(clean, isDir) {
		deps = append(deps, analyzeArchAndADRDeps(ctx, clean, planned)...)
	}
	if isDir && isGoPackageDirPath(ctx, clean) {
		deps = append(deps, analyzeGoPackageDirDeps(ctx, clean)...)
	}
	return deps
}

func isWebSourceModulePath(clean string) bool {
	lower := strings.ToLower(clean)
	if !strings.HasPrefix(clean, "web/src/") || strings.HasPrefix(clean, orvalGeneratedDirPath) {
		return false
	}
	if (!strings.HasSuffix(lower, ".ts") && !strings.HasSuffix(lower, ".tsx")) || strings.HasSuffix(lower, ".d.ts") {
		return false
	}
	return !isWebTestOrFixturePath(clean)
}

func isReverseWebTestFile(rel string) bool {
	lower := strings.ToLower(rel)
	if strings.HasPrefix(rel, orvalGeneratedDirPath) {
		return false
	}
	isTS := strings.HasSuffix(lower, ".ts") || strings.HasSuffix(lower, ".tsx")
	if !isTS {
		return false
	}
	if strings.HasPrefix(lower, "web/test/") {
		return true
	}
	if !strings.HasPrefix(lower, "web/src/") {
		return false
	}
	base := path.Base(lower)
	return strings.Contains(base, ".test.") || strings.Contains(base, ".spec.")
}

func stripTSExt(p string) string {
	if idx := strings.IndexAny(p, "?#"); idx >= 0 {
		p = p[:idx]
	}
	lower := strings.ToLower(p)
	for _, ext := range []string{".tsx", ".ts", ".jsx", ".js", ".mts", ".cts", ".mjs", ".cjs"} {
		if strings.HasSuffix(lower, ext) {
			return p[:len(p)-len(ext)]
		}
	}
	return p
}

func analyzeReverseWebTestDeps(ctx *depAnalysisCtx, clean string) []depReason {
	targetNoExt := stripTSExt(clean)
	subPathNoExt := strings.TrimPrefix(targetNoExt, "web/src/")
	baseName := path.Base(targetNoExt)
	isIndex := baseName == "index"
	dirTarget := path.Dir(targetNoExt)
	dirSubPath := path.Dir(subPathNoExt)

	needle := []byte(baseName)
	if isIndex {
		needle = []byte(path.Base(dirTarget))
	}

	var matches []string
	for _, tf := range ctx.getWebTestFiles() {
		if !isReverseWebTestFile(tf) {
			continue
		}
		raw := ctx.readFileCapped(tf, maxDepFileReadBytes)
		if len(raw) == 0 || !bytes.Contains(raw, needle) {
			continue
		}
		for _, sub := range tsImportSpecRe.FindAllSubmatch(raw, -1) {
			if len(sub) < 2 {
				continue
			}
			if matchesWebModuleImport(tf, string(sub[1]), targetNoExt, subPathNoExt, dirTarget, dirSubPath, isIndex) {
				matches = append(matches, tf)
				break
			}
		}
	}
	if len(matches) == 0 || len(matches) > maxReverseWebTestFanout {
		return nil
	}
	deps := make([]depReason, 0, len(matches))
	reason := fmt.Sprintf("web-тест напрямую импортирует %s", clean)
	for _, tf := range matches {
		deps = append(deps, depReason{target: tf, reason: reason})
	}
	return deps
}

func matchesWebModuleImport(testFile, spec, targetNoExt, subPathNoExt, dirTarget, dirSubPath string, isIndex bool) bool {
	s := stripTSExt(strings.TrimSpace(spec))
	if s == "" {
		return false
	}
	matchesTarget := func(resolved string) bool {
		return resolved == targetNoExt || (isIndex && resolved == dirTarget)
	}
	switch {
	case strings.HasPrefix(s, "@/"):
		return matchesTarget(path.Clean("web/src/" + strings.TrimPrefix(s, "@/")))
	case strings.HasPrefix(s, "./"), strings.HasPrefix(s, "../"):
		resolved := path.Clean(path.Join(path.Dir(testFile), s))
		if matchesTarget(resolved) {
			return true
		}
		return strings.HasSuffix(s, "/"+subPathNoExt) || (isIndex && dirSubPath != "." && strings.HasSuffix(s, "/"+dirSubPath))
	case strings.HasPrefix(s, "web/src/"):
		return matchesTarget(path.Clean(s))
	case strings.HasPrefix(s, "src/"):
		return matchesTarget(path.Clean("web/" + s))
	default:
		return false
	}
}

func isArchOrADRPlanPath(clean string, isDir bool) bool {
	if clean == manifest {
		return true
	}
	if (isDir && clean == "docs/adr") || (strings.HasPrefix(clean, "docs/adr/ADR-") && strings.HasSuffix(clean, ".md")) {
		return true
	}
	return (isDir && clean == "openspec/specs") || (strings.HasPrefix(clean, "openspec/specs/") && path.Base(clean) == "spec.md")
}

func analyzeArchAndADRDeps(ctx *depAnalysisCtx, clean string, planned []normalizedPlannedPath) []depReason {
	var deps []depReason
	if ctx.hasFile(genPagesTestPath) {
		deps = append(deps, depReason{
			target: genPagesTestPath,
			reason: fmt.Sprintf("портальный тест проверяет C4/ADR/specs после изменений в %s", clean),
		})
	}
	if clean != manifest {
		return deps
	}
	arch, err := LoadArchitecture(ctx.repoDir)
	if err != nil || len(arch.Components) == 0 {
		return deps
	}
	targeted := detectTargetedC4Components(ctx, arch, planned)
	if len(targeted) == 0 || len(targeted) > 4 {
		return deps
	}
	for _, comp := range targeted {
		deps = append(deps, findADRCrossRefsForComponent(ctx, comp)...)
		deps = append(deps, findSpecCrossRefsForComponent(ctx, comp)...)
	}
	return deps
}

func detectTargetedC4Components(ctx *depAnalysisCtx, arch Architecture, planned []normalizedPlannedPath) []Component {
	var dirMatches []Component
	var fallbackMatches []Component
	seenDir := make(map[string]bool)
	seenFallback := make(map[string]bool)

	for _, comp := range arch.Components {
		if componentCoveredByPlannedDir(comp, planned) {
			if !seenDir[comp.ID] {
				seenDir[comp.ID] = true
				dirMatches = append(dirMatches, comp)
			}
			continue
		}
		if componentTouchedByPlannedPaths(ctx, comp, planned) && !seenFallback[comp.ID] {
			seenFallback[comp.ID] = true
			fallbackMatches = append(fallbackMatches, comp)
		}
	}
	if len(dirMatches) > 0 {
		return dirMatches
	}
	return fallbackMatches
}

func componentCoveredByPlannedDir(comp Component, planned []normalizedPlannedPath) bool {
	for _, code := range comp.Code {
		normCode, _ := normalizePreflightPath(code)
		if normCode == "" {
			continue
		}
		for _, p := range planned {
			if p.isDir && (normCode == p.clean || strings.HasPrefix(normCode, p.clean+"/")) {
				return true
			}
		}
	}
	return false
}

func componentTouchedByPlannedPaths(ctx *depAnalysisCtx, comp Component, planned []normalizedPlannedPath) bool {
	for _, p := range planned {
		if p.clean == manifest {
			continue
		}
		for _, code := range comp.Code {
			normCode, _ := normalizePreflightPath(code)
			if normCode == "" {
				continue
			}
			if p.clean == normCode || strings.HasPrefix(p.clean, normCode+"/") {
				return true
			}
		}
		if !p.isDir && strings.HasPrefix(p.clean, "docs/adr/ADR-") && strings.HasSuffix(p.clean, ".md") {
			if adrPathTargetsComponent(ctx, p.clean, comp.ID) {
				return true
			}
		}
	}
	return false
}

func adrPathTargetsComponent(ctx *depAnalysisCtx, adrPath, compID string) bool {
	if ctx.hasFile(adrPath) {
		return slices.Contains(extractADRAffectsC4(ctx.readFileCapped(adrPath, maxDepFileReadBytes)), compID)
	}
	if len(compID) < 4 {
		return false
	}
	stem := strings.ToLower(strings.TrimSuffix(path.Base(adrPath), ".md"))
	return strings.Contains(stem, "-"+compID+"-") || strings.HasSuffix(stem, "-"+compID)
}

func findADRCrossRefsForComponent(ctx *depAnalysisCtx, comp Component) []depReason {
	var matches []string
	for _, f := range ctx.idx.allFiles {
		if !strings.HasPrefix(f, "docs/adr/ADR-") || !strings.HasSuffix(f, ".md") {
			continue
		}
		if slices.Contains(extractADRAffectsC4(ctx.readFileCapped(f, maxDepFileReadBytes)), comp.ID) {
			matches = append(matches, f)
		}
	}
	if len(matches) == 0 || len(matches) > maxArchRefADRFanout {
		return nil
	}
	deps := make([]depReason, 0, len(matches))
	reason := fmt.Sprintf("ADR ссылается на C4-компонент %s в affects_c4", comp.ID)
	for _, f := range matches {
		deps = append(deps, depReason{target: f, reason: reason})
	}
	return deps
}

func findSpecCrossRefsForComponent(ctx *depAnalysisCtx, comp Component) []depReason {
	var matches []string
	for _, f := range ctx.idx.allFiles {
		if !strings.HasPrefix(f, "openspec/specs/") || path.Base(f) != "spec.md" {
			continue
		}
		raw := ctx.readFileCapped(f, maxDepFileReadBytes)
		if specMentionsComponent(raw, comp) {
			matches = append(matches, f)
		}
	}
	if len(matches) == 0 || len(matches) > maxArchRefSpecFanout {
		return nil
	}
	deps := make([]depReason, 0, len(matches))
	reason := fmt.Sprintf("спецификация упоминает C4-компонент %s", comp.ID)
	for _, f := range matches {
		deps = append(deps, depReason{target: f, reason: reason})
	}
	return deps
}

func specMentionsComponent(raw []byte, comp Component) bool {
	if len(raw) == 0 {
		return false
	}
	for _, code := range comp.Code {
		normCode, _ := normalizePreflightPath(code)
		if normCode != "" && containsPathToken(raw, normCode) {
			return true
		}
	}
	if len(comp.ID) >= 4 && bytes.Contains(raw, []byte("`"+comp.ID+"`")) {
		return true
	}
	return false
}

func extractADRAffectsC4(raw []byte) []string {
	lines := strings.Split(string(raw), "\n")
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != "---" {
		return nil
	}
	for i := 1; i < len(lines) && i < 30; i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "---" {
			break
		}
		rest, ok := strings.CutPrefix(trimmed, "affects_c4:")
		if !ok {
			continue
		}
		rest = strings.TrimSpace(rest)
		if strings.HasPrefix(rest, "[") && strings.HasSuffix(rest, "]") {
			inner := strings.TrimSpace(rest[1 : len(rest)-1])
			if inner == "" {
				return nil
			}
			parts := strings.Split(inner, ",")
			out := make([]string, 0, len(parts))
			for _, p := range parts {
				if v := strings.Trim(strings.TrimSpace(p), `"'`); v != "" {
					out = append(out, v)
				}
			}
			return out
		}
		var out []string
		for j := i + 1; j < len(lines) && j < 40; j++ {
			item := strings.TrimSpace(lines[j])
			if item == "---" || !strings.HasPrefix(item, "-") {
				break
			}
			if v := strings.Trim(strings.TrimSpace(strings.TrimPrefix(item, "-")), `"'`); v != "" {
				out = append(out, v)
			}
		}
		return out
	}
	return nil
}

func isGoPackageDirPath(ctx *depAnalysisCtx, clean string) bool {
	if !ctx.hasDir(clean) {
		return false
	}
	for _, f := range ctx.idx.dirFiles[clean] {
		if strings.HasSuffix(f, ".go") {
			return true
		}
	}
	if !strings.Contains(clean, "/") {
		return false
	}
	prefix := clean + "/"
	for _, f := range ctx.idx.allFiles {
		if strings.HasPrefix(f, prefix) && strings.HasSuffix(f, ".go") {
			return true
		}
	}
	return false
}

func analyzeGoPackageDirDeps(ctx *depAnalysisCtx, clean string) []depReason {
	modPath := readGoModulePath(ctx)
	importPath := ""
	if modPath != "" {
		importPath = modPath + "/" + clean
	}
	relPkgRef := "./" + clean
	dirPrefix := clean + "/"

	var deps []depReason
	var expImporters []string
	var otherImporters []string
	scannedGo := 0

	for _, f := range ctx.idx.allFiles {
		if isMakefilePath(f) {
			raw := ctx.readFileCapped(f, maxDepFileReadBytes)
			if containsPathToken(raw, relPkgRef) || (importPath != "" && containsPathToken(raw, importPath)) {
				deps = append(deps, depReason{
					target: f,
					reason: fmt.Sprintf("Makefile ссылается на Go-пакет %s", relPkgRef),
				})
			}
			continue
		}
		if importPath == "" || !strings.HasSuffix(f, ".go") || isGeneratedGoPath(f) || strings.HasPrefix(f, dirPrefix) {
			continue
		}
		if scannedGo >= maxGoPkgScanFiles {
			continue
		}
		scannedGo++
		raw := ctx.readFileCapped(f, maxDepFileReadBytes)
		if len(raw) == 0 || !bytes.Contains(raw, []byte(importPath)) {
			continue
		}
		if !goFileImportsPackage(f, raw, importPath) {
			continue
		}
		if strings.HasPrefix(f, "experiments/") {
			expImporters = append(expImporters, f)
		} else {
			otherImporters = append(otherImporters, f)
		}
	}

	for _, f := range expImporters {
		deps = append(deps, depReason{
			target: f,
			reason: fmt.Sprintf("эксперимент импортирует Go-пакет %s", importPath),
		})
	}
	if len(otherImporters) <= maxGoPkgImporterFanout {
		for _, f := range otherImporters {
			deps = append(deps, depReason{
				target: f,
				reason: fmt.Sprintf("импортирует Go-пакет %s", importPath),
			})
		}
	}
	return deps
}

func readGoModulePath(ctx *depAnalysisCtx) string {
	raw := ctx.readFileCapped("go.mod", maxDepFileReadBytes)
	if len(raw) == 0 {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		rest, ok := strings.CutPrefix(trimmed, "module ")
		if !ok {
			continue
		}
		if idx := strings.Index(rest, "//"); idx >= 0 {
			rest = rest[:idx]
		}
		return strings.Trim(strings.TrimSpace(rest), `"'`)
	}
	return ""
}

func isMakefilePath(rel string) bool {
	return rel == "Makefile" || (strings.HasPrefix(rel, "mk/") && strings.HasSuffix(rel, ".mk"))
}

func goFileImportsPackage(relPath string, raw []byte, importPath string) bool {
	file, err := parser.ParseFile(token.NewFileSet(), relPath, raw, parser.ImportsOnly)
	if err != nil {
		return bytes.Contains(raw, []byte(`"`+importPath+`"`)) || bytes.Contains(raw, []byte(`"`+importPath+`/`))
	}
	prefix := importPath + "/"
	for _, imp := range file.Imports {
		val, unqErr := strconv.Unquote(imp.Path.Value)
		if unqErr != nil {
			continue
		}
		if val == importPath || strings.HasPrefix(val, prefix) {
			return true
		}
	}
	return false
}

func containsPathToken(data []byte, tokenStr string) bool {
	if len(data) == 0 || tokenStr == "" {
		return false
	}
	needle := []byte(tokenStr)
	for off := 0; off < len(data); {
		idx := bytes.Index(data[off:], needle)
		if idx < 0 {
			return false
		}
		start, end := off+idx, off+idx+len(needle)
		leftOK := start == 0 || !isPathTokenChar(data[start-1])
		rightOK := end == len(data) || (!isIdentByte(data[end]) && data[end] != '-')
		if leftOK && rightOK {
			return true
		}
		off = end
	}
	return false
}

func isPathTokenChar(b byte) bool {
	return isIdentByte(b) || b == '-' || b == '.' || b == '/'
}
