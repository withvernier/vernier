package hook

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

type wrapperDirChange struct {
	dir    string
	chroot bool
}

type scopedCommand struct {
	cmd         ShellCommand
	scopePath   []int
	wrapperDirs []wrapperDirChange
	isDirInit   bool
}

type shellScopeBuilder struct {
	alloc func() int
	stack []int
	paths [][]int
}

func newScopeIDAlloc() func() int {
	next := 0
	return func() int { next++; return next }
}

func (b *shellScopeBuilder) enter()  { b.stack = append(b.stack, b.alloc()) }
func (b *shellScopeBuilder) record() { b.paths = append(b.paths, cloneScopePath(b.stack)) }
func (b *shellScopeBuilder) exit() {
	if len(b.stack) > 0 {
		b.stack = b.stack[:len(b.stack)-1]
	}
}

// swapTail rotates the trailing (firstCount + secondCount) recorded scopes so
// secondCount entries precede firstCount entries, matching attach().
func (b *shellScopeBuilder) swapTail(firstCount, secondCount int) {
	total := firstCount + secondCount
	if firstCount <= 0 || secondCount <= 0 || total > len(b.paths) {
		return
	}
	tail := b.paths[len(b.paths)-total:]
	reordered := make([][]int, total)
	copy(reordered, tail[firstCount:])
	copy(reordered[secondCount:], tail[:firstCount])
	copy(tail, reordered)
}

func cloneWrapperDirs(dirs []wrapperDirChange) []wrapperDirChange {
	if len(dirs) == 0 {
		return nil
	}
	return append([]wrapperDirChange(nil), dirs...)
}

func cloneScopePath(sp []int) []int {
	if len(sp) == 0 {
		return nil
	}
	return append([]int(nil), sp...)
}

func appendScopeID(base []int, id int) []int {
	return append(append(make([]int, 0, len(base)+1), base...), id)
}

func prefixScopePath(prefix, inner []int) []int {
	if len(prefix) == 0 {
		return cloneScopePath(inner)
	}
	return append(append(make([]int, 0, len(prefix)+len(inner)), prefix...), inner...)
}

func cloneScopedCommand(sc scopedCommand) scopedCommand {
	return scopedCommand{cmd: cloneShellCommand(sc.cmd), scopePath: cloneScopePath(sc.scopePath), wrapperDirs: cloneWrapperDirs(sc.wrapperDirs), isDirInit: sc.isDirInit}
}

func tokenizeShellScoped(raw string, depth int, alloc func() int) ([]scopedCommand, error) {
	if depth > maxShellDepth {
		return nil, depthErr()
	}
	if strings.ContainsRune(raw, 0) {
		return nil, errors.New("shell command contains NUL byte")
	}
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("empty shell command")
	}
	if danglingLineContinuation(raw) {
		return nil, errors.New("trailing backslash")
	}
	file, err := syntax.NewParser().Parse(strings.NewReader(raw), "")
	if err != nil {
		return nil, err
	}
	if file == nil || len(file.Stmts) == 0 {
		return nil, errors.New("empty shell command")
	}
	if err := checkUnterminatedHeredocs(file, raw); err != nil {
		return nil, err
	}
	if alloc == nil {
		alloc = newScopeIDAlloc()
	}
	builder := &shellScopeBuilder{alloc: alloc}
	cmds, err := (&shConv{src: raw, scope: builder}).stmtsInSameScope(file.Stmts, depth)
	if err != nil || len(cmds) == 0 {
		if err != nil {
			return nil, err
		}
		return nil, errors.New("empty shell command")
	}
	if len(cmds) != len(builder.paths) {
		return nil, fmt.Errorf("internal shell scope mismatch (%d != %d)", len(cmds), len(builder.paths))
	}
	out := make([]scopedCommand, len(cmds))
	for i := range cmds {
		out[i] = scopedCommand{cmd: cmds[i], scopePath: builder.paths[i]}
	}
	return out, nil
}

type dirStackEntry struct {
	dir, rawDir     string
	unknown, chroot bool
}

type shellDirState struct {
	boundRoot, effectiveDir, rawDir string
	stack                           []dirStackEntry
	unknown, chroot                 bool
}

func newShellDirState(workDir, boundRoot string) shellDirState {
	wd, br := strings.TrimSpace(workDir), strings.TrimSpace(boundRoot)
	if br == "" {
		br = wd
	} else if wd == "" {
		wd = br
	}
	if br != "" {
		br, wd = filepath.Clean(br), filepath.Clean(wd)
	}
	rawDir := ""
	if wd != "" {
		rawDir = filepath.ToSlash(wd)
	}
	return shellDirState{boundRoot: br, effectiveDir: wd, rawDir: rawDir}
}

func (s shellDirState) clone() shellDirState {
	c := s
	if len(s.stack) > 0 {
		c.stack = append([]dirStackEntry(nil), s.stack...)
	}
	return c
}

func (s *shellDirState) checkDir() string {
	if s.rawDir != "" {
		return s.rawDir
	}
	return filepath.ToSlash(s.effectiveDir)
}

func (s *shellDirState) applyDirChange(args []string) {
	base := path.Base(args[0])
	if base == "popd" {
		if len(args) > 1 || len(s.stack) == 0 {
			s.unknown = true
			return
		}
		top := s.stack[len(s.stack)-1]
		s.stack = s.stack[:len(s.stack)-1]
		s.effectiveDir, s.rawDir, s.unknown, s.chroot = top.dir, top.rawDir, top.unknown, top.chroot
		return
	}
	if base == "pushd" {
		s.stack = append(s.stack, dirStackEntry{dir: s.effectiveDir, rawDir: s.rawDir, unknown: s.unknown, chroot: s.chroot})
	}
	var pos []string
	endOpts := false
	for _, a := range args[1:] {
		if !endOpts && a == "--" {
			endOpts = true
		} else if !endOpts && len(a) > 1 && (a[0] == '-' || a[0] == '+') {
			if a != "-L" && a != "-P" && a != "-e" && a != "-@" {
				s.unknown = true
				return
			}
		} else {
			pos = append(pos, a)
		}
	}
	if len(pos) != 1 || pos[0] == "-" {
		s.unknown = true
		return
	}
	s.cdTo(pos[0])
}

func (s *shellDirState) cdTo(target string) {
	norm := NormalizeTokenPath(strings.TrimSpace(target))
	s.rawDir = advanceRawDir(s.rawDir, norm, s.chroot)
	if norm == "" || norm == "~" || strings.HasPrefix(norm, "~/") || strings.ContainsAny(norm, "$`\x00") {
		s.unknown = true
		return
	}
	if strings.HasPrefix(norm, "/") {
		s.effectiveDir, s.unknown = filepath.Clean(norm), false
		return
	}
	if s.unknown {
		return
	}
	if s.boundRoot != "" {
		s.effectiveDir = filepath.Clean(filepath.Join(s.effectiveDir, filepath.FromSlash(norm)))
		return
	}
	if joined := path.Clean(path.Join(s.effectiveDir, norm)); joined != "." {
		s.effectiveDir = joined
	} else {
		s.effectiveDir = ""
	}
}

func (s *shellDirState) applyWrapperDirs(dirs []wrapperDirChange) {
	for _, wd := range dirs {
		s.cdTo(wd.dir)
		if wd.chroot {
			s.chroot = true
		}
	}
}

func advanceRawDir(curRaw, norm string, isChroot bool) string {
	if norm == "" || strings.ContainsAny(norm, "$`\x00") {
		return ""
	}
	if norm == "~" || strings.HasPrefix(norm, "~/") {
		return norm
	}
	if strings.HasPrefix(norm, "/") {
		if isChroot && curRaw != "" {
			return path.Join(curRaw, strings.TrimPrefix(norm, "/"))
		}
		return path.Clean(norm)
	}
	if curRaw == "" {
		if norm == "." {
			return ""
		}
		return norm
	}
	if curRaw == "~" || strings.HasPrefix(curRaw, "~/") {
		joined := path.Clean(path.Join(strings.TrimPrefix(strings.TrimPrefix(curRaw, "~"), "/"), norm))
		if joined == "." {
			return "~/"
		}
		if joined == ".." || strings.HasPrefix(joined, "../") {
			return ""
		}
		return "~/" + joined
	}
	if joined := path.Clean(path.Join(curRaw, norm)); joined != "." {
		return joined
	}
	return ""
}

type dirScopeFrame struct {
	id    int
	state shellDirState
}

type dirScopeTracker struct {
	frames []dirScopeFrame
}

func newDirScopeTracker(workDir, boundRoot string) *dirScopeTracker {
	return &dirScopeTracker{frames: []dirScopeFrame{{id: 0, state: newShellDirState(workDir, boundRoot)}}}
}

func (t *dirScopeTracker) syncScope(scopePath []int) {
	common := 0
	for common < len(scopePath) && common+1 < len(t.frames) && t.frames[common+1].id == scopePath[common] {
		common++
	}
	t.frames = t.frames[:common+1]
	for i := common; i < len(scopePath); i++ {
		t.frames = append(t.frames, dirScopeFrame{id: scopePath[i], state: t.frames[len(t.frames)-1].state.clone()})
	}
}

func (t *dirScopeTracker) current() *shellDirState { return &t.frames[len(t.frames)-1].state }

func isDirChangeCommand(cmd ShellCommand) bool {
	if len(cmd.Args) == 0 {
		return false
	}
	base := path.Base(cmd.Args[0])
	return base == "cd" || base == "pushd" || base == "popd"
}

func joinDirPath(dir string, isChroot bool, rawTarget string) string {
	normDir := strings.ReplaceAll(strings.TrimSpace(dir), "\\", "/")
	normTarget := strings.ReplaceAll(strings.TrimSpace(rawTarget), "\\", "/")
	if normTarget == "" {
		return ""
	}
	if normDir == "" || normTarget == "~" || strings.HasPrefix(normTarget, "~/") {
		return normTarget
	}
	if strings.HasPrefix(normTarget, "/") {
		if !isChroot {
			return normTarget
		}
		return path.Join(normDir, strings.TrimPrefix(normTarget, "/"))
	}
	return path.Join(normDir, normTarget)
}

func checkCommandSecretsWithDir(cmd ShellCommand, dir string, isChroot bool) (SecretMatch, bool) {
	if m, matched := CheckSensitivePath(dir); matched {
		return m, true
	}
	for _, assign := range cmd.EnvAssigns {
		if _, val, ok := strings.Cut(assign, "="); ok {
			if m, matched := checkTokenSecretsWithDir(val, dir, isChroot); matched {
				return m, true
			}
		}
	}
	if m, matched := checkTokensSecretsWithDir(cmd.Args, dir, isChroot); matched {
		return m, true
	}
	for _, redir := range cmd.Redirections {
		if redir.Op == "<<" || redir.Op == "<<-" || redir.Op == "<<<" {
			continue
		}
		if m, matched := checkTokensSecretsWithDir([]string{redir.Target, redir.Raw}, dir, isChroot); matched {
			return m, true
		}
	}
	return checkInlineScriptSecretsWithDir(cmd.Args, dir, isChroot)
}

func checkTokenSecretsWithDir(token, dir string, isChroot bool) (SecretMatch, bool) {
	for _, cand := range extractPathCandidates(token) {
		if m, matched := CheckSensitivePath(joinDirPath(dir, isChroot, cand)); matched {
			return m, true
		}
	}
	return SecretMatch{}, false
}

func checkTokensSecretsWithDir(tokens []string, dir string, isChroot bool) (SecretMatch, bool) {
	for _, tok := range tokens {
		if m, matched := checkTokenSecretsWithDir(tok, dir, isChroot); matched {
			return m, true
		}
	}
	return SecretMatch{}, false
}

func checkInlineTokensSecretsWithDir(bodies []string, dir string, isChroot bool) (SecretMatch, bool) {
	for _, body := range bodies {
		for _, frag := range splitInlineScriptTokens(body) {
			if m, matched := checkTokenSecretsWithDir(strings.TrimLeft(frag, "><=@"), dir, isChroot); matched {
				return m, true
			}
		}
	}
	return SecretMatch{}, false
}

func checkInlineScriptSecretsWithDir(args []string, dir string, isChroot bool) (SecretMatch, bool) {
	if len(args) <= 1 {
		return SecretMatch{}, false
	}
	base := path.Base(args[0])
	if interpreterCommands[base] {
		return checkInlineTokensSecretsWithDir(args[1:], dir, isChroot)
	}
	if base != "sed" {
		return SecretMatch{}, false
	}
	parsed := parseSedArgs(args[1:])
	if m, matched := checkTokensSecretsWithDir(parsed.scriptFiles, dir, isChroot); matched {
		return m, true
	}
	for _, sc := range parsed.scripts {
		info := inspectSedScript(sc)
		if m, matched := checkTokensSecretsWithDir(append(append([]string(nil), info.readTargets...), info.writeTargets...), dir, isChroot); matched {
			return m, true
		}
		if m, matched := checkInlineTokensSecretsWithDir(info.execBodies, dir, isChroot); matched {
			return m, true
		}
	}
	return SecretMatch{}, false
}

func checkCommandHarnessPerimeterWithDir(cmd ShellCommand, dir string, isChroot bool) (string, bool) {
	for _, r := range cmd.Redirections {
		if r.Writes {
			if reason, blocked := checkDirPerimeterPaths(dir, isChroot, r.Target, r.Raw); blocked {
				return reason, true
			}
		}
	}
	if len(cmd.Args) == 0 || isCtxAgentCommand(cmd.Args) || simpleReadOnlyCommands[path.Base(cmd.Args[0])] {
		return "", false
	}
	if dir != "" {
		if reason, blocked := CheckHarnessPerimeterPath(dir); blocked {
			return reason, true
		}
	}
	base, rest := path.Base(cmd.Args[0]), cmd.Args[1:]
	if base == "git" {
		return checkGitHarnessPerimeterWithDir(rest, dir, isChroot)
	}
	if reason, blocked := checkFileCopyPerimeterWithDir(base, rest, dir, isChroot); blocked {
		return reason, true
	}
	if base == "sed" {
		if reason, blocked := checkSedHarnessPerimeterWithDir(rest, dir, isChroot); blocked {
			return reason, true
		}
	}
	return checkArgsHarnessPerimeterWithDir(base, rest, dir, isChroot)
}

func checkDirPerimeterPaths(dir string, isChroot bool, targets ...string) (string, bool) {
	for _, raw := range targets {
		if raw != "" {
			if reason, blocked := CheckHarnessPerimeterPath(joinDirPath(dir, isChroot, raw)); blocked {
				return reason, true
			}
		}
	}
	return "", false
}

func checkArgPerimeterCandidatesWithDir(arg, dir string, isChroot bool) (string, bool) {
	for _, cand := range extractPerimeterCandidates(arg) {
		if reason, blocked := CheckHarnessPerimeterPath(joinDirPath(dir, isChroot, cand)); blocked {
			return reason, true
		}
	}
	return "", false
}

func checkArgsHarnessPerimeterWithDir(base string, args []string, dir string, isChroot bool) (string, bool) {
	for _, arg := range args {
		if reason, blocked := checkArgPerimeterCandidatesWithDir(arg, dir, isChroot); blocked {
			return reason, true
		}
		if interpreterCommands[base] || isShellBinary(base) {
			for _, frag := range splitInlineScriptTokens(arg) {
				if reason, blocked := checkArgPerimeterCandidatesWithDir(frag, dir, isChroot); blocked {
					return reason, true
				}
			}
		}
	}
	return "", false
}

func checkGitHarnessPerimeterWithDir(args []string, dir string, isChroot bool) (string, bool) {
	gitDir, i := dir, 0
	for i < len(args) && strings.HasPrefix(args[i], "-") && args[i] != "-" {
		a := args[i]
		if a == "-C" && i+1 < len(args) {
			gitDir = joinDirPath(gitDir, isChroot, args[i+1])
			if reason, blocked := CheckHarnessPerimeterPath(gitDir); blocked {
				return reason, true
			}
			i += 2
		} else if (a == "--git-dir" || a == "--work-tree" || a == "--namespace") && i+1 < len(args) {
			if reason, blocked := checkDirPerimeterPaths(gitDir, isChroot, args[i+1]); blocked {
				return reason, true
			}
			i += 2
		} else if (a == "-c" || a == "--config-env") && i+1 < len(args) {
			i += 2
		} else {
			i++
		}
	}
	if i >= len(args) {
		return "", false
	}
	sub, subArgs := args[i], args[i+1:]
	if reason, blocked := checkGitOutputPerimeterWithDir(subArgs, gitDir, isChroot); blocked {
		return reason, true
	}
	switch sub {
	case "config", "rm", "mv", "restore", "checkout", "add", "reset", "clean", "apply", "am", "stash":
		for _, a := range subArgs {
			if reason, blocked := checkArgPerimeterCandidatesWithDir(a, gitDir, isChroot); blocked {
				return reason, true
			}
		}
		if sub == "mv" {
			if pos := extractPositionalArgs(subArgs, nil); len(pos) >= 2 {
				dst := joinDirPath(gitDir, isChroot, pos[len(pos)-1])
				for _, src := range pos[:len(pos)-1] {
					if reason, blocked := checkJoinedDestinationPerimeter(src, dst); blocked {
						return reason, true
					}
				}
			}
		}
	}
	return "", false
}

func checkGitOutputPerimeterWithDir(subArgs []string, dir string, isChroot bool) (string, bool) {
	for j := 0; j < len(subArgs) && subArgs[j] != "--"; j++ {
		a := subArgs[j]
		var target string
		if (a == "--output" || a == "-o") && j+1 < len(subArgs) {
			target, j = subArgs[j+1], j+1
		} else if v, ok := strings.CutPrefix(a, "--output="); ok {
			target = v
		} else if strings.HasPrefix(a, "-o") && len(a) > 2 {
			target = a[2:]
		}
		if reason, blocked := checkDirPerimeterPaths(dir, isChroot, target); blocked {
			return reason, true
		}
	}
	return "", false
}

func checkFileCopyPerimeterWithDir(base string, args []string, dir string, isChroot bool) (string, bool) {
	valueFlags := map[string]bool{"-S": true, "--suffix": true, "--backup": true}
	if base == "cp" || base == "install" {
		valueFlags["-m"], valueFlags["--mode"], valueFlags["-o"], valueFlags["--owner"], valueFlags["-g"], valueFlags["--group"] = true, true, true, true, true, true
	} else if base != "mv" && base != "ln" {
		return "", false
	}
	pos, dst := extractPositionalAndTargetDir(args, valueFlags)
	srcs := pos
	if dst == "" && len(pos) >= 2 {
		dst, srcs = pos[len(pos)-1], pos[:len(pos)-1]
	}
	if dst == "" {
		return "", false
	}
	joinedDst := joinDirPath(dir, isChroot, dst)
	if reason, blocked := CheckHarnessPerimeterPath(joinedDst); blocked {
		return reason, true
	}
	for _, src := range srcs {
		if reason, blocked := checkJoinedDestinationPerimeter(src, joinedDst); blocked {
			return reason, true
		}
	}
	return "", false
}

func checkSedHarnessPerimeterWithDir(args []string, dir string, isChroot bool) (string, bool) {
	parsed := parseSedArgs(args)
	if reason, blocked := checkDirPerimeterPaths(dir, isChroot, append(append([]string(nil), parsed.positional...), parsed.scriptFiles...)...); blocked {
		return reason, true
	}
	for _, sc := range parsed.scripts {
		info := inspectSedScript(sc)
		if reason, blocked := checkDirPerimeterPaths(dir, isChroot, append(append([]string(nil), info.writeTargets...), info.readTargets...)...); blocked {
			return reason, true
		}
		for _, body := range info.execBodies {
			for _, frag := range splitInlineScriptTokens(body) {
				if reason, blocked := checkArgPerimeterCandidatesWithDir(frag, dir, isChroot); blocked {
					return reason, true
				}
			}
		}
	}
	return "", false
}
