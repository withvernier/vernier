package openspec

import (
	"encoding/json"
	"fmt"
	"testing"

	"vernier/internal/langast"
)

func TestHTTPRegistry(t *testing.T) {
	dir := t.TempDir()
	writeTestFiles(t, dir, map[string]string{
		"api/routes.ts": `const app=Fastify()
 async function count():Promise<Count>{return query()}
 app.get("/items/:id",count)
 app.post("/items",create)
 app.get("/items/all",list)
 app.get(path(),other)
 function nested(app: Other){ app.get("/not-fastify",foo) }
 function more(s: FastifyInstance){s.get("/ping",health)}
 `,
		"web/client.ts": `function count(){ return axios.get<Count>("/items/24") }
 fetch("/items/all")
 fetch("/items/24",{method:"HEAD"})
 fetch("/only-client")
 fetch(dynamicPath)
 `,
		"api/routes.test.ts": `test("count works",()=>fastify.inject({method:"GET",url:"/items/2"}))`,
		DefaultHTTPSnapshot: `[
  {"method":"HEAD","path":"/items/:id","autoHead":true},
  {"method":"GET","path":"/items/{id}"},
  {"method":"HEAD","path":"/items/all"},
  {"method":"GET","path":"/missing"}
  ]`,
		"openspec/architecture.yaml": `system: {id: demo, name: Demo}
containers: [{id: app, name: App}]
components:
 - {id: api, name: API, container: app, code: [api], capabilities: [count]}
 - {id: ui, name: UI, container: app, code: [web], capabilities: [count]}
traces:
 - {component: api, file: api/routes.ts, symbol: count, test: "api/routes.test.ts#count works"}
`,
		"openspec/specs/count/spec.md": `# Count
## Requirements
### Requirement: Count
The API SHALL return a count.
#### Scenario: Item count
- **WHEN** an item exists
- **THEN** return the count
- Test: api/routes.test.ts#count works
`,
	})
	reg, err := BuildHTTPRegistry(t.Context(), dir, "")
	if err != nil {
		t.Fatal(err)
	}
	routes := map[string]*HTTPRoute{}
	for _, r := range reg.Routes {
		routes[r.Method+" "+r.Path] = r
	}
	if len(routes) != 7 || len(reg.Dynamic) != 2 || routes["GET /ping"] == nil {
		t.Fatalf("%v %+v", routes, reg.Dynamic)
	}
	r := routes["GET /items/:id"]
	if r.Status != "matched" || len(r.Snapshot) != 2 || len(r.Clients) != 2 || len(r.Tests) != 2 || len(r.Scenarios) != 1 {
		t.Fatalf("route %+v, warnings %v", r, reg.Warnings)
	}
	if r.Registrations[0].Handler.Response != "Promise<Count>" || r.Registrations[0].Handler.File != "api/routes.ts" || r.Clients[0].Components[0] != "ui" || r.Scenarios[0].Symbol != "Item count" {
		t.Fatal(r)
	}
	if routes["HEAD /items/all"].Status != "snapshot_only" || routes["GET /items/all"].Consumer != "observed" || routes["POST /items"].Status != "code_only" || routes["GET /missing"].Consumer != "unknown" || routes["GET /only-client"].Status != "client_only" {
		t.Fatal(routes)
	}
	if langast.HTTPMatch("/asset/:file.json", "/asset/file") >= 0 {
		t.Fatal("partial parameter treated as whole segment")
	}
}
func TestHTTPRegistryInvalidSnapshot(t *testing.T) {
	dir := t.TempDir()
	for _, raw := range []string{"null", "{}", `[{"method":"GET","path":"/","autoHead":true}]`} {
		writeTestFiles(t, dir, map[string]string{DefaultHTTPSnapshot: raw})
		if _, err := BuildHTTPRegistry(t.Context(), dir, ""); err == nil {
			t.Fatal(raw)
		}
	}
}

func TestHTTPRegistrySnapshotScaleAndHead(t *testing.T) {
	dir := t.TempDir()
	var rows []HTTPRegistration
	for i := range 356 {
		path := fmt.Sprintf("/items/%d", i)
		rows = append(rows, HTTPRegistration{Method: "GET", Path: path})
		if i < 163 {
			rows = append(rows, HTTPRegistration{Method: "HEAD", Path: path, AutoHead: i != 0})
		}
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFiles(t, dir, map[string]string{DefaultHTTPSnapshot: string(raw), "client.ts": `fetch("/items/0",{method:"HEAD"}); fetch("/items/1",{method:"HEAD"})`})
	reg, err := BuildHTTPRegistry(t.Context(), dir, "")
	if err != nil || len(reg.Routes) != 357 {
		t.Fatal(err, len(reg.Routes))
	}
	total, matched := 0, 0
	for _, r := range reg.Routes {
		total += len(r.Snapshot)
		if len(r.Clients) > 0 {
			matched++
			if !(r.Method == "HEAD" && r.Path == "/items/0" || r.Method == "GET" && r.Path == "/items/1") {
				t.Fatal(r)
			}
		}
	}
	if total != 519 || matched != 2 {
		t.Fatal(total, matched)
	}
}

func TestHTTPRegistrySkipsSyntheticTestRoutesAndNoiseDynamicCalls(t *testing.T) {
	dir := t.TempDir()
	writeTestFiles(t, dir, map[string]string{
		"internal/desk/routes.go": `package desk
func register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/items", handleItems)
}
`,
		"web/test/remote-auth-capabilities.test.ts": `test("synthetic admin probe", async () => {
	await deskFetch("/api/admin/action")
	await deskFetch("/api/items")
	await fetch(dynamicUrl)
})
`,
		"web/public/sw.js": `self.addEventListener("fetch", (event) => {
	event.respondWith(fetch(event.request))
})
`,
	})
	reg, err := BuildHTTPRegistry(t.Context(), dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Dynamic) != 0 {
		t.Fatalf("expected no dynamic calls from test files or sw.js, got %+v", reg.Dynamic)
	}
	if len(reg.Routes) != 1 {
		t.Fatalf("expected only registered server route, got %+v", reg.Routes)
	}
	r := reg.Routes[0]
	if r.Method != "GET" || r.Path != "/api/items" || r.Status == "client_only" {
		t.Fatalf("unexpected route %+v", r)
	}
	if len(r.Tests) != 1 || r.Tests[0].File != "web/test/remote-auth-capabilities.test.ts" {
		t.Fatalf("expected test call attached to real server route, got %+v", r.Tests)
	}
}
