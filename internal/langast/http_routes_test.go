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
