package workflow

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"vernier/internal/hook"
	"vernier/internal/security"
)

func IsBoundProjectWorktree(workDir string, hookUserHomeDir func() (string, error)) bool {
	dir := strings.TrimSpace(workDir)
	if dir == "" {
		return false
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	dir = filepath.Clean(abs)
	var homeDir string
	if h, err := hookUserHomeDir(); err == nil && h != "" {
		if hAbs, err := filepath.Abs(h); err == nil {
			homeDir = filepath.Clean(hAbs)
		}
	}
	for {
		if homeDir != "" && dir == homeDir {
			break
		}
		for _, marker := range []string{
			filepath.Join(dir, ".vrn"),
			filepath.Join(dir, ".agents", "hooks.json"),
			filepath.Join(dir, ".codex", "hooks.json"),
			filepath.Join(dir, "openspec", "architecture.yaml"),
		} {
			if _, err := os.Stat(marker); err == nil {
				return true
			}
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return false
}

func IsShellCommandReadOnlyForTaint(cmd, workDir string) bool {
	roDec := hook.EvaluatePreToolPolicy(hook.PolicyInput{
		Phase:   hook.PhaseReview,
		Command: cmd,
		WorkDir: workDir,
	})
	if !roDec.Allowed {
		return false
	}
	parsed, err := hook.TokenizeShell(cmd)
	if err != nil {
		return false
	}
	for _, sc := range parsed {
		unwrapped, err := hook.UnwrapCommand(sc)
		if err != nil {
			return false
		}
		for _, sub := range unwrapped {
			if len(sub.Args) == 0 {
				continue
			}
			base := filepath.Base(sub.Args[0])
			if base != "vrn-agent" && base != "vrn" {
				continue
			}
			rest := sub.Args[1:]
			if base == "vrn" && len(rest) > 0 && rest[0] == "agent" {
				rest = rest[1:]
			}
			// Skip leading flags (e.g. -port 8791) before subcommand.
			for len(rest) > 0 && strings.HasPrefix(rest[0], "-") {
				if (rest[0] == "-port" || rest[0] == "--port") && len(rest) >= 2 {
					rest = rest[2:]
					continue
				}
				rest = rest[1:]
			}
			if len(rest) == 0 {
				continue
			}
			if security.ClassifyAction(rest[0]) != security.ToolClassReadOnly {
				return false
			}
		}
	}
	return true
}

func GitCurrentBranch(ctx context.Context, dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("empty git workdir")
	}
	cmd := exec.CommandContext(ctx, "git", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "rev-parse", "--abbrev-ref", "HEAD")
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
	}
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func IsTargetMainBranch(branch string) bool {
	b := strings.TrimSpace(branch)
	return b == "main" || b == "master"
}

func ProtectedPrePushRemoteBranch(payload string) (string, bool) {
	for line := range strings.SplitSeq(payload, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		remoteRef := strings.TrimSpace(fields[2])
		if branch, ok := strings.CutPrefix(remoteRef, "refs/heads/"); ok && IsTargetMainBranch(branch) {
			return branch, true
		}
		if IsTargetMainBranch(remoteRef) {
			return remoteRef, true
		}
	}
	return "", false
}

func IsReadOnlyToolName(toolName string) bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "read", "read_file", "view_file", "view_file_outline", "view_code_item",
		"cat", "grep", "grep_search", "find", "find_by_name", "list_dir", "ls", "glob":
		return true
	default:
		return false
	}
}

func isSafeWorktreeBootstrap(workDir, command string) bool {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return false
	}
	parsed, err := hook.TokenizeShell(trimmed)
	if err != nil || len(parsed) == 0 {
		return false
	}
	isUnderWorktrees := func(raw string) bool {
		p := strings.TrimSpace(raw)
		if p == "" || strings.ContainsAny(p, "$`\x00") {
			return false
		}
		if !filepath.IsAbs(p) {
			if workDir == "" {
				return false
			}
			p = filepath.Join(workDir, p)
		}
		wtRoot := filepath.Clean(filepath.Join(workDir, ".worktrees"))
		clean := filepath.Clean(p)
		rel, err := filepath.Rel(wtRoot, clean)
		return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	// Pattern 1: single `git worktree add [-b <branch>|--detach] .worktrees/<name> [<ref>]`
	if len(parsed) == 1 && !parsed[0].HasSubshell && len(parsed[0].Redirections) == 0 && len(parsed[0].EnvAssigns) == 0 {
		args := parsed[0].Args
		if len(args) >= 4 && filepath.Base(args[0]) == "git" && args[1] == "worktree" && args[2] == "add" {
			var pos []string
			for i := 3; i < len(args); i++ {
				a := args[i]
				if a == "-b" || a == "-B" {
					i++
					if i >= len(args) {
						return false
					}
					continue
				}
				if a == "--detach" || a == "--track" || a == "--no-track" || a == "--lock" {
					continue
				}
				if strings.HasPrefix(a, "-") {
					return false
				}
				pos = append(pos, a)
			}
			if len(pos) >= 1 && len(pos) <= 2 && isUnderWorktrees(pos[0]) {
				return true
			}
		}
	}
	// Pattern 2: `cd .worktrees/<name> && vrn agent start ...`
	if len(parsed) == 2 && !parsed[0].HasSubshell && !parsed[1].HasSubshell &&
		len(parsed[0].Redirections) == 0 && len(parsed[1].Redirections) == 0 &&
		len(parsed[0].EnvAssigns) == 0 && len(parsed[1].EnvAssigns) == 0 {
		if target, ok := extractCdTargetArg(parsed[0].Args); ok && isUnderWorktrees(target) {
			a := parsed[1].Args
			if len(a) >= 3 && filepath.Base(a[0]) == "vrn" && a[1] == "agent" && a[2] == "start" {
				return true
			}
			if len(a) >= 2 && filepath.Base(a[0]) == "vrn-agent" && a[1] == "start" {
				return true
			}
		}
	}
	return false
}

func IsUnboundMainReadOnly(ev hook.HookEvent, workDir string) (bool, string) {
	if strings.TrimSpace(ev.Command) != "" {
		if len(ev.FilePaths) == 0 && isSafeWorktreeBootstrap(workDir, ev.Command) {
			return true, ""
		}
		roDec := hook.EvaluatePreToolPolicy(hook.PolicyInput{
			Phase:   hook.PhaseReview,
			Command: ev.Command,
			WorkDir: workDir,
		})
		if !roDec.Allowed {
			return false, strings.TrimSpace(roDec.Reason)
		}
	}
	if len(ev.FilePaths) > 0 && !IsReadOnlyToolName(ev.ToolName) {
		return false, "write tool on protected branch"
	}
	return true, ""
}

func RunGitCommandOutput(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmdArgs := append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", cmdArgs...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
	}
	return cmd.Output()
}

func ResolveHookEventFilePaths(workDir string, paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	out := make([]string, 0, len(paths))
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if !filepath.IsAbs(p) && workDir != "" {
			p = filepath.Join(workDir, p)
		}
		out = append(out, NormalizeHookHintPath(p))
	}
	return out
}

func CollectHookHintDirs(workDir string, resolvedFiles, cdDirs []string) []string {
	baseNorm := NormalizeHookHintPath(workDir)
	seen := make(map[string]struct{})
	if baseNorm != "" {
		seen[baseNorm] = struct{}{}
	}
	var out []string
	add := func(dir string) {
		norm := NormalizeHookHintPath(dir)
		if norm == "" {
			return
		}
		if _, dup := seen[norm]; dup {
			return
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	for _, fp := range resolvedFiles {
		if info, err := os.Stat(fp); err == nil && info.IsDir() {
			add(fp)
		} else {
			add(filepath.Dir(fp))
		}
	}
	if len(cdDirs) > 0 {
		add(cdDirs[0])
	}
	return out
}

func HookEventContainedInRoot(root string, resolvedFiles []string, hasCmd bool, cdDirs []string, hasCd bool) bool {
	if root == "" {
		return false
	}
	for _, fp := range resolvedFiles {
		if !SameOrChildPath(root, fp) {
			return false
		}
	}
	if hasCmd {
		if !hasCd || len(cdDirs) == 0 {
			return false
		}
		for _, dir := range cdDirs {
			if !SameOrChildPath(root, dir) {
				return false
			}
		}
	}
	return true
}

func extractCdTargetArg(args []string) (string, bool) {
	i := 0
	if i < len(args) && args[i] == "builtin" {
		i++
	}
	if i >= len(args) {
		return "", false
	}
	prog := filepath.Base(args[i])
	if prog != "cd" && prog != "pushd" {
		return "", false
	}
	i++
	var pos []string
	endOpts := false
	for ; i < len(args); i++ {
		a := args[i]
		if !endOpts && a == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(a, "-") && len(a) > 1 {
			switch a {
			case "-L", "-P", "-e", "-@":
				continue
			default:
				return "", false
			}
		}
		pos = append(pos, a)
	}
	if len(pos) != 1 {
		return "", false
	}
	target := strings.TrimSpace(pos[0])
	if target == "" || target == "-" || strings.HasPrefix(target, "~") || strings.ContainsAny(target, "$`\x00") {
		return "", false
	}
	return target, true
}

func ExtractHookCdDirs(workDir, command string) ([]string, bool) {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return nil, false
	}
	parsed, err := hook.TokenizeShell(trimmed)
	if err != nil || len(parsed) == 0 {
		return nil, false
	}
	first := parsed[0]
	if first.HasSubshell || len(first.Redirections) > 0 {
		return nil, false
	}
	target, ok := extractCdTargetArg(first.Args)
	if !ok {
		return nil, false
	}
	if first.Raw == "" || !strings.HasPrefix(trimmed, first.Raw) {
		return nil, false
	}
	if rest := strings.TrimSpace(strings.TrimPrefix(trimmed, first.Raw)); rest != "" {
		if strings.HasPrefix(rest, "|") || (strings.HasPrefix(rest, "&") && !strings.HasPrefix(rest, "&&")) {
			return nil, false
		}
	}
	curDir := target
	if !filepath.IsAbs(curDir) {
		if workDir == "" {
			return nil, false
		}
		curDir = filepath.Join(workDir, curDir)
	}
	curDir = NormalizeHookHintPath(curDir)
	if curDir == "" {
		return nil, false
	}
	dirs := []string{curDir}

	for _, sc := range parsed[1:] {
		unwrapped, err := hook.UnwrapCommand(sc)
		if err != nil {
			return nil, false
		}
		for _, sub := range unwrapped {
			if len(sub.Args) == 0 {
				continue
			}
			args := sub.Args
			if args[0] == "builtin" && len(args) > 1 {
				args = args[1:]
			}
			prog := filepath.Base(args[0])
			switch prog {
			case "popd":
				return nil, false
			case "cd", "pushd":
				nextTarget, ok := extractCdTargetArg(args)
				if !ok {
					return nil, false
				}
				nextDir := nextTarget
				if !filepath.IsAbs(nextDir) {
					nextDir = filepath.Join(curDir, nextDir)
				}
				curDir = NormalizeHookHintPath(nextDir)
				if curDir == "" {
					return nil, false
				}
				dirs = append(dirs, curDir)
			}
		}
	}
	return dirs, true
}

func trimLeadingDotSlash(p string) string {
	for strings.HasPrefix(p, "./") && len(p) > 2 {
		p = p[2:]
	}
	return p
}

func PrepareCheckWritePathsForBoundRoot(workDir, boundRoot string, paths []string) []string {
	out := make([]string, len(paths))
	base := strings.TrimRight(workDir, string(filepath.Separator))
	cleanRoot := strings.TrimRight(boundRoot, string(filepath.Separator))
	rootSlash := filepath.ToSlash(cleanRoot)
	for i, raw := range paths {
		p := raw
		if !filepath.IsAbs(p) {
			p = trimLeadingDotSlash(p)
			if base != "" {
				p = base + string(filepath.Separator) + p
			}
		}
		if cleanRoot != "" && filepath.IsAbs(p) {
			pSlash := filepath.ToSlash(p)
			if rel, ok := strings.CutPrefix(pSlash, rootSlash+"/"); ok {
				p = cleanRoot + string(filepath.Separator) + filepath.FromSlash(trimLeadingDotSlash(rel))
			} else if rewritten, ok := rebasePrefixToBoundRoot(p, cleanRoot); ok {
				if rel, ok := strings.CutPrefix(filepath.ToSlash(rewritten), rootSlash+"/"); ok {
					p = cleanRoot + string(filepath.Separator) + filepath.FromSlash(trimLeadingDotSlash(rel))
				} else {
					p = rewritten
				}
			}
		}
		out[i] = p
	}
	return out
}

func rebasePrefixToBoundRoot(absPath, boundRoot string) (string, bool) {
	normRoot := NormalizeHookHintPath(boundRoot)
	if normRoot == "" {
		return "", false
	}
	cur := absPath
	var tail []string
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil && filepath.Clean(resolved) == normRoot {
			if len(tail) == 0 {
				return boundRoot, true
			}
			parts := make([]string, len(tail))
			for i := range tail {
				parts[i] = tail[len(tail)-1-i]
			}
			return strings.TrimRight(boundRoot, string(filepath.Separator)) + string(filepath.Separator) + strings.Join(parts, string(filepath.Separator)), true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func NormalizeHookHintPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	cur := filepath.Clean(p)
	var tail []string
	for {
		if _, err := os.Stat(cur); err == nil {
			if resolved, err := filepath.EvalSymlinks(cur); err == nil {
				cur = filepath.Clean(resolved)
			}
			for i := len(tail) - 1; i >= 0; i-- {
				cur = filepath.Join(cur, tail[i])
			}
			return filepath.Clean(cur)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(p)
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func SameOrChildPath(base, candidate string) bool {
	if base == "" || candidate == "" {
		return false
	}
	b := NormalizeHookHintPath(base)
	c := NormalizeHookHintPath(candidate)
	if b == c {
		return true
	}
	return strings.HasPrefix(c, b+string(filepath.Separator))
}
