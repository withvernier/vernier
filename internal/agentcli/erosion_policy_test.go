package agentcli

import (
	"os"
	"path/filepath"
	"testing"

	"vernier/internal/openspec"
)

func TestArchConfiguredErosion(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".vernier"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".vernier", "policy.yaml"), []byte("version: 1\nerosion: {max_func_lines: 72}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nfunc main(){}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for i, want := range []int{72, 80} {
		args := []string{"-erosion", "-full", "-dir", dir}
		if i == 1 {
			args = append(args, "-max-func-lines", "80")
		}
		out, err := archCheckCommand(args)
		if err != nil || out["budget"].(openspec.ErosionBudget).MaxFuncLines != want {
			t.Fatal(out, err)
		}
	}
}
