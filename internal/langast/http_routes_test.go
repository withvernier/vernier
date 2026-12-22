package langast

import (
	"os"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestHTTPCalls(t *testing.T) {
	dir := t.TempDir()
	src := `
 const svc=Fastify()
 async function count(): Promise<Count> { return repo.count() }
 svc.get<{ Reply: Count }>('/items/:id', count)
 svc.route({method:"POST",url:"/items",handler: async ():Promise<Item> => create()})
 fetch(` + "`/items/${id}?x=1`" + `)
 axios.get<Item>("/items/4")
 fetch(url)
 app.get(makePath(), run)
 fetch("/items",{method: verb})
 const fake = "fetch('/not-real')"
 // app.get('/no', fn)
 `
	if err := os.WriteFile(dir+"/app.ts", []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	calls, cov, err := HTTPCalls(t.Context(), dir)
	if err != nil || len(calls) != 7 || cov.IndexedFiles != 1 {
		t.Fatalf("%v %+v %+v", err, cov, calls)
	}
	if calls[0].Source.Response != "Count" {
		t.Errorf("response = %q, want Count", calls[0].Source.Response)
	}
	if diff := cmp.Diff(&HTTPSource{File: "app.ts", Line: 3, Symbol: "count", Response: "Promise<Count>"}, calls[0].Handler); diff != "" {
		t.Errorf("handler (-want +got):\n%s", diff)
	}
	if calls[1].Method != "POST" || calls[1].Handler.Response != "Promise<Item>" || calls[2].Path != "/items/:param" || calls[3].Source.Response != "Item" || calls[4].Path != "" || calls[5].Path != "" || calls[6].Method != "" {
		t.Errorf("%+v %+v", calls, calls[1].Handler)
	}
}

func TestHTTPGoRegistrations(t *testing.T) {
	src := `package example
 func routes(){
  mux.HandleFunc("GET /items/{id}",api.item)
  huma.Register(api,huma.Operation{Method:http.MethodPost,Path:"/items"},func(ctx context.Context,in *Input)(*Response,error){return nil,nil})
  mux.HandleFunc(method+" "+path,api.generic)
 }`
	calls, partial, err := goHTTPCalls("routes.go", []byte(src))
	if err != nil || partial || len(calls) != 3 || calls[0].Handler.Symbol != "api.item" || calls[1].Method != "POST" || calls[1].Handler.Response != "*Response" || calls[2].Path != "" {
		t.Fatal(err, partial, calls)
	}
}

func TestHTTPGoConstConcatAndChiRoutes(t *testing.T) {
	src := `package example
const httpRegistryPath = "/api/graph/http"
func routes(r chi.Router, mux *http.ServeMux) {
	mux.HandleFunc("GET "+httpRegistryPath, handleGraph)
	r.Post("/api/rag/models/pull", handlePull)
	r.Get("/api/events", handleEvents)
	_ = repo.Head(ctx, branch)
}`
	calls, partial, err := goHTTPCalls("routes.go", []byte(src))
	if err != nil || partial {
		t.Fatalf("unexpected error=%v partial=%v", err, partial)
	}
	if len(calls) != 3 {
		t.Fatalf("got %d calls, want 3: %+v", len(calls), calls)
	}
	if calls[0].Method != "GET" || calls[0].Path != "/api/graph/http" {
		t.Fatalf("const concat route mismatch: %+v", calls[0])
	}
	if calls[1].Method != "POST" || calls[1].Path != "/api/rag/models/pull" || calls[1].Handler.Symbol != "handlePull" {
		t.Fatalf("chi POST route mismatch: %+v", calls[1])
	}
	if calls[2].Method != "GET" || calls[2].Path != "/api/events" {
		t.Fatalf("chi GET route mismatch: %+v", calls[2])
	}
}

func TestHTTPGoChiOnlyFilePassesEarlyFilter(t *testing.T) {
	src := `package example
func mount(r chi.Router) {
	r.Post("/api/rag/models/pull", pullHandler)
}`
	calls, partial, err := goHTTPCalls("chi_only.go", []byte(src))
	if err != nil || partial || len(calls) != 1 || calls[0].Method != "POST" || calls[0].Path != "/api/rag/models/pull" {
		t.Fatalf("got err=%v partial=%v calls=%+v", err, partial, calls)
	}
}

func TestHTTPCallsResolveDeskUrlAndConstBinding(t *testing.T) {
	src := `
async function authFlow(baseURL?: string) {
	const meUrl = resolveDeskUrl("/api/auth/me", baseURL);
	await fetch(meUrl, { method: "GET" });
	const sessionUrl = resolveDeskUrl("/api/auth/session", baseURL);
	await fetch(sessionUrl, { method: "POST" });
	await fetch(resolveDeskUrl("/api/auth/logout", baseURL), { method: "POST" });
	await deskFetch(` + "`/api/rag/read?${new URLSearchParams({ uri, max_bytes: String(100) })}`" + `);
}
`
	calls, partial, err := readHTTPCalls("auth-session.ts", []byte(src))
	if err != nil || partial {
		t.Fatalf("err=%v partial=%v", err, partial)
	}
	if len(calls) != 4 {
		t.Fatalf("got %d calls, want 4: %+v", len(calls), calls)
	}
	want := []struct{ method, path string }{
		{"GET", "/api/auth/me"},
		{"POST", "/api/auth/session"},
		{"POST", "/api/auth/logout"},
		{"GET", "/api/rag/read"},
	}
	for i, w := range want {
		if calls[i].Method != w.method || calls[i].Path != w.path {
			t.Errorf("call[%d] = %s %q, want %s %q", i, calls[i].Method, calls[i].Path, w.method, w.path)
		}
	}
}
