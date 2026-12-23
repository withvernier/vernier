package ops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"vernier/internal/agentcli/deskclient"
)

const (
	DefaultDeskPort    = deskclient.DefaultPort
	projectPortRelPath = ".vernier/port"
	ShadowBeginMarker  = "# >>> vernier shadow >>>"
	ShadowEndMarker    = "# <<< vernier shadow <<<"
)

// InitOptions configures `vrn init` behavior including shadow mode and optional project port marker.
type InitOptions struct {
	DryRun    bool
	LocalOnly bool
	GitHooks  bool
	Shadow    bool
	Port      int
	PortSet   bool
}

var shadowExcludeEntries = []string{
	"openspec/",
	".vernier/",
	".vrn/",
	".vrn-agent/",
	".ctx/",
	".agents/hooks.json",
	".codex/hooks.json",
	".worktrees/",
	".ctxignore",
}

func shadowExcludeBlock() string {
	var b strings.Builder
	b.WriteString(ShadowBeginMarker)
	b.WriteByte('\n')
	for _, entry := range shadowExcludeEntries {
		b.WriteString(entry)
		b.WriteByte('\n')
	}
	b.WriteString(ShadowEndMarker)
	return b.String()
}

func planInitIgnoreAction(ctx context.Context, root string, opts InitOptions) (InitAction, error) {
	if opts.Shadow {
		excludeAbs, err := resolveShadowGitExcludePath(ctx, root)
		if err != nil {
			return InitAction{}, err
		}
		return planOrMergeShadowExclude(excludeAbs, ".git/info/exclude", opts.DryRun)
	}
	if opts.LocalOnly {
		excludeAbs, err := resolveGitExcludePath(ctx, root)
		if err != nil {
			return InitAction{}, err
		}
		lines := []string{".ctx/", ".vrn-agent/", ".agents/hooks.json", ".codex/hooks.json"}
		return planOrMergeIgnoreAbs(excludeAbs, ".git/info/exclude", lines, opts.DryRun)
	}
	full, err := EnsureSafePath(root, ".gitignore")
	if err != nil {
		return InitAction{}, err
	}
	return planOrMergeIgnoreAbs(full, ".gitignore", []string{".ctx/", ".vrn-agent/"}, opts.DryRun)
}

func resolveShadowGitExcludePath(ctx context.Context, root string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "rev-parse", "--git-common-dir")
	cmd.Dir = root
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
	}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("не удалось определить git-common-dir: %w", err)
	}
	commonDir := strings.TrimSpace(string(out))
	if commonDir == "" {
		return "", errors.New("пустой путь git-common-dir")
	}
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(root, commonDir)
	}
	return EnsureSafePath(filepath.Clean(commonDir), "info/exclude")
}

func planOrMergeShadowExclude(fullPath, displayPath string, dryRun bool) (InitAction, error) {
	info, err := os.Lstat(fullPath)
	existed := true
	var existing []byte
	if errors.Is(err, os.ErrNotExist) {
		existed = false
	} else if err != nil {
		return InitAction{}, err
	} else if !info.Mode().IsRegular() {
		return InitAction{Path: displayPath, Action: "skip_conflict", Reason: "путь занят не обычным файлом"}, nil
	} else {
		existing, err = os.ReadFile(fullPath)
		if err != nil {
			return InitAction{}, err
		}
	}

	block := shadowExcludeBlock()
	var updated string
	if !existed {
		updated = block + "\n"
	} else {
		origText := string(existing)
		beginIdx := strings.Index(origText, ShadowBeginMarker)
		endIdx := -1
		if beginIdx >= 0 {
			if relEnd := strings.Index(origText[beginIdx:], ShadowEndMarker); relEnd >= 0 {
				endIdx = beginIdx + relEnd + len(ShadowEndMarker)
			}
		}
		if beginIdx >= 0 && endIdx > beginIdx {
			updated = origText[:beginIdx] + block + origText[endIdx:]
		} else {
			updated = origText
			if len(updated) > 0 && !strings.HasSuffix(updated, "\n") {
				updated += "\n"
			}
			if len(updated) > 0 && !strings.HasSuffix(updated, "\n\n") {
				updated += "\n"
			}
			updated += block + "\n"
		}
		if updated == origText {
			return InitAction{Path: displayPath, Action: "unchanged"}, nil
		}
	}

	action := "merge"
	if !existed {
		action = "create"
	}
	if !dryRun {
		if err := AtomicWriteFile(fullPath, []byte(updated), 0o644); err != nil {
			return InitAction{}, err
		}
	}
	return InitAction{Path: displayPath, Action: action}, nil
}

func planOrWriteProjectPort(root string, port int, dryRun bool) (InitAction, error) {
	if !isValidPort(port) {
		return InitAction{}, errors.New("порт должен быть в диапазоне 1..65535")
	}
	full, err := EnsureSafePath(root, projectPortRelPath)
	if err != nil {
		return InitAction{}, err
	}
	want := fmt.Sprintf("%d\n", port)
	info, err := os.Lstat(full)
	existed := true
	if errors.Is(err, os.ErrNotExist) {
		existed = false
	} else if err != nil {
		return InitAction{}, err
	} else if !info.Mode().IsRegular() {
		return InitAction{Path: projectPortRelPath, Action: "skip_conflict", Reason: "путь занят не обычным файлом"}, nil
	} else {
		existing, readErr := os.ReadFile(full)
		if readErr != nil {
			return InitAction{}, readErr
		}
		if string(existing) == want {
			return InitAction{Path: projectPortRelPath, Action: "unchanged"}, nil
		}
	}

	action := "update"
	if !existed {
		action = "create"
	}
	if !dryRun {
		if err := AtomicWriteFile(full, []byte(want), 0o644); err != nil {
			return InitAction{}, err
		}
	}
	return InitAction{Path: projectPortRelPath, Action: action}, nil
}

// ResolveProjectPort keeps the legacy integer API used by the agent parser.
// Keep an unresolved port automatic so LocalWithActor can surface selector errors.
func ResolveProjectPort(repoDir string, explicitPort int, portFlagSet bool) int {
	port := deskclient.PortLookup(nil).ResolveAutoClientPort(repoDir, explicitPort, portFlagSet)
	if !deskclient.ValidPort(port) {
		return DefaultDeskPort
	}
	return port
}

func isValidPort(port int) bool {
	return deskclient.ValidPort(port)
}
