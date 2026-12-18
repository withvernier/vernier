package openspec

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func makeMapFS(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, body := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return fsys
}

func sampleArch() Architecture {
	return Architecture{
		Components: []Component{
			{ID: "cmd-app", Code: []string{"cmd/app"}, Capabilities: []string{"orders-api"}},
			{ID: "handler", Code: []string{"internal/handler"}, Capabilities: []string{"orders-api"}},
			{ID: "store", Code: []string{"internal/store"}},
		},
		Relations: []Relation{
			{From: "cmd-app", To: "handler"},
			{From: "cmd-app", To: "store"},
			{From: "handler", To: "store"},
		},
	}
}

func TestTraceRequest_GoBoundConstructorAndResolutions(t *testing.T) {
	fsys := makeMapFS(map[string]string{
		"go.mod":                            "module example.com/app\n\ngo 1.24\n",
		"openspec/specs/orders-api/spec.md": "# Orders API\n",
		"internal/store/store.go": strings.Join([]string{
			"package store",
			"",
			"type Store interface { Save(id string) error }",
			"type Postgres struct{}",
			"func NewPostgres() *Postgres { return &Postgres{} }",
			"func (*Postgres) Save(string) error { return nil }",
		}, "\n"),
		"internal/handler/handler.go": strings.Join([]string{
			"package handler",
			"",
			`import "example.com/app/internal/store"`,
			"",
			"type Handler struct { Store store.Store }",
			"func (h *Handler) Create(id string) error {",
			"	return h.Store.Save(id)",
			"}",
		}, "\n"),
		"cmd/app/main.go": strings.Join([]string{
			"package main",
			"",
			`import (`,
			`	"example.com/app/internal/handler"`,
			`	"example.com/app/internal/store"`,
			`)`,
			"",
			"func main() {",
			"	h := &handler.Handler{Store: store.NewPostgres()}",
			`	_ = h.Create("1")`,
			"}",
		}, "\n"),
	})

	rep, err := TraceRequestFS(fsys, sampleArch(), RequestTraceQuery{
		Paths:    []string{"internal/handler/handler.go"},
		CmdPaths: []string{"cmd/app"},
	})
	if err != nil {
		t.Fatalf("TraceRequestFS error: %v", err)
	}
	if !rep.OK || rep.Stack != "go" || len(rep.Gaps) != 0 {
		t.Fatalf("expected OK go report with no gaps, got ok=%v stack=%q gaps=%+v", rep.OK, rep.Stack, rep.Gaps)
	}
	if len(rep.CodeSymbols) != 1 {
		t.Fatalf("expected 1 code_symbol, got %+v", rep.CodeSymbols)
	}
	sym := rep.CodeSymbols[0]
	if sym.Kind != TraceEvidenceCodeSymbol || sym.File != "internal/handler/handler.go" || sym.Line != 7 || sym.OwnerType != "Handler" || sym.Field != "Store" || sym.Symbol != "store.Store.Save" || !sym.Bound {
		t.Fatalf("unexpected code_symbol: %+v", sym)
	}
	if len(rep.DIWirings) != 1 {
		t.Fatalf("expected 1 di_wiring, got %+v", rep.DIWirings)
	}
	w := rep.DIWirings[0]
	if w.Kind != TraceEvidenceDIWiring || w.File != "cmd/app/main.go" || w.Line != 9 || w.TargetType != "Handler" || w.Field != "Store" || w.BindingKind != "constructor" || w.Implementation != "store.NewPostgres" || w.ImplComponent != "store" {
		t.Fatalf("unexpected di_wiring: %+v", w)
	}
	if len(rep.CallEdges) != 1 {
		t.Fatalf("expected 1 call_edge, got %+v", rep.CallEdges)
	}
	edge := rep.CallEdges[0]
	if edge.FromFile != "internal/handler/handler.go" || edge.FromLine != 7 || edge.FromComponent != "handler" || edge.ToComponent != "store" || edge.WiringFile != "cmd/app/main.go" || edge.WiringLine != 9 || !slices.Equal(edge.Evidence, []string{TraceEvidenceCodeSymbol, TraceEvidenceDIWiring}) {
		t.Fatalf("unexpected call_edge: %+v", edge)
	}
	var sawImport, sawReflexion bool
	for _, r := range rep.Resolutions {
		if r.ProvesCall {
			t.Fatalf("resolution must never prove call: %+v", r)
		}
		if r.Kind == TraceResolutionImport && r.ImportPath == "example.com/app/internal/store" && r.FromComponent == "handler" && r.ToComponent == "store" {
			sawImport = true
		}
		if r.Kind == TraceResolutionReflexion && r.FromComponent == "handler" && r.ToComponent == "store" {
			sawReflexion = true
		}
	}
	if !sawImport || !sawReflexion {
		t.Fatalf("expected both import_resolution and reflexion_convergence, got %+v", rep.Resolutions)
	}
	if len(rep.CmdEntries) != 1 || !rep.CmdEntries[0].OK || rep.CmdEntries[0].Package != "main" {
		t.Fatalf("expected valid cmd entry, got %+v", rep.CmdEntries)
	}
	if len(rep.ExposedSpecs) != 1 || !rep.ExposedSpecs[0].OK || rep.ExposedSpecs[0].Slug != "orders-api" {
		t.Fatalf("expected valid exposed spec, got %+v", rep.ExposedSpecs)
	}
}

func TestTraceRequest_GoDIWiringVariants(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		wantSym  string
		wantKind string
		wantImpl string
	}{
		{
			name: "composite pointer literal",
			src: `package app
type Store interface { Save() error }
type MemStore struct{}
func (*MemStore) Save() error { return nil }
type Config struct{}
type Handler struct { Store Store; Cfg *Config }
func (h *Handler) Run() error { return h.Store.Save() }
func wire() { _ = Handler{Store: &MemStore{}, Cfg: &Config{}} }
`,
			wantSym: "Store.Save", wantKind: "concrete_pointer", wantImpl: "*MemStore",
		},
		{
			name: "builtin new concrete",
			src: `package app
type Store interface { Save() error }
type MemStore struct{}
func (*MemStore) Save() error { return nil }
type Handler struct { Store Store }
func (h *Handler) Run() error { return h.Store.Save() }
func wire() { _ = Handler{Store: new(MemStore)} }
`,
			wantSym: "Store.Save", wantKind: "concrete_pointer", wantImpl: "*MemStore",
		},
		{
			name: "var concrete address",
			src: `package app
type Store interface { Save() error }
type MemStore struct{}
func (*MemStore) Save() error { return nil }
type Handler struct { Store Store }
func (h *Handler) Run() error { return h.Store.Save() }
func wire() { var s MemStore; _ = Handler{Store: &s} }
`,
			wantSym: "Store.Save", wantKind: "concrete_pointer", wantImpl: "*MemStore",
		},
		{
			name: "short decl concrete address",
			src: `package app
type Store interface { Save() error }
type MemStore struct{}
func (*MemStore) Save() error { return nil }
type Handler struct { Store Store }
func (h *Handler) Run() error { return h.Store.Save() }
func wire() { s := MemStore{}; _ = Handler{Store: &s} }
`,
			wantSym: "Store.Save", wantKind: "concrete_pointer", wantImpl: "*MemStore",
		},
		{
			name: "local constructor var",
			src: `package app
type Store interface { Save() error }
type MemStore struct{}
func newMemStore() *MemStore { return &MemStore{} }
func (*MemStore) Save() error { return nil }
type Handler struct { Store Store }
func (h *Handler) Run() error { return h.Store.Save() }
func wire() { st := newMemStore(); _ = Handler{Store: st} }
`,
			wantSym: "Store.Save", wantKind: "constructor", wantImpl: "newMemStore",
		},
		{
			name: "embedded interface on struct",
			src: `package app
type Store interface { Save() error }
type MemStore struct{}
func (*MemStore) Save() error { return nil }
type Handler struct { Store }
func (h *Handler) Run() error { return h.Save() }
func wire() { _ = Handler{Store: &MemStore{}} }
`,
			wantSym: "Store.Save", wantKind: "concrete_pointer", wantImpl: "*MemStore",
		},
		{
			name: "inline interface field",
			src: `package app
type MemStore struct{}
func (*MemStore) Save() error { return nil }
type Handler struct { store interface { Save() error } }
func (h *Handler) Run() error { return h.store.Save() }
func wire() { _ = Handler{store: &MemStore{}} }
`,
			wantSym: "interface.Save", wantKind: "concrete_pointer", wantImpl: "*MemStore",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fsys := makeMapFS(map[string]string{
				"go.mod":              "module example.com/app\n\ngo 1.24\n",
				"internal/app/app.go": tc.src,
			})
			rep, err := TraceRequestFS(fsys, Architecture{}, RequestTraceQuery{Paths: []string{"internal/app/app.go"}})
			if err != nil {
				t.Fatalf("TraceRequestFS error: %v", err)
			}
			if !rep.OK || len(rep.CodeSymbols) != 1 || len(rep.DIWirings) != 1 || len(rep.CallEdges) != 1 {
				t.Fatalf("unexpected counts: ok=%v syms=%+v di=%+v edges=%+v gaps=%+v", rep.OK, rep.CodeSymbols, rep.DIWirings, rep.CallEdges, rep.Gaps)
			}
			if rep.CodeSymbols[0].Symbol != tc.wantSym || !rep.CodeSymbols[0].Bound {
				t.Fatalf("symbol mismatch: got %+v want %q", rep.CodeSymbols[0], tc.wantSym)
			}
			if rep.DIWirings[0].BindingKind != tc.wantKind || rep.DIWirings[0].Implementation != tc.wantImpl {
				t.Fatalf("wiring mismatch: got %+v want kind=%q impl=%q", rep.DIWirings[0], tc.wantKind, tc.wantImpl)
			}
		})
	}
}

func TestTraceRequest_GoMissingDIWiringHasExplicitGapAndNoCallEdge(t *testing.T) {
	fsys := makeMapFS(map[string]string{
		"go.mod": "module example.com/app\n\ngo 1.24\n",
		"internal/store/store.go": strings.Join([]string{
			"package store",
			"type Store interface { Save(id string) error }",
		}, "\n"),
		"internal/handler/handler.go": strings.Join([]string{
			"package handler",
			`import "example.com/app/internal/store"`,
			"type Handler struct { Store store.Store }",
			"func (h *Handler) Run(direct store.Store) error {",
			`	_ = h.Store.Save("a")`,
			`	return direct.Save("b")`,
			"}",
			"func notWired(s store.Store) Handler { _ = Handler{Store: nil}; return Handler{Store: s} }",
		}, "\n"),
	})
	arch := Architecture{
		Components: []Component{
			{ID: "handler", Code: []string{"internal/handler"}},
			{ID: "store", Code: []string{"internal/store"}},
		},
		Relations: []Relation{{From: "handler", To: "store"}},
	}

	rep, err := TraceRequestFS(fsys, arch, RequestTraceQuery{Paths: []string{"internal/handler/handler.go"}})
	if err != nil {
		t.Fatalf("TraceRequestFS error: %v", err)
	}
	if rep.OK {
		t.Fatalf("expected OK=false when di_wiring is missing")
	}
	if len(rep.CodeSymbols) != 2 {
		t.Fatalf("expected 2 code_symbols, got %+v", rep.CodeSymbols)
	}
	for _, s := range rep.CodeSymbols {
		if s.Bound {
			t.Fatalf("expected unbound code_symbol, got %+v", s)
		}
	}
	if len(rep.DIWirings) != 0 || len(rep.CallEdges) != 0 {
		t.Fatalf("expected zero di_wiring and zero call_edges, got di=%+v edges=%+v", rep.DIWirings, rep.CallEdges)
	}
	if len(rep.Gaps) != 2 {
		t.Fatalf("expected 2 missing_di_wiring gaps, got %+v", rep.Gaps)
	}
	for _, g := range rep.Gaps {
		if g.Kind != TraceGapMissingDIWiring || g.File != "internal/handler/handler.go" || g.Line == 0 || g.Symbol != "store.Store.Save" {
			t.Fatalf("unexpected gap: %+v", g)
		}
	}
	var importRes, reflexRes int
	for _, r := range rep.Resolutions {
		if r.ProvesCall {
			t.Fatalf("resolution must have proves_call=false: %+v", r)
		}
		if r.Kind == TraceResolutionImport {
			importRes++
		}
		if r.Kind == TraceResolutionReflexion {
			reflexRes++
		}
	}
	if importRes != 1 || reflexRes != 1 {
		t.Fatalf("expected import_resolution and reflexion_convergence recorded separately, got %+v", rep.Resolutions)
	}
}

func TestTraceRequest_NonGoStacksReturnExplicitGaps(t *testing.T) {
	cases := []struct {
		name      string
		files     map[string]string
		query     RequestTraceQuery
		wantStack string
		wantGaps  int
		wantOK    bool
	}{
		{
			name: "explicit non-go stack skips AST",
			files: map[string]string{
				"go.mod":        "module example.com/app\n",
				"internal/a.go": "package a\ntype S interface{ F() }\nfunc run(s S) { s.F() }\n",
			},
			query:     RequestTraceQuery{Paths: []string{"internal/a.go"}, Stack: "ts"},
			wantStack: "typescript", wantGaps: 1, wantOK: false,
		},
		{
			name:      "typescript file",
			files:     map[string]string{"web/app.ts": "export const x = 1;\n"},
			query:     RequestTraceQuery{Paths: []string{"web/app.ts"}},
			wantStack: "typescript", wantGaps: 1, wantOK: false,
		},
		{
			name: "mixed go and python",
			files: map[string]string{
				"go.mod":        "module example.com/app\n",
				"internal/a.go": "package a\nfunc ok() {}\n",
				"scripts/b.py":  "def run(): pass\n",
			},
			query:     RequestTraceQuery{Paths: []string{"internal/a.go", "scripts/b.py"}},
			wantStack: "mixed", wantGaps: 1, wantOK: false,
		},
		{
			name:      "repo marker package.json",
			files:     map[string]string{"package.json": "{}\n"},
			query:     RequestTraceQuery{},
			wantStack: "javascript", wantGaps: 1, wantOK: false,
		},
		{
			name: "directory walk skips node_modules",
			files: map[string]string{
				"go.mod":                     "module example.com/app\n",
				"internal/a.go":              "package a\nfunc ok() {}\n",
				"internal/node_modules/x.ts": "export {};\n",
			},
			query:     RequestTraceQuery{Paths: []string{"internal"}},
			wantStack: "go", wantGaps: 0, wantOK: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := TraceRequestFS(makeMapFS(tc.files), Architecture{}, tc.query)
			if err != nil {
				t.Fatalf("TraceRequestFS error: %v", err)
			}
			if rep.OK != tc.wantOK || rep.Stack != tc.wantStack || len(rep.Gaps) != tc.wantGaps {
				t.Fatalf("got ok=%v stack=%q gaps=%+v, want ok=%v stack=%q nGaps=%d", rep.OK, rep.Stack, rep.Gaps, tc.wantOK, tc.wantStack, tc.wantGaps)
			}
			for _, g := range rep.Gaps {
				if g.Kind != TraceGapUnsupportedStack {
					t.Fatalf("expected unsupported_stack gap, got %+v", g)
				}
			}
			if tc.name == "explicit non-go stack skips AST" && len(rep.CodeSymbols) != 0 {
				t.Fatalf("expected no Go AST symbols when stack!=go, got %+v", rep.CodeSymbols)
			}
		})
	}
}

func TestTraceRequest_CmdEntriesAndExposedSpecs(t *testing.T) {
	fsys := makeMapFS(map[string]string{
		"go.mod":                           "module example.com/app\n",
		"cmd/good/main.go":                 "package main\nfunc main() {}\n",
		"cmd/bad/main.go":                  "package helper\nfunc main() {}\n",
		"cmd/empty/README.md":              "no go files\n",
		"openspec/specs/valid-api/spec.md": "# Valid\n",
		"openspec/specs/empty-api/spec.md": "",
	})

	rep, err := TraceRequestFS(fsys, Architecture{}, RequestTraceQuery{
		CmdPaths:     []string{"cmd", "cmd/missing"},
		ExposedSlugs: []string{"valid-api", "empty-api", "missing-api", "Invalid_Slug!"},
	})
	if err != nil {
		t.Fatalf("TraceRequestFS error: %v", err)
	}
	if rep.OK {
		t.Fatalf("expected OK=false due to invalid cmd and spec checks")
	}

	cmdOK := map[string]bool{}
	for _, c := range rep.CmdEntries {
		cmdOK[c.Path] = c.OK
	}
	if !cmdOK["cmd/good"] || cmdOK["cmd/bad"] || cmdOK["cmd/empty"] || cmdOK["cmd/missing"] || len(cmdOK) != 4 {
		t.Fatalf("unexpected cmd entry checks: %+v", rep.CmdEntries)
	}

	specOK := map[string]bool{}
	for _, s := range rep.ExposedSpecs {
		specOK[s.Slug] = s.OK
	}
	if !specOK["valid-api"] || specOK["empty-api"] || specOK["missing-api"] || specOK["Invalid_Slug!"] || len(specOK) != 4 {
		t.Fatalf("unexpected exposed spec checks: %+v", rep.ExposedSpecs)
	}

	var cmdGaps, specGaps int
	for _, g := range rep.Gaps {
		if g.Kind == TraceGapCmdPackageMain {
			cmdGaps++
		}
		if g.Kind == TraceGapMissingExposedSpec {
			specGaps++
		}
	}
	if cmdGaps != 3 || specGaps != 3 {
		t.Fatalf("expected 3 cmd gaps and 3 spec gaps, got cmd=%d spec=%d gaps=%+v", cmdGaps, specGaps, rep.Gaps)
	}
}

func TestTraceRequest_DiskRootPrecomputedReflexionAndErrors(t *testing.T) {
	if _, err := TraceRequestFS(nil, Architecture{}, RequestTraceQuery{}); err == nil {
		t.Fatalf("expected error for nil fs")
	}
	dir := t.TempDir()
	if _, err := TraceRequest(filepath.Join(dir, "nope"), Architecture{}, RequestTraceQuery{}); err == nil {
		t.Fatalf("expected error for missing dir")
	}
	filePath := filepath.Join(dir, "go.mod")
	if err := os.WriteFile(filePath, []byte("module example.com/disk\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := TraceRequest(filePath, Architecture{}, RequestTraceQuery{}); err == nil {
		t.Fatalf("expected error when rootDir is a file")
	}

	pre := &ReflexionReport{
		Convergences: []ReflexionEdge{{From: "api", To: "db", Samples: []string{"internal/api/api.go -> internal/db"}}},
	}
	rep, err := TraceRequest(dir, Architecture{}, RequestTraceQuery{Stack: "go", Reflexion: pre})
	if err != nil {
		t.Fatalf("TraceRequest error: %v", err)
	}
	if !rep.OK || len(rep.Resolutions) != 1 || rep.Resolutions[0].Kind != TraceResolutionReflexion || rep.Resolutions[0].ProvesCall {
		t.Fatalf("unexpected precomputed reflexion report: %+v", rep)
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("json.Marshal error: %v", err)
	}
	if !strings.Contains(string(raw), `"proves_call":false`) || !strings.Contains(string(raw), `"di_wiring":[]`) {
		t.Fatalf("unexpected json payload: %s", string(raw))
	}
}
