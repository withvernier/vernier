package workspace

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

type workspaceEditor struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	argv []string
}

var editorBinByID = map[string]string{
	"code":        "code",
	"cursor":      "cursor",
	"zed":         "zed",
	"idea":        "idea",
	"idea-ce":     "idea-ce",
	"goland":      "goland",
	"webstorm":    "webstorm",
	"pycharm":     "pycharm",
	"sublime":     "subl",
	"windsurf":    "windsurf",
	"vscodium":    "codium",
	"antigravity": "antigravity",
}

func workspaceEditors(custom []string) []workspaceEditor {
	result := []workspaceEditor{}
	if len(custom) > 0 {
		result = append(result, workspaceEditor{"custom", filepath.Base(custom[0]), custom})
	}
	candidates := [][3]string{
		{"code", "Visual Studio Code", "code"}, {"cursor", "Cursor", "cursor"}, {"zed", "Zed", "zed"},
		{"idea", "IntelliJ IDEA", "idea"}, {"idea-ce", "IntelliJ IDEA CE", "idea-ce"},
		{"goland", "GoLand", "goland"}, {"webstorm", "WebStorm", "webstorm"}, {"pycharm", "PyCharm", "pycharm"},
		{"sublime", "Sublime Text", "subl"}, {"windsurf", "Windsurf", "windsurf"},
		{"vscodium", "VSCodium", "codium"}, {"antigravity", "Antigravity", "antigravity"},
	}
	for _, c := range candidates {
		if cmd := editorLauncher(c[1], c[2]); len(cmd) > 0 {
			result = append(result, workspaceEditor{c[0], c[1], cmd})
		}
	}
	if runtime.GOOS == "darwin" {
		result = append(result, workspaceEditor{"folder", "Finder", []string{"/usr/bin/open"}})
	} else if path, err := exec.LookPath("xdg-open"); err == nil {
		result = append(result, workspaceEditor{"folder", "Files", []string{path}})
	}
	return result
}

func bundledMacCLI(bundle, bin string) string {
	candidates := map[string]string{
		"code":     "Contents/Resources/app/bin/code",
		"cursor":   "Contents/Resources/app/bin/cursor",
		"windsurf": "Contents/Resources/app/bin/windsurf",
		"codium":   "Contents/Resources/app/bin/codium",
		"zed":      "Contents/MacOS/cli",
		"subl":     "Contents/SharedSupport/bin/subl",
	}
	rel, ok := candidates[bin]
	if !ok {
		return ""
	}
	candidate := filepath.Join(bundle, rel)
	if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0111 != 0 {
		return candidate
	}
	return ""
}

func editorLauncher(app, bin string) []string {
	if runtime.GOOS == "darwin" {
		home, _ := os.UserHomeDir()
		for _, dir := range []string{"/Applications", filepath.Join(home, "Applications")} {
			bundle := filepath.Join(dir, app+".app")
			if info, err := os.Stat(bundle); err == nil && info.IsDir() {
				return []string{"/usr/bin/open", "-a", bundle}
			}
		}
	}
	if path, err := exec.LookPath(bin); err == nil && filepath.IsAbs(path) {
		return []string{path}
	}
	return nil
}

func resolveEditorCLIPath(e workspaceEditor) string {
	bin, ok := editorBinByID[e.ID]
	if !ok {
		return ""
	}
	if path, err := exec.LookPath(bin); err == nil && filepath.IsAbs(path) {
		return path
	}
	if len(e.argv) >= 3 && e.argv[0] == "/usr/bin/open" && e.argv[1] == "-a" {
		return bundledMacCLI(e.argv[2], bin)
	}
	return ""
}

func hasControlChar(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] <= 0x1f || value[i] == 0x7f {
			return true
		}
	}
	return false
}

// resolveWorktreeFile validates optional relative file + line coordinates strictly inside root.
func resolveWorktreeFile(root, rawFile string, line int) (string, error) {
	if line < 0 {
		return "", errors.New("line number must be non-negative")
	}
	if hasControlChar(rawFile) {
		return "", errors.New("invalid characters in file path")
	}
	trimmed := strings.TrimSpace(rawFile)
	if trimmed == "" {
		if line > 0 {
			return "", errors.New("line requires a file path")
		}
		return "", nil
	}
	if strings.Contains(trimmed, "\\") {
		return "", errors.New("invalid characters in file path")
	}
	if strings.HasPrefix(trimmed, "/") || filepath.IsAbs(trimmed) || (len(trimmed) >= 2 && trimmed[1] == ':') {
		return "", errors.New("file path must be relative to worktree")
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == ".." {
			return "", errors.New("path traversal is not allowed")
		}
	}
	cleanRel := filepath.Clean(filepath.FromSlash(trimmed))
	if cleanRel == "" || cleanRel == "." || strings.HasPrefix(cleanRel, "..") || filepath.IsAbs(cleanRel) {
		return "", errors.New("invalid relative file path")
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil || !filepath.IsAbs(canonicalRoot) {
		return "", errors.New("worktree root could not be resolved")
	}
	joined := filepath.Join(canonicalRoot, cleanRel)
	resolved, err := filepath.EvalSymlinks(joined)
	if err != nil {
		return "", err
	}
	prefix := canonicalRoot + string(filepath.Separator)
	if !strings.HasPrefix(resolved, prefix) {
		return "", errors.New("resolved file escapes worktree boundary")
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", errors.New("target path is a directory")
	}
	return resolved, nil
}

func editorLaunchCommand(e workspaceEditor, root, targetFile string, line int, cliPath string) (string, []string) {
	if targetFile == "" {
		return e.argv[0], append(slices.Clone(e.argv[1:]), root)
	}
	targetWithLine := targetFile
	if line > 0 {
		targetWithLine = fmt.Sprintf("%s:%d", targetFile, line)
	}
	isMacOpen := len(e.argv) >= 3 && e.argv[0] == "/usr/bin/open" && e.argv[1] == "-a"

	switch e.ID {
	case "code", "cursor", "windsurf", "vscodium", "antigravity":
		if cliPath != "" {
			return cliPath, []string{root, "--goto", targetWithLine}
		}
		if !isMacOpen {
			return e.argv[0], append(slices.Clone(e.argv[1:]), root, "--goto", targetWithLine)
		}
		if line > 0 {
			return e.argv[0], append(slices.Clone(e.argv[1:]), root, "--args", "--goto", targetWithLine)
		}
		return e.argv[0], append(slices.Clone(e.argv[1:]), root, targetFile)
	case "zed", "sublime":
		if cliPath != "" {
			return cliPath, []string{root, targetWithLine}
		}
		if !isMacOpen {
			return e.argv[0], append(slices.Clone(e.argv[1:]), root, targetWithLine)
		}
		return e.argv[0], append(slices.Clone(e.argv[1:]), targetFile)
	case "idea", "idea-ce", "goland", "webstorm", "pycharm":
		if cliPath != "" {
			if line > 0 {
				return cliPath, []string{"--line", strconv.Itoa(line), targetFile}
			}
			return cliPath, []string{root, targetFile}
		}
		if !isMacOpen {
			if line > 0 {
				return e.argv[0], append(slices.Clone(e.argv[1:]), "--line", strconv.Itoa(line), targetFile)
			}
			return e.argv[0], append(slices.Clone(e.argv[1:]), root, targetFile)
		}
		if line > 0 {
			return e.argv[0], append(slices.Clone(e.argv[1:]), "--args", "--line", strconv.Itoa(line), targetFile)
		}
		return e.argv[0], append(slices.Clone(e.argv[1:]), targetFile)
	case "folder":
		if e.argv[0] == "/usr/bin/open" {
			return e.argv[0], []string{"-R", targetFile}
		}
		return e.argv[0], append(slices.Clone(e.argv[1:]), filepath.Dir(targetFile))
	default:
		return e.argv[0], append(slices.Clone(e.argv[1:]), targetFile)
	}
}

func openWorkspaceEditor(editors []workspaceEditor, id, root, targetFile string, line int) error {
	for _, e := range editors {
		if id != e.ID || len(e.argv) == 0 {
			continue
		}
		cliPath := ""
		if targetFile != "" && len(e.argv) >= 3 && e.argv[0] == "/usr/bin/open" && e.argv[1] == "-a" {
			cliPath = resolveEditorCLIPath(e)
		}
		bin, args := editorLaunchCommand(e, root, targetFile, line, cliPath)
		cmd := exec.Command(bin, args...)
		env := workspaceEnv()
		if targetFile != "" {
			env = append(env, "VRN_EDITOR_ROOT="+root, "VRN_EDITOR_FILE="+targetFile)
			if line > 0 {
				env = append(env, "VRN_EDITOR_LINE="+strconv.Itoa(line))
			}
		}
		cmd.Env = env
		if err := cmd.Start(); err != nil {
			return err
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		// GUI applications can stay attached until their last window closes.
		select {
		case err := <-done:
			return err
		case <-time.After(600 * time.Millisecond):
			return nil
		}
	}
	return errors.New("unknown editor")
}

func workspaceEnv() []string {
	var env []string
	for _, key := range []string{"PATH", "HOME", "TMPDIR", "LANG", "USER", "DISPLAY", "XDG_RUNTIME_DIR", "WAYLAND_DISPLAY", "DBUS_SESSION_BUS_ADDRESS"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}
