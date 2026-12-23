package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRetrospectiveServerLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		repo       bool
		block      bool
	}{
		{name: "local project", mode: "local", repo: true, block: true},
		{name: "hosted project with unavailable evidence", mode: "remote", repo: true},
		{name: "local without repository", mode: "local"},
		{name: "hosted without repository", mode: "remote"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("VRN_OV_URL", "")
			t.Setenv("VRN_OV_HUB_REPO", "")
			t.Setenv("VRN_EMBED_URL", "")
			opts := serveOptions{Dir: newTestDeskDataDir(t, "vrn-retrospective-"), Mode: tc.mode}
			if tc.repo {
				opts.Repo, _ = setupRemoteTestGitRepo(t)
				opts.Project = tc.mode == "local"
			}
			attempts := recordRetrospectiveGitAttempts(t, tc.block)
			address, stop := runRetrospectiveTestServer(t, opts)
			if tc.repo {
				waitForRetrospectiveCondition(t, 20*time.Second, "initial refresh", func() bool {
					return len(readRetrospectiveAttempts(t, attempts)) > 0
				})
			}
			client := &http.Client{Timeout: 250 * time.Millisecond}
			defer client.CloseIdleConnections()
			waitForRetrospectiveCondition(t, 20*time.Second, "HTTP readiness", func() bool {
				return retrospectiveServerReady(t.Context(), client, address)
			})
			if tc.block && syscall.Kill(readRetrospectiveAttempts(t, attempts)[0], 0) != nil {
				t.Fatal("HTTP only became ready after the blocked evidence read exited")
			}
			stop()
			pids := readRetrospectiveAttempts(t, attempts)
			if !tc.repo {
				if len(pids) != 0 {
					t.Fatalf("got %d refresh attempts without a repository", len(pids))
				}
				return
			}
			if len(pids) != 1 {
				t.Fatalf("got %d refresh attempts, want one", len(pids))
			}
			if tc.block && !errors.Is(syscall.Kill(pids[0], 0), syscall.ESRCH) {
				t.Fatal("server returned before joining the process in the refresh worker")
			}
		})
	}
}

func recordRetrospectiveGitAttempts(t *testing.T, block bool) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	attempts := filepath.Join(dir, "attempts")
	result := "exit 1"
	if block {
		result = "exec sleep 60"
	}
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }
	// Only the refresh's architecture evidence read is intercepted.
	script := fmt.Sprintf(`#!/bin/sh
case " $* " in
  *" ls-tree "*" openspec/architecture.yaml "*)
    printf '%%s\n' "$$" >> %s
    %s
    ;;
esac
exec %s "$@"
`, quote(attempts), result, quote(git))
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return attempts
}

func readRetrospectiveAttempts(t *testing.T, path string) []int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var pids []int
	for _, field := range strings.Fields(string(raw)) {
		pid, err := strconv.Atoi(field)
		if err != nil || pid <= 0 {
			t.Fatalf("invalid refresh process ID %q", field)
		}
		pids = append(pids, pid)
	}
	return pids
}

func runRetrospectiveTestServer(t *testing.T, opts serveOptions) (string, func()) {
	t.Helper()
	resolved, err := resolveServeConfig(opts)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen(resolved.Network, resolved.BindAddr)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	var serveErr error
	go func() {
		defer close(done)
		serveErr = serveOnListener(ctx, opts, resolved, listener)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return listener.Addr().String(), func() {
		cancel()
		select {
		case <-done:
			if serveErr != nil {
				t.Fatal(serveErr)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("server did not stop after cancellation")
		}
	}
}

func retrospectiveServerReady(ctx context.Context, client *http.Client, address string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/readyz", nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusNoContent
}

func waitForRetrospectiveCondition(t *testing.T, timeout time.Duration, name string, ready func() bool) {
	t.Helper()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for !ready() {
		select {
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", name)
		case <-ticker.C:
		}
	}
}
