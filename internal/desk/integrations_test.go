package desk

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
)

func TestSharedCommitNeedsAllCurrentDecisions(t *testing.T) {
	ctx := t.Context()
	r, err := gitcheck.Demo(ctx, filepath.Join(t.TempDir(), "sample"))
	if err != nil {
		t.Fatal(err)
	}
	sha, err := r.Head(ctx, "export-csv")
	if err != nil {
		t.Fatal(err)
	}
	a := App{project: r.Key, repos: map[string]gitcheck.Repository{r.Key: r}}
	task := func(number int, state, partState string) map[string]any {
		return map[string]any{"number": number, "state": state, "repo": r.Key, "branch": "main",
			"parts":   []any{map[string]any{"request": number, "key": "R1", "state": partState, "commits": map[string]string{r.Key: sha}, "due": []string{r.Key}}},
			"history": []any{map[string]any{"id": number, "checkout": map[string]string{"branch": "export-csv"}}}}
	}
	for _, test := range []struct{ state, part, want string }{
		{"merge_due", "accepted", ""},
		{"results_due", "returned", "вернули"},
		{"plan_review", "accepted", "проверка"},
		{"results_due", "review", "проверка"},
		{"checks_due", "accepted", "проверка"},
	} {
		t.Run(test.state+"_"+test.part, func(t *testing.T) {
			data, e := json.Marshal(map[string]any{"tasks": []any{task(102, "merge_due", "accepted"), task(103, test.state, test.part)}})
			if e != nil {
				t.Fatal(e)
			}
			groups := a.integrations(ctx, data)
			if len(groups) != 1 || groups[0].SHA != sha {
				t.Fatal(groups)
			}
			g := groups[0]
			if test.want == "" {
				if len(g.Warnings) != 0 || len(g.Tasks) != 2 || g.Source != "export-csv" {
					t.Fatal(g)
				}
			} else if len(g.Tasks) != 1 || len(g.Warnings) != 1 || !strings.Contains(g.Warnings[0], test.want) || !strings.Contains(g.Warnings[0], "VRN-103") {
				t.Fatal(g)
			}
		})
	}
}
