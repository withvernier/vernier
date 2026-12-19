package knowledge

import (
	"context"
	"testing"

	"vernier/internal/gitcheck"
)

func TestRecentCodeFilesPrioritizesPreferredAndDeduplicates(t *testing.T) {
	service := UniversalSearch{RunGit: func(_ context.Context, _ string, args ...string) (string, error) {
		if args[0] != "log" || args[len(args)-1] != "pinned" {
			t.Fatalf("unexpected Git request: %v", args)
		}
		return "src/new.go\x00src/main.go\x00src/new.go\x00", nil
	}}
	hits, err := service.recentCodeFiles(t.Context(), gitcheck.Repository{}, "pinned", []string{"../bad.go", "src/main.go"})
	if err != nil || len(hits) != 2 || hits[0].Path != "src/main.go" || hits[1].Path != "src/new.go" {
		t.Fatalf("unexpected results: %+v %v", hits, err)
	}
}
