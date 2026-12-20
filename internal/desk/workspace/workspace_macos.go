package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Only the operator's Mac advertises native actions. Never allow the request
// to supply a bundle name, executable, arguments, or directory.
func workspaceMacTools() []workspaceEditor {
	if runtime.GOOS != "darwin" {
		return nil
	}
	dirs := []string{"/Applications"}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, "Applications"))
	}
	return macToolsIn(dirs)
}

func macToolsIn(dirs []string) []workspaceEditor {
	tools := []workspaceEditor{
		{"finder", "Finder", []string{"/usr/bin/open"}},
		{"terminal", "Terminal", []string{"/usr/bin/open", "-a", "/System/Applications/Utilities/Terminal.app"}},
	}
	for _, app := range []struct{ id, name string }{
		{"ghostty", "Ghostty"}, {"iterm", "iTerm"}, {"sublime-merge", "Sublime Merge"},
	} {
		for _, dir := range dirs {
			bundle := filepath.Join(dir, app.name+".app")
			if info, err := os.Stat(bundle); err == nil && info.IsDir() {
				tools = append(tools, workspaceEditor{app.id, app.name, []string{"/usr/bin/open", "-a", bundle}})
				break
			}
		}
	}
	return append(tools, workspaceEditor{"copy-path", "Copy path", []string{"/usr/bin/pbcopy"}})
}

// A completed native command means Launch Services accepted the request or
// pbcopy finished writing the path. Do not pipe the path through a shell.
func runMacWorkspaceTool(ctx context.Context, tools []workspaceEditor, id, root string) error {
	if !filepath.IsAbs(root) {
		return errors.New("invalid worktree directory")
	}
	for _, tool := range tools {
		if tool.ID != id || len(tool.argv) == 0 {
			continue
		}
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		args := append([]string(nil), tool.argv[1:]...)
		if id != "copy-path" {
			args = append(args, root)
		}
		cmd := exec.CommandContext(ctx, tool.argv[0], args...)
		cmd.Env = workspaceEnv()
		if id == "copy-path" {
			cmd.Stdin = strings.NewReader(root)
			cmd.Env = append(cmd.Env, "LC_ALL=en_US.UTF-8")
		}
		return cmd.Run()
	}
	return errors.New("unavailable Mac workspace tool")
}
