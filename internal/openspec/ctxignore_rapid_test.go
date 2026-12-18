package openspec

import (
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func TestCtxIgnoreRapidDefaults(t *testing.T) {
	ig := ParseCtxIgnore("docs/**/draft.go\n")
	rapid.Check(t, func(t *rapid.T) {
		name := rapid.StringMatching(`[a-z]{1,8}`).Draw(t, "name")
		for _, path := range []string{
			".git/" + name,
			"vendor/" + name,
			".worktrees/" + name,
			"node_modules/" + name,
			"docs/" + name + "/draft.go",
			"docs/draft.go",
		} {
			if !ig.Match(path, false) {
				t.Fatalf("Match(%q) = false", path)
			}
		}
	})
}

func TestCtxIgnoreRapidDoublestarAndMalformed(t *testing.T) {
	ig := ParseCtxIgnore("docs/**/draft.go\n[unclosed\n")
	rapid.Check(t, func(t *rapid.T) {
		dirs := rapid.SliceOfN(rapid.StringMatching(`[a-z]{1,6}`), 0, 4).Draw(t, "dirs")
		prefix := "docs"
		if len(dirs) > 0 {
			prefix += "/" + strings.Join(dirs, "/")
		}
		if !ig.Match(prefix+"/draft.go", false) {
			t.Fatalf("Match(%q) = false, want true", prefix+"/draft.go")
		}
		other := rapid.StringMatching(`[a-z]{1,6}`).Draw(t, "other")
		if ig.Match(prefix+"/"+other+".txt", false) {
			t.Fatalf("Match(%q) = true, want false", prefix+"/"+other+".txt")
		}
		if matchGlob("[unclosed", other) {
			t.Fatalf("matchGlob malformed pattern matched %q", other)
		}
	})
}
