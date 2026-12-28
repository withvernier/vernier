package pluginapi

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type testCA struct {
	cert    *x509.Certificate
	key     *ecdsa.PrivateKey
	certPEM string
}

func newTestCA(t *testing.T, cn string) testCA {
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
	return testCA{cert: cert, key: key, certPEM: string(pemBytes)}
}

func newTestTLSServer(t *testing.T, ca testCA) *httptest.Server {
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
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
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

func TestBuildTLSConfig_EmptyIsOptional(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"", "   \n\t  "} {
		cfg, err := BuildTLSConfig(raw)
		if err != nil {
			t.Fatalf("BuildTLSConfig(%q) unexpected error: %v", raw, err)
		}
		if cfg != nil {
			t.Fatalf("BuildTLSConfig(%q) = %+v, want nil", raw, cfg)
		}
	}
}

func TestBuildTLSConfig_TrustsCustomCAWithoutWeakeningTLS(t *testing.T) {
	t.Parallel()
	trustedCA := newTestCA(t, "Vernier Internal Root CA")
	otherCA := newTestCA(t, "Untrusted External CA")

	trustedSrv := newTestTLSServer(t, trustedCA)
	untrustedSrv := newTestTLSServer(t, otherCA)

	tlsCfg, err := BuildTLSConfig(trustedCA.certPEM)
	if err != nil {
		t.Fatalf("BuildTLSConfig: %v", err)
	}
	if tlsCfg == nil || tlsCfg.RootCAs == nil {
		t.Fatalf("expected non-nil tls.Config with RootCAs")
	}
	if tlsCfg.InsecureSkipVerify {
		t.Fatalf("InsecureSkipVerify must remain false")
	}
	if tlsCfg.MinVersion != tls.VersionTLS12 {
		t.Fatalf("MinVersion = %d, want TLS 1.2 (%d)", tlsCfg.MinVersion, tls.VersionTLS12)
	}

	client := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsCfg}}
	defer client.CloseIdleConnections()

	resp, err := client.Get(trustedSrv.URL)
	if err != nil {
		t.Fatalf("GET trusted server failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	if resp2, err := client.Get(untrustedSrv.URL); err == nil {
		resp2.Body.Close()
		t.Fatalf("GET untrusted server unexpectedly succeeded")
	}
}

func TestBuildTLSConfig_MultiCertBundle(t *testing.T) {
	t.Parallel()
	ca1 := newTestCA(t, "Root CA 1")
	ca2 := newTestCA(t, "Root CA 2")
	srv1 := newTestTLSServer(t, ca1)
	srv2 := newTestTLSServer(t, ca2)

	tlsCfg, err := BuildTLSConfig(ca1.certPEM + "\n" + ca2.certPEM)
	if err != nil {
		t.Fatalf("BuildTLSConfig bundle: %v", err)
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsCfg}}
	defer client.CloseIdleConnections()

	for _, u := range []string{srv1.URL, srv2.URL} {
		resp, err := client.Get(u)
		if err != nil {
			t.Fatalf("GET %s failed: %v", u, err)
		}
		resp.Body.Close()
	}
}

func TestParseCACertPEM_RejectsInvalidInputs(t *testing.T) {
	t.Parallel()
	validCA := newTestCA(t, "Valid CA")
	privateKeyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("secret")}))
	corruptCertPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("not-der")}))
	tooManyPEM := strings.Repeat(validCA.certPEM, maxCACertBlocks+1)

	cases := []struct {
		name string
		raw  string
	}{
		{"plain_garbage", "not a pem certificate"},
		{"trailing_garbage", validCA.certPEM + "\ntrailing junk"},
		{"private_key_block", privateKeyPEM},
		{"mixed_cert_and_key", validCA.certPEM + "\n" + privateKeyPEM},
		{"corrupt_der", corruptCertPEM},
		{"nul_byte", validCA.certPEM + "\x00"},
		{"oversized", strings.Repeat("A", MaxCACertPEMBytes+1)},
		{"oversized_whitespace", strings.Repeat(" ", MaxCACertPEMBytes+1)},
		{"too_many_certs", tooManyPEM},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := ParseCACertPEM(tc.raw); !errors.Is(err, ErrInvalidCACertPEM) {
				t.Fatalf("ParseCACertPEM(%s) err = %v, want ErrInvalidCACertPEM", tc.name, err)
			}
		})
	}
}

func TestExtractCACertPEM(t *testing.T) {
	t.Parallel()
	if got, err := ExtractCACertPEM(nil); err != nil || got != "" {
		t.Fatalf("nil map: got (%q, %v), want (\"\", nil)", got, err)
	}
	if got, err := ExtractCACertPEM(map[string]any{}); err != nil || got != "" {
		t.Fatalf("missing key: got (%q, %v), want (\"\", nil)", got, err)
	}
	if got, err := ExtractCACertPEM(map[string]any{ConfigFieldCACertPEM: nil}); err != nil || got != "" {
		t.Fatalf("nil val: got (%q, %v), want (\"\", nil)", got, err)
	}
	if got, err := ExtractCACertPEM(map[string]any{ConfigFieldCACertPEM: "pem"}); err != nil || got != "pem" {
		t.Fatalf("string val: got (%q, %v), want (\"pem\", nil)", got, err)
	}
	if _, err := ExtractCACertPEM(map[string]any{ConfigFieldCACertPEM: 123}); !errors.Is(err, ErrInvalidCACertPEM) {
		t.Fatalf("non-string val: err = %v, want ErrInvalidCACertPEM", err)
	}
}
