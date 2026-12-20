package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
)

func initUniversalCacheTestRepo(t *testing.T) (gitcheck.Repository, string) {
	t.Helper()
	dir := t.TempDir()
	runGitAtDir(t, dir, "init", "-b", "main", "--template=")
	commitRepoFiles(t, dir, map[string]string{
		"openspec/architecture.yaml": strings.Join([]string{
			"system: {id: vernier, name: Vernier}",
			"components:",
			"  - id: beacon-core",
			"    name: Beacon telemetry engine",
			"    container: server",
			"    code: [internal/beacon.go]",
			"    capabilities: [beacon-engine]",
		}, "\n") + "\n",
		"docs/adr/ADR-0001-beacon.md":          "---\nstatus: accepted\n---\n\n# ADR-0001: Beacon\n\nBeacon routing policy.\n",
		"openspec/specs/beacon-engine/spec.md": "# beacon-engine Specification\n\nBeacon telemetry routing.\n",
		"internal/beacon.go":                   "package demo\n\nfunc runBeacon() string { return \"beacon\" }\n",
	}, "seed")

	repo, err := gitcheck.Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatalf("gitcheck.Open: %v", err)
	}
	return repo, dir
}

func runGitAtDir(t testing.TB, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func commitRepoFiles(t testing.TB, dir string, files map[string]string, msg string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGitAtDir(t, dir, "add", ".")
	runGitAtDir(t, dir, "commit", "-m", msg)
}

func installCountingGitShim(t *testing.T) (logPath string) {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("LookPath git: %v", err)
	}
	binDir := t.TempDir()
	logPath = filepath.Join(binDir, "git.log")
	script := fmt.Sprintf(`#!/bin/sh
sub=""
skip=0
for arg in "$@"; do
  if [ "$skip" -eq 1 ]; then
    skip=0
    continue
  fi
  case "$arg" in
    -C|-c) skip=1 ;;
    -*) ;;
    *) sub="$arg"; break ;;
  esac
done
if [ "$sub" = "cat-file" ] || [ "$sub" = "ls-tree" ]; then
  printf '%%s\n' "$sub" >> %q
fi
exec %q "$@"
`, logPath, realGit)
	shimPath := filepath.Join(binDir, "git")
	if err := os.WriteFile(shimPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	// Warm the newly created shim once so macOS first-exec scanning under parallel test load
	// does not eat into Git command timeouts during assertions; --version is not logged.
	if out, err := exec.CommandContext(t.Context(), "git", "--version").CombinedOutput(); err != nil {
		t.Fatalf("warm git shim: %v\n%s", err, out)
	}
	return logPath
}

func countGitOps(t *testing.T, logPath string) (catFiles, lsTrees int) {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if os.IsNotExist(err) {
		return 0, 0
	}
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		switch strings.TrimSpace(line) {
		case "cat-file":
			catFiles++
		case "ls-tree":
			lsTrees++
		}
	}
	return catFiles, lsTrees
}

func TestUniversalCacheDocsAndC4HitAndInvalidation(t *testing.T) {
	repo, dir := initUniversalCacheTestRepo(t)
	logPath := installCountingGitShim(t)

	var runGitLsTree atomic.Int32
	runGit := func(ctx context.Context, repoDir string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "ls-tree" {
			runGitLsTree.Add(1)
		}
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repoDir}, args...)...)
		out, err := cmd.Output()
		if err != nil {
			return "", err
		}
		return string(out), nil
	}

	sharedCache := &Cache{}
	newUniversal := func() *UniversalSearch {
		// Mirror production vrn-desk: each HTTP request constructs a fresh SearchService
		// pointing at the same persistent *Cache.
		svc := &SearchService{
			Repo:       func() (gitcheck.Repository, bool) { return repo, true },
			Active:     func() (gitcheck.Repository, bool) { return repo, true },
			BaseBranch: func() string { return "main" },
			Cache:      sharedCache,
		}
		return &UniversalSearch{SearchService: svc, RunGit: runGit}
	}

	resp1, code1 := newUniversal().SearchUniversal(t.Context(), UniversalSearchRequest{Query: "beacon", Limit: 20})
	if code1 != http.StatusOK || resp1.Status != rag.StatusOK {
		t.Fatalf("first search failed: code=%d resp=%+v", code1, resp1)
	}
	resp2, code2 := newUniversal().SearchUniversal(t.Context(), UniversalSearchRequest{Query: "beacon", Limit: 20})
	if code2 != http.StatusOK || resp2.Status != rag.StatusOK {
		t.Fatalf("second search failed: code=%d resp=%+v", code2, resp2)
	}

	catFiles, lsTrees := countGitOps(t, logPath)
	if catFiles != 1 {
		t.Fatalf("expected exactly 1 git cat-file across 2 same-SHA searches, got %d", catFiles)
	}
	if lsTrees != 2 {
		// 1 ls-tree for repo.Documents + 1 ls-tree for code file list, both cached across the 2nd request.
		t.Fatalf("expected 2 total git ls-tree calls (1 docs + 1 code) across 2 same-SHA searches, got %d", lsTrees)
	}
	if got := runGitLsTree.Load(); got != 1 {
		t.Fatalf("expected 1 code ls-tree via RunGit across 2 same-SHA searches, got %d", got)
	}

	hasKind := map[string]bool{}
	for _, h := range resp2.Hits {
		hasKind[h.Kind] = true
	}
	for _, want := range []string{"c4", "adr", "spec", "code"} {
		if !hasKind[want] {
			t.Fatalf("warm cached search missing kind %q: %+v", want, resp2.Hits)
		}
	}

	// Commit a new C4 component and doc to advance HEAD SHA and invalidate cache.
	commitRepoFiles(t, dir, map[string]string{
		"openspec/architecture.yaml": strings.Join([]string{
			"system: {id: vernier, name: Vernier}",
			"components:",
			"  - id: beacon-core",
			"    name: Beacon telemetry engine",
			"    container: server",
			"    code: [internal/beacon.go]",
			"    capabilities: [beacon-engine]",
			"  - id: aurora-core",
			"    name: Aurora scheduler",
			"    container: server",
			"    code: [internal/aurora.go]",
			"    capabilities: [aurora-scheduling]",
		}, "\n") + "\n",
		"internal/aurora.go": "package demo\n\nfunc runAurora() string { return \"aurora\" }\n",
	}, "add aurora")

	resp3, code3 := newUniversal().SearchUniversal(t.Context(), UniversalSearchRequest{Query: "aurora", Limit: 20})
	if code3 != http.StatusOK || resp3.Status != rag.StatusOK {
		t.Fatalf("post-commit search failed: code=%d resp=%+v", code3, resp3)
	}
	foundC4, foundCode := false, false
	for _, h := range resp3.Hits {
		if h.ID == "c4:aurora-core" {
			foundC4 = true
		}
		if h.ID == "code:internal/aurora.go" {
			foundCode = true
		}
	}
	if !foundC4 || !foundCode {
		t.Fatalf("expected invalidated cache to pick up new SHA C4 and code hits, got %+v", resp3.Hits)
	}
	catFilesAfter, _ := countGitOps(t, logPath)
	if catFilesAfter != 2 {
		t.Fatalf("expected 2 git cat-file calls after SHA change, got %d", catFilesAfter)
	}
	if got := runGitLsTree.Load(); got != 2 {
		t.Fatalf("expected 2 code ls-tree calls after SHA change, got %d", got)
	}
}

func TestUniversalCacheDBSnapshotRevAndNilServiceSafety(t *testing.T) {
	cache := newUniversalCache()
	var loads atomic.Int32
	makeLoader := func(title, zoneTitle string, fail bool) func(context.Context) (universalDBEntry, error) {
		return func(context.Context) (universalDBEntry, error) {
			loads.Add(1)
			var snap universalStateSnapshot
			raw := fmt.Sprintf(`{"tasks":[{"id":"t1","number":42,"title":%q,"state":"active"}]}`, title)
			if err := json.Unmarshal([]byte(raw), &snap); err != nil {
				return universalDBEntry{}, err
			}
			entry := universalDBEntry{
				snap:     snap,
				hasSnap:  true,
				zones:    []dbgen.ZoneListAllRow{{ID: 1, Zone: ZoneConfirmed, EntityType: "note", EntityKey: "k1", Title: zoneTitle, Body: zoneTitle}},
				hasZones: true,
			}
			if fail {
				return entry, errors.New("transient db error")
			}
			return entry, nil
		}
	}

	// Same rev hits cache once.
	e1, err := cache.getDBSnapshot(t.Context(), 10, makeLoader("Alpha task", "Alpha zone", false))
	if err != nil || !e1.hasSnap || len(e1.snap.Tasks) != 1 || e1.snap.Tasks[0].Title != "Alpha task" {
		t.Fatalf("unexpected first DB entry: %+v err=%v", e1, err)
	}
	e2, err := cache.getDBSnapshot(t.Context(), 10, makeLoader("Should not load", "Should not load", false))
	if err != nil || e2.snap.Tasks[0].Title != "Alpha task" || e2.zones[0].Title != "Alpha zone" {
		t.Fatalf("expected cached DB entry on same rev, got %+v err=%v", e2, err)
	}
	if loads.Load() != 1 {
		t.Fatalf("expected 1 DB load for same rev, got %d", loads.Load())
	}

	// Rev bump invalidates cache.
	e3, err := cache.getDBSnapshot(t.Context(), 11, makeLoader("Beta task", "Beta zone", false))
	if err != nil || e3.snap.Tasks[0].Title != "Beta task" || e3.zones[0].Title != "Beta zone" {
		t.Fatalf("expected refreshed DB entry on rev bump, got %+v err=%v", e3, err)
	}
	if loads.Load() != 2 {
		t.Fatalf("expected 2 DB loads after rev bump, got %d", loads.Load())
	}

	// Rev == 0 bypasses cache cleanly.
	_, _ = cache.getDBSnapshot(t.Context(), 0, makeLoader("Zero rev", "Zero", false))
	_, _ = cache.getDBSnapshot(t.Context(), 0, makeLoader("Zero rev 2", "Zero", false))
	if loads.Load() != 4 {
		t.Fatalf("expected rev=0 to bypass cache, got %d loads", loads.Load())
	}

	// Transient error does not poison cache for rev=12.
	partial, err := cache.getDBSnapshot(t.Context(), 12, makeLoader("Partial", "Partial", true))
	if err == nil || !partial.hasSnap {
		t.Fatalf("expected error with partial entry, got %+v err=%v", partial, err)
	}
	okEntry, err := cache.getDBSnapshot(t.Context(), 12, makeLoader("Recovered", "Recovered", false))
	if err != nil || okEntry.snap.Tasks[0].Title != "Recovered" {
		t.Fatalf("expected recovery load after transient error, got %+v err=%v", okEntry, err)
	}
	if loads.Load() != 6 {
		t.Fatalf("expected 6 total loads, got %d", loads.Load())
	}

	// UniversalSearch with nil SearchService must never panic.
	nilSvc := &UniversalSearch{}
	resp, code := nilSvc.SearchUniversal(t.Context(), UniversalSearchRequest{Query: "anything"})
	if code != http.StatusOK || resp.Status != rag.StatusNoMatches {
		t.Fatalf("expected safe no_matches with nil SearchService, got HTTP %d %+v", code, resp)
	}
}

func TestUniversalCacheConcurrentRaceSafety(t *testing.T) {
	repo, _ := initUniversalCacheTestRepo(t)
	svc := &SearchService{
		Repo:       func() (gitcheck.Repository, bool) { return repo, true },
		Active:     func() (gitcheck.Repository, bool) { return repo, true },
		BaseBranch: func() string { return "main" },
	}
	runGit := func(ctx context.Context, repoDir string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repoDir}, args...)...)
		out, err := cmd.Output()
		if err != nil {
			return "", err
		}
		return string(out), nil
	}

	cache := newUniversalCache()
	var docLoads, codeLoads, dbLoads atomic.Int32
	const workers = 16

	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			// Concurrent end-to-end SearchUniversal calls sharing SearchService (Cache == nil fallback).
			u := &UniversalSearch{SearchService: svc, RunGit: runGit}
			resp, code := u.SearchUniversal(t.Context(), UniversalSearchRequest{Query: "beacon", Limit: 20})
			if code != http.StatusOK || resp.Status != rag.StatusOK || len(resp.Hits) == 0 {
				t.Errorf("worker %d search failed: code=%d resp=%+v", idx, code, resp)
			}

			// Concurrent singleflight coalescing on universalCache.
			docKey := universalDocsKey{repoKey: "r", repoPath: "/p", sha: "sha-1", scope: "vernier://resources/git/r/"}
			if _, err := cache.getDocs(t.Context(), docKey, func(context.Context) (map[string]string, error) {
				docLoads.Add(1)
				time.Sleep(5 * time.Millisecond)
				return map[string]string{"docs/a.md": "# Alpha\nbeacon"}, nil
			}); err != nil {
				t.Errorf("worker %d getDocs: %v", idx, err)
			}

			codeKey := universalCodeKey{repoKey: "r", repoPath: "/p", sha: "sha-1"}
			if _, err := cache.getCodeFiles(t.Context(), codeKey, func(context.Context) ([]universalCodeFile, error) {
				codeLoads.Add(1)
				time.Sleep(5 * time.Millisecond)
				return []universalCodeFile{{rel: "a.go", base: "a.go"}}, nil
			}); err != nil {
				t.Errorf("worker %d getCodeFiles: %v", idx, err)
			}

			rev := int64(1 + (idx % 3))
			if _, err := cache.getDBSnapshot(t.Context(), rev, func(context.Context) (universalDBEntry, error) {
				dbLoads.Add(1)
				return universalDBEntry{hasSnap: true, hasZones: true}, nil
			}); err != nil {
				t.Errorf("worker %d getDBSnapshot: %v", idx, err)
			}
		}(i)
	}
	wg.Wait()

	if docLoads.Load() != 1 {
		t.Fatalf("expected singleflight to coalesce doc loads to 1, got %d", docLoads.Load())
	}
	if codeLoads.Load() != 1 {
		t.Fatalf("expected singleflight to coalesce code loads to 1, got %d", codeLoads.Load())
	}
	if dbLoads.Load() == 0 {
		t.Fatalf("expected at least 1 db load")
	}
}

func BenchmarkSearchUniversalWarm(b *testing.B) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		b.Fatal(err)
	}
	repo, err := gitcheck.Open(b.Context(), root, "")
	if err != nil {
		b.Skipf("workspace repo unavailable: %v", err)
	}
	sharedCache := &Cache{}
	runGit := func(ctx context.Context, repoDir string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repoDir}, args...)...)
		out, err := cmd.Output()
		if err != nil {
			return "", err
		}
		return string(out), nil
	}
	newUniversal := func() *UniversalSearch {
		svc := &SearchService{
			Repo:       func() (gitcheck.Repository, bool) { return repo, true },
			Active:     func() (gitcheck.Repository, bool) { return repo, true },
			BaseBranch: func() string { return repo.Branch },
			Cache:      sharedCache,
		}
		return &UniversalSearch{SearchService: svc, RunGit: runGit}
	}

	coldStart := time.Now()
	if resp, code := newUniversal().SearchUniversal(b.Context(), UniversalSearchRequest{Query: "SearchUniversal", Limit: 20}); code != http.StatusOK || len(resp.Hits) == 0 {
		b.Fatalf("cold search failed: code=%d resp=%+v", code, resp)
	}
	coldDur := time.Since(coldStart)
	b.ReportMetric(float64(coldDur.Microseconds())/1000.0, "cold_ms")

	b.ResetTimer()
	for range b.N {
		if resp, code := newUniversal().SearchUniversal(b.Context(), UniversalSearchRequest{Query: "SearchUniversal", Limit: 20}); code != http.StatusOK || len(resp.Hits) == 0 {
			b.Fatalf("warm search failed: code=%d resp=%+v", code, resp)
		}
	}
}
