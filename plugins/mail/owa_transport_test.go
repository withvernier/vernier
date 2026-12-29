package mail

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNormalizeWWWAuthenticate(t *testing.T) {
	t.Parallel()

	const challenge = "TlRMTVNTUAACAAAAAAAAACgAAAABggAAESIzRFVmd4gAAAAAAAAAAAAAAAAAAAAA"
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{
			name: "negotiate_before_ntlm_challenge",
			in:   []string{"Negotiate", "NTLM " + challenge},
			want: []string{"NTLM " + challenge, "Negotiate"},
		},
		{
			name: "basic_and_negotiate_before_ntlm_challenge",
			in:   []string{`Basic realm="owa"`, "Negotiate", "NTLM " + challenge},
			want: []string{"NTLM " + challenge, "Negotiate", `Basic realm="owa"`},
		},
		{
			name: "comma_separated_with_quoted_comma_and_case",
			in:   []string{`Basic realm="Corp, Exchange", Negotiate, ntlm   ` + challenge},
			want: []string{"NTLM " + challenge, "Negotiate", `Basic realm="Corp, Exchange"`},
		},
		{
			name: "digest_auth_params_preserved_with_ntlm",
			in:   []string{`Digest realm="mail", qop="auth", nonce="abc", NTLM`},
			want: []string{"NTLM", `Digest realm="mail", qop="auth", nonce="abc"`},
		},
		{
			name: "bare_ntlm_before_ntlm_challenge",
			in:   []string{"NTLM", "NTLM " + challenge},
			want: []string{"NTLM " + challenge, "NTLM"},
		},
		{
			name: "negotiate_challenge_omits_bare_ntlm",
			in:   []string{"NTLM", "Negotiate " + challenge, `Basic realm="owa"`},
			want: []string{"Negotiate " + challenge, `Basic realm="owa"`},
		},
		{
			name: "initial_401_prefers_ntlm_over_negotiate_and_basic",
			in:   []string{"Negotiate", `Basic realm="owa"`, "NTLM"},
			want: []string{"NTLM", "Negotiate", `Basic realm="owa"`},
		},
		{
			name: "basic_only_unchanged",
			in:   []string{`Basic realm="owa"`},
			want: []string{`Basic realm="owa"`},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := normalizeWWWAuthenticate(tc.in)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("normalizeWWWAuthenticate(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestOWAClientNTLMHandshakeWithMultipleWWWAuthenticateHeaders(t *testing.T) {
	t.Parallel()

	challengeB64 := base64.StdEncoding.EncodeToString(buildMockNTLMType2Challenge())
	for _, commaCombined := range []bool{false, true} {
		name := "separate_headers"
		if commaCombined {
			name = "comma_separated_header"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var sawType1, sawType3 atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				auth := r.Header.Get("Authorization")
				switch {
				case auth == "":
					if commaCombined {
						w.Header().Set("WWW-Authenticate", `Basic realm="Corp, Mail", Negotiate, NTLM`)
					} else {
						w.Header().Add("WWW-Authenticate", "Negotiate")
						w.Header().Add("WWW-Authenticate", `Basic realm="owa"`)
						w.Header().Add("WWW-Authenticate", "NTLM")
					}
					w.WriteHeader(http.StatusUnauthorized)
					return
				case strings.HasPrefix(auth, "NTLM "):
					rawTok, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(auth, "NTLM "))
					if err != nil || len(rawTok) < 12 || !bytes.Equal(rawTok[:8], []byte("NTLMSSP\x00")) {
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					msgType := binary.LittleEndian.Uint32(rawTok[8:12])
					if msgType == 1 {
						sawType1.Add(1)
						if commaCombined {
							w.Header().Set("WWW-Authenticate", `Basic realm="Corp, Mail", Negotiate, NTLM `+challengeB64)
						} else {
							// Negotiate and Basic intentionally precede NTLM challenge (triggers go-ntlmssp bug without normalization).
							w.Header().Add("WWW-Authenticate", "Negotiate")
							w.Header().Add("WWW-Authenticate", `Basic realm="owa"`)
							w.Header().Add("WWW-Authenticate", "NTLM "+challengeB64)
						}
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					if msgType != 3 {
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					sawType3.Add(1)
				default:
					w.WriteHeader(http.StatusUnauthorized)
					return
				}

				if r.URL.Path == "/owa/" {
					http.SetCookie(w, &http.Cookie{Name: owaCanaryCookieName, Value: "ntlm-canary-ok", Path: "/"})
					w.WriteHeader(http.StatusOK)
					return
				}
				var req map[string]any
				_ = json.NewDecoder(r.Body).Decode(&req)
				writeMockOWAResponse(t, w, r.URL.Query().Get("action"), asMap(req["Body"]), nil)
			}))
			t.Cleanup(srv.Close)

			client := newTestOWAClientForURL(t, srv.URL, "secret-ntlm-pwd", 5*time.Second)
			folders, err := client.ListFolders(t.Context())
			if err != nil {
				t.Fatalf("ListFolders after NTLM handshake: %v", err)
			}
			if len(folders) == 0 {
				t.Fatal("expected folders from authenticated NTLM server")
			}
			if sawType1.Load() == 0 || sawType3.Load() == 0 {
				t.Fatalf("expected full Type1+Type3 NTLM exchange, sawType1=%d sawType3=%d", sawType1.Load(), sawType3.Load())
			}
		})
	}
}

func TestDoRawTransportTLSAndTimeoutErrors(t *testing.T) {
	t.Parallel()

	const secretPwd = "TopSecretPwd!9876"

	t.Run("x509_untrusted_certificate", func(t *testing.T) {
		t.Parallel()
		_, serverCert := generateSelfSignedCertForHost(t, "127.0.0.1")
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		srv.TLS = &tls.Config{Certificates: []tls.Certificate{serverCert}}
		srv.StartTLS()
		t.Cleanup(srv.Close)

		client := newTestOWAClientForURL(t, srv.URL, secretPwd, 5*time.Second)
		_, err := client.ListFolders(t.Context())
		assertAPIErrorContains(t, err, ErrorKindUpstream, 0, []string{"(x509)"}, []string{secretPwd})
	})

	t.Run("tls_record_header_mismatch", func(t *testing.T) {
		t.Parallel()
		// Plain HTTP server contacted over https:// triggers HTTP-to-HTTPS TLS mismatch.
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(srv.Close)
		httpsURL := strings.Replace(srv.URL, "http://", "https://", 1)

		client := newTestOWAClientForURL(t, httpsURL, secretPwd, 5*time.Second)
		_, err := client.ListFolders(t.Context())
		assertAPIErrorContains(t, err, ErrorKindUpstream, 0, []string{"(tls)"}, []string{secretPwd})
	})

	t.Run("timeout", func(t *testing.T) {
		t.Parallel()
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			<-release
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(func() {
			close(release)
			srv.Close()
		})

		client := newTestOWAClientForURL(t, srv.URL, secretPwd, 80*time.Millisecond)
		_, err := client.ListFolders(t.Context())
		assertAPIErrorContains(t, err, ErrorKindUpstream, 0, []string{"(timeout)"}, []string{secretPwd})
	})
}

func TestDoRawTransportDialEOFAndCancelErrors(t *testing.T) {
	t.Parallel()

	const secretPwd = "TopSecretPwd!9876"

	t.Run("dial_connection_refused", func(t *testing.T) {
		t.Parallel()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()

		client := newTestOWAClientForURL(t, "http://"+addr, secretPwd, 2*time.Second)
		_, err = client.ListFolders(t.Context())
		assertAPIErrorContains(t, err, ErrorKindUpstream, 0, []string{"(dial)"}, []string{secretPwd})
	})

	t.Run("eof_connection_closed_by_peer", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
				}
			}
		}))
		t.Cleanup(srv.Close)

		client := newTestOWAClientForURL(t, srv.URL, secretPwd, 5*time.Second)
		_, err := client.ListFolders(t.Context())
		assertAPIErrorContains(t, err, ErrorKindUpstream, 0, []string{"(eof)"}, []string{secretPwd})
	})

	t.Run("eof_truncated_response_body", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "1024")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("partial"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
				}
			}
		}))
		t.Cleanup(srv.Close)

		client := newTestOWAClientForURL(t, srv.URL, secretPwd, 5*time.Second)
		_, err := client.ListFolders(t.Context())
		assertAPIErrorContains(t, err, ErrorKindUpstream, http.StatusOK, []string{"чтения ответа OWA", "(eof)"}, []string{secretPwd})
	})

	t.Run("context_canceled_preserved", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(srv.Close)

		client := newTestOWAClientForURL(t, srv.URL, secretPwd, 5*time.Second)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := client.ListFolders(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})

	t.Run("transport_error_scrubs_secrets", func(t *testing.T) {
		t.Parallel()
		rawErr := errors.New("dial failed pwd=" + secretPwd + " X-OWA-CANARY=canaryVal123 Cookie: sid=xyz")
		apiErr := classifyOWATransportError(rawErr, "соединения с OWA", 0, secretPwd)
		assertAPIErrorContains(t, apiErr, ErrorKindUpstream, 0, []string{"[REDACTED]"}, []string{secretPwd, "canaryVal123", "sid=xyz"})
	})
}

func TestLoginLockedRedirects(t *testing.T) {
	t.Parallel()

	const secretPwd = "LoginSecretPwd!42"

	t.Run("same_host_non_languageselection_redirect_followed_without_lang_post", func(t *testing.T) {
		t.Parallel()
		var langPosts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/owa/":
				w.Header().Set("Location", "/owa/mail/?bO=1")
				w.WriteHeader(http.StatusFound)
			case "/owa/mail/":
				http.SetCookie(w, &http.Cookie{Name: owaCanaryCookieName, Value: "same-host-canary", Path: "/"})
				w.WriteHeader(http.StatusOK)
			case "/owa/lang.owa":
				langPosts.Add(1)
				w.WriteHeader(http.StatusOK)
			case "/owa/service.svc":
				var req map[string]any
				_ = json.NewDecoder(r.Body).Decode(&req)
				writeMockOWAResponse(t, w, r.URL.Query().Get("action"), asMap(req["Body"]), nil)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		client := newTestOWAClientForURL(t, srv.URL, secretPwd, 5*time.Second)
		folders, err := client.ListFolders(t.Context())
		if err != nil {
			t.Fatalf("ListFolders via same-host redirect: %v", err)
		}
		if len(folders) == 0 {
			t.Fatal("expected folders after same-host redirect")
		}
		if langPosts.Load() != 0 {
			t.Fatalf("expected 0 lang.owa posts for non-languageselection redirect, got %d", langPosts.Load())
		}
	})

	t.Run("fba_redirect_diagnosed_without_lang_post_or_secret_leak", func(t *testing.T) {
		t.Parallel()
		var langPosts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/owa/lang.owa" {
				langPosts.Add(1)
			}
			w.Header().Set("Location", "/owa/auth/logon.aspx?replaceCurrent=1&token=SECRET_FBA_TOKEN&X-OWA-CANARY=LEAKED_CANARY")
			w.WriteHeader(http.StatusFound)
		}))
		t.Cleanup(srv.Close)

		client := newTestOWAClientForURL(t, srv.URL, secretPwd, 5*time.Second)
		_, err := client.ListFolders(t.Context())
		assertAPIErrorContains(t, err, ErrorKindAuth, http.StatusFound,
			[]string{"FBA", "HTTP 302", "location=/owa/auth/logon.aspx", "has_canary=false"},
			[]string{"SECRET_FBA_TOKEN", "LEAKED_CANARY", secretPwd},
		)
		if langPosts.Load() != 0 {
			t.Fatalf("expected 0 lang.owa posts on FBA redirect, got %d", langPosts.Load())
		}
	})

	t.Run("cross_host_redirect_rejected_and_sanitized", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://user:pass@sso.external.test/adfs/ls/?SAMLRequest=SECRET_SAML#frag=SECRET_FRAG")
			w.WriteHeader(http.StatusFound)
		}))
		t.Cleanup(srv.Close)

		client := newTestOWAClientForURL(t, srv.URL, secretPwd, 5*time.Second)
		_, err := client.ListFolders(t.Context())
		assertAPIErrorContains(t, err, ErrorKindUpstream, http.StatusFound,
			[]string{"HTTP 302", "location=https://sso.external.test/adfs/ls/", "has_canary=false"},
			[]string{"user:pass", "SECRET_SAML", "SECRET_FRAG", secretPwd},
		)
	})

	t.Run("redirect_loop_detected", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/owa/" {
				w.Header().Set("Location", "/owa/step2")
			} else {
				w.Header().Set("Location", "/owa/")
			}
			w.WriteHeader(http.StatusFound)
		}))
		t.Cleanup(srv.Close)

		client := newTestOWAClientForURL(t, srv.URL, secretPwd, 5*time.Second)
		_, err := client.ListFolders(t.Context())
		assertAPIErrorContains(t, err, ErrorKindUpstream, http.StatusFound,
			[]string{"HTTP 302", "location=/owa/", "has_canary=false"},
			[]string{secretPwd},
		)
	})
}

func TestLoginLockedStatusDiagnostics(t *testing.T) {
	t.Parallel()

	const secretPwd = "LoginSecretPwd!42"

	t.Run("http_200_missing_canary_reports_status_and_has_canary_false", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html>login page</html>"))
		}))
		t.Cleanup(srv.Close)

		client := newTestOWAClientForURL(t, srv.URL, secretPwd, 5*time.Second)
		_, err := client.ListFolders(t.Context())
		assertAPIErrorContains(t, err, ErrorKindUpstream, http.StatusOK,
			[]string{"HTTP 200", "location=-", "has_canary=false"},
			[]string{secretPwd},
		)
	})

	t.Run("http_401_reports_auth_error_with_status_and_has_canary", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}))
		t.Cleanup(srv.Close)

		client := newTestOWAClientForURL(t, srv.URL, secretPwd, 5*time.Second)
		_, err := client.ListFolders(t.Context())
		assertAPIErrorContains(t, err, ErrorKindAuth, http.StatusUnauthorized,
			[]string{"HTTP 401", "location=-", "has_canary=false"},
			[]string{secretPwd},
		)
	})

	t.Run("http_500_with_canary_cookie_reports_has_canary_true_without_cookie_value", func(t *testing.T) {
		t.Parallel()
		const canarySecret = "super-secret-canary-cookie-999"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.SetCookie(w, &http.Cookie{Name: owaCanaryCookieName, Value: canarySecret, Path: "/"})
			w.WriteHeader(http.StatusInternalServerError)
		}))
		t.Cleanup(srv.Close)

		client := newTestOWAClientForURL(t, srv.URL, secretPwd, 5*time.Second)
		_, err := client.ListFolders(t.Context())
		assertAPIErrorContains(t, err, ErrorKindUpstream, http.StatusInternalServerError,
			[]string{"HTTP 500", "location=-", "has_canary=true"},
			[]string{canarySecret, secretPwd},
		)
	})

	t.Run("redirect_without_location_diagnosed", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusFound)
		}))
		t.Cleanup(srv.Close)

		client := newTestOWAClientForURL(t, srv.URL, secretPwd, 5*time.Second)
		_, err := client.ListFolders(t.Context())
		assertAPIErrorContains(t, err, ErrorKindUpstream, http.StatusFound,
			[]string{"HTTP 302", "location=-", "has_canary=false"},
			[]string{secretPwd},
		)
	})
}

func newTestOWAClientForURL(t *testing.T, rawURL, password string, timeout time.Duration) *OWAClient {
	t.Helper()
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	cfg := Config{
		BaseURL:               parsed,
		Username:              `CORP\alice`,
		Password:              password,
		BypassProxy:           true,
		Locale:                DefaultLocale,
		Timezone:              DefaultTimezone,
		UserAgent:             DefaultUserAgent,
		MaxAttachmentBytes:    DefaultMaxAttachmentBytes,
		MaxBodyBytes:          DefaultMaxBodyBytes,
		Timeout:               timeout,
		AllowInsecureLoopback: true,
	}
	client, err := NewOWAClient(cfg)
	if err != nil {
		t.Fatalf("NewOWAClient: %v", err)
	}
	t.Cleanup(client.Close)
	return client
}

func assertAPIErrorContains(t *testing.T, err error, wantKind ErrorKind, wantStatus int, wantSubstrings, forbidSubstrings []string) {
	t.Helper()
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *APIError, got %T: %v", err, err)
	}
	if apiErr.Kind != wantKind {
		t.Fatalf("APIError.Kind = %q, want %q (msg=%q)", apiErr.Kind, wantKind, apiErr.Message)
	}
	if wantStatus > 0 && apiErr.StatusCode != wantStatus {
		t.Fatalf("APIError.StatusCode = %d, want %d (msg=%q)", apiErr.StatusCode, wantStatus, apiErr.Message)
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(apiErr.Message, want) {
			t.Fatalf("APIError.Message %q missing %q", apiErr.Message, want)
		}
	}
	for _, forbid := range forbidSubstrings {
		if strings.Contains(apiErr.Message, forbid) {
			t.Fatalf("APIError.Message %q leaked forbidden token %q", apiErr.Message, forbid)
		}
	}
}

func buildMockNTLMType2Challenge() []byte {
	// Minimal valid NTLMSSP Type 2 Challenge message accepted by go-ntlmssp.ProcessChallenge.
	const (
		headerLen       = 48
		negotiateFlags  = 0x00028201 // UNICODE | NTLM | TARGET_INFO
		targetInfoBytes = 4          // MsvAvEOL (id=0, len=0)
	)
	buf := make([]byte, headerLen+targetInfoBytes)
	copy(buf[0:8], "NTLMSSP\x00")
	binary.LittleEndian.PutUint32(buf[8:12], 2) // MessageType = Challenge (2)
	// TargetName varField (offset 12..19): empty
	binary.LittleEndian.PutUint32(buf[16:20], headerLen)
	// NegotiateFlags (offset 20..23)
	binary.LittleEndian.PutUint32(buf[20:24], negotiateFlags)
	// ServerChallenge (offset 24..31)
	copy(buf[24:32], []byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef})
	// Reserved (offset 32..39): zeroes
	// TargetInfo varField (offset 40..47): 4 bytes (MsvAvEOL) at offset 48
	binary.LittleEndian.PutUint16(buf[40:42], targetInfoBytes)
	binary.LittleEndian.PutUint16(buf[42:44], targetInfoBytes)
	binary.LittleEndian.PutUint32(buf[44:48], headerLen)
	// TargetInfo payload (offset 48..51): MsvAvEOL (0, 0)
	return buf
}
