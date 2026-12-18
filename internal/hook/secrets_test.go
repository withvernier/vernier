package hook

import (
	"context"
	"strings"
	"testing"
)

func TestNormalizeTokenPath(t *testing.T) {
	tests := []struct {
		raw  string
		want string
	}{
		{raw: ".env", want: ".env"},
		{raw: "./.env", want: ".env"},
		{raw: "dir/../.env", want: ".env"},
		{raw: "a//b/.env", want: "a/b/.env"},
		{raw: `".e""nv"`, want: ".env"},
		{raw: `'.'env`, want: ".env"},
		{raw: `.\env`, want: ".env"},
		{raw: `$'\x2eenv'`, want: ".env"},
		{raw: `$'\x2e\x65\x6e\x76'`, want: ".env"},
		{raw: "~/.ssh//id_rsa", want: "~/.ssh/id_rsa"},
		{raw: "../outside/.env", want: "../outside/.env"},
		{raw: "/etc//shadow", want: "/etc/shadow"},
		{raw: "cmd/../openspec/architecture.yaml", want: "openspec/architecture.yaml"},
	}

	for _, tc := range tests {
		if got := NormalizeTokenPath(tc.raw); got != tc.want {
			t.Errorf("NormalizeTokenPath(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestCheckSensitivePath(t *testing.T) {
	shouldMatch := []string{
		".env",
		"./.env",
		"dir/../.env",
		"/app/.env",
		".env.local",
		".env.production",
		".env.staging",
		".env.secret",
		".env.example.local",
		".env.prod.example",
		".envrc",
		`".e""nv"`,
		`'.'env`,
		`.\env`,
		`$'\x2eenv'`,
		`$'\x2e\x65\x6e\x76'`,
		"--file=.env",
		"--env-file=.env.local",
		"if=.env",
		"-f.env",
		"file:///app/.env",
		"prod:.env",
		"server.key",
		"tls/private.pem",
		"cert.p12",
		"cert.pfx",
		"trust.jks",
		"app.keystore",
		"client.ppk",
		"id_rsa",
		"id_rsa.pub",
		"id_ed25519",
		"id_ed25519.pub",
		"id_ecdsa",
		"id_dsa",
		"~/.ssh/id_rsa",
		"~/.ssh/config",
		"/home/dev/.ssh/authorized_keys",
		".netrc",
		".npmrc",
		".pypirc",
		".pgpass",
		"~/.docker/config.json",
		"~/.aws/credentials",
		"~/.kube/config",
		"credentials.json",
		"service-account-prod.json",
		"app-secret.json",
		"db-secrets.yaml",
		"my-secret.yml",
		"token.secret",
		"operator.token",
		"/Users/dev/.local/share/vernier/operator.token",
		"connector.token",
		"/var/lib/vernier/connector.token",
		"*.token",
		"/etc/shadow",
		// Glob and brace bypasses
		".env*",
		"*.key",
		"*.pem",
		".e?v",
		".e[n]v",
		".e[a-z]v",
		"id_*",
		".*",
		".e{n,m}v",
		"*secret*.json",
	}

	for _, tok := range shouldMatch {
		if m, ok := CheckSensitivePath(tok); !ok {
			t.Errorf("CheckSensitivePath(%q) = false, want true", tok)
		} else if m.Pattern == "" || m.Reason == "" {
			t.Errorf("CheckSensitivePath(%q) returned incomplete match: %+v", tok, m)
		}
	}

	shouldNotMatch := []string{
		"",
		".",
		"/",
		"main.go",
		"go.mod",
		"go.sum",
		"internal/hook/secrets.go",
		"internal/hook/secrets_test.go",
		"internal/hook/policy.go",
		"openspec/architecture.yaml",
		"docs/adr/ADR-0003-worktree-boundary.md",
		".env.example",
		".env.sample",
		".env.template",
		"config/.env.example",
		"keyboard.go",
		"env.go",
		"dotenv.go",
		"test.key.go",
		"*.go",
		"*.md",
		"*.json",
		"*.yaml",
		"internal/hook/*",
		"./...",
		"-la",
		"--race",
	}

	for _, tok := range shouldNotMatch {
		if m, ok := CheckSensitivePath(tok); ok {
			t.Errorf("CheckSensitivePath(%q) = true (%+v), want false", tok, m)
		}
	}
}

func TestIsProtectedContractPath(t *testing.T) {
	protected := []string{
		"openspec",
		"openspec/",
		"openspec/architecture.yaml",
		"openspec/specs/worktree-git/spec.md",
		"openspec/changes/shell-pretool-guard/tasks.md",
		"./openspec/architecture.yaml",
		"cmd/../openspec/architecture.yaml",
		"internal/hook/../../openspec/specs/spec-governance/spec.md",
		"OpenSpec/Architecture.YAML",
		`".//openspec/architecture.yaml"`,
		"docs/adr",
		"docs/adr/",
		"docs/adr/ADR-0003-worktree-boundary.md",
		"./docs/adr/ADR-0005.md",
		"cmd/../docs/adr/ADR-0003-worktree-boundary.md",
		"DOCS/ADR/ADR-0005.md",
	}

	for _, p := range protected {
		if !IsProtectedContractPath(p) {
			t.Errorf("IsProtectedContractPath(%q) = false, want true", p)
		}
	}

	notProtected := []string{
		"",
		".",
		"README.md",
		"internal/openspec/validate.go",
		"internal/hook/policy.go",
		"cmd/vrn-agent/main.go",
		"docs/README.md",
		"docs/adr-notes.md",
		"openspec-backup/architecture.yaml",
		"../openspec/architecture.yaml",
	}

	for _, p := range notProtected {
		if IsProtectedContractPath(p) {
			t.Errorf("IsProtectedContractPath(%q) = true, want false", p)
		}
	}
}

func TestCheckContentSecrets(t *testing.T) {
	ghp := "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
	aws := "AKIA" + "4T7R6Q2M3N5P7K6L"
	pem := "-----BEGIN " + "RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA0Z3VS5JJcds3xfn/ygWyF8PbnGy0AHB7Mhgw5n8s9k2l3m4n\n-----END " + "RSA PRIVATE KEY-----"

	for _, tc := range []struct {
		name   string
		text   string
		secret string
	}{
		{name: "github pat", text: "export GH_TOKEN=" + ghp, secret: ghp},
		{name: "aws key", text: "AWS_ACCESS_KEY_ID=" + aws, secret: aws},
		{name: "pem key", text: pem, secret: "MIIEowIBAAKCAQEA0Z3VS5JJcds3xfn"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, ok, err := CheckContentSecrets(context.Background(), tc.text)
			if err != nil {
				t.Fatalf("CheckContentSecrets error: %v", err)
			}
			if !ok || m.RuleID == "" || m.Reason == "" {
				t.Fatalf("expected content secret match, got ok=%v match=%+v", ok, m)
			}
			if strings.Contains(m.Reason, tc.secret) || strings.Contains(m.Description, tc.secret) {
				t.Fatalf("match leaked raw secret: %+v", m)
			}
		})
	}

	if m, ok, err := CheckContentSecrets(context.Background(), "go test -race ./internal/hook/..."); err != nil || ok {
		t.Fatalf("false positive on benign text: ok=%v match=%+v err=%v", ok, m, err)
	}
}
