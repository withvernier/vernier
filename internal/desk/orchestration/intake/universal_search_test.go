package intake_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"vernier/internal/desk/deskkit"

	"vernier/internal/desk/knowledge"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
)

func postUniversalSearch(t *testing.T, h http.Handler, body string) (int, UniversalSearchResponse) {
	t.Helper()
	code, raw := postSearchAPI(t, h, "/api/search/universal", body)
	var resp UniversalSearchResponse
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("unmarshal universal search response (HTTP %d): %v; raw=%s", code, err, raw)
	}
	return code, resp
}

func TestUniversalSearchOperatorOnly(t *testing.T) {
	repo, _ := seedSearchGitRepo(t)
	app := &App{project: repo.Key, repos: map[string]gitcheck.Repository{repo.Key: repo}}
	h := app.Handler(testHost)

	t.Run("agent principal is rejected with 403", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, origin+"/api/search/universal", strings.NewReader(`{"query":"ADR-0004"}`))
		req.Host = testHost
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("X-VRN-Actor", "agent")
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("agent /api/search/universal got HTTP %d, want 403: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("unauthenticated caller is rejected with 403", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, origin+"/api/search/universal", strings.NewReader(`{"query":"ADR-0004"}`))
		req.Host = testHost
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("unauthenticated /api/search/universal got HTTP %d, want 403: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("operator session and bearer token receive 200", func(t *testing.T) {
		code, resp := postUniversalSearch(t, h, `{"query":"ADR-0004"}`)
		if code != http.StatusOK || resp.Status != rag.StatusOK || len(resp.Hits) == 0 {
			t.Fatalf("operator session got HTTP %d resp=%+v", code, resp)
		}

		req := httptest.NewRequest(http.MethodPost, origin+"/api/search/universal", strings.NewReader(`{"query":"ADR-0004"}`))
		req.Host = testHost
		req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		req.Header.Set("X-VRN-Desk", "1")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("operator bearer got HTTP %d, want 200: %s", rec.Code, rec.Body.String())
		}
	})
}

func TestUniversalSearchUnifiedSourcesAndDedupe(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_EMBED_URL", "")
	repoDir := initTestGitRepo(t)
	writeAndCommit(t, repoDir, map[string]string{
		"openspec/architecture.yaml": strings.Join([]string{
			"system: {id: vernier, name: Vernier}",
			"components:",
			"  - id: beacon-core",
			"    name: Beacon telemetry engine",
			"    container: server",
			"    code: [internal/desk/beacon_runtime.go]",
			"    capabilities: [beacon-engine]",
		}, "\n") + "\n",
		"docs/adr/ADR-0029-beacon-policy.md":   "---\nstatus: accepted\naffects_c4: [beacon-core]\ncapabilities: [beacon-engine]\n---\n\n# ADR-0029: Beacon policy\n\nUnified beacon governance and routing.\n",
		"openspec/specs/beacon-engine/spec.md": "# beacon-engine Specification\n\n## Routing\n\nBeacon telemetry routing across unified stores.\n",
		"internal/desk/beacon_runtime.go":      "package desk\n\nfunc runBeaconTelemetry() string { return \"beacon\" }\n",
	}, "seed unified universal search fixtures")

	app, err := OpenProject(t.Context(), newTempDeskDir(t, "vrn-univ-"), repoDir, "main")
	if err != nil {
		t.Fatalf("OpenProject failed: %v", err)
	}
	defer app.Close()

	h := app.Handler(testHost)
	c := client{handler: h}
	c.read(t)
	taskID := c.post(t, Command{Action: "create", Title: "Implement beacon routing"}, 200)
	// Linked letter matching the same query must dedupe into the single task hit.
	c.post(t, Command{Action: "receive", Task: taskID, Title: "Beacon follow-up", Body: "Linked beacon note for task"}, 200)
	// Standalone private letter must appear with private: true.
	c.post(t, Command{Action: "receive", Title: "Private beacon memo", Body: "Confidential beacon discussion", Private: true}, 200)

	if _, err := app.search().Zones().UpsertContextZoneForPrincipal(t.Context(), knowledge.ContextZoneUpsertRequest{
		Zone: ZonePrivate, EntityType: "memo", EntityKey: "beacon-priv-zone",
		Title: "Private beacon zone note", Body: "Operator private beacon checklist",
	}, deskkit.Principal{Role: RoleOperator, ID: "operator:internal"}); err != nil {
		t.Fatalf("upsert private zone: %v", err)
	}
	if _, err := app.search().Zones().UpsertContextZoneForPrincipal(t.Context(), knowledge.ContextZoneUpsertRequest{
		Zone: ZoneConfirmed, EntityType: "guide", EntityKey: "beacon-conf-zone",
		Title: "Confirmed beacon zone", Body: "Shared confirmed beacon context",
	}, deskkit.Principal{Role: RoleOperator, ID: "operator:internal"}); err != nil {
		t.Fatalf("upsert confirmed zone: %v", err)
	}

	code, resp := postUniversalSearch(t, h, `{"query":"beacon","limit":30}`)
	if code != http.StatusOK || resp.Status != rag.StatusOK {
		t.Fatalf("got HTTP %d resp=%+v", code, resp)
	}

	seenIDs := map[string]int{}
	seenTargets := map[string]int{}
	hasKind := map[string]bool{}
	hasPrivateLetter, hasPrivateZone, hasConfirmedZone, taskHits := false, false, false, 0
	for _, hit := range resp.Hits {
		seenIDs[hit.ID]++
		if seenIDs[hit.ID] > 1 {
			t.Fatalf("duplicate hit ID %q in %+v", hit.ID, resp.Hits)
		}
		tk := hit.TargetKind + ":" + hit.TargetID
		seenTargets[tk]++
		if seenTargets[tk] > 1 {
			t.Fatalf("duplicate target %q in %+v", tk, resp.Hits)
		}
		hasKind[hit.Kind] = true
		if hit.Kind == "task" {
			taskHits++
			if hit.Snippet == "" {
				t.Errorf("expected merged task hit to carry snippet from linked letter: %+v", hit)
			}
		}
		if strings.HasPrefix(hit.ID, "note:letter:") && hit.Private {
			hasPrivateLetter = true
		}
		if hit.Code == "beacon-priv-zone" && hit.Private && hit.Status == ZonePrivate {
			hasPrivateZone = true
		}
		if hit.Code == "beacon-conf-zone" && !hit.Private && hit.Status == ZoneConfirmed {
			hasConfirmedZone = true
		}
	}
	for _, want := range []string{"adr", "spec", "c4", "task", "note", "code"} {
		if !hasKind[want] {
			t.Errorf("missing kind %q in unified hits: %+v", want, resp.Hits)
		}
	}
	if taskHits != 1 {
		t.Fatalf("expected task+linked letter to dedupe to 1 task hit, got %d: %+v", taskHits, resp.Hits)
	}
	if !hasPrivateLetter || !hasPrivateZone || !hasConfirmedZone {
		t.Fatalf("missing expected note/private flags: privateLetter=%v privateZone=%v confirmedZone=%v hits=%+v",
			hasPrivateLetter, hasPrivateZone, hasConfirmedZone, resp.Hits)
	}
}

func TestUniversalSearchAuthorityRankingAndNoiseFilter(t *testing.T) {
	repoDir := initTestGitRepo(t)
	writeAndCommit(t, repoDir, map[string]string{
		"docs/adr/ADR-0010-signal-accepted.md":                "---\nstatus: accepted\naffects_c4: [desk]\ncapabilities: [mail]\n---\n\n# ADR-0010: Signal authority\n\nLive signal routing rule.\n",
		"docs/adr/ADR-0002-signal-superseded.md":              "---\nstatus: superseded\naffects_c4: [desk]\ncapabilities: [mail]\n---\n\n# ADR-0002: Signal authority\n\nOld signal routing rule.\n",
		"openspec/specs/signal-router/spec.md":                "# signal-router Specification\n\nLive signal routing rule.\n",
		"openspec/changes/archive/2025-01-signal/proposal.md": "# Archived signal proposal\n\nArchived signal routing rule.\n",
		"openspec/changes/live-signal/proposal.md":            "# Active signal change\n\nActive signal routing rule.\n",
		"internal/desk/signal_router.go":                      "package desk\n\nfunc signalRoutingLive() string { return \"signal routing\" }\n",
		"internal/desk/signal_router_test.go":                 "package desk\n\nfunc TestSignalRouting() { _ = \"signal routing\" }\n",
		"node_modules/pkg/signal.js":                          "export const signal = 'signal routing';\n",
		"dist/signal.js":                                      "const signal = 'signal routing';\n",
		"build/signal.js":                                     "const signal = 'signal routing';\n",
		".worktrees/wt1/internal/desk/signal_wt.go":           "package desk\n// signal routing\n",
		"vendor/pkg/signal.go":                                "package pkg\n// signal routing\n",
		"web/src/api/generated/signal.ts":                     "export const signal = 'signal routing';\n",
		"internal/desk/dbgen/signal.sql.go":                   "package dbgen\n// signal routing\n",
		"web/openapi.json":                                    `{"info":{"title":"signal routing"}}`,
		"web/src/lib/i18n/locales/en.json":                    `{"signal":"signal routing"}`,
		"internal/i18n/locales/en.json":                       `{"signal":"signal routing"}`,
		"macos/Resources/Localizable.xcstrings":               `{"signal":"signal routing"}`,
		"bun.lock":                                            "signal routing\n",
		"package-lock.json":                                   `{"name":"signal routing"}`,
		"go.sum":                                              "signal routing v1.0.0\n",
		"web/static/bundle.min.js":                            "var signal='signal routing';\n",
		"web/static/bundle.min.css":                           "/* signal routing */\n",
	}, "seed authority and noise repo")

	repo, err := gitcheck.Open(t.Context(), repoDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	app := &App{project: repo.Key, repos: map[string]gitcheck.Repository{repo.Key: repo}}
	h := app.Handler(testHost)

	code, resp := postUniversalSearch(t, h, `{"query":"signal routing","limit":50}`)
	if code != http.StatusOK || resp.Status != rag.StatusOK {
		t.Fatalf("got HTTP %d resp=%+v", code, resp)
	}

	pos := map[string]int{}
	byID := map[string]UniversalSearchHit{}
	for i, hit := range resp.Hits {
		pos[hit.ID] = i
		byID[hit.ID] = hit
		if hit.Path != "" && knowledge.IsUniversalNoisePath(hit.Path) {
			t.Fatalf("noise path leaked into hits: %+v", hit)
		}
	}
	for _, forbidden := range []string{
		"code:node_modules/pkg/signal.js", "code:dist/signal.js", "code:build/signal.js",
		"code:.worktrees/wt1/internal/desk/signal_wt.go", "code:vendor/pkg/signal.go",
		"code:web/src/api/generated/signal.ts", "code:internal/desk/dbgen/signal.sql.go",
		"doc:web/openapi.json", "code:bun.lock", "code:go.sum", "code:web/static/bundle.min.js",
	} {
		if _, leaked := byID[forbidden]; leaked {
			t.Fatalf("noise hit %q leaked: %+v", forbidden, byID[forbidden])
		}
	}

	acceptedADR, okA := byID["adr:ADR-0010"]
	liveSpec, okS := byID["spec:signal-router"]
	supersededADR, okSup := byID["adr:ADR-0002"]
	archivedDoc, okArch := byID["doc:openspec/changes/archive/2025-01-signal/proposal.md"]
	prodCode, okCode := byID["code:internal/desk/signal_router.go"]
	testCode, okTest := byID["code:internal/desk/signal_router_test.go"]
	if !okA || !okS || !okSup || !okArch || !okCode || !okTest {
		t.Fatalf("missing expected authority hits: got IDs %v", slices.Sorted(func(yield func(string) bool) {
			for k := range byID {
				if !yield(k) {
					return
				}
			}
		}))
	}
	if !supersededADR.Stale || supersededADR.Status != "superseded" {
		t.Errorf("superseded ADR must be stale=true status=superseded: %+v", supersededADR)
	}
	if !archivedDoc.Stale {
		t.Errorf("archived change must be stale=true: %+v", archivedDoc)
	}
	if acceptedADR.Stale || liveSpec.Stale {
		t.Errorf("accepted ADR and live spec must not be stale: adr=%+v spec=%+v", acceptedADR, liveSpec)
	}
	if !(pos["adr:ADR-0010"] < pos["adr:ADR-0002"] && pos["spec:signal-router"] < pos["adr:ADR-0002"]) {
		t.Errorf("accepted ADR and live spec must rank above superseded ADR: pos=%v", pos)
	}
	if !(pos["adr:ADR-0010"] < pos[archivedDoc.ID] && pos["spec:signal-router"] < pos[archivedDoc.ID]) {
		t.Errorf("accepted ADR and live spec must rank above archive: pos=%v", pos)
	}
	if !(prodCode.Score > testCode.Score) {
		t.Errorf("production code score (%.3f) must beat test file score (%.3f)", prodCode.Score, testCode.Score)
	}

	// Exact code/ID lookup ALWAYS ranks #1 even for a superseded ADR.
	code, exactResp := postUniversalSearch(t, h, `{"query":"ADR-0002"}`)
	if code != http.StatusOK || len(exactResp.Hits) == 0 || exactResp.Hits[0].ID != "adr:ADR-0002" {
		t.Fatalf("exact code query ADR-0002 must rank ADR-0002 #1: %+v", exactResp.Hits)
	}
}

func TestUniversalSearchEmptyAndBadQuery(t *testing.T) {
	ghp := testSyntheticGitHubPAT()
	repoDir := initTestGitRepo(t)
	writeAndCommit(t, repoDir, map[string]string{
		"docs/leak-check.md": "# Leak Check\nCredential sample token=" + ghp + " in body.\n",
	}, "seed secret redaction check")
	repo, err := gitcheck.Open(t.Context(), repoDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	app := &App{project: repo.Key, repos: map[string]gitcheck.Repository{repo.Key: repo}}
	h := app.Handler(testHost)

	for _, body := range []string{
		`{"query":""}`,
		`{"query":"   "}`,
		`{"query":"` + strings.Repeat("x", 1001) + `"}`,
		fmt.Sprintf(`{"query":"find %s"}`, ghp),
	} {
		code, raw := postSearchAPI(t, h, "/api/search/universal", body)
		if code != http.StatusBadRequest {
			t.Fatalf("body %q: got HTTP %d, want 400: %s", body, code, raw)
		}
		if strings.Contains(raw, ghp) {
			t.Fatalf("secret query echoed back in response: %s", raw)
		}
		var resp UniversalSearchResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatalf("unmarshal bad_query response: %v", err)
		}
		if resp.Status != rag.StatusBadQuery || resp.Hits == nil || len(resp.Hits) != 0 {
			t.Fatalf("unexpected bad_query payload: %+v", resp)
		}
	}

	// Secret inside a matched doc snippet must be redacted.
	okCode, okRaw := postSearchAPI(t, h, "/api/search/universal", `{"query":"Credential sample"}`)
	if okCode != http.StatusOK || strings.Contains(okRaw, ghp) {
		t.Fatalf("expected HTTP 200 with redacted secret, got HTTP %d raw=%s", okCode, okRaw)
	}

	code, resp := postUniversalSearch(t, h, `{"query":"zzxunmatcheduniversal999"}`)
	if code != http.StatusOK || resp.Status != rag.StatusNoMatches || resp.Hits == nil || len(resp.Hits) != 0 || resp.Total != 0 {
		t.Fatalf("unexpected no_matches response: HTTP %d %+v", code, resp)
	}
}

func TestUniversalSearchRecentCodeFiles(t *testing.T) {
	dir := initTestGitRepo(t)
	writeAndCommit(t, dir, map[string]string{
		"src/older.go": "package older", "src/removed.go": "package removed", "repeat.go": "package first",
	}, "first")
	runGitAt(t, dir, "rm", "src/removed.go")
	if err := os.Symlink("repeat.go", filepath.Join(dir, "link.go")); err != nil {
		t.Fatal(err)
	}
	writeAndCommit(t, dir, map[string]string{
		"repeat.go": "package second", "src/тест 1.ts": "const a = 1",
		"docs/readme.md": "# text", "dist/bundle.js": "minified", "vendor/lib.go": "package vendor",
		"binary.go": "a\x00b", "big.ts": strings.Repeat("x", maxGitFilePreviewBytes+1),
		"bad\u202ego.ts": "const b = 1", "invalid.ts": "\xff", "web/src/api/generated/test.ts": "generated",
	}, "modify and delete")
	runGitAt(t, dir, "checkout", "-b", "feature")
	writeAndCommit(t, dir, map[string]string{"new.swift": "struct New {}"}, "on active branch")
	runGitAt(t, dir, "checkout", "main")
	writeAndCommit(t, dir, map[string]string{"other.go": "package other"}, "only main")
	repo, err := gitcheck.Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	app := &App{project: repo.Key, repos: map[string]gitcheck.Repository{repo.Key: repo}}
	branchesFor(app).SetBranchMirror("", "feature")
	h := app.Handler(testHost)
	code, resp := postUniversalSearch(t, h, `{"scope":"code","query":"  "}`)
	var paths []string
	for _, hit := range resp.Hits {
		paths = append(paths, hit.Path)
		if hit.Kind != "code" || hit.TargetKind != "code" || hit.TargetID != hit.Path || hit.Snippet != "" {
			t.Fatalf("unexpected suggestion %+v", hit)
		}
	}
	if code != http.StatusOK || resp.Status != rag.StatusOK || resp.Total != 4 ||
		!slices.Equal(paths, []string{"new.swift", "repeat.go", "src/тест 1.ts", "src/older.go"}) {
		t.Fatalf("unexpected recent files: HTTP %d %+v", code, resp)
	}
	code, resp = postUniversalSearch(t, h, `{"scope":"code","limit":1}`)
	if code != http.StatusOK || resp.Total != 4 || len(resp.Hits) != 1 || resp.Hits[0].Path != "new.swift" {
		t.Fatalf("unexpected limited suggestions: HTTP %d %+v", code, resp)
	}
	code, resp = postUniversalSearch(t, h, `{"scope":"code","preferred_paths":["../outside.go","other.go","not-created.ts","src/older.go","src/older.go","big.ts","vendor/lib.go"]}`)
	if code != http.StatusOK || len(resp.Hits) != 4 || resp.Hits[0].Path != "src/older.go" || resp.Hits[1].Path != "new.swift" {
		t.Fatalf("expected only valid paths on the active branch, preferred first: HTTP %d %+v", code, resp)
	}
}

func TestUniversalSearchCodeScope(t *testing.T) {
	dir := initTestGitRepo(t)
	repo, err := gitcheck.Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	app := &App{project: repo.Key, repos: map[string]gitcheck.Repository{repo.Key: repo}}
	h := app.Handler(testHost)
	code, resp := postUniversalSearch(t, h, `{"scope":"code"}`)
	if code != http.StatusOK || resp.Status != rag.StatusNoMatches || resp.Hits == nil || len(resp.Hits) != 0 {
		t.Fatalf("empty code history: HTTP %d %+v", code, resp)
	}
	writeAndCommit(t, dir, map[string]string{
		"docs/needle.md": "# needle", "src/runtime.go": "package demo\nfunc needle() {}",
	}, "code and docs")
	for _, query := range []string{"runtime.go", "needle"} {
		code, resp := postUniversalSearch(t, h, `{"scope":"code","query":"`+query+`","limit":1}`)
		if code != http.StatusOK || len(resp.Hits) != 1 || resp.Hits[0].Path != "src/runtime.go" ||
			(query == "needle" && resp.Hits[0].Line != 2) {
			t.Fatalf("code search %q: HTTP %d %+v", query, code, resp)
		}
	}
	for _, body := range []string{`{"scope":"other","query":"needle"}`, `{"scope":"code","query":"` + testSyntheticGitHubPAT() + `"}`} {
		if code, resp := postUniversalSearch(t, h, body); code != http.StatusBadRequest || resp.Status != rag.StatusBadQuery {
			t.Fatalf("expected bad query, HTTP %d %+v", code, resp)
		}
	}
}

func TestUniversalSearchPrivateSourcesStayOutOfMCP(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_EMBED_URL", "")
	repoDir := initTestGitRepo(t)
	writeAndCommit(t, repoDir, map[string]string{
		"openspec/specs/mail/spec.md": "# mail Specification\n\n## Layout\n\nQuasar public layout guide.\n",
	}, "seed public document")
	app, err := OpenProject(t.Context(), newTempDeskDir(t, "vrn-univ-private-"), repoDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	h := app.Handler(testHost)
	c := client{handler: h}
	c.read(t)
	c.post(t, Command{Action: "receive", Title: "Quasar correspondence", Body: "PrivateLetterMarker", Private: true}, http.StatusOK)
	if _, err := app.search().Zones().UpsertContextZoneForPrincipal(t.Context(), knowledge.ContextZoneUpsertRequest{
		Zone: ZonePrivate, EntityType: "memo", EntityKey: "quasar-zone",
		Title: "Quasar checklist", Body: "PrivateZoneMarker",
	}, deskkit.Principal{Role: RoleOperator, ID: "operator:internal"}); err != nil {
		t.Fatal(err)
	}
	const query = `{"query":"quasar"}`
	code, resp := postUniversalSearch(t, h, query)
	if code != http.StatusOK || resp.Status != rag.StatusOK {
		t.Fatalf("operator HTTP %d: %+v", code, resp)
	}
	var letter, zone bool
	for _, hit := range resp.Hits {
		if hit.Private && strings.HasPrefix(hit.ID, "note:letter:") && strings.Contains(hit.Snippet, "PrivateLetterMarker") {
			letter = true
		}
		if hit.Private && hit.Code == "quasar-zone" && strings.Contains(hit.Snippet, "PrivateZoneMarker") {
			zone = true
		}
	}
	if !letter || !zone {
		t.Fatalf("expected private records for operator: %+v", resp.Hits)
	}

	assertPublic := func(body string) {
		t.Helper()
		for _, private := range []string{"PrivateLetterMarker", "PrivateZoneMarker", "Quasar correspondence", "Quasar checklist", "quasar-zone"} {
			if strings.Contains(body, private) {
				t.Fatalf("operator-only record returned outside universal search: %s", body)
			}
		}
	}
	req := httptest.NewRequest(http.MethodPost, origin+"/api/search/universal", strings.NewReader(query))
	req.Host = testHost
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("X-VRN-Actor", "agent")
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	denied := httptest.NewRecorder()
	h.ServeHTTP(denied, req)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("agent got HTTP %d", denied.Code)
	}
	assertPublic(denied.Body.String())

	rec := postMCP(t, h, map[string]any{
		"jsonrpc": "2.0", "id": 67, "method": "tools/call",
		"params": map[string]any{"name": "sdd_search_context", "arguments": map[string]any{"query": "quasar"}},
	})
	assertPublic(rec.Body.String())
	var response struct {
		Result struct {
			IsError bool           `json:"isError"`
			Content SearchResponse `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	result := response.Result
	if rec.Code != http.StatusOK || result.IsError || result.Content.Status != rag.StatusOK || len(result.Content.Hits) == 0 || !strings.HasSuffix(result.Content.Hits[0].URI, "openspec/specs/mail/spec.md") {
		t.Fatalf("MCP missed public document: %s", rec.Body.String())
	}
}
