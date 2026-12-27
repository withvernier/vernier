package deskclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	defaultIdleConnTimeout   = 45 * time.Second
	defaultLocalHTTPTimeout  = 50 * time.Second
	defaultRemoteHTTPTimeout = 50 * time.Second
)

// HTTPClientOptions configures transport security, proxy, CA bundle, and project guard behavior.
type HTTPClientOptions struct {
	Origin            string
	Remote            bool
	ExpectedProjectID string
	CACertPath        string
	Timeout           time.Duration
}

// BuildHTTPTransport creates an *http.Transport with environment proxy support,
// 45s idle connection timeout (below typical 60s ALB/nginx idle timeouts),
// and optional custom CA certificate pool (--ca-cert / VRN_CA_CERT / SSL_CERT_FILE).
func BuildHTTPTransport(caCertPath string) (*http.Transport, error) {
	base, ok := http.DefaultTransport.(*http.Transport)
	var tr *http.Transport
	if ok {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	tr.Proxy = http.ProxyFromEnvironment
	tr.IdleConnTimeout = defaultIdleConnTimeout
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.ForceAttemptHTTP2 = true

	tlsCfg, err := loadClientTLSConfig(caCertPath)
	if err != nil {
		return nil, err
	}
	if tlsCfg != nil {
		tr.TLSClientConfig = tlsCfg
	}
	return tr, nil
}

func loadClientTLSConfig(explicitPath string) (*tls.Config, error) {
	path := strings.TrimSpace(explicitPath)
	explicit := path != ""
	if path == "" {
		path = strings.TrimSpace(os.Getenv("VRN_CA_CERT"))
	}
	if path == "" {
		path = strings.TrimSpace(os.Getenv("SSL_CERT_FILE"))
	}
	if path == "" {
		return nil, nil
	}
	pemBytes, err := os.ReadFile(path)
	if err != nil {
		if explicit {
			return nil, fmt.Errorf("чтение CA-сертификата %q: %w", path, err)
		}
		return nil, nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pemBytes) {
		if explicit {
			return nil, fmt.Errorf("некорректный PEM CA-сертификат в %q", path)
		}
		return nil, nil
	}
	return &tls.Config{
		RootCAs:    pool,
		MinVersion: tls.VersionTLS12,
	}, nil
}

// BuildDeskHTTPClients builds HTTP and SSE clients for a local loopback origin.
func BuildDeskHTTPClients(origin string) (*http.Client, *http.Client) {
	httpClient, streamClient, err := BuildDeskHTTPClientsWithOptions(HTTPClientOptions{Origin: origin})
	if err == nil {
		return httpClient, streamClient
	}
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	fallbackTr := &http.Transport{
		Proxy:           http.ProxyFromEnvironment,
		IdleConnTimeout: defaultIdleConnTimeout,
	}
	return &http.Client{
			Timeout:       defaultLocalHTTPTimeout,
			Transport:     newRepoGuardTransport(origin, fallbackTr),
			CheckRedirect: noRedirect,
		}, &http.Client{
			Timeout:       0,
			Transport:     newRepoGuardTransport(origin, fallbackTr.Clone()),
			CheckRedirect: noRedirect,
		}
}

// BuildDeskHTTPClientsWithOptions builds HTTP and SSE clients configured for local or remote mode.
func BuildDeskHTTPClientsWithOptions(opts HTTPClientOptions) (*http.Client, *http.Client, error) {
	tr, err := BuildHTTPTransport(opts.CACertPath)
	if err != nil {
		return nil, nil, err
	}
	streamTr := tr.Clone()
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultLocalHTTPTimeout
		if opts.Remote {
			timeout = defaultRemoteHTTPTimeout
		}
	}
	origin := OriginFromURL(opts.Origin)
	if origin == "" {
		origin = opts.Origin
	}
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	httpClient := &http.Client{
		Timeout:       timeout,
		Transport:     newRepoGuardTransportWithOptions(origin, opts.Remote, opts.ExpectedProjectID, tr),
		CheckRedirect: noRedirect,
	}
	streamClient := &http.Client{
		Timeout:       0,
		Transport:     newRepoGuardTransportWithOptions(origin, opts.Remote, opts.ExpectedProjectID, streamTr),
		CheckRedirect: noRedirect,
	}
	return httpClient, streamClient, nil
}

func Do(ctx context.Context, baseURL string, hc *http.Client, applyHeaders func(*http.Request), method, rawPath string, data []byte, bearer string) (*http.Response, error) {
	cleanBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if cleanBase == "" {
		return nil, errors.New("пустой базовый URL vrn-desk")
	}
	var body io.Reader
	if data != nil {
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, cleanBase+rawPath, body)
	if err != nil {
		return nil, err
	}
	if applyHeaders != nil {
		applyHeaders(req)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if hc == nil {
		hc = http.DefaultClient
	}
	return hc.Do(req)
}
