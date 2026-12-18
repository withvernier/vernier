package langast

import (
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

type ImpactEntry struct {
	Path    string   `json:"path"`
	Reason  string   `json:"reason"`
	Symbols []string `json:"symbols,omitempty"`
	IsTest  bool     `json:"is_test,omitempty"`
}
type CodeImpact struct {
	Coverage            Coverage         `json:"coverage"`
	Targets             []string         `json:"targets"`
	TargetSymbols       []string         `json:"target_symbols,omitempty"`
	ImpactedFiles       []ImpactEntry    `json:"impacted_files"`
	ImpactedTests       []string         `json:"impacted_tests,omitempty"`
	RecommendedPaths    []string         `json:"recommended_paths"`
	WriteCandidates     []ImpactEvidence `json:"write_candidates"`
	ReadContext         []ImpactEvidence `json:"read_context"`
	VerificationTargets []ImpactEvidence `json:"verification_targets"`
}

// AnalyzeImpact estimates directly affected files, tests, and minimal recommended -path entries
// for one or more relative paths, directories, or symbol names.
func AnalyzeImpact(root string, targets []string) (CodeImpact, error) {
	if len(targets) == 0 {
		return CodeImpact{}, fmt.Errorf("укажите хотя бы один путь или символ для расчёта impact")
	}
	absRoot, err := filepath.Abs(strings.TrimSpace(root))
	if err != nil {
		return CodeImpact{}, err
	}
	files, coverage, err := scanRepoFiles(absRoot, "", true, 0)
	if err != nil {
		return CodeImpact{}, err
	}
	byPath := make(map[string]parsedRepoFile, len(files))
	for _, f := range files {
		byPath[f.rel] = f
	}
	resolved, err := resolveImpactTargets(absRoot, files, byPath, targets)
	if err != nil {
		return CodeImpact{}, err
	}
	if len(resolved.files) == 0 && len(resolved.symbols) == 0 {
		return CodeImpact{}, fmt.Errorf("не найдены файлы или символы для %s", strings.Join(targets, ", "))
	}
	links := resolveImpactLinks(absRoot, files, resolved.files)
	report := CodeImpact{
		Coverage: coverage, Targets: resolved.names, ImpactedFiles: make([]ImpactEntry, 0, len(resolved.files)),
		WriteCandidates: []ImpactEvidence{}, ReadContext: []ImpactEvidence{}, VerificationTargets: []ImpactEvidence{},
	}
	report.collectImpact(files, byPath, resolved, links)
	report.Coverage.classify(slices.ContainsFunc(report.ImpactedFiles, func(e ImpactEntry) bool {
		return !byPath[e.Path].outline.parseIncomplete
	}))
	return report, nil
}

func (r *CodeImpact) collectImpact(files []parsedRepoFile, byPath map[string]parsedRepoFile, resolved impactTargets, links impactLinks) {
	targets, symbols := resolved.files, resolved.symbols
	pkgs, dirs, stems := collectTargetMarkers(targets, byPath, symbols)
	r.TargetSymbols = sortedKeys(symbols)
	recommended := make(map[string]bool)
	tests := make(map[string]bool)
	for _, rel := range sortedKeys(targets) {
		isTest := byPath[rel].outline.IsTest
		r.ImpactedFiles = append(r.ImpactedFiles, ImpactEntry{Path: rel, Reason: "target", IsTest: isTest})
		if resolved.writable[rel] {
			r.WriteCandidates = append(r.WriteCandidates, ImpactEvidence{Path: rel, Kind: "target"})
			recommended[rel] = true
		} else {
			r.ReadContext = append(r.ReadContext, ImpactEvidence{Path: rel, Kind: "ambiguous_target"})
		}
		if isTest {
			r.VerificationTargets = append(r.VerificationTargets, ImpactEvidence{Path: rel, Kind: "target_test"})
			tests[rel] = true
		}
	}
	for _, f := range files {
		r.ReadContext = append(r.ReadContext, links.context[f.rel]...)
		if targets[f.rel] {
			continue
		}
		direct := links.direct[f.rel]
		names := matchImpactNames(f, symbols)
		legacy := f.outline.Language != LangGo && !isImpactTS(f.outline.Language) &&
			fileImportsTarget(f, dirs, pkgs, stems)
		testTarget := matchingTestTarget(f, targets, byPath)
		switch {
		case len(direct) > 0:
			r.ImpactedFiles = append(r.ImpactedFiles, ImpactEntry{Path: f.rel, Reason: direct[0].Kind, Symbols: evidenceNames(direct), IsTest: f.outline.IsTest})
			if f.outline.IsTest {
				r.VerificationTargets = append(r.VerificationTargets, direct...)
				tests[f.rel] = true
			} else {
				r.ReadContext = append(r.ReadContext, direct...)
				for _, entry := range direct {
					if resolved.writable[entry.RelatedPath] || resolved.writable[entry.OriginPath] {
						recommended[f.rel] = true
					}
				}
			}
		case testTarget != "":
			r.ImpactedFiles = append(r.ImpactedFiles, ImpactEntry{Path: f.rel, Reason: "same package test", IsTest: true})
			r.ReadContext = append(r.ReadContext, ImpactEvidence{Path: f.rel, Kind: "same_package_test", RelatedPath: testTarget})
			tests[f.rel] = true
		case legacy || len(names) > 0 || len(links.context[f.rel]) > 0:
			r.addImpactContext(f, names, legacy, recommended, tests)
		}
		if f.outline.IsTest && len(direct) == 0 {
			if source := companionSource(f.rel); source != "" {
				kind := ""
				switch {
				case targets[source]:
					kind = "target_companion_test"
				case len(links.direct[source]) > 0:
					kind = "consumer_companion_test"
				}
				if kind != "" {
					r.VerificationTargets = append(r.VerificationTargets, ImpactEvidence{Path: f.rel, Kind: kind, RelatedPath: source})
					tests[f.rel] = true
				}
			}
		}
	}
	r.RecommendedPaths, r.ImpactedTests = sortedKeys(recommended), sortedKeys(tests)
	r.WriteCandidates = sortImpactEvidence(r.WriteCandidates)
	r.ReadContext = sortImpactEvidence(r.ReadContext)
	r.VerificationTargets = sortImpactEvidence(r.VerificationTargets)
}

func (r *CodeImpact) addImpactContext(f parsedRepoFile, names []string, legacy bool, recommended, tests map[string]bool) {
	reason := "module context"
	for _, name := range names {
		r.ReadContext = append(r.ReadContext, ImpactEvidence{Path: f.rel, Kind: "name_match", Symbol: name})
		reason = "name match"
	}
	if legacy {
		reason = "possible import"
		r.ReadContext = append(r.ReadContext, ImpactEvidence{Path: f.rel, Kind: "possible_import"})
	}
	if f.outline.Language != LangGo && !isImpactTS(f.outline.Language) && (legacy || len(names) > 0) {
		if f.outline.IsTest {
			tests[f.rel] = true
		} else {
			recommended[f.rel] = true
		}
	}
	r.ImpactedFiles = append(r.ImpactedFiles, ImpactEntry{Path: f.rel, Reason: reason, Symbols: names, IsTest: f.outline.IsTest})
}

func companionSource(test string) string {
	if strings.HasSuffix(test, "_test.go") {
		return strings.TrimSuffix(test, "_test.go") + ".go"
	}
	ext := path.Ext(test)
	stem := strings.TrimSuffix(test, ext)
	for _, suffix := range []string{".test", ".spec"} {
		if name, ok := strings.CutSuffix(stem, suffix); ok {
			return name + ext
		}
	}
	return ""
}

func matchingTestTarget(f parsedRepoFile, targets map[string]bool, byPath map[string]parsedRepoFile) string {
	if !f.outline.IsTest {
		return ""
	}
	var matched string
	for rel := range targets {
		other := byPath[rel]
		if path.Dir(f.rel) != path.Dir(rel) || f.outline.Language != other.outline.Language {
			continue
		}
		if f.outline.Language == LangGo && strings.TrimSuffix(f.outline.Package, "_test") != other.outline.Package {
			continue
		}
		if matched == "" || rel < matched {
			matched = rel
		}
	}
	return matched
}

func matchImpactNames(f parsedRepoFile, symbols map[string]struct{}) []string {
	var matches []string
	for symbol := range symbols {
		if _, ok := f.idents[symbol]; ok {
			matches = append(matches, symbol)
		}
	}
	slices.Sort(matches)
	return matches
}

func evidenceNames(evidence []ImpactEvidence) []string {
	names := make(map[string]bool)
	for _, entry := range evidence {
		names[entry.Symbol] = true
	}
	return sortedKeys(names)
}

func collectTargetMarkers(targetFiles map[string]bool, byPath map[string]parsedRepoFile, targetSyms map[string]struct{}) (pkgs, dirs, stems map[string]struct{}) {
	pkgs, dirs, stems = make(map[string]struct{}), make(map[string]struct{}), make(map[string]struct{})
	for rel := range targetFiles {
		f := byPath[rel]
		if f.outline.Package != "" {
			pkgs[f.outline.Package] = struct{}{}
		}
		dirs[path.Dir(rel)] = struct{}{}
		if stem := meaningfulStem(rel); stem != "" {
			stems[stem] = struct{}{}
		}
		for _, s := range exportedOrTopSymbols(f.outline.Symbols) {
			if len(s) >= 3 {
				targetSyms[s] = struct{}{}
			}
		}
	}
	return pkgs, dirs, stems
}

type impactTargets struct {
	files    map[string]bool
	writable map[string]bool
	symbols  map[string]struct{}
	names    []string
}

func resolveImpactTargets(absRoot string, files []parsedRepoFile, byPath map[string]parsedRepoFile, targets []string) (impactTargets, error) {
	out := impactTargets{files: make(map[string]bool), writable: make(map[string]bool), symbols: make(map[string]struct{})}
	for _, raw := range targets {
		tr := strings.TrimSpace(raw)
		if tr == "" {
			continue
		}
		rel := filepath.ToSlash(tr)
		if filepath.IsAbs(tr) {
			if r, err := filepath.Rel(absRoot, tr); err == nil {
				rel = filepath.ToSlash(r)
			}
		}
		rel = path.Clean(rel)
		if _, ok := byPath[rel]; ok {
			out.files[rel], out.writable[rel] = true, true
			out.names = append(out.names, rel)
			continue
		}
		matchedDir := false
		for _, f := range files {
			if rel == "." || strings.HasPrefix(f.rel, rel+"/") {
				out.files[f.rel], out.writable[f.rel], matchedDir = true, true, true
			}
		}
		if matchedDir {
			out.names = append(out.names, rel)
			continue
		}
		if strings.ContainsAny(tr, "/\\") {
			return impactTargets{}, fmt.Errorf("путь %q отсутствует в индексе", tr)
		}
		bare, normTarget := bareSymbolName(tr), strings.ReplaceAll(tr, "::", ".")
		var definitions []string
		for _, f := range files {
			if len(findOutlineDefLines(f.outline.Symbols, f.src, normTarget, bare)) > 0 {
				out.files[f.rel] = true
				definitions = append(definitions, f.rel)
			}
		}
		if len(definitions) == 0 && (IsSourcePath(tr) || isTSDeclaration(tr)) {
			return impactTargets{}, fmt.Errorf("путь %q отсутствует в индексе", tr)
		}
		if len(definitions) == 1 {
			out.writable[definitions[0]] = true
		}
		out.symbols[bare] = struct{}{}
		out.names = append(out.names, tr)
	}
	out.names = dedupeSortedStrings(out.names)
	return out, nil
}

func fileImportsTarget(f parsedRepoFile, targetDirs, targetPkgs, targetStems map[string]struct{}) bool {
	for _, imp := range f.outline.Imports {
		for dir := range targetDirs {
			if dir != "." && (strings.HasSuffix(imp, "/"+dir) || imp == dir) {
				return true
			}
		}
		for pkg := range targetPkgs {
			if pkg != "" && (imp == pkg || strings.HasPrefix(imp, pkg+".")) {
				return true
			}
		}
		last := path.Base(strings.ReplaceAll(strings.TrimPrefix(imp, "./"), ".", "/"))
		if _, ok := targetStems[strings.TrimSuffix(last, path.Ext(last))]; ok {
			return true
		}
	}
	return false
}
