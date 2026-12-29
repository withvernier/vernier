package plugindesk

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/plugins"
	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

const testMailSourcePluginID = "vrn-plugin-mail"

type fakeMailPollClient struct {
	mu      sync.Mutex
	calls   []SourcePollParams
	results []SourcePollResult
	errs    []error
	idx     int
}

func (f *fakeMailPollClient) PollSignals(_ context.Context, _ string, params SourcePollParams) (SourcePollResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, params)
	i := f.idx
	f.idx++
	if i < len(f.errs) && f.errs[i] != nil {
		return SourcePollResult{}, f.errs[i]
	}
	if i < len(f.results) {
		return f.results[i], nil
	}
	return SourcePollResult{}, nil
}

func TestMailBridgeSourceSignalPollAndDedup(t *testing.T) {
	defer goleak.VerifyNone(t)
	syntheticSecret := "ghp_" + strings.Repeat("M4i1P0ll5e", 4)
	sig1 := SourceSignalV1{
		Schema: "signal.v1", Op: "observe", Item: "mail:abcdef0123456789abcdef01",
		Revision: "sha256:rev1", Thread: "mail:conv:11223344556677889900aabb",
		Title: "Release Window", Text: "Details secret=" + syntheticSecret,
		Author: SourceSignalAuthor{Label: "Alice <alice@example.test>", Kind: "external"},
		Path:   "mail/inbox",
	}
	sig2 := SourceSignalV1{
		Schema: "signal.v1", Op: "observe", Item: "mail:fedcba9876543210fedcba98",
		Revision: "sha256:rev2", Thread: "mail:conv:11223344556677889900aabb",
		Title: "Re: Release Window", Text: "Follow-up reply",
		Author: SourceSignalAuthor{Label: "Bob <bob@example.test>", Kind: "external"},
		Path:   "mail/inbox",
	}
	client := &fakeMailPollClient{
		results: []SourcePollResult{
			{Scope: "mail:inbox", OriginHost: "owa.example.test", NextSince: "2026-12-29T10:00:00Z", Signals: []SourceSignalV1{sig1, sig1}},
			{Scope: "mail:inbox", OriginHost: "owa.example.test", NextSince: "2026-12-29T10:05:00Z", Signals: []SourceSignalV1{sig2}},
			{Scope: "mail:inbox", OriginHost: "owa.example.test", NextSince: "2026-12-29T10:05:00Z", Signals: []SourceSignalV1{sig2}},
		},
	}

	var delivered []SourceSignalV1
	failOnce := true
	poller, err := NewSourceSignalPoller(client, SourceSignalSinkFunc(func(_ context.Context, d SourceSignalDelivery) error {
		if d.PluginID != testMailSourcePluginID || d.OriginHost != "owa.example.test" {
			t.Fatalf("unexpected delivery metadata: plugin=%q origin=%q", d.PluginID, d.OriginHost)
		}
		if d.Signal.Revision == "sha256:rev2" && failOnce {
			failOnce = false
			return errors.New("transient sink error")
		}
		delivered = append(delivered, d.Signal)
		return nil
	}), ManagedSourcePlugin{
		PluginID:   testMailSourcePluginID,
		Scope:      "mail:inbox",
		OriginHost: "https://owa.example.test/",
		Config: map[string]any{
			"base_url":     "https://owa.example.test",
			"poll_enabled": true,
			"poll_folders": []string{"inbox"},
		},
	}, SourceSignalBridgeManagerOptions{
		PollInterval: 30 * time.Second,
		MaxDedup:     8,
		ExcludeIDs:   func(context.Context, string) []string { return []string{"mail:old"} },
	})
	if err != nil {
		t.Fatalf("NewSourceSignalPoller: %v", err)
	}

	ctx := t.Context()
	if n, err := poller.PollOnce(ctx); err != nil || n != 1 || len(delivered) != 1 {
		t.Fatalf("poll 1: n=%d err=%v delivered=%d", n, err, len(delivered))
	}
	if strings.Contains(delivered[0].Text, "ghp_") || delivered[0].Thread != "mail:conv:11223344556677889900aabb" {
		t.Fatalf("unexpected delivered signal: %+v", delivered[0])
	}
	if _, err := poller.PollOnce(ctx); err == nil {
		t.Fatal("poll 2 expected transient sink error")
	}
	if n, err := poller.PollOnce(ctx); err != nil || n != 1 || len(delivered) != 2 {
		t.Fatalf("poll 3 retry: n=%d err=%v delivered=%d", n, err, len(delivered))
	}
	if len(client.calls) != 3 || !slices.Equal(client.calls[0].ExcludeIDs, []string{"mail:old"}) {
		t.Fatalf("unexpected poll calls: %+v", client.calls)
	}
}

func TestMailPluginToolsBridgeFileRefAndWriteApprovalFailClosed(t *testing.T) {
	caPEM, serverCert := generateMailTestCert(t, "owa.example.test")
	pdfBytes := []byte("%PDF-1.4 integration-attachment")
	srv := newMailBridgeMockOWAServer(t, serverCert, pdfBytes)

	parsedSrv, _ := url.Parse(srv.URL)
	_, port, _ := net.SplitHostPort(parsedSrv.Host)

	pluginsDir := buildMailPluginFixture(t)
	reg := newMailBridgeRegistry(t, pluginsDir, map[string]any{
		"base_url":    "https://owa.example.test:" + port,
		"username":    `CORP\alice`,
		"resolve_ip":  "127.0.0.1",
		"ca_cert_pem": caPEM,
	}, map[string]string{"password": "integration-secret-pwd"})

	bridge, err := plugins.NewToolsBridge(reg, plugins.WithStrictWriteApproval())
	if err != nil {
		t.Fatalf("NewToolsBridge: %v", err)
	}
	ctx := t.Context()

	tools, _, err := bridge.ListTools(ctx, testMailSourcePluginID)
	if err != nil || len(tools) != 7 {
		t.Fatalf("ListTools: len=%d err=%v", len(tools), err)
	}

	// Read-only tool works via ToolsBridge + fd:3 SecretBox + resolve_ip + TLS SNI.
	foldersOut, err := bridge.CallTool(ctx, testMailSourcePluginID, pluginapi.ToolCallParams{
		Name:       "mail.list_folders",
		CallerRole: "agent",
	})
	if err != nil || !strings.Contains(foldersOut.Content, "Inbox") || strings.Contains(foldersOut.Content, "integration-secret-pwd") {
		t.Fatalf("mail.list_folders failed: out=%+v err=%v", foldersOut, err)
	}

	// SourceFetch for attachment stages FileRef strictly inside worker scratchDir.
	attURI := "mail://attachment/" +
		base64.RawURLEncoding.EncodeToString([]byte("msg-1")) + "/" +
		base64.RawURLEncoding.EncodeToString([]byte("att-pdf"))
	fetchOut, err := bridge.FetchSource(ctx, testMailSourcePluginID, pluginapi.SourceFetchParams{URI: attURI})
	if err != nil {
		t.Fatalf("FetchSource attachment: %v", err)
	}
	if fetchOut.File == nil || fetchOut.File.SizeBytes != int64(len(pdfBytes)) || fetchOut.File.Filename != "spec.pdf" {
		t.Fatalf("unexpected FileRef outcome: %+v", fetchOut.File)
	}
	if !slices.Contains(fetchOut.Warnings, "extract_hint:vernier.office") {
		t.Fatalf("expected vernier.office extract hint warning, got %v", fetchOut.Warnings)
	}

	// Control case: mail.save_attachment without write approval must be rejected fail-closed.
	if _, err := bridge.CallTool(ctx, testMailSourcePluginID, pluginapi.ToolCallParams{
		Name:       "mail.save_attachment",
		CallerRole: "agent",
		Arguments:  map[string]any{"item_id": "msg-1", "attachment_id": "att-pdf"},
	}); err == nil {
		t.Fatal("expected fail-closed write-approval rejection for mail.save_attachment")
	}

	// Control case: even as operator without attachment_export_dir configured, plugin fails closed.
	if _, err := bridge.CallTool(ctx, testMailSourcePluginID, pluginapi.ToolCallParams{
		Name:       "mail.save_attachment",
		CallerRole: "operator",
		Arguments:  map[string]any{"item_id": "msg-1", "attachment_id": "att-pdf"},
	}); err == nil {
		t.Fatal("expected fail-closed rejection for mail.save_attachment when attachment_export_dir is empty")
	}
}

func buildMailPluginFixture(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	mailModDir := filepath.Join(repoRoot, "plugins", "mail")
	pluginsDir := t.TempDir()
	dstDir := filepath.Join(pluginsDir, "mail")
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatalf("mkdir plugin dir: %v", err)
	}
	binPath := filepath.Join(dstDir, "vrn-plugin-mail")
	cmd := exec.Command("go", "build", "-o", binPath, "./cmd/vrn-plugin-mail")
	cmd.Dir = mailModDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build vrn-plugin-mail: %v\n%s", err, string(out))
	}
	manifestBytes, err := os.ReadFile(filepath.Join(mailModDir, "manifest.json"))
	if err != nil {
		t.Fatalf("read mail manifest.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dstDir, "manifest.json"), manifestBytes, 0o644); err != nil {
		t.Fatalf("write manifest.json: %v", err)
	}
	return pluginsDir
}

func newMailBridgeRegistry(t *testing.T, pluginsDir string, cfg map[string]any, secrets map[string]string) *plugins.Registry {
	t.Helper()
	rawKey := make([]byte, security.SecretKeySize)
	for i := range rawKey {
		rawKey[i] = byte(i + 71)
	}
	cipher, err := security.NewSecretCipher(security.SecretKey{ID: "k1", Key: rawKey})
	if err != nil {
		t.Fatalf("NewSecretCipher: %v", err)
	}
	box, err := plugins.NewSecretBox(cipher)
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}
	reg, err := plugins.NewRegistry(plugins.RegistryOptions{
		Discover:        plugins.DiscoverOptions{PluginsDir: pluginsDir, DisableSystemDir: true, DisableUserDir: true},
		PinStore:        plugins.NewPinStore(filepath.Join(t.TempDir(), "pins.json")),
		SecretBox:       box,
		ProjectID:       "proj-mail-test",
		DefaultPoolMode: plugins.PoolModePooled,
		DisableSandbox:  true,
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = reg.Shutdown(ctx)
	})
	if _, err := reg.Discover(); err != nil {
		t.Fatalf("reg.Discover: %v", err)
	}
	binPath := filepath.Join(pluginsDir, "mail", "vrn-plugin-mail")
	binSHA, err := plugins.ComputeFileSHA256(binPath)
	if err != nil {
		t.Fatalf("ComputeFileSHA256(bin): %v", err)
	}
	toolSchemaSHA := probeMailToolSchemaSHA256(t, binPath, cfg, secrets)
	if err := reg.Trust(testMailSourcePluginID, plugins.TrustPin{
		PluginID:         testMailSourcePluginID,
		Version:          "1.0.0",
		BinarySHA256:     binSHA,
		ToolSchemaSHA256: toolSchemaSHA,
	}); err != nil {
		t.Fatalf("reg.Trust: %v", err)
	}
	for k, v := range secrets {
		if err := reg.SetSecret("proj-mail-test", testMailSourcePluginID, k, v); err != nil {
			t.Fatalf("reg.SetSecret(%s): %v", k, err)
		}
	}
	if err := reg.UpdateConfig(testMailSourcePluginID, cfg); err != nil {
		t.Fatalf("reg.UpdateConfig: %v", err)
	}
	if err := reg.Enable(testMailSourcePluginID); err != nil {
		t.Fatalf("reg.Enable: %v", err)
	}
	return reg
}

func newMailBridgeMockOWAServer(t *testing.T, cert tls.Certificate, pdfBytes []byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/owa/":
			http.SetCookie(w, &http.Cookie{Name: "X-OWA-CANARY", Value: "bridge-canary", Path: "/"})
			w.WriteHeader(http.StatusOK)
		case "/owa/service.svc":
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Query().Get("action") {
			case "FindFolder":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"Body": map[string]any{"ResponseMessages": map[string]any{"Items": []any{map[string]any{
						"ResponseClass": "Success",
						"RootFolder":    map[string]any{"Folders": []any{map[string]any{"FolderId": map[string]any{"Id": "f1"}, "DisplayName": "Inbox", "TotalCount": 1, "UnreadCount": 1}}},
					}}}},
				})
			case "GetItem":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"Body": map[string]any{"ResponseMessages": map[string]any{"Items": []any{map[string]any{
						"ResponseClass": "Success",
						"Items": []any{map[string]any{
							"ItemId": map[string]any{"Id": "msg-1"},
							"Attachments": []any{
								map[string]any{"AttachmentId": map[string]any{"Id": "att-pdf"}, "Name": "spec.pdf", "ContentType": "application/pdf", "Size": len(pdfBytes), "IsInline": false},
							},
						}},
					}}}},
				})
			default:
				http.Error(w, "unexpected action", http.StatusBadRequest)
			}
		case "/owa/service.svc/s/GetFileAttachment":
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write(pdfBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func probeMailToolSchemaSHA256(t *testing.T, binPath string, cfg map[string]any, secrets map[string]string) string {
	t.Helper()
	initParams, _ := json.Marshal(pluginapi.InitializeParams{
		ProtocolVersion: 1,
		TempDir:         t.TempDir(),
		Config:          cfg,
		Secrets:         secrets,
	})
	req1, _ := json.Marshal(pluginapi.Request{JSONRPC: pluginapi.JSONRPCVersion, ID: json.RawMessage(`1`), Method: pluginapi.MethodInitialize, Params: initParams})
	req2, _ := json.Marshal(pluginapi.Request{JSONRPC: pluginapi.JSONRPCVersion, ID: json.RawMessage(`2`), Method: pluginapi.MethodToolsList})
	var in bytes.Buffer
	in.Write(req1)
	in.WriteByte('\n')
	in.Write(req2)
	in.WriteByte('\n')

	cmd := exec.Command(binPath)
	cmd.Stdin = &in
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("probe tools/list from %s: %v", binPath, err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 2 {
		t.Fatalf("unexpected probe output (%d lines): %s", len(lines), string(out))
	}
	var resp pluginapi.Response
	if err := json.Unmarshal([]byte(lines[1]), &resp); err != nil || resp.Error != nil {
		t.Fatalf("probe tools/list response err=%v rpc=%+v", err, resp.Error)
	}
	var list pluginapi.ToolsListResult
	if err := json.Unmarshal(resp.Result, &list); err != nil {
		t.Fatalf("unmarshal ToolsListResult: %v", err)
	}
	sum, err := pluginapi.CanonicalToolSpecsSHA256(list.Tools)
	if err != nil {
		t.Fatalf("CanonicalToolSpecsSHA256: %v", err)
	}
	return sum
}

func generateMailTestCert(t *testing.T, dnsName string) (string, tls.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: dnsName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{dnsName},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return string(certPEM), tlsCert
}
