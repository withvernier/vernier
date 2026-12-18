package agentcli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	defaultDeskPort    = 8791
	projectPortRelPath = ".vernier/port"
	shadowBeginMarker  = "# >>> vernier shadow >>>"
	shadowEndMarker    = "# <<< vernier shadow <<<"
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
	b.WriteString(shadowBeginMarker)
	b.WriteByte('\n')
	for _, entry := range shadowExcludeEntries {
		b.WriteString(entry)
		b.WriteByte('\n')
	}
	b.WriteString(shadowEndMarker)
	return b.String()
}

func planInitIgnoreAction(ctx context.Context, root string, opts InitOptions) (initAction, error) {
	if opts.Shadow {
		excludeAbs, err := resolveShadowGitExcludePath(ctx, root)
		if err != nil {
			return initAction{}, err
		}
		return planOrMergeShadowExclude(excludeAbs, ".git/info/exclude", opts.DryRun)
	}
	if opts.LocalOnly {
		excludeAbs, err := resolveGitExcludePath(ctx, root)
		if err != nil {
			return initAction{}, err
		}
		lines := []string{".ctx/", ".vrn-agent/", ".agents/hooks.json", ".codex/hooks.json"}
		return planOrMergeIgnoreAbs(excludeAbs, ".git/info/exclude", lines, opts.DryRun)
	}
	full, err := ensureSafePath(root, ".gitignore")
	if err != nil {
		return initAction{}, err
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
	return ensureSafePath(filepath.Clean(commonDir), "info/exclude")
}

func planOrMergeShadowExclude(fullPath, displayPath string, dryRun bool) (initAction, error) {
	info, err := os.Lstat(fullPath)
	existed := true
	var existing []byte
	if errors.Is(err, os.ErrNotExist) {
		existed = false
	} else if err != nil {
		return initAction{}, err
	} else if !info.Mode().IsRegular() {
		return initAction{Path: displayPath, Action: "skip_conflict", Reason: "путь занят не обычным файлом"}, nil
	} else {
		existing, err = os.ReadFile(fullPath)
		if err != nil {
			return initAction{}, err
		}
	}

	block := shadowExcludeBlock()
	var updated string
	if !existed {
		updated = block + "\n"
	} else {
		origText := string(existing)
		beginIdx := strings.Index(origText, shadowBeginMarker)
		endIdx := -1
		if beginIdx >= 0 {
			if relEnd := strings.Index(origText[beginIdx:], shadowEndMarker); relEnd >= 0 {
				endIdx = beginIdx + relEnd + len(shadowEndMarker)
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
			return initAction{Path: displayPath, Action: "unchanged"}, nil
		}
	}

	action := "merge"
	if !existed {
		action = "create"
	}
	if !dryRun {
		if err := atomicWriteFile(fullPath, []byte(updated), 0o644); err != nil {
			return initAction{}, err
		}
	}
	return initAction{Path: displayPath, Action: action}, nil
}

func planOrWriteProjectPort(root string, port int, dryRun bool) (initAction, error) {
	if !isValidPort(port) {
		return initAction{}, errors.New("порт должен быть в диапазоне 1..65535")
	}
	full, err := ensureSafePath(root, projectPortRelPath)
	if err != nil {
		return initAction{}, err
	}
	want := fmt.Sprintf("%d\n", port)
	info, err := os.Lstat(full)
	existed := true
	if errors.Is(err, os.ErrNotExist) {
		existed = false
	} else if err != nil {
		return initAction{}, err
	} else if !info.Mode().IsRegular() {
		return initAction{Path: projectPortRelPath, Action: "skip_conflict", Reason: "путь занят не обычным файлом"}, nil
	} else {
		existing, readErr := os.ReadFile(full)
		if readErr != nil {
			return initAction{}, readErr
		}
		if string(existing) == want {
			return initAction{Path: projectPortRelPath, Action: "unchanged"}, nil
		}
	}

	action := "update"
	if !existed {
		action = "create"
	}
	if !dryRun {
		if err := atomicWriteFile(full, []byte(want), 0o644); err != nil {
			return initAction{}, err
		}
	}
	return initAction{Path: projectPortRelPath, Action: action}, nil
}

// ResolveProjectPort resolves the vrn-desk port using the priority:
// 1. Explicit CLI flag (-port/--port when portFlagSet is true),
// 2. VRN_PORT environment variable,
// 3. .vernier/port walking up from repoDir to git root / filesystem root,
// 4. Default port 8791.
func ResolveProjectPort(repoDir string, explicitPort int, portFlagSet bool) int {
	if portFlagSet && isValidPort(explicitPort) {
		return explicitPort
	}
	if raw := strings.TrimSpace(os.Getenv("VRN_PORT")); raw != "" {
		if p, ok := parseValidPort(raw); ok {
			return p
		}
	}
	if p, ok := resolveProjectPortFromDisk(repoDir); ok {
		return p
	}
	return defaultDeskPort
}

func resolveProjectPortFromDisk(startDir string) (int, bool) {
	dir := strings.TrimSpace(startDir)
	if dir == "" {
		dir = "."
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return 0, false
	}
	cur := filepath.Clean(absDir)
	for {
		if p, ok := readProjectPortFile(filepath.Join(cur, ".vernier", "port")); ok {
			return p, true
		}
		gitEntry := filepath.Join(cur, ".git")
		if info, statErr := os.Stat(gitEntry); statErr == nil {
			if info.IsDir() {
				return 0, false
			}
			if mainRoot := resolveWorktreeMainRoot(cur); mainRoot != "" {
				if p, ok := readProjectPortFile(filepath.Join(mainRoot, ".vernier", "port")); ok {
					return p, true
				}
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return 0, false
		}
		cur = parent
	}
}

func resolveWorktreeMainRoot(worktreeDir string) string {
	f, err := os.Open(filepath.Join(worktreeDir, ".git"))
	if err != nil {
		return ""
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 4096))
	if err != nil {
		return ""
	}
	var gitDir string
	for line := range strings.SplitSeq(string(raw), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "gitdir:"); ok {
			gitDir = strings.TrimSpace(rest)
			break
		}
	}
	if gitDir == "" {
		return ""
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(worktreeDir, gitDir)
	}
	gitDir = filepath.Clean(gitDir)

	commonDir := gitDir
	if rawCommon, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
		rel := strings.TrimSpace(string(rawCommon))
		if rel != "" {
			if filepath.IsAbs(rel) {
				commonDir = filepath.Clean(rel)
			} else {
				commonDir = filepath.Clean(filepath.Join(gitDir, rel))
			}
		}
	}
	if filepath.Base(commonDir) == ".git" {
		return filepath.Dir(commonDir)
	}
	return ""
}

func readProjectPortFile(path string) (int, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > 64 {
		return 0, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	return parseValidPort(string(raw))
}

func parseValidPort(raw string) (int, bool) {
	p, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || !isValidPort(p) {
		return 0, false
	}
	return p, true
}

func isValidPort(port int) bool {
	return port >= 1 && port <= 65535
}
