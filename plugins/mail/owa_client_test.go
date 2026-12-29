package mail

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseConfigValidationAndSecrets(t *testing.T) {
	t.Parallel()

	t.Run("rejects_plaintext_password_in_config", func(t *testing.T) {
		_, err := ParseConfig(map[string]any{
			"base_url": "https://owa.example.test",
			"username": `CORP\alice`,
			"password": "leaked-in-plain-config",
		}, map[string]string{"password": "secret"})
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Kind != ErrorKindValidation {
			t.Fatalf("expected validation error for plaintext password, got %v", err)
		}
	})

	t.Run("rejects_missing_secret_password_and_invalid_fields", func(t *testing.T) {
		if _, err := ParseConfig(map[string]any{
			"base_url": "https://owa.example.test",
			"username": `CORP\alice`,
		}, nil); err == nil {
			t.Fatal("expected error when secret password is missing")
		}
		if _, err := ParseConfig(map[string]any{
			"base_url":   "https://owa.example.test",
			"username":   `CORP\alice`,
			"resolve_ip": "not-an-ip",
		}, map[string]string{"password": "secret"}); err == nil {
			t.Fatal("expected error for invalid resolve_ip")
		}
		if _, err := ParseConfig(map[string]any{
			"base_url": "http://owa.example.test",
			"username": `CORP\alice`,
		}, map[string]string{"password": "secret"}); err == nil {
			t.Fatal("expected error for non-https base_url")
		}
		if _, err := ParseConfig(map[string]any{
			"base_url":              "https://owa.example.test",
			"username":              `CORP\alice`,
			"attachment_export_dir": "../escape",
		}, map[string]string{"password": "secret"}); err == nil {
			t.Fatal("expected error for traversal attachment_export_dir")
		}
	})

	t.Run("valid_config_defaults", func(t *testing.T) {
		cfg, err := ParseConfig(map[string]any{
			"base_url":        "https://owa.example.test/",
			"username":        `CORP\alice`,
			"resolve_ip":      "192.0.2.10",
			"allowed_folders": []any{"inbox", "Projects"},
		}, map[string]string{"password": "top-secret-value"})
		if err != nil {
			t.Fatalf("ParseConfig valid: %v", err)
		}
		if !cfg.BypassProxy || cfg.PollEnabled || cfg.Locale != DefaultLocale || cfg.Timezone != DefaultTimezone {
			t.Fatalf("unexpected defaults: %+v", cfg)
		}
		if !cfg.FolderAllowed("INBOX") || !cfg.FolderAllowed("projects") || cfg.FolderAllowed("deleteditems") {
			t.Fatalf("unexpected FolderAllowed behavior for %v", cfg.AllowedFolders)
		}
		if cfg.AttachmentExportDir != "" {
			t.Fatalf("expected empty attachment_export_dir by default, got %q", cfg.AttachmentExportDir)
		}
	})
}

func newMockOWASessionServer(t *testing.T, loginCalls, langPostCalls *atomic.Int32, lastSearchBody *map[string]any) *httptest.Server {
	t.Helper()
	var dropOnce401, expireOnce440 atomic.Bool
	dropOnce401.Store(true)
	expireOnce440.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("User-Agent"), "Mozilla/5.0") {
			http.Error(w, "upgrade browser", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/owa/":
			if loginCalls.Add(1) == 1 {
				w.Header().Set("Location", "/owa/languageselection.aspx")
				w.WriteHeader(http.StatusFound)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: owaCanaryCookieName, Value: "canary-token-v1", Path: "/"})
			w.WriteHeader(http.StatusOK)
		case "/owa/languageselection.aspx":
			http.SetCookie(w, &http.Cookie{Name: owaCanaryCookieName, Value: "canary-init", Path: "/"})
			w.WriteHeader(http.StatusOK)
		case "/owa/lang.owa":
			langPostCalls.Add(1)
			w.WriteHeader(http.StatusOK)
		case "/owa/service.svc":
			if dropOnce401.CompareAndSwap(true, false) {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			action := r.URL.Query().Get("action")
			if action == "FindItem" && expireOnce440.CompareAndSwap(true, false) {
				w.WriteHeader(440)
				return
			}
			if r.Header.Get(owaCanaryCookieName) != "canary-token-v1" || r.Header.Get("Action") != action {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			writeMockOWAResponse(t, w, action, asMap(req["Body"]), lastSearchBody)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestOWAClientLoginSessionExpiryFoldersMessagesAndCalendar(t *testing.T) {
	t.Parallel()

	var loginCalls, langPostCalls atomic.Int32
	var lastSearchBody map[string]any
	srv := newMockOWASessionServer(t, &loginCalls, &langPostCalls, &lastSearchBody)

	cfg, err := parseConfigWithOptions(map[string]any{
		"base_url":        srv.URL,
		"username":        `CORP\alice`,
		"allowed_folders": []string{"inbox", "Vernier"},
		"max_body_bytes":  1024,
	}, map[string]string{"password": "test-password"}, true)
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	client, err := NewOWAClient(cfg)
	if err != nil {
		t.Fatalf("NewOWAClient: %v", err)
	}
	t.Cleanup(client.Close)

	ctx := t.Context()
	folders, err := client.ListFolders(ctx)
	if err != nil {
		t.Fatalf("ListFolders: %v", err)
	}
	if len(folders) != 1 || folders[0].Name != "Vernier" || folders[0].Unread != 2 {
		t.Fatalf("expected allowed folder filtering, got %+v", folders)
	}
	if langPostCalls.Load() != 1 {
		t.Fatalf("expected 1 languageselection POST, got %d", langPostCalls.Load())
	}

	if _, err := client.ListRecent(ctx, "deleteditems", 5, 0); err == nil {
		t.Fatal("expected forbidden error for disallowed folder")
	}
	recent, err := client.ListRecent(ctx, "inbox", 10, 0)
	if err != nil || len(recent) != 1 || recent[0].ID != "msg-1" || recent[0].ConversationID != "conv-42" {
		t.Fatalf("ListRecent unexpected result: %+v err=%v", recent, err)
	}
	if loginCalls.Load() < 3 {
		t.Fatalf("expected re-login after 440, loginCalls=%d", loginCalls.Load())
	}
	found, err := client.SearchMessages(ctx, "Vernier", "Release", "subject", 5)
	if err != nil || len(found) != 1 || lastSearchBody["Restriction"] == nil {
		t.Fatalf("SearchMessages unexpected: found=%+v err=%v", found, err)
	}
	detail, err := client.GetMessage(ctx, "msg-1")
	if err != nil || detail.Subject != "Release Notes" || !strings.Contains(detail.BodyText, "Hello team") || len(detail.Attachments) != 2 {
		t.Fatalf("unexpected GetMessage detail: %+v err=%v", detail, err)
	}
	events, err := client.ListCalendar(ctx, "2026-12-29", "2026-12-30")
	if err != nil || len(events) != 2 || events[0].Location != "Room 404" || !events[1].IsCancelled || events[1].Location != "Online" {
		t.Fatalf("unexpected calendar events: %+v err=%v", events, err)
	}
	if _, err := client.ListCalendar(ctx, "2026-01-01", "2026-06-01"); err == nil {
		t.Fatal("expected error for calendar window > 90 days")
	}
}

func TestOWAClientResolveIPPreservesTLSSNI(t *testing.T) {
	t.Parallel()

	caPEM, serverCert := generateSelfSignedCertForHost(t, "owa.example.test")
	var observedSNI atomic.Value

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			observedSNI.Store(r.TLS.ServerName)
		}
		if r.URL.Path == "/owa/" {
			http.SetCookie(w, &http.Cookie{Name: owaCanaryCookieName, Value: "sni-canary", Path: "/"})
			w.WriteHeader(http.StatusOK)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		writeMockOWAResponse(t, w, r.URL.Query().Get("action"), asMap(req["Body"]), nil)
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{serverCert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	parsedSrv, _ := url.Parse(srv.URL)
	_, port, _ := net.SplitHostPort(parsedSrv.Host)

	cfg, err := ParseConfig(map[string]any{
		"base_url":    "https://owa.example.test:" + port,
		"username":    `CORP\alice`,
		"resolve_ip":  "127.0.0.1",
		"ca_cert_pem": caPEM,
	}, map[string]string{"password": "secret"})
	if err != nil {
		t.Fatalf("ParseConfig with resolve_ip + ca_cert_pem: %v", err)
	}
	client, err := NewOWAClient(cfg)
	if err != nil {
		t.Fatalf("NewOWAClient: %v", err)
	}
	t.Cleanup(client.Close)

	folders, err := client.ListFolders(t.Context())
	if err != nil {
		t.Fatalf("ListFolders via resolve_ip TLS SNI: %v", err)
	}
	if len(folders) == 0 {
		t.Fatal("expected folders from TLS SNI server")
	}
	if gotSNI, _ := observedSNI.Load().(string); gotSNI != "owa.example.test" {
		t.Fatalf("expected TLS ServerName=owa.example.test, got %q", gotSNI)
	}
}

func newMockAttachmentServer(t *testing.T, csvBytes, pdfBytes, hugeBytes []byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/owa/":
			http.SetCookie(w, &http.Cookie{Name: owaCanaryCookieName, Value: "att-canary", Path: "/"})
			w.WriteHeader(http.StatusOK)
		case "/owa/service.svc":
			writeJSON(w, map[string]any{
				"Body": map[string]any{
					"ResponseMessages": map[string]any{
						"Items": []any{
							map[string]any{
								"ResponseClass": "Success",
								"Items": []any{
									map[string]any{
										"ItemId": map[string]any{"Id": "msg-att"},
										"Attachments": []any{
											map[string]any{"AttachmentId": map[string]any{"Id": "att-csv"}, "Name": "../../evil/data.csv", "ContentType": "text/csv", "Size": len(csvBytes), "IsInline": false},
											map[string]any{"AttachmentId": map[string]any{"Id": "att-pdf"}, "Name": "spec.pdf", "ContentType": "application/pdf", "Size": len(pdfBytes), "IsInline": false},
											map[string]any{"AttachmentId": map[string]any{"Id": "att-inline"}, "Name": "logo.png", "ContentType": "image/png", "Size": 10, "IsInline": true},
											map[string]any{"AttachmentId": map[string]any{"Id": "att-huge"}, "Name": "huge.bin", "ContentType": "application/octet-stream", "Size": 500, "IsInline": false},
										},
									},
								},
							},
						},
					},
				},
			})
		case "/owa/service.svc/s/GetFileAttachment":
			switch r.URL.Query().Get("id") {
			case "att-csv":
				w.Header().Set("Content-Type", "text/csv")
				_, _ = w.Write(csvBytes)
			case "att-pdf":
				w.Header().Set("Content-Type", "application/pdf")
				_, _ = w.Write(pdfBytes)
			case "att-huge":
				_, _ = w.Write(hugeBytes)
			default:
				http.NotFound(w, r)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestOWAAttachmentsScratchFileRefAndFailClosedExport(t *testing.T) {
	t.Parallel()

	pdfBytes := []byte("%PDF-1.4 mock report")
	csvBytes := []byte("col1,col2\nval1,val2\n")
	hugeBytes := bytes.Repeat([]byte("A"), 2048)
	srv := newMockAttachmentServer(t, csvBytes, pdfBytes, hugeBytes)

	scratchDir := t.TempDir()
	cfgNoExport, err := parseConfigWithOptions(map[string]any{
		"base_url":             srv.URL,
		"username":             `CORP\alice`,
		"max_attachment_bytes": 1024,
	}, map[string]string{"password": "secret"}, true)
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	clientNoExport, err := NewOWAClient(cfgNoExport)
	if err != nil {
		t.Fatalf("NewOWAClient: %v", err)
	}
	t.Cleanup(clientNoExport.Close)

	if _, err := clientNoExport.SaveAttachment(t.Context(), "msg-att", "att-pdf", false); err == nil {
		t.Fatal("expected fail-closed error when attachment_export_dir is empty")
	} else {
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Kind != ErrorKindForbidden {
			t.Fatalf("expected ErrorKindForbidden, got %v", err)
		}
	}

	csvRes, err := clientNoExport.FetchAttachment(t.Context(), "msg-att", "att-csv", scratchDir, false)
	if err != nil || csvRes.File == nil || csvRes.File.Filename != "data.csv" || !strings.HasPrefix(csvRes.File.Path, scratchDir) || !strings.Contains(csvRes.TextContent, "val1,val2") {
		t.Fatalf("unexpected CSV fetch result: %+v err=%v", csvRes, err)
	}
	pdfRes, err := clientNoExport.FetchAttachment(t.Context(), "msg-att", "att-pdf", scratchDir, false)
	if err != nil || pdfRes.ExtractHint != "vernier.office" || pdfRes.File == nil || pdfRes.File.SizeBytes != int64(len(pdfBytes)) {
		t.Fatalf("unexpected PDF fetch result: %+v err=%v", pdfRes, err)
	}
	if _, err := clientNoExport.FetchAttachment(t.Context(), "msg-att", "att-inline", scratchDir, false); err == nil {
		t.Fatal("expected inline attachment rejection")
	}
	if _, err := clientNoExport.FetchAttachment(t.Context(), "msg-att", "att-huge", scratchDir, false); err == nil {
		t.Fatal("expected size limit rejection for oversized attachment stream")
	}

	exportDir := t.TempDir()
	cfgExport, err := parseConfigWithOptions(map[string]any{
		"base_url":              srv.URL,
		"username":              `CORP\alice`,
		"max_attachment_bytes":  1024,
		"attachment_export_dir": exportDir,
	}, map[string]string{"password": "secret"}, true)
	if err != nil {
		t.Fatalf("parseConfig export: %v", err)
	}
	clientExport, err := NewOWAClient(cfgExport)
	if err != nil {
		t.Fatalf("NewOWAClient export: %v", err)
	}
	t.Cleanup(clientExport.Close)

	save1, err := clientExport.SaveAttachment(t.Context(), "msg-att", "att-pdf", false)
	if err != nil || save1.Filename != "spec.pdf" || save1.SizeBytes != int64(len(pdfBytes)) {
		t.Fatalf("SaveAttachment #1: %+v err=%v", save1, err)
	}
	save2, err := clientExport.SaveAttachment(t.Context(), "msg-att", "att-pdf", false)
	if err != nil || save2.Filename != "spec-2.pdf" || save2.Path == save1.Path {
		t.Fatalf("SaveAttachment #2 should avoid overwrite: %+v err=%v", save2, err)
	}
	gotBytes, err := os.ReadFile(filepath.Join(exportDir, "spec.pdf"))
	if err != nil || !bytes.Equal(gotBytes, pdfBytes) {
		t.Fatalf("exported file mismatch: err=%v len=%d", err, len(gotBytes))
	}
}

func writeMockOWAResponse(t *testing.T, w http.ResponseWriter, action string, body map[string]any, captureSearch *map[string]any) {
	t.Helper()
	switch action {
	case "FindFolder":
		writeJSON(w, map[string]any{
			"Body": map[string]any{
				"ResponseMessages": map[string]any{
					"Items": []any{
						map[string]any{
							"ResponseClass": "Success",
							"RootFolder": map[string]any{
								"Folders": []any{
									map[string]any{"FolderId": map[string]any{"Id": "fld-1"}, "DisplayName": "Vernier", "TotalCount": 12, "UnreadCount": 2},
									map[string]any{"FolderId": map[string]any{"Id": "fld-2"}, "DisplayName": "Deleted Items", "TotalCount": 5, "UnreadCount": 0},
								},
							},
						},
					},
				},
			},
		})
	case "FindItem":
		if captureSearch != nil && body["Restriction"] != nil {
			*captureSearch = body
		}
		paging := asMap(body["Paging"])
		if asString(paging["__type"]) == "CalendarPageView:#Exchange" {
			writeJSON(w, map[string]any{
				"Body": map[string]any{
					"ResponseMessages": map[string]any{
						"Items": []any{
							map[string]any{
								"ResponseClass": "Success",
								"RootFolder": map[string]any{
									"Items": []any{
										map[string]any{
											"ItemId":         map[string]any{"Id": "cal-1"},
											"Start":          "2026-12-29T10:00:00",
											"End":            "2026-12-29T11:00:00",
											"Subject":        "Architecture Sync",
											"Organizer":      map[string]any{"Mailbox": map[string]any{"Name": "Alice"}},
											"Location":       map[string]any{"DisplayName": "Room 404"},
											"IsCancelled":    false,
											"MyResponseType": "Accept",
										},
										map[string]any{
											"ItemId":         map[string]any{"Id": "cal-2"},
											"Start":          "2026-12-30T14:00:00",
											"End":            "2026-12-30T14:30:00",
											"Subject":        "Cancelled Standup",
											"Organizer":      map[string]any{"Mailbox": map[string]any{"Name": "Bob"}},
											"Location":       "Online",
											"IsCancelled":    true,
											"MyResponseType": "Unknown",
										},
									},
								},
							},
						},
					},
				},
			})
			return
		}
		writeJSON(w, map[string]any{
			"Body": map[string]any{
				"ResponseMessages": map[string]any{
					"Items": []any{
						map[string]any{
							"ResponseClass": "Success",
							"RootFolder": map[string]any{
								"Items": []any{
									map[string]any{
										"ItemId":           map[string]any{"Id": "msg-1"},
										"DateTimeReceived": "2026-12-29T12:00:00Z",
										"From":             map[string]any{"Mailbox": map[string]any{"Name": "Alice", "EmailAddress": "alice@example.test"}},
										"Subject":          "Release Notes",
										"HasAttachments":   true,
										"IsRead":           false,
										"ConversationId":   map[string]any{"Id": "conv-42"},
									},
								},
							},
						},
					},
				},
			},
		})
	case "GetItem":
		writeJSON(w, map[string]any{
			"Body": map[string]any{
				"ResponseMessages": map[string]any{
					"Items": []any{
						map[string]any{
							"ResponseClass": "Success",
							"Items": []any{
								map[string]any{
									"ItemId":           map[string]any{"Id": "msg-1"},
									"DateTimeReceived": "2026-12-29T12:00:00Z",
									"From":             map[string]any{"Mailbox": map[string]any{"Name": "Alice", "EmailAddress": "alice@example.test"}},
									"ToRecipients":     []any{map[string]any{"Name": "Bob", "EmailAddress": "bob@example.test"}},
									"Subject":          "Release Notes",
									"Body":             map[string]any{"Value": "Hello team,\nSee attached specs."},
									"ConversationId":   map[string]any{"Id": "conv-42"},
									"Attachments": []any{
										map[string]any{"AttachmentId": map[string]any{"Id": "att-1"}, "Name": "spec.pdf", "Size": 100, "IsInline": false},
										map[string]any{"AttachmentId": map[string]any{"Id": "att-2"}, "Name": "sig.png", "Size": 20, "IsInline": true},
									},
								},
							},
						},
					},
				},
			},
		})
	default:
		http.Error(w, "unknown action", http.StatusBadRequest)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func generateSelfSignedCertForHost(t *testing.T, dnsName string) (string, tls.Certificate) {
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
