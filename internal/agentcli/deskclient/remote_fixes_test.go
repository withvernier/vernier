package deskclient_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"vernier/internal/agentcli/deskclient"
)

func TestLocalWithActorSurfacesResolveClientConfigErrors(t *testing.T) {
	t.Setenv("VRN_CONFIG_DIR", t.TempDir())
	t.Setenv("VRN_SERVER_URL", "")
	t.Setenv("VRN_PROFILE", "")
	t.Setenv("VRN_PORT", "")

	t.Run("invalid --server does not fall back to 127.0.0.1", func(t *testing.T) {
		restore := deskclient.PushActiveTarget(deskclient.ActiveTarget{
			Server:         "ftp://invalid.example.com",
			ServerExplicit: true,
		})
		defer restore()

		c := deskclient.LocalWithActor(deskclient.DefaultPort, "operator")
		defer c.Close()
		if c.ConfigErr == nil {
			t.Fatalf("expected ConfigErr for invalid --server, got client %+v", c)
		}
		if _, err := c.DoDesk(t.Context(), http.MethodGet, "/api/revision", nil, ""); err == nil || !strings.Contains(err.Error(), "https://") {
			t.Fatalf("DoDesk err = %v, want invalid server URL error", err)
		}
		if err := c.WaitRevisionEvent(t.Context(), 1); err == nil {
			t.Fatal("WaitRevisionEvent must surface ConfigErr")
		}
	})

	t.Run("broken --ca-cert does not fall back to 127.0.0.1", func(t *testing.T) {
		missingCA := filepath.Join(t.TempDir(), "missing-ca.pem")
		restore := deskclient.PushActiveTarget(deskclient.ActiveTarget{
			Server:         "https://desk.example.com",
			ServerExplicit: true,
			CACert:         missingCA,
		})
		defer restore()

		c := deskclient.LocalWithActor(deskclient.DefaultPort, "agent")
		defer c.Close()
		if c.ConfigErr == nil {
			t.Fatalf("expected ConfigErr for missing --ca-cert, got client %+v", c)
		}
		var rev int64
		if err := c.Request(t.Context(), http.MethodGet, "/api/revision", nil, &rev); err == nil || !strings.Contains(err.Error(), "CA") {
			t.Fatalf("Request err = %v, want CA cert error", err)
		}
	})
}

func TestVRNPortDoesNotOverrideRemoteURLOrProfile(t *testing.T) {
	cfgDir := filepath.Join(t.TempDir(), "cfg")
	t.Setenv("VRN_CONFIG_DIR", cfgDir)
	t.Setenv("VRN_PORT", "8795")
	t.Setenv("VRN_SERVER_URL", "")
	t.Setenv("VRN_PROFILE", "")

	if err := deskclient.UpsertProfile("prod", deskclient.ProfileConfig{
		URL:     "https://prod.example.com",
		Project: "alpha",
	}, true); err != nil {
		t.Fatalf("UpsertProfile: %v", err)
	}

	// 1. ActiveTarget with PortExplicit=false and port=8795 (from VRN_PORT) still picks VRN_SERVER_URL.
	t.Setenv("VRN_SERVER_URL", "https://env.example.com")
	restore := deskclient.PushActiveTarget(deskclient.ActiveTarget{
		PortExplicit: false,
	})
	c := deskclient.LocalWithActor(8795, "operator")
	restore()
	if !c.Remote || c.EffectiveBaseURL() != "https://env.example.com" {
		t.Fatalf("VRN_SERVER_URL lost to VRN_PORT: remote=%v baseURL=%q", c.Remote, c.EffectiveBaseURL())
	}

	// 2. Without PushActiveTarget, VRN_PORT=8795 still lets config profile win.
	t.Setenv("VRN_SERVER_URL", "")
	c = deskclient.LocalWithActor(8795, "agent")
	if !c.Remote || c.EffectiveBaseURL() != "https://prod.example.com/p/alpha" {
		t.Fatalf("profile lost to VRN_PORT: remote=%v baseURL=%q", c.Remote, c.EffectiveBaseURL())
	}

	// 3. Explicit --profile wins over VRN_PORT.
	restore = deskclient.PushActiveTarget(deskclient.ActiveTarget{
		Profile:      "prod",
		PortExplicit: false,
	})
	c = deskclient.LocalWithActor(8795, "operator")
	restore()
	if !c.Remote || c.EffectiveBaseURL() != "https://prod.example.com/p/alpha" {
		t.Fatalf("explicit --profile lost to VRN_PORT: remote=%v baseURL=%q", c.Remote, c.EffectiveBaseURL())
	}

	// 4. Explicit --port flag (PortExplicit=true) overrides VRN_SERVER_URL and default profile.
	t.Setenv("VRN_SERVER_URL", "https://env.example.com")
	restore = deskclient.PushActiveTarget(deskclient.ActiveTarget{
		PortExplicit: true,
	})
	c = deskclient.LocalWithActor(8795, "operator")
	restore()
	if c.Remote || c.EffectiveBaseURL() != "http://127.0.0.1:8795" {
		t.Fatalf("explicit --port should force local loopback: remote=%v baseURL=%q", c.Remote, c.EffectiveBaseURL())
	}
}

func TestClientIsRemoteCoversSSHTunnelsAndLoopback(t *testing.T) {
	cases := []struct {
		name string
		c    deskclient.Client
		want bool
	}{
		{name: "zero client", c: deskclient.Client{}, want: false},
		{name: "local 127.0.0.1", c: deskclient.Client{Origin: "http://127.0.0.1:8791"}, want: false},
		{name: "local localhost", c: deskclient.Client{Origin: "http://localhost:8791"}, want: false},
		{name: "local ipv6 loopback", c: deskclient.Client{Origin: "http://[::1]:8791"}, want: false},
		{name: "https localhost ssh tunnel", c: deskclient.Client{Origin: "https://localhost:8443", BaseURL: "https://localhost:8443/p/proj"}, want: true},
		{name: "http loopback with Remote flag", c: deskclient.Client{Origin: "http://127.0.0.1:8443", BaseURL: "http://127.0.0.1:8443/p/proj", Remote: true}, want: true},
		{name: "remote hostname", c: deskclient.Client{Origin: "https://desk.example.com"}, want: true},
	}
	for _, tc := range cases {
		if got := tc.c.IsRemote(); got != tc.want {
			t.Errorf("%s: IsRemote() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRequestSearchMapsUnauthorizedAndRemoteAuthForbidden(t *testing.T) {
	mode := "401"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "401":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid_token"}`))
		case "403_auth":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"invalid_token","detail":"expired token"}`))
		case "403_access_denied":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"status":"access_denied"}`))
		case "404_then_401":
			if r.URL.Path == "/api/search" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(srv.Close)

	c, err := deskclient.NewRemoteClient(deskclient.RemoteConfig{ServerURL: srv.URL, Token: "tok", Actor: "agent"})
	if err != nil {
		t.Fatalf("NewRemoteClient: %v", err)
	}
	defer c.Close()

	mode = "401"
	if _, err := c.RequestSearch(t.Context(), []byte(`{"query":"q"}`)); !errors.Is(err, deskclient.ErrUnauthorized) {
		t.Fatalf("401 RequestSearch err = %v, want ErrUnauthorized", err)
	}

	mode = "403_auth"
	if _, err := c.RequestSearch(t.Context(), []byte(`{"query":"q"}`)); !errors.Is(err, deskclient.ErrUnauthorized) {
		t.Fatalf("403 auth RequestSearch err = %v, want ErrUnauthorized", err)
	}

	mode = "403_access_denied"
	resp, err := c.RequestSearch(t.Context(), []byte(`{"query":"q"}`))
	if err != nil || resp.Status != "access_denied" {
		t.Fatalf("403 access_denied got (%+v, %v), want status=access_denied nil err", resp, err)
	}

	mode = "404_then_401"
	if _, err := c.RequestSearch(t.Context(), []byte(`{"query":"q"}`)); !errors.Is(err, deskclient.ErrUnauthorized) {
		t.Fatalf("404->401 legacy find err = %v, want ErrUnauthorized", err)
	}
}

func TestNilHTTPAndStreamClientsAreRaceFreeAndCloseIsSafe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/events" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: update\ndata: {\"rev\":5}\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`5`))
	}))
	t.Cleanup(srv.Close)

	var nilClient *deskclient.Client
	nilClient.Close()

	c := &deskclient.Client{Origin: srv.URL, BaseURL: srv.URL, Remote: true}
	defer c.Close()

	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for range 6 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			res, err := c.DoDeskOnce(t.Context(), http.MethodGet, "/api/revision", nil, "")
			if err != nil {
				errs <- err
				return
			}
			_ = res.Body.Close()
		}()
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			if err := c.WaitRevisionEvent(ctx, 1); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent nil-transport call failed: %v", err)
	}
}
