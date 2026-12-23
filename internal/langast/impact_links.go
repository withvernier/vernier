package langast

import (
	"cmp"
	"path"
	"slices"
)

type ImpactEvidence struct {
	Path        string `json:"path"`
	Kind        string `json:"kind"`
	RelatedPath string `json:"related_path,omitempty"`
	Symbol      string `json:"symbol,omitempty"`
	Specifier   string `json:"specifier,omitempty"`
	OriginPath  string `json:"origin_path,omitempty"`
}

type impactLinks struct {
	direct  map[string][]ImpactEvidence
	context map[string][]ImpactEvidence
}

func resolveImpactLinks(root string, files []parsedRepoFile, targets map[string]bool) impactLinks {
	links := impactLinks{direct: make(map[string][]ImpactEvidence), context: make(map[string][]ImpactEvidence)}
	resolveGoLinks(root, files, targets, links)
	resolveTSLinks(root, files, targets, links)
	return links
}

func compareImpactEvidence(a, b ImpactEvidence) int {
	return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.RelatedPath, b.RelatedPath),
		cmp.Compare(a.Symbol, b.Symbol), cmp.Compare(a.Specifier, b.Specifier), cmp.Compare(a.OriginPath, b.OriginPath))
}

func sortImpactEvidence(items []ImpactEvidence) []ImpactEvidence {
	slices.SortFunc(items, compareImpactEvidence)
	return slices.Compact(items)
}

func namesInFile(f parsedRepoFile, exportedOnly bool) map[string]bool {
	names := make(map[string]bool)
	for _, sym := range f.outline.Symbols {
		if sym.Kind == "method" {
			continue
		}
		if !exportedOnly || sym.Exported {
			names[sym.Name] = true
		}
	}
	return names
}

func (l impactLinks) importContext(importer, provider, specifier string, targets map[string]bool) {
	if targets[importer] && !targets[provider] {
		l.context[provider] = append(l.context[provider], ImpactEvidence{
			Path: provider, Kind: "target_import", RelatedPath: importer, Specifier: specifier,
		})
	}
	if targets[provider] && !targets[importer] {
		l.context[importer] = append(l.context[importer], ImpactEvidence{
			Path: importer, Kind: "imports_module", RelatedPath: provider, Specifier: specifier,
		})
	}
}

func impactPackage(f parsedRepoFile) string {
	return path.Dir(f.rel) + ":" + f.outline.Package
}
