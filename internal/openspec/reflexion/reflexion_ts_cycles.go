package reflexion

import (
	"fmt"
	"slices"
)

type TSImportEvidence struct {
	Values  int      `json:"values"`
	Types   int      `json:"types"`
	Samples []string `json:"samples,omitempty"`
	Cycle   []string `json:"cycle,omitempty"`
	Checked bool     `json:"checked"`
	Partial bool     `json:"partial"`
}

type tsImport struct {
	spec, target   string
	line           int
	types, dynamic bool
	pair           edgeKey
}
type tsModule struct {
	links   []tsImport
	partial bool
}
type tsImportGraph map[string]*tsModule

func (g tsImportGraph) annotate(groups ...[]ReflexionEdge) {
	pairs := map[edgeKey]*TSImportEvidence{}
	files := make([]string, 0, len(g))
	for file, mod := range g {
		for _, link := range mod.links {
			k := link.pair
			if k.to != "" && k.from != k.to && pairs[k] == nil {
				pairs[k] = &TSImportEvidence{}
			}
		}
		files = append(files, file)
	}
	slices.Sort(files)
	for _, file := range files {
		mod := g[file]
		for _, link := range mod.links {
			k := link.pair
			ev := pairs[k]
			if ev == nil {
				continue
			}
			kind := "value"
			if link.types {
				ev.Types++
				kind = "type"
			} else {
				ev.Values++
			}
			if len(ev.Samples) < maxReflexionSamples {
				ev.Samples = append(ev.Samples, fmt.Sprintf("%s %s:%d -> %s", kind, file, link.line, link.spec))
			}
			ev.Partial = ev.Partial || mod.partial || g[link.target] == nil
			if link.types || pairs[edgeKey{k.to, k.from}] == nil {
				continue
			}
			ev.Checked = true
			if len(ev.Cycle) == 3 {
				continue
			}
			path, partial := g.returnPath(link.target, file, len(ev.Cycle))
			ev.Partial = ev.Partial || partial
			if path != nil {
				ev.Cycle = append([]string{fmt.Sprintf("%s:%d", file, link.line)}, path...)
			}
		}
	}
	for _, edges := range groups {
		for i, e := range edges {
			if slices.Contains(e.Signals, "ts_import") {
				edges[i].TypeScript = pairs[edgeKey{e.From, e.To}]
			}
		}
	}
}

// Search only reciprocal component links. Internal file hops remain in the graph.
// Breadth-first traversal stops once a shorter witness is impossible.
func (g tsImportGraph) returnPath(start, goal string, limit int) ([]string, bool) {
	type step struct {
		file                string
		parent, line, depth int
	}
	queue := []step{{file: start, parent: -1}}
	seen := map[string]bool{start: true}
	partial := false
	for i := 0; i < len(queue); i++ {
		curr := queue[i]
		if limit > 0 && curr.depth+3 >= limit {
			break
		}
		mod := g[curr.file]
		if mod == nil {
			partial = true
			continue
		}
		partial = partial || mod.partial
		for _, link := range mod.links {
			if link.types || seen[link.target] {
				continue
			}
			if link.target == goal {
				path := []string{goal}
				for idx, line := i, link.line; idx >= 0; {
					s := queue[idx]
					path = append(path, fmt.Sprintf("%s:%d", s.file, line))
					idx, line = s.parent, s.line
				}
				slices.Reverse(path)
				return path, partial
			}
			seen[link.target] = true
			queue = append(queue, step{link.target, i, link.line, curr.depth + 1})
		}
	}
	return nil, partial
}
