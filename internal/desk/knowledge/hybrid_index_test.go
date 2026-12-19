package knowledge

import "testing"

func TestHybridBranchAndLexicalPattern(t *testing.T) {
	for in, want := range map[string]string{" refs/heads/feat/search ": "feat/search", "refs/tags/v1": "refs/tags/v1", "main": "main", "": ""} {
		if got := NormalizeSearchBranch(in); got != want {
			t.Errorf("branch %q normalized to %q, want %q", in, got, want)
		}
	}
	if got := escapeLikePattern("a%_b"); got != "a\\%\\_b" {
		t.Errorf("LIKE wildcard not escaped: %q", got)
	}
}
