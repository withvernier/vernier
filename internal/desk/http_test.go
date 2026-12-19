package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
	"vernier/internal/desk/events"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/go-cmp/cmp"
	"github.com/jackc/pgx/v5"
)

const testHost = "127.0.0.1:19876"
const origin = "http://" + testHost

func TestLocalAPIHeaders(t *testing.T) {
	h := (&App{}).Handler(testHost)
	for _, test := range []struct {
		method, path, host, header, source, site string
	}{
		{"GET", "/api/state", testHost, "", "", ""},
		{"GET", "/api/state", testHost, "1", "", "cross-site"},
		{"GET", "/api/state", "example.invalid", "1", "", ""},
		{"GET", "/api/openapi.json", testHost, "", "", ""},
		{"GET", "/api/openapi.json", testHost, "1", "", "cross-site"},
		{"GET", "/api/openapi.json", "example.invalid", "1", "", ""},
		{"POST", "/api/action", testHost, "1", "", ""},
		{"POST", "/api/action", testHost, "1", "https://example.invalid", ""},
		{"POST", "/api/find", testHost, "", origin, ""},
		{"POST", "/mcp", testHost, "", "", "cross-site"},
		{"POST", "/mcp", "example.invalid", "", "", ""},
		{"POST", "/mcp", testHost, "", "https://example.invalid", ""},
		{"POST", "/mcp", testHost, "", "http://127.0.0.1:9999", ""},
		{"GET", "/api/events", testHost, "", "", ""},
		{"GET", "/api/events", testHost, "", "", "none"},
		{"GET", "/api/events", testHost, "1", "", "cross-site"},
		{"GET", "/api/events", testHost, "1", "", "same-site"},
		{"GET", "/api/events", testHost, "", "https://example.invalid", "same-origin"},
		{"GET", "/api/events", testHost, "1", "http://127.0.0.1:9999", ""},
		{"GET", "/api/events", "example.invalid", "1", "", ""},
		{"GET", "/api/events", "example.invalid", "", "", "same-origin"},
	} {
		req := httptest.NewRequest(test.method, origin+test.path, nil)
		req.Host = test.host
		req.Header.Set("X-VRN-Desk", test.header)
		req.Header.Set("Origin", test.source)
		req.Header.Set("Sec-Fetch-Site", test.site)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%+v: got %d, want forbidden", test, rec.Code)
		}
	}

	// /mcp rejects cross-site/foreign requests with 403 BEFORE parsing JSON-RPC body,
	// while allowing direct local MCP clients without X-VRN-Desk.
	badBody := `{not-valid-json`
	reqCross := httptest.NewRequest(http.MethodPost, origin+"/mcp", bytes.NewBufferString(badBody))
	reqCross.Host = testHost
	reqCross.Header.Set("Sec-Fetch-Site", "cross-site")
	recCross := httptest.NewRecorder()
	h.ServeHTTP(recCross, reqCross)
	if recCross.Code != http.StatusForbidden {
		t.Fatalf("cross-site /mcp got %d, want 403 before JSON decode", recCross.Code)
	}

	for _, orig := range []string{"", origin} {
		reqOK := httptest.NewRequest(http.MethodPost, origin+"/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		reqOK.Host = testHost
		if orig != "" {
			reqOK.Header.Set("Origin", orig)
		}
		recOK := httptest.NewRecorder()
		h.ServeHTTP(recOK, reqOK)
		if recOK.Code != http.StatusOK {
			t.Fatalf("local /mcp (origin=%q) got %d: %s", orig, recOK.Code, recOK.Body.String())
		}
	}

	// /mcp rejects bodies > 128 KiB with 413 before invoking the MCP SDK handler.
	reqBig := httptest.NewRequest(http.MethodPost, origin+"/mcp", bytes.NewBuffer(bytes.Repeat([]byte("a"), (128<<10)+1)))
	reqBig.Host = testHost
	recBig := httptest.NewRecorder()
	h.ServeHTTP(recBig, reqBig)
	if recBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized /mcp got %d, want 413", recBig.Code)
	}

	// /api/events allows X-VRN-Desk: 1 (CLI) and Sec-Fetch-Site: same-origin (browser EventSource),
	// returning text/event-stream instead of application/json.
	assertAPISSEAllowlistAndOperatorSession(t)
}

func TestDeskPostgres(t *testing.T) {
	requireDeskPostgres(t)
	if _, err := exec.LookPath("pg_config"); err != nil {
		t.Skip("pg_config unavailable")
	}
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	root, err := os.MkdirTemp("/tmp", "ctx-next-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("HOME", root)
	start := func() *App {
		a, err := Open(t.Context(), root, "", "main")
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := start()
	defer func() {
		if a != nil {
			a.Close()
		}
	}()
	c := client{handler: a.Handler(testHost)}
	c.read(t)
	if c.Rev != 1 || len(c.Tasks) != 4 || len(c.Sources) != 2 || len(c.Letters) != 2 {
		t.Fatalf("unexpected seed %+v", c.snapshot)
	}
	t.Run("mail and proposal", func(t *testing.T) {
		before := c.Rev
		id := c.post(t, Command{Action: "receive", Title: "ctx-102", Body: "Check VRN-102", Private: true}, 200)
		if id != c.task(t, 102).ID || !c.Letters[0].Private || c.Letters[0].Status != "linked" {
			t.Fatal("unique reference did not preserve the private link")
		}
		c.post(t, Command{Action: "receive", Title: "VRN-102", Body: "and VRN-103"}, 200)
		message := c.Letters[0]
		if message.Status != "pending" || message.Task != "" {
			t.Fatal("ambiguous request linked automatically")
		}
		c.post(t, Command{Action: "take", ID: message.ID, Rev: before}, 409)
		group := c.task(t, 101).ID
		task := c.post(t, Command{Action: "take", ID: message.ID, Parent: group}, 200)
		created := c.Tasks[len(c.Tasks)-1]
		if task == "" || created.ID != task || created.Parent != group || created.State != "needs_plan" || c.Letters[0].Task != task {
			t.Fatalf("unexpected new task %+v", created)
		}
		c.post(t, Command{Action: "take", ID: message.ID}, 409)
	})
	a = assertDeskReplyMigrationAndLateThreadBinding(t, &c, a, start)
	assertDeskSelectiveApprovalAndExactGitProof(t, &c, a)
	before := c.snapshot
	a.Close()
	a = nil
	a = start()
	c.handler = a.Handler(testHost)
	c.read(t)
	if diff := cmp.Diff(before, c.snapshot); diff != "" {
		t.Fatalf("state after restart (-want +got):\n%s", diff)
	}
}

func assertDeskSelectiveApprovalAndExactGitProof(t *testing.T, c *client, a *App) {
	t.Helper()
	t.Run("selective approval", func(t *testing.T) {
		excel := func() card { return c.task(t, 102) }
		x := excel()
		if x.State != "plan_review" || len(x.Parts) != 2 || x.Plan != 1 {
			t.Fatal("missing initial plan")
		}
		submit := func(part, body string) Command { return Command{Action: "submit", Task: x.ID, Part: part, Body: body} }
		c.post(t, submit("R1", "before approval"), 409)
		c.post(t, Command{Action: "approve", ID: x.Request}, 200)
		c.post(t, Command{Action: "approve", ID: x.Request}, 409)
		c.post(t, submit("R1", "two sheets"), 200)
		first := excel().Parts[0].Request
		c.post(t, Command{Action: "approve", ID: first}, 200)
		c.post(t, submit("R2", "rounded"), 200)
		second := excel().Parts[1].Request
		c.post(t, Command{Action: "return", ID: second}, 400)
		c.post(t, Command{Action: "return", ID: second, Body: "preserve precision"}, 200)
		parts := excel().Parts
		if parts[0].State != "accepted" || parts[1].State != "returned" || parts[1].Reason != "preserve precision" {
			t.Fatalf("incorrect independent decisions %+v", parts)
		}
		c.post(t, submit("R2", "exact totals"), 200)
		c.post(t, Command{Action: "approve", ID: second}, 409)
		c.post(t, Command{Action: "approve", ID: excel().Parts[1].Request}, 200)
		if excel().State != "evidence_complete" {
			t.Fatal("report should be complete")
		}
		c.post(t, Command{Action: "note", Title: "Контракт экспорта", Body: "Precision now 4 places"}, 200)
		source := c.Sources[0]
		if source.Revision != "2" || source.ID == parts[1].Source || excel().State != "evidence_complete" || excel().Parts[1].Source != parts[1].Source {
			t.Fatal("publication changed a pinned source")
		}
		rows := []Criteria{{Text: parts[0].Text, Source: parts[0].Source}, {Text: parts[1].Text, Source: source.ID}}
		c.post(t, Command{Action: "plan", Task: x.ID, Rows: rows}, 200)
		if excel().State != "plan_review" || excel().Plan != 2 {
			t.Fatal("changed source needs a plan decision")
		}
		c.post(t, Command{Action: "approve", ID: excel().Request}, 200)
		y := excel()
		if y.State != "results_due" || y.Parts[0].State != "accepted" || y.Parts[0].Request != first || y.Parts[1].State != "stale" || y.Parts[1].Version != 2 || y.Parts[1].PreviousSource != parts[1].Source {
			t.Fatalf("incorrect selective review %+v", y)
		}
		rows[0].Text = "Include an overview sheet"
		c.post(t, Command{Action: "plan", Task: x.ID, Rows: rows}, 200)
		z := excel()
		if z.Plan != 3 || z.Parts[0].Previous != y.Parts[0].Text || z.Parts[0].Text != rows[0].Text {
			t.Fatalf("missing R1 change since plan 2: %+v", z.Parts)
		}
		if z.Parts[1].PreviousSource != source.ID || z.Parts[1].Previous != rows[1].Text || z.Parts[1].Version != y.Parts[1].Version {
			t.Fatalf("R2 must compare against plan 2, not plan 1: %+v", z.Parts[1])
		}
	})
	t.Run("exact git inclusion", func(t *testing.T) {
		csv := func() card { return c.task(t, 103) }
		repo := a.repos["demo"]
		head, err := repo.Head(t.Context(), "main")
		if err != nil {
			t.Fatal(err)
		}
		verify := Command{Action: "verify", Task: csv().ID}
		c.post(t, verify, 400)
		c.post(t, Command{Action: "approve", ID: csv().Parts[0].Request}, 200)
		if csv().State != "merge_due" {
			t.Fatal("missing merge gate")
		}
		c.post(t, verify, 400)
		c.post(t, Command{Action: "submit", Task: csv().ID, Part: "R1", SHA: head, Body: "existing baseline"}, 200)
		c.post(t, Command{Action: "approve", ID: csv().Parts[0].Request}, 200)
		c.post(t, verify, 200)
		if csv().State != "evidence_complete" || csv().History[0].Proof != head {
			t.Fatal("missing proof for existing commit")
		}
		if after, err := repo.Head(t.Context(), "main"); err != nil || after != head {
			t.Fatal("Git head changed")
		}
	})
}

func TestWorkingProject(t *testing.T) {
	requireDeskPostgres(t)
	if _, err := exec.LookPath("pg_config"); err != nil {
		t.Skip("pg_config unavailable")
	}
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	root, err := os.MkdirTemp("/tmp", "ctx-next-live-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	repo := t.TempDir()
	if err := exec.Command("git", "-C", repo, "init", "-b", "main", "--template=").Run(); err != nil {
		t.Fatal(err)
	}
	start := func() *App {
		a, err := OpenProject(t.Context(), root, repo, "main")
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := start()
	func() {
		defer a.Close()
		c := client{handler: a.Handler(testHost)}
		c.read(t)
		if len(c.Tasks)+len(c.Letters)+len(c.Sources) > 0 || len(a.repos) != 1 || a.project == "" {
			t.Fatal("mixed workspace")
		}
		c.post(t, Command{Action: "create", Repo: a.project, Title: "One task"}, 200)
		if c.Tasks[0].State != "needs_plan" {
			t.Fatal("unexpected approval")
		}
	}()
	a = start()
	defer a.Close()
	c := client{handler: a.Handler(testHost)}
	c.read(t)
	if len(c.Tasks) != 1 || c.task(t, 101).State != "needs_plan" {
		t.Fatal("project not restored")
	}

	if err := os.MkdirAll(repo+"/output/pdf", 0700); err != nil {
		t.Fatal(err)
	}
	path := repo + "/output/pdf/plan.pdf"
	write := func(contents string) {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("%PDF-1.7 old")
	cmd := Command{Action: "plan", Task: c.Tasks[0].ID, Rows: []Criteria{{Text: "target"}}, Spec: "## Scope", PDF: []string{"../plan.pdf"}}
	c.post(t, cmd, 400)
	cmd.PDF = []string{"plan.pdf"}
	c.post(t, cmd, 200)
	original := c.Tasks[0].Request
	c.post(t, cmd, 400)
	cmd.Replace = true
	write("%PDF-1.7 new")
	c.post(t, cmd, 200)
	newest := c.Tasks[0].Request
	if newest == original {
		t.Fatal("request reused")
	}
	var distinct int
	if e := a.db.QueryRow(t.Context(), "select count(distinct artifact_ref) from review_request").Scan(&distinct); e != nil || distinct != 2 {
		t.Fatal("attachments missing from digest", e)
	}
	c.post(t, Command{Action: "approve", ID: original}, 409)
	for _, test := range []struct {
		id         int64
		site, body string
		status     int
	}{{original, "same-origin", "%PDF-1.7 old", 200}, {newest, "none", "%PDF-1.7 new", 200}, {original, "cross-site", "", 403}} {
		req := httptest.NewRequest("GET", fmt.Sprintf("%s/files/%d/plan.pdf", origin, test.id), nil)
		req.Header.Set("Sec-Fetch-Site", test.site)
		if c.cookie != nil {
			req.AddCookie(c.cookie)
		}
		res := httptest.NewRecorder()
		c.handler.ServeHTTP(res, req)
		if res.Code != test.status || (test.status == 200 && (res.Body.String() != test.body || res.Header().Get("Content-Type") != "application/pdf")) {
			t.Fatal("PDF version or access", res.Code)
		}
	}
	c.post(t, Command{Action: "receive", Title: "question", Body: "Check this\n> VRN-101"}, 200)
	if c.Letters[0].Task != "" {
		t.Fatal("quoted reference linked to a task")
	}
}

func TestOpenAPI31AndNonJSONRoutes(t *testing.T) {
	h := (&App{project: "demo"}).Handler(testHost)

	// GET /api/openapi.json with local headers returns OpenAPI 3.1 covering all 11 JSON /api/* routes.
	req := httptest.NewRequest(http.MethodGet, origin+"/api/openapi.json", nil)
	req.Host = testHost
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, h, testHost)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/openapi.json HTTP %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		rec.Header().Get("Referrer-Policy") != "no-referrer" ||
		!strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatalf("missing security headers on /api/openapi.json: %v", rec.Header())
	}

	var spec struct {
		OpenAPI string                     `json:"openapi"`
		Paths   map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &spec); err != nil {
		t.Fatalf("decode openapi.json: %v", err)
	}
	if !strings.HasPrefix(spec.OpenAPI, "3.1.") {
		t.Fatalf("expected OpenAPI 3.1.x, got %q", spec.OpenAPI)
	}

	wantPaths := []string{
		"/api/revision", "/api/state", "/api/action", "/api/find", "/api/search",
		"/api/knowledge", "/api/plan-diff/{id}", "/api/git/{sha}", "/api/git/merge",
		"/api/check-write", "/api/check-outcome",
	}
	for _, p := range wantPaths {
		if _, ok := spec.Paths[p]; !ok {
			t.Errorf("openapi.json missing expected path %q", p)
		}
	}
	for _, forbidden := range []string{"/", "/files/{id}/{name}", "/mcp"} {
		if _, ok := spec.Paths[forbidden]; ok {
			t.Errorf("openapi.json must not expose non-JSON path %q", forbidden)
		}
	}

	// Non-JSON UI routes serve HTML and JS directly via Chi without Huma JSON wrapping.
	reqUI := httptest.NewRequest(http.MethodGet, origin+"/", nil)
	reqUI.Host = testHost
	recUI := httptest.NewRecorder()
	h.ServeHTTP(recUI, reqUI)
	if recUI.Code != http.StatusOK || !strings.Contains(recUI.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("GET / = HTTP %d Content-Type=%q", recUI.Code, recUI.Header().Get("Content-Type"))
	}

	reqJS := httptest.NewRequest(http.MethodGet, origin+"/app.js", nil)
	reqJS.Host = testHost
	recJS := httptest.NewRecorder()
	h.ServeHTTP(recJS, reqJS)
	if _, hasBuiltUI := embeddedUIFS(assets); hasBuiltUI {
		if recJS.Code != http.StatusOK || !strings.Contains(recJS.Header().Get("Content-Type"), "javascript") {
			t.Fatalf("GET /app.js = HTTP %d Content-Type=%q", recJS.Code, recJS.Header().Get("Content-Type"))
		}
	} else if recJS.Code != http.StatusNotFound || strings.Contains(recJS.Header().Get("Content-Type"), "json") {
		t.Fatalf("GET /app.js (missing dist fallback) = HTTP %d Content-Type=%q", recJS.Code, recJS.Header().Get("Content-Type"))
	}

	// Huma /docs must be disabled so no external CDN resources are served.
	reqDocs := httptest.NewRequest(http.MethodGet, origin+"/docs", nil)
	reqDocs.Host = testHost
	recDocs := httptest.NewRecorder()
	h.ServeHTTP(recDocs, reqDocs)
	if recDocs.Code != http.StatusNotFound {
		t.Fatalf("GET /docs = HTTP %d, want 404 (disabled external CDN docs)", recDocs.Code)
	}
}

func TestStrictUnknownFieldsAndErrorMapping(t *testing.T) {
	app := &App{project: "demo"}
	h := app.Handler(testHost)
	for _, tc := range [][2]string{{"application/json", ""}, {"application/json", "none"}, {"application/json", "cross-site"}, {"text/plain", "same-origin"}} {
		req := httptest.NewRequest(http.MethodPost, origin+"/api/git/merge-batch", strings.NewReader(`{}`))
		req.Host, req.Header = testHost, http.Header{"Authorization": {"Bearer " + app.OperatorToken()}, "Content-Type": {tc[0]}, "Sec-Fetch-Site": {tc[1]}}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("/api/git/merge-batch %v: got %d, want 403", tc, rec.Code)
		}
	}

	// Unknown field on POST /api/git/merge must be rejected (400 or 422 problem+json).
	reqMerge := httptest.NewRequest(http.MethodPost, origin+"/api/git/merge", strings.NewReader(`{"rev":1,"repo":"demo","source":"feat/x","target":"main","sha":"abc","targetHead":"def","confirm_l4":true,"unexpected":1}`))
	reqMerge.Host = testHost
	reqMerge.Header.Set("X-VRN-Desk", "1")
	reqMerge.Header.Set("Origin", origin)
	reqMerge.Header.Set("Content-Type", "application/json")
	reqMerge.Header.Set("Sec-Fetch-Site", "same-origin")
	attachOperatorSession(reqMerge, h, testHost)
	recMerge := httptest.NewRecorder()
	h.ServeHTTP(recMerge, reqMerge)
	if (recMerge.Code != http.StatusBadRequest && recMerge.Code != http.StatusUnprocessableEntity) ||
		!strings.Contains(recMerge.Header().Get("Content-Type"), "application/problem+json") {
		t.Fatalf("unknown field on /api/git/merge = HTTP %d ct=%q body=%s", recMerge.Code, recMerge.Header().Get("Content-Type"), recMerge.Body.String())
	}

	// Unknown field on POST /api/check-write must be rejected (400 or 422 problem+json).
	reqWrite := httptest.NewRequest(http.MethodPost, origin+"/api/check-write", strings.NewReader(`{"rev":1,"run":1,"plan":1,"task":"t","part":"R1","repo":"demo","paths":["a.go"],"unknown_extra":true}`))
	reqWrite.Host = testHost
	reqWrite.Header.Set("X-VRN-Desk", "1")
	reqWrite.Header.Set("Origin", origin)
	reqWrite.Header.Set("Content-Type", "application/json")
	attachOperatorSession(reqWrite, h, testHost)
	recWrite := httptest.NewRecorder()
	h.ServeHTTP(recWrite, reqWrite)
	if (recWrite.Code != http.StatusBadRequest && recWrite.Code != http.StatusUnprocessableEntity) ||
		!strings.Contains(recWrite.Header().Get("Content-Type"), "application/problem+json") {
		t.Fatalf("unknown field on /api/check-write = HTTP %d ct=%q body=%s", recWrite.Code, recWrite.Header().Get("Content-Type"), recWrite.Body.String())
	}

	// Unified error mapping: 400 / 403 / 409 / 422 / 500 without leaking internal error details on 500.
	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantDetail string
		forbidSub  string
	}{
		{"problem -> 400", problem("Проверьте поля."), http.StatusBadRequest, "Проверьте поля.", ""},
		{"taint -> 403", ErrTaintBlocked, http.StatusForbidden, ErrTaintBlocked.Error(), ""},
		{"stale -> 409", stale, http.StatusConflict, stale.Error(), ""},
		{"pgx.ErrNoRows -> 409", pgx.ErrNoRows, http.StatusConflict, stale.Error(), ""},
		{"missingConfirmation -> 422", missingConfirmation, http.StatusUnprocessableEntity, missingConfirmation.Error(), ""},
		{"internal -> 500 sanitized", errors.New("pq: secret /var/lib/pg/internal detail"), http.StatusInternalServerError, internalAPIErrorMessage, "secret"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mapped := mapAPIError(tc.err)
			var se huma.StatusError
			if !errors.As(mapped, &se) {
				t.Fatalf("expected huma.StatusError, got %T (%v)", mapped, mapped)
			}
			if se.GetStatus() != tc.wantStatus {
				t.Fatalf("status=%d, want %d", se.GetStatus(), tc.wantStatus)
			}
			raw, err := json.Marshal(mapped)
			if err != nil {
				t.Fatal(err)
			}
			var body struct {
				Status int    `json:"status"`
				Detail string `json:"detail"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Fatal(err)
			}
			if body.Status != tc.wantStatus || body.Detail != tc.wantDetail {
				t.Fatalf("problem body=%s, want status=%d detail=%q", raw, tc.wantStatus, tc.wantDetail)
			}
			if tc.forbidSub != "" && strings.Contains(string(raw), tc.forbidSub) {
				t.Fatalf("500 response leaked internal detail %q in %s", tc.forbidSub, raw)
			}
		})
	}
}

func assertAPISSEAllowlistAndOperatorSession(t *testing.T) {
	t.Helper()
	sseApp := &App{stream: events.WithBroker(events.NewEventBroker(time.Hour))}
	var sseSrv *httptest.Server
	sseSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sseApp.Handler(strings.TrimPrefix(sseSrv.URL, "http://")).ServeHTTP(w, r)
	}))
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = sseApp.ShutdownEvents(shutCtx)
		sseSrv.Close()
	}()
	// Obtain browser operator session cookie via GET / just like a real browser.
	rootRes, err := sseSrv.Client().Get(sseSrv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	var opCookie *http.Cookie
	for _, ck := range rootRes.Cookies() {
		if ck.Name == operatorSessionCookieName {
			opCookie = ck
		}
	}
	_ = rootRes.Body.Close()
	if opCookie == nil {
		t.Fatalf("GET / did not issue %s cookie", operatorSessionCookieName)
	}

	for _, tc := range []struct {
		name   string
		header string
		actor  string
		site   string
		orig   string
		cookie *http.Cookie
		bearer string
	}{
		{"cli_agent", "1", "agent", "", sseSrv.URL, nil, ""},
		{"cli_operator_token", "1", "", "", sseSrv.URL, nil, sseApp.OperatorToken()},
		{"browser_same_origin", "", "", "same-origin", "", opCookie, ""},
	} {
		t.Run("events_"+tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, sseSrv.URL+"/api/events", nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.header != "" {
				req.Header.Set("X-VRN-Desk", tc.header)
			}
			if tc.actor != "" {
				req.Header.Set("X-VRN-Actor", tc.actor)
			}
			if tc.site != "" {
				req.Header.Set("Sec-Fetch-Site", tc.site)
			}
			if tc.orig != "" {
				req.Header.Set("Origin", tc.orig)
			}
			if tc.cookie != nil {
				req.AddCookie(tc.cookie)
			}
			if tc.bearer != "" {
				req.Header.Set("Authorization", "Bearer "+tc.bearer)
			}
			res, err := sseSrv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Fatalf("%s: got HTTP %d, want 200", tc.name, res.StatusCode)
			}
			if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
				t.Fatalf("%s: Content-Type=%q, want text/event-stream", tc.name, ct)
			}
		})
	}
}
