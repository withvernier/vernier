package reflexion

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	"vernier/internal/openspec/core"
)

const (
	TraceEvidenceCodeSymbol    = "code_symbol"
	TraceEvidenceDIWiring      = "di_wiring"
	TraceResolutionImport      = "import_resolution"
	TraceResolutionReflexion   = "reflexion_convergence"
	TraceGapMissingDIWiring    = "missing_di_wiring"
	TraceGapUnsupportedStack   = "unsupported_stack"
	TraceGapCmdPackageMain     = "cmd_package_main"
	TraceGapMissingExposedSpec = "missing_exposed_spec"
)

type (
	RequestTraceQuery struct {
		Paths, CmdPaths, ExposedSlugs []string
		Stack                         string
		Reflexion                     *ReflexionReport
	}
	RequestTraceReport struct {
		OK           bool               `json:"ok"`
		Stack        string             `json:"stack"`
		Files        []string           `json:"files"`
		CodeSymbols  []TraceCodeSymbol  `json:"code_symbols"`
		DIWirings    []TraceDIWiring    `json:"di_wiring"`
		CallEdges    []TraceCallEdge    `json:"call_edges"`
		Resolutions  []TraceResolution  `json:"resolutions"`
		Gaps         []TraceGap         `json:"gaps"`
		CmdEntries   []CmdEntryCheck    `json:"cmd_entries,omitempty"`
		ExposedSpecs []ExposedSpecCheck `json:"exposed_specs,omitempty"`
	}
	TraceCodeSymbol struct {
		Kind      string `json:"kind"`
		File      string `json:"file"`
		Line      int    `json:"line"`
		OwnerType string `json:"owner_type,omitempty"`
		Field     string `json:"field,omitempty"`
		Symbol    string `json:"symbol"`
		Bound     bool   `json:"bound"`
		ownerPkg  string
	}
	TraceDIWiring struct {
		Kind           string `json:"kind"`
		File           string `json:"file"`
		Line           int    `json:"line"`
		TargetType     string `json:"target_type"`
		Field          string `json:"field"`
		BindingKind    string `json:"binding_kind"`
		Implementation string `json:"implementation"`
		ImplComponent  string `json:"impl_component,omitempty"`
		targetPkg      string
	}
	TraceCallEdge struct {
		FromFile       string   `json:"from_file"`
		FromLine       int      `json:"from_line"`
		FromComponent  string   `json:"from_component,omitempty"`
		Symbol         string   `json:"symbol"`
		Implementation string   `json:"implementation"`
		ToComponent    string   `json:"to_component,omitempty"`
		WiringFile     string   `json:"wiring_file"`
		WiringLine     int      `json:"wiring_line"`
		Evidence       []string `json:"evidence"`
	}
	TraceResolution struct {
		Kind          string   `json:"kind"`
		ProvesCall    bool     `json:"proves_call"`
		File          string   `json:"file,omitempty"`
		ImportPath    string   `json:"import_path,omitempty"`
		FromComponent string   `json:"from_component,omitempty"`
		ToComponent   string   `json:"to_component,omitempty"`
		Samples       []string `json:"samples,omitempty"`
		Detail        string   `json:"detail"`
	}
	TraceGap struct {
		Kind   string `json:"kind"`
		File   string `json:"file,omitempty"`
		Line   int    `json:"line,omitempty"`
		Stack  string `json:"stack,omitempty"`
		Symbol string `json:"symbol,omitempty"`
		Reason string `json:"reason"`
	}
	CmdEntryCheck struct {
		Path    string `json:"path"`
		File    string `json:"file,omitempty"`
		Package string `json:"package,omitempty"`
		OK      bool   `json:"ok"`
		Detail  string `json:"detail,omitempty"`
	}
	ExposedSpecCheck struct {
		Slug     string `json:"slug"`
		SpecPath string `json:"spec_path"`
		OK       bool   `json:"ok"`
		Detail   string `json:"detail,omitempty"`
	}
	goTypeKey struct{ pkg, name string }
	diValInfo struct{ kind, label, pkg string }
	varBind   struct {
		typ, owner goTypeKey
		field      string
	}
	parsedGoFile struct {
		pkgDir  string
		fset    *token.FileSet
		astFile *ast.File
		imports map[string]string
	}
	requestTracer struct {
		fsys         fs.FS
		prefixes     []ComponentPrefix
		pkgNames     map[string]string
		files        map[string]*parsedGoFile
		interfaces   map[goTypeKey]map[string]bool
		fields       map[goTypeKey]map[string]goTypeKey
		neededOwners map[goTypeKey]bool
		report       RequestTraceReport
	}
)

var (
	skipTraceDirs = map[string]bool{".git": true, "node_modules": true, ".worktrees": true, "vendor": true}
	stackAliases  = map[string]string{"golang": "go", "ts": "typescript", "tsx": "typescript", "js": "javascript", "jsx": "javascript", "node": "javascript", "py": "python"}
	extToStack    = map[string]string{".go": "go", ".ts": "typescript", ".tsx": "typescript", ".js": "javascript", ".jsx": "javascript", ".mjs": "javascript", ".cjs": "javascript", ".py": "python", ".rs": "rust", ".java": "java", ".kt": "kotlin", ".rb": "ruby", ".cs": "csharp", ".php": "php"}
	builtinTypes  = map[string]bool{"any": true, "bool": true, "byte": true, "comparable": true, "complex64": true, "complex128": true, "error": true, "float32": true, "float64": true, "int": true, "int8": true, "int16": true, "int32": true, "int64": true, "rune": true, "string": true, "uint": true, "uint8": true, "uint16": true, "uint32": true, "uint64": true, "uintptr": true}
)

// TraceRequest analyzes changed files under rootDir and builds a request trace report.
func TraceRequest(rootDir string, arch core.Architecture, query RequestTraceQuery) (RequestTraceReport, error) {
	if info, err := os.Stat(rootDir); err != nil || !info.IsDir() {
		return RequestTraceReport{}, cmp.Or(err, fmt.Errorf("request trace: %q is not a directory", rootDir))
	}
	return TraceRequestFS(os.DirFS(rootDir), arch, query)
}

// TraceRequestFS separates Go AST interface calls, DI wiring, non-call resolutions, gaps, cmd/main, and exposed specs.
func TraceRequestFS(fsys fs.FS, arch core.Architecture, query RequestTraceQuery) (RequestTraceReport, error) {
	if fsys == nil {
		return RequestTraceReport{}, fmt.Errorf("request trace: nil filesystem")
	}
	_, prefixes := BuildComponentPrefixes(arch.Components)
	files, goProd, nonGo, stack, expNonGo := resolveTargetsAndStack(fsys, query.Paths, query.Stack)
	t := &requestTracer{fsys: fsys, prefixes: prefixes, pkgNames: map[string]string{}, files: map[string]*parsedGoFile{}, interfaces: map[goTypeKey]map[string]bool{{"", "interface"}: {}}, fields: map[goTypeKey]map[string]goTypeKey{}, neededOwners: map[goTypeKey]bool{}, report: RequestTraceReport{Stack: stack, Files: files, CodeSymbols: []TraceCodeSymbol{}, DIWirings: []TraceDIWiring{}, CallEdges: []TraceCallEdge{}, Resolutions: []TraceResolution{}, Gaps: []TraceGap{}}}
	matched := map[string]bool{}
	for _, p := range append(slices.Clone(query.Paths), files...) {
		matched[MatchComponentPrefix(prefixes, p)] = true
	}
	delete(matched, "")
	if expNonGo || (stack != "go" && len(goProd) == 0 && len(nonGo) == 0) {
		t.addGap(TraceGapUnsupportedStack, "", 0, stack, "", fmt.Sprintf("стек %q не go: разбор Go AST не выполняется без догадки", stack))
	} else {
		for _, ng := range nonGo {
			t.addGap(TraceGapUnsupportedStack, ng[0], 0, ng[1], "", fmt.Sprintf("файл %s относится к стеку %q (не go): явный пробел без догадки", ng[0], ng[1]))
		}
		if len(goProd) > 0 {
			if err := t.analyzeGo(arch, goProd, query.Reflexion, matched); err != nil {
				return RequestTraceReport{}, err
			}
		} else if stack == "go" {
			t.appendReflexion(arch, query.Reflexion, matched, nil)
		}
	}
	t.checkEntriesAndSpecs(arch, query, matched)
	t.report.OK = len(t.report.Gaps) == 0
	return t.report, nil
}

func (t *requestTracer) addGap(kind, file string, line int, stack, sym, reason string) {
	t.report.Gaps = append(t.report.Gaps, TraceGap{Kind: kind, File: file, Line: line, Stack: stack, Symbol: sym, Reason: reason})
}

func resolveTargetsAndStack(fsys fs.FS, rawPaths []string, rawStack string) (files, goProd []string, nonGo [][2]string, stack string, expNonGo bool) {
	seen, files := map[string]bool{}, []string{}
	for _, raw := range rawPaths {
		if rel := normalizeRelPath(raw); rel != "" {
			_ = fs.WalkDir(fsys, rel, func(cur string, d fs.DirEntry, werr error) error {
				if werr == nil && d.IsDir() && skipTraceDirs[d.Name()] {
					return fs.SkipDir
				}
				if f := normalizeRelPath(cur); werr != nil || (!d.IsDir() && (f == rel || extToStack[strings.ToLower(path.Ext(f))] != "")) {
					seen[cmp.Or(f, rel)] = true
				}
				return nil
			})
		}
	}
	for _, f := range slices.Sorted(maps.Keys(seen)) {
		files = append(files, f)
		if isProdGoFile(f) {
			goProd = append(goProd, f)
		} else if !strings.HasSuffix(f, "_test.go") {
			nonGo = append(nonGo, [2]string{f, cmp.Or(extToStack[strings.ToLower(path.Ext(f))], "non-go")})
		}
	}
	exp, hasGo := strings.ToLower(strings.TrimSpace(rawStack)), len(files) > len(nonGo)
	switch exp, stack = cmp.Or(stackAliases[exp], exp), "non-go"; {
	case exp != "":
		stack, expNonGo = exp, exp != "go"
	case hasGo && len(nonGo) > 0:
		stack = "mixed"
	case hasGo:
		stack = "go"
	case len(nonGo) > 0:
		if !slices.ContainsFunc(nonGo[1:], func(n [2]string) bool { return n[1] != nonGo[0][1] }) {
			stack = nonGo[0][1]
		}
	default:
		for _, m := range [][2]string{{"go.mod", "go"}, {"tsconfig.json", "typescript"}, {"package.json", "javascript"}, {"pyproject.toml", "python"}, {"Cargo.toml", "rust"}} {
			if _, err := fs.Stat(fsys, m[0]); err == nil {
				return files, goProd, nonGo, m[1], false
			}
		}
	}
	return files, goProd, nonGo, stack, expNonGo
}

func (t *requestTracer) bindSymbols() {
	byField := map[[3]string][]TraceDIWiring{}
	for _, w := range t.report.DIWirings {
		byField[[3]string{w.targetPkg, w.TargetType, w.Field}] = append(byField[[3]string{w.targetPkg, w.TargetType, w.Field}], w)
	}
	for i := range t.report.CodeSymbols {
		sym := &t.report.CodeSymbols[i]
		if matches := byField[[3]string{sym.ownerPkg, sym.OwnerType, sym.Field}]; sym.OwnerType == "" || sym.Field == "" || len(matches) == 0 {
			t.addGap(TraceGapMissingDIWiring, sym.File, sym.Line, "", sym.Symbol, fmt.Sprintf("нет привязки di_wiring для вызова %s (%s:%d): ребро вызова не создаётся", sym.Symbol, sym.File, sym.Line))
		} else {
			sym.Bound = true
			for _, w := range matches {
				t.report.CallEdges = append(t.report.CallEdges, TraceCallEdge{FromFile: sym.File, FromLine: sym.Line, FromComponent: MatchComponentPrefix(t.prefixes, sym.File), Symbol: sym.Symbol, Implementation: w.Implementation, ToComponent: w.ImplComponent, WiringFile: w.File, WiringLine: w.Line, Evidence: []string{TraceEvidenceCodeSymbol, TraceEvidenceDIWiring}})
			}
		}
	}
}

func (t *requestTracer) appendReflexion(arch core.Architecture, pre *ReflexionReport, matched map[string]bool, goFiles []string) {
	var ref ReflexionReport
	if pre != nil {
		ref = *pre
	} else if len(arch.Components) > 0 && len(arch.Relations) > 0 {
		ref, _ = CheckReflexionFS(t.fsys, arch)
	}
	for _, e := range ref.Convergences {
		if len(matched) == 0 || matched[e.From] || slices.ContainsFunc(e.Samples, func(s string) bool {
			return slices.ContainsFunc(goFiles, func(f string) bool { return s == f || strings.HasPrefix(s, f+" ") })
		}) {
			t.report.Resolutions = append(t.report.Resolutions, TraceResolution{Kind: TraceResolutionReflexion, FromComponent: e.From, ToComponent: e.To, Samples: slices.Clone(e.Samples), Detail: "сходимость reflexion показывает разрешение зависимости, не факт вызова"})
		}
	}
}

func (t *requestTracer) checkEntriesAndSpecs(arch core.Architecture, q RequestTraceQuery, matched map[string]bool) {
	cmdSet, slugs, cmdRaw, slugRaw := map[string]bool{}, map[string]bool{}, append(slices.Clone(q.CmdPaths), q.Paths...), slices.Clone(q.ExposedSlugs)
	for _, c := range arch.Components {
		if len(q.Paths) == 0 || len(matched) == 0 || matched[c.ID] {
			cmdRaw = append(cmdRaw, c.Code...)
			if len(q.Paths) == 0 || len(matched) > 0 || len(q.ExposedSlugs) == 0 {
				slugRaw = append(slugRaw, c.Capabilities...)
			}
		}
	}
	for _, raw := range cmdRaw {
		if rel := normalizeRelPath(raw); rel == "cmd" {
			es, _ := fs.ReadDir(t.fsys, "cmd")
			for _, e := range es {
				if e.IsDir() {
					cmdSet["cmd/"+e.Name()] = true
				}
			}
		} else if strings.HasPrefix(rel, "cmd/") {
			if strings.HasSuffix(rel, ".go") {
				rel = path.Dir(rel)
			}
			cmdSet[rel] = true
		}
	}
	for _, p := range slices.Sorted(maps.Keys(cmdSet)) {
		chk := CmdEntryCheck{Path: p}
		es, err := fs.ReadDir(t.fsys, p)
		for _, e := range es {
			if f := path.Join(p, e.Name()); !e.IsDir() && isProdGoFile(e.Name()) {
				data, rerr := fs.ReadFile(t.fsys, f)
				af, perr := parser.ParseFile(token.NewFileSet(), f, string(data), parser.PackageClauseOnly)
				if rerr != nil || perr != nil || af.Name.Name != "main" {
					chk.File, chk.OK, chk.Detail = f, false, fmt.Sprintf("точка входа %s (%s): ожидается package main (%v)", p, f, cmp.Or(rerr, perr))
					if rerr == nil && perr == nil {
						chk.Package, chk.Detail = af.Name.Name, fmt.Sprintf("точка входа %s (%s): package %s вместо main", p, f, af.Name.Name)
					}
					break
				}
				chk.File, chk.Package, chk.OK = cmp.Or(chk.File, f), "main", true
			}
		}
		if !chk.OK {
			chk.Detail = cmp.Or(chk.Detail, fmt.Sprintf("точка входа %s не содержит package main (%v)", p, err))
			t.addGap(TraceGapCmdPackageMain, p, 0, "", "", chk.Detail)
		}
		t.report.CmdEntries = append(t.report.CmdEntries, chk)
	}
	for _, s := range slugRaw {
		slugs[strings.TrimSpace(s)] = true
	}
	delete(slugs, "")
	for _, s := range slices.Sorted(maps.Keys(slugs)) {
		specFile := "openspec/specs/" + s + "/spec.md"
		info, err := fs.Stat(t.fsys, specFile)
		chk := ExposedSpecCheck{Slug: s, SpecPath: specFile, OK: core.SlugRegex.MatchString(s) && err == nil && info.Mode().IsRegular() && info.Size() > 0}
		if !chk.OK {
			chk.Detail = fmt.Sprintf("exposed-slug %q не соответствует спецификации %s", s, specFile)
			t.addGap(TraceGapMissingExposedSpec, specFile, 0, "", s, chk.Detail)
		}
		t.report.ExposedSpecs = append(t.report.ExposedSpecs, chk)
	}
}
