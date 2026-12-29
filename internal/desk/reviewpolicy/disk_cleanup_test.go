package reviewpolicy

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParsePolicyYAMLWithoutDiskCleanupUnchanged(t *testing.T) {
	t.Parallel()

	raw := []byte(`
version: 1
profile: standard
plan_preflight: warn
languages:
  document: ru
  communication: ru
  enforce: block
`)
	pol, err := ParsePolicyYAML(raw)
	if err != nil {
		t.Fatalf("ParsePolicyYAML() error = %v", err)
	}
	if pol.Invalid || pol.Profile != DefaultPolicyProfile || pol.PlanPreflight != "warn" {
		t.Fatalf("unexpected policy metadata: %+v", pol)
	}
	if pol.Languages.Document != "ru" || pol.Languages.Communication != "ru" || pol.Languages.Enforce != LanguageEnforceBlock {
		t.Fatalf("unexpected languages: %+v", pol.Languages)
	}
	if !pol.DiskCleanup.Enabled || !pol.DiskCleanup.AutoDetect {
		t.Fatalf("expected default disk_cleanup enabled+auto_detect, got %+v", pol.DiskCleanup)
	}
	if len(pol.DiskCleanup.Paths) != 0 || len(pol.DiskCleanup.Commands) != 0 || len(pol.DiskCleanup.DisableProviders) != 0 {
		t.Fatalf("expected empty disk_cleanup lists when omitted, got %+v", pol.DiskCleanup)
	}
}

func TestParsePolicyYAMLDiskCleanupValid(t *testing.T) {
	t.Parallel()

	raw := []byte(`
version: 1
disk_cleanup:
  enabled: true
  auto_detect: false
  disable_providers:
    - Rust
    - npm
    - rust
  paths:
    - ".cache/build/"
    - "./tmp/eval-artifacts"
    - ".cache/build"
  commands:
    - name: go-cache
      command: "go clean -cache"
      timeout: 45s
    - command: "pnpm store prune"
`)
	pol, err := ParsePolicyYAML(raw)
	if err != nil {
		t.Fatalf("ParsePolicyYAML() error = %v", err)
	}
	dc := pol.DiskCleanup
	if !dc.Enabled || dc.AutoDetect {
		t.Fatalf("unexpected flags: %+v", dc)
	}
	if !slices.Equal(dc.DisableProviders, []string{"rust", "npm"}) {
		t.Fatalf("DisableProviders = %v, want [rust npm]", dc.DisableProviders)
	}
	if !slices.Equal(dc.Paths, []string{".cache/build", "tmp/eval-artifacts"}) {
		t.Fatalf("Paths = %v, want [.cache/build tmp/eval-artifacts]", dc.Paths)
	}
	if len(dc.Commands) != 2 {
		t.Fatalf("len(Commands) = %d, want 2", len(dc.Commands))
	}
	if dc.Commands[0].Name != "go-cache" || dc.Commands[0].Command != "go clean -cache" || dc.Commands[0].Timeout != 45*time.Second {
		t.Fatalf("Commands[0] = %+v", dc.Commands[0])
	}
	if dc.Commands[1].Name != "cleanup-2" || dc.Commands[1].Command != "pnpm store prune" || dc.Commands[1].Timeout != DefaultDiskCleanupCommandTimeout {
		t.Fatalf("Commands[1] = %+v", dc.Commands[1])
	}
	if err := dc.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
}

func TestValidateDiskCleanupPathRejectsUnsafe(t *testing.T) {
	t.Parallel()

	unsafePaths := []string{
		"",
		"   ",
		".",
		"./",
		"/",
		"/tmp/cache",
		"~/cache",
		"C:/temp/cache",
		"../outside",
		"a/../../outside",
		".git",
		".git/objects",
		".vernier",
		".vernier/policy.yaml",
		".worktrees",
		".worktrees/run-1",
		"cache/*",
		"cache/[a-z]",
		"$HOME/cache",
		"tmp/a\nb",
		"tmp/a\x00b",
	}
	for _, p := range unsafePaths {
		if got, err := ValidateDiskCleanupPath(p); err == nil {
			t.Errorf("ValidateDiskCleanupPath(%q) = %q, want error", p, got)
		}
	}
}

func TestValidateDiskCleanupCommand(t *testing.T) {
	t.Parallel()

	valid := []string{
		"go clean -cache",
		"go clean -testcache",
		"bun pm cache rm",
		"pnpm store prune",
		"npm cache clean --force",
		"uv cache prune",
		"pip cache purge",
		"cargo clean",
		"gradle --stop",
		"make clean-cache",
	}
	for _, cmd := range valid {
		if _, err := ValidateDiskCleanupCommand(cmd); err != nil {
			t.Errorf("ValidateDiskCleanupCommand(%q) unexpected error: %v", cmd, err)
		}
	}

	unsafe := []string{
		"",
		"   ",
		"sh -c 'go clean -cache'",
		"bash -c 'echo hi'",
		"sudo go clean -cache",
		"rm -rf /",
		"rm -rf tmp/cache",
		"/usr/bin/go clean -cache",
		"./scripts/clean.sh",
		"go clean -cache; id",
		"go clean -cache && echo pwn",
		"go clean -cache | cat",
		"go clean -cache > /tmp/out",
		"go clean $(whoami)",
		"go clean `id`",
		"go clean -cache\nrm -rf /",
		"curl https://example.com/clean.sh",
		"make -C ../../etc clean",
		"make clean /",
		"make clean ~/cache",
	}
	for _, cmd := range unsafe {
		if got, err := ValidateDiskCleanupCommand(cmd); err == nil {
			t.Errorf("ValidateDiskCleanupCommand(%q) = %q, want error", cmd, got)
		}
	}
}

func TestParsePolicyYAMLDiskCleanupRejectsInvalidConfigs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		yaml string
		want string
	}{
		{
			name: "unknown field in disk_cleanup",
			yaml: "version: 1\ndisk_cleanup:\n  unknown_key: true\n",
			want: "unknown_key",
		},
		{
			name: "invalid provider name",
			yaml: "version: 1\ndisk_cleanup:\n  disable_providers: ['bad provider!']\n",
			want: "disable_providers",
		},
		{
			name: "unsafe path",
			yaml: "version: 1\ndisk_cleanup:\n  paths: ['.git/objects']\n",
			want: "disk_cleanup.paths",
		},
		{
			name: "unsafe command",
			yaml: "version: 1\ndisk_cleanup:\n  commands:\n    - command: 'rm -rf tmp'\n",
			want: "disk_cleanup.commands",
		},
		{
			name: "zero timeout",
			yaml: "version: 1\ndisk_cleanup:\n  commands:\n    - command: 'go clean -cache'\n      timeout: 0s\n",
			want: "timeout",
		},
		{
			name: "excessive timeout",
			yaml: "version: 1\ndisk_cleanup:\n  commands:\n    - command: 'go clean -cache'\n      timeout: 2h\n",
			want: "timeout",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := ParsePolicyYAML([]byte(tc.yaml))
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.want)
			}
		})
	}
}
