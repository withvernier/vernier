package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"vernier/internal/desk/knowledge"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

func TestRAGPluginProviderErrorMapping(t *testing.T) {
	t.Parallel()

	if p := newAppPluginSourceProvider(nil); p != nil {
		t.Fatalf("newAppPluginSourceProvider(nil) = %v, want nil", p)
	}
	if p := newToolsBridgeSourceProvider(nil); p != nil {
		t.Fatalf("newToolsBridgeSourceProvider(nil) = %v, want nil", p)
	}

	t.Run("resolver failure maps to 503", func(t *testing.T) {
		p := newToolsBridgeSourceProvider(func() (*plugins.ToolsBridge, error) {
			return nil, errors.New("runtime down")
		})
		for _, call := range []func() error{
			func() error { _, err := p.ListSources(t.Context(), "demo", "", "", 10); return err },
			func() error { _, err := p.FetchSource(t.Context(), "demo", "demo://1", 1024); return err },
		} {
			var srcErr *knowledge.PluginSourceError
			if err := call(); !errors.As(err, &srcErr) || srcErr.Status != http.StatusServiceUnavailable {
				t.Fatalf("got err=%v, want PluginSourceError 503", err)
			}
		}
	})

	t.Run("sentinel and RPC error statuses", func(t *testing.T) {
		if got := mapToolsBridgeSourceError(nil); got != nil {
			t.Fatalf("mapToolsBridgeSourceError(nil) = %v, want nil", got)
		}
		cases := []struct {
			name string
			err  error
			want int
		}{
			{"deadline exceeded", context.DeadlineExceeded, http.StatusGatewayTimeout},
			{"write approval required", plugins.ErrWriteToolApprovalRequired, http.StatusForbidden},
			{"plugin not found", fmt.Errorf("lookup: %w", plugins.ErrPluginNotFound), http.StatusNotFound},
			{"tool not found", plugins.ErrToolNotFound, http.StatusNotFound},
			{"plugin disabled", plugins.ErrPluginDisabled, http.StatusConflict},
			{"plugin drifted", plugins.ErrPluginDrifted, http.StatusConflict},
			{"pin mismatch", plugins.ErrPinMismatch, http.StatusConflict},
			{"schema drift", plugins.ErrSchemaDrift, http.StatusConflict},
			{"capability unavailable", plugins.ErrCapabilityUnavailable, http.StatusBadRequest},
			{"untrusted plugin", plugins.ErrUntrustedPlugin, http.StatusBadRequest},
			{"invalid source uri", pluginapi.ErrInvalidSourceURI, http.StatusBadRequest},
			{"invalid source request", pluginapi.ErrInvalidSourceRequest, http.StatusBadRequest},
			{"invalid tool output", plugins.ErrInvalidToolOutput, http.StatusBadGateway},
			{"transport closed", plugins.ErrTransportClosed, http.StatusBadGateway},
			{"protocol", plugins.ErrProtocol, http.StatusBadGateway},
			{"pool closed", plugins.ErrPoolClosed, http.StatusBadGateway},
			{"rpc invalid params", pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "bad arg"), http.StatusBadRequest},
			{"rpc method not found", pluginapi.NewRPCError(pluginapi.ErrCodeMethodNotFound, "missing"), http.StatusNotFound},
			{"rpc capability denied", pluginapi.NewRPCError(pluginapi.ErrCodeCapabilityDenied, "denied"), http.StatusForbidden},
			{"rpc payload too large", pluginapi.NewRPCError(pluginapi.ErrCodePayloadTooLarge, "too big"), http.StatusRequestEntityTooLarge},
			{"rpc timeout", pluginapi.NewRPCError(pluginapi.ErrCodeTimeout, "slow"), http.StatusGatewayTimeout},
			{"rpc unavailable", pluginapi.NewRPCError(pluginapi.ErrCodeUnavailable, "down"), http.StatusServiceUnavailable},
			{"rpc not initialized", pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "booting"), http.StatusServiceUnavailable},
			{"rpc internal", pluginapi.NewRPCError(pluginapi.ErrCodeInternal, "boom"), http.StatusBadGateway},
			{"rpc unknown", pluginapi.NewRPCError(-32099, ""), http.StatusBadGateway},
			{"generic error", errors.New("unexpected upstream error"), http.StatusBadGateway},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				mapped := mapToolsBridgeSourceError(tc.err)
				var srcErr *knowledge.PluginSourceError
				if !errors.As(mapped, &srcErr) || srcErr.Status != tc.want {
					t.Fatalf("mapToolsBridgeSourceError(%v) = %v, want status %d", tc.err, mapped, tc.want)
				}
				if strings.TrimSpace(srcErr.Message) == "" {
					t.Fatalf("empty PluginSourceError.Message for %s", tc.name)
				}
			})
		}
	})

	t.Run("sanitizes secrets control chars and utf8 truncation", func(t *testing.T) {
		secret := "ghp" + "_" + strings.Repeat("a", 36)
		raw := "failed\nwith\x00token=" + secret
		got := sanitizePluginSourceErrMsg(raw, "fallback")
		if strings.Contains(got, secret) || strings.ContainsAny(got, "\r\n\x00") {
			t.Fatalf("sanitized message leaked secret or control char: %q", got)
		}

		longCyrillic := strings.Repeat("Ж", 400)
		truncated := sanitizePluginSourceErrMsg(longCyrillic, "fallback")
		if len(truncated) > maxPluginSourceErrLen || !utf8.ValidString(truncated) {
			t.Fatalf("truncated UTF-8 invalid: len=%d valid=%v", len(truncated), utf8.ValidString(truncated))
		}
	})
}

func TestRAGPluginProviderToolsBridgeRoundTrip(t *testing.T) {
	const host = "127.0.0.1:8791"
	app, h, _, manifest := setupTestPluginAppAndRegistry(t, host)
	opTok := app.OperatorToken()
	provider := newAppPluginSourceProvider(app)

	// Disabled/untrusted plugin must fail closed with structured HTTP status.
	var srcErr *knowledge.PluginSourceError
	if _, err := provider.ListSources(t.Context(), manifest.ID, "", "", 10); !errors.As(err, &srcErr) || srcErr.Status != http.StatusConflict {
		t.Fatalf("ListSources before enable = %v, want 409 PluginSourceError", err)
	}

	if rec := doPluginAPIRequest(h, host, opTok, http.MethodPost, "/api/plugins/"+manifest.ID+"/trust", ""); rec.Code != http.StatusOK {
		t.Fatalf("trust = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doPluginAPIRequest(h, host, opTok, http.MethodPost, "/api/plugins/"+manifest.ID+"/enable", ""); rec.Code != http.StatusOK {
		t.Fatalf("enable = %d: %s", rec.Code, rec.Body.String())
	}

	listRes, err := provider.ListSources(t.Context(), manifest.ID, "gh://org/app/", "", 10)
	if err != nil {
		t.Fatalf("ListSources: %v", err)
	}
	if len(listRes.Items) != 1 || listRes.Items[0].URI != "gh://org/app/issues/1" || listRes.Items[0].Title != "#1: Demo" {
		t.Fatalf("unexpected ListSources result: %+v", listRes)
	}

	fetchRes, err := provider.FetchSource(t.Context(), manifest.ID, "gh://org/app/issues/1", 64<<10)
	if err != nil {
		t.Fatalf("FetchSource: %v", err)
	}
	if fetchRes.Item.URI != "gh://org/app/issues/1" || fetchRes.Item.MIMEType != "text/markdown" || !strings.Contains(fetchRes.Content, "Body text") {
		t.Fatalf("unexpected FetchSource result: %+v", fetchRes)
	}

	if _, err := provider.ListSources(t.Context(), "unknown.plugin", "", "", 10); !errors.As(err, &srcErr) || srcErr.Status != http.StatusNotFound {
		t.Fatalf("unknown plugin ListSources = %v, want 404 PluginSourceError", err)
	}
	if _, err := provider.FetchSource(t.Context(), manifest.ID, "gh://org/app/../../etc/passwd", 1024); !errors.As(err, &srcErr) || srcErr.Status != http.StatusBadRequest {
		t.Fatalf("traversal FetchSource = %v, want 400 PluginSourceError", err)
	}
}

func TestRAGPluginProviderHTTPACLWithoutDB(t *testing.T) {
	const host = "127.0.0.1:8791"
	app := &App{project: "proj-acl", authRoot: t.TempDir()}
	defer app.Close()
	h := app.Handler(host)

	if rec := doPluginAPIRequest(h, host, AgentToken(app), http.MethodPost, "/api/rag/ingest/plugin", `{"plugin_id":"vernier.demo"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("agent POST /api/rag/ingest/plugin = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if rec := doPluginAPIRequest(h, host, app.ConnectorToken(), http.MethodPost, "/api/rag/ingest/plugin", `{"plugin_id":"vernier.demo"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("connector POST /api/rag/ingest/plugin = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if rec := doPluginAPIRequest(h, host, app.OperatorToken(), http.MethodGet, "/api/rag/ingest/plugin", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("operator GET /api/rag/ingest/plugin = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if rec := doPluginAPIRequest(h, host, app.OperatorToken(), http.MethodPost, "/api/rag/ingest/plugin", `{"plugin_id":"vernier.demo"}`); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("operator POST /api/rag/ingest/plugin without DB = %d, want 503: %s", rec.Code, rec.Body.String())
	}
}

func TestRAGPluginProviderHTTPEndToEndPG(t *testing.T) {
	const host = "127.0.0.1:8791"
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-rag-plugin-ingest-")
	app, h, _, manifest := setupTestPluginAppAndRegistry(t, host)
	app.db = pool
	if _, _, err := migrationsFor(app).migrateWithTrace(ctx); err != nil {
		t.Fatalf("migrateWithTrace: %v", err)
	}

	opTok := app.OperatorToken()
	if rec := doPluginAPIRequest(h, host, opTok, http.MethodPost, "/api/plugins/"+manifest.ID+"/trust", ""); rec.Code != http.StatusOK {
		t.Fatalf("trust = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doPluginAPIRequest(h, host, opTok, http.MethodPost, "/api/plugins/"+manifest.ID+"/enable", ""); rec.Code != http.StatusOK {
		t.Fatalf("enable = %d: %s", rec.Code, rec.Body.String())
	}

	// Agent and connector are blocked by ACL.
	if rec := doPluginAPIRequest(h, host, AgentToken(app), http.MethodPost, "/api/rag/ingest/plugin", `{"plugin_id":"`+manifest.ID+`"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("agent POST /api/rag/ingest/plugin = %d, want 403", rec.Code)
	}
	if rec := doPluginAPIRequest(h, host, app.ConnectorToken(), http.MethodPost, "/api/rag/ingest/plugin", `{"plugin_id":"`+manifest.ID+`"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("connector POST /api/rag/ingest/plugin = %d, want 403", rec.Code)
	}

	// Invalid request parameters fail with 400.
	if rec := doPluginAPIRequest(h, host, opTok, http.MethodPost, "/api/rag/ingest/plugin", `{"plugin_id":"`+manifest.ID+`","trust":"trusted"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("trusted plugin ingest = %d, want 400: %s", rec.Code, rec.Body.String())
	}

	// Unknown plugin fails with 404 via ToolsBridge error mapping.
	if rec := doPluginAPIRequest(h, host, opTok, http.MethodPost, "/api/rag/ingest/plugin", `{"plugin_id":"missing.plugin"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("missing plugin ingest = %d, want 404: %s", rec.Code, rec.Body.String())
	}

	// End-to-end ingest through Huma -> RAGIngestHandler -> ToolsBridge -> RAG store.
	rec := doPluginAPIRequest(h, host, opTok, http.MethodPost, "/api/rag/ingest/plugin",
		`{"plugin_id":"`+manifest.ID+`","prefix":"gh://org/app/","title":"Demo Issues"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/rag/ingest/plugin = %d: %s", rec.Code, rec.Body.String())
	}
	var resp knowledge.RAGPluginIngestResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v: %s", err, rec.Body.String())
	}
	if resp.PluginID != manifest.ID || resp.Source == nil || resp.Source.SourceKey != "plugin-"+manifest.ID ||
		resp.Source.Title != "Demo Issues" || resp.Source.Trust != "untrusted" ||
		resp.FetchedItems != 1 || resp.SkippedItems != 0 || resp.IndexedDocs != 1 {
		t.Fatalf("unexpected ingest response: %+v (body=%s)", resp, rec.Body.String())
	}
}
