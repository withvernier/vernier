package artifacts

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestUploadCannotSelectMergeLimits(t *testing.T) {
	var req createRequest
	err := json.Unmarshal([]byte(`{"run_id":12,"tree_sha":"0123456789012345678901234567890123456789","kind":"command_log","group_key":"l4-merge-check","provenance":"harness_captured","media_type":"Text/Plain; charset=utf-8","content_text":"password=x","caption":"user@example.org","merge_log":true}`), &req)
	if err != nil {
		t.Fatal(err)
	}
	in, err := validatePayload(req)
	if err != nil {
		t.Fatal(err)
	}
	if in.ApplyMergeLimits != nil || in.MediaType != "text/plain" {
		t.Fatalf("unexpected upload policy for %s", in.GroupKey)
	}
	clean, err := in.Scrubbed(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if string(clean.Data) != "password=[REDACTED:secret]" || clean.Caption != "[REDACTED:email]" {
		t.Fatalf("unexpected scrubbed fields: %q, %q", clean.Data, clean.Caption)
	}
}

func TestUploadRejectsMixedOrInvalidContent(t *testing.T) {
	req := createRequest{TaskKey: "VRN-1", PartKey: "R1", TreeSHA: strings.Repeat("a", 40), Kind: "http_trace", MediaType: "application/json", ContentText: "{}", ContentBase64: "e30="}
	if _, err := validatePayload(req); err == nil {
		t.Fatal("accepted two content representations")
	}
	req.ContentBase64 = ""
	req.ContentText = "{"
	if _, err := validatePayload(req); err == nil {
		t.Fatal("accepted malformed JSON")
	}
	req.ContentText = "{}"
	if _, err := validatePayload(req); err != nil {
		t.Fatal(err)
	}
}
