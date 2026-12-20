package search_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
)

func claimTestDoJSON(t *testing.T, h http.Handler, method, path, bearer, actor string, body any) *httptest.ResponseRecorder {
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

func TestClaimsDeletedGitFileMarksStaleInput(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	h := f.handler
	opToken := f.app.OperatorToken()

	f.git("switch", "main")
	targetPath := "internal/billing/obsolete.go"
	if err := os.MkdirAll(filepath.Join(repo.Path, filepath.Dir(targetPath)), 0o700); err != nil {
		t.Fatal(err)
	}
	content := "package billing\n// obsolete\n"
	if err := os.WriteFile(filepath.Join(repo.Path, targetPath), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	f.git("add", targetPath)
	f.git("commit", "-m", "add obsolete.go")
	sha1 := f.git("rev-parse", "HEAD")
	sum := sha256.Sum256([]byte(content))
	contentHex := hex.EncodeToString(sum[:])

	cRec := claimTestDoJSON(t, h, http.MethodPost, "/api/claims", opToken, "", map[string]any{
		"statement": "obsolete.go is still present",
		"topic_key": "billing:obsolete",
	})
	if cRec.Code != http.StatusOK {
		t.Fatalf("create claim: %d %s", cRec.Code, cRec.Body.String())
	}
	var claim knowledge.ClaimView
	if err := json.Unmarshal(cRec.Body.Bytes(), &claim); err != nil {
		t.Fatal(err)
	}

	srcRef, _ := json.Marshal(map[string]any{
		"version": 1,
		"inputs": []map[string]any{
			{"kind": "git_file", "path": targetPath, "commit": sha1, "content_sha256": contentHex},
		},
	})
	evRec := claimTestDoJSON(t, h, http.MethodPost, "/api/claims/"+claim.ID+"/evidence", opToken, "", map[string]any{
		"kind":       "observation",
		"relation":   "supports",
		"source_ref": json.RawMessage(srcRef),
	})
	if evRec.Code != http.StatusOK {
		t.Fatalf("add evidence: %d %s", evRec.Code, evRec.Body.String())
	}

	listClaims := func() knowledge.ClaimsListResponse {
		t.Helper()
		rec := claimTestDoJSON(t, h, http.MethodGet, "/api/claims?topic_key=billing:obsolete", opToken, "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/claims: %d %s", rec.Code, rec.Body.String())
		}
		var out knowledge.ClaimsListResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	if got := listClaims().Claims[0].ClaimState; got != ClaimStateVerified {
		t.Fatalf("before deletion state = %q, want %q", got, ClaimStateVerified)
	}

	// Delete the backing git_file at HEAD -> claim MUST transition to stale_input!
	f.git("rm", targetPath)
	f.git("commit", "-m", "delete obsolete.go")

	afterDelete := listClaims().Claims[0]
	if afterDelete.ClaimState != ClaimStateStaleInput {
		t.Fatalf("after deleting git_file: state = %q, want %q", afterDelete.ClaimState, ClaimStateStaleInput)
	}
	if len(afterDelete.Evidence) != 1 || !afterDelete.Evidence[0].Stale {
		t.Fatalf("expected observation evidence to be marked stale after deletion: %+v", afterDelete.Evidence)
	}

	// Distinguish Git unavailability from file deletion: when repo is unreachable,
	// observation is NOT marked stale (existing history preserved).
	brokenRepo := repo
	brokenRepo.Path = filepath.Join(t.TempDir(), "nonexistent-git-dir")
	f.app.repos[f.app.project] = brokenRepo
	defer func() { f.app.repos[f.app.project] = repo }()

	if got := listClaims().Claims[0].ClaimState; got != ClaimStateVerified {
		t.Fatalf("when git is unavailable: state = %q, want %q (preserve history)", got, ClaimStateVerified)
	}
}

func TestClaimsCriterionDraftDoesNotVerifyUnverifiedClaim(t *testing.T) {
	f := newProjectFixture(t)
	h := f.handler
	opToken := f.app.OperatorToken()

	cRec := claimTestDoJSON(t, h, http.MethodPost, "/api/claims", opToken, "", map[string]any{
		"statement": "Unverified claim promoted to criterion draft",
		"topic_key": "draft:epistemic",
	})
	if cRec.Code != http.StatusOK {
		t.Fatalf("create claim: %d %s", cRec.Code, cRec.Body.String())
	}
	var claim knowledge.ClaimView
	if err := json.Unmarshal(cRec.Body.Bytes(), &claim); err != nil {
		t.Fatal(err)
	}
	if claim.ClaimState != ClaimStateUnverified {
		t.Fatalf("initial state = %q, want %q", claim.ClaimState, ClaimStateUnverified)
	}

	dRec := claimTestDoJSON(t, h, http.MethodPost, "/api/claims/"+claim.ID+"/draft", opToken, "", map[string]any{
		"command_id": "draft-unverified-1",
		"target":     "plan",
		"note":       "Draft criterion from unverified claim",
	})
	if dRec.Code != http.StatusOK {
		t.Fatalf("POST /api/claims/{id}/draft: %d %s", dRec.Code, dRec.Body.String())
	}

	listRec := claimTestDoJSON(t, h, http.MethodGet, "/api/claims?topic_key=draft:epistemic", opToken, "", nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/claims: %d %s", listRec.Code, listRec.Body.String())
	}
	var out knowledge.ClaimsListResponse
	if err := json.Unmarshal(listRec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Claims) != 1 {
		t.Fatalf("expected 1 claim, got %d", len(out.Claims))
	}
	if len(out.Claims[0].Evidence) != 1 {
		t.Fatalf("expected draft evidence row to be preserved for audit, got %+v", out.Claims[0].Evidence)
	}
	if out.Claims[0].ClaimState != ClaimStateUnverified {
		t.Fatalf("creating criterion draft flipped claim_state to %q, want %q", out.Claims[0].ClaimState, ClaimStateUnverified)
	}
}

func TestClaimsUntrustedEvidenceCannotVerifyClaim(t *testing.T) {
	f := newProjectFixture(t)
	h := f.handler
	opToken := f.app.OperatorToken()

	cRec := claimTestDoJSON(t, h, http.MethodPost, "/api/claims", opToken, "", map[string]any{
		"statement": "Claim with untrusted supporting evidence only",
		"topic_key": "trust:epistemic",
	})
	if cRec.Code != http.StatusOK {
		t.Fatalf("create claim: %d %s", cRec.Code, cRec.Body.String())
	}
	var claim knowledge.ClaimView
	if err := json.Unmarshal(cRec.Body.Bytes(), &claim); err != nil {
		t.Fatal(err)
	}

	// Add an untrusted supporting evidence record (non-operator principal records integrity='untrusted').
	ev, err := claimsFor(f.app).AddClaimEvidence(t.Context(), deskkit.Principal{ID: "agent:bot", Role: RoleAgent}, claim.ID, knowledge.ClaimEvidenceCreateRequest{
		Kind:      "attestation",
		Relation:  "supports",
		SourceRef: json.RawMessage(`{"note":"external untrusted claim"}`),
	})
	if err != nil {
		t.Fatalf("addClaimEvidence untrusted failed: %v", err)
	}
	if ev.Integrity != "untrusted" {
		t.Fatalf("expected untrusted integrity, got %q", ev.Integrity)
	}

	listRec := claimTestDoJSON(t, h, http.MethodGet, "/api/claims?topic_key=trust:epistemic", opToken, "", nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/claims: %d %s", listRec.Code, listRec.Body.String())
	}
	var out knowledge.ClaimsListResponse
	if err := json.Unmarshal(listRec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Claims) != 1 {
		t.Fatalf("expected 1 claim, got %d", len(out.Claims))
	}
	if out.Claims[0].ClaimState != ClaimStateUnverified {
		t.Fatalf("untrusted evidence verified claim! got state = %q, want %q", out.Claims[0].ClaimState, ClaimStateUnverified)
	}
}

func TestClaimsBatchedGitSnapshotMultipleClaims(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	h := f.handler
	opToken := f.app.OperatorToken()

	f.git("switch", "main")
	write := func(rel, body string) string {
		t.Helper()
		full := filepath.Join(repo.Path, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(body))
		return hex.EncodeToString(sum[:])
	}

	freshHex := write("internal/batch/fresh.go", "package batch\n// fresh\n")
	modHex := write("internal/batch/modified.go", "package batch\n// v1\n")
	delHex := write("internal/batch/deleted.go", "package batch\n// gone\n")
	f.git("add", "internal/batch")
	f.git("commit", "-m", "seed batch files")
	sha1 := f.git("rev-parse", "HEAD")

	addClaimWithFile := func(topic, relPath, digestHex string) {
		t.Helper()
		cRec := claimTestDoJSON(t, h, http.MethodPost, "/api/claims", opToken, "", map[string]any{
			"statement": "Observation for " + relPath,
			"topic_key": topic,
		})
		if cRec.Code != http.StatusOK {
			t.Fatalf("create claim %s: %d %s", topic, cRec.Code, cRec.Body.String())
		}
		var claim knowledge.ClaimView
		_ = json.Unmarshal(cRec.Body.Bytes(), &claim)
		srcRef, _ := json.Marshal(map[string]any{
			"version": 1,
			"inputs": []map[string]any{
				{"kind": "git_file", "path": relPath, "commit": sha1, "content_sha256": digestHex},
			},
		})
		evRec := claimTestDoJSON(t, h, http.MethodPost, "/api/claims/"+claim.ID+"/evidence", opToken, "", map[string]any{
			"kind":       "observation",
			"relation":   "supports",
			"source_ref": json.RawMessage(srcRef),
		})
		if evRec.Code != http.StatusOK {
			t.Fatalf("add evidence %s: %d %s", topic, evRec.Code, evRec.Body.String())
		}
	}

	addClaimWithFile("batch:fresh", "internal/batch/fresh.go", freshHex)
	addClaimWithFile("batch:modified", "internal/batch/modified.go", modHex)
	addClaimWithFile("batch:deleted", "internal/batch/deleted.go", delHex)

	// Modify one file and delete another in a new commit.
	write("internal/batch/modified.go", "package batch\n// v2\n")
	f.git("add", "internal/batch/modified.go")
	f.git("rm", "internal/batch/deleted.go")
	f.git("commit", "-m", "modify one and delete one")

	rec := claimTestDoJSON(t, h, http.MethodGet, "/api/claims", opToken, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/claims: %d %s", rec.Code, rec.Body.String())
	}
	var out knowledge.ClaimsListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	states := make(map[string]string, len(out.Claims))
	for _, c := range out.Claims {
		states[c.TopicKey] = c.ClaimState
	}
	if states["batch:fresh"] != ClaimStateVerified {
		t.Fatalf("batch:fresh state = %q, want %q", states["batch:fresh"], ClaimStateVerified)
	}
	if states["batch:modified"] != ClaimStateStaleInput {
		t.Fatalf("batch:modified state = %q, want %q", states["batch:modified"], ClaimStateStaleInput)
	}
	if states["batch:deleted"] != ClaimStateStaleInput {
		t.Fatalf("batch:deleted state = %q, want %q", states["batch:deleted"], ClaimStateStaleInput)
	}
}
