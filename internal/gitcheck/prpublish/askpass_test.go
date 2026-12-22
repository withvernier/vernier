package prpublish

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"vernier/internal/gitcheck/gitcmd"
)

func TestBuildGitRemoteCommandScopedAskPassIsolationAndCleanup(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "/tmp/host-ssh-agent.sock")
	t.Setenv("SSH_AGENT_PID", "99999")
	t.Setenv("GIT_SSH", "/usr/bin/custom-ssh")
	t.Setenv("GIT_SSH_COMMAND", "ssh -i /tmp/host-key")
	t.Setenv("KRB5CCNAME", "FILE:/tmp/krb5cc")

	const token = "ghs_scoped_ephemeral_token_xyz"
	repo := gitcmd.Repo{Path: t.TempDir()}

	cmd, cleanup, err := buildGitRemoteCommand(repo, t.Context(), gitRemoteAuth{
		token:    token,
		username: "x-access-token",
	}, "push", "-u", "origin", "refs/heads/feat:refs/heads/feat")
	if err != nil {
		t.Fatalf("buildGitRemoteCommand: %v", err)
	}

	for _, arg := range cmd.Args {
		if strings.Contains(arg, token) {
			t.Fatalf("scoped token leaked into git args: %v", cmd.Args)
		}
	}
	if !slices.Contains(cmd.Args, "credential.helper=") {
		t.Fatalf("expected credential.helper= disabled in git args: %v", cmd.Args)
	}

	envMap := make(map[string]string, len(cmd.Env))
	for _, entry := range cmd.Env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			envMap[k] = v
		}
	}
	for _, forbidden := range []string{"SSH_AUTH_SOCK", "SSH_AGENT_PID", "GIT_SSH", "GIT_SSH_COMMAND", "KRB5CCNAME"} {
		if val, exists := envMap[forbidden]; exists {
			t.Fatalf("host env %s=%q must not be inherited when ScopedToken is set", forbidden, val)
		}
	}
	askPassPath := envMap["GIT_ASKPASS"]
	if askPassPath == "" {
		t.Fatal("expected GIT_ASKPASS to be set")
	}
	if envMap["GIT_TERMINAL_PROMPT"] != "0" || envMap["GCM_INTERACTIVE"] != "never" {
		t.Fatalf("expected non-interactive git env, got %v", envMap)
	}

	scriptRaw, err := os.ReadFile(askPassPath)
	if err != nil {
		t.Fatalf("read askpass script: %v", err)
	}
	if strings.Contains(string(scriptRaw), token) {
		t.Fatal("askpass script on disk must not embed plaintext token")
	}

	userCmd := exec.CommandContext(t.Context(), askPassPath, "Username for 'https://gitea.local': ")
	userCmd.Env = cmd.Env
	userOut, err := userCmd.Output()
	if err != nil || strings.TrimSpace(string(userOut)) != "x-access-token" {
		t.Fatalf("askpass username prompt = (%q, %v), want x-access-token", string(userOut), err)
	}

	passCmd := exec.CommandContext(t.Context(), askPassPath, "Password for 'https://x-access-token@gitea.local': ")
	passCmd.Env = cmd.Env
	passOut, err := passCmd.Output()
	if err != nil || strings.TrimSpace(string(passOut)) != token {
		t.Fatalf("askpass password prompt = (%q, %v), want token", string(passOut), err)
	}

	cleanup()
	if _, err := os.Stat(askPassPath); !os.IsNotExist(err) {
		t.Fatalf("expected askpass script %q to be deleted after cleanup, stat err=%v", askPassPath, err)
	}
}

func TestBuildGitRemoteCommandUnscopedInheritsSSHAndRejectsInvalidToken(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "/tmp/local-agent.sock")
	repo := gitcmd.Repo{Path: t.TempDir()}

	cmd, cleanup, err := buildGitRemoteCommand(repo, t.Context(), gitRemoteAuth{}, "fetch", "--prune", "origin")
	if err != nil {
		t.Fatalf("buildGitRemoteCommand unscoped: %v", err)
	}
	defer cleanup()

	hasSSH, hasAskPass := false, false
	for _, entry := range cmd.Env {
		if entry == "SSH_AUTH_SOCK=/tmp/local-agent.sock" {
			hasSSH = true
		}
		if strings.HasPrefix(entry, "GIT_ASKPASS=") {
			hasAskPass = true
		}
	}
	if !hasSSH || hasAskPass {
		t.Fatalf("unscoped remote cmd: hasSSH=%v hasAskPass=%v", hasSSH, hasAskPass)
	}

	if _, _, err := buildGitRemoteCommand(repo, t.Context(), gitRemoteAuth{token: "bad\ntoken"}, "fetch"); err == nil {
		t.Fatal("expected control-character token to be rejected")
	}

	redacted := scrubSecretError(errors.New("remote rejected secret-tok-123"), "secret-tok-123")
	if strings.Contains(redacted.Error(), "secret-tok-123") || !strings.Contains(redacted.Error(), "[REDACTED]") {
		t.Fatalf("scrubSecretError failed: %v", redacted)
	}
}
