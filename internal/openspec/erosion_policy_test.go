package openspec

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProjectErosionPolicy(t *testing.T) {
	dir := t.TempDir()
	if b, err := ProjectErosionBudget(dir); err != nil || b != DefaultErosionBudget() {
		t.Fatal(b, err)
	}
	if err := os.Mkdir(filepath.Join(dir, ".vernier"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		raw   string
		valid bool
	}{
		{"max_file_lines: 400, max_func_lines: 85, max_clone_ratio: 0.1", true},
		{"max_file_lines: 601", false}, {"max_func_lines: 0", false}, {"max_clone_ratio: .nan", false},
		{"max_clone_ratio: 0.2", false}, {"max_file_lines: 300, warn_file_lines: 301", false}, {"unknown: 1", false},
	} {
		if err := os.WriteFile(filepath.Join(dir, ".vernier", "policy.yaml"), []byte("version: 1\nprofile: standard\nerosion: {"+test.raw+"}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := ProjectErosionBudget(dir)
		if (err == nil) != test.valid || test.valid && (got.MaxFileLines != 400 || got.MaxFuncLines != 85 || got.MaxCloneRatio != 0.1) {
			t.Fatalf("%s: %+v %v", test.raw, got, err)
		}
	}
}
