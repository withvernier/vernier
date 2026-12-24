package desk

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/orchestration/reports"
	"vernier/internal/gitcheck"
	"vernier/internal/projectid"
)

const (
	traceImportURL    = origin + "/api/trace/import"
	traceImportCanary = "private-session-input-7e290"
	traceImportTime   = "2026-07-08T00:15:00+01:00"
)

func TestTraceImportHTTPRejectsUnauthorizedAndForeignCheckout(t *testing.T) {
	app, repo := newTraceImportHTTPApp(t)
	foreign := filepath.Join(t.TempDir(), "clone")
	runTestGit(t, repo, "clone", "--quiet", repo, foreign)
	runTestGit(t, foreign, "remote", "set-url", "origin", "https://example.test/team/repo.git")
	if projectid.CanonicalRepoFullName(foreign) != projectid.CanonicalRepoFullName(repo) {
		t.Fatal("foreign checkout must have the same logical repository name")
	}
	app.repos["other"] = gitcheck.Repository{Key: "other", Path: foreign, Branch: "main"}
	h := app.Handler(testHost)
	operator := operatorCookieForHandler(h, testHost)
	episode := traceImportEpisodeJSON("codex", "", testCanonicalTrace)
	body := traceImportBody(traceImportRepoHash(t, repo), episode)

	for _, caller := range []struct {
		name   string
		header string
		value  string
	}{
		{name: "anonymous", header: "X-VRN-Actor", value: "operator"},
		{name: "agent", header: "X-VRN-Actor", value: "agent"},
		// This App generates credentials in memory for the fixture.
		{name: "connector", header: "Authorization", value: "Bearer " + app.ConnectorToken()},
	} {
		t.Run(caller.name, func(t *testing.T) {
			req := newTraceImportRequest(body, nil)
			req.Header.Set(caller.header, caller.value)
			assertTraceImportHTTPError(t, h, req, http.StatusForbidden, "")
		})
	}
	foreignHash := traceImportRepoHash(t, foreign)
	assertTraceImportHTTPError(t, h, newTraceImportRequest(traceImportBody(foreignHash, episode), operator),
		http.StatusConflict, "Repository identity does not match", foreign, foreignHash)

	ConfigureServer(app, ServerConfig{Mode: ModeRemote, PublicOrigin: origin})
	h = app.Handler(testHost)
	req := newTraceImportRequest(body, nil)
	req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	assertTraceImportHTTPError(t, h, req, http.StatusForbidden, "requires a verified local operator")
	assertRowInt(t, t.Context(), app.db, "SELECT count(*) FROM coordinator_journal WHERE kind = 'external_episode'", 0)
}

func TestTraceImportHTTPRedactsInvalidRequests(t *testing.T) {
	app, repo := newTraceImportHTTPApp(t)
	h := app.Handler(testHost)
	operator := operatorCookieForHandler(h, testHost)
	repoHash := traceImportRepoHash(t, repo)
	valid := traceImportEpisodeJSON("codex", "", testCanonicalTrace)
	sensitiveTrace := strings.TrimSuffix(testCanonicalTrace, "}") + fmt.Sprintf(`,"read_files":[%q]}`, traceImportCanary)
	oversizedTrace := fmt.Sprintf(`{"input":%q}`, strings.Repeat("界", 3000)+traceImportCanary)
	body := func(episode string) string { return traceImportBody(repoHash, valid, episode) }
	for _, tc := range []struct {
		name   string
		body   string
		status int
		detail string
	}{
		{"malformed", `{"episodes":["` + traceImportCanary, 400, "Invalid trace import request"},
		{"wrong field type", fmt.Sprintf(`{"repo_hash":[%q]}`, traceImportCanary), 400, "Invalid trace import request"},
		{"trailing data", body(valid) + fmt.Sprintf(`%q`, traceImportCanary), 400, "Invalid trace import request"},
		{"unknown scope", strings.TrimSuffix(body(valid), "}") + fmt.Sprintf(`,"project_id":%q}`, traceImportCanary), 400, "Invalid trace import request"},
		{"duplicate identity", strings.TrimSuffix(body(valid), "}") + fmt.Sprintf(`,"repo_hash":%q}`, traceImportCanary), 400, "Invalid trace import request"},
		{"forged provenance", body(strings.TrimSuffix(valid, "}") + fmt.Sprintf(`,"provenance":%q}`, traceImportCanary)), 400, "Invalid trace import request"},
		{"invalid date", body(strings.Replace(valid, traceImportTime, traceImportCanary, 1)), 400, "Invalid trace import request"},
		{"invalid source", body(traceImportEpisodeJSON(traceImportCanary, "", testCanonicalTrace)), 400, "Invalid episode source"},
		{"raw session ID", body(traceImportEpisodeJSON("codex", traceImportCanary, testCanonicalTrace)), 400, "Invalid episode session hash"},
		{"noncanonical encoding", body(traceImportEpisodeJSON("codex", "", strings.Replace(testCanonicalTrace, ":", ": ", 1))), 400, "Invalid canonical episode trace"},
		{"sensitive trace field", body(traceImportEpisodeJSON("codex", "", sensitiveTrace)), 400, "Invalid canonical episode trace"},
		{"oversized episode", body(traceImportEpisodeJSON("codex", "", oversizedTrace)), 413, "Episode trace exceeds"},
		{"oversized batch", traceImportBody(repoHash, strings.Repeat(valid+",", 12)+valid), 413, "episode count limit"},
		{"oversized body", body(valid) + strings.Repeat(" ", reports.MaxTraceImportBodyBytes) + traceImportCanary, 413, "too large"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := newTraceImportRequest(tc.body, operator)
			req.ContentLength = -1
			assertTraceImportHTTPError(t, h, req, tc.status, tc.detail)
		})
	}
	req := newTraceImportRequest(body(valid), operator)
	req.Header.Set("Content-Type", "text/plain")
	assertTraceImportHTTPError(t, h, req, http.StatusUnsupportedMediaType, "requires application/json")
	assertRowInt(t, t.Context(), app.db, "SELECT count(*) FROM coordinator_journal WHERE kind = 'external_episode'", 0)
}

func TestTraceImportHTTPPersistsCanonicalEpisodesAndDeduplicatesRetries(t *testing.T) {
	app, repo := newTraceImportHTTPApp(t)
	linked := filepath.Join(t.TempDir(), "linked")
	runTestGit(t, repo, "worktree", "add", "--detach", linked, "HEAD")
	repoHash := traceImportRepoHash(t, linked)
	h := app.Handler(testHost)
	operator := operatorCookieForHandler(h, testHost)
	sessionHash := strings.Repeat("a", 64)
	withSession := traceImportEpisodeJSON("codex", sessionHash, testCanonicalTrace)
	fallback := traceImportEpisodeJSON("claude", "", testCanonicalTrace)

	// Overlapping batches with different order both use the same storage keys.
	results := make(chan *httptest.ResponseRecorder, 2)
	for _, body := range []string{
		traceImportBody(repoHash, withSession, fallback),
		traceImportBody(repoHash, fallback, withSession),
	} {
		go func() { results <- sendTraceImportRequest(h, newTraceImportRequest(body, operator)) }()
	}
	var total reports.TraceImportResult
	for range 2 {
		result := readTraceImportResult(t, <-results)
		if result.Imported+result.Duplicates != 2 {
			t.Fatalf("batch returned %+v, want two resolved episodes", result)
		}
		total.Imported += result.Imported
		total.Duplicates += result.Duplicates
	}
	if want := (reports.TraceImportResult{Imported: 2, Duplicates: 2}); total != want {
		t.Fatalf("concurrent imports = %+v, want %+v", total, want)
	}
	retry := traceImportBody(repoHash, fallback, withSession, withSession)
	if got := readTraceImportResult(t, sendTraceImportRequest(h, newTraceImportRequest(retry, operator))); got != (reports.TraceImportResult{Duplicates: 3}) {
		t.Fatalf("retry returned %+v, want three duplicates", got)
	}

	args := traceImportParams(app.identity.ProjectID)
	args.Source = "claude"
	assertStoredTraceImport(t, app.db, args)
	assertTraceImportCount(t, app.db, `
		SELECT count(*) FROM coordinator_journal
		WHERE kind = 'external_episode' AND import_project_id = $1 AND import_source = 'codex'
			AND import_provenance = 'untrusted' AND import_observed_at = $2
			AND import_trace::text = $3 AND import_dedup_key = $4 AND NOT pinned`,
		args.DeskProjectID, args.ObservedAt, args.CanonicalTrace, "session:"+sessionHash)
	assertRowInt(t, t.Context(), app.db, "SELECT count(*) FROM coordinator_journal WHERE kind = 'external_episode'", 2)
}

func TestTraceImportHTTPOpenAPIUsesTypedBatch(t *testing.T) {
	app := &App{}
	t.Cleanup(app.Close)
	h := app.Handler(testHost)
	req := httptest.NewRequest(http.MethodGet, origin+"/api/openapi.json", nil)
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, h, testHost)
	rec := sendTraceImportRequest(h, req)
	var spec struct {
		Paths map[string]struct {
			Post struct {
				OperationID string
				RequestBody struct {
					Required bool
					Content  map[string]struct {
						Schema struct {
							Ref string `json:"$ref"`
						}
					}
				}
			}
		}
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &spec) != nil {
		t.Fatalf("could not load OpenAPI, HTTP %d", rec.Code)
	}
	op := spec.Paths["/api/trace/import"].Post
	if op.OperationID != "import-trace" || !op.RequestBody.Required ||
		op.RequestBody.Content["application/json"].Schema.Ref != "#/components/schemas/TraceImportRequest" {
		t.Fatalf("unexpected trace import OpenAPI operation: %+v", op)
	}
}

func newTraceImportHTTPApp(t *testing.T) (*App, string) {
	t.Helper()
	repo := t.TempDir()
	runTestGit(t, repo, "init", "-b", "main", "--template=")
	runTestGit(t, repo, "remote", "add", "origin", "https://example.test/team/repo.git")
	runTestGit(t, repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test",
		"commit", "--allow-empty", "-m", "baseline")
	app := &App{
		db:      newTraceImportTestDB(t),
		project: "repo",
		repos:   map[string]gitcheck.Repository{"repo": {Key: "repo", Path: repo, Branch: "main"}},
	}
	t.Cleanup(app.Close)
	if _, err := migrationsFor(app).migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	bindTraceImportTestProject(t, app)
	return app, repo
}

func traceImportRepoHash(t *testing.T, path string) string {
	t.Helper()
	root, ok := projectid.Resolve(path)
	if !ok {
		t.Fatal("test checkout could not be resolved")
	}
	return projectid.Hash(root)
}

func traceImportBody(hash string, episodes ...string) string {
	return fmt.Sprintf(`{"repo_hash":%q,"episodes":[%s]}`, hash, strings.Join(episodes, ","))
}

func traceImportEpisodeJSON(source, hash, trace string) string {
	return fmt.Sprintf(`{"source":%q,"session_id_hash":%q,"observed_at":%q,"trace":%s}`, source, hash, traceImportTime, trace)
}

func newTraceImportRequest(body string, cookie *http.Cookie) *http.Request {
	req := httptest.NewRequest(http.MethodPost, traceImportURL, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return req
}

func sendTraceImportRequest(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func assertTraceImportHTTPError(t *testing.T, h http.Handler, req *http.Request, status int, detail string, hidden ...string) {
	t.Helper()
	rec := sendTraceImportRequest(h, req)
	body := rec.Body.String()
	if rec.Code != status || len(body) > 512 || !strings.Contains(body, detail) {
		t.Fatalf("unexpected import error, HTTP %d, response size %d, want HTTP %d and %q", rec.Code, len(body), status, detail)
	}
	for _, value := range append(hidden, traceImportCanary) {
		if strings.Contains(body, value) {
			t.Fatal("trace import error exposed submitted data")
		}
	}
}

func readTraceImportResult(t *testing.T, rec *httptest.ResponseRecorder) reports.TraceImportResult {
	t.Helper()
	var result reports.TraceImportResult
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &result) != nil {
		t.Fatalf("unexpected import result, HTTP %d", rec.Code)
	}
	return result
}
