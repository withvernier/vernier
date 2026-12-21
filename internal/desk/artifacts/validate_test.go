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

func TestUploadTaskKeyPrefixes(t *testing.T) {
	base := createRequest{
		PartKey:     "R1",
		TreeSHA:     strings.Repeat("b", 40),
		Kind:        "command_log",
		MediaType:   "text/plain",
		ContentText: "ok",
	}
	for raw, want := range map[string]string{
		"VRN-12":    "VRN-12",
		"RINT-42":   "RINT-42",
		" proj2-7 ": "PROJ2-7",
	} {
		req := base
		req.TaskKey = raw
		in, err := validatePayload(req)
		if err != nil {
			t.Fatalf("validatePayload(%q): %v", raw, err)
		}
		if in.TaskKey != want {
			t.Fatalf("validatePayload(%q).TaskKey = %q, want %q", raw, in.TaskKey, want)
		}
	}
	for _, bad := range []string{"A-1", "1ABC-2", "ABCDEFGHIJK-1", "VRN-0", "VRN-01", "RINT-0", "BAD_KEY-1"} {
		req := base
		req.TaskKey = bad
		if _, err := validatePayload(req); err == nil {
			t.Errorf("validatePayload(%q) accepted invalid task_key", bad)
		}
	}
}
