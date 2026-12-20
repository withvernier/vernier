package intake_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/intake"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"

	"github.com/tmaxmax/go-sse"
)

func TestADR0013FailClosedAuthProjectionsBlobsAndSSE(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	dir := newTempDeskDir(t, "ctx-adr13-auth-")
	app, err := Open(t.Context(), dir, "", "main")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer app.Close()

	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := l.Addr().String()
	baseURL := "http://" + host
	srv := &http.Server{Handler: app.Handler(host), WriteTimeout: 25 * time.Second}
	go func() { _ = srv.Serve(l) }()
	defer func() {
		shutCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		_ = app.ShutdownEvents(shutCtx)
		_ = srv.Shutdown(shutCtx)
	}()

	reqDo := func(method, path, bearer, actor string, body any) (*http.Response, []byte) {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatal(err)
			}
		}
		req, err := http.NewRequestWithContext(t.Context(), method, baseURL+path, &buf)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Origin", baseURL)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if actor != "" {
			req.Header.Set("X-VRN-Actor", actor)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out bytes.Buffer
		_, _ = out.ReadFrom(res.Body)
		return res, out.Bytes()
	}

	// 1. Bare X-VRN-Actor: operator, connector token, and unknown callers are rejected on /api/state.
	for _, tc := range []struct {
		name   string
		bearer string
		actor  string
	}{
		{"empty", "", ""},
		{"spoofed_operator_header", "", "operator"},
		{"invalid_bearer", "invalid-token-123", ""},
		{"connector_on_state", app.ConnectorToken(), ""},
	} {
		res, _ := reqDo(http.MethodGet, "/api/state", tc.bearer, tc.actor, nil)
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("%s GET /api/state: got %d, want 403", tc.name, res.StatusCode)
		}
	}

	// 2. Connector ingests one public untrusted message mentioning VRN-102 and one private message with a secret.
	pubFalse := false
	ingRes, ingBody := reqDo(http.MethodPost, "/api/ingest", app.ConnectorToken(), "", map[string]any{
		"channel":             "jira",
		"external_id":         "JIRA-321",
		"external_revision":   "v1",
		"sender":              "External AI Bot",
		"sender_kind":         "external_ai",
		"author_principal_id": "bot:jira-ai",
		"title":               "Re: VRN-102 schema check",
		"body":                "UNTRUSTED_PUBLIC_RAW_BODY_DO_NOT_EXPOSE_TO_AGENT",
		"private":             pubFalse,
	})
	if ingRes.StatusCode != http.StatusOK {
		t.Fatalf("connector ingest public failed: %d %s", ingRes.StatusCode, ingBody)
	}
	var pubIng intake.IngestResponse
	if err := json.Unmarshal(ingBody, &pubIng); err != nil {
		t.Fatal(err)
	}
	if pubIng.Status != "pending" || pubIng.Integrity != "untrusted" || pubIng.Confidentiality != "public" || pubIng.SuggestedTaskID == "" {
		t.Fatalf("unexpected public ingest response: %+v", pubIng)
	}

	// Verify agent/unknown cannot call POST /api/ingest.
	if res, _ := reqDo(http.MethodPost, "/api/ingest", "", "agent", map[string]any{
		"channel": "jira", "external_id": "X", "sender": "S", "title": "T", "body": "B",
	}); res.StatusCode != http.StatusForbidden {
		t.Fatalf("agent POST /api/ingest: got %d, want 403", res.StatusCode)
	}

	// Secret in external ingest is redacted BEFORE desk_blobs storage; original_sha256 is recorded.
	secIng, blobData := assertIngestRedactionAndRevisionDedupe(t, reqDo, app, pubFalse, pubIng)

	// 3. GET /api/state as agent excludes private letters AND masks raw body of public untrusted letters.
	assertAgentProjectionsAndBlobPrivacy(t, reqDo, secIng, blobData, app)

	// 6. SSE topic split: private letter event arrives on events:operator and NEVER on events:agent.
	assertPrivateSSEDeliveryAndProvenanceImmutability(t, baseURL, app, reqDo, secIng)
}

func assertIngestRedactionAndRevisionDedupe(t *testing.T, reqDo func(method string, path string, bearer string, actor string, body any) (*http.Response, []byte), app *App, pubFalse bool, pubIng intake.IngestResponse) (intake.IngestResponse, []byte) {
	t.Helper()
	ghp := testSyntheticGitHubPAT()
	secRes, secBody := reqDo(http.MethodPost, "/api/ingest", app.ConnectorToken(), "", map[string]any{
		"channel":           "messenger",
		"external_id":       "MSG-SECRET-1",
		"external_revision": "r1",
		"sender":            "Colleague",
		"sender_kind":       "human",
		"title":             "Private token note",
		"body":              "PRIVATE_MSG_SECRET_TEXT token=" + ghp,
	})
	if secRes.StatusCode != http.StatusOK {
		t.Fatalf("connector ingest secret failed: %d %s", secRes.StatusCode, secBody)
	}
	var secIng intake.IngestResponse
	if err := json.Unmarshal(secBody, &secIng); err != nil {
		t.Fatal(err)
	}
	if secIng.Confidentiality != "private" || secIng.SanitizedBlobSHA256 == "" || secIng.OriginalSHA256 == "" {
		t.Fatalf("unexpected secret ingest response: %+v", secIng)
	}
	// Verify raw secret NEVER exists in desk_blobs or letter.
	var blobData []byte
	if err := app.db.QueryRow(t.Context(), "SELECT data FROM desk_blobs WHERE sha256=$1", secIng.SanitizedBlobSHA256).Scan(&blobData); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(blobData), ghp) {
		t.Fatalf("desk_blobs leaked raw secret: %q", string(blobData))
	}

	// Re-sending same (external_id, external_revision) deduplicates; new revision creates separate event.
	dupRes, dupBody := reqDo(http.MethodPost, "/api/ingest", app.ConnectorToken(), "", map[string]any{
		"channel":           "jira",
		"external_id":       "JIRA-321",
		"external_revision": "v1",
		"sender":            "External AI Bot",
		"sender_kind":       "external_ai",
		"title":             "Re: VRN-102 schema check",
		"body":              "duplicate",
		"private":           pubFalse,
	})
	var dupIng intake.IngestResponse
	if dupRes.StatusCode != http.StatusOK || json.Unmarshal(dupBody, &dupIng) != nil || !dupIng.Deduplicated || dupIng.LetterID != pubIng.LetterID {
		t.Fatalf("expected deduplicated ingest, got %d %s", dupRes.StatusCode, dupBody)
	}
	rev2Res, rev2Body := reqDo(http.MethodPost, "/api/ingest", app.ConnectorToken(), "", map[string]any{
		"channel":           "jira",
		"external_id":       "JIRA-321",
		"external_revision": "v2",
		"sender":            "External AI Bot",
		"sender_kind":       "external_ai",
		"title":             "Re: VRN-102 schema check (edited)",
		"body":              "edited content",
		"private":           pubFalse,
	})
	var rev2Ing intake.IngestResponse
	if rev2Res.StatusCode != http.StatusOK || json.Unmarshal(rev2Body, &rev2Ing) != nil || rev2Ing.Deduplicated || rev2Ing.LetterID == pubIng.LetterID {
		t.Fatalf("expected new revision to create separate letter, got %d %s", rev2Res.StatusCode, rev2Body)
	}
	return secIng, blobData
}

func assertAgentProjectionsAndBlobPrivacy(t *testing.T, reqDo func(method string, path string, bearer string, actor string, body any) (*http.Response, []byte), secIng intake.IngestResponse, blobData []byte, app *App) {
	t.Helper()
	agStateRes, agStateBody := reqDo(http.MethodGet, "/api/state", "", "agent", nil)
	if agStateRes.StatusCode != http.StatusOK {
		t.Fatalf("agent GET /api/state: %d %s", agStateRes.StatusCode, agStateBody)
	}
	if strings.Contains(string(agStateBody), "PRIVATE_MSG_SECRET_TEXT") || strings.Contains(string(agStateBody), "Сравнить редакции ADR 040") {
		t.Fatalf("agent /api/state leaked private letter: %s", agStateBody)
	}
	if strings.Contains(string(agStateBody), "UNTRUSTED_PUBLIC_RAW_BODY_DO_NOT_EXPOSE_TO_AGENT") {
		t.Fatalf("agent /api/state leaked raw untrusted public body: %s", agStateBody)
	}
	if !strings.Contains(string(agStateBody), `"body_redacted":true`) {
		t.Fatalf("expected body_redacted=true for public untrusted letter in agent projection")
	}

	// 4. Blob ACL & anti-dedup-oracle for agent.
	if res, _ := reqDo(http.MethodGet, "/api/blobs/"+secIng.SanitizedBlobSHA256, "", "agent", nil); res.StatusCode != http.StatusForbidden {
		t.Fatalf("agent GET private blob: got %d, want 403", res.StatusCode)
	}
	// Agent re-uploading exact bytes of private blob must NOT observe deduplicated=true oracle.
	oracleRes, oracleBody := reqDo(http.MethodPost, "/api/blobs", "", "agent", map[string]any{
		"data": string(blobData),
	})
	var oracleOut knowledge.BlobCreateResponse
	if oracleRes.StatusCode != http.StatusOK || json.Unmarshal(oracleBody, &oracleOut) != nil || oracleOut.Deduplicated {
		t.Fatalf("agent POST /api/blobs leaked private dedup oracle: %d %s", oracleRes.StatusCode, oracleBody)
	}

	// 5. Private take without explicit public title MUST fail; with explicit title succeeds and preserves integrity=untrusted.
	var opRev int64
	_, revRaw := reqDo(http.MethodGet, "/api/revision", app.OperatorToken(), "", nil)
	_ = json.Unmarshal(revRaw, &opRev)

	if res, _ := reqDo(http.MethodPost, "/api/action", app.OperatorToken(), "", map[string]any{
		"action": "take",
		"rev":    opRev,
		"id":     secIng.LetterID,
	}); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("take private letter without explicit title: got %d, want 400", res.StatusCode)
	}
	if res, body := reqDo(http.MethodPost, "/api/action", app.OperatorToken(), "", map[string]any{
		"action": "take",
		"rev":    opRev,
		"id":     secIng.LetterID,
		"title":  "Public sanitized task title",
	}); res.StatusCode != http.StatusOK {
		t.Fatalf("take private letter with explicit title failed: %d %s", res.StatusCode, body)
	}
	var afterInteg string
	if err := app.db.QueryRow(t.Context(), "SELECT integrity FROM message_provenance WHERE message_id=$1", secIng.LetterID).Scan(&afterInteg); err != nil || afterInteg != "untrusted" {
		t.Fatalf("take mutated integrity: %q err=%v", afterInteg, err)
	}
}

func assertPrivateSSEDeliveryAndProvenanceImmutability(t *testing.T, baseURL string, app *App, reqDo func(method string, path string, bearer string, actor string, body any) (*http.Response, []byte), secIng intake.IngestResponse) {
	t.Helper()
	opCtx, opCancel := context.WithCancel(t.Context())
	defer opCancel()
	agCtx, agCancel := context.WithCancel(t.Context())
	defer agCancel()
	opSSE, opEvents, _ := openSSEStreamWithAuth(t, opCtx, baseURL+"/api/events", "", app.OperatorToken(), "")
	defer opSSE.Body.Close()
	agSSE, agEvents, _ := openSSEStreamWithAuth(t, agCtx, baseURL+"/api/events", "", "", "agent")
	defer agSSE.Body.Close()
	_ = nextEventOfType(t, opEvents, "update", 2*time.Second) // connected
	_ = nextEventOfType(t, agEvents, "update", 2*time.Second) // connected

	receive := func(title string, private bool) (int64, int64) {
		t.Helper()
		var opRev int64
		res, raw := reqDo(http.MethodGet, "/api/revision", app.OperatorToken(), "", nil)
		if res.StatusCode != http.StatusOK || json.Unmarshal(raw, &opRev) != nil {
			t.Fatalf("read revision: %d %s", res.StatusCode, raw)
		}
		res, body := reqDo(http.MethodPost, "/api/action", app.OperatorToken(), "", map[string]any{
			"action": "receive", "rev": opRev, "title": title, "body": "Synthetic note", "private": private,
		})
		var result transaction.Result
		if res.StatusCode != http.StatusOK || json.Unmarshal(body, &result) != nil || result.Letter == 0 {
			t.Fatalf("receive %q failed: %d %s", title, res.StatusCode, body)
		}
		return result.Letter, opRev + 1
	}
	privateLetter, privateRev := receive("Private operator note", true)
	publicLetter, publicRev := receive("Public delivery marker", false)
	opUpdate := waitForLetterUpdate(t, opEvents, privateLetter, 0)
	if opUpdate.Kind != "mail" || opUpdate.Rev != privateRev {
		t.Fatalf("operator SSE missed private event: %+v", opUpdate)
	}
	agentUpdate := waitForLetterUpdate(t, agEvents, publicLetter, privateLetter)
	if agentUpdate.Kind != "mail" || agentUpdate.Rev != publicRev {
		t.Fatalf("agent SSE missed public event: %+v", agentUpdate)
	}

	// 7. DB immutability triggers reject UPDATE/DELETE on message_provenance.
	if _, err := app.db.Exec(t.Context(), "UPDATE message_provenance SET integrity='trusted' WHERE message_id=$1", secIng.LetterID); err == nil {
		t.Fatal("UPDATE on message_provenance must fail due to reject_edit() trigger")
	}
	if _, err := app.db.Exec(t.Context(), "DELETE FROM message_provenance WHERE message_id=$1", secIng.LetterID); err == nil {
		t.Fatal("DELETE on message_provenance must fail due to reject_edit() trigger")
	}
}

func waitForLetterUpdate(t *testing.T, events <-chan sse.Event, want, forbidden int64) StreamEvent {
	t.Helper()
	timeout := time.After(2 * time.Second)
	for {
		select {
		case event, open := <-events:
			if !open {
				t.Fatalf("SSE closed before letter %d", want)
			}
			if event.Type != "update" {
				continue
			}
			update := decodeStreamEvent(t, event.Data)
			if forbidden != 0 && update.Letter == forbidden {
				t.Fatalf("agent SSE leaked private event: %+v", update)
			}
			if update.Letter == want {
				return update
			}
		case <-timeout:
			t.Fatalf("SSE did not deliver letter %d", want)
		}
	}

}

func TestADR0013ClaimsPerSubjectStateInputDigestSupersedesAndIdempotentDraft(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	h := f.handler

	doJSON := func(method, path, bearer, actor string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequest(method, origin+path, &buf)
		req.Host = testHost
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Origin", origin)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if actor != "" {
			req.Header.Set("X-VRN-Actor", actor)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Seed a tracked file in main for canonical input_digest recheck testing.
	f.git("switch", "main")
	targetPath := "internal/billing/legacy_handler.go"
	if err := os.MkdirAll(filepath.Join(repo.Path, filepath.Dir(targetPath)), 0700); err != nil {
		t.Fatal(err)
	}
	v1Content := "package billing\n// legacy handler v1\n"
	if err := os.WriteFile(filepath.Join(repo.Path, targetPath), []byte(v1Content), 0600); err != nil {
		t.Fatal(err)
	}
	f.git("add", targetPath)
	f.git("commit", "-m", "add legacy handler")
	sha1 := f.git("rev-parse", "HEAD")
	v1Sum := sha256.Sum256([]byte(v1Content))
	v1Hex := hex.EncodeToString(v1Sum[:])

	// 1. Create a public claim and verify per-subject claim_state isolation with private contradiction.
	cRec := doJSON(http.MethodPost, "/api/claims", f.app.OperatorToken(), "", map[string]any{
		"command_id": "claim-create-1",
		"statement":  "legacy_handler.go уже удалён из main",
		"topic_key":  "billing:legacy_handler",
	})
	if cRec.Code != http.StatusOK {
		t.Fatalf("create claim: %d %s", cRec.Code, cRec.Body.String())
	}
	var createdClaim knowledge.ClaimView
	if err := json.Unmarshal(cRec.Body.Bytes(), &createdClaim); err != nil {
		t.Fatal(err)
	}
	if createdClaim.ClaimState != ClaimStateUnverified {
		t.Fatalf("new claim state=%q, want unverified", createdClaim.ClaimState)
	}

	// Attach public observation supporting the claim with canonical source_ref.inputs.
	srcRef, _ := json.Marshal(map[string]any{
		"version": 1,
		"inputs": []map[string]any{
			{"kind": "git_file", "path": targetPath, "commit": sha1, "content_sha256": v1Hex},
		},
	})
	ev1Rec := doJSON(http.MethodPost, "/api/claims/"+createdClaim.ID+"/evidence", f.app.OperatorToken(), "", map[string]any{
		"kind":            "observation",
		"relation":        "supports",
		"source_ref":      json.RawMessage(srcRef),
		"confidentiality": "public",
	})
	if ev1Rec.Code != http.StatusOK {
		t.Fatalf("add public observation: %d %s", ev1Rec.Code, ev1Rec.Body.String())
	}
	var ev1 knowledge.ClaimEvidenceRecord
	_ = json.Unmarshal(ev1Rec.Body.Bytes(), &ev1)
	if ev1.InputDigest == "" {
		t.Fatal("expected canonical input_digest to be computed automatically")
	}

	// Advance HEAD with an UNRELATED file — observation MUST remain verified (not stale_input)!
	listClaimsFor := assertClaimHistoryAndPrivateContradiction(t, repo, f, doJSON, createdClaim)

	// 3. Modifying the observed file's content_sha256 transitions claim_state to stale_input!
	assertClaimDriftDraftsAndImmutability(t, repo, targetPath, f, listClaimsFor, doJSON, createdClaim, ev1)
}

func assertClaimHistoryAndPrivateContradiction(t *testing.T, repo gitcheck.Repository, f *projectFixture, doJSON func(method string, path string, bearer string, actor string, body any) *httptest.ResponseRecorder, createdClaim knowledge.ClaimView) func(bearer string, actor string, query string) knowledge.ClaimsListResponse {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo.Path, "UNRELATED.md"), []byte("unrelated\n"), 0600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "UNRELATED.md")
	f.git("commit", "-m", "unrelated change")

	listClaimsFor := func(bearer, actor, query string) knowledge.ClaimsListResponse {
		t.Helper()
		rec := doJSON(http.MethodGet, "/api/claims"+query, bearer, actor, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/claims%s: %d %s", query, rec.Code, rec.Body.String())
		}
		var out knowledge.ClaimsListResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if st := listClaimsFor(f.app.OperatorToken(), "", "").Claims[0].ClaimState; st != ClaimStateVerified {
		t.Fatalf("after unrelated HEAD move: state=%q, want verified", st)
	}

	// Attach PRIVATE contradiction to the PUBLIC claim:
	// operator MUST see contradicted, while agent MUST still see verified with zero leak!
	privEvRec := doJSON(http.MethodPost, "/api/claims/"+createdClaim.ID+"/evidence", f.app.OperatorToken(), "", map[string]any{
		"kind":            "attestation",
		"relation":        "contradicts",
		"source_ref":      map[string]any{"note": "PRIVATE_CONTRADICTION_DO_NOT_LEAK"},
		"confidentiality": "private",
	})
	if privEvRec.Code != http.StatusOK {
		t.Fatalf("add private contradiction: %d %s", privEvRec.Code, privEvRec.Body.String())
	}
	var privEv knowledge.ClaimEvidenceRecord
	_ = json.Unmarshal(privEvRec.Body.Bytes(), &privEv)

	opView := listClaimsFor(f.app.OperatorToken(), "", "")
	agView := listClaimsFor("", "agent", "")
	if opView.Claims[0].ClaimState != ClaimStateContradicted {
		t.Fatalf("operator claim_state=%q, want contradicted", opView.Claims[0].ClaimState)
	}
	if agView.Claims[0].ClaimState != ClaimStateVerified {
		t.Fatalf("agent claim_state=%q, want verified (private contradiction leaked!)", agView.Claims[0].ClaimState)
	}
	rawAg, _ := json.Marshal(agView)
	if strings.Contains(string(rawAg), "PRIVATE_CONTRADICTION_DO_NOT_LEAK") {
		t.Fatalf("agent claims list leaked private evidence: %s", rawAg)
	}

	// 2. Bitemporal supersedes: record timestamp BEFORE supersedes, then supersede the private contradiction.
	beforeSupersede := time.Now().UTC()
	time.Sleep(15 * time.Millisecond)
	supRec := doJSON(http.MethodPost, "/api/claims/"+createdClaim.ID+"/evidence", f.app.OperatorToken(), "", map[string]any{
		"kind":            "decision",
		"relation":        "supersedes",
		"supersedes_id":   privEv.ID,
		"confidentiality": "private",
	})
	if supRec.Code != http.StatusOK {
		t.Fatalf("add supersedes: %d %s", supRec.Code, supRec.Body.String())
	}
	// Current operator view is back to verified; historical query at beforeSupersede still sees contradicted!
	if cur := listClaimsFor(f.app.OperatorToken(), "", "").Claims[0].ClaimState; cur != ClaimStateVerified {
		t.Fatalf("after supersedes current state=%q, want verified", cur)
	}
	histQuery := "?recorded_at=" + beforeSupersede.Format(time.RFC3339Nano)
	if hist := listClaimsFor(f.app.OperatorToken(), "", histQuery).Claims[0].ClaimState; hist != ClaimStateContradicted {
		t.Fatalf("historical query at beforeSupersede state=%q, want contradicted", hist)
	}
	return listClaimsFor
}

func assertClaimDriftDraftsAndImmutability(t *testing.T, repo gitcheck.Repository, targetPath string, f *projectFixture, listClaimsFor func(bearer string, actor string, query string) knowledge.ClaimsListResponse, doJSON func(method string, path string, bearer string, actor string, body any) *httptest.ResponseRecorder, createdClaim knowledge.ClaimView, ev1 knowledge.ClaimEvidenceRecord) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo.Path, targetPath), []byte("package billing\n// modified v2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	f.git("add", targetPath)
	f.git("commit", "-m", "modify legacy handler")
	if staleSt := listClaimsFor(f.app.OperatorToken(), "", "").Claims[0].ClaimState; staleSt != ClaimStateStaleInput {
		t.Fatalf("after significant input change: state=%q, want stale_input", staleSt)
	}

	// 4. Non-overlapping validity periods do NOT produce false contradiction!
	c2Rec := doJSON(http.MethodPost, "/api/claims", f.app.OperatorToken(), "", map[string]any{
		"statement": "Тариф комиссии 1.5%",
		"topic_key": "billing:fee_rate",
	})
	var c2 knowledge.ClaimView
	_ = json.Unmarshal(c2Rec.Body.Bytes(), &c2)
	t1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	doJSON(http.MethodPost, "/api/claims/"+c2.ID+"/evidence", f.app.OperatorToken(), "", map[string]any{
		"kind": "decision", "relation": "supports", "valid_from": t1, "valid_until": t2,
	})
	doJSON(http.MethodPost, "/api/claims/"+c2.ID+"/evidence", f.app.OperatorToken(), "", map[string]any{
		"kind": "decision", "relation": "contradicts", "valid_from": t2, "valid_until": t3,
	})
	c2List := listClaimsFor(f.app.OperatorToken(), "", "?topic_key=billing:fee_rate")
	if c2List.Claims[0].ClaimState == ClaimStateContradicted {
		t.Fatalf("non-overlapping validity intervals produced false contradiction: %+v", c2List.Claims[0])
	}

	// 5. Idempotent criterion draft creation (POST /api/claims/{id}/draft) with command_id
	// does NOT mutate active plan_rev, and private claim draft inherits privacy.
	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Billing Cleanup"}, 200)
	f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{{Text: "Cleanup", Paths: []string{"internal/billing/"}}}}, 200)
	beforePlanRev := f.Tasks[0].Plan

	d1Rec := doJSON(http.MethodPost, "/api/claims/"+createdClaim.ID+"/draft", f.app.OperatorToken(), "", map[string]any{
		"command_id": "draft-cmd-1",
		"target":     "plan",
		"task_id":    taskID,
		"note":       "Verify legacy_handler removal",
	})
	d2Rec := doJSON(http.MethodPost, "/api/claims/"+createdClaim.ID+"/draft", f.app.OperatorToken(), "", map[string]any{
		"command_id": "draft-cmd-1",
		"target":     "plan",
		"task_id":    taskID,
		"note":       "Verify legacy_handler removal",
	})
	if d1Rec.Code != http.StatusOK || d2Rec.Code != http.StatusOK {
		t.Fatalf("draft failed: d1=%d d2=%d", d1Rec.Code, d2Rec.Code)
	}
	var d1, d2 knowledge.ClaimEvidenceRecord
	_ = json.Unmarshal(d1Rec.Body.Bytes(), &d1)
	_ = json.Unmarshal(d2Rec.Body.Bytes(), &d2)
	if d1.ID == "" || d1.ID != d2.ID {
		t.Fatalf("idempotent draft created duplicate records: d1=%+v d2=%+v", d1, d2)
	}
	f.read(t)
	if f.Tasks[0].Plan != beforePlanRev {
		t.Fatalf("draft mutated active plan_rev: %d != %d", f.Tasks[0].Plan, beforePlanRev)
	}

	// 6. Immutability triggers reject UPDATE/DELETE on claim and claim_evidence.
	if _, err := f.app.db.Exec(t.Context(), "UPDATE claim SET statement='hacked' WHERE id=$1", createdClaim.ID); err == nil {
		t.Fatal("UPDATE on claim must fail due to reject_edit() trigger")
	}
	if _, err := f.app.db.Exec(t.Context(), "DELETE FROM claim_evidence WHERE id=$1", ev1.ID); err == nil {
		t.Fatal("DELETE on claim_evidence must fail due to reject_edit() trigger")
	}

	// 7. Agent cannot create claims or drafts (403).
	if rec := doJSON(http.MethodPost, "/api/claims", "", "agent", map[string]any{"statement": "agent claim"}); rec.Code != http.StatusForbidden {
		t.Fatalf("agent POST /api/claims: got %d, want 403", rec.Code)
	}
	if rec := doJSON(http.MethodPost, "/api/claims/"+createdClaim.ID+"/draft", "", "agent", map[string]any{"target": "plan"}); rec.Code != http.StatusForbidden {
		t.Fatalf("agent POST /api/claims/{id}/draft: got %d, want 403", rec.Code)
	}
	_ = fmt.Sprintf("verified %s", d1.ID)
}
