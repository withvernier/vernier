package eval

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestEnsureEvalGoCacheEnvPreservesExplicitValues(t *testing.T) {
	called := false
	resolve := func() (string, string) {
		called = true
		return "/host/go-build", "/host/mod-cache"
	}

	in := []string{
		"PATH=/usr/bin",
		"GOCACHE=/custom/go-build",
		"GOMODCACHE=/custom/mod-cache",
	}
	got := ensureEvalGoCacheEnvWith(in, resolve)
	if called {
		t.Fatal("expected resolver not to be called when GOCACHE and GOMODCACHE are already set")
	}
	if !slices.Equal(got, in) {
		t.Fatalf("got %v, want %v", got, in)
	}
}

func TestEnsureEvalGoCacheEnvPopulatesMissingOrEmpty(t *testing.T) {
	resolve := func() (string, string) {
		return "/host/go-build", "/host/mod-cache"
	}

	t.Run("missing both", func(t *testing.T) {
		in := []string{"PATH=/usr/bin", "HOME=/tmp/home"}
		got := ensureEvalGoCacheEnvWith(in, resolve)
		want := []string{
			"PATH=/usr/bin",
			"HOME=/tmp/home",
			"GOCACHE=/host/go-build",
			"GOMODCACHE=/host/mod-cache",
		}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("empty GOCACHE replaced and explicit GOMODCACHE preserved", func(t *testing.T) {
		in := []string{
			"PATH=/usr/bin",
			"GOCACHE=",
			"GOMODCACHE=/explicit/mod",
		}
		orig := slices.Clone(in)
		got := ensureEvalGoCacheEnvWith(in, resolve)
		want := []string{
			"PATH=/usr/bin",
			"GOCACHE=/host/go-build",
			"GOMODCACHE=/explicit/mod",
		}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		if !slices.Equal(in, orig) {
			t.Fatalf("input env slice was mutated: got %v, want %v", in, orig)
		}
	})
}

func TestEnsureEvalGoCacheEnvDegradesGracefullyWhenUnavailable(t *testing.T) {
	in := []string{"PATH=/usr/bin", "HOME=/tmp/home"}

	gotEmpty := ensureEvalGoCacheEnvWith(in, func() (string, string) {
		return "", ""
	})
	if !slices.Equal(gotEmpty, in) {
		t.Fatalf("empty resolver changed env: got %v, want %v", gotEmpty, in)
	}

	gotNil := ensureEvalGoCacheEnvWith(in, nil)
	if !slices.Equal(gotNil, in) {
		t.Fatalf("nil resolver changed env: got %v, want %v", gotNil, in)
	}
}

func TestCleanCommandEnvStripsGitAndPreservesHostGoCache(t *testing.T) {
	got := cleanCommandEnv([]string{
		"PATH=/usr/bin",
		"GIT_DIR=/tmp/repo/.git",
		"GIT_WORK_TREE=/tmp/repo",
	})
	for _, entry := range got {
		if entry == "GIT_DIR=/tmp/repo/.git" || entry == "GIT_WORK_TREE=/tmp/repo" {
			t.Fatalf("git override leaked into cleaned env: %v", got)
		}
	}
	_, gcVal, gcFound := lastEnvEntry(got, "GOCACHE")
	if !gcFound || gcVal == "" {
		t.Fatalf("expected non-empty GOCACHE in cleaned env, got %v", got)
	}
	_, gmVal, gmFound := lastEnvEntry(got, "GOMODCACHE")
	if !gmFound || gmVal == "" {
		t.Fatalf("expected non-empty GOMODCACHE in cleaned env, got %v", got)
	}
	_, gfVal, gfFound := lastEnvEntry(got, "GOFLAGS")
	if !gfFound || !hasTrimpathFlag(gfVal) {
		t.Fatalf("expected GOFLAGS with -trimpath in cleaned env, got %v", got)
	}
}

func TestEnsureEvalGoFlagsTrimpath(t *testing.T) {
	t.Run("adds GOFLAGS when missing", func(t *testing.T) {
		in := []string{"PATH=/usr/bin"}
		orig := slices.Clone(in)
		got := ensureEvalGoFlagsTrimpath(in)
		want := []string{"PATH=/usr/bin", "GOFLAGS=-trimpath"}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		if !slices.Equal(in, orig) {
			t.Fatalf("input slice mutated: got %v, want %v", in, orig)
		}
	})

	t.Run("populates empty GOFLAGS", func(t *testing.T) {
		in := []string{"PATH=/usr/bin", "GOFLAGS=   "}
		orig := slices.Clone(in)
		got := ensureEvalGoFlagsTrimpath(in)
		want := []string{"PATH=/usr/bin", "GOFLAGS=-trimpath"}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		if !slices.Equal(in, orig) {
			t.Fatalf("input slice mutated: got %v, want %v", in, orig)
		}
	})

	t.Run("appends -trimpath while preserving existing flags", func(t *testing.T) {
		in := []string{"PATH=/usr/bin", "GOFLAGS=-mod=readonly -count=1"}
		got := ensureEvalGoFlagsTrimpath(in)
		want := []string{"PATH=/usr/bin", "GOFLAGS=-mod=readonly -count=1 -trimpath"}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("preserves existing -trimpath variants without duplication", func(t *testing.T) {
		for _, val := range []string{
			"-trimpath",
			"-mod=readonly -trimpath -v",
			"--trimpath",
			"-trimpath=true",
			"-trimpath=false",
		} {
			in := []string{"PATH=/usr/bin", "GOFLAGS=" + val}
			got := ensureEvalGoFlagsTrimpath(in)
			if !slices.Equal(got, in) {
				t.Fatalf("GOFLAGS=%q changed to %v", val, got)
			}
		}
	})
}

func TestEnsureEvalGoCommandEnvCreatesAndCleansGoTmpDir(t *testing.T) {
	tmp := t.TempDir()
	resolvedTmp, err := filepath.EvalSymlinks(tmp)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VRN_TMPDIR", "")
	t.Setenv("TMPDIR", tmp)

	env, cleanup, err := prepareEvalCommandEnv([]string{
		"PATH=/usr/bin",
		"GIT_DIR=/tmp/repo/.git",
		"GOTMPDIR=/inherited/gotmp",
	})
	if err != nil {
		t.Fatalf("prepareEvalCommandEnv failed: %v", err)
	}
	goTmpCount := 0
	var goTmpDir string
	for _, entry := range env {
		if strings.HasPrefix(entry, "GIT_DIR=") {
			t.Fatalf("GIT_DIR leaked into prepared env: %v", env)
		}
		if val, ok := strings.CutPrefix(entry, "GOTMPDIR="); ok {
			goTmpCount++
			goTmpDir = val
		}
	}
	if goTmpCount != 1 || goTmpDir == "" || goTmpDir == "/inherited/gotmp" {
		t.Fatalf("expected single dedicated GOTMPDIR, count=%d val=%q", goTmpCount, goTmpDir)
	}
	if !strings.HasPrefix(goTmpDir, resolvedTmp+string(filepath.Separator)) {
		t.Fatalf("GOTMPDIR %q not under temp root %q", goTmpDir, resolvedTmp)
	}
	if _, gfVal, gfFound := lastEnvEntry(env, "GOFLAGS"); !gfFound || !hasTrimpathFlag(gfVal) {
		t.Fatalf("expected GOFLAGS with -trimpath, got %v", env)
	}
	if _, gcVal, gcFound := lastEnvEntry(env, "GOCACHE"); !gcFound || gcVal == "" {
		t.Fatalf("expected non-empty GOCACHE, got %v", env)
	}
	if _, gmVal, gmFound := lastEnvEntry(env, "GOMODCACHE"); !gmFound || gmVal == "" {
		t.Fatalf("expected non-empty GOMODCACHE, got %v", env)
	}

	ownerDir := filepath.Join(goTmpDir, "vrn-owner-12345")
	if err := os.MkdirAll(ownerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ownerDir, "desk.test"), []byte("bin"), 0o600); err != nil {
		t.Fatal(err)
	}
	cleanup()
	if _, err := os.Stat(goTmpDir); !os.IsNotExist(err) {
		t.Fatalf("expected GOTMPDIR %q to be removed on cleanup, stat err=%v", goTmpDir, err)
	}
}
