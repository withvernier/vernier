package deskclient_test

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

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
		defer c.HTTP.CloseIdleConnections()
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
		defer c.HTTP.CloseIdleConnections()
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
