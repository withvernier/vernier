// Package archtest enforces the CLI dispatcher and service boundaries.
package archtest

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"testing"
)

func allowed(from, to string) bool {
	if from == to {
		return true
	}
	switch from {
	case "ops", "delivery", "workflow":
		switch to {
		case "deskclient", "clitypes", "contextdelta", "freshness":
			return true
		}
	case "deskclient":
		return to == "deskapi" || to == "clitypes"
	}
	return false
}

// Check build-tagged files too. Only the root dispatcher can compose domains.
func TestCLIImportBoundaries(t *testing.T) {
	const root = "vernier/internal/agentcli"
	tree := os.DirFS("..")
	files := token.NewFileSet()
	err := fs.WalkDir(tree, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" || d.Name() == "vendor" {
				return fs.SkipDir
			}
			return nil
		}
		from, _, nested := strings.Cut(name, "/")
		if !nested || !strings.HasSuffix(name, ".go") {
			return nil
		}
		data, err := fs.ReadFile(tree, name)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(files, name, data, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range file.Imports {
			target, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			rel, local := strings.CutPrefix(target, root+"/")
			to, _, _ := strings.Cut(rel, "/")
			if target == root || local && !allowed(from, to) {
				t.Errorf("%s: %s must not import %q", files.Position(imp.Pos()), from, target)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
