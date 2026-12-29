package bootstrap

import (
	"bytes"
	"cmp"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"vernier/internal/langast"
	"vernier/internal/openspec/core"
	"vernier/internal/openspec/reflexion"
)

func populateBootstrapRelations(dir string, arch *core.Architecture) (map[string][]string, error) {
	observed, err := reflexion.CollectObservedEdges(os.DirFS(dir), arch.Components)
	if err != nil {
		return nil, err
	}
	rels := []core.Relation{
		{From: arch.People[0].ID, To: arch.Containers[0].ID, Label: "Develops and operates"},
		{From: arch.Containers[0].ID, To: arch.External[0].ID, Label: "Uses external dependencies"},
	}
	adj := map[string][]string{}
	for _, obs := range observed {
		adj[obs.From] = append(adj[obs.From], obs.To)
		switch {
		case obs.HasAny("go_embed"):
			rels = append(rels, core.Relation{From: obs.From, To: obs.To, Via: "embed", Label: "Embeds assets from " + obs.To})
		case obs.HasAny("go_import", "ts_import", "java_import", "swift_import", "py_import", "kt_import", "rs_import"):
			rels = append(rels, core.Relation{From: obs.From, To: obs.To, Via: "import", Label: "Imports " + obs.To})
		}
		for _, spec := range [3][3]string{{"http", "Calls " + obs.To + " over HTTP", "sse"}, {"messaging", "Exchanges messages with " + obs.To, ""}, {"bridge", "Bridges " + obs.To, ""}} {
			if obs.HasAny(spec[0], spec[2]) {
				rels = append(rels, core.Relation{From: obs.From, To: obs.To, Via: spec[0], Label: spec[1]})
			}
		}
	}
	arch.Relations = rels
	return adj, nil
}
func findDependencyCycles(adj map[string][]string) [][]string {
	idx, indices, low, onStack, stack, cycles := 0, map[string]int{}, map[string]int{}, map[string]bool{}, []string(nil), [][]string{}
	var visit func(string)
	visit = func(v string) {
		idx++
		indices[v], low[v], onStack[v], stack = idx, idx, true, append(stack, v)
		for _, w := range adj[v] {
			if indices[w] == 0 {
				visit(w)
				low[v] = min(low[v], low[w])
			} else if onStack[w] {
				low[v] = min(low[v], indices[w])
			}
		}
		if low[v] != indices[v] {
			return
		}
		var scc []string
		for {
			w := stack[len(stack)-1]
			stack, onStack[w], scc = stack[:len(stack)-1], false, append(scc, w)
			if w == v {
				break
			}
		}
		if len(scc) > 1 {
			slices.Sort(scc)
			cycles = append(cycles, scc)
		}
	}
	for _, n := range slices.Sorted(maps.Keys(adj)) {
		if indices[n] == 0 {
			visit(n)
		}
	}
	slices.SortFunc(cycles, func(a, b []string) int { return cmp.Compare(strings.Join(a, ","), strings.Join(b, ",")) })
	return cycles
}

func buildBootstrapTraces(dir string, components []core.Component, scan *bootstrapScan) []core.Trace {
	var tests [][2]string
	for _, rel := range scan.testFiles {
		if name := firstOutlineMatch(dir, rel, false, langast.HasTest); name != "" {
			tests = append(tests, [2]string{rel, name})
		}
	}
	if len(tests) == 0 {
		return []core.Trace{}
	}
	_, prefixes := reflexion.BuildComponentPrefixes(components)
	compFiles, traces, firstProd := map[string][]string{}, []core.Trace{}, [3]string{}
	for _, rel := range scan.prodFiles {
		if compID := reflexion.MatchComponentPrefix(prefixes, rel); compID != "" {
			compFiles[compID] = append(compFiles[compID], rel)
		}
	}
	for _, comp := range components {
		var prodFile, sym string
		for _, rel := range compFiles[comp.ID] {
			if sym = firstOutlineMatch(dir, rel, true, langast.HasSymbol); sym != "" {
				prodFile = rel
				break
			}
		}
		if prodFile == "" {
			continue
		}
		if firstProd[0] == "" {
			firstProd = [3]string{comp.ID, prodFile, sym}
		}
		if m, ok := matchComponentTest(comp, compFiles[comp.ID], tests); ok {
			traces = append(traces, core.Trace{Component: comp.ID, File: prodFile, Symbol: sym, Test: m[0] + "#" + m[1]})
		}
	}
	if len(traces) == 0 && firstProd[0] != "" {
		return []core.Trace{{Component: firstProd[0], File: firstProd[1], Symbol: firstProd[2], Test: tests[0][0] + "#" + tests[0][1]}}
	}
	return traces
}

func firstOutlineMatch(dir, rel string, isProd bool, match func(string, []byte, string) (bool, error)) string {
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		return ""
	}
	if lang := langast.DetectByPath(rel); !isProd && (lang == langast.LangTS || lang == langast.LangTSX || lang == langast.LangJS || lang == langast.LangJSX) {
		for _, m := range tsTestCallRe.FindAllSubmatch(data, -1) {
			raw, title := string(m[1]), string(m[1])[1:len(m[1])-1]
			if u, err := strconv.Unquote(raw); raw[0] == '"' && err == nil {
				title = u
			}
			if ok, err := match(rel, data, title); err == nil && ok {
				return title
			}
		}
		return ""
	}
	ol, err := langast.OutlineFile(rel, data)
	if err != nil {
		return ""
	}
	var order []langast.SymbolOutline
	for _, s := range ol.Symbols {
		if isProd {
			order = append(append(order, s.Children...), s)
		} else {
			order = append(append(order, s), s.Children...)
		}
	}
	for _, sym := range order {
		for _, v := range [2]string{sym.Qualified, sym.Name} {
			if ok, err := match(rel, data, v); v != "" && err == nil && ok {
				return v
			}
		}
	}
	return ""
}

func matchComponentTest(comp core.Component, prodFiles []string, tests [][2]string) ([2]string, bool) {
	var prefixes []string
	for _, p := range comp.Code {
		prefixes = append(prefixes, p)
		if strings.Contains(p, "src/main/") {
			prefixes = append(prefixes, strings.Replace(p, "src/main/", "src/test/", 1))
		} else if rest, ok := strings.CutPrefix(p, "Sources/"); ok {
			prefixes = append(prefixes, "Tests/"+rest, "Tests/"+rest+"Tests")
		}
	}
	var stemMatch [2]string
	for _, t := range tests {
		if slices.ContainsFunc(prefixes, func(pref string) bool { return t[0] == pref || strings.HasPrefix(t[0], pref+"/") }) {
			return t, true
		}
		if stemMatch[0] == "" && slices.ContainsFunc(prodFiles, func(pf string) bool {
			stem := strings.ToLower(strings.TrimSuffix(path.Base(pf), path.Ext(pf)))
			return stem != "" && strings.Contains(strings.ToLower(path.Base(t[0])), stem)
		}) {
			stemMatch = t
		}
	}
	return stemMatch, stemMatch[0] != ""
}

func encodeBootstrapYAML(header string, doc any) (string, error) {
	var buf bytes.Buffer
	buf.WriteString(header)
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	err := enc.Encode(doc)
	return buf.String(), cmp.Or(err, enc.Close())
}

func buildStarterDerivedRules(scan *bootstrapScan, stack BootstrapStack) []StarterDerivedRule {
	hasM := func(n string) bool {
		return slices.ContainsFunc(scan.markers, func(m string) bool { return path.Base(m) == n })
	}
	mPaths := func(suffix string, names ...string) []string {
		set := map[string]bool{}
		for _, m := range scan.markers {
			if slices.Contains(names, path.Base(m)) {
				set[strings.TrimPrefix(path.Dir(m)+"/"+suffix, "./")] = true
			}
		}
		return sortedBoolKeys(set)
	}
	var rules []StarterDerivedRule
	add := func(tool string, paths []string, regen string) {
		if slices.Contains(stack.BuildTools, tool) && len(paths) > 0 {
			rules = append(rules, StarterDerivedRule{Paths: paths, Regen: regen})
		}
	}
	add("gradle", mPaths("build/", "gradlew", "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts"), map[bool]string{true: "./gradlew build -x test", false: "gradle build -x test"}[hasM("gradlew")])
	add("maven", mPaths("target/", "pom.xml", "mvnw"), map[bool]string{true: "./mvnw test-compile", false: "mvn test-compile"}[hasM("mvnw")])
	add("go", mPaths("go.sum", "go.mod"), "go mod tidy")
	if slices.Contains(stack.BuildTools, "bun") {
		lock := map[bool]string{true: "bun.lockb", false: "bun.lock"}[hasM("bun.lockb") && !hasM("bun.lock")]
		add("bun", append(mPaths(lock, "bun.lock", "bun.lockb"), mPaths("dist/", "bun.lock", "bun.lockb")...), "bun install")
	} else {
		add("node", append(mPaths("package-lock.json", "package.json"), mPaths("dist/", "package.json")...), "npm install --package-lock-only")
	}
	add("swiftpm", []string{"Package.resolved", ".build/"}, "swift package resolve")
	add("cargo", []string{"Cargo.lock", "target/"}, "cargo generate-lockfile")
	add("python", map[bool][]string{true: {"uv.lock", "dist/"}, false: map[bool][]string{true: {"poetry.lock", "dist/"}, false: {"dist/"}}[hasM("poetry.lock")]}[hasM("uv.lock")], map[bool]string{true: "uv lock", false: map[bool]string{true: "poetry lock", false: "python3 -m build"}[hasM("poetry.lock")]}[hasM("uv.lock")])
	return rules
}

func toC4ID(raw, fallback string) string {
	s := strings.Trim(nonAlnumC4Re.ReplaceAllString(strings.ToLower(camelBoundaryRe.ReplaceAllString(strings.TrimSpace(raw), "$1-$2")), "-"), "-")
	if s != "" && s[0] >= '0' && s[0] <= '9' {
		s = "c-" + s
	}
	if !core.C4IDRegex.MatchString(s) {
		return fallback
	}
	return s
}

func humanizeID(id string) string {
	parts := strings.Split(id, "-")
	for i, p := range parts {
		if p != "" {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, " ")
}

func sortedBoolKeys(m map[string]bool) []string { return nonNil(slices.Sorted(maps.Keys(m))) }
func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
