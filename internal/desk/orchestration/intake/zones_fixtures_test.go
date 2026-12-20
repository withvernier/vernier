package intake_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"vernier/internal/desk/knowledge"
)

func assertZoneBlobDeduplicationAndReadback(t *testing.T, doReq func(method string, path string, body any) *httptest.ResponseRecorder) (string, knowledge.BlobCreateResponse) {
	t.Helper()
	confirmedPayload := []byte("confirmed architecture specification payload")
	wantSum := sha256.Sum256(confirmedPayload)
	wantSHA := hex.EncodeToString(wantSum[:])

	rec1 := doReq(http.MethodPost, "/api/blobs", map[string]any{
		"data_base64":     base64.StdEncoding.EncodeToString(confirmedPayload),
		"media_type":      "text/markdown",
		"expected_sha256": wantSHA,
	})
	if rec1.Code != http.StatusOK {
		t.Fatalf("POST /api/blobs first: got %d body=%s", rec1.Code, rec1.Body.String())
	}
	var blob1 knowledge.BlobCreateResponse
	if err := json.Unmarshal(rec1.Body.Bytes(), &blob1); err != nil {
		t.Fatal(err)
	}
	if blob1.SHA256 != wantSHA || blob1.Deduplicated || blob1.SizeBytes != int64(len(confirmedPayload)) {
		t.Fatalf("unexpected first blob response: %+v", blob1)
	}

	rec2 := doReq(http.MethodPost, "/api/blobs", map[string]any{
		"data_base64": base64.StdEncoding.EncodeToString(confirmedPayload),
		"media_type":  "text/markdown",
	})
	if rec2.Code != http.StatusOK {
		t.Fatalf("POST /api/blobs second: got %d body=%s", rec2.Code, rec2.Body.String())
	}
	var blob2 knowledge.BlobCreateResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &blob2); err != nil {
		t.Fatal(err)
	}
	if blob2.SHA256 != wantSHA || !blob2.Deduplicated {
		t.Fatalf("expected deduplicated=true and same sha256, got %+v", blob2)
	}

	// GET /api/blobs/{sha256} returns exact base64 content.
	getBlobRec := doReq(http.MethodGet, "/api/blobs/"+wantSHA, nil)
	if getBlobRec.Code != http.StatusOK {
		t.Fatalf("GET /api/blobs/%s: got %d body=%s", wantSHA, getBlobRec.Code, getBlobRec.Body.String())
	}
	var gotBlob knowledge.BlobGetResponse
	if err := json.Unmarshal(getBlobRec.Body.Bytes(), &gotBlob); err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.StdEncoding.DecodeString(gotBlob.DataBase64)
	if err != nil || !bytes.Equal(decoded, confirmedPayload) {
		t.Fatalf("blob round-trip mismatch: decoded=%q err=%v", string(decoded), err)
	}

	// Bad expected_sha256 -> 400; missing blob -> 404.
	badSHA := doReq(http.MethodPost, "/api/blobs", map[string]any{
		"data":            "hello",
		"expected_sha256": strings.Repeat("0", 64),
	})
	if badSHA.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on mismatched sha, got %d", badSHA.Code)
	}
	missingBlob := doReq(http.MethodGet, "/api/blobs/"+strings.Repeat("f", 64), nil)
	if missingBlob.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on missing blob, got %d", missingBlob.Code)
	}

	// Store a second blob used ONLY by private zone (must NEVER leak into Team Hub snapshot).
	privBlobRec := doReq(http.MethodPost, "/api/blobs", map[string]any{
		"data":       "top-secret-private-mail-attachment",
		"media_type": "text/plain",
	})
	if privBlobRec.Code != http.StatusOK {
		t.Fatalf("POST private blob: %d %s", privBlobRec.Code, privBlobRec.Body.String())
	}
	var privBlob knowledge.BlobCreateResponse
	if err := json.Unmarshal(privBlobRec.Body.Bytes(), &privBlob); err != nil {
		t.Fatal(err)
	}
	return wantSHA, privBlob
}
