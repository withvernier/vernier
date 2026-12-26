package pluginapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func floatPtr(v float64) *float64 { return &v }
func intPtr(v int) *int           { return &v }

func sampleManifest() Manifest {
	return Manifest{
		ManifestVersion: ManifestVersionV1,
		ID:              "vrn-plugin-office",
		Name:            "Vernier Office Extractor",
		Version:         "1.0.0",
		Description:     "Extracts normalized Markdown from Office and PDF documents",
		Capabilities:    []Capability{CapabilityDocumentExtract},
		Permissions: Permissions{
			Network:    []string{"api.example.com:443"},
			FileAccess: []string{FileAccessReadOnlyRef},
			Secrets:    []string{"api_token"},
		},
		ConfigSchema: ConfigSchema{
			Fields: []ConfigField{
				{Name: "endpoint", Type: FieldTypeURL, Required: true},
				{Name: "timeout", Type: FieldTypeDuration, Default: "10s"},
				{Name: "max_pages", Type: FieldTypeInt, Default: 50, Min: floatPtr(1), Max: floatPtr(500)},
				{Name: "scale", Type: FieldTypeFloat, Default: 1.5, Min: floatPtr(0.5), Max: floatPtr(4.0)},
				{Name: "ocr", Type: FieldTypeBool, Default: false},
				{Name: "mode", Type: FieldTypeString, Default: "fast", Enum: []string{"fast", "accurate"}, Pattern: `^[a-z]+$`, MinLength: intPtr(3), MaxLength: intPtr(16)},
				{Name: "formats", Type: FieldTypeStringList, Default: []string{"pdf", "docx"}, Enum: []string{"pdf", "docx", "xlsx", "pptx"}, MinLength: intPtr(1), MaxLength: intPtr(4)},
				{Name: "api_token", Type: FieldTypeString, Required: true, Secret: true, MinLength: intPtr(8)},
			},
		},
		MinProtocol: ProtocolVersion,
		MaxProtocol: ProtocolVersion,
	}
}

func TestPureStdlibModuleInvariant(t *testing.T) {
	goModBytes, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	goMod := string(goModBytes)
	if !strings.Contains(goMod, "module vernier/pkg/pluginapi") {
		t.Fatalf("unexpected go.mod module declaration:\n%s", goMod)
	}
	if strings.Contains(goMod, "require") {
		t.Fatalf("pkg/pluginapi must be pure stdlib with zero require directives:\n%s", goMod)
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		f, err := parser.ParseFile(fset, entry.Name(), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", entry.Name(), err)
		}
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			first, _, _ := strings.Cut(path, "/")
			if strings.Contains(first, ".") || first == "vernier" {
				t.Fatalf("%s imports non-stdlib package %q", entry.Name(), path)
			}
		}
	}
}

func TestManifestValidationAndStrictJSON(t *testing.T) {
	m := sampleManifest()
	if err := m.Validate(); err != nil {
		t.Fatalf("sampleManifest.Validate: %v", err)
	}
	if keys := m.SecretKeys(); len(keys) != 1 || keys[0] != "api_token" {
		t.Fatalf("SecretKeys = %v, want [api_token]", keys)
	}
	if !IsKnownCapability(CapabilityDocumentExtract) || !IsKnownCapability(CapabilityResearchSearch) || !IsKnownCapability(CapabilityCommentPublish) {
		t.Fatal("expected built-in capabilities to be known")
	}
	if IsKnownCapability(Capability("custom.sync")) {
		t.Fatal("custom capability must not be reported as built-in")
	}

	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	parsed, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if parsed.ID != m.ID || parsed.ManifestVersion != ManifestVersionV1 {
		t.Fatalf("parsed manifest mismatch: %+v", parsed)
	}

	// Reject unknown JSON fields and trailing tokens.
	withUnknown := strings.Replace(string(raw), `"version":"1.0.0"`, `"version":"1.0.0","unexpected":true`, 1)
	if _, err := ParseManifest([]byte(withUnknown)); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("unknown field: got %v, want ErrInvalidManifest", err)
	}
	if _, err := ParseManifest(append(raw, []byte(" {}")...)); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("trailing json: got %v, want ErrInvalidManifest", err)
	}

	badManifests := []struct {
		name   string
		mutate func(*Manifest)
	}{
		{"wrong manifest_version", func(x *Manifest) { x.ManifestVersion = 2 }},
		{"bad id uppercase", func(x *Manifest) { x.ID = "BadPlugin" }},
		{"bad id traversal", func(x *Manifest) { x.ID = "a..b" }},
		{"empty name", func(x *Manifest) { x.Name = "   " }},
		{"non-semver version", func(x *Manifest) { x.Version = "v1" }},
		{"min > max protocol", func(x *Manifest) { x.MinProtocol = 2; x.MaxProtocol = 1 }},
		{"no capabilities", func(x *Manifest) { x.Capabilities = nil }},
		{"duplicate capability", func(x *Manifest) { x.Capabilities = []Capability{CapabilityDocumentExtract, CapabilityDocumentExtract} }},
		{"malformed capability", func(x *Manifest) { x.Capabilities = []Capability{"badcap"} }},
		{"network wildcard", func(x *Manifest) { x.Permissions.Network = []string{"*.example.com"} }},
		{"network scheme", func(x *Manifest) { x.Permissions.Network = []string{"https://example.com"} }},
		{"bad file_access", func(x *Manifest) { x.Permissions.FileAccess = []string{"read_write_any"} }},
		{"undeclared secret perm", func(x *Manifest) { x.Permissions.Secrets = []string{"endpoint"} }},
	}
	for _, tc := range badManifests {
		candidate := sampleManifest()
		tc.mutate(&candidate)
		if err := candidate.Validate(); !errors.Is(err, ErrInvalidManifest) {
			t.Fatalf("%s: got %v, want ErrInvalidManifest", tc.name, err)
		}
	}
}

func TestConfigSchemaValidationAndStrictValues(t *testing.T) {
	schema := sampleManifest().ConfigSchema

	validCfg := map[string]any{
		"endpoint":  "https://office.internal/v1",
		"max_pages": float64(100), // JSON numbers decode as float64
		"formats":   []any{"pdf", "xlsx"},
	}
	validSecrets := map[string]string{
		"api_token": "aaaaaaaa",
	}
	if err := schema.ValidateConfig(validCfg, validSecrets); err != nil {
		t.Fatalf("ValidateConfig valid: %v", err)
	}

	merged := schema.ApplyDefaults(validCfg)
	if merged["timeout"] != "10s" || merged["mode"] != "fast" || merged["ocr"] != false {
		t.Fatalf("ApplyDefaults did not populate expected defaults: %+v", merged)
	}
	if _, leaked := merged["api_token"]; leaked {
		t.Fatal("ApplyDefaults must not include secret fields")
	}

	badValueCases := []struct {
		name    string
		cfg     map[string]any
		secrets map[string]string
	}{
		{"unknown config key", map[string]any{"endpoint": "https://a.test", "extra": 1}, validSecrets},
		{"unknown secret key", validCfg, map[string]string{"api_token": "aaaaaaaa", "extra": "x"}},
		{"secret in plaintext cfg", map[string]any{"endpoint": "https://a.test", "api_token": "aaaaaaaa"}, nil},
		{"non-secret in secrets", validCfg, map[string]string{"api_token": "aaaaaaaa", "mode": "fast"}},
		{"missing required cfg", map[string]any{}, validSecrets},
		{"missing required secret", validCfg, map[string]string{}},
		{"fractional int", map[string]any{"endpoint": "https://a.test", "max_pages": 12.5}, validSecrets},
		{"int exceeds max", map[string]any{"endpoint": "https://a.test", "max_pages": 999}, validSecrets},
		{"float below min", map[string]any{"endpoint": "https://a.test", "scale": 0.1}, validSecrets},
		{"bad bool type", map[string]any{"endpoint": "https://a.test", "ocr": "true"}, validSecrets},
		{"bad enum", map[string]any{"endpoint": "https://a.test", "mode": "turbo"}, validSecrets},
		{"bad list item", map[string]any{"endpoint": "https://a.test", "formats": []any{"exe"}}, validSecrets},
		{"negative duration", map[string]any{"endpoint": "https://a.test", "timeout": "-5s"}, validSecrets},
		{"url with credentials", map[string]any{"endpoint": "https://user:pass@a.test"}, validSecrets},
		{"url ftp scheme", map[string]any{"endpoint": "ftp://a.test"}, validSecrets},
		{"secret too short", validCfg, map[string]string{"api_token": "short"}},
	}
	for _, tc := range badValueCases {
		if err := schema.ValidateConfig(tc.cfg, tc.secrets); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("%s: got %v, want ErrInvalidConfig", tc.name, err)
		}
	}

	badSchemas := []struct {
		name  string
		field ConfigField
	}{
		{"invalid field name", ConfigField{Name: "Bad-Name", Type: FieldTypeString}},
		{"unknown field type", ConfigField{Name: "a", Type: "object"}},
		{"secret non-string", ConfigField{Name: "a", Type: FieldTypeInt, Secret: true}},
		{"secret with default", ConfigField{Name: "a", Type: FieldTypeString, Secret: true, Default: "hardcoded"}},
		{"enum on int", ConfigField{Name: "a", Type: FieldTypeInt, Enum: []string{"1"}}},
		{"invalid regex", ConfigField{Name: "a", Type: FieldTypeString, Pattern: "["}},
		{"min > max", ConfigField{Name: "a", Type: FieldTypeInt, Min: floatPtr(10), Max: floatPtr(5)}},
		{"NaN min", ConfigField{Name: "a", Type: FieldTypeFloat, Min: floatPtr(math.NaN())}},
		{"negative min_length", ConfigField{Name: "a", Type: FieldTypeString, MinLength: intPtr(-1)}},
		{"bad default", ConfigField{Name: "a", Type: FieldTypeURL, Default: "not-a-url"}},
	}
	for _, tc := range badSchemas {
		s := ConfigSchema{Fields: []ConfigField{tc.field}}
		if err := s.Validate(); !errors.Is(err, ErrInvalidConfigSchema) {
			t.Fatalf("schema %s: got %v, want ErrInvalidConfigSchema", tc.name, err)
		}
	}
}

func TestFileRefVerificationAndSecurityGuards(t *testing.T) {
	rootDir := t.TempDir()
	outsideDir := t.TempDir()

	payload := []byte("%PDF-1.7 sample document content")
	docPath := filepath.Join(rootDir, "report.pdf")
	if err := os.WriteFile(docPath, payload, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	outsidePath := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsidePath, []byte("outside-secret"), 0o600); err != nil {
		t.Fatalf("WriteFile outside: %v", err)
	}
	escapeLink := filepath.Join(rootDir, "escape.pdf")
	if err := os.Symlink(outsidePath, escapeLink); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	ref, err := NewFileRef(docPath, "application/pdf")
	if err != nil {
		t.Fatalf("NewFileRef: %v", err)
	}
	if ref.Filename != "report.pdf" || ref.Extension != ".pdf" || ref.SizeBytes != int64(len(payload)) {
		t.Fatalf("unexpected FileRef metadata: %+v", ref)
	}

	got, err := ref.ReadAllVerified(rootDir, 1024)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("ReadAllVerified = (%q, %v), want %q", got, err, payload)
	}

	// Size limit enforced.
	if _, err := ref.OpenVerified(rootDir, int64(len(payload)-1)); !errors.Is(err, ErrInvalidFileRef) {
		t.Fatalf("oversized ref: got %v, want ErrInvalidFileRef", err)
	}

	// Tampered SHA-256 rejected.
	badHash := ref
	badHash.SHA256 = strings.Repeat("0", 64)
	if _, err := badHash.OpenVerified(rootDir, 1024); !errors.Is(err, ErrInvalidFileRef) {
		t.Fatalf("hash mismatch: got %v, want ErrInvalidFileRef", err)
	}

	// Path outside allowedRoot rejected.
	outsideRef, err := NewFileRef(outsidePath, "text/plain")
	if err != nil {
		t.Fatalf("NewFileRef outside: %v", err)
	}
	if _, err := outsideRef.OpenVerified(rootDir, 1024); !errors.Is(err, ErrInvalidFileRef) {
		t.Fatalf("outside root: got %v, want ErrInvalidFileRef", err)
	}

	// Symlink inside root pointing outside root rejected by os.OpenRoot.
	linkRef, err := NewFileRef(escapeLink, "application/pdf")
	if err != nil {
		t.Fatalf("NewFileRef symlink: %v", err)
	}
	if _, err := linkRef.OpenVerified(rootDir, 1024); !errors.Is(err, ErrInvalidFileRef) {
		t.Fatalf("symlink escape: got %v, want ErrInvalidFileRef", err)
	}

	// Directory rejected.
	if _, err := NewFileRef(rootDir, ""); !errors.Is(err, ErrInvalidFileRef) {
		t.Fatalf("directory FileRef: got %v, want ErrInvalidFileRef", err)
	}

	// Structural validation catches relative path & bad filename.
	if err := (FileRef{Path: "relative/file.pdf", SHA256: ref.SHA256}).Validate(); !errors.Is(err, ErrInvalidFileRef) {
		t.Fatalf("relative path: got %v, want ErrInvalidFileRef", err)
	}
	badName := ref
	badName.Filename = "../evil.pdf"
	if err := badName.Validate(); !errors.Is(err, ErrInvalidFileRef) {
		t.Fatalf("traversal filename: got %v, want ErrInvalidFileRef", err)
	}
}

func TestNDJSONFramingAndOversizedRecovery(t *testing.T) {
	var stream bytes.Buffer
	stream.WriteString("\n   \r\n")
	if err := WriteFrame(&stream, map[string]string{"ok": "first"}, 128); err != nil {
		t.Fatalf("WriteFrame(1): %v", err)
	}
	stream.WriteString(`{"huge":"` + strings.Repeat("x", 256) + `"}` + "\n")
	if err := WriteFrame(&stream, map[string]string{"ok": "second"}, 128); err != nil {
		t.Fatalf("WriteFrame(2): %v", err)
	}

	r := bufio.NewReaderSize(&stream, 64)
	f1, err := ReadFrame(r, 128)
	if err != nil || string(f1) != `{"ok":"first"}` {
		t.Fatalf("ReadFrame(1) = (%q, %v)", f1, err)
	}
	if _, err := ReadFrame(r, 128); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("ReadFrame(oversized) = %v, want ErrFrameTooLarge", err)
	}
	f2, err := ReadFrame(r, 128)
	if err != nil || string(f2) != `{"ok":"second"}` {
		t.Fatalf("ReadFrame(2 after oversized) = (%q, %v)", f2, err)
	}
	if _, err := ReadFrame(r, 128); !errors.Is(err, io.EOF) {
		t.Fatalf("ReadFrame(eof) = %v, want io.EOF", err)
	}

	var out bytes.Buffer
	if err := WriteFrame(&out, map[string]string{"big": strings.Repeat("y", 200)}, 64); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("WriteFrame oversized = %v, want ErrFrameTooLarge", err)
	}
}

type rpcTestHarness struct {
	t        *testing.T
	inW      *io.PipeWriter
	reader   *bufio.Reader
	serveErr chan error
	sendMu   sync.Mutex
}

func startRPCHarness(t *testing.T, srv *Server) *rpcTestHarness {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.Serve(context.Background(), inR, outW)
		_ = outW.Close()
	}()
	return &rpcTestHarness{t: t, inW: inW, reader: bufio.NewReader(outR), serveErr: serveErr}
}

func (h *rpcTestHarness) send(line string) {
	h.t.Helper()
	h.sendMu.Lock()
	defer h.sendMu.Unlock()
	if _, err := io.WriteString(h.inW, line+"\n"); err != nil {
		h.t.Fatalf("write request: %v", err)
	}
}

func (h *rpcTestHarness) recv() Response {
	h.t.Helper()
	raw, err := ReadFrame(h.reader, 4096)
	if err != nil {
		h.t.Fatalf("ReadFrame response: %v", err)
	}
	var resp Response
	if err := json.Unmarshal(raw, &resp); err != nil {
		h.t.Fatalf("Unmarshal response: %v", err)
	}
	return resp
}

func (h *rpcTestHarness) closeAndWait() {
	h.t.Helper()
	_ = h.inW.Close()
	select {
	case err := <-h.serveErr:
		if err != nil {
			h.t.Fatalf("Serve returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		h.t.Fatal("Serve did not exit cleanly")
	}
}

func TestServerLifecycleAndFileRef(t *testing.T) {
	rootDir := t.TempDir()
	docPath := filepath.Join(rootDir, "spec.pdf")
	if err := os.WriteFile(docPath, []byte("hello-plugin"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	ref, err := NewFileRef(docPath, "application/pdf")
	if err != nil {
		t.Fatalf("NewFileRef: %v", err)
	}

	var (
		initSeen    InitContext
		shutdownHit atomic.Bool
	)
	srv, err := NewServer(sampleManifest(), ServerOptions{
		MaxFrameBytes: 4096,
		OnInitialize:  func(_ context.Context, init InitContext) error { initSeen = init; return nil },
		OnHealth: func(context.Context) (HealthResult, error) {
			return HealthResult{Status: HealthStatusOK, Message: "ready"}, nil
		},
		OnShutdown: func(context.Context) error { shutdownHit.Store(true); return nil },
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Handle(MethodInitialize, func(context.Context, json.RawMessage) (any, error) { return nil, nil }); err == nil {
		t.Fatal("expected error when overriding reserved plugin/* method")
	}
	if err := srv.Handle(MethodDocumentExtract, func(_ context.Context, raw json.RawMessage) (any, error) {
		var p DocumentExtractParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, NewRPCError(ErrCodeInvalidParams, err.Error())
		}
		data, err := p.File.ReadAllVerified(rootDir, p.MaxBytes)
		if err != nil {
			return nil, err
		}
		return DocumentExtractResult{Title: p.File.Filename, Markdown: string(data)}, nil
	}); err != nil {
		t.Fatalf("Handle document/extract: %v", err)
	}

	var manifestBuf bytes.Buffer
	if err := srv.WriteManifestJSON(&manifestBuf); err != nil {
		t.Fatalf("WriteManifestJSON: %v", err)
	}
	if _, err := ParseManifest(manifestBuf.Bytes()); err != nil {
		t.Fatalf("ParseManifest(WriteManifestJSON): %v", err)
	}

	h := startRPCHarness(t, srv)

	h.send(`{"jsonrpc":"2.0","id":1,"method":"plugin/manifest"}`)
	if r := h.recv(); r.Error != nil || string(r.ID) != "1" {
		t.Fatalf("manifest resp = %+v", r)
	}
	h.send(`{"jsonrpc":"2.0","id":2,"method":"document/extract","params":{}}`)
	if r := h.recv(); r.Error == nil || r.Error.Code != ErrCodeNotInitialized {
		t.Fatalf("pre-init call = %+v, want ErrCodeNotInitialized", r)
	}
	h.send(`{"jsonrpc":"2.0","id":3,"method":"plugin/initialize","params":{"protocol_version":1,"plugin_id":"vrn-plugin-office","config":{"endpoint":"https://office.local"},"secrets":{"api_token":"aaaaaaaa"}}}`)
	if r := h.recv(); r.Error != nil {
		t.Fatalf("initialize failed: %+v", r.Error)
	}
	if initSeen.Config["timeout"] != "10s" || initSeen.Secrets["api_token"] != "aaaaaaaa" {
		t.Fatalf("unexpected InitContext: %+v", initSeen)
	}
	h.send(`{"jsonrpc":"2.0","id":4,"method":"plugin/initialize","params":{"protocol_version":1}}`)
	if r := h.recv(); r.Error == nil || r.Error.Code != ErrCodeInvalidRequest {
		t.Fatalf("duplicate init = %+v, want ErrCodeInvalidRequest", r)
	}
	h.send(`{"jsonrpc":"2.0","id":5,"method":"plugin/health"}`)
	if r := h.recv(); r.Error != nil || !strings.Contains(string(r.Result), `"ready"`) {
		t.Fatalf("health resp = %+v", r)
	}
	extractParams, _ := json.Marshal(DocumentExtractParams{File: ref, MaxBytes: 1024})
	h.send(`{"jsonrpc":"2.0","id":6,"method":"document/extract","params":` + string(extractParams) + `}`)
	r6 := h.recv()
	if r6.Error != nil {
		t.Fatalf("extract error: %+v", r6.Error)
	}
	var extractRes DocumentExtractResult
	if err := json.Unmarshal(r6.Result, &extractRes); err != nil || extractRes.Markdown != "hello-plugin" {
		t.Fatalf("extractRes = (%+v, %v), want markdown=hello-plugin", extractRes, err)
	}
	h.send(`{"jsonrpc":"2.0","id":7,"method":"plugin/shutdown"}`)
	if r := h.recv(); r.Error != nil || !strings.Contains(string(r.Result), `"ok":true`) {
		t.Fatalf("shutdown resp = %+v", r)
	}
	h.closeAndWait()
	if !shutdownHit.Load() {
		t.Fatal("OnShutdown callback was not invoked")
	}
}

func TestServerCancelPanicAndProtocolErrors(t *testing.T) {
	blockStarted := make(chan struct{})
	srv, err := NewServer(sampleManifest(), ServerOptions{MaxFrameBytes: 4096})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Handle("test/block", func(ctx context.Context, _ json.RawMessage) (any, error) {
		close(blockStarted)
		<-ctx.Done()
		return nil, ctx.Err()
	}); err != nil {
		t.Fatalf("Handle test/block: %v", err)
	}
	if err := srv.Handle("test/panic", func(context.Context, json.RawMessage) (any, error) {
		panic("boom")
	}); err != nil {
		t.Fatalf("Handle test/panic: %v", err)
	}

	h := startRPCHarness(t, srv)

	h.send(`{not-json`)
	if r := h.recv(); r.Error == nil || r.Error.Code != ErrCodeParse || string(r.ID) != "null" {
		t.Fatalf("parse error resp = %+v", r)
	}
	h.send(`{"jsonrpc":"2.0","id":1,"method":"plugin/initialize","params":{"protocol_version":99}}`)
	if r := h.recv(); r.Error == nil || r.Error.Code != ErrCodeInvalidParams {
		t.Fatalf("bad proto init = %+v, want ErrCodeInvalidParams", r)
	}
	h.send(`{"jsonrpc":"2.0","id":2,"method":"plugin/initialize","params":{"protocol_version":1,"config":{"endpoint":"https://office.local"},"secrets":{"api_token":"aaaaaaaa"}}}`)
	if r := h.recv(); r.Error != nil {
		t.Fatalf("init failed: %+v", r.Error)
	}
	h.send(`{"jsonrpc":"2.0","id":3,"method":"test/panic"}`)
	if r := h.recv(); r.Error == nil || r.Error.Code != ErrCodeInternal || !strings.Contains(r.Error.Message, "panic") {
		t.Fatalf("panic resp = %+v", r)
	}
	h.send(`{"jsonrpc":"2.0","id":4,"method":"missing/method"}`)
	if r := h.recv(); r.Error == nil || r.Error.Code != ErrCodeMethodNotFound {
		t.Fatalf("unknown method resp = %+v", r)
	}

	h.send(`{"jsonrpc":"2.0","id":"req-block","method":"test/block"}`)
	select {
	case <-blockStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("test/block did not start")
	}
	h.send(`{"jsonrpc":"2.0","method":"plugin/cancel","params":{"id":"req-block"}}`)
	if r := h.recv(); r.Error == nil || r.Error.Code != ErrCodeTimeout || string(r.ID) != `"req-block"` {
		t.Fatalf("cancel resp = %+v, want ErrCodeTimeout", r)
	}
	h.closeAndWait()
}

func TestServerInitializeWithPreloadedSecrets(t *testing.T) {
	callerSecrets := map[string]string{"api_token": "aaaaaaaa"}
	var initSeen InitContext
	srv, err := NewServer(sampleManifest(), ServerOptions{
		Secrets:      callerSecrets,
		OnInitialize: func(_ context.Context, init InitContext) error { initSeen = init; return nil },
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	callerSecrets["api_token"] = "mutated!"

	h := startRPCHarness(t, srv)
	h.send(`{"jsonrpc":"2.0","id":1,"method":"plugin/initialize","params":{"protocol_version":1,"plugin_id":"vrn-plugin-office","config":{"endpoint":"https://office.local"}}}`)
	if r := h.recv(); r.Error != nil {
		t.Fatalf("initialize with preloaded secrets failed: %+v", r.Error)
	}
	if initSeen.Secrets["api_token"] != "aaaaaaaa" {
		t.Fatalf("InitContext.Secrets = %+v, want api_token=aaaaaaaa", initSeen.Secrets)
	}
	if srv.opts.Secrets != nil {
		t.Fatalf("server retained preloaded secrets after initialize: %+v", srv.opts.Secrets)
	}
	h.closeAndWait()

	srvMissing, err := NewServer(sampleManifest())
	if err != nil {
		t.Fatalf("NewServer(missing): %v", err)
	}
	h2 := startRPCHarness(t, srvMissing)
	h2.send(`{"jsonrpc":"2.0","id":1,"method":"plugin/initialize","params":{"protocol_version":1,"plugin_id":"vrn-plugin-office","config":{"endpoint":"https://office.local"}}}`)
	if r := h2.recv(); r.Error == nil || r.Error.Code != ErrCodeInvalidParams || !strings.Contains(r.Error.Message, "api_token") {
		t.Fatalf("missing secret resp = %+v, want ErrCodeInvalidParams for api_token", r)
	}
	h2.closeAndWait()
}
