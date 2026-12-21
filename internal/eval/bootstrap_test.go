package eval

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const bootstrapPolicy = ".vernier/policy.yaml"

func TestBootstrapEvaluation(t *testing.T) {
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
	_, bunErr := exec.LookPath("bun")
	for _, policy := range []string{"", "worktree: {bootstrap_cmd: copy-web-node-modules}"} {
		f := newGoFixtureRepo(t)
		if policy != "" {
			f.write(bootstrapPolicy, policy)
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
		if policy != "" {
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
	}
}

func TestBootstrapFailures(t *testing.T) {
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
