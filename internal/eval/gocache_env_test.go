package eval

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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
	_, mpVal, mpFound := lastEnvEntry(got, "GOMAXPROCS")
	if !mpFound || mpVal == "" {
		t.Fatalf("expected non-empty GOMAXPROCS in cleaned env, got %v", got)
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
	if _, mpVal, mpFound := lastEnvEntry(env, "GOMAXPROCS"); !mpFound || mpVal == "" {
		t.Fatalf("expected non-empty GOMAXPROCS, got %v", env)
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

func TestDefaultEvalGoMaxProcs(t *testing.T) {
	for _, tc := range []struct {
		cpus int
		want int
	}{
		{0, 2},
		{1, 2},
		{2, 2},
		{3, 2},
		{4, 2},
		{6, 3},
		{8, 4},
		{12, 6},
		{16, 8},
	} {
		if got := defaultEvalGoMaxProcs(tc.cpus); got != tc.want {
			t.Fatalf("defaultEvalGoMaxProcs(%d) = %d, want %d", tc.cpus, got, tc.want)
		}
	}

	t.Run("request DefaultGoMaxProcs overrides adaptive default unless explicit env set", func(t *testing.T) {
		noEnv := func(string) (string, bool) { return "", false }
		got := ensureEvalGoMaxProcsWithDefault([]string{"PATH=/usr/bin"}, 16, 2, noEnv)
		if !slices.Equal(got, []string{"PATH=/usr/bin", "GOMAXPROCS=2"}) {
			t.Fatalf("defaultMaxProcs=2 got %v, want GOMAXPROCS=2", got)
		}

		explicit := ensureEvalGoMaxProcsWithDefault([]string{"PATH=/usr/bin", "GOMAXPROCS=6"}, 16, 2, noEnv)
		if !slices.Equal(explicit, []string{"PATH=/usr/bin", "GOMAXPROCS=6"}) {
			t.Fatalf("explicit GOMAXPROCS must be preserved, got %v", explicit)
		}

		override := func(k string) (string, bool) {
			if k == evalGoMaxProcsEnvKey {
				return "4", true
			}
			return "", false
		}
		gotEnv := ensureEvalGoMaxProcsWithDefault([]string{"PATH=/usr/bin"}, 16, 2, override)
		if !slices.Equal(gotEnv, []string{"PATH=/usr/bin", "GOMAXPROCS=4"}) {
			t.Fatalf("VRN_EVAL_GOMAXPROCS must override request default, got %v", gotEnv)
		}

		t.Setenv(evalGoMaxProcsEnvKey, "")
		env, cleanup, err := prepareEvalCommandEnvWith([]string{"PATH=/usr/bin"}, 2)
		if err != nil {
			t.Fatalf("prepareEvalCommandEnvWith failed: %v", err)
		}
		defer cleanup()
		if _, val, found := lastEnvEntry(env, "GOMAXPROCS"); !found || val != "2" {
			t.Fatalf("prepareEvalCommandEnvWith(2) GOMAXPROCS=(%v, %q), want (true, \"2\")", found, val)
		}
	})
}

func TestResolveEvalGoMaxProcs(t *testing.T) {
	noEnv := func(string) (string, bool) { return "", false }
	if got := resolveEvalGoMaxProcs(8, noEnv); got != 4 {
		t.Fatalf("resolveEvalGoMaxProcs(8, noEnv) = %d, want 4", got)
	}
	if got := resolveEvalGoMaxProcs(4, noEnv); got != 2 {
		t.Fatalf("resolveEvalGoMaxProcs(4, noEnv) = %d, want 2", got)
	}

	override := func(k string) (string, bool) {
		if k == evalGoMaxProcsEnvKey {
			return " 6 ", true
		}
		return "", false
	}
	if got := resolveEvalGoMaxProcs(16, override); got != 6 {
		t.Fatalf("resolveEvalGoMaxProcs(16, override=6) = %d, want 6", got)
	}

	for _, bad := range []string{"", "   ", "0", "-2", "auto", "3.5"} {
		badLookup := func(k string) (string, bool) {
			if k == evalGoMaxProcsEnvKey {
				return bad, true
			}
			return "", false
		}
		if got := resolveEvalGoMaxProcs(10, badLookup); got != 5 {
			t.Fatalf("resolveEvalGoMaxProcs(10, %q) = %d, want 5", bad, got)
		}
	}

	t.Setenv(evalGoMaxProcsEnvKey, "3")
	if got := resolveEvalGoMaxProcs(16, nil); got != 3 {
		t.Fatalf("resolveEvalGoMaxProcs(16, nil) with env=3 = %d, want 3", got)
	}
}

func TestEnsureEvalGoMaxProcsWith(t *testing.T) {
	noEnv := func(string) (string, bool) { return "", false }
	override := func(k string) (string, bool) {
		if k == evalGoMaxProcsEnvKey {
			return "5", true
		}
		return "", false
	}

	t.Run("sets default when missing", func(t *testing.T) {
		in := []string{"PATH=/usr/bin"}
		orig := slices.Clone(in)
		got := ensureEvalGoMaxProcsWith(in, 8, noEnv)
		want := []string{"PATH=/usr/bin", "GOMAXPROCS=4"}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		if !slices.Equal(in, orig) {
			t.Fatalf("input env slice mutated: got %v, want %v", in, orig)
		}
	})

	t.Run("preserves non-empty explicit GOMAXPROCS even when env override set", func(t *testing.T) {
		in := []string{"PATH=/usr/bin", "GOMAXPROCS=7"}
		got := ensureEvalGoMaxProcsWith(in, 16, override)
		if !slices.Equal(got, in) {
			t.Fatalf("got %v, want %v", got, in)
		}
	})

	t.Run("replaces empty GOMAXPROCS and honors VRN_EVAL_GOMAXPROCS", func(t *testing.T) {
		in := []string{"PATH=/usr/bin", "GOMAXPROCS=   "}
		orig := slices.Clone(in)
		got := ensureEvalGoMaxProcsWith(in, 16, override)
		want := []string{"PATH=/usr/bin", "GOMAXPROCS=5"}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		if !slices.Equal(in, orig) {
			t.Fatalf("input env slice mutated: got %v, want %v", in, orig)
		}
	})

	t.Run("ignores invalid VRN_EVAL_GOMAXPROCS when replacing empty GOMAXPROCS", func(t *testing.T) {
		badLookup := func(k string) (string, bool) {
			if k == evalGoMaxProcsEnvKey {
				return "invalid", true
			}
			return "", false
		}
		got := ensureEvalGoMaxProcsWith([]string{"GOMAXPROCS="}, 12, badLookup)
		want := []string{"GOMAXPROCS=6"}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("cleanCommandEnv honors VRN_EVAL_GOMAXPROCS", func(t *testing.T) {
		t.Setenv(evalGoMaxProcsEnvKey, "3")
		got := cleanCommandEnv([]string{"PATH=/usr/bin"})
		if _, val, found := lastEnvEntry(got, "GOMAXPROCS"); !found || val != "3" {
			t.Fatalf("cleanCommandEnv GOMAXPROCS=(%v, %q), want (true, \"3\")", found, val)
		}
	})
}

func TestDefaultEvalSlotCountForCPU(t *testing.T) {
	for _, tc := range []struct {
		cpus int
		want int
	}{
		{0, 2},
		{1, 2},
		{4, 2},
		{8, 2},
		{9, 3},
		{12, 3},
		{15, 3},
		{16, 4},
		{32, 4},
	} {
		if got := defaultEvalSlotCountForCPU(tc.cpus); got != tc.want {
			t.Fatalf("defaultEvalSlotCountForCPU(%d) = %d, want %d", tc.cpus, got, tc.want)
		}
	}
}

func TestResolveEvalSlotCount(t *testing.T) {
	noEnv := func(string) (string, bool) { return "", false }
	for _, tc := range []struct {
		cpus int
		want int
	}{
		{4, 2},
		{8, 2},
		{12, 3},
		{16, 4},
	} {
		if got := resolveEvalSlotCount(tc.cpus, noEnv); got != tc.want {
			t.Fatalf("resolveEvalSlotCount(%d, noEnv) = %d, want %d", tc.cpus, got, tc.want)
		}
	}

	for _, tc := range []struct {
		raw  string
		cpus int
		want int
	}{
		{"1", 16, 1},
		{" 3 ", 4, 3},
		{"8", 4, 8},
		{"9", 4, 8},
		{"64", 16, 8},
		{"0", 12, 3},
		{"-2", 8, 2},
		{"", 16, 4},
		{"auto", 12, 3},
	} {
		lookup := func(k string) (string, bool) {
			if k == evalSlotsEnvKey {
				return tc.raw, true
			}
			return "", false
		}
		if got := resolveEvalSlotCount(tc.cpus, lookup); got != tc.want {
			t.Fatalf("resolveEvalSlotCount(%d, %q) = %d, want %d", tc.cpus, tc.raw, got, tc.want)
		}
	}

	t.Setenv(evalSlotsEnvKey, "5")
	if got := resolveEvalSlotCount(8, nil); got != 5 {
		t.Fatalf("resolveEvalSlotCount(8, nil) with env=5 = %d, want 5", got)
	}
	pool := newSlotPool(t.TempDir())
	if pool.slotCount != 5 {
		t.Fatalf("newSlotPool slotCount = %d, want 5 from VRN_EVAL_SLOTS", pool.slotCount)
	}
}

func TestPruneStaleGoTmp(t *testing.T) {
	tmpRoot := t.TempDir()
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

	mkDir := func(name string, age time.Duration) string {
		t.Helper()
		dir := filepath.Join(tmpRoot, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "artifact"), []byte("tmp"), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := now.Add(-age)
		if err := os.Chtimes(dir, ts, ts); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	staleGoTmp := mkDir("vrn-eval-gotmp-stale", 3*time.Hour)
	staleCtxEval := mkDir("ctx-eval-stale", 2*time.Hour+time.Minute)
	freshGoTmp := mkDir("vrn-eval-gotmp-fresh", 30*time.Minute)
	freshCtxEval := mkDir("ctx-eval-fresh", time.Hour)
	unrelatedOld := mkDir("other-dir-old", 10*time.Hour)

	staleFile := filepath.Join(tmpRoot, "vrn-eval-gotmp-file")
	if err := os.WriteFile(staleFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTS := now.Add(-5 * time.Hour)
	if err := os.Chtimes(staleFile, oldTS, oldTS); err != nil {
		t.Fatal(err)
	}

	pruned := PruneStaleGoTmp(tmpRoot, 2*time.Hour, now)
	if pruned != 2 {
		t.Fatalf("PruneStaleGoTmp() = %d, want 2", pruned)
	}

	for _, removed := range []string{staleGoTmp, staleCtxEval} {
		if _, err := os.Stat(removed); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected stale dir %s to be pruned, stat err=%v", removed, err)
		}
	}
	for _, kept := range []string{freshGoTmp, freshCtxEval, unrelatedOld, staleFile} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected %s to be preserved, stat err=%v", kept, err)
		}
	}

	// Default maxAge (<= 0) falls back to 2h.
	defaultStale := mkDir("vrn-eval-gotmp-default-stale", 3*time.Hour)
	if got := PruneStaleGoTmp(tmpRoot, 0, now); got != 1 {
		t.Fatalf("PruneStaleGoTmp(default maxAge) = %d, want 1", got)
	}
	if _, err := os.Stat(defaultStale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s to be pruned under default maxAge, stat err=%v", defaultStale, err)
	}
}
