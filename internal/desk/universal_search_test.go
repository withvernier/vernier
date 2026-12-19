package desk

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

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

	if _, err := app.upsertContextZone(t.Context(), contextZoneUpsertRequest{
		Zone: ZonePrivate, EntityType: "memo", EntityKey: "beacon-priv-zone",
		Title: "Private beacon zone note", Body: "Operator private beacon checklist",
	}); err != nil {
		t.Fatalf("upsert private zone: %v", err)
	}
	if _, err := app.upsertContextZone(t.Context(), contextZoneUpsertRequest{
		Zone: ZoneConfirmed, EntityType: "guide", EntityKey: "beacon-conf-zone",
		Title: "Confirmed beacon zone", Body: "Shared confirmed beacon context",
	}); err != nil {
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
		if hit.Path != "" && isUniversalNoisePath(hit.Path) {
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

func TestUniversalSearchFourFactorScoringDiversityAndFloor(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	tokens := tokenizeUniversalQuery("alpha beta")

	// 1. Precision: exact code > exact title > prefix title > all-token title > body-only; multi-token *1.25 > *0.65.
	exactCode := universalCandidate{hit: UniversalSearchHit{Kind: "task", ID: "task:VRN-573", Status: "active"}, exactCode: true, bodyScore: 10, tokensMatched: 2}
	exactTitle := universalCandidate{hit: UniversalSearchHit{Kind: "doc", ID: "doc:a", Status: "active"}, titleScore: 40, tokensMatched: 2}
	prefixTitle := universalCandidate{hit: UniversalSearchHit{Kind: "doc", ID: "doc:b", Status: "active"}, titleScore: 28, tokensMatched: 2}
	allTokTitle := universalCandidate{hit: UniversalSearchHit{Kind: "doc", ID: "doc:c", Status: "active"}, titleScore: 20, tokensMatched: 2}
	allTokBody := universalCandidate{hit: UniversalSearchHit{Kind: "doc", ID: "doc:d", Status: "active"}, bodyScore: 12, tokensMatched: 2}
	partialBody := universalCandidate{hit: UniversalSearchHit{Kind: "doc", ID: "doc:e", Status: "active"}, bodyScore: 12, tokensMatched: 1}
	sExact, sET, sPT, sAT, sAB, sPB := scoreUniversalCandidate(&exactCode, tokens, now),
		scoreUniversalCandidate(&exactTitle, tokens, now), scoreUniversalCandidate(&prefixTitle, tokens, now),
		scoreUniversalCandidate(&allTokTitle, tokens, now), scoreUniversalCandidate(&allTokBody, tokens, now),
		scoreUniversalCandidate(&partialBody, tokens, now)
	if !(sExact > sET && sET > sPT && sPT > sAT && sAT > sAB && sAB > sPB) {
		t.Fatalf("precision order broken: exact=%.2f exactTitle=%.2f prefix=%.2f allTokTitle=%.2f allTokBody=%.2f partial=%.2f",
			sExact, sET, sPT, sAT, sAB, sPB)
	}

	// 2. 6-tier authority + recency ONLY on temporal tasks (zero recency penalty for ADRs).
	tier1ADR := universalCandidate{hit: UniversalSearchHit{Kind: "adr", ID: "adr:ADR-0001", Status: "accepted"}, titleScore: 20, tokensMatched: 2}
	tier2TaskFresh := universalCandidate{hit: UniversalSearchHit{Kind: "task", ID: "task:VRN-1", Status: "active"}, titleScore: 20, tokensMatched: 2, isTemporal: true, updatedAt: now.Add(-48 * time.Hour)}
	tier2TaskMid := universalCandidate{hit: UniversalSearchHit{Kind: "task", ID: "task:VRN-2", Status: "active"}, titleScore: 20, tokensMatched: 2, isTemporal: true, updatedAt: now.Add(-15 * 24 * time.Hour)}
	tier2TaskOld := universalCandidate{hit: UniversalSearchHit{Kind: "task", ID: "task:VRN-3", Status: "active"}, titleScore: 20, tokensMatched: 2, isTemporal: true, updatedAt: now.Add(-60 * 24 * time.Hour)}
	tier3Confirmed := universalCandidate{hit: UniversalSearchHit{Kind: "note", ID: "note:1", Status: ZoneConfirmed}, titleScore: 20, tokensMatched: 2}
	tier4ClosedRecent := universalCandidate{hit: UniversalSearchHit{Kind: "task", ID: "task:VRN-4", Status: "closed"}, titleScore: 20, tokensMatched: 2, isTemporal: true, updatedAt: now.Add(-10 * 24 * time.Hour)}
	tier5ClosedOld := universalCandidate{hit: UniversalSearchHit{Kind: "task", ID: "task:VRN-5", Status: "closed"}, titleScore: 20, tokensMatched: 2, isTemporal: true, updatedAt: now.Add(-90 * 24 * time.Hour)}
	tier5Derived := universalCandidate{hit: UniversalSearchHit{Kind: "note", ID: "note:2", Status: ZoneDerived}, titleScore: 20, tokensMatched: 2}
	tier6Stale := universalCandidate{hit: UniversalSearchHit{Kind: "adr", ID: "adr:ADR-0009", Status: "deprecated", Stale: true}, titleScore: 20, tokensMatched: 2}

	scores := []float64{
		scoreUniversalCandidate(&tier1ADR, tokens, now),
		scoreUniversalCandidate(&tier2TaskFresh, tokens, now),
		scoreUniversalCandidate(&tier2TaskMid, tokens, now),
		scoreUniversalCandidate(&tier2TaskOld, tokens, now),
		scoreUniversalCandidate(&tier3Confirmed, tokens, now),
		scoreUniversalCandidate(&tier4ClosedRecent, tokens, now),
		scoreUniversalCandidate(&tier5ClosedOld, tokens, now),
		scoreUniversalCandidate(&tier6Stale, tokens, now),
	}
	for i := 1; i < len(scores); i++ {
		if !(scores[i-1] > scores[i]) {
			t.Fatalf("6-tier/recency order broken at idx %d: %v", i, scores)
		}
	}
	if scoreUniversalCandidate(&tier5Derived, tokens, now) >= scoreUniversalCandidate(&tier3Confirmed, tokens, now) {
		t.Fatalf("derived note must rank below confirmed note")
	}

	// 3. Diversity guard in top-10 (cap 4 per kind when strong hits from other kinds exist) + minimum score floor.
	var cands []universalCandidate
	for i := range 8 {
		cands = append(cands, universalCandidate{
			hit:        UniversalSearchHit{Kind: "code", ID: fmt.Sprintf("code:f%d.go", i), Path: fmt.Sprintf("internal/f%d.go", i), Title: fmt.Sprintf("f%d.go", i), TargetKind: "code", TargetID: fmt.Sprintf("internal/f%d.go", i)},
			titleScore: 28, bodyScore: 10 - float64(i)*0.1, tokensMatched: 2,
		})
	}
	for i := range 4 {
		cands = append(cands, universalCandidate{
			hit:        UniversalSearchHit{Kind: "adr", ID: fmt.Sprintf("adr:ADR-00%d0", i+1), Status: "accepted", Title: "Alpha Beta", TargetKind: "doc", TargetID: fmt.Sprintf("docs/adr/ADR-00%d0.md", i+1)},
			titleScore: 20, bodyScore: 8, tokensMatched: 2,
		})
	}
	for i := range 3 {
		cands = append(cands, universalCandidate{
			hit:        UniversalSearchHit{Kind: "spec", ID: fmt.Sprintf("spec:cap-%d", i+1), Status: "active", Title: "Alpha Beta", TargetKind: "doc", TargetID: fmt.Sprintf("openspec/specs/cap-%d/spec.md", i+1)},
			titleScore: 20, bodyScore: 7, tokensMatched: 2,
		})
	}
	// Weak noise hit below score floor (< 1.5) must be dropped.
	cands = append(cands, universalCandidate{
		hit:       UniversalSearchHit{Kind: "doc", ID: "doc:weak", Path: "openspec/changes/archive/x.md", Stale: true, TargetKind: "doc", TargetID: "openspec/changes/archive/x.md"},
		bodyScore: 2.0, tokensMatched: 1,
	})
	hits, _ := finalizeUniversalHits(t.Context(), cands, tokens, 20, now)
	codeInTop10, adrInTop10, specInTop10 := 0, 0, 0
	for i, h := range hits {
		if h.ID == "doc:weak" {
			t.Fatalf("weak below-floor hit should have been dropped: %+v", h)
		}
		if i < 10 {
			switch h.Kind {
			case "code":
				codeInTop10++
			case "adr":
				adrInTop10++
			case "spec":
				specInTop10++
			}
		}
	}
	if codeInTop10 > 4 || adrInTop10 < 4 || specInTop10 < 2 {
		t.Fatalf("expected diversity guard to cap code<=4 and surface adrs/specs in top-10, got code=%d adr=%d spec=%d", codeInTop10, adrInTop10, specInTop10)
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
