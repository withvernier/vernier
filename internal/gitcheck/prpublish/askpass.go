package prpublish

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"vernier/internal/gitcheck/gitcmd"
)

const (
	defaultAskPassUsername = "x-access-token"
	askPassScriptBody      = "#!/bin/sh\ncase \"$1\" in\n  *[Uu]sername*|*[Uu]ser*) printf '%s\\n' \"$VRN_GIT_ASKPASS_USER\" ;;\n  *) printf '%s\\n' \"$VRN_GIT_ASKPASS_TOKEN\" ;;\nesac\n"
)

// FetchOriginOptions configures optional scoped HTTPS authentication for FetchOriginWithOptions.
type FetchOriginOptions struct {
	ScopedToken    string
	ScopedUsername string
}

type gitRemoteAuth struct {
	token    string
	username string
}

// buildGitRemoteCommand prepares a git command for remote operations.
// When auth.token is non-empty, credentials are supplied exclusively via an ephemeral
// GIT_ASKPASS helper script and env vars, host SSH agent variables are stripped, and
// credential.helper is disabled. Callers must always invoke the returned cleanup func.
func buildGitRemoteCommand(r gitcmd.Repo, ctx context.Context, auth gitRemoteAuth, args ...string) (*exec.Cmd, func(), error) {
	token := strings.TrimSpace(auth.token)
	if token == "" {
		return gitOperatorRemoteCommand(r, ctx, args...), func() {}, nil
	}
	if err := validatePRToken(token); err != nil {
		return nil, nil, err
	}
	username := strings.TrimSpace(auth.username)
	if username == "" {
		username = defaultAskPassUsername
	}
	if strings.ContainsAny(username, "\r\n\x00") {
		return nil, nil, errors.New("scoped git username contains invalid control characters")
	}

	tmpDir, err := os.MkdirTemp("", "vrn-askpass-*")
	if err != nil {
		return nil, nil, fmt.Errorf("create askpass directory: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(tmpDir) }
	if err := os.Chmod(tmpDir, 0o700); err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("restrict askpass directory permissions: %w", err)
	}
	scriptPath := filepath.Join(tmpDir, "askpass.sh")
	if err := os.WriteFile(scriptPath, []byte(askPassScriptBody), 0o700); err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("write askpass helper: %w", err)
	}

	gitArgs := []string{
		"-C", r.Path,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "credential.helper=",
	}
	gitArgs = append(gitArgs, args...)
	cmd := exec.CommandContext(ctx, "git", gitArgs...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + tmpDir,
		"LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0",
		"GCM_INTERACTIVE=never",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_ASKPASS=" + scriptPath,
		"VRN_GIT_ASKPASS_USER=" + username,
		"VRN_GIT_ASKPASS_TOKEN=" + token,
	}
	return cmd, cleanup, nil
}

func scrubSecretError(err error, secret string) error {
	if err == nil {
		return nil
	}
	tok := strings.TrimSpace(secret)
	if tok == "" || !strings.Contains(err.Error(), tok) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), tok, "[REDACTED]"))
}
