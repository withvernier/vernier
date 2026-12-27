package jira

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vernier/pkg/pluginapi"
)

type jiraTestCA struct {
	cert    *x509.Certificate
	key     *ecdsa.PrivateKey
	certPEM string
}

func newJiraTestCA(t *testing.T, cn string) jiraTestCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create CA cert: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse CA cert: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return jiraTestCA{cert: cert, key: key, certPEM: string(pemBytes)}
}

func newJiraTLSServer(t *testing.T, ca jiraTestCA) *httptest.Server {
	t.Helper()
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, ca.cert, &leafKey.PublicKey, ca.key)
	if err != nil {
		t.Fatalf("create leaf cert: %v", err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/api/2/issue/PROJ-42/comment" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"98765"}`))
	}))
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{leafDER},
			PrivateKey:  leafKey,
		}},
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func TestManifest_CACertPEMFieldIsOptionalAndBounded(t *testing.T) {
	t.Parallel()
	m, err := LoadManifest()
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	secrets := map[string]string{"api_token": "tok-123"}

	if err := m.ConfigSchema.ValidateConfig(map[string]any{
		"base_url": "https://jira.internal.example",
	}, secrets); err != nil {
		t.Fatalf("ValidateConfig without ca_cert_pem failed: %v", err)
	}

	ca := newJiraTestCA(t, "Corp Root CA")
	if err := m.ConfigSchema.ValidateConfig(map[string]any{
		"base_url":    "https://jira.internal.example",
		"ca_cert_pem": ca.certPEM,
	}, secrets); err != nil {
		t.Fatalf("ValidateConfig with ca_cert_pem failed: %v", err)
	}

	if err := m.ConfigSchema.ValidateConfig(map[string]any{
		"base_url":    "https://jira.internal.example",
		"ca_cert_pem": strings.Repeat("x", pluginapi.MaxCACertPEMBytes+1),
	}, secrets); err == nil {
		t.Fatalf("ValidateConfig unexpectedly accepted oversized ca_cert_pem")
	}
}

func TestClient_CACertPEMTrustsInternalCAOnly(t *testing.T) {
	t.Parallel()
	trustedCA := newJiraTestCA(t, "Corp Internal Root CA")
	otherCA := newJiraTestCA(t, "Other Untrusted CA")

	srv := newJiraTLSServer(t, trustedCA)

	// Without ca_cert_pem, system pool must reject the self-signed internal CA.
	noCA, err := NewClient(ClientConfig{
		BaseURL:  srv.URL,
		APIToken: "pat-token-1",
	})
	if err != nil {
		t.Fatalf("NewClient without CA: %v", err)
	}
	noCA.SetRetryConfig(RetryConfig{MaxTries: 1, MaxElapsedTime: 2 * time.Second})
	if _, err := noCA.PostComment(context.Background(), "PROJ-42", "hello"); err == nil {
		t.Fatalf("PostComment without ca_cert_pem unexpectedly succeeded against internal CA")
	}

	// With a different CA, TLS verification must still fail (no InsecureSkipVerify).
	wrongCA, err := NewClient(ClientConfig{
		BaseURL:   srv.URL,
		APIToken:  "pat-token-1",
		CACertPEM: otherCA.certPEM,
	})
	if err != nil {
		t.Fatalf("NewClient with wrong CA: %v", err)
	}
	wrongCA.SetRetryConfig(RetryConfig{MaxTries: 1, MaxElapsedTime: 2 * time.Second})
	if _, err := wrongCA.PostComment(context.Background(), "PROJ-42", "hello"); err == nil {
		t.Fatalf("PostComment with wrong ca_cert_pem unexpectedly succeeded")
	}

	// With the matching internal Root CA, PostComment succeeds.
	withCA, err := NewClient(ClientConfig{
		BaseURL:   srv.URL,
		APIToken:  "pat-token-1",
		CACertPEM: trustedCA.certPEM,
	})
	if err != nil {
		t.Fatalf("NewClient with trusted CA: %v", err)
	}
	defer withCA.CloseIdleConnections()
	id, err := withCA.PostComment(context.Background(), "PROJ-42", "hello")
	if err != nil {
		t.Fatalf("PostComment with trusted ca_cert_pem failed: %v", err)
	}
	if id != "98765" {
		t.Fatalf("comment id = %q, want 98765", id)
	}
}

func TestClient_RejectsInvalidCACertPEM(t *testing.T) {
	t.Parallel()
	_, err := NewClient(ClientConfig{
		BaseURL:   "https://jira.internal.example",
		APIToken:  "pat-token-1",
		CACertPEM: "not-valid-pem",
	})
	if !errors.Is(err, pluginapi.ErrInvalidCACertPEM) {
		t.Fatalf("NewClient invalid ca_cert_pem err = %v, want ErrInvalidCACertPEM", err)
	}
}

func TestPlugin_InitializeWithCACertPEMAndPublish(t *testing.T) {
	t.Parallel()
	ca := newJiraTestCA(t, "Corp Plugin Root CA")
	srv := newJiraTLSServer(t, ca)

	p, err := NewPlugin(map[string]string{"api_token": "pat-secret-1"})
	if err != nil {
		t.Fatalf("NewPlugin: %v", err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- p.Server().Serve(context.Background(), inR, outW)
		_ = outW.Close()
	}()
	reader := bufio.NewReader(outR)
	call := func(line string) pluginapi.Response {
		t.Helper()
		if _, err := io.WriteString(inW, line+"\n"); err != nil {
			t.Fatalf("write rpc: %v", err)
		}
		frame, err := pluginapi.ReadFrame(reader, 1<<20)
		if err != nil {
			t.Fatalf("read rpc: %v", err)
		}
		var resp pluginapi.Response
		if err := json.Unmarshal(frame, &resp); err != nil {
			t.Fatalf("unmarshal rpc: %v", err)
		}
		return resp
	}

	initReq := fmt.Sprintf(
		`{"jsonrpc":"2.0","id":1,"method":"plugin/initialize","params":{"protocol_version":1,"plugin_id":"vrn-plugin-jira","config":{"base_url":%q,"ca_cert_pem":%q}}}`,
		srv.URL, ca.certPEM,
	)
	if resp := call(initReq); resp.Error != nil {
		t.Fatalf("initialize with ca_cert_pem failed: %+v", resp.Error)
	}

	pubResp := call(`{"jsonrpc":"2.0","id":2,"method":"comment/publish","params":{"issue_key":"PROJ-42","body":"published over custom CA"}}`)
	if pubResp.Error != nil {
		t.Fatalf("comment/publish over custom CA failed: %+v", pubResp.Error)
	}
	var pubRes pluginapi.CommentPublishResult
	if err := json.Unmarshal(pubResp.Result, &pubRes); err != nil || pubRes.CommentID != "98765" {
		t.Fatalf("unexpected publish result: %+v (%v)", pubRes, err)
	}

	_ = call(`{"jsonrpc":"2.0","id":3,"method":"plugin/shutdown"}`)
	_ = inW.Close()
	if err := <-serveErr; err != nil {
		t.Fatalf("Serve error: %v", err)
	}
}
