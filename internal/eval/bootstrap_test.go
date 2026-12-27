package eval

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const bootstrapPolicy = ".vernier/policy.yaml"

func TestBootstrapEvaluation(t *testing.T) {
	t.Parallel()
	f := newGoFixtureRepo(t)
	f.write(bootstrapPolicy, "version: 1\nworktree:\n  bootstrap_cmd: copy-node-modules\n")
	f.commitAll("configure bootstrap")
	f.write("node_modules/marker", "original")
	f.write(bootstrapPolicy, "worktree: {bootstrap_cmd: none}\n")
	if err := os.Symlink(f.dir, filepath.Join(f.dir, "node_modules/host")); err != nil {
		t.Fatal(err)
	}
	req := Request{RepoDir: f.dir, Commands: []string{`test ! -L node_modules/host && test "$(cat node_modules/marker)" = original && echo edited > node_modules/marker`}}
	for range 2 {
		r, err := Evaluate(t.Context(), req)
		if err != nil || !r.Passed || r.Bootstrap != copyModules || ValidateReportEvidence(r) != nil {
			t.Fatal(err, r)
		}
		r.Bootstrap = "none"
		if ValidateReportEvidence(r) == nil {
			t.Fatal("unbound bootstrap profile")
		}
	}
}

func TestBootstrapRegression(t *testing.T) {
	t.Parallel()
	_, bunErr := exec.LookPath("bun")
	for _, tc := range []struct {
		name   string
		policy string
	}{
		{name: "implicit", policy: ""},
		{name: "explicit_copy_web", policy: "worktree: {bootstrap_cmd: copy-web-node-modules}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newGoFixtureRepo(t)
			if tc.policy != "" {
				f.write(bootstrapPolicy, tc.policy)
			}
			f.write("web/value.ts", "export const x=0")
			base, _ := f.commitAll("base")
			f.write(bootstrapPolicy, "worktree: {bootstrap_cmd: none}")
			f.write("web/value.ts", "export const x=1")
			f.write("web/value.test.ts", `import {expect, test} from "bun:test";
import {readFileSync,writeFileSync} from "node:fs";
import {x} from "./value";
test("value",()=>{
 const file=import.meta.dir+"/node_modules/marker";
 const original=readFileSync(file,"utf8")==="original";
 writeFileSync(file,"changed");
 expect(original ? x : 1-x).toBe(1)
})`)
			head, _ := f.commitAll("fix")
			req := RegressionRequest{RepoDir: f.dir, BaseRef: base, HeadRef: head, Runner: "bun", Package: "web/value.test.ts", Test: "value"}
			if tc.policy != "" {
				if got, err := EvaluateRegression(t.Context(), req); err == nil || got.Passed || got.EvidenceSHA256 != "" {
					t.Fatal(err, got)
				}
			}
			f.write("web/node_modules/marker", "original")
			got, err := EvaluateRegression(t.Context(), req)
			if err != nil || got.Bootstrap != copyWebModules || ValidateRegressionEvidence(got) != nil {
				t.Fatal(err, got)
			}
			if bunErr != nil {
				if got.Passed || got.HeadRun.Outcome != OutcomeSetupFailed || got.BaseRun.Outcome != OutcomeSetupFailed {
					t.Fatal(got)
				}
			} else if !got.Passed || got.Verdict != VerdictConfirmed {
				t.Fatal(err, got)
			}
			if b, err := os.ReadFile(filepath.Join(f.dir, "web/node_modules/marker")); err != nil || string(b) != "original" {
				t.Fatal(err, string(b))
			}
		})
	}
}

func TestBootstrapFailures(t *testing.T) {
	t.Parallel()
	f := newGoFixtureRepo(t)
	for _, raw := range []string{"worktree: {bootstrap_cmd: 'echo bad'}", "worktree: {bootstrap: none}", "---\n{}\n---\n{}"} {
		f.write(bootstrapPolicy, raw)
		f.commitAll("invalid policy")
		if _, err := loadBootstrap(t.Context(), f.dir, ""); err == nil {
			t.Fatal(raw)
		}
	}
	f.write(bootstrapPolicy, "worktree: {bootstrap_cmd: copy-node-modules}")
	f.commitAll("allow copy")
	f.write("node_modules/marker", "original")
	a, b := t.TempDir(), t.TempDir()
	if err := os.Symlink(f.dir, filepath.Join(b, "node_modules")); err != nil {
		t.Fatal(err)
	}
	plan, err := resolveBootstrap(t.Context(), f.dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plan.prepare(t.Context(), "bun", a, b); err == nil {
		t.Fatal("accepted occupied destination")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	if _, err := copyDependencies(ctx, f.dir, a); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(a, "node_modules")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("copy left behind", err)
	}
}

func TestPortableCPLookupAndFlags(t *testing.T) {
	if got := cpCopyFlags("darwin"); got != "-cRP" {
		t.Fatalf("cpCopyFlags(darwin) = %q, want -cRP", got)
	}
	if got := cpCopyFlags("linux"); got != "-a" {
		t.Fatalf("cpCopyFlags(linux) = %q, want -a", got)
	}
	if got := cpCopyFlags("freebsd"); got != "-RP" {
		t.Fatalf("cpCopyFlags(freebsd) = %q, want -RP", got)
	}
	if got := cpFallbackFlags("darwin"); got != "-RP" {
		t.Fatalf("cpFallbackFlags(darwin) = %q, want -RP", got)
	}
	if got := cpFallbackFlags("linux"); got != "" {
		t.Fatalf("cpFallbackFlags(linux) = %q, want empty", got)
	}
	if got := cpFallbackFlags("freebsd"); got != "" {
		t.Fatalf("cpFallbackFlags(freebsd) = %q, want empty", got)
	}

	fakeBin := t.TempDir()
	fakeCP := filepath.Join(fakeBin, "cp")
	if err := os.WriteFile(fakeCP, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin)
	if got := lookupCP(); got != fakeCP {
		t.Fatalf("lookupCP() with custom PATH = %q, want %q", got, fakeCP)
	}

	t.Setenv("PATH", "")
	if got := lookupCP(); got != "/bin/cp" {
		t.Fatalf("lookupCP() with empty PATH = %q, want /bin/cp", got)
	}
}

func TestBootstrapCopyFallbackWhenCloneUnsupported(t *testing.T) {
	realCP := "/bin/cp"
	if p, err := exec.LookPath("cp"); err == nil && p != "" {
		realCP = p
	}
	logFile := filepath.Join(t.TempDir(), "cp-calls.log")
	fakeBin := t.TempDir()
	fakeCP := filepath.Join(fakeBin, "cp")
	script := `#!/bin/sh
echo "$@" >> ` + logFile + `
if [ "$1" = "-cRP" ]; then
  echo partial > "$3/partial-leftover"
  echo "cp: Operation not supported" >&2
  exit 1
fi
exec ` + realCP + ` "$@"
`
	if err := os.WriteFile(fakeCP, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	f := newGoFixtureRepo(t)
	f.write(bootstrapPolicy, "version: 1\nworktree:\n  bootstrap_cmd: copy-web-node-modules\n")
	f.write("web/index.ts", "export const ok = true;\n")
	f.commitAll("add web policy")
	f.write("web/node_modules/pkg/marker", "original")
	if err := os.MkdirAll(filepath.Join(f.dir, "web/node_modules/.bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../pkg/marker", filepath.Join(f.dir, "web/node_modules/.bin/marker")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.dir, filepath.Join(f.dir, "web/node_modules/escape")); err != nil {
		t.Fatal(err)
	}

	pool := newSlotPool(t.TempDir())
	pool.slotCount = 1
	report, err := evaluateWithPool(t.Context(), Request{
		RepoDir: f.dir,
		Ref:     "HEAD",
		Commands: []string{
			`test ! -L web/node_modules && test ! -e web/node_modules/partial-leftover && test ! -L web/node_modules/escape && test -L web/node_modules/.bin/marker && test "$(cat web/node_modules/pkg/marker)" = original && echo edited > web/node_modules/pkg/marker`,
		},
		Timeout: 30 * time.Second,
	}, pool)
	if err != nil {
		t.Fatalf("evaluateWithPool failed: %v", err)
	}
	if !report.Passed || report.DirtyAfterEval {
		t.Fatalf("expected passed clean report, got %+v", report)
	}
	hostMarker, err := os.ReadFile(filepath.Join(f.dir, "web/node_modules/pkg/marker"))
	if err != nil || string(hostMarker) != "original" {
		t.Fatalf("host marker mutated: %q, err=%v", string(hostMarker), err)
	}
	calls, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "darwin" {
		if !strings.Contains(string(calls), "-cRP ") || !strings.Contains(string(calls), "-RP ") {
			t.Fatalf("expected -cRP attempt followed by -RP fallback, got:\n%s", string(calls))
		}
	} else if strings.TrimSpace(string(calls)) == "" {
		t.Fatalf("expected cp invocation, got empty log")
	}
}

func TestBootstrapWebNodeModulesLocalAndRemoteDirtyAfterEval(t *testing.T) {
	f := newGoFixtureRepo(t)
	f.write("web/index.ts", "export const v = 1;\n")
	f.commitAll("add web")
	f.write("web/node_modules/marker", "original")

	t.Run("local_mode_cleaned_symlink", func(t *testing.T) {
		t.Setenv("VRN_MODE", "local")
		t.Setenv("VRN_NO_SHARED_NODE_MODULES_SYMLINK", "0")
		pool := newSlotPool(t.TempDir())
		pool.slotCount = 1
		report, err := evaluateWithPool(t.Context(), Request{
			RepoDir:  f.dir,
			Ref:      "HEAD",
			Commands: []string{`test -L web/node_modules && test "$(cat web/node_modules/marker)" = original`},
			Timeout:  30 * time.Second,
		}, pool)
		if err != nil || !report.Passed || report.DirtyAfterEval {
			t.Fatalf("local mode eval failed or dirty: %+v, err=%v", report, err)
		}
		slots, err := filepath.Glob(filepath.Join(pool.baseDir, "*", "slot-0"))
		if err != nil || len(slots) != 1 {
			t.Fatalf("expected one slot, got %v, err=%v", slots, err)
		}
		if _, err := os.Lstat(filepath.Join(slots[0], "web/node_modules")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected symlink cleaned up after eval, got err=%v", err)
		}
	})

	t.Run("remote_mode_isolated_and_clean", func(t *testing.T) {
		t.Setenv("VRN_MODE", "remote")
		pool := newSlotPool(t.TempDir())
		pool.slotCount = 1
		report, err := evaluateWithPool(t.Context(), Request{
			RepoDir:  f.dir,
			Ref:      "HEAD",
			Commands: []string{`test ! -L web/node_modules && test -d web/node_modules && echo mutated > web/node_modules/marker`},
			Timeout:  30 * time.Second,
		}, pool)
		if err != nil || !report.Passed || report.DirtyAfterEval {
			t.Fatalf("remote mode eval failed or dirty: %+v, err=%v", report, err)
		}
		hostMarker, err := os.ReadFile(filepath.Join(f.dir, "web/node_modules/marker"))
		if err != nil || string(hostMarker) != "original" {
			t.Fatalf("host web/node_modules mutated in remote mode: %q, err=%v", string(hostMarker), err)
		}
		slots, err := filepath.Glob(filepath.Join(pool.baseDir, "*", "slot-0"))
		if err != nil || len(slots) != 1 {
			t.Fatalf("expected one slot, got %v, err=%v", slots, err)
		}
		if _, err := os.Lstat(filepath.Join(slots[0], "web/node_modules")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected isolated copy cleaned up after eval, got err=%v", err)
		}
	})
}
