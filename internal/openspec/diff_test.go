package openspec

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestDiffDistantEdits(t *testing.T) {
	lines := make([]string, 516)
	for i := range lines {
		lines[i] = fmt.Sprintf("Строка %d\n", i)
	}
	before := strings.Join(lines, "")
	edits := []int{8, 251, 501}
	for _, i := range edits {
		lines[i] = fmt.Sprintf("### Requirement: Правка %d\n", i)
	}
	after := strings.Join(lines, "")
	summary := DiffSummary(before, after)
	bundle := func(s string) Bundle { return Bundle{Files: []File{{Path: "spec.md", Body: s}}} }
	files, err := CompareBundles(bundle(before), bundle(after))
	if err != nil || len(files) != 1 || strings.Count(files[0].Patch, "\n@@ ") != 3 {
		t.Fatalf("files %v, error %v", files, err)
	}
	for _, i := range edits {
		if !slices.Contains(summary, "+ "+strings.TrimSpace(lines[i])) || !strings.Contains(files[0].Patch, "+"+lines[i]) {
			t.Fatalf("missing edit %d: %v", i, summary)
		}
	}
	if len(summary) != 6 {
		t.Fatalf("unexpected summary %v", summary)
	}
}

func TestDiffFilesAndFormatting(t *testing.T) {
	before := Bundle{Files: []File{{Path: "z", Body: "старый\n"}, {Path: "b", Body: "строка\r\n"}, {Path: "same", Body: "без изменений"}}}
	after := Bundle{Files: []File{{Path: "b", Body: "строка"}, {Path: "a", Body: "новый\n"}, {Path: "same", Body: "без изменений"}}}
	changes, err := CompareBundles(before, after)
	if err != nil || len(changes) != 3 {
		t.Fatalf("%v %v", changes, err)
	}
	for i, want := range []DocumentDiff{{"a", "added", "+новый\n"}, {"b", "modified", "\\ No newline at end of file"}, {"z", "deleted", "-старый\n"}} {
		got := changes[i]
		if got.Path != want.Path || got.Status != want.Status || !strings.Contains(got.Patch, want.Patch) {
			t.Errorf("unexpected diff: %+v", got)
		}
	}
	if same, err := CompareBundles(after, after); err != nil || same == nil || len(same) != 0 {
		t.Fatalf("%v %v", same, err)
	}
	if lines := DiffSummary("строка\r\n", "строка\n"); len(lines) != 1 || !strings.Contains(lines[0], "форматирование") {
		t.Fatal(lines)
	}
}

func TestDiffSummaryLimits(t *testing.T) {
	long := strings.Repeat("ё", 200)
	if got := DiffSummary("", long+"\n"+strings.Repeat("a\n", 11)); len(got) != 9 || got[0] != "+ "+strings.Repeat("ё", 160)+"..." || got[8] != "Скрыто строк изменений: 4" {
		t.Fatal(got)
	}
	before, after := strings.Repeat("a\n", 10000), strings.Repeat("b\n", 10000)
	patch, err := lineDiff("spec.md", before, after)
	text := patch.String()
	if err != nil || strings.Count(text, "\n+b") != 10000 || strings.Count(text, "\n-a") != 10000 {
		t.Fatalf("incomplete rewrite: %v", err)
	}
	if got := DiffSummary(before, after); len(got) != 9 || got[8] != "Скрыто строк изменений: 19992" {
		t.Fatal(got)
	}
}
