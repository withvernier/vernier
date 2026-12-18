package openspec

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"
)

func TestCheckReflexionGoAndTS(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("go.mod", "module example.com/demo\n\ngo 1.26\n")

	// Component A (Go) imports B (declared -> convergence) and C (undeclared -> divergence).
	// Also imports its own subpackage (self-edge -> ignored) and external pkg (ignored).
	writeGoAndTypeScriptReflexionFixtures(write)
	write("web/forbidden/secret.ts", `export const forbidden = 0;
`)

	arch := Architecture{
		System:   Entity{ID: "demo", Name: "Demo"},
		People:   []Entity{{ID: "user", Name: "User"}},
		External: []Entity{{ID: "ext", Name: "External"}},
		Containers: []Entity{
			{ID: "srv", Name: "Server"},
			{ID: "web", Name: "Web"},
		},
		Components: []Component{
			{ID: "comp-a", Name: "A", Container: "srv", Code: []string{"internal/a"}},
			{ID: "comp-b", Name: "B", Container: "srv", Code: []string{"internal/b"}},
			{ID: "comp-b-special", Name: "B Special", Container: "srv", Code: []string{"internal/b/special"}},
			{ID: "comp-c", Name: "C", Container: "srv", Code: []string{"internal/c"}},
			{ID: "comp-d", Name: "D", Container: "srv", Code: []string{"internal/d"}},
			{ID: "ui", Name: "UI", Container: "web", Code: []string{"web/ui"}},
			{ID: "shared", Name: "Shared", Container: "web", Code: []string{"web/shared"}},
			{ID: "extra", Name: "Extra", Container: "web", Code: []string{"web/extra"}},
			{ID: "forbidden", Name: "Forbidden", Container: "web", Code: []string{"web/forbidden"}},
		},
		Relations: []Relation{
			{From: "user", To: "web", Label: "Uses browser"},         // non-component: ignored
			{From: "comp-a", To: "ext", Label: "Calls external API"}, // non-component: ignored
			{From: "comp-a", To: "comp-b", Label: "Uses B"},          // convergence
			{From: "comp-b-special", To: "comp-d", Label: "Uses D"},  // convergence via longest prefix
			{From: "ui", To: "shared", Label: "Uses shared utils"},   // TS convergence
			{From: "ui", To: "comp-a", Label: "Calls HTTP API"},      // absence (no code import)
			{From: "comp-c", To: "comp-d", Label: "Declared unused"}, // absence
		},
	}

	report, err := CheckReflexion(dir, arch)
	if err != nil {
		t.Fatalf("CheckReflexion failed: %v", err)
	}
	if report.OK {
		t.Fatalf("expected report.OK == false due to divergences, got %+v", report)
	}
	if report.ObservedEdges != 5 {
		t.Fatalf("expected 5 observed edges, got %d (%+v)", report.ObservedEdges, report)
	}

	wantConv := []string{"comp-a->comp-b", "comp-b-special->comp-d", "ui->shared"}
	if got := edgeIDs(report.Convergences); !slices.Equal(got, wantConv) {
		t.Fatalf("convergences = %v, want %v", got, wantConv)
	}
	wantDiv := []string{"comp-a->comp-c", "ui->extra"}
	if got := edgeIDs(report.Divergences); !slices.Equal(got, wantDiv) {
		t.Fatalf("divergences = %v, want %v", got, wantDiv)
	}
	wantAbs := []string{"comp-c->comp-d", "ui->comp-a"}
	if got := edgeIDs(report.Absences); !slices.Equal(got, wantAbs) {
		t.Fatalf("absences = %v, want %v", got, wantAbs)
	}

	// Verify sample format on divergences.
	if !slices.Contains(report.Divergences[0].Samples, "internal/a/main.go -> internal/c") {
		t.Fatalf("unexpected Go divergence samples: %v", report.Divergences[0].Samples)
	}
	if !slices.Contains(report.Divergences[1].Samples, "web/ui/app.tsx -> web/extra/helper") {
		t.Fatalf("unexpected TS divergence samples: %v", report.Divergences[1].Samples)
	}
}

func writeGoAndTypeScriptReflexionFixtures(write func(rel string, body string)) {
	write("internal/a/main.go", `package a

import (
	"fmt"
	"example.com/demo/internal/a/sub"
	"example.com/demo/internal/b"
	"example.com/demo/internal/c"
)

func Run() {
	fmt.Println(sub.Val(), b.Val(), c.Val())
}
`)
	// Test files must be ignored (even if they import D).
	write("internal/a/main_test.go", `package a

import "example.com/demo/internal/d"

var _ = d.Val
`)
	write("internal/a/sub/sub.go", "package sub\n\nfunc Val() int { return 1 }\n")
	write("internal/b/b.go", "package b\n\nfunc Val() int { return 2 }\n")
	write("internal/c/c.go", "package c\n\nfunc Val() int { return 3 }\n")
	write("internal/d/d.go", "package d\n\nfunc Val() int { return 4 }\n")

	// Longest prefix match: internal/b/special belongs to component "b-special", not "b".
	write("internal/b/special/spec.go", `package special

import "example.com/demo/internal/d"

func Val() int { return d.Val() }
`)

	// TypeScript components: ui imports shared (declared -> convergence) and re-exports extra (undeclared -> divergence).
	// Commented-out import and test file import must be ignored.
	write("web/ui/app.tsx", `import React from "react";
import {
  formatTitle,
} from "../shared/util";
// import { secret } from "../forbidden/secret";
/* export { nope } from "../forbidden/secret"; */
export { helper } from "../extra/helper";

export function App() {
  return formatTitle("ok");
}
`)
	write("web/ui/app.test.tsx", `import { forbidden } from "../forbidden/secret";
console.log(forbidden);
`)
	write("web/shared/util.ts", `export function formatTitle(s: string) { return s; }
`)
	write("web/extra/helper.ts", `export const helper = 1;
`)
}

func TestCheckReflexionCleanAndEmptySlicesJSON(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/clean\n\ngo 1.26\n")
	write("pkg/a/a.go", "package a\n\nimport \"example.com/clean/pkg/b\"\n\nvar _ = b.X\n")
	write("pkg/b/b.go", "package b\n\nconst X = 1\n")

	arch := Architecture{
		Components: []Component{
			{ID: "a", Name: "A", Code: []string{"pkg/a"}},
			{ID: "b", Name: "B", Code: []string{"pkg/b"}},
		},
		Relations: []Relation{
			{From: "a", To: "b", Label: "Calls B"},
		},
	}

	report, err := CheckReflexion(dir, arch)
	if err != nil {
		t.Fatalf("CheckReflexion failed: %v", err)
	}
	if !report.OK {
		t.Fatalf("expected clean report OK=true, got %+v", report)
	}
	if report.Divergences == nil || report.Absences == nil || report.Convergences == nil || report.Uninstrumented == nil {
		t.Fatalf("expected non-nil empty slices, got %+v", report)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"convergences", "divergences", "absences", "uninstrumented"} {
		if _, ok := decoded[field].([]any); !ok {
			t.Fatalf("expected JSON array for %q, got %T (%s)", field, decoded[field], string(raw))
		}
	}
}

func findReflexionEdge(edges []ReflexionEdge, from, to string) (ReflexionEdge, bool) {
	for _, e := range edges {
		if e.From == from && e.To == to {
			return e, true
		}
	}
	return ReflexionEdge{}, false
}

func TestCheckReflexionGoEmbed(t *testing.T) {
	dir := t.TempDir()
	writeTestFiles(t, dir, map[string]string{
		"go.mod": "module example.com/embeddemo\n\ngo 1.26\n",
		"internal/desk/work.go": `package desk

import (
	"embed"
	_ "embed"
)

//go:embed tables.sql "extra.sql"
var tables string

//go:embed ui
var uiFS embed.FS

//go:embed all:assets
var assetsFS embed.FS
`,
		"internal/desk/tables.sql":      "CREATE TABLE t(id int);\n",
		"internal/desk/extra.sql":       "CREATE TABLE e(id int);\n",
		"internal/desk/ui/index.html":   "<html></html>\n",
		"internal/desk/assets/seed.sql": "INSERT INTO t VALUES (1);\n",
		"internal/rogue/rogue.go":       "package rogue\n\nimport _ \"embed\"\n\n//go:embed secret.txt\nvar s string\n",
		"internal/rogue/secret.txt":     "secret\n",
		"internal/unused/unused.go":     "package unused\n\nconst X = 1\n",
	})

	arch := Architecture{
		Components: []Component{
			{ID: "desk", Name: "Desk", Code: []string{"internal/desk"}},
			{ID: "model", Name: "Model", Code: []string{"internal/desk/tables.sql", "internal/desk/extra.sql", "internal/desk/assets"}},
			{ID: "rogue", Name: "Rogue", Code: []string{"internal/rogue"}},
			{ID: "secret", Name: "Secret", Code: []string{"internal/rogue/secret.txt"}},
			{ID: "unused", Name: "Unused", Code: []string{"internal/unused"}},
		},
		Relations: []Relation{
			{From: "desk", To: "model", Via: "embed", Label: "Embeds SQL schema"},
			{From: "unused", To: "model", Via: "embed", Label: "Declared unused embed"},
		},
	}

	report, err := CheckReflexion(dir, arch)
	if err != nil {
		t.Fatalf("CheckReflexion failed: %v", err)
	}
	if report.OK {
		t.Fatalf("expected OK=false due to undeclared rogue->secret embed, got %+v", report)
	}
	edge, ok := findReflexionEdge(report.Convergences, "desk", "model")
	if !ok {
		t.Fatalf("expected desk->model embed convergence, got %+v", report.Convergences)
	}
	if edge.Via != "embed" || !slices.Equal(edge.Signals, []string{"go_embed"}) {
		t.Fatalf("unexpected desk->model edge metadata: %+v", edge)
	}
	for _, wantSample := range []string{
		"internal/desk/work.go [embed] -> internal/desk/assets/seed.sql",
		"internal/desk/work.go [embed] -> internal/desk/extra.sql",
		"internal/desk/work.go [embed] -> internal/desk/tables.sql",
	} {
		if !slices.Contains(edge.Samples, wantSample) {
			t.Fatalf("expected embed sample %q in %v", wantSample, edge.Samples)
		}
	}
	if got := edgeIDs(report.Divergences); !slices.Equal(got, []string{"rogue->secret"}) {
		t.Fatalf("divergences = %v, want [rogue->secret]", got)
	}
	if got := edgeIDs(report.Absences); !slices.Equal(got, []string{"unused->model"}) {
		t.Fatalf("absences = %v, want [unused->model]", got)
	}
}

func TestCheckReflexionHTTPAndSSE(t *testing.T) {
	dir := t.TempDir()
	writeTestFiles(t, dir, map[string]string{
		"go.mod": "module example.com/httpdemo\n\ngo 1.26\n",
		"internal/srv/routes.go": `package srv

import (
	"net/http"
	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
)

func register(r chi.Router, api huma.API, h http.Handler) {
	huma.Register(api, huma.Operation{Path: "/api/items/{id}/draft"}, nil)
	huma.Register(api, huma.Operation{Path: "/api/state"}, nil)
	r.Get("/api/events", nil)
	r.Method(http.MethodPost, "/mcp", h)
}
`,
		"internal/cli/client.go": `package cli

import "net/http"

func call(base, id string) {
	_, _ = http.NewRequest("GET", base+"/api/state?rev=1", nil)
	_, _ = http.NewRequest("POST", base+"/api/items/"+id+"/draft", nil)
	_, _ = http.NewRequest("POST", base+"/mcp/", nil)
}
`,
		"internal/cli/sse.go": `package cli

import "net/http"

func stream(base string) {
	req, _ := http.NewRequest("GET", base+"/api/events", nil)
	req.Header.Set("Accept", "text/event-stream")
}
`,
		"internal/idle/idle.go":   "package idle\n\nfunc Noop() {}\n",
		"internal/noroutes/nr.go": "package noroutes\n\nfunc Noop() {}\n",
		"internal/rogue/rogue.go": "package rogue\n\nimport \"net/http\"\n\nfunc call(b string) { _, _ = http.NewRequest(\"GET\", b+\"/api/state\", nil) }\n",
		"web/src/api/desk.ts":     "export const getDraftUrl = (id: string) => { return `/api/items/${id}/draft` }\n",
		"web/src/app.tsx":         "export function run() { new EventSource(\"/api/events\"); return deskFetch<{ok: boolean}>(\"/api/state\"); }\n",
		"web/src/app.test.tsx":    "fetch(\"/api/state\");\n",
	})

	arch := Architecture{
		Components: []Component{
			{ID: "srv", Name: "Server", Code: []string{"internal/srv"}},
			{ID: "cli", Name: "CLI", Code: []string{"internal/cli"}},
			{ID: "ui", Name: "UI", Code: []string{"web/src"}},
			{ID: "idle", Name: "Idle", Code: []string{"internal/idle"}},
			{ID: "noroutes", Name: "NoRoutes", Code: []string{"internal/noroutes"}},
			{ID: "rogue", Name: "Rogue", Code: []string{"internal/rogue"}},
		},
		Relations: []Relation{
			{From: "cli", To: "srv", Via: "http", Label: "CLI calls server over HTTP/SSE"},
			{From: "ui", To: "srv", Via: "http", Label: "UI calls server over HTTP/SSE"},
			{From: "idle", To: "srv", Via: "http", Label: "Declared HTTP client calling nothing"},
			{From: "idle", To: "noroutes", Via: "http", Label: "HTTP target without extractable routes"},
		},
	}

	report, err := CheckReflexion(dir, arch)
	if err != nil {
		t.Fatalf("CheckReflexion failed: %v", err)
	}
	if report.OK {
		t.Fatalf("expected OK=false due to undeclared rogue->srv HTTP call, got %+v", report)
	}
	for _, from := range []string{"cli", "ui"} {
		edge, ok := findReflexionEdge(report.Convergences, from, "srv")
		if !ok {
			t.Fatalf("expected %s->srv convergence, got %+v", from, report.Convergences)
		}
		if edge.Via != "http" || !slices.Equal(edge.Signals, []string{"http", "sse"}) {
			t.Fatalf("unexpected %s->srv edge: %+v", from, edge)
		}
	}
	if got := edgeIDs(report.Divergences); !slices.Equal(got, []string{"rogue->srv"}) {
		t.Fatalf("divergences = %v, want [rogue->srv]", got)
	}
	if got := edgeIDs(report.Absences); !slices.Equal(got, []string{"idle->srv"}) {
		t.Fatalf("absences = %v, want [idle->srv]", got)
	}
	if got := edgeIDs(report.Uninstrumented); !slices.Equal(got, []string{"idle->noroutes"}) {
		t.Fatalf("uninstrumented = %v, want [idle->noroutes]", got)
	}
}

func TestCheckReflexionCurrentRepo(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := Load(root)
	if err != nil {
		t.Fatalf("Load repo catalog: %v", err)
	}
	report, err := CheckReflexion(root, catalog.Architecture)
	if err != nil {
		t.Fatalf("CheckReflexion on repo failed: %v", err)
	}
	if report.ObservedEdges == 0 {
		t.Fatalf("expected observed edges > 0 on current repo, got %+v", report)
	}
	conv := edgeIDs(report.Convergences)
	for _, want := range []string{
		"agent->desk", "agent->gitcheck", "agent->spec-catalog",
		"desk->gitcheck", "desk->model", "desk->spec-catalog",
		"ui-api->desk", "ui-api->ui-kit", "ui-hq->desk", "ui-hq->ui-api", "ui-hq->ui-kit",
		"ui-desk->desk", "ui-desk->ui-hq", "ui-desk->ui-api", "ui-desk->ui-kit", "macos-shell->ui-desk",
	} {
		if !slices.Contains(conv, want) {
			t.Fatalf("expected convergence %q in %v", want, conv)
		}
	}
	if len(report.Absences) != 0 {
		t.Fatalf("expected 0 absences on current repo, got %+v", report.Absences)
	}
	if len(report.Divergences) != 0 {
		t.Fatalf("expected 0 divergences on current repo, got %+v", report.Divergences)
	}
	if len(report.Uninstrumented) != 0 {
		t.Fatalf("expected 0 uninstrumented on current repo, got %+v", report.Uninstrumented)
	}
	if !report.OK {
		t.Fatalf("expected report.OK == true on current repo, got %+v", report)
	}
}

func edgeIDs(edges []ReflexionEdge) []string {
	out := make([]string, 0, len(edges))
	for _, e := range edges {
		out = append(out, e.From+"->"+e.To)
	}
	return out
}

func TestCheckReflexionViaSemanticsAndMultiViaAggregation(t *testing.T) {
	fsys := fstest.MapFS{
		"go.mod": &fstest.MapFile{Data: []byte("module example.com/viasem\n\ngo 1.26\n")},
		// embedder ONLY imports model (NO //go:embed) -> via:embed MUST be an absence!
		"internal/embedder/e.go": &fstest.MapFile{Data: []byte(`package embedder

import "example.com/viasem/internal/model"

var _ = model.X
`)},
		"internal/model/m.go": &fstest.MapFile{Data: []byte("package model\n\nconst X = 1\n")},
		// srv provides /api/ping and /api/events
		"internal/srv/srv.go": &fstest.MapFile{Data: []byte(`package srv

import (
	"net/http"
	"github.com/go-chi/chi/v5"
)

const Version = 1

func Init(r chi.Router, h http.HandlerFunc) {
	r.Get("/api/ping", h)
	r.Get("/api/events", h)
}
`)},
		// rthttp is declared via:runtime to srv, but makes an HTTP call -> MUST diverge!
		"internal/rthttp/c.go": &fstest.MapFile{Data: []byte(`package rthttp

import "net/http"

func call(base string) { _, _ = http.NewRequest("GET", base+"/api/ping", nil) }
`)},
		// rtsse is declared via:runtime to srv, but opens an SSE stream -> MUST diverge!
		"internal/rtsse/c.go": &fstest.MapFile{Data: []byte(`package rtsse

import "net/http"

func watch(base string) {
	req, _ := http.NewRequest("GET", base+"/api/events", nil)
	req.Header.Set("Accept", "text/event-stream")
}
`)},
		// dual has BOTH via:import AND via:http to srv, and uses BOTH -> BOTH converge, 0 divergences!
		"internal/dual/d.go": &fstest.MapFile{Data: []byte(`package dual

import (
	"net/http"
	"example.com/viasem/internal/srv"
)

var _ = srv.Version

func ping(base string) { _, _ = http.NewRequest("GET", base+"/api/ping", nil) }
`)},
		// partial has BOTH via:import AND via:http to srv, but only imports srv -> import converges, http is absent!
		"internal/partial/p.go": &fstest.MapFile{Data: []byte(`package partial

import "example.com/viasem/internal/srv"

var _ = srv.Version
`)},
	}

	arch := Architecture{
		People:   []Entity{{ID: "dev", Name: "Dev"}},
		External: []Entity{{ID: "ext", Name: "Ext"}},
		Components: []Component{
			{ID: "embedder", Name: "Embedder", Code: []string{"internal/embedder"}},
			{ID: "model", Name: "Model", Code: []string{"internal/model"}},
			{ID: "srv", Name: "Server", Code: []string{"internal/srv"}},
			{ID: "rthttp", Name: "RuntimeHTTP", Code: []string{"internal/rthttp"}},
			{ID: "rtsse", Name: "RuntimeSSE", Code: []string{"internal/rtsse"}},
			{ID: "dual", Name: "Dual", Code: []string{"internal/dual"}},
			{ID: "partial", Name: "Partial", Code: []string{"internal/partial"}},
		},
		Relations: []Relation{
			{From: "dev", To: "srv", Label: "Non-component 1"},
			{From: "srv", To: "ext", Label: "Non-component 2"},
			{From: "embedder", To: "model", Via: "embed", Label: "Must embed"},
			{From: "rthttp", To: "srv", Via: "runtime", Label: "Runtime only"},
			{From: "rtsse", To: "srv", Via: "runtime", Label: "Runtime only"},
			{From: "dual", To: "srv", Via: "import", Label: "Imports types"},
			{From: "dual", To: "srv", Via: "http", Label: "Calls HTTP"},
			{From: "partial", To: "srv", Via: "import", Label: "Imports types"},
			{From: "partial", To: "srv", Via: "http", Label: "Calls HTTP"},
		},
	}

	report, err := CheckReflexionFS(fsys, arch)
	if err != nil {
		t.Fatalf("CheckReflexionFS failed: %v", err)
	}
	if report.OK {
		t.Fatalf("expected OK=false due to runtime HTTP/SSE divergences, got %+v", report)
	}
	if report.SkippedNonComponent != 2 {
		t.Fatalf("SkippedNonComponent = %d, want 2", report.SkippedNonComponent)
	}

	// 1. via:embed with only go_import MUST be in Absences and NOT in Convergences.
	assertReflexionViaSignals(t, report)
}

func assertReflexionViaSignals(t *testing.T, report ReflexionReport) {
	t.Helper()
	if _, ok := findReflexionEdge(report.Convergences, "embedder", "model"); ok {
		t.Fatalf("plain go_import must NOT satisfy via:embed convergence: %+v", report.Convergences)
	}
	if abs, ok := findReflexionEdge(report.Absences, "embedder", "model"); !ok || abs.Via != "embed" {
		t.Fatalf("expected embedder->model (via:embed) in Absences, got %+v", report.Absences)
	}

	// 2. via:runtime MUST catch both http and sse as Divergences (and NOT Uninstrumented).
	if div, ok := findReflexionEdge(report.Divergences, "rthttp", "srv"); !ok || !slices.Equal(div.Signals, []string{"http"}) {
		t.Fatalf("expected rthttp->srv [http] divergence, got %+v", report.Divergences)
	}
	if div, ok := findReflexionEdge(report.Divergences, "rtsse", "srv"); !ok || !slices.Equal(div.Signals, []string{"sse"}) {
		t.Fatalf("expected rtsse->srv [sse] divergence, got %+v", report.Divergences)
	}
	if len(report.Uninstrumented) != 0 {
		t.Fatalf("expected 0 uninstrumented when runtime edges diverged, got %+v", report.Uninstrumented)
	}

	// 3. Multi-via dual->srv (import + http) BOTH converge with 0 divergences.
	var dualVias []string
	for _, e := range report.Convergences {
		if e.From == "dual" && e.To == "srv" {
			dualVias = append(dualVias, e.Via)
		}
	}
	if !slices.Equal(dualVias, []string{"http", "import"}) {
		t.Fatalf("expected dual->srv convergences for both [http import], got %v (all=%+v)", dualVias, report.Convergences)
	}
	if _, ok := findReflexionEdge(report.Divergences, "dual", "srv"); ok {
		t.Fatalf("multi-via dual->srv must not diverge: %+v", report.Divergences)
	}

	// 4. Multi-via partial->srv: import converges, missing http is in Absences.
	if conv, ok := findReflexionEdge(report.Convergences, "partial", "srv"); !ok || conv.Via != "import" {
		t.Fatalf("expected partial->srv via:import convergence, got %+v", report.Convergences)
	}
	if abs, ok := findReflexionEdge(report.Absences, "partial", "srv"); !ok || abs.Via != "http" {
		t.Fatalf("expected partial->srv via:http absence, got %+v", report.Absences)
	}
}

func TestCheckReflexionTSASTIgnoresStringLiterals(t *testing.T) {
	fsys := fstest.MapFS{
		"web/src/ui/app.ts":   &fstest.MapFile{Data: []byte("const doc = `import { x } from '../secret/x';\nfetch('/api/state');\nnew EventSource('/api/events');`;\nexport const out = doc + 'require(\"../secret/x\")';\n")},
		"web/src/secret/x.ts": &fstest.MapFile{Data: []byte("export const x = 1;\n")},
		"internal/srv/s.go":   &fstest.MapFile{Data: []byte("package srv\nimport \"net/http\"\nfunc init(){ http.HandleFunc(\"GET /api/state\", nil); http.HandleFunc(\"GET /api/events\", nil) }\n")},
	}
	arch := Architecture{
		Components: []Component{
			{ID: "ui", Name: "UI", Code: []string{"web/src/ui"}},
			{ID: "secret", Name: "Secret", Code: []string{"web/src/secret"}},
			{ID: "srv", Name: "Server", Code: []string{"internal/srv"}},
		},
	}
	report, err := CheckReflexionFS(fsys, arch)
	if err != nil {
		t.Fatalf("CheckReflexionFS failed: %v", err)
	}
	if !report.OK || report.ObservedEdges != 0 {
		t.Fatalf("TS AST must ignore imports/fetch/EventSource inside string literals, got %+v", report)
	}
}
