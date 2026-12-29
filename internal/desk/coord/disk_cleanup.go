package coord

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	DefaultDiskCleanupTimeout    = 2 * time.Minute
	MinDiskCleanupCommandTimeout = time.Second
	MaxDiskCleanupCommandTimeout = 30 * time.Minute
	DefaultRunnerTempGraceWindow = 30 * time.Minute

	blockedDiskCleanupBinaries = "sh bash zsh dash fish cmd powershell pwsh eval exec env sudo su doas pkexec rm rmdir unlink shred mkfs dd fdisk diskutil format chmod chown mount umount kill pkill killall reboot shutdown halt curl wget nc ncat ssh scp rsync"
)

// DefaultRunnerTempPrefixes lists temporary directory prefixes created by Vernier runners.
var DefaultRunnerTempPrefixes = []string{"vrn-worker-gotmp-", "vrn-eval-gotmp-", "ctx-eval-", "vrn-intake-0tool-", "vrn-fast-chat-0tool-", "vrn-junit-", "vrn-derived-", "vrn-stack-preview-", "vrn-plugins-scratch-"}

// DiskCleanupPolicy mirrors reviewpolicy.DiskCleanupConfig while keeping coord decoupled from desk-transaction.
type DiskCleanupPolicy struct {
	Enabled, AutoDetect     bool
	DisableProviders, Paths []string
	Commands                []DiskCleanupCommand
}

// DiskCleanupCommand defines a declarative custom cleanup command.
type DiskCleanupCommand struct {
	Name, Command string
	Timeout       time.Duration
}

// DefaultDiskCleanupPolicy returns the default enabled policy with auto-detection on.
func DefaultDiskCleanupPolicy() DiskCleanupPolicy {
	return DiskCleanupPolicy{Enabled: true, AutoDetect: true}
}

// DiskCleanupRequest carries execution parameters for DiskCleaner and DiskCleanupRunner.
type DiskCleanupRequest struct {
	RepoPath, TempRoot, DataRoot string
	ProtectedPaths               map[string]struct{}
	DryRun                       bool
	Timeout                      time.Duration
	Now                          time.Time
	GraceWindow                  time.Duration
}

// DiskCleanupItemResult captures the result of one cleanup unit.
type DiskCleanupItemResult struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	DryRun     bool     `json:"dry_run"`
	Skipped    bool     `json:"skipped,omitempty"`
	SkipReason string   `json:"skip_reason,omitempty"`
	FreedBytes int64    `json:"freed_bytes"`
	FreedMB    float64  `json:"freed_mb"`
	Targets    []string `json:"targets,omitempty"`
	Command    string   `json:"command,omitempty"`
	DurationMS int64    `json:"duration_ms"`
	Error      string   `json:"error,omitempty"`
}

// DiskCleanupReport aggregates results across all executed cleaners.
type DiskCleanupReport struct {
	DryRun     bool                    `json:"dry_run"`
	StartedAt  time.Time               `json:"started_at"`
	DurationMS int64                   `json:"duration_ms"`
	FreedBytes int64                   `json:"freed_bytes"`
	FreedMB    float64                 `json:"freed_mb"`
	Items      []DiskCleanupItemResult `json:"items"`
	Errors     []string                `json:"errors,omitempty"`
}

// DiskCleaner is the universal interface for pluggable disk cleanup steps.
type DiskCleaner interface {
	Name() string
	Detect(ctx context.Context, req DiskCleanupRequest) bool
	Clean(ctx context.Context, req DiskCleanupRequest) DiskCleanupItemResult
}

// DiskCleanupOptions configures dependencies for DiskCleanupRunner without direct env reads.
type DiskCleanupOptions struct {
	Policy                      *DiskCleanupPolicy
	ExtraCleaners               []DiskCleaner
	TempPrefixes                []string
	LookupEnv                   func(string) (string, bool)
	HomeDir, CacheDir, DataRoot string
	PGStorage                   *PGStorageCleanupOptions
	LookPath                    func(file string) (string, error)
	RunCommand                  func(ctx context.Context, dir, name string, args ...string) ([]byte, error)
	DiskFreeBytes               func(dir string) (int64, bool)
	Now                         func() time.Time
}

// DiskCleanupRunner orchestrates runner temp cleanup, auto-detected cache providers,
// declarative policy rules, and custom DiskCleaner extensions.
type DiskCleanupRunner struct {
	policy          DiskCleanupPolicy
	opts            DiskCleanupOptions
	homeDirExplicit bool
}

type funcDiskCleaner struct {
	name   string
	detect func(context.Context, DiskCleanupRequest) bool
	clean  func(context.Context, DiskCleanupRequest) DiskCleanupItemResult
}

func (f funcDiskCleaner) Name() string { return f.name }
func (f funcDiskCleaner) Detect(ctx context.Context, r DiskCleanupRequest) bool {
	return f.detect(ctx, r)
}
func (f funcDiskCleaner) Clean(ctx context.Context, r DiskCleanupRequest) DiskCleanupItemResult {
	return f.clean(ctx, r)
}

// NewDiskCleanupRunner constructs a DiskCleanupRunner with safe defaults.
func NewDiskCleanupRunner(opts DiskCleanupOptions) *DiskCleanupRunner {
	pol := DefaultDiskCleanupPolicy()
	if opts.Policy != nil {
		pol = *opts.Policy
	}
	if len(opts.TempPrefixes) == 0 {
		opts.TempPrefixes = slices.Clone(DefaultRunnerTempPrefixes)
	}
	opts.ExtraCleaners = slices.Clone(opts.ExtraCleaners)
	if opts.LookupEnv == nil {
		opts.LookupEnv = func(string) (string, bool) { return "", false }
	}
	homeDirExplicit := strings.TrimSpace(opts.HomeDir) != ""
	home, _ := os.UserHomeDir()
	cache, _ := os.UserCacheDir()
	opts.HomeDir, opts.CacheDir = cmp.Or(strings.TrimSpace(opts.HomeDir), home), cmp.Or(strings.TrimSpace(opts.CacheDir), cache)
	if opts.LookPath == nil {
		opts.LookPath = exec.LookPath
	}
	if opts.RunCommand == nil {
		opts.RunCommand = func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Dir, cmd.WaitDelay = dir, 2*time.Second
			return cmd.CombinedOutput()
		}
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &DiskCleanupRunner{policy: pol, opts: opts, homeDirExplicit: homeDirExplicit}
}

// Run executes all enabled and detected cleaners with timeout and dry-run support.
func (r *DiskCleanupRunner) Run(ctx context.Context, req DiskCleanupRequest) (report DiskCleanupReport, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	started := r.opts.Now()
	report = DiskCleanupReport{DryRun: req.DryRun, StartedAt: started}
	defer func() {
		report.FreedMB, report.DurationMS = bytesToMB(report.FreedBytes), max(r.opts.Now().Sub(started).Milliseconds(), 0)
	}()
	if !r.policy.Enabled {
		return report, nil
	}
	if req.Now.IsZero() {
		req.Now = started
	}
	req.TempRoot = cmp.Or(strings.TrimSpace(req.TempRoot), os.TempDir())
	req.GraceWindow = max(cmp.Or(req.GraceWindow, DefaultRunnerTempGraceWindow), 0)
	runCtx, cancel := ctx, func() {}
	if req.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, req.Timeout)
	}
	defer cancel()
	for _, cleaner := range r.buildCleaners() {
		if err := runCtx.Err(); err != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", cleaner.Name(), err))
			return report, err
		}
		if !cleaner.Detect(runCtx, req) {
			continue
		}
		stepStart := r.opts.Now()
		item := cleaner.Clean(runCtx, req)
		item.Name, item.DryRun, item.FreedMB = cmp.Or(item.Name, cleaner.Name()), req.DryRun, bytesToMB(item.FreedBytes)
		item.DurationMS = cmp.Or(item.DurationMS, max(r.opts.Now().Sub(stepStart).Milliseconds(), 0))
		report.Items = append(report.Items, item)
		report.FreedBytes += max(item.FreedBytes, 0)
		if item.Error != "" {
			report.Errors = append(report.Errors, fmt.Sprintf("%s: %s", item.Name, item.Error))
		}
	}
	return report, runCtx.Err()
}

func (r *DiskCleanupRunner) buildCleaners() []DiskCleaner {
	disabled := make(map[string]struct{}, len(r.policy.DisableProviders))
	for _, p := range r.policy.DisableProviders {
		disabled[strings.ToLower(strings.TrimSpace(p))] = struct{}{}
	}
	off := func(n string) bool { _, ok := disabled[strings.ToLower(strings.TrimSpace(n))]; return ok }
	hasRepo := func(_ context.Context, req DiskCleanupRequest) bool { return strings.TrimSpace(req.RepoPath) != "" }
	var out []DiskCleaner
	if !off("runner-temp") {
		out = append(out, funcDiskCleaner{"runner-temp", func(_ context.Context, req DiskCleanupRequest) bool { return isExistingDir(req.TempRoot) }, r.cleanRunnerTemp})
	}
	out = append(out, r.pgopsCleaners(off)...)
	if r.policy.AutoDetect {
		for _, s := range builtinCacheProviderSpecs {
			if !off(s.name) {
				out = append(out, funcDiskCleaner{s.name, func(_ context.Context, req DiskCleanupRequest) bool { return r.detectCacheProvider(req, s) }, func(ctx context.Context, req DiskCleanupRequest) DiskCleanupItemResult {
					return r.cleanCacheProvider(ctx, req, s)
				}})
			}
		}
	}
	for _, p := range r.policy.Paths {
		out = append(out, funcDiskCleaner{"policy-path:" + strings.TrimSpace(p), hasRepo, func(_ context.Context, req DiskCleanupRequest) DiskCleanupItemResult {
			return r.cleanPolicyPath(req, p)
		}})
	}
	for i, c := range r.policy.Commands {
		name := cmp.Or(strings.TrimSpace(c.Name), fmt.Sprintf("cleanup-%d", i+1))
		out = append(out, funcDiskCleaner{"policy-cmd:" + name, hasRepo, func(ctx context.Context, req DiskCleanupRequest) DiskCleanupItemResult {
			return r.cleanPolicyCommand(ctx, req, name, c)
		}})
	}
	for _, extra := range r.opts.ExtraCleaners {
		if extra != nil && !off(extra.Name()) {
			out = append(out, extra)
		}
	}
	return out
}

func (r *DiskCleanupRunner) cleanRunnerTemp(ctx context.Context, req DiskCleanupRequest) DiskCleanupItemResult {
	res := DiskCleanupItemResult{Name: "runner-temp", Kind: "temp", DryRun: req.DryRun}
	entries, err := os.ReadDir(req.TempRoot)
	if err != nil {
		res.Error = fmt.Sprintf("read temp root: %v", err)
		return res
	}
	tempRootCanon := canonicalPath(req.TempRoot)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			res.Error = err.Error()
			break
		}
		name := entry.Name()
		full := filepath.Join(req.TempRoot, name)
		info, lErr := os.Lstat(full)
		if !slices.ContainsFunc(r.opts.TempPrefixes, func(p string) bool { return p != "" && strings.HasPrefix(name, p) }) || lErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			continue
		}
		canonFull := canonicalPath(full)
		if !isWithinDir(tempRootCanon, canonFull) || isProtectedPath(canonFull, "", req.ProtectedPaths) || (req.GraceWindow > 0 && req.Now.Sub(info.ModTime()) < req.GraceWindow) {
			continue
		}
		size := sumDirSizes(canonFull)
		if !req.DryRun {
			if rmErr := os.RemoveAll(canonFull); rmErr != nil {
				res.Error = strings.TrimPrefix(res.Error+"; "+fmt.Sprintf("%s: %v", name, rmErr), "; ")
				continue
			}
		}
		res.FreedBytes, res.Targets = res.FreedBytes+size, append(res.Targets, canonFull)
	}
	if len(res.Targets) == 0 && res.Error == "" {
		res.Skipped, res.SkipReason = true, "no_stale_temp_dirs"
	}
	return res
}

type cacheProviderSpec struct {
	name, envKey                                string
	markers, binaries, args, fallbacks, subDirs []string
	dirClean                                    bool
}

var builtinCacheProviderSpecs = []cacheProviderSpec{
	{name: "go", markers: []string{"go.mod", "go.work"}, binaries: []string{"go"}, args: []string{"clean", "-cache", "-testcache"}, envKey: "GOCACHE", fallbacks: []string{"cache:go-build"}},
	{name: "bun", markers: []string{"bun.lock", "bun.lockb", "bunfig.toml", "web/bun.lock", "web/bun.lockb"}, binaries: []string{"bun"}, args: []string{"pm", "cache", "rm"}, envKey: "BUN_INSTALL_CACHE_DIR", fallbacks: []string{"home:.bun/install/cache"}},
	{name: "pnpm", markers: []string{"pnpm-lock.yaml", "pnpm-workspace.yaml", "web/pnpm-lock.yaml"}, binaries: []string{"pnpm"}, args: []string{"store", "prune"}, envKey: "PNPM_STORE_DIR", fallbacks: []string{"cache:pnpm/store", "home:.local/share/pnpm/store"}},
	{name: "npm", markers: []string{"package-lock.json", "npm-shrinkwrap.json", ".npmrc", "web/package-lock.json"}, binaries: []string{"npm"}, args: []string{"cache", "clean", "--force"}, envKey: "npm_config_cache", fallbacks: []string{"home:.npm"}},
	{name: "uv", markers: []string{"uv.lock", "pyproject.toml"}, binaries: []string{"uv"}, args: []string{"cache", "prune"}, envKey: "UV_CACHE_DIR", fallbacks: []string{"cache:uv"}},
	{name: "pip", markers: []string{"requirements.txt", "pyproject.toml", "setup.py", "Pipfile"}, binaries: []string{"pip3", "pip"}, args: []string{"cache", "purge"}, envKey: "PIP_CACHE_DIR", fallbacks: []string{"cache:pip"}},
	{name: "rust", markers: []string{"Cargo.toml", "Cargo.lock"}, binaries: []string{"cargo"}, dirClean: true, envKey: "CARGO_HOME", fallbacks: []string{"home:.cargo"}, subDirs: []string{"registry/cache", "git/checkouts"}},
}

func (r *DiskCleanupRunner) detectCacheProvider(req DiskCleanupRequest, spec cacheProviderSpec) bool {
	if strings.TrimSpace(req.RepoPath) == "" || !slices.ContainsFunc(spec.markers, func(rel string) bool {
		_, err := os.Stat(filepath.Join(req.RepoPath, filepath.FromSlash(rel)))
		return err == nil
	}) {
		return false
	}
	hasBin := slices.ContainsFunc(spec.binaries, func(b string) bool { _, err := r.opts.LookPath(b); return err == nil })
	return hasBin || (spec.dirClean && len(r.resolveProviderCacheDirs(spec)) > 0)
}

func (r *DiskCleanupRunner) resolveProviderCacheDirs(spec cacheProviderSpec) []string {
	var cands []string
	if v, ok := r.opts.LookupEnv(spec.envKey); ok {
		if t := strings.TrimSpace(v); t != "" && !strings.EqualFold(t, "off") {
			cands = append(cands, t)
		}
	}
	for _, fb := range spec.fallbacks {
		kind, rel, _ := strings.Cut(fb, ":")
		if base := map[string]string{"home": r.opts.HomeDir, "cache": r.opts.CacheDir}[kind]; base != "" {
			cands = append(cands, filepath.Join(base, filepath.FromSlash(rel)))
		}
	}
	if len(cands) == 0 {
		return nil
	}
	if len(spec.subDirs) > 0 {
		var out []string
		for _, sub := range spec.subDirs {
			if p := filepath.Join(cands[0], filepath.FromSlash(sub)); isExistingDir(p) {
				out = append(out, p)
			}
		}
		return out
	}
	if idx := slices.IndexFunc(cands, isExistingDir); idx >= 0 {
		return cands[idx : idx+1]
	}
	return cands[:1]
}

func (r *DiskCleanupRunner) cleanCacheProvider(ctx context.Context, req DiskCleanupRequest, spec cacheProviderSpec) DiskCleanupItemResult {
	res := DiskCleanupItemResult{Name: spec.name, Kind: "provider", DryRun: req.DryRun}
	safeDirs, blocked := filterSafeCacheDirs(r.resolveProviderCacheDirs(spec), req.RepoPath, req.ProtectedPaths)
	if blocked && len(safeDirs) == 0 {
		res.Skipped, res.SkipReason = true, "protected_path"
		return res
	}
	res.Targets = safeDirs
	beforeBytes := sumDirSizes(safeDirs...)
	if spec.dirClean {
		if len(safeDirs) == 0 {
			res.Skipped, res.SkipReason = true, "no_cache_dirs"
		} else if req.DryRun {
			res.FreedBytes = beforeBytes
		} else {
			res.Error, res.FreedBytes = clearCacheDirs(ctx, safeDirs), max(beforeBytes-sumDirSizes(safeDirs...), 0)
		}
		return res
	}
	binIdx := slices.IndexFunc(spec.binaries, func(b string) bool { _, err := r.opts.LookPath(b); return err == nil })
	if binIdx < 0 {
		res.Skipped, res.SkipReason = true, "binary_not_found"
		return res
	}
	bin := spec.binaries[binIdx]
	res.Command = strings.TrimSpace(bin + " " + strings.Join(spec.args, " "))
	if req.DryRun {
		res.FreedBytes = beforeBytes
	} else {
		res.FreedBytes, res.Error = r.execAndMeasureFreed(ctx, req.RepoPath, bin, spec.args, safeDirs, beforeBytes)
	}
	return res
}

func (r *DiskCleanupRunner) cleanPolicyPath(req DiskCleanupRequest, rawPath string) DiskCleanupItemResult {
	res := DiskCleanupItemResult{Name: "policy-path:" + strings.TrimSpace(rawPath), Kind: "path", DryRun: req.DryRun}
	target, exists, err := resolveSafePolicyPath(req.RepoPath, rawPath, req.ProtectedPaths)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	if !exists {
		res.Skipped, res.SkipReason = true, "not_found"
		return res
	}
	res.Targets, res.FreedBytes = []string{target}, sumDirSizes(target)
	if !req.DryRun {
		if rmErr := os.RemoveAll(target); rmErr != nil {
			res.FreedBytes, res.Error = 0, fmt.Sprintf("remove %s: %v", rawPath, rmErr)
		}
	}
	return res
}

func (r *DiskCleanupRunner) cleanPolicyCommand(ctx context.Context, req DiskCleanupRequest, name string, cmd DiskCleanupCommand) DiskCleanupItemResult {
	res := DiskCleanupItemResult{Name: "policy-cmd:" + name, Kind: "command", DryRun: req.DryRun}
	fields, err := validateCleanupCommandFields(cmd.Command)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.Command = strings.Join(fields, " ")
	if cmd.Timeout != 0 && (cmd.Timeout < MinDiskCleanupCommandTimeout || cmd.Timeout > MaxDiskCleanupCommandTimeout) {
		res.Error = fmt.Sprintf("timeout must be between %s and %s", MinDiskCleanupCommandTimeout, MaxDiskCleanupCommandTimeout)
		return res
	}
	if _, lpErr := r.opts.LookPath(fields[0]); lpErr != nil {
		res.Skipped, res.SkipReason = true, "binary_not_found"
		return res
	}
	if req.DryRun {
		return res
	}
	cmdCtx, cancel := context.WithTimeout(ctx, cmp.Or(cmd.Timeout, DefaultDiskCleanupTimeout))
	defer cancel()
	res.FreedBytes, res.Error = r.execAndMeasureFreed(cmdCtx, req.RepoPath, fields[0], fields[1:], nil, 0)
	return res
}

func (r *DiskCleanupRunner) execAndMeasureFreed(ctx context.Context, dir, bin string, args, dirs []string, beforeBytes int64) (int64, string) {
	beforeFree, hasFree := int64(0), false
	if r.opts.DiskFreeBytes != nil && strings.TrimSpace(dir) != "" {
		beforeFree, hasFree = r.opts.DiskFreeBytes(dir)
	}
	if out, err := r.opts.RunCommand(ctx, dir, bin, args...); err != nil {
		cmdStr, msg := strings.TrimSpace(bin+" "+strings.Join(args, " ")), strings.TrimSpace(string(out))
		if msg == "" {
			return 0, fmt.Sprintf("%s: %v", cmdStr, err)
		}
		runes := []rune(msg)
		return 0, fmt.Sprintf("%s: %v (%s)", cmdStr, err, string(runes[:min(len(runes), 240)]))
	}
	if beforeBytes > 0 {
		return max(beforeBytes-sumDirSizes(dirs...), 0), ""
	}
	if hasFree {
		if afterFree, ok := r.opts.DiskFreeBytes(dir); ok && afterFree > beforeFree {
			return afterFree - beforeFree, ""
		}
	}
	return 0, ""
}

func resolveSafePolicyPath(repoPath, raw string, protected map[string]struct{}) (string, bool, error) {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if strings.ContainsAny(raw, "\x00\r\n\t") || s == "" || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~") || (len(s) >= 2 && s[1] == ':') || strings.ContainsAny(s, "*?[]{}$%") {
		return "", false, fmt.Errorf("недопустимый путь %q запрещён в disk_cleanup", raw)
	}
	for seg := range strings.SplitSeq(s, "/") {
		if seg == ".." || isProtectedRepoSegment(seg) {
			return "", false, fmt.Errorf("небезопасный или защищённый путь %q запрещён в disk_cleanup", raw)
		}
	}
	rel := strings.TrimPrefix(path.Clean(strings.TrimSuffix(s, "/")), "./")
	firstSeg, _, _ := strings.Cut(rel, "/")
	if rel == "" || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || strings.HasPrefix(rel, "/") || isProtectedRepoSegment(firstSeg) {
		return "", false, fmt.Errorf("недопустимый или защищённый путь %q в disk_cleanup", raw)
	}
	repoCanon := canonicalPath(repoPath)
	if repoCanon == "" {
		return "", false, errors.New("пустой путь репозитория")
	}
	cur := repoCanon
	for seg := range strings.SplitSeq(rel, "/") {
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return "", false, fmt.Errorf("недопустимый путь или символическая ссылка %q в disk_cleanup", rel)
		}
	}
	targetCanon := canonicalPath(cur)
	if !isWithinDir(repoCanon, targetCanon) || targetCanon == repoCanon || isProtectedPath(targetCanon, "", protected) {
		return "", false, fmt.Errorf("путь %q выходит за пределы репозитория или пересекается с защищённым каталогом", rel)
	}
	return targetCanon, true, nil
}

func validateCleanupCommandFields(raw string) ([]string, error) {
	cmd := strings.TrimSpace(raw)
	if strings.ContainsAny(raw, "\x00\r\n`") || cmd == "" || strings.ContainsAny(cmd, ";|&<>") || strings.Contains(cmd, "$(") || strings.Contains(cmd, ":(){") {
		return nil, errors.New("небезопасная или пустая команда очистки")
	}
	fields := strings.Fields(cmd)
	if len(fields) == 0 || strings.ContainsAny(fields[0], "/\\") || slices.Contains(strings.Fields(blockedDiskCleanupBinaries), strings.ToLower(fields[0])) {
		return nil, fmt.Errorf("запрещённый или небезопасный исполняемый файл команды очистки %q", raw)
	}
	for _, arg := range fields[1:] {
		norm := strings.ReplaceAll(arg, "\\", "/")
		if norm == "/" || norm == "~" || strings.HasPrefix(norm, "~/") || slices.Contains(strings.Split(norm, "/"), "..") {
			return nil, fmt.Errorf("небезопасный аргумент команды очистки %q", arg)
		}
	}
	return fields, nil
}

func filterSafeCacheDirs(dirs []string, repoPath string, protected map[string]struct{}) ([]string, bool) {
	repoCanon, out, blocked := canonicalPath(repoPath), make([]string, 0, len(dirs)), false
	for _, raw := range dirs {
		trimmed := strings.TrimSpace(raw)
		if info, err := os.Lstat(trimmed); trimmed == "" || err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			continue
		}
		if canon := canonicalPath(trimmed); canon == string(filepath.Separator) || isProtectedPath(canon, repoCanon, protected) {
			blocked = true
		} else if !slices.Contains(out, canon) {
			out = append(out, canon)
		}
	}
	return out, blocked
}

func isProtectedPath(target, repoCanon string, protected map[string]struct{}) bool {
	if repoCanon != "" && (target == repoCanon || slices.ContainsFunc([]string{".git", ".vernier", ".worktrees"}, func(seg string) bool { return pathsOverlap(target, filepath.Join(repoCanon, seg)) })) {
		return true
	}
	for raw := range protected {
		if p := canonicalPath(raw); p != "" && pathsOverlap(target, p) {
			return true
		}
	}
	return false
}

func pathsOverlap(a, b string) bool { return a == b || isWithinDir(a, b) || isWithinDir(b, a) }
func isWithinDir(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
func isProtectedRepoSegment(seg string) bool {
	t := strings.ToLower(strings.TrimRight(seg, " ."))
	return t == ".git" || t == ".vernier" || t == ".worktrees"
}
func isExistingDir(p string) bool {
	info, err := os.Stat(strings.TrimSpace(p))
	return err == nil && info.IsDir()
}
func bytesToMB(b int64) float64 { return math.Round(float64(max(b, 0))/(1024*1024)*100) / 100 }

func sumDirSizes(dirs ...string) int64 {
	var total int64
	for _, root := range dirs {
		_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
			if err == nil && d.Type()&os.ModeSymlink == 0 && !d.IsDir() {
				if info, iErr := d.Info(); iErr == nil {
					total += info.Size()
				}
			}
			return nil
		})
	}
	return total
}

func clearCacheDirs(ctx context.Context, dirs []string) string {
	var errs []string
	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return err.Error()
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", dir, err))
			continue
		}
		for _, entry := range entries {
			full := filepath.Join(dir, entry.Name())
			if info, lErr := os.Lstat(full); lErr != nil || info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if rmErr := os.RemoveAll(full); rmErr != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", full, rmErr))
			}
		}
	}
	return strings.Join(errs, "; ")
}
