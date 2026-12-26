package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestResolveWorktreeFileRejectsTraversalEscapeAndInvalidCoordinates(t *testing.T) {
	outer := t.TempDir()
	root := filepath.Join(outer, "worktree")
	if err := os.MkdirAll(filepath.Join(root, "internal", "desk"), 0o700); err != nil {
		t.Fatal(err)
	}
	validFile := filepath.Join(root, "internal", "desk", "handler.go")
	if err := os.WriteFile(validFile, []byte("package desk\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outer, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	escapingLink := filepath.Join(root, "escape.go")
	if err := os.Symlink(outsideFile, escapingLink); err != nil {
		t.Fatal(err)
	}
	insideLink := filepath.Join(root, "alias.go")
	if err := os.Symlink(validFile, insideLink); err != nil {
		t.Fatal(err)
	}

	got, err := resolveWorktreeFile(root, "", 0)
	if err != nil || got != "" {
		t.Fatalf("empty file + line 0: got (%q, %v), want empty nil", got, err)
	}

	canonicalValid, err := filepath.EvalSymlinks(validFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"internal/desk/handler.go", "./internal/desk/handler.go", "alias.go"} {
		got, err := resolveWorktreeFile(root, rel, 42)
		if err != nil || got != canonicalValid {
			t.Fatalf("valid relative path %q: got (%q, %v), want %q", rel, got, err, canonicalValid)
		}
	}

	invalidCases := []struct {
		file string
		line int
	}{
		{"", -1},
		{"internal/desk/handler.go", -5},
		{"", 10},
		{"../secret.txt", 1},
		{"internal/../../secret.txt", 1},
		{"/etc/passwd", 1},
		{validFile, 1},
		{`internal\desk\handler.go`, 1},
		{"C:handler.go", 1},
		{"internal/desk/handler.go\x00", 1},
		{"internal/desk/handler.go\n", 1},
		{"escape.go", 1},
		{"internal/desk", 1},
		{"internal/desk/missing.go", 1},
	}
	for _, tc := range invalidCases {
		if got, err := resolveWorktreeFile(root, tc.file, tc.line); err == nil {
			t.Fatalf("resolveWorktreeFile(%q, %d) unexpectedly succeeded with %q", tc.file, tc.line, got)
		}
	}
}

func TestEditorLaunchCommandFormatsWorktreeFileAndLineAcrossEditors(t *testing.T) {
	root := "/tmp/wt"
	file := "/tmp/wt/web/src/app.tsx"

	cases := []struct {
		name     string
		editor   workspaceEditor
		cliPath  string
		file     string
		line     int
		wantBin  string
		wantArgs []string
	}{
		{
			name:     "vscode cli opens root and jumps to file:line",
			editor:   workspaceEditor{"code", "Visual Studio Code", []string{"/usr/bin/open", "-a", "/Applications/Visual Studio Code.app"}},
			cliPath:  "/usr/local/bin/code",
			file:     file,
			line:     88,
			wantBin:  "/usr/local/bin/code",
			wantArgs: []string{root, "--goto", file + ":88"},
		},
		{
			name:     "cursor mac bundle without cli uses open --args --goto",
			editor:   workspaceEditor{"cursor", "Cursor", []string{"/usr/bin/open", "-a", "/Applications/Cursor.app"}},
			file:     file,
			line:     14,
			wantBin:  "/usr/bin/open",
			wantArgs: []string{"-a", "/Applications/Cursor.app", root, "--args", "--goto", file + ":14"},
		},
		{
			name:     "zed cli opens worktree and file:line",
			editor:   workspaceEditor{"zed", "Zed", []string{"/usr/bin/open", "-a", "/Applications/Zed.app"}},
			cliPath:  "/Applications/Zed.app/Contents/MacOS/cli",
			file:     file,
			line:     27,
			wantBin:  "/Applications/Zed.app/Contents/MacOS/cli",
			wantArgs: []string{root, file + ":27"},
		},
		{
			name:     "goland cli uses --line flag",
			editor:   workspaceEditor{"goland", "GoLand", []string{"/usr/local/bin/goland"}},
			cliPath:  "/usr/local/bin/goland",
			file:     file,
			line:     9,
			wantBin:  "/usr/local/bin/goland",
			wantArgs: []string{"--line", "9", file},
		},
		{
			name:     "finder reveals exact file with -R",
			editor:   workspaceEditor{"folder", "Finder", []string{"/usr/bin/open"}},
			file:     file,
			line:     5,
			wantBin:  "/usr/bin/open",
			wantArgs: []string{"-R", file},
		},
		{
			name:     "worktree-only launch preserves root argument",
			editor:   workspaceEditor{"zed", "Zed", []string{"/usr/bin/open", "-a", "/Applications/Zed.app"}},
			cliPath:  "/usr/local/bin/zed",
			file:     "",
			line:     0,
			wantBin:  "/usr/bin/open",
			wantArgs: []string{"-a", "/Applications/Zed.app", root},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bin, args := editorLaunchCommand(tc.editor, root, tc.file, tc.line, tc.cliPath)
			if bin != tc.wantBin || !slices.Equal(args, tc.wantArgs) {
				t.Fatalf("got (%q, %v), want (%q, %v)", bin, args, tc.wantBin, tc.wantArgs)
			}
		})
	}
}

func TestOpenWorkspaceEditorExecutesWithWorktreeFileLineAndEnv(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "wt")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "main.go")
	if err := os.WriteFile(target, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outFile := filepath.Join(dir, "captured.txt")
	helper := filepath.Join(dir, "fake-editor")
	script := "#!/bin/sh\nset -eu\nprintf '%s|%s|%s|%s' \"$*\" \"${VRN_EDITOR_ROOT:-}\" \"${VRN_EDITOR_FILE:-}\" \"${VRN_EDITOR_LINE:-}\" > \"" + outFile + "\"\n"
	if err := os.WriteFile(helper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	editors := []workspaceEditor{
		{"zed", "Zed", []string{helper}},
	}
	if err := openWorkspaceEditor(editors, "zed", root, target, 33); err != nil {
		t.Fatalf("openWorkspaceEditor failed: %v", err)
	}
	got, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(string(got), "|")
	if len(parts) != 4 || parts[0] != root+" "+target+":33" || parts[1] != root || parts[2] != target || parts[3] != "33" {
		t.Fatalf("unexpected captured invocation: %q", string(got))
	}
	if err := openWorkspaceEditor(editors, "unknown", root, target, 33); err == nil {
		t.Fatal("expected unknown editor error")
	}
}
