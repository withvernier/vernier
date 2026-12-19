package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWorkspaceMacToolsUseOnlyInstalledBundles(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "Ghostty.app"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "iTerm.app"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	tools := macToolsIn([]string{dir, dir})
	var ids []string
	for _, tool := range tools {
		ids = append(ids, tool.ID)
	}
	if strings.Join(ids, ",") != "finder,terminal,ghostty,copy-path" {
		t.Fatal(ids)
	}
	data, err := json.Marshal(tools)
	if err != nil || strings.Contains(string(data), dir) || strings.Contains(string(data), "/usr/bin/") {
		t.Fatal(string(data), err)
	}
	if (runtime.GOOS == "darwin") != (len(workspaceMacTools()) > 0) {
		t.Fatal("Mac actions on wrong OS")
	}
}

func TestWorkspaceMacToolArgumentsAndClipboard(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "копия $(echo danger) 'a b'")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(dir, "helper")
	if err := os.WriteFile(helper, []byte(`#!/bin/sh
set -eu
if [ "$#" -eq 0 ]; then
 cat > "$0.copy"
else
 test "$#" -eq 3
 test "$1" = "-a"
 test "$2" = "Some App"
 printf '%s' "$3" > "$0.open"
fi
`), 0700); err != nil {
		t.Fatal(err)
	}
	tools := []workspaceEditor{{"app", "Test", []string{helper, "-a", "Some App"}}, {"copy-path", "Copy", []string{helper}}, {"bad", "Failure", []string{"/does/not/exist"}}}
	for _, id := range []string{"app", "copy-path"} {
		if err := runMacWorkspaceTool(t.Context(), tools, id, root); err != nil {
			t.Fatal(err)
		}
	}
	for _, suffix := range []string{".open", ".copy"} {
		b, err := os.ReadFile(helper + suffix)
		if err != nil || string(b) != root {
			t.Fatal(string(b), err)
		}
	}
	for _, id := range []string{"bad", "/bin/sh", "unknown"} {
		if err := runMacWorkspaceTool(t.Context(), tools, id, root); err == nil {
			t.Fatalf("accepted %q", id)
		}
	}
	if err := runMacWorkspaceTool(t.Context(), tools, "app", "../other"); err == nil {
		t.Fatal("relative path accepted")
	}
}
