package gitcheck

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestNormalizeScope(t *testing.T) {
	paths := []string{"отчёты за год/", "README.md", "README.md"}
	got, err := NormalizeScope(paths)
	if err != nil || !slices.Equal(got, []string{"README.md", "отчёты за год/"}) || paths[0] != "отчёты за год/" {
		t.Fatalf("scope %q, original %q, error %v", got, paths, err)
	}
	if empty, err := NormalizeScope(nil); err != nil || len(empty) != 0 {
		t.Fatal(empty, err)
	}
	for _, name := range []string{"", " ", "/", ".", "./", "../foo", "a/./b", "a/../b", "/tmp/file", "a//b", "a//",
		"C:/dir", "a\\b", ".git", "a/.GiT/config", ".git./", ".g\u200cit/", "a\x00b", "a\nb", "*", "a?", "[abc]", "{a,b}"} {
		if _, err := NormalizeScope([]string{"good", name}); err == nil {
			t.Errorf("accepted scope %q", name)
		}
	}
}

func TestScopesOverlap(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"reports/csv/", "reports/csv-old/", false},
		{"reports/csv/", "reports/csv/one.csv", true},
		{"reports/", "reports/csv/", true},
		{"reports/csv", "reports/csv/one.csv", false},
		{"reports/csv/", "reports/csv", true},
		{"reports/csv", "REPORTS/CSV", true},
		{"отчёты/", "ОТЧЕ\u0308ТЫ/csv", true},
		{"a", "ab", false},
	} {
		a, b := []string{"elsewhere/", tc.a}, []string{tc.b}
		if ScopesOverlap(a, b) != tc.want || ScopesOverlap(b, a) != tc.want || ScopesOverlap(nil, b) {
			t.Errorf("unexpected overlap for %q and %q", a, b)
		}
	}
}

func TestOverlappingPathsAndDetails(t *testing.T) {
	for _, tc := range []struct {
		name string
		a, b []string
		want []string
	}{
		{
			name: "exact shared file",
			a:    []string{"cmd/a.go", "internal/shared.go"},
			b:    []string{"internal/shared.go", "cmd/b.go"},
			want: []string{"internal/shared.go"},
		},
		{
			name: "directory covers file",
			a:    []string{"reports/csv/"},
			b:    []string{"reports/csv/one.csv", "reports/excel/two.xlsx"},
			want: []string{"reports/csv/one.csv"},
		},
		{
			name: "nested directories",
			a:    []string{"reports/"},
			b:    []string{"reports/csv/"},
			want: []string{"reports/csv/"},
		},
		{
			name: "directory and file collision",
			a:    []string{"reports/csv/"},
			b:    []string{"reports/csv"},
			want: []string{"reports/csv"},
		},
		{
			name: "case alias",
			a:    []string{"reports/csv"},
			b:    []string{"REPORTS/CSV"},
			want: []string{"REPORTS/CSV"},
		},
		{
			name: "unicode normalization alias under directory",
			a:    []string{"отчёты/"},
			b:    []string{"ОТЧЕ\u0308ТЫ/csv"},
			want: []string{"ОТЧЕ\u0308ТЫ/csv"},
		},
		{
			name: "multiple overlaps sorted and deduplicated",
			a:    []string{"dir/", "dir/z.go", "dir/a.go", "other.go"},
			b:    []string{"dir/z.go", "dir/a.go", "dir/a.go", "unrelated.go"},
			want: []string{"dir/a.go", "dir/z.go"},
		},
		{
			name: "disjoint sibling prefixes",
			a:    []string{"reports/csv/", "reports/csv"},
			b:    []string{"reports/csv-old/", "reports/other.csv"},
			want: nil,
		},
		{
			name: "empty scope",
			a:    nil,
			b:    []string{"a.go"},
			want: nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ab := OverlappingPaths(tc.a, tc.b)
			ba := OverlappingPaths(tc.b, tc.a)
			if !slices.Equal(ab, tc.want) {
				t.Fatalf("OverlappingPaths(a, b) = %q, want %q", ab, tc.want)
			}
			if !slices.Equal(ba, tc.want) {
				t.Fatalf("OverlappingPaths(b, a) = %q, want %q", ba, tc.want)
			}
		})
	}

	details := OverlapDetails([]string{"reports/csv/", "reports/csv"}, []string{"REPORTS/CSV", "reports/csv/one.csv"})
	wantDetails := []OverlapDetail{
		{Path: "REPORTS/CSV", Left: "reports/csv", Right: "REPORTS/CSV"},
		{Path: "REPORTS/CSV", Left: "reports/csv/", Right: "REPORTS/CSV"},
		{Path: "reports/csv/one.csv", Left: "reports/csv/", Right: "reports/csv/one.csv"},
	}
	if !slices.Equal(details, wantDetails) {
		t.Fatalf("OverlapDetails = %+v, want %+v", details, wantDetails)
	}
}

func TestCheckWritePaths(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	csv := filepath.Join(root, "csv")
	if err := os.Mkdir(csv, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(csv, "old"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{"outside": t.TempDir(), "dangling": "../missing", "loop": "loop"} {
		if err := os.Symlink(target, filepath.Join(csv, link)); err != nil {
			t.Fatal(err)
		}
	}
	scope := []string{"csv/", "a.txt"}
	if err := CheckWritePaths(root, scope, []string{"csv/old", filepath.Join(csv, "new", "файл"), "a.txt"}); err != nil {
		t.Fatal(err)
	}
	for _, paths := range [][]string{
		nil, {""}, {"csv/old", "other/new"}, {"other/old", "csv/new"}, {"csv-old/new"}, {"a.txt/child"},
		{"a.txt "}, {"A.txt"}, {"csv/outside/file"}, {"csv/dangling"}, {"csv/dangling/file"}, {"csv/loop"},
		{"csv/../csv/new"}, {csv + "/outside/../new"}, {"csv/.Git/config"}, {root + "-other/csv/old"}, {"csv/old/child"},
	} {
		if err := CheckWritePaths(root, scope, paths); err == nil {
			t.Errorf("accepted write %q", paths)
		}
	}
	if CheckWritePaths(root, nil, []string{"a.txt"}) == nil || CheckWritePaths(root, []string{"csv"}, []string{"csv"}) == nil {
		t.Fatal("empty scope or exact file grant permitted a directory operation")
	}
	// Approved directory paths ending with "/" are allowed (existing or new), while symlinks/files/unapproved dirs remain rejected.
	if err := CheckWritePaths(root, scope, []string{"csv/", "csv/sub/", filepath.Join(csv, "newdir") + "/"}); err != nil {
		t.Fatalf("expected approved dir/ paths allowed, got: %v", err)
	}
	for _, badDir := range [][]string{
		{"/"}, {"./"}, {"../"}, {"csv//"}, {"other/"}, {"a.txt/"}, {"csv/outside/"}, {"csv/dangling/"}, {"csv/old/"}, {"csv/.git/"},
	} {
		if err := CheckWritePaths(root, scope, badDir); err == nil {
			t.Errorf("accepted invalid/unapproved dir path %q", badDir)
		}
	}
	if CheckWritePaths(root, []string{"csv"}, []string{"csv/"}) == nil {
		t.Fatal("exact file grant permitted trailing-slash directory path")
	}
	// Leading "./" is normalized without resolving ".." or allowing ".git" / case mismatches.
	if err := CheckWritePaths(root, scope, []string{"./a.txt", "././a.txt", "./csv/old", "./csv/", root + "/./a.txt"}); err != nil {
		t.Fatalf("expected leading ./ paths allowed, got: %v", err)
	}
	for _, badDotSlash := range [][]string{
		{"././"}, {"./../a.txt"}, {"./csv/../csv/new"}, {"./.git/config"}, {"./csv/.Git/config"}, {"./A.txt"},
	} {
		if err := CheckWritePaths(root, scope, badDotSlash); err == nil {
			t.Errorf("accepted invalid leading ./ path %q", badDotSlash)
		}
	}
}

func TestCheckWritePathsRejectsHardLinksAndNestedRepositories(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, name := range []string{"csv", "csv/repo/.git", "csv/submodule"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"outside", "csv/submodule/.git"} {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(root, "outside"), filepath.Join(root, "csv/alias")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"csv/alias", "csv/repo/new", "csv/submodule/new", "csv/repo/", "csv/submodule/"} {
		if err := CheckWritePaths(root, []string{"csv/"}, []string{name}); err == nil {
			t.Errorf("accepted write %q", name)
		}
	}
}

func TestCheckDiffUsesExactTreesAndBothRenamePaths(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := Repository{Path: t.TempDir()}
	git := func(args ...string) string {
		t.Helper()
		out, err := r.git(ctx, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	git("init", "--template=", "-b", "main")
	git("commit", "--allow-empty", "-m", "base")
	base := git("rev-parse", "HEAD")
	commit := func() string {
		t.Helper()
		git("commit", "-m", "changes")
		return git("rev-parse", "HEAD")
	}
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(r.Path, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", "--", name)
	}
	old, newName := " отчёт за год.csv", "новый.csv"
	write(old, "old")
	add := commit()
	write(old, "modified")
	edit := commit()
	git("mv", "--", old, newName)
	rename := commit()
	git("rm", "--", newName)
	remove := commit()
	if err := os.Symlink("../outside", filepath.Join(r.Path, newName)); err != nil {
		t.Fatal(err)
	}
	git("add", "--", newName)
	link := commit()
	git("rm", "--", newName)
	git("update-index", "--add", "--cacheinfo", "160000,"+base+",nested")
	submodule := commit()
	write("unrelated", "staged")
	for _, tc := range []struct {
		from, to string
		scope    []string
		denied   string
	}{
		{base, add, []string{old}, ""},
		{base, add, []string{strings.TrimSpace(old)}, old},
		{add, edit, nil, old},
		{edit, rename, []string{old}, newName},
		{edit, rename, []string{newName}, old},
		{edit, rename, []string{old, newName}, ""},
		{rename, remove, nil, newName},
		{base, remove, nil, ""},
		{remove, link, []string{newName}, "ссылк"},
		{remove, submodule, []string{"nested"}, "тип файла"},
		{base, add[:12], []string{old}, "SHA"},
		{"HEAD", remove, nil, "SHA"},
	} {
		err := r.CheckDiff(ctx, tc.from, tc.to, tc.scope)
		if tc.denied == "" && err != nil || tc.denied != "" && (err == nil || !strings.Contains(err.Error(), tc.denied)) {
			t.Errorf("diff %.8s..%.8s %q: want %q, got %v", tc.from, tc.to, tc.scope, tc.denied, err)
		}
	}
}
