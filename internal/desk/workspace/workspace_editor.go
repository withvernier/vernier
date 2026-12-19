package workspace

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"time"
)

type workspaceEditor struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	argv []string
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

func openWorkspaceEditor(editors []workspaceEditor, id, root string) error {
	for _, e := range editors {
		if id != e.ID || len(e.argv) == 0 {
			continue
		}
		args := append(slices.Clone(e.argv[1:]), root)
		cmd := exec.Command(e.argv[0], args...)
		cmd.Env = workspaceEnv()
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
