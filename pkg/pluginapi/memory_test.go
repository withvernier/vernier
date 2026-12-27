package pluginapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
)

const (
	testMemoryBank      = "/v1/default/banks/vrn-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef-worker"
	testMemoryDocID1    = "a1b2c3d4e5f60123456789abcdef0123456789abcdef0123456789abcdef0123"
	testMemoryDocID2    = "f6e5d4c3b2a10123456789abcdef0123456789abcdef0123456789abcdef4567"
	testMemorySourceTag = "vrn-source-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

func boolPtr(v bool) *bool { return &v }

func syntheticTestGHPToken() string {
	return "ghp_" + "1234567890abcdefghijklmnopqrstuvwxyzABCD"
}

func syntheticTestAnthropicKey() string {
	return strings.Join([]string{"sk", "ant", "api03", "1234567890abcdefghijklmno"}, "-")
}

func syntheticTestAWSKey() string {
	return "AKIA" + "IOSFODNN7EXAMPLE"
}

func TestMemoryCapabilityRegistrationAndManifest(t *testing.T) {
	if !IsKnownCapability(CapabilityMemoryIndex) {
		t.Fatalf("expected IsKnownCapability(%q) = true", CapabilityMemoryIndex)
	}
	if err := ValidateCapability(CapabilityMemoryIndex); err != nil {
		t.Fatalf("ValidateCapability(%q): %v", CapabilityMemoryIndex, err)
	}
	if !IsKnownCapability(CapabilityDocumentExtract) || !IsKnownCapability(CapabilityResearchSearch) || !IsKnownCapability(CapabilityCommentPublish) {
		t.Fatal("existing built-in capabilities must remain registered in IsKnownCapability")
	}
	if MethodMemoryRank != "memory/rank" || MethodMemoryRetain != "memory/retain" || MethodMemoryInvalidate != "memory/invalidate" {
		t.Fatalf("unexpected memory method names: %q, %q, %q", MethodMemoryRank, MethodMemoryRetain, MethodMemoryInvalidate)
	}

	m := Manifest{
		ManifestVersion: ManifestVersionV1,
		ID:              "vrn-plugin-hindsight",
		Name:            "Vernier Hindsight Memory Index",
		Version:         "1.0.0",
		Capabilities:    []Capability{CapabilityMemoryIndex},
		Permissions: Permissions{
			Secrets: []string{"api_key"},
		},
		ConfigSchema: ConfigSchema{
			Fields: []ConfigField{
				{Name: "base_url", Type: FieldTypeURL, Required: true},
				{Name: "api_key", Type: FieldTypeString, Secret: true},
			},
		},
		MinProtocol: ProtocolVersion,
		MaxProtocol: ProtocolVersion,
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Manifest.Validate: %v", err)
	}
}

func TestMemoryCapabilityRankValidation(t *testing.T) {
	validCases := []MemoryRankParams{
		{
			Bank: testMemoryBank,
		},
		{
			Bank:        "vrn-bank-local",
			Query:       "project decisions, work in progress, and lessons from prior runs",
			DocumentIDs: []string{testMemoryDocID1, testMemoryDocID2},
			Tags:        []string{"vrn-active"},
			TagsMatch:   "all_strict",
			Budget:      "low",
			MaxTokens:   1024,
		},
	}
	for i, tc := range validCases {
		if err := tc.Validate(); err != nil {
			t.Fatalf("valid case[%d] failed: %v", i, err)
		}
		raw, err := json.Marshal(tc)
		if err != nil {
			t.Fatalf("marshal[%d]: %v", i, err)
		}
		parsed, err := ParseMemoryRankParams(raw)
		if err != nil || parsed.Bank != tc.Bank {
			t.Fatalf("ParseMemoryRankParams[%d] = (%+v, %v)", i, parsed, err)
		}
	}

	tooManyDocs := make([]string, MaxMemoryRankCandidates+1)
	for i := range tooManyDocs {
		tooManyDocs[i] = fmt.Sprintf("%064x", i+1)
	}
	tooManyTags := make([]string, MaxMemoryTags+1)
	for i := range tooManyTags {
		tooManyTags[i] = fmt.Sprintf("vrn-tag-%d", i)
	}

	invalidParams := []struct {
		name string
		p    MemoryRankParams
	}{
		{"empty bank", MemoryRankParams{}},
		{"whitespace bank", MemoryRankParams{Bank: "   "}},
		{"untrimmed bank", MemoryRankParams{Bank: " " + testMemoryBank}},
		{"traversal bank", MemoryRankParams{Bank: "/v1/default/../banks/vrn-1"}},
		{"dotdot bank", MemoryRankParams{Bank: ".."}},
		{"trailing slash bank", MemoryRankParams{Bank: testMemoryBank + "/"}},
		{"double slash bank", MemoryRankParams{Bank: "/v1//banks/vrn-1"}},
		{"scheme in bank", MemoryRankParams{Bank: "https://example.com/v1/banks/vrn-1"}},
		{"query in bank", MemoryRankParams{Bank: testMemoryBank + "?admin=1"}},
		{"percent in bank", MemoryRankParams{Bank: "/v1/banks/%2e%2e"}},
		{"nul in bank", MemoryRankParams{Bank: testMemoryBank + "\x00"}},
		{"oversized bank", MemoryRankParams{Bank: "/v1/" + strings.Repeat("a", MaxMemoryBankBytes)}},
		{"oversized query", MemoryRankParams{Bank: testMemoryBank, Query: strings.Repeat("q", MaxMemoryQueryBytes+1)}},
		{"nul in query", MemoryRankParams{Bank: testMemoryBank, Query: "bad\x00query"}},
		{"short document_id", MemoryRankParams{Bank: testMemoryBank, DocumentIDs: []string{"abc123"}}},
		{"uppercase document_id", MemoryRankParams{Bank: testMemoryBank, DocumentIDs: []string{strings.ToUpper(testMemoryDocID1)}}},
		{"non-hex document_id", MemoryRankParams{Bank: testMemoryBank, DocumentIDs: []string{strings.Repeat("z", 64)}}},
		{"duplicate document_id", MemoryRankParams{Bank: testMemoryBank, DocumentIDs: []string{testMemoryDocID1, testMemoryDocID1}}},
		{"too many document_ids", MemoryRankParams{Bank: testMemoryBank, DocumentIDs: tooManyDocs}},
		{"invalid tag uppercase", MemoryRankParams{Bank: testMemoryBank, Tags: []string{"VRN-Active"}}},
		{"duplicate tag", MemoryRankParams{Bank: testMemoryBank, Tags: []string{"vrn-active", "vrn-active"}}},
		{"too many tags", MemoryRankParams{Bank: testMemoryBank, Tags: tooManyTags}},
		{"invalid tags_match", MemoryRankParams{Bank: testMemoryBank, TagsMatch: "all strict!"}},
		{"invalid budget", MemoryRankParams{Bank: testMemoryBank, Budget: "HIGH!"}},
		{"negative max_tokens", MemoryRankParams{Bank: testMemoryBank, MaxTokens: -1}},
		{"excessive max_tokens", MemoryRankParams{Bank: testMemoryBank, MaxTokens: MaxMemoryTokensLimit + 1}},
	}
	for _, tc := range invalidParams {
		if err := tc.p.Validate(); !errors.Is(err, ErrInvalidMemoryParams) {
			t.Fatalf("%s: got %v, want ErrInvalidMemoryParams", tc.name, err)
		}
	}

	if _, err := ParseMemoryRankParams([]byte(`{"bank":"vrn-bank","unknown":true}`)); !errors.Is(err, ErrInvalidMemoryParams) {
		t.Fatalf("unknown JSON field: got %v, want ErrInvalidMemoryParams", err)
	}

	// Valid rank results (empty slice and non-empty slice).
	for _, raw := range []string{
		`{"document_ids":[]}`,
		fmt.Sprintf(`{"document_ids":[%q,%q]}`, testMemoryDocID2, testMemoryDocID1),
	} {
		if _, err := ParseMemoryRankResult([]byte(raw)); err != nil {
			t.Fatalf("ParseMemoryRankResult(%s): %v", raw, err)
		}
	}

	// Reject missing document_ids, forged free text, unknown fields, oversized slices, and leaked secrets.
	badRankResults := []struct {
		name       string
		raw        string
		wantSecret bool
	}{
		{"missing document_ids", `{}`, false},
		{"null document_ids", `{"document_ids":null}`, false},
		{"forged text field", fmt.Sprintf(`{"document_ids":[%q],"text":"forged"}`, testMemoryDocID1), false},
		{"non-sha256 document_id", `{"document_ids":["not-a-sha256"]}`, false},
		{"leaked secret key in json", fmt.Sprintf(`{"document_ids":[%q],"api_key":"test-secret"}`, testMemoryDocID1), true},
		{"leaked bearer token", `{"document_ids":["Bearer secret-api-token-value-123456"]}`, true},
		{"leaked github pat", fmt.Sprintf(`{"document_ids":[%q]}`, syntheticTestGHPToken()), true},
	}
	for _, tc := range badRankResults {
		_, err := ParseMemoryRankResult([]byte(tc.raw))
		if !errors.Is(err, ErrInvalidMemoryResult) {
			t.Fatalf("%s: got %v, want ErrInvalidMemoryResult", tc.name, err)
		}
		if tc.wantSecret && !errors.Is(err, ErrMemorySecretDetected) {
			t.Fatalf("%s: got %v, want ErrMemorySecretDetected", tc.name, err)
		}
	}
}

func TestMemoryCapabilityRetainValidation(t *testing.T) {
	valid := MemoryRetainParams{
		Bank:              testMemoryBank,
		DocumentID:        testMemoryDocID1,
		Content:           "Verified public episode summary for shared context",
		Tags:              []string{"vrn-active", testMemorySourceTag},
		ObservationScopes: "combined",
		Async:             boolPtr(true),
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid MemoryRetainParams: %v", err)
	}
	raw, err := json.Marshal(valid)
	if err != nil {
		t.Fatalf("Marshal MemoryRetainParams: %v", err)
	}
	parsed, err := ParseMemoryRetainParams(raw)
	if err != nil || parsed.DocumentID != valid.DocumentID || parsed.Async == nil || !*parsed.Async {
		t.Fatalf("ParseMemoryRetainParams = (%+v, %v)", parsed, err)
	}

	invalidCases := []struct {
		name   string
		mutate func(*MemoryRetainParams)
	}{
		{"empty bank", func(p *MemoryRetainParams) { p.Bank = "" }},
		{"traversal bank", func(p *MemoryRetainParams) { p.Bank = "/v1/../secret" }},
		{"empty document_id", func(p *MemoryRetainParams) { p.DocumentID = "" }},
		{"bad document_id", func(p *MemoryRetainParams) { p.DocumentID = "12345" }},
		{"uppercase document_id", func(p *MemoryRetainParams) { p.DocumentID = strings.ToUpper(testMemoryDocID1) }},
		{"empty content", func(p *MemoryRetainParams) { p.Content = "   " }},
		{"nul in content", func(p *MemoryRetainParams) { p.Content = "hello\x00world" }},
		{"oversized content", func(p *MemoryRetainParams) { p.Content = strings.Repeat("a", MaxMemoryContentBytes+1) }},
		{"empty tags", func(p *MemoryRetainParams) { p.Tags = nil }},
		{"missing source_tag", func(p *MemoryRetainParams) { p.Tags = []string{"vrn-active"} }},
		{"malformed source_tag", func(p *MemoryRetainParams) { p.Tags = []string{"vrn-active", "vrn-source-nothex"} }},
		{"duplicate tags", func(p *MemoryRetainParams) { p.Tags = []string{testMemorySourceTag, testMemorySourceTag} }},
		{"oversized tag", func(p *MemoryRetainParams) {
			p.Tags = []string{testMemorySourceTag, "vrn-" + strings.Repeat("t", MaxMemoryTagBytes)}
		}},
		{"invalid observation_scopes", func(p *MemoryRetainParams) { p.ObservationScopes = "bad scope!" }},
	}
	for _, tc := range invalidCases {
		cand := valid
		cand.Tags = append([]string(nil), valid.Tags...)
		tc.mutate(&cand)
		if err := cand.Validate(); !errors.Is(err, ErrInvalidMemoryParams) {
			t.Fatalf("%s: got %v, want ErrInvalidMemoryParams", tc.name, err)
		}
	}

	if _, err := ParseMemoryRetainParams([]byte(`{"bank":"b","extra":1}`)); !errors.Is(err, ErrInvalidMemoryParams) {
		t.Fatalf("unknown field: got %v, want ErrInvalidMemoryParams", err)
	}

	if res, err := ParseMemoryRetainResult([]byte(`{"retained":true}`)); err != nil || !res.Retained {
		t.Fatalf("ParseMemoryRetainResult valid = (%+v, %v)", res, err)
	}
	if _, err := ParseMemoryRetainResult([]byte(`{"retained":false}`)); !errors.Is(err, ErrInvalidMemoryResult) {
		t.Fatalf("retained=false: got %v, want ErrInvalidMemoryResult", err)
	}
	if _, err := ParseMemoryRetainResult([]byte(fmt.Sprintf(`{"retained":true,"secret":%q}`, syntheticTestAnthropicKey()))); !errors.Is(err, ErrMemorySecretDetected) {
		t.Fatalf("secret in retain result: got %v, want ErrMemorySecretDetected", err)
	}
}

func TestMemoryCapabilityInvalidateValidation(t *testing.T) {
	valid := MemoryInvalidateParams{
		Bank:      testMemoryBank,
		SourceTag: testMemorySourceTag,
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid MemoryInvalidateParams: %v", err)
	}
	raw, err := json.Marshal(valid)
	if err != nil {
		t.Fatalf("Marshal MemoryInvalidateParams: %v", err)
	}
	parsed, err := ParseMemoryInvalidateParams(raw)
	if err != nil || parsed != valid {
		t.Fatalf("ParseMemoryInvalidateParams = (%+v, %v)", parsed, err)
	}

	invalidCases := []struct {
		name string
		p    MemoryInvalidateParams
	}{
		{"empty bank", MemoryInvalidateParams{SourceTag: testMemorySourceTag}},
		{"traversal bank", MemoryInvalidateParams{Bank: "../bank", SourceTag: testMemorySourceTag}},
		{"empty source_tag", MemoryInvalidateParams{Bank: testMemoryBank}},
		{"wrong prefix source_tag", MemoryInvalidateParams{Bank: testMemoryBank, SourceTag: "vrn-active"}},
		{"short hash source_tag", MemoryInvalidateParams{Bank: testMemoryBank, SourceTag: "vrn-source-1234"}},
		{"uppercase hash source_tag", MemoryInvalidateParams{Bank: testMemoryBank, SourceTag: "vrn-source-" + strings.Repeat("A", 64)}},
		{"non-hex hash source_tag", MemoryInvalidateParams{Bank: testMemoryBank, SourceTag: "vrn-source-" + strings.Repeat("g", 64)}},
	}
	for _, tc := range invalidCases {
		if err := tc.p.Validate(); !errors.Is(err, ErrInvalidMemoryParams) {
			t.Fatalf("%s: got %v, want ErrInvalidMemoryParams", tc.name, err)
		}
	}

	if res, err := ParseMemoryInvalidateResult([]byte(`{"invalidated":0}`)); err != nil || res.Invalidated != 0 {
		t.Fatalf("ParseMemoryInvalidateResult(0) = (%+v, %v)", res, err)
	}
	if res, err := ParseMemoryInvalidateResult([]byte(`{"invalidated":3}`)); err != nil || res.Invalidated != 3 {
		t.Fatalf("ParseMemoryInvalidateResult(3) = (%+v, %v)", res, err)
	}
	if _, err := ParseMemoryInvalidateResult([]byte(`{"invalidated":-1}`)); !errors.Is(err, ErrInvalidMemoryResult) {
		t.Fatalf("negative invalidated: got %v, want ErrInvalidMemoryResult", err)
	}
	if _, err := ParseMemoryInvalidateResult([]byte(fmt.Sprintf(`{"invalidated":1,"token":%q}`, syntheticTestAWSKey()))); !errors.Is(err, ErrMemorySecretDetected) {
		t.Fatalf("secret in invalidate result: got %v, want ErrMemorySecretDetected", err)
	}
}

func sampleMemoryManifest() Manifest {
	return Manifest{
		ManifestVersion: ManifestVersionV1,
		ID:              "vrn-plugin-hindsight",
		Name:            "Vernier Hindsight Memory Index",
		Version:         "1.0.0",
		Capabilities:    []Capability{CapabilityMemoryIndex},
		Permissions:     Permissions{Secrets: []string{"api_key"}},
		ConfigSchema: ConfigSchema{
			Fields: []ConfigField{
				{Name: "base_url", Type: FieldTypeURL, Required: true},
				{Name: "api_key", Type: FieldTypeString, Secret: true},
			},
		},
		MinProtocol: ProtocolVersion,
		MaxProtocol: ProtocolVersion,
	}
}

func newTestMemoryServer(t *testing.T, configuredSecret string) *Server {
	t.Helper()
	srv, err := NewServer(sampleMemoryManifest(), ServerOptions{
		Secrets: map[string]string{"api_key": configuredSecret},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Handle(MethodMemoryRank, func(_ context.Context, raw json.RawMessage) (any, error) {
		p, err := ParseMemoryRankParams(raw)
		if err != nil {
			return nil, NewRPCError(ErrCodeInvalidParams, err.Error())
		}
		return MemoryRankResult{DocumentIDs: []string{p.DocumentIDs[1], p.DocumentIDs[0]}}, nil
	}); err != nil {
		t.Fatalf("Handle(memory/rank): %v", err)
	}
	if err := srv.Handle(MethodMemoryRetain, func(_ context.Context, raw json.RawMessage) (any, error) {
		if _, err := ParseMemoryRetainParams(raw); err != nil {
			return nil, NewRPCError(ErrCodeInvalidParams, err.Error())
		}
		return MemoryRetainResult{Retained: true}, nil
	}); err != nil {
		t.Fatalf("Handle(memory/retain): %v", err)
	}
	if err := srv.Handle(MethodMemoryInvalidate, func(_ context.Context, raw json.RawMessage) (any, error) {
		if _, err := ParseMemoryInvalidateParams(raw); err != nil {
			return nil, NewRPCError(ErrCodeInvalidParams, err.Error())
		}
		return MemoryInvalidateResult{Invalidated: 2}, nil
	}); err != nil {
		t.Fatalf("Handle(memory/invalidate): %v", err)
	}
	return srv
}

func TestMemoryCapabilityServerRoundTripAndNoSecretsInResponses(t *testing.T) {
	configuredSecret := syntheticTestGHPToken()
	manifest := sampleMemoryManifest()
	srv := newTestMemoryServer(t, configuredSecret)

	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(context.Background(), c2sR, s2cW)
		_ = s2cW.Close()
	}()

	reader := bufio.NewReader(s2cR)
	call := func(id int, method string, params any) Response {
		t.Helper()
		rawP, _ := json.Marshal(params)
		if err := WriteFrame(c2sW, Request{
			JSONRPC: JSONRPCVersion, ID: json.RawMessage(fmt.Sprintf("%d", id)), Method: method, Params: rawP,
		}, DefaultMaxFrameBytes); err != nil {
			t.Fatalf("WriteFrame(%s): %v", method, err)
		}
		line, err := ReadFrame(reader, DefaultMaxFrameBytes)
		if err != nil {
			t.Fatalf("ReadFrame(%s): %v", method, err)
		}
		if strings.HasPrefix(method, "memory/") {
			if err := ValidateMemoryNoSecrets(line); err != nil {
				t.Fatalf("response frame for %s leaked secret: %v", method, err)
			}
		}
		if strings.Contains(string(line), configuredSecret) {
			t.Fatalf("response frame for %s leaked configured api_key", method)
		}
		var resp Response
		if err := json.Unmarshal(line, &resp); err != nil {
			t.Fatalf("Unmarshal(%s): %v", method, err)
		}
		return resp
	}

	if r := call(1, MethodInitialize, InitializeParams{
		ProtocolVersion: ProtocolVersion, PluginID: manifest.ID, Config: map[string]any{"base_url": "https://hindsight.internal"},
	}); r.Error != nil {
		t.Fatalf("initialize error: %+v", r.Error)
	}
	rankResp := call(2, MethodMemoryRank, MemoryRankParams{
		Bank: testMemoryBank, Query: "recent lessons", DocumentIDs: []string{testMemoryDocID1, testMemoryDocID2},
		Tags: []string{"vrn-active"}, TagsMatch: "all_strict",
	})
	if rankResp.Error != nil {
		t.Fatalf("memory/rank error: %+v", rankResp.Error)
	}
	if rankRes, err := ParseMemoryRankResult(rankResp.Result); err != nil || len(rankRes.DocumentIDs) != 2 || rankRes.DocumentIDs[0] != testMemoryDocID2 {
		t.Fatalf("ParseMemoryRankResult = (%+v, %v)", rankRes, err)
	}
	retainResp := call(3, MethodMemoryRetain, MemoryRetainParams{
		Bank: testMemoryBank, DocumentID: testMemoryDocID1, Content: "Episode content", Tags: []string{"vrn-active", testMemorySourceTag},
	})
	if retainResp.Error != nil {
		t.Fatalf("memory/retain error: %+v", retainResp.Error)
	}
	if _, err := ParseMemoryRetainResult(retainResp.Result); err != nil {
		t.Fatalf("ParseMemoryRetainResult: %v", err)
	}
	invResp := call(4, MethodMemoryInvalidate, MemoryInvalidateParams{Bank: testMemoryBank, SourceTag: testMemorySourceTag})
	if invResp.Error != nil {
		t.Fatalf("memory/invalidate error: %+v", invResp.Error)
	}
	if invRes, err := ParseMemoryInvalidateResult(invResp.Result); err != nil || invRes.Invalidated != 2 {
		t.Fatalf("ParseMemoryInvalidateResult = (%+v, %v)", invRes, err)
	}
	if r := call(5, MethodMemoryRank, MemoryRankParams{Bank: ""}); r.Error == nil || r.Error.Code != ErrCodeInvalidParams {
		t.Fatalf("invalid memory/rank = %+v, want ErrCodeInvalidParams", r)
	}
	if r := call(6, MethodMemoryInvalidate, MemoryInvalidateParams{Bank: testMemoryBank, SourceTag: "bad"}); r.Error == nil || r.Error.Code != ErrCodeInvalidParams {
		t.Fatalf("invalid memory/invalidate = %+v, want ErrCodeInvalidParams", r)
	}
	_ = call(7, MethodShutdown, nil)
	_ = c2sW.Close()
	if err := <-done; err != nil {
		t.Fatalf("Serve error: %v", err)
	}
}
