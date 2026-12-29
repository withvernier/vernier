package codecheck

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"vernier/internal/agentcli/deskclient"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"go.abhg.dev/goldmark/frontmatter"
	"go.yaml.in/yaml/v3"

	"vernier/internal/langast"
	"vernier/internal/openspec"
)

type impactContract struct {
	Path        string `json:"path"`
	Kind        string `json:"kind"`
	RelatedPath string `json:"related_path"`
}

func RunCodeImpact(ctx context.Context, c deskclient.Client, root string, targets []string) (deskclient.Object, error) {
	if root == "" {
		root = "."
	}
	if len(targets) == 0 {
		return nil, errors.New("укажите пути или символы: vrn agent code impact PATH_OR_SYMBOL... [-dir ROOT]")
	}
	imp, err := langast.AnalyzeImpact(root, targets)
	if err != nil {
		return nil, err
	}
	out := object{
		"coverage": imp.Coverage, "targets": imp.Targets, "target_symbols": imp.TargetSymbols,
		"impacted_files": imp.ImpactedFiles, "impacted_tests": imp.ImpactedTests, "recommended_paths": imp.RecommendedPaths,
		"write_candidates": imp.WriteCandidates, "read_context": imp.ReadContext,
		"verification_targets": imp.VerificationTargets, "contract_dependencies": []impactContract{},
	}
	enrichImpactArchitecture(root, imp, out)
	if collisions, freePaths := checkActiveTaskCollisions(ctx, c, imp.RecommendedPaths); len(collisions) > 0 {
		out["active_task_collisions"] = collisions
		out["collision_free_paths"] = freePaths
	}
	return out, nil
}

func enrichImpactArchitecture(root string, imp langast.CodeImpact, out object) {
	arch, err := openspec.LoadArchitecture(root)
	if err != nil {
		return
	}
	codePaths, testPaths := impactEvidencePaths(imp, arch, out)
	hints := openspec.ResolvePathHints(arch, codePaths)
	if len(hints) == 0 {
		return
	}
	out["c4_components"] = hints
	components := make(map[string]bool)
	for _, hint := range hints {
		components[hint.Component] = true
	}
	var adjacent []string
	for _, rel := range arch.Relations {
		if components[rel.From] && !components[rel.To] {
			adjacent = append(adjacent, rel.To)
		} else if components[rel.To] && !components[rel.From] {
			adjacent = append(adjacent, rel.From)
		}
	}
	if len(adjacent) > 0 {
		slices.Sort(adjacent)
		out["adjacent_components"] = slices.Compact(adjacent)
	}

	catalog, catalogErr := openspec.Load(root)
	repo, err := os.OpenRoot(root)
	if err != nil {
		return
	}
	defer repo.Close()
	referencedPaths := slices.Clone(codePaths)
	for _, entry := range imp.ReadContext {
		switch entry.Kind {
		case "go_package_reference", "go_import_reference", "go_method_reference", "ts_import_binding", "ts_reexport":
			referencedPaths = append(referencedPaths, entry.Path)
		}
	}
	specs, contracts := impactSpecs(repo.FS(), catalog, arch, components, referencedPaths, testPaths)
	adrs, adrContracts := impactADRs(repo.FS(), catalog, catalogErr != nil, components, specs, append(referencedPaths, testPaths...))
	if len(specs) > 0 {
		names := make([]string, 0, len(specs))
		for name := range specs {
			names = append(names, name)
		}
		slices.Sort(names)
		out["specs"] = names
	}
	if len(adrs) > 0 {
		out["adrs"] = adrs
	}
	out["contract_dependencies"] = append(contracts, adrContracts...)
}

func impactEvidencePaths(imp langast.CodeImpact, arch openspec.Architecture, out object) ([]string, []string) {
	var code, tests []string
	for _, entry := range imp.WriteCandidates {
		code = append(code, entry.Path)
	}
	slices.Sort(code)
	code = slices.Compact(code)
	verification := slices.Clone(imp.VerificationTargets)
	for _, trace := range arch.Traces {
		test, _, _ := strings.Cut(trace.Test, "#")
		if test != "" && slices.Contains(code, trace.File) {
			verification = append(verification, langast.ImpactEvidence{
				Path: test, Kind: "architecture_trace", RelatedPath: trace.File, Symbol: trace.Symbol,
			})
		}
	}
	for _, entry := range verification {
		tests = append(tests, entry.Path)
	}
	slices.Sort(tests)
	out["verification_targets"] = verification
	return code, slices.Compact(tests)
}

func impactSpecs(fsys fs.FS, catalog openspec.Catalog, arch openspec.Architecture, components map[string]bool, code, tests []string) (map[string]bool, []impactContract) {
	specs := make(map[string]bool)
	evidence := []impactContract{}
	for _, spec := range catalog.Specs {
		test := impactSpecTest(spec, tests)
		source := exactImpactPath(fsys, spec.Path, code)
		switch {
		case test != "":
			evidence = append(evidence, impactContract{spec.Path, "spec_test", test})
		case source != "":
			evidence = append(evidence, impactContract{spec.Path, "spec_path_reference", source})
		default:
			continue
		}
		specs[spec.Name] = true
	}
	for _, comp := range arch.Components {
		if !components[comp.ID] || len(comp.Capabilities) != 1 || specs[comp.Capabilities[0]] {
			continue
		}
		name := comp.Capabilities[0]
		specPath := path.Join("openspec", "specs", name, "spec.md")
		if _, err := fs.Stat(fsys, specPath); err == nil {
			specs[name] = true
			evidence = append(evidence, impactContract{specPath, "component_capability", comp.ID})
		}
	}
	return specs, evidence
}

func impactSpecTest(spec openspec.Spec, tests []string) string {
	for _, requirement := range spec.Requirements {
		for _, scenario := range requirement.Scenarios {
			for _, ref := range scenario.Tests {
				test, _, _ := strings.Cut(ref, "#")
				if slices.Contains(tests, test) {
					return test
				}
			}
		}
	}
	return ""
}

var impactPathRef = regexp.MustCompile("`([^`\\n]+)`|\\[[^\\]\\n]*\\]\\(([^)\\s]+)\\)")
var impactADRPath = regexp.MustCompile(`^ADR-[0-9]{4}-.+\.md$`)

func exactImpactPath(fsys fs.FS, file string, paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	raw, err := fs.ReadFile(fsys, file)
	if err != nil {
		return ""
	}
	for _, match := range impactPathRef.FindAllStringSubmatch(string(raw), -1) {
		ref := match[1]
		if ref == "" {
			ref = path.Clean(path.Join(path.Dir(file), match[2]))
		}
		ref, _, _ = strings.Cut(ref, "#")
		if slices.Contains(paths, ref) {
			return ref
		}
	}
	return ""
}

func impactADRs(fsys fs.FS, catalog openspec.Catalog, fallback bool, components, specs map[string]bool, paths []string) ([]CompactADR, []impactContract) {
	adrs := catalog.ADRs
	if fallback {
		adrs = readImpactADRs(fsys)
	}
	var matched []CompactADR
	var evidence []impactContract
	for _, adr := range adrs {
		ref := exactImpactPath(fsys, adr.Path, paths)
		if ref != "" {
			evidence = append(evidence, impactContract{adr.Path, "adr_path_reference", ref})
		} else {
			component := ""
			for _, id := range adr.Affects {
				if components[id] {
					component = id
					break
				}
			}
			if component == "" || (!fallback && len(adr.Affects) != 1) || len(adr.Capabilities) != 1 || !specs[adr.Capabilities[0]] {
				continue
			}
			evidence = append(evidence, impactContract{adr.Path, "adr_component_capability", component + "/" + adr.Capabilities[0]})
		}
		matched = append(matched, CompactADR{ID: adr.ID, Title: adr.Title, Status: adr.Status, Path: adr.Path})
	}
	return matched, evidence
}

var impactADRParser = goldmark.New(
	goldmark.WithExtensions(&frontmatter.Extender{
		Formats: []frontmatter.Format{{
			Name:  "YAML",
			Delim: '-',
			Unmarshal: func(raw []byte, dst any) error {
				*dst.(*[]byte) = raw
				return nil
			},
		}},
	}),
).Parser()

func readImpactADRs(fsys fs.FS) []openspec.ADR {
	entries, err := fs.ReadDir(fsys, "docs/adr")
	if err != nil {
		return nil
	}
	var adrs []openspec.ADR
	for _, entry := range entries {
		if entry.IsDir() || !impactADRPath.MatchString(entry.Name()) {
			continue
		}
		rel := path.Join("docs/adr", entry.Name())
		raw, err := fs.ReadFile(fsys, rel)
		if err != nil {
			continue
		}
		norm := strings.ReplaceAll(string(raw), "\r\n", "\n")
		if !strings.HasPrefix(norm, "---\n") {
			continue
		}
		src := []byte(norm)
		pc := parser.NewContext()
		doc := impactADRParser.Parse(text.NewReader(src), parser.WithContext(pc))
		meta := frontmatter.Get(pc)
		var rawYAML []byte
		if meta == nil || meta.Decode(&rawYAML) != nil {
			continue
		}
		end := len("---\n") + len(rawYAML)
		if end > len(norm) || (norm[end:] != "---" && !strings.HasPrefix(norm[end:], "---\n")) {
			continue
		}
		var adr openspec.ADR
		if yaml.Unmarshal(rawYAML, &adr) != nil {
			continue
		}
		adr.ID, adr.Path = entry.Name()[:8], rel
		for child := doc.FirstChild(); child != nil; child = child.NextSibling() {
			if h, ok := child.(*ast.Heading); ok && h.Level == 1 && h.Lines().Len() > 0 {
				seg := h.Lines().At(0)
				adr.Title = strings.TrimSpace(string(seg.Value(src)))
				break
			}
		}
		adrs = append(adrs, adr)
	}
	return adrs
}
