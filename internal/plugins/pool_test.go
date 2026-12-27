package plugins

import (
	"slices"
	"testing"

	"vernier/pkg/pluginapi"
)

func TestBuildSandboxSpecExtractsURLConfigHosts(t *testing.T) {
	manifest := &pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1,
		ID:              "vrn-plugin-jira",
		Name:            "Jira",
		Version:         "1.0.0",
		Capabilities:    []pluginapi.Capability{pluginapi.CapabilityToolsProvide},
		ConfigSchema: pluginapi.ConfigSchema{
			Fields: []pluginapi.ConfigField{
				{Name: "base_url", Type: pluginapi.FieldTypeURL, Required: true},
				{Name: "mirror_url", Type: pluginapi.FieldTypeURL, Default: "https://mirror.corp.local/api"},
				{Name: "note", Type: pluginapi.FieldTypeString},
			},
		},
	}
	disc := DiscoveredPlugin{
		ID:        manifest.ID,
		PluginDir: "/opt/plugins/jira",
		Manifest:  manifest,
	}
	reg := &Registry{
		entries: map[string]*pluginEntry{
			manifest.ID: {
				discovered: disc,
				config: map[string]any{
					"base_url":  "https://Jira.Corp.Local:8443/jira",
					"note":      "https://ignored-non-url.example.com",
					"extra_url": "https://ignored-undeclared.example.com",
				},
			},
		},
	}

	spec := reg.buildSandboxSpec(disc, "/tmp/worker-1")
	if spec == nil {
		t.Fatal("expected non-nil SandboxSpec")
	}
	if spec.NetworkMode != "allowlist_https" {
		t.Fatalf("NetworkMode = %q, want %q", spec.NetworkMode, "allowlist_https")
	}
	wantHosts := []string{"jira.corp.local", "mirror.corp.local"}
	if !slices.Equal(spec.AllowedHosts, wantHosts) {
		t.Fatalf("AllowedHosts = %v, want %v", spec.AllowedHosts, wantHosts)
	}
	if spec.PluginDir != "/opt/plugins/jira" || spec.ScratchDir != "/tmp/worker-1" {
		t.Fatalf("unexpected dirs: PluginDir=%q ScratchDir=%q", spec.PluginDir, spec.ScratchDir)
	}
}

func TestBuildSandboxSpecMergesPermissionsAndConfigWithoutDuplicates(t *testing.T) {
	manifest := &pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1,
		ID:              "vrn-plugin-confluence",
		Name:            "Confluence",
		Version:         "1.0.0",
		Capabilities:    []pluginapi.Capability{pluginapi.CapabilityToolsProvide},
		Permissions: pluginapi.Permissions{
			Network: []string{"wiki.example.com", "api.example.com"},
		},
		ConfigSchema: pluginapi.ConfigSchema{
			Fields: []pluginapi.ConfigField{
				{Name: "base_url", Type: pluginapi.FieldTypeURL},
				{Name: "backup_url", Type: pluginapi.FieldTypeURL},
			},
		},
	}
	disc := DiscoveredPlugin{ID: manifest.ID, PluginDir: "/opt/plugins/cf", Manifest: manifest}
	reg := &Registry{}

	spec := reg.buildSandboxSpecWithConfig(disc, "/tmp/worker-2", map[string]any{
		"base_url":   "https://WIKI.EXAMPLE.COM/confluence",
		"backup_url": "https://backup.example.com",
	})
	if spec == nil {
		t.Fatal("expected non-nil SandboxSpec")
	}
	if spec.NetworkMode != "allowlist_https" {
		t.Fatalf("NetworkMode = %q, want allowlist_https", spec.NetworkMode)
	}
	wantHosts := []string{"wiki.example.com", "api.example.com", "backup.example.com"}
	if !slices.Equal(spec.AllowedHosts, wantHosts) {
		t.Fatalf("AllowedHosts = %v, want %v", spec.AllowedHosts, wantHosts)
	}
}

func TestBuildSandboxSpecRejectsUnsafeURLsAndAllowsLoopbackHTTP(t *testing.T) {
	manifest := &pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersionV1,
		ID:              "vrn-plugin-selfhosted",
		Name:            "SelfHosted",
		Version:         "1.0.0",
		Capabilities:    []pluginapi.Capability{pluginapi.CapabilityToolsProvide},
		ConfigSchema: pluginapi.ConfigSchema{
			Fields: []pluginapi.ConfigField{
				{Name: "base_url", Type: pluginapi.FieldTypeURL},
			},
		},
	}
	disc := DiscoveredPlugin{ID: manifest.ID, PluginDir: "/opt/plugins/sh", Manifest: manifest}
	reg := &Registry{}

	cases := []struct {
		name      string
		rawURL    string
		wantMode  string
		wantHosts []string
	}{
		{
			name:      "http non-loopback rejected",
			rawURL:    "http://jira.corp.local",
			wantMode:  "none",
			wantHosts: nil,
		},
		{
			name:      "embedded credentials rejected",
			rawURL:    "https://user:pass@jira.corp.local",
			wantMode:  "none",
			wantHosts: nil,
		},
		{
			name:      "query string rejected",
			rawURL:    "https://jira.corp.local?token=1",
			wantMode:  "none",
			wantHosts: nil,
		},
		{
			name:      "fragment rejected",
			rawURL:    "https://jira.corp.local#frag",
			wantMode:  "none",
			wantHosts: nil,
		},
		{
			name:      "http ipv4 loopback allowed",
			rawURL:    "http://127.0.0.1:18080/api",
			wantMode:  "allowlist_https",
			wantHosts: []string{"127.0.0.1"},
		},
		{
			name:      "http ipv6 loopback allowed",
			rawURL:    "http://[::1]:18080/api",
			wantMode:  "allowlist_https",
			wantHosts: []string{"::1"},
		},
		{
			name:      "empty url keeps network none",
			rawURL:    "",
			wantMode:  "none",
			wantHosts: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := reg.buildSandboxSpecWithConfig(disc, "/tmp/worker-3", map[string]any{"base_url": tc.rawURL})
			if spec == nil {
				t.Fatal("expected non-nil SandboxSpec")
			}
			if spec.NetworkMode != tc.wantMode {
				t.Fatalf("NetworkMode = %q, want %q", spec.NetworkMode, tc.wantMode)
			}
			if !slices.Equal(spec.AllowedHosts, tc.wantHosts) {
				t.Fatalf("AllowedHosts = %v, want %v", spec.AllowedHosts, tc.wantHosts)
			}
		})
	}
}

func TestBuildSandboxSpecDisabledReturnsNil(t *testing.T) {
	reg := &Registry{opts: RegistryOptions{DisableSandbox: true}}
	spec := reg.buildSandboxSpec(DiscoveredPlugin{ID: "vrn-plugin-jira"}, "/tmp/worker-4")
	if spec != nil {
		t.Fatalf("expected nil SandboxSpec when DisableSandbox=true, got %+v", spec)
	}
}
