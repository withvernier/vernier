package workflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"vernier/internal/agentcli/deskclient"
)

func InspectCheckout(ctx context.Context, expectedRoot, cwd string) (object, error) {
	info, _, err := InspectCheckoutChanges(ctx, expectedRoot, cwd)
	return info, err
}

// InspectLocalCheckout inspects the Git worktree containing cwd without querying a server repo path.
func InspectLocalCheckout(ctx context.Context, cwd string) (object, error) {
	info, _, err := InspectLocalCheckoutChanges(ctx, cwd)
	return info, err
}

// InspectLocalCheckoutChanges inspects the local Git worktree containing cwd and returns
// checkout metadata and sorted changed paths without touching any server-side path.
func InspectLocalCheckoutChanges(ctx context.Context, cwd string) (object, []string, error) {
	return inspectCheckoutChangesInternal(ctx, "", cwd, false)
}

func InspectCheckoutChanges(ctx context.Context, expectedRoot, cwd string) (object, []string, error) {
	return inspectCheckoutChangesInternal(ctx, expectedRoot, cwd, true)
}

func inspectCheckoutChangesInternal(ctx context.Context, expectedRoot, cwd string, verifyExpected bool) (object, []string, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	git := func(dir string, args ...string) (string, error) {
		if dir == "" {
			return "", errors.New("не задан каталог Git")
		}
		opts := []string{"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}
		cmd := exec.CommandContext(ctx, "git", append(opts, args...)...)
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"), "LC_ALL=C",
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
			"GIT_ALLOW_PROTOCOL=", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_OPTIONAL_LOCKS=0",
		}
		cmd.WaitDelay = 250 * time.Millisecond
		out, err := cmd.Output()
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err != nil {
			return "", fmt.Errorf("не удалось проверить рабочий каталог Git: %w", err)
		}
		return string(out), nil
	}
	resolve := func(dir, flag string) (string, error) {
		path, err := git(dir, "rev-parse", "--path-format=absolute", flag)
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(strings.TrimSuffix(path, "\n"))
	}

	// Linked worktrees share the common directory but have independent indexes.
	actual, err := resolve(cwd, "--git-common-dir")
	if err != nil {
		return nil, nil, err
	}
	if verifyExpected {
		expected, err := resolve(expectedRoot, "--git-common-dir")
		if err != nil {
			return nil, nil, err
		}
		if actual != expected {
			return nil, nil, errors.New("текущий каталог относится к другому репозиторию Git")
		}
	}
	root, err := resolve(cwd, "--show-toplevel")
	if err != nil {
		return nil, nil, err
	}
	// Status can run local clean filters. Disable them and avoid entering submodules.
	keys, err := git(root, "config", "--name-only", "--null", "--list")
	if err != nil {
		return nil, nil, err
	}
	var args []string
	for key := range strings.SplitSeq(keys, "\x00") {
		if strings.HasPrefix(key, "filter.") && (strings.HasSuffix(key, ".clean") || strings.HasSuffix(key, ".process")) {
			args = append(args, "-c", key+"=")
		}
	}
	args = append(args, "status", "--porcelain=v2", "--branch", "-z", "--no-ahead-behind",
		"--no-renames", "--untracked-files=normal", "--ignore-submodules=dirty")
	status, err := git(root, args...)
	if err != nil {
		return nil, nil, err
	}
	var branch, head string
	var dirty, staged bool
	changed := []string{}
	for record := range strings.SplitSeq(status, "\x00") {
		switch {
		case strings.HasPrefix(record, "# branch.head "):
			branch = strings.TrimPrefix(record, "# branch.head ")
		case strings.HasPrefix(record, "# branch.oid "):
			head = strings.TrimPrefix(record, "# branch.oid ")
		case strings.HasPrefix(record, "1 "):
			dirty = true
			staged = staged || record[2] != '.'
			if fields := strings.SplitN(record, " ", 9); len(fields) == 9 && fields[8] != "" {
				changed = append(changed, fields[8])
			}
		case strings.HasPrefix(record, "u "):
			dirty = true
			if fields := strings.SplitN(record, " ", 11); len(fields) == 11 && fields[10] != "" {
				changed = append(changed, fields[10])
			}
		case strings.HasPrefix(record, "? "):
			dirty = true
			if name := strings.TrimPrefix(record, "? "); name != "" {
				changed = append(changed, name)
			}
		}
	}
	if branch == "" || head == "" {
		return nil, nil, errors.New("не удалось определить ветку и HEAD")
	}
	if branch == "(detached)" {
		branch = ""
	}
	if head == "(initial)" {
		head = ""
	}
	slices.Sort(changed)
	changed = slices.Compact(changed)
	return object{"root": root, "branch": branch, "head": head, "dirty": dirty, "staged": staged}, changed, nil
}

type object = deskclient.Object
