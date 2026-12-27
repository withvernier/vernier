//go:build darwin

package plugins

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSeatbeltProfileDeniesRuntimeYAMLAndTokensAfterAllows(t *testing.T) {
	t.Parallel()
	scratch := t.TempDir()
	worktree := t.TempDir()
	home := t.TempDir()

	profile, err := buildSeatbeltProfile(SandboxSpec{
		PluginDir:     filepath.Dir(seatbeltExecPath),
		ScratchDir:    scratch,
		WorktreeRODir: worktree,
		NetworkMode:   "none",
	}, "/bin/cat", home)
	if err != nil {
		t.Fatalf("buildSeatbeltProfile: %v", err)
	}

	allowIdx := strings.Index(profile, "(allow file-read* ")
	if allowIdx < 0 {
		t.Fatalf("expected broad allow file-read* rule in profile:\n%s", profile)
	}
	for _, want := range []string{
		filepath.Join(home, ".ssh"),
		filepath.Join(home, ".aws"),
		filepath.Join(home, ".gnupg"),
		filepath.Join(home, ".vernier", "runtime.yaml"),
		filepath.Join(home, ".vernier", "operator.token"),
		filepath.Join(home, ".vernier", "connector.token"),
		`(deny file-read* file-write* (regex #"(^|/)runtime\.yaml$") (regex #"\.token$"))`,
	} {
		idx := strings.Index(profile, want)
		if idx < 0 {
			t.Fatalf("missing sensitive deny rule %q in profile:\n%s", want, profile)
		}
		if idx <= allowIdx {
			t.Fatalf("sensitive deny rule %q must appear after broad allow file-read* (last-rule wins)", want)
		}
	}
}

func TestSeatbeltRuntimeBlocksRuntimeYAMLAndTokenFiles(t *testing.T) {
	t.Parallel()
	if _, err := os.Stat(seatbeltExecPath); err != nil {
		t.Fatalf("expected %s on darwin: %v", seatbeltExecPath, err)
	}
	scratch := t.TempDir()
	worktree := t.TempDir()

	allowedFile := filepath.Join(worktree, "allowed.txt")
	runtimeYAML := filepath.Join(worktree, "runtime.yaml")
	tokenFile := filepath.Join(worktree, "operator.token")
	for path, body := range map[string]string{
		allowedFile: "hello-sandbox\n",
		runtimeYAML: "secret: must-not-read\n",
		tokenFile:   "tok-must-not-read\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	spec := SandboxSpec{
		PluginDir:     "/bin",
		ScratchDir:    scratch,
		WorktreeRODir: worktree,
		NetworkMode:   "none",
	}

	// Reading normal file in WorktreeRODir MUST succeed.
	cmdPath, cmdArgs, mode, cleanup, err := WrapCommand(spec, scratch, "/bin/cat", []string{allowedFile})
	if err != nil {
		t.Fatalf("WrapCommand(allowed): %v", err)
	}
	defer cleanup()
	if mode != SandboxModeSeatbelt {
		t.Fatalf("expected SandboxModeSeatbelt, got %q", mode)
	}
	out, err := exec.Command(cmdPath, cmdArgs...).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "hello-sandbox" {
		t.Fatalf("expected allowed.txt to be readable under seatbelt: err=%v out=%q", err, out)
	}

	// Reading runtime.yaml and *.token MUST be denied even inside WorktreeRODir.
	for _, blocked := range []string{runtimeYAML, tokenFile} {
		bPath, bArgs, _, bCleanup, bErr := WrapCommand(spec, scratch, "/bin/cat", []string{blocked})
		if bErr != nil {
			t.Fatalf("WrapCommand(%s): %v", blocked, bErr)
		}
		bOut, runErr := exec.Command(bPath, bArgs...).CombinedOutput()
		bCleanup()
		if runErr == nil {
			t.Fatalf("seatbelt failed to block reading %s (output=%q)", blocked, bOut)
		}
		if strings.Contains(string(bOut), "must-not-read") {
			t.Fatalf("seatbelt leaked content of %s: %q", blocked, bOut)
		}
	}
}
