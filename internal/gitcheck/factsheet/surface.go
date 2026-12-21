package factsheet

import (
	"regexp"
	"slices"
	"strings"

	"vernier/internal/gitcheck/testguard"
	"vernier/internal/langast"
)

type sideEffectRule struct {
	category string
	pattern  string
	useCode  bool // true when the pattern may match inside string literals (e.g. imports)
	re       *regexp.Regexp
}

var sideEffectRules = []sideEffectRule{
	{category: "env", pattern: "os.Getenv", re: regexp.MustCompile(`\bos\.Getenv\s*\(`)},
	{category: "env", pattern: "os.LookupEnv", re: regexp.MustCompile(`\bos\.LookupEnv\s*\(`)},
	{category: "env", pattern: "process.env", re: regexp.MustCompile(`\bprocess\.env\b`)},
	{category: "env", pattern: "Bun.env", re: regexp.MustCompile(`\bBun\.env\b`)},

	{category: "exec", pattern: "exec.Command", re: regexp.MustCompile(`\bexec\.Command(?:Context)?\s*\(`)},
	{category: "exec", pattern: "Bun.spawn", re: regexp.MustCompile(`\bBun\.spawn(?:Sync)?\s*\(`)},
	{category: "exec", pattern: "child_process", useCode: true, re: regexp.MustCompile(`["'](?:node:)?child_process["']|\bchild_process\b`)},

	{category: "fs", pattern: "os.WriteFile", re: regexp.MustCompile(`\bos\.WriteFile\s*\(`)},
	{category: "fs", pattern: "os.Remove", re: regexp.MustCompile(`\bos\.Remove(?:All)?\s*\(`)},
	{category: "fs", pattern: "fs.writeFile", re: regexp.MustCompile(`\bfs\.writeFile(?:Sync)?\s*\(`)},
	{category: "fs", pattern: "fs.rm", re: regexp.MustCompile(`\bfs\.(?:rm|rmSync|unlink|unlinkSync)\s*\(`)},
	{category: "fs", pattern: "Bun.write", re: regexp.MustCompile(`\bBun\.write\s*\(`)},

	{category: "net", pattern: "http.Get", re: regexp.MustCompile(`\bhttp\.(?:Get|Post|PostForm|Head)\s*\(`)},
	{category: "net", pattern: "net.Dial", re: regexp.MustCompile(`\bnet\.Dial(?:Timeout|Context)?\s*\(`)},
	{category: "net", pattern: "fetch(", re: regexp.MustCompile(`(?:^|[^.\w$])fetch\s*\(`)},
}

func analyzeSurfaceAndSideEffects(state *diffState, sheet *FactSheet) {
	var allChanges []SurfaceChange
	extImportSet := map[string]bool{}
	hasBreaking := false

	for i := range state.files {
		cf := &state.files[i]
		if cf.isTest || cf.isGenerated {
			continue
		}
		if cf.hasBeforeOutline || cf.hasAfterOutline {
			changes, breaking := diffFileSurface(cf)
			allChanges = append(allChanges, changes...)
			hasBreaking = hasBreaking || breaking
			collectAddedExternalImports(cf, state.goModule, extImportSet)
		}
		if cf.status != "D" && len(cf.afterSrc) > 0 && cf.lang != langast.LangUnknown {
			sheet.SideEffects = append(sheet.SideEffects, scanProdSideEffects(cf)...)
		}
	}

	slices.SortFunc(allChanges, func(a, b SurfaceChange) int {
		if a.File != b.File {
			return strings.Compare(a.File, b.File)
		}
		if a.Change != b.Change {
			return strings.Compare(a.Change, b.Change)
		}
		return strings.Compare(a.Symbol, b.Symbol)
	})

	total := len(allChanges)
	truncated := false
	shown := allChanges
	if len(shown) > MaxSurfaceDelta {
		shown = shown[:MaxSurfaceDelta]
		truncated = true
	}

	slices.SortFunc(sheet.SideEffects, func(a, b SideEffectHit) int {
		if a.File != b.File {
			return strings.Compare(a.File, b.File)
		}
		if a.Line != b.Line {
			return a.Line - b.Line
		}
		if a.Category != b.Category {
			return strings.Compare(a.Category, b.Category)
		}
		return strings.Compare(a.Pattern, b.Pattern)
	})

	sheet.Surface = SurfaceDelta{
		Changes:              shown,
		TotalChanges:         total,
		Truncated:            truncated,
		HasBreaking:          hasBreaking,
		AddedExternalImports: mapKeysSorted(extImportSet),
		ManifestDeltas:       slices.Clone(state.manifestDeltas),
	}
}

func diffFileSurface(cf *changedFile) ([]SurfaceChange, bool) {
	beforeMap := map[string]langast.SymbolOutline{}
	afterMap := map[string]langast.SymbolOutline{}
	if cf.hasBeforeOutline {
		for _, s := range flattenExportedSymbols(cf.beforeOutline.Symbols) {
			beforeMap[s.Qualified] = s
		}
	}
	if cf.hasAfterOutline {
		for _, s := range flattenExportedSymbols(cf.afterOutline.Symbols) {
			afterMap[s.Qualified] = s
		}
	}

	var changes []SurfaceChange
	hasBreaking := false

	for qual, afterSym := range afterMap {
		beforeSym, existed := beforeMap[qual]
		if !existed {
			changes = append(changes, SurfaceChange{
				File:           cf.path,
				Symbol:         qual,
				Kind:           afterSym.Kind,
				Change:         "added",
				AfterSignature: afterSym.Signature,
				Line:           afterSym.StartLine,
			})
			continue
		}
		if normalizeSig(beforeSym.Signature) != normalizeSig(afterSym.Signature) || beforeSym.Kind != afterSym.Kind {
			hasBreaking = true
			changes = append(changes, SurfaceChange{
				File:            cf.path,
				Symbol:          qual,
				Kind:            afterSym.Kind,
				Change:          "signature_changed",
				BeforeSignature: beforeSym.Signature,
				AfterSignature:  afterSym.Signature,
				Line:            afterSym.StartLine,
			})
		}
	}
	for qual, beforeSym := range beforeMap {
		if _, exists := afterMap[qual]; !exists {
			hasBreaking = true
			changes = append(changes, SurfaceChange{
				File:            cf.path,
				Symbol:          qual,
				Kind:            beforeSym.Kind,
				Change:          "removed",
				BeforeSignature: beforeSym.Signature,
				Line:            beforeSym.StartLine,
			})
		}
	}
	return changes, hasBreaking
}

func normalizeSig(sig string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(sig)), " ")
}

func collectAddedExternalImports(cf *changedFile, goModule string, out map[string]bool) {
	if !cf.hasAfterOutline {
		return
	}
	before := map[string]bool{}
	if cf.hasBeforeOutline {
		for _, imp := range cf.beforeOutline.Imports {
			before[imp] = true
		}
	}
	for _, imp := range cf.afterOutline.Imports {
		if before[imp] {
			continue
		}
		if isExternalImport(cf.lang, imp, goModule) {
			out[imp] = true
		}
	}
}

func isExternalImport(lang langast.Language, imp, goModule string) bool {
	if imp == "" {
		return false
	}
	if lang == langast.LangGo {
		if goModule != "" && (imp == goModule || strings.HasPrefix(imp, goModule+"/")) {
			return false
		}
		first, _, _ := strings.Cut(imp, "/")
		return strings.Contains(first, ".")
	}
	if isTSLang(lang) {
		if strings.HasPrefix(imp, ".") || strings.HasPrefix(imp, "/") || strings.HasPrefix(imp, "@/") || strings.HasPrefix(imp, "~/") {
			return false
		}
		return true
	}
	return false
}

func scanProdSideEffects(cf *changedFile) []SideEffectHit {
	added := testguard.ComputeAddedLines(cf.beforeSrc, cf.afterSrc)
	if len(added) == 0 {
		return nil
	}
	codeLines, noStrLines := testguard.StripSourceComments(cf.afterSrc, cf.lang == langast.LangPython)
	rawLines := strings.Split(strings.ReplaceAll(string(cf.afterSrc), "\r\n", "\n"), "\n")

	var hits []SideEffectHit
	for i := range codeLines {
		lineNum := i + 1
		if !added[lineNum] {
			continue
		}
		code := codeLines[i]
		noStr := noStrLines[i]
		if strings.TrimSpace(code) == "" {
			continue
		}
		snippet := compactSnippet(rawLines, i)
		for _, rule := range sideEffectRules {
			target := noStr
			if rule.useCode {
				target = code
			}
			if rule.re.MatchString(target) {
				hits = append(hits, SideEffectHit{
					Category: rule.category,
					File:     cf.path,
					Line:     lineNum,
					Pattern:  rule.pattern,
					Snippet:  snippet,
				})
			}
		}
	}
	return hits
}

func compactSnippet(lines []string, idx int) string {
	if idx < 0 || idx >= len(lines) {
		return ""
	}
	s := strings.Join(strings.Fields(strings.TrimSpace(lines[idx])), " ")
	if len(s) > 100 {
		return s[:97] + "..."
	}
	return s
}
