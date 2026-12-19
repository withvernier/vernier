package runtimeconfig

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIntegrationProfileRejectsAPIBaseOutsideRemoteAuthority(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, ".vernier")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, base := range []string{
		"https://mirror.example.invalid/api/v3",
		"https://code.example.invalid:9443/api/v3",
		"http://code.example.invalid:8443/api/v3",
		"https://user@code.example.invalid:8443/api/v3",
	} {
		t.Run(base, func(t *testing.T) {
			cfg := "integrations:\n  pr_hosts:\n    code.example.invalid:8443:\n      provider: github\n      api_base: " + base + "\n"
			if err := os.WriteFile(filepath.Join(dir, "runtime.yaml"), []byte(cfg), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(); err == nil {
				t.Fatal("expected runtime config to reject an untrusted PR API base")
			}
		})
	}
}
