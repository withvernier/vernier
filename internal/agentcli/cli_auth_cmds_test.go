package agentcli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/agentcli/deskclient"
)

func TestRunLoginStrictAuthMeAndRevisionFallback(t *testing.T) {
	t.Run("rejects /api/auth/me HTTP 200 with authenticated=false", func(t *testing.T) {
		t.Setenv("VRN_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/auth/me" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"authenticated":false,"mode":"local"}`))
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()

		var out, errOut bytes.Buffer
		err := RunLogin(t.Context(), LoginOptions{
			Server: srv.URL,
			Token:  "vrn_pat_fake",
		}, strings.NewReader(""), &out, &errOut)
		if !errors.Is(err, deskclient.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized for authenticated=false, got %v", err)
		}
		if got := deskclient.LookupHostToken(srv.URL); got != "" {
			t.Fatalf("token must not be saved on failed auth, got %q", got)
		}
	})

	t.Run("does not treat public /api/capabilities 200 as valid token when /api/auth/me is 404", func(t *testing.T) {
		t.Setenv("VRN_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
		var capHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/auth/me":
				w.WriteHeader(http.StatusNotFound)
			case "/api/capabilities":
				capHits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"mode":"remote"}`))
			case "/api/revision":
				if r.Header.Get("Authorization") != "Bearer vrn_pat_good" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`12`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		var out, errOut bytes.Buffer
		err := RunLogin(t.Context(), LoginOptions{
			Server: srv.URL,
			Token:  "vrn_pat_bad",
		}, strings.NewReader(""), &out, &errOut)
		if !errors.Is(err, deskclient.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized for bad token on /api/revision, got %v", err)
		}
		if capHits.Load() != 0 {
			t.Fatalf("vrn login must not call /api/capabilities, got %d hits", capHits.Load())
		}

		out.Reset()
		err = RunLogin(t.Context(), LoginOptions{
			Server: srv.URL,
			Token:  "vrn_pat_good",
			JSON:   true,
		}, strings.NewReader(""), &out, &errOut)
		if err != nil {
			t.Fatalf("valid token on /api/revision failed: %v", err)
		}
		if !strings.Contains(out.String(), `"/api/revision"`) {
			t.Fatalf("expected validated_via=/api/revision, got %s", out.String())
		}
	})
}

func TestRunLogoutBestEffortRevocationAndUnreachableFallback(t *testing.T) {
	t.Run("posts /p/<project>/api/auth/logout with bearer before deleting credentials", func(t *testing.T) {
		t.Setenv("VRN_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
		t.Setenv("VRN_SERVER_URL", "")
		t.Setenv("VRN_TOKEN", "")

		var gotPath, gotAuth string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				gotPath = r.URL.Path
				gotAuth = r.Header.Get("Authorization")
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"ok":true}`))
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()

		if err := deskclient.SaveHostToken(srv.URL, "vrn_pat_logout_me", "alice"); err != nil {
			t.Fatalf("SaveHostToken: %v", err)
		}
		if err := deskclient.UpsertProfile("corp", deskclient.ProfileConfig{
			URL:     srv.URL,
			Project: "myproj",
		}, true); err != nil {
			t.Fatalf("UpsertProfile: %v", err)
		}

		var out bytes.Buffer
		if err := RunLogout(LogoutOptions{JSON: true}, &out); err != nil {
			t.Fatalf("RunLogout: %v", err)
		}
		if gotPath != "/p/myproj/api/auth/logout" || gotAuth != "Bearer vrn_pat_logout_me" {
			t.Fatalf("logout request = (%q, %q), want (/p/myproj/api/auth/logout, Bearer vrn_pat_logout_me)", gotPath, gotAuth)
		}
		if tok := deskclient.LookupHostToken(srv.URL); tok != "" {
			t.Fatalf("expected credentials removed, got %q", tok)
		}
	})

	t.Run("succeeds locally when remote server is unreachable", func(t *testing.T) {
		t.Setenv("VRN_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
		t.Setenv("VRN_SERVER_URL", "")
		t.Setenv("VRN_TOKEN", "")

		deadSrv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		deadURL := deadSrv.URL
		deadSrv.Close()

		if err := deskclient.SaveHostToken(deadURL, "vrn_pat_offline", "bob"); err != nil {
			t.Fatalf("SaveHostToken: %v", err)
		}
		var out bytes.Buffer
		if err := RunLogout(LogoutOptions{Server: deadURL, JSON: true}, &out); err != nil {
			t.Fatalf("RunLogout must not fail when server is unreachable: %v", err)
		}
		if tok := deskclient.LookupHostToken(deadURL); tok != "" {
			t.Fatalf("expected credentials removed offline, got %q", tok)
		}
	})

	t.Run("RunLogoutContext propagates caller context cancellation while still clearing local credentials", func(t *testing.T) {
		t.Setenv("VRN_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
		t.Setenv("VRN_SERVER_URL", "")
		t.Setenv("VRN_TOKEN", "")

		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			<-r.Context().Done()
		}))
		defer srv.Close()

		if err := deskclient.SaveHostToken(srv.URL, "vrn_pat_canceled", "carol"); err != nil {
			t.Fatalf("SaveHostToken: %v", err)
		}
		if err := deskclient.UpsertProfile("corp", deskclient.ProfileConfig{
			URL: srv.URL,
		}, true); err != nil {
			t.Fatalf("UpsertProfile: %v", err)
		}

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		start := time.Now()
		var out bytes.Buffer
		if err := RunLogoutContext(ctx, LogoutOptions{JSON: true}, &out); err != nil {
			t.Fatalf("RunLogoutContext with canceled ctx: %v", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("RunLogoutContext ignored canceled caller context and took %v", elapsed)
		}
		if hits.Load() != 0 {
			t.Fatalf("expected canceled caller context to skip remote HTTP call, got %d hits", hits.Load())
		}
		if tok := deskclient.LookupHostToken(srv.URL); tok != "" {
			t.Fatalf("expected credentials removed after canceled remote logout, got %q", tok)
		}
	})
}
