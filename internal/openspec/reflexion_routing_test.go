package openspec

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"testing/fstest"
)

func TestCheckReflexionBoundaryEnforcementAndRuntime(t *testing.T) {
	dir := t.TempDir()
	writeTestFiles(t, dir, map[string]string{
		"go.mod": "module example.com/boundary\n\ngo 1.26\n",
		"internal/srv/srv.go": `package srv

import "net/http"

const Exported = 1

func init() { http.HandleFunc("GET /api/ping", nil) }
`,
		"internal/client/client.go": `package client

import (
	"net/http"
	"example.com/boundary/internal/srv"
)

var _ = srv.Exported

func Ping(base string) { _, _ = http.NewRequest("GET", base+"/api/ping", nil) }
`,
		"internal/worker/worker.go": "package worker\n\nfunc Run() {}\n",
		"internal/db/db.go":         "package db\n\nconst Schema = 1\n",
	})

	arch := Architecture{
		Components: []Component{
			{ID: "srv", Name: "Server", Code: []string{"internal/srv"}},
			{ID: "client", Name: "Client", Code: []string{"internal/client"}},
			{ID: "worker", Name: "Worker", Code: []string{"internal/worker"}},
			{ID: "db", Name: "DB", Code: []string{"internal/db"}},
		},
		Relations: []Relation{
			{From: "client", To: "srv", Via: "http", Label: "Must stay HTTP-only"},
			{From: "worker", To: "db", Via: "runtime", Label: "Runtime Unix socket"},
		},
	}

	report, err := CheckReflexion(dir, arch)
	if err != nil {
		t.Fatalf("CheckReflexion failed: %v", err)
	}
	if report.OK {
		t.Fatalf("expected OK=false when via:http edge has direct Go import, got %+v", report)
	}
	div, ok := findReflexionEdge(report.Divergences, "client", "srv")
	if !ok {
		t.Fatalf("expected client->srv divergence, got %+v", report.Divergences)
	}
	if div.Via != "http" || !slices.Equal(div.Signals, []string{"go_import"}) {
		t.Fatalf("unexpected boundary divergence metadata: %+v", div)
	}
	if got := edgeIDs(report.Uninstrumented); !slices.Equal(got, []string{"worker->db"}) {
		t.Fatalf("uninstrumented = %v, want [worker->db]", got)
	}
	if len(report.Absences) != 0 {
		t.Fatalf("expected runtime relation not to be reported in absences, got %+v", report.Absences)
	}

	// Now also verify via:runtime rejects a direct Go import as a divergence.
	writeTestFiles(t, dir, map[string]string{
		"internal/worker/worker.go": "package worker\n\nimport \"example.com/boundary/internal/db\"\n\nvar _ = db.Schema\n",
	})
	report2, err := CheckReflexion(dir, arch)
	if err != nil {
		t.Fatalf("CheckReflexion failed: %v", err)
	}
	if _, ok := findReflexionEdge(report2.Divergences, "worker", "db"); !ok {
		t.Fatalf("expected via:runtime direct Go import to be a divergence, got %+v", report2.Divergences)
	}
}

func TestCheckReflexionTypedHTTPClientNotProviderAndPrefixRouting(t *testing.T) {
	fsys := fstest.MapFS{
		"go.mod": &fstest.MapFile{Data: []byte("module example.com/typedhttp\n\ngo 1.26\n")},
		"internal/srv/routes.go": &fstest.MapFile{Data: []byte(`package srv

import (
	"net/http"
	"github.com/go-chi/chi/v5"
)

func Routes(r chi.Router, h http.Handler) {
	r.Route("/api", func(sub chi.Router) {
		sub.Get("/state", h.ServeHTTP)
		sub.Post("/check-write", h.ServeHTTP)
	})
	r.Mount("/mcp", h)
	r.Get("/files/{id}/{name}", h.ServeHTTP)
}
`)},
		// Typed HTTP client using c.Get("/api/state", &out) and r.Post("/api/check-write", Req{})
		// MUST NOT be misclassified as a provider; it MUST be detected as a consumer.
		"internal/cli/client.go": &fstest.MapFile{Data: []byte(`package cli

import "net/http"

type APIClient struct{ http *http.Client }
type Resp struct{}
type Req struct{ Name string }

func (c *APIClient) Get(path string, out any) error  { return nil }
func (c *APIClient) Post(path string, body any) error { return nil }

func Run(r *APIClient) {
	var out Resp
	_ = r.Get("/api/state", &out)
	_ = r.Post("/api/check-write", Req{Name: "x"})
}
`)},
		// File WITHOUT net/http import calling helper methods and /files/*
		"internal/helpercli/calls.go": &fstest.MapFile{Data: []byte(`package helpercli

type client struct{}

func (c client) requestForPart(method, path string) {}
func (c client) getFile(path string)                {}

func DoWork(c client, id, name string) {
	c.requestForPart("POST", "/api/check-write")
	c.getFile("/files/" + id + "/" + name)
}
`)},
		// Auth middleware & logger checking route strings must NOT be treated as consumers.
		"internal/auth/middleware.go": &fstest.MapFile{Data: []byte(`package auth

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
)

var allowed = map[string]bool{"/api/state": true}

func Check(r *http.Request) error {
	if r.URL.Path == "/api/state" || r.URL.Path == "/mcp" {
		log.Printf("/api/state")
		return errors.New("/api/check-write")
	}
	switch r.URL.Path {
	case "/api/check-write":
		return fmt.Errorf("/api/check-write")
	}
	if strings.HasPrefix(r.URL.Path, "/files/") {
		return nil
	}
	_ = allowed
	return nil
}
`)},
	}

	arch := Architecture{
		Components: []Component{
			{ID: "srv", Name: "Server", Code: []string{"internal/srv"}},
			{ID: "cli", Name: "TypedClient", Code: []string{"internal/cli"}},
			{ID: "helpercli", Name: "HelperClient", Code: []string{"internal/helpercli"}},
			{ID: "auth", Name: "AuthMiddleware", Code: []string{"internal/auth"}},
		},
		Relations: []Relation{
			{From: "cli", To: "srv", Via: "http", Label: "Typed client calls server"},
			{From: "helpercli", To: "srv", Via: "http", Label: "Helper client calls server without net/http"},
		},
	}

	report, err := CheckReflexionFS(fsys, arch)
	if err != nil {
		t.Fatalf("CheckReflexionFS failed: %v", err)
	}
	if !report.OK {
		t.Fatalf("expected OK=true (no false-positive provider or auth consumer), got divergences=%+v", report.Divergences)
	}
	if len(report.Absences) != 0 {
		t.Fatalf("expected 0 absences, got %+v", report.Absences)
	}
	for _, from := range []string{"cli", "helpercli"} {
		edge, ok := findReflexionEdge(report.Convergences, from, "srv")
		if !ok {
			t.Fatalf("expected %s->srv convergence, got %+v", from, report.Convergences)
		}
		if !slices.Equal(edge.Signals, []string{"http"}) {
			t.Fatalf("expected %s->srv signals=[http], got %+v", from, edge)
		}
	}
}

func TestCheckReflexionGoSSEScopedToFunction(t *testing.T) {
	fsys := fstest.MapFS{
		"go.mod": &fstest.MapFile{Data: []byte("module example.com/ssescope\n\ngo 1.26\n")},
		"internal/srv/http.go": &fstest.MapFile{Data: []byte(`package srv

import (
	"net/http"
	"github.com/go-chi/chi/v5"
)

func Init(r chi.Router, h http.HandlerFunc) {
	r.Get("/api/state", h)
}
`)},
		"internal/stream/events.go": &fstest.MapFile{Data: []byte(`package stream

import (
	"net/http"
	"github.com/go-chi/chi/v5"
)

func Init(r chi.Router, h http.HandlerFunc) {
	r.Get("/api/events", h)
}
`)},
		// One file calls BOTH /api/state (plain HTTP in fetchState) and /api/events (SSE in watchEvents).
		"internal/cli/both.go": &fstest.MapFile{Data: []byte(`package cli

import "net/http"

func fetchState(base string) {
	_, _ = http.NewRequest("GET", base+"/api/state", nil)
}

func watchEvents(base string) {
	req, _ := http.NewRequest("GET", base+"/api/events", nil)
	req.Header.Set("Accept", "text/event-stream")
}
`)},
	}

	arch := Architecture{
		Components: []Component{
			{ID: "srv", Name: "StateServer", Code: []string{"internal/srv"}},
			{ID: "stream", Name: "StreamServer", Code: []string{"internal/stream"}},
			{ID: "cli", Name: "Client", Code: []string{"internal/cli"}},
		},
		Relations: []Relation{
			{From: "cli", To: "srv", Via: "http", Label: "Plain HTTP"},
			{From: "cli", To: "stream", Via: "http", Label: "SSE stream"},
		},
	}

	report, err := CheckReflexionFS(fsys, arch)
	if err != nil {
		t.Fatalf("CheckReflexionFS failed: %v", err)
	}
	if !report.OK {
		t.Fatalf("expected OK=true, got %+v", report)
	}
	httpEdge, ok := findReflexionEdge(report.Convergences, "cli", "srv")
	if !ok || !slices.Equal(httpEdge.Signals, []string{"http"}) {
		t.Fatalf("expected cli->srv to be plain [http] (not polluted by SSE in another func), got %+v", httpEdge)
	}
	sseEdge, ok := findReflexionEdge(report.Convergences, "cli", "stream")
	if !ok || !slices.Equal(sseEdge.Signals, []string{"sse"}) {
		t.Fatalf("expected cli->stream to be [sse], got %+v", sseEdge)
	}
}

func TestCheckReflexionTSScannerJSXApostropheRegexAndTSConfigAliases(t *testing.T) {
	fsys := fstest.MapFS{
		"web/tsconfig.json": &fstest.MapFile{Data: []byte(`{
  // JSONC comment in tsconfig
  "compilerOptions": {
    "baseUrl": ".",
    "paths": {
      "@/*": ["src/*"],
    },
  },
}
`)},
		"web/src/ui/page.tsx": &fstest.MapFile{Data: []byte(`import { fmt } from "@/shared/format";

const quoteRe = /['"]/; // comment with import { bad } from "@/forbidden/secret";
const slashRe = /^https?:\/\//;

export function Notice() {
  return (
    <div>
      <p>Don't touch this — it's user's data</p>
      <span>Can't fail</span>
    </div>
  );
}

// import { commentedOut } from "@/forbidden/secret";
/* import { blockCommented } from "../forbidden/secret"; */

export async function loadLazy() {
  const m = await import("@/lazy/mod");
  const cjs = require("../cjs/util");
  return [fmt, quoteRe, slashRe, m, cjs];
}
`)},
		"web/src/shared/format.ts":    &fstest.MapFile{Data: []byte("export const fmt = 1;\n")},
		"web/src/lazy/mod.ts":         &fstest.MapFile{Data: []byte("export const lazy = 2;\n")},
		"web/src/cjs/util.ts":         &fstest.MapFile{Data: []byte("export const cjs = 3;\n")},
		"web/src/forbidden/secret.ts": &fstest.MapFile{Data: []byte("export const secret = 0;\n")},
	}

	arch := Architecture{
		Components: []Component{
			{ID: "ui", Name: "UI", Code: []string{"web/src/ui"}},
			{ID: "shared", Name: "Shared", Code: []string{"web/src/shared"}},
			{ID: "lazy", Name: "Lazy", Code: []string{"web/src/lazy"}},
			{ID: "cjs", Name: "CJS", Code: []string{"web/src/cjs"}},
			{ID: "forbidden", Name: "Forbidden", Code: []string{"web/src/forbidden"}},
		},
		Relations: []Relation{
			{From: "ui", To: "shared", Via: "import", Label: "Uses @/* alias"},
			{From: "ui", To: "lazy", Via: "import", Label: "Uses dynamic import"},
			{From: "ui", To: "cjs", Via: "import", Label: "Uses require"},
		},
	}

	report, err := CheckReflexionFS(fsys, arch)
	if err != nil {
		t.Fatalf("CheckReflexionFS failed: %v", err)
	}
	if !report.OK {
		t.Fatalf("expected OK=true (comments after JSX apostrophe & regex must stay stripped), got divergences=%+v", report.Divergences)
	}
	wantConv := []string{"ui->cjs", "ui->lazy", "ui->shared"}
	if got := edgeIDs(report.Convergences); !slices.Equal(got, wantConv) {
		t.Fatalf("convergences = %v, want %v", got, wantConv)
	}
	if len(report.Absences) != 0 {
		t.Fatalf("expected 0 absences, got %+v", report.Absences)
	}
}

func TestCheckReflexionGoEmbedGenDeclOnly(t *testing.T) {
	fsys := fstest.MapFS{
		"go.mod": &fstest.MapFile{Data: []byte("module example.com/embeddecl\n\ngo 1.26\n")},
		"internal/app/app.go": &fstest.MapFile{Data: []byte(`// Package app documents embed usage.
//go:embed decoy.txt
package app

import _ "embed"

// Floating comment example:
//go:embed decoy.txt

//go:embed decoy.txt
const notAVar = 1

//go:embed decoy.txt
func helper() {
	//go:embed decoy.txt
	var local string
	_ = local
}

//go:embed direct.sql
var directSQL string

var (
	//go:embed grouped.sql
	groupedSQL string
)
`)},
		"internal/app/decoy.txt":   &fstest.MapFile{Data: []byte("decoy")},
		"internal/app/direct.sql":  &fstest.MapFile{Data: []byte("SELECT 1;")},
		"internal/app/grouped.sql": &fstest.MapFile{Data: []byte("SELECT 2;")},
	}

	arch := Architecture{
		Components: []Component{
			{ID: "app", Name: "App", Code: []string{"internal/app"}},
			{ID: "decoy", Name: "Decoy", Code: []string{"internal/app/decoy.txt"}},
			{ID: "schema", Name: "Schema", Code: []string{"internal/app/direct.sql", "internal/app/grouped.sql"}},
		},
		Relations: []Relation{
			{From: "app", To: "schema", Via: "embed", Label: "Embeds SQL"},
		},
	}

	report, err := CheckReflexionFS(fsys, arch)
	if err != nil {
		t.Fatalf("CheckReflexionFS failed: %v", err)
	}
	if !report.OK {
		t.Fatalf("expected OK=true (decoy non-GenDecl //go:embed comments must be ignored), got divergences=%+v", report.Divergences)
	}
	edge, ok := findReflexionEdge(report.Convergences, "app", "schema")
	if !ok {
		t.Fatalf("expected app->schema convergence, got %+v", report.Convergences)
	}
	for _, want := range []string{
		"internal/app/app.go [embed] -> internal/app/direct.sql",
		"internal/app/app.go [embed] -> internal/app/grouped.sql",
	} {
		if !slices.Contains(edge.Samples, want) {
			t.Fatalf("missing sample %q in %v", want, edge.Samples)
		}
	}
}

func writeTestFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCheckReflexionResolvesTSImportBeforeComponent(t *testing.T) {
	for _, tt := range []struct {
		name, spec, target, want string
		extra                    []string
	}{
		{name: "JS alias to TypeScript", spec: "#services/viewport.js", target: "src/services/viewport.ts", want: "viewport"},
		{name: "relative JS path to TypeScript", spec: "../services/viewport.js", target: "src/services/viewport.ts", want: "viewport"},
		{name: "real JS wins", spec: "#services/viewport.js", target: "src/services/viewport.ts", want: "api", extra: []string{"src/services/viewport.js"}},
		{name: "TS before TSX", spec: "#services/viewport.js", target: "src/services/viewport.ts", want: "viewport", extra: []string{"src/services/viewport.tsx"}},
		{name: "MJS to MTS", spec: "#services/viewport.mjs", target: "src/services/viewport.mts", want: "viewport"},
		{name: "CJS to CTS", spec: "#services/viewport.cjs", target: "src/services/viewport.cts", want: "viewport"},
		{name: "extensionless index", spec: "#services/viewport", target: "src/services/viewport/index.ts", want: "viewport"},
		{name: "missing target keeps directory fallback", spec: "#services/missing.js", want: "api"},
		{name: "second alias target exists", spec: "#services/viewport.js", target: "src/fallback/viewport.ts", want: "viewport"},
		{name: "first alias target wins", spec: "#services/viewport.js", target: "src/fallback/viewport.ts", want: "api", extra: []string{"src/services/viewport.ts"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fsys := fstest.MapFS{
				"tsconfig.json":      &fstest.MapFile{Data: []byte(`{"compilerOptions":{"paths":{"#services/*":["./src/services/*","./src/fallback/*"]}}}`)},
				"src/routes/page.ts": &fstest.MapFile{Data: []byte("import viewport from " + strconv.Quote(tt.spec) + ";")},
			}
			viewport := []string{"src/services/viewport.ts"}
			if tt.target != "" {
				viewport = []string{tt.target}
				fsys[tt.target] = &fstest.MapFile{}
			}
			for _, file := range tt.extra {
				fsys[file] = &fstest.MapFile{}
			}
			arch := Architecture{
				Components: []Component{
					{ID: "routes", Name: "Routes", Code: []string{"src/routes"}},
					{ID: "api", Name: "API", Code: []string{"src/services"}},
					{ID: "viewport", Name: "Viewport", Code: viewport},
				},
				Relations: []Relation{{From: "routes", To: tt.want, Via: "import", Label: "Uses viewport"}},
			}
			report, err := CheckReflexionFS(fsys, arch)
			if err != nil {
				t.Fatal(err)
			}
			want := "routes->" + tt.want
			if got := edgeIDs(report.Convergences); !slices.Equal(got, []string{want}) || len(report.Absences) != 0 || !report.OK {
				t.Fatalf("want only %s; got convergences %v, absences %+v, divergences %+v", want, got, report.Absences, report.Divergences)
			}
		})
	}
}

func TestReflexionWorkspacePackages(t *testing.T) {
	dir := t.TempDir()
	writeTestFiles(t, dir, map[string]string{
		"package.json":                   `{"workspaces":["apps/*","packages/*"]}`,
		"apps/web/package.json":          `{"name":"web","dependencies":{"shared":"workspace:*","studio":"workspace:*"},"imports":{"#contexts/*":"./src/contexts/*"}}`,
		"apps/api/package.json":          `{"name":"api","dependencies":{"shared":"workspace:*"}}`,
		"apps/web/src/app.tsx":           `import "shared"; import "studio"; import "shared/private";`,
		"apps/web/src/crm/page.tsx":      `import "#contexts/auth.js";`,
		"apps/web/src/contexts/auth.tsx": "export default 1",
		"apps/api/routes.ts":             `import "shared";`,
		"packages/shared/package.json":   `{"name":"shared","exports":"./src/index.ts"}`,
		"packages/shared/src/index.ts":   "export const a=1",
		"packages/studio/package.json":   `{"name":"studio","exports":{".":{"default":"./dist/index.js"}}}`,
		"packages/studio/src/unused.ts":  "export const b=2",
	})
	var arch Architecture
	for _, c := range []struct{ id, dir string }{{"api", "apps/api"}, {"web", "apps/web"}, {"crm", "apps/web/src/crm"}, {"shared", "packages/shared"}, {"studio", "packages/studio"}} {
		arch.Components = append(arch.Components, Component{ID: c.id, Code: []string{c.dir}})
	}
	for _, from := range []string{"web", "api"} {
		arch.Relations = append(arch.Relations, Relation{From: from, To: "shared", Via: "import"})
	}
	arch.Relations = append(arch.Relations, Relation{From: "web", To: "studio", Via: "import"})
	report, err := CheckReflexion(dir, arch)
	if err != nil || len(report.Convergences) != 3 || len(report.Absences) > 0 || !slices.Equal(edgeIDs(report.Divergences), []string{"crm->web"}) {
		t.Fatal(err, report)
	}
	for _, edge := range report.Convergences {
		if edge.To == "studio" && !slices.Contains(edge.Samples, "apps/web/src/app.tsx -> package packages/studio") {
			t.Fatal(edge)
		}
	}
}
