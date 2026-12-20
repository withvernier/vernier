package reflexion

import (
	"io/fs"
	"maps"
	"slices"

	gotreesitter "github.com/odvcencio/gotreesitter"

	"vernier/internal/langast"
)

// ReflexionEdge represents a component-to-component architectural dependency
// classified by the Reflexion Model check.
type ReflexionEdge struct {
	State      string            `json:"state,omitempty"`
	TypeScript *TSImportEvidence `json:"typescript,omitempty"`
	From       string            `json:"from"`
	To         string            `json:"to"`
	Label      string            `json:"label,omitempty"`
	Via        string            `json:"via,omitempty"`
	Signals    []string          `json:"signals,omitempty"`
	Samples    []string          `json:"samples,omitempty"`
}

// ReflexionReport summarizes the comparison between declared C4 component relations
// and multi-signal static evidence (imports, go:embed, HTTP/SSE, messaging, bridge) in source code.
type ReflexionReport struct {
	Diagnostics           []ReflexionDiagnostic  `json:"diagnostics,omitempty"`
	StructuralDiagnostics []StructuralDiagnostic `json:"structural_diagnostics,omitempty"`
	OK                    bool                   `json:"ok"`
	ObservedEdges         int                    `json:"observed_edges"`
	SkippedNonComponent   int                    `json:"skipped_non_component,omitempty"`
	Convergences          []ReflexionEdge        `json:"convergences"`
	Divergences           []ReflexionEdge        `json:"divergences"`
	Absences              []ReflexionEdge        `json:"absences"`
	Uninstrumented        []ReflexionEdge        `json:"uninstrumented"`
}

func parseReflexionAST(lang langast.Language, src []byte) (*gotreesitter.Tree, *gotreesitter.Language) {
	grammar, err := langast.Grammar(lang)
	if err != nil {
		return nil, nil
	}
	tree, err := gotreesitter.NewParser(grammar).Parse(src)
	if err != nil || tree == nil || tree.RootNode() == nil {
		if tree != nil {
			tree.Release()
		}
		return nil, nil
	}
	return tree, grammar
}

type ReflexionDiagnostic struct {
	Component string `json:"component"`
	Reason    string `json:"reason"`
	Path      string `json:"path"`
}

// Keep one example per component and reason, independent of walk order.
func (c *reflexionCollector) gap(comp, file, reason string) {
	if c.gaps[comp] == nil {
		c.gaps[comp] = map[string]string{}
	}
	if old := c.gaps[comp][reason]; old == "" || file < old {
		c.gaps[comp][reason] = file
	}
}

func (c *reflexionCollector) parseSource(rel, comp string, lang langast.Language) ([]byte, *gotreesitter.Tree, *gotreesitter.Language) {
	data, err := fs.ReadFile(c.fsys, rel)
	if err != nil {
		c.gap(comp, rel, "read_error")
		return nil, nil, nil
	}
	if (lang == langast.LangJS || lang == langast.LangJSX) && isSkippedJSBundle(rel, data) {
		return nil, nil, nil
	}
	tree, grammar := parseReflexionAST(lang, data)
	// A recovered tree can still contain valid imports, but cannot prove absence.
	if tree == nil || tree.RootNode().HasErrorOrMissing() {
		c.gap(comp, rel, "parse_error")
	} else {
		c.instrumentedComps[comp] = true
	}
	return data, tree, grammar
}

func (c *reflexionCollector) annotateCoverage(r *ReflexionReport) {
	for _, comp := range slices.Sorted(maps.Keys(c.gaps)) {
		for _, reason := range slices.Sorted(maps.Keys(c.gaps[comp])) {
			r.Diagnostics = append(r.Diagnostics, ReflexionDiagnostic{comp, reason, c.gaps[comp][reason]})
		}
	}
	complete := r.Absences[:0]
	for _, e := range r.Absences {
		if len(c.gaps[e.From])+len(c.gaps[e.To]) > 0 {
			r.Uninstrumented = append(r.Uninstrumented, e)
		} else {
			complete = append(complete, e)
		}
	}
	r.Absences = complete
	for _, edges := range [][]ReflexionEdge{r.Convergences, r.Divergences} {
		for i := range edges {
			edges[i].State = "observed"
		}
	}
	for i := range r.Absences {
		r.Absences[i].State = "not_observed"
	}
	for i := range r.Uninstrumented {
		r.Uninstrumented[i].State = "unknown"
	}
}
