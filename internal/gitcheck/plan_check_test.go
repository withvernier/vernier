package gitcheck

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCheckPlanSeparatesScopeAndPinnedDocuments(t *testing.T) {
	t.Parallel()
	r, _, git := mergeFixture(t)
	base := git("rev-parse", "HEAD")
	paths := []string{"docs/adr/ADR-0006.md", "docs/adr/ADR-0007.md", "openspec/architecture.yaml", "openspec/changes/example/specs/mail/spec.md"}
	for i := range 11 {
		paths = append(paths, fmt.Sprintf("src/file %d.txt", i))
	}
	const body = "private document content\n"
	const root = "openspec/changes/example/specs"
	for _, name := range paths {
		file := filepath.Join(r.Path, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", "--", name)
	}
	git("commit", "-m", "test: prepare plan")
	head := git("rev-parse", "HEAD")
	files := map[string]string{paths[0]: "old ADR", paths[1]: body + "\n", paths[2]: "old map", paths[3]: body}
	scope := []string{"docs/adr/", "openspec/architecture.yaml", "openspec/changes/example/", "src/"}
	ctx := t.Context()
	result, err := r.CheckPlan(ctx, base, head, scope, root, files)
	if err != nil || result.Changed != 15 || len(result.Outside) != 0 || len(result.Mismatches) != 3 || result.Pinned != 4 || len(result.Directories) != 3 {
		t.Fatal(result, err)
	}
	for i, m := range result.Mismatches {
		if m.Path != paths[i] || m.Reason == "" {
			t.Fatal(m)
		}
	}
	raw, err := json.Marshal(result)
	if err != nil || strings.Contains(string(raw), "private document") || strings.Contains(string(raw), "old ADR") {
		t.Fatal("contents leaked", err)
	}

	scope[0] = "docs/adr"
	partial, err := r.CheckPlan(ctx, base, head, scope, root, files)
	if err != nil || !slices.Equal(partial.Outside, paths[:2]) || len(partial.Mismatches) != 3 {
		t.Fatal(partial, err)
	}
	scope[0] = "docs/adr/"
	for _, p := range paths[:3] {
		files[p] = body
	}
	matching, err := r.CheckPlan(ctx, base, head, scope, root, files)
	if err != nil || len(matching.Outside)+len(matching.Mismatches) != 0 || matching.SHA != head || matching.Base != base {
		t.Fatal(matching, err)
	}
	if err := r.CheckPinnedFiles(ctx, head, root, files); err != nil {
		t.Fatal(err)
	}

	git("mv", paths[3], "openspec/changes/example/specs/mail/new.MD")
	git("commit", "-m", "test: rename delta")
	updated := git("rev-parse", "HEAD")
	renamed, err := r.CheckPlan(ctx, head, updated, []string{paths[3]}, root, files)
	if err != nil || renamed.SHA != updated || renamed.Changed != 2 || len(renamed.Mismatches) != 2 || len(renamed.Outside) != 1 {
		t.Fatal(renamed, err)
	}
	if err := r.CheckPinnedFiles(ctx, updated, root, files); err == nil {
		t.Fatal("accepted renamed delta")
	}
	for _, pair := range [][2]string{{base, ""}, {base, head[:8]}, {head, base}, {base, strings.Repeat("0", 40)}} {
		if _, err := r.CheckPlan(ctx, pair[0], pair[1], scope, root, files); err == nil {
			t.Fatal("invalid commits", pair)
		}
	}
}

func TestCheckPlanPathDriftAndCommitChangedPaths(t *testing.T) {
	t.Parallel()
	r, _, git := mergeFixture(t)
	git("switch", "main")
	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(r.Path, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("pkg/old.go", "package pkg\n\nfunc Hello() string { return \"world\" }\n")
	writeFile("pkg/gone.go", "package pkg\n\nfunc Gone() {}\n")
	writeFile("pkg/keep.go", "package pkg\n\nfunc Keep() {}\n")
	writeFile("olddir/a.go", "package olddir\n\nfunc A() int { return 42 }\n")
	writeFile("partial/stay.go", "package partial\n\nfunc Stay() {}\n")
	writeFile("partial/drop.go", "package partial\n\nfunc Drop() {}\n")
	git("add", ".")
	git("commit", "-m", "feat: baseline files")
	base := git("rev-parse", "HEAD")

	// Refactor main: rename pkg/old.go -> pkg/renamed.go, delete pkg/gone.go,
	// rename olddir/ -> newdir/, delete one file in partial/ while partial/stay.go remains.
	git("mv", "pkg/old.go", "pkg/renamed.go")
	git("rm", "pkg/gone.go")
	if err := os.MkdirAll(filepath.Join(r.Path, "newdir"), 0700); err != nil {
		t.Fatal(err)
	}
	git("mv", "olddir/a.go", "newdir/a.go")
	git("rm", "partial/drop.go")
	git("commit", "-m", "refactor: rename and delete files")
	head := git("rev-parse", "HEAD")

	ctx := t.Context()
	scope := []string{
		"pkg/old.go",
		"pkg/gone.go",
		"pkg/keep.go",
		"pkg/brand_new.go",
		"olddir/",
		"partial/",
		"new_planned_dir/",
	}

	// 1. With explicit baseSHA..head: catches renamed file, deleted file, and renamed directory;
	// ignores kept file, partially-modified dir, and planned new files/dirs.
	drifts, err := r.CheckPlanPathDrift(ctx, base, head, scope)
	if err != nil {
		t.Fatalf("CheckPlanPathDrift(base..head): %v", err)
	}
	want := []PathDrift{
		{Path: "olddir/", Kind: "renamed", NewPath: "newdir/"},
		{Path: "pkg/gone.go", Kind: "deleted"},
		{Path: "pkg/old.go", Kind: "renamed", NewPath: "pkg/renamed.go"},
	}
	if !slices.Equal(drifts, want) {
		t.Fatalf("unexpected drifts with baseSHA:\ngot:  %+v\nwant: %+v", drifts, want)
	}

	// 2. Fallback with empty baseSHA: catches the exact same renames/deletes without false positives on new files.
	fallbackDrifts, err := r.CheckPlanPathDrift(ctx, "", head, scope)
	if err != nil {
		t.Fatalf("CheckPlanPathDrift(fallback): %v", err)
	}
	if !slices.Equal(fallbackDrifts, want) {
		t.Fatalf("unexpected drifts in fallback mode:\ngot:  %+v\nwant: %+v", fallbackDrifts, want)
	}

	// 2b. Prewarmed PlanDriftCache produces identical drifts across split scopes and large batches of new paths.
	cache := NewPlanDriftCache()
	manyNew := make([]string, 0, 180)
	for i := range 180 {
		manyNew = append(manyNew, fmt.Sprintf("planned/file_%03d.go", i))
	}
	if err := cache.Prewarm(ctx, r, head, [][]string{scope[:3], scope[3:], manyNew}); err != nil {
		t.Fatalf("PlanDriftCache.Prewarm: %v", err)
	}
	cachedDrifts, err := r.CheckPlanPathDriftWithCache(ctx, "", head, scope, cache)
	if err != nil {
		t.Fatalf("CheckPlanPathDriftWithCache(scope): %v", err)
	}
	if !slices.Equal(cachedDrifts, want) {
		t.Fatalf("unexpected drifts with PlanDriftCache:\ngot:  %+v\nwant: %+v", cachedDrifts, want)
	}
	cachedNew, err := r.CheckPlanPathDriftWithCache(ctx, "", head, manyNew, cache)
	if err != nil || len(cachedNew) != 0 {
		t.Fatalf("expected no drifts for 180 new planned paths, got %+v err=%v", cachedNew, err)
	}

	// 3. No drift when base == head or scope only has existing/new paths.
	clean, err := r.CheckPlanPathDrift(ctx, head, head, scope)
	if err != nil || len(clean) != 0 {
		t.Fatalf("expected clean drift on same commit, got %+v err=%v", clean, err)
	}
	onlyNew, err := r.CheckPlanPathDrift(ctx, "", head, []string{"pkg/keep.go", "pkg/brand_new.go"})
	if err != nil || len(onlyNew) != 0 {
		t.Fatalf("expected no drift for existing + new file, got %+v err=%v", onlyNew, err)
	}

	// 4. CommitChangedPaths reports exact files modified by a branch commit.
	git("switch", "-c", "feat/narrow")
	writeFile("pkg/keep.go", "package pkg\n\nfunc Keep() { _ = 1 }\n")
	git("add", "pkg/keep.go")
	git("commit", "-m", "feat: touch keep.go only")
	featSHA := git("rev-parse", "HEAD")
	git("switch", "main")

	changed, err := r.CommitChangedPaths(ctx, "", featSHA)
	if err != nil || !slices.Equal(changed, []string{"pkg/keep.go"}) {
		t.Fatalf("CommitChangedPaths: got %v err=%v, want [pkg/keep.go]", changed, err)
	}
	if _, err := r.CommitChangedPaths(ctx, "", strings.Repeat("f", 40)); err == nil {
		t.Fatal("expected error for missing commit SHA")
	}
}
