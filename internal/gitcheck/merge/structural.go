package merge

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"vernier/internal/gitcheck/gitcmd"
)

const (
	// DefaultStructuralMergeTimeout bounds each external structural merge invocation.
	DefaultStructuralMergeTimeout = 5 * time.Second
	// StructuralToolMergiraf identifies the mergiraf structural merge backend.
	StructuralToolMergiraf = "mergiraf"

	// Fallback reasons returned when structural merging does not resolve a file.
	FallbackDisabled       = "disabled"
	FallbackUnavailable    = "unavailable"
	FallbackUnsupportedExt = "unsupported_ext"
	FallbackConflict       = "conflict"
	FallbackTimeout        = "timeout"
	FallbackInvalidOutput  = "invalid_output"
	FallbackError          = "error"
)

var defaultStructuralExtensions = map[string]bool{
	".go":    true,
	".ts":    true,
	".tsx":   true,
	".js":    true,
	".jsx":   true,
	".json":  true,
	".yaml":  true,
	".yml":   true,
	".swift": true,
	".rs":    true,
	".java":  true,
	".py":    true,
}

// StructuralMergeConfig controls the optional external structural 3-way merger.
type StructuralMergeConfig struct {
	Binary     string
	Timeout    time.Duration
	Enabled    bool
	Extensions map[string]bool
}

// StructuralMergeResult records the outcome of one fail-safe structural file merge attempt.
type StructuralMergeResult struct {
	Resolved       bool
	Content        []byte
	Tool           string
	FallbackReason string
}

// StructuralMerger runs an optional external structural 3-way merge tool (mergiraf)
// in an isolated temporary directory and always falls back fail-closed on any failure.
type StructuralMerger struct {
	cfg      StructuralMergeConfig
	lookPath func(string) (string, error)
}

// DefaultStructuralMergeConfig returns the default mergiraf configuration.
func DefaultStructuralMergeConfig() StructuralMergeConfig {
	return StructuralMergeConfig{
		Binary:     StructuralToolMergiraf,
		Timeout:    DefaultStructuralMergeTimeout,
		Enabled:    true,
		Extensions: maps.Clone(defaultStructuralExtensions),
	}
}

// NewStructuralMerger builds a StructuralMerger with normalized defaults.
func NewStructuralMerger(cfg StructuralMergeConfig) *StructuralMerger {
	normalized := StructuralMergeConfig{
		Binary:  strings.TrimSpace(cfg.Binary),
		Timeout: cfg.Timeout,
		Enabled: cfg.Enabled,
	}
	if normalized.Binary == "" {
		normalized.Binary = StructuralToolMergiraf
	}
	if normalized.Timeout <= 0 {
		normalized.Timeout = DefaultStructuralMergeTimeout
	}
	if cfg.Extensions != nil {
		normalized.Extensions = make(map[string]bool, len(cfg.Extensions))
		for ext, allowed := range cfg.Extensions {
			key := normalizeStructuralExtension(ext)
			if key != "" {
				normalized.Extensions[key] = allowed
			}
		}
	}
	return &StructuralMerger{cfg: normalized}
}

// Enabled reports whether structural merging is enabled in configuration.
func (m *StructuralMerger) Enabled() bool {
	return m != nil && m.cfg.Enabled
}

// Available reports whether the configured structural merge binary can be resolved.
func (m *StructuralMerger) Available() bool {
	if !m.Enabled() {
		return false
	}
	_, ok := m.resolveBinary()
	return ok
}

// SupportsPath reports whether relPath has a file extension allowed by this merger.
func (m *StructuralMerger) SupportsPath(relPath string) bool {
	ext := normalizeStructuralExtension(filepath.Ext(relPath))
	if ext == "" {
		return false
	}
	if m != nil && m.cfg.Extensions != nil {
		return m.cfg.Extensions[ext]
	}
	return defaultStructuralExtensions[ext]
}

// SupportsStructuralMerge reports whether relPath uses a default structurally mergeable extension.
func SupportsStructuralMerge(relPath string) bool {
	ext := normalizeStructuralExtension(filepath.Ext(relPath))
	return ext != "" && defaultStructuralExtensions[ext]
}

// DetectMergiraf checks whether the mergiraf binary is available on PATH.
func DetectMergiraf(ctx context.Context) (string, bool) {
	if ctx != nil && ctx.Err() != nil {
		return "", false
	}
	path, err := exec.LookPath(StructuralToolMergiraf)
	if err != nil || path == "" {
		return "", false
	}
	return path, true
}

// TryResolveFile attempts a fail-safe structural 3-way merge of one file using mergiraf.
// Any unavailability, unsupported extension, timeout, conflict, or invalid output returns
// Resolved=false with an explicit FallbackReason and err=nil.
func (m *StructuralMerger) TryResolveFile(
	ctx context.Context,
	relPath string,
	base, ours, theirs []byte,
) (StructuralMergeResult, error) {
	fallback := func(reason string) StructuralMergeResult {
		return StructuralMergeResult{
			Resolved:       false,
			Tool:           StructuralToolMergiraf,
			FallbackReason: reason,
		}
	}
	if !m.Enabled() {
		return fallback(FallbackDisabled), nil
	}
	if !m.SupportsPath(relPath) {
		return fallback(FallbackUnsupportedExt), nil
	}
	binaryPath, ok := m.resolveBinary()
	if !ok {
		return fallback(FallbackUnavailable), nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return fallback(FallbackTimeout), nil
		}
		return fallback(FallbackError), nil
	}

	tmpDir, err := os.MkdirTemp("", "vrn-mergiraf-*")
	if err != nil {
		return fallback(FallbackError), nil
	}
	defer os.RemoveAll(tmpDir)
	if err := os.Chmod(tmpDir, 0700); err != nil {
		return fallback(FallbackError), nil
	}

	ext := normalizeStructuralExtension(filepath.Ext(relPath))
	basePath, oursPath, theirsPath, outPath, err := writeStructuralTempInputs(tmpDir, ext, base, ours, theirs)
	if err != nil {
		return fallback(FallbackError), nil
	}

	timeout := m.cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultStructuralMergeTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, binaryPath, "merge", basePath, oursPath, theirsPath, "-o", outPath)
	cmd.Dir = tmpDir
	cmd.WaitDelay = 250 * time.Millisecond
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + tmpDir,
		"TMPDIR=" + tmpDir,
		"LC_ALL=C",
		"LANG=C",
		"NO_COLOR=1",
	}

	if err := cmd.Run(); err != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return fallback(FallbackTimeout), nil
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return fallback(FallbackConflict), nil
		}
		return fallback(FallbackError), nil
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return fallback(FallbackTimeout), nil
	}

	content, err := os.ReadFile(outPath)
	if err != nil || !validateStructuralOutput(content, base, ours, theirs) {
		return fallback(FallbackInvalidOutput), nil
	}
	return StructuralMergeResult{
		Resolved: true,
		Content:  content,
		Tool:     StructuralToolMergiraf,
	}, nil
}

func (m *StructuralMerger) resolveBinary() (string, bool) {
	if m == nil {
		return "", false
	}
	bin := strings.TrimSpace(m.cfg.Binary)
	if bin == "" {
		bin = StructuralToolMergiraf
	}
	lookup := m.lookPath
	if lookup == nil {
		lookup = exec.LookPath
	}
	path, err := lookup(bin)
	if err != nil || path == "" {
		return "", false
	}
	return path, true
}

func normalizeStructuralExtension(ext string) string {
	ext = strings.ToLower(strings.TrimSpace(ext))
	if ext == "" || ext == "." {
		return ""
	}
	if !strings.HasPrefix(ext, ".") {
		return "." + ext
	}
	return ext
}

func writeStructuralTempInputs(
	tmpDir, ext string,
	base, ours, theirs []byte,
) (basePath, oursPath, theirsPath, outPath string, err error) {
	basePath = filepath.Join(tmpDir, "base"+ext)
	oursPath = filepath.Join(tmpDir, "ours"+ext)
	theirsPath = filepath.Join(tmpDir, "theirs"+ext)
	outPath = filepath.Join(tmpDir, "out"+ext)

	if err := os.WriteFile(basePath, base, 0600); err != nil {
		return "", "", "", "", err
	}
	if err := os.WriteFile(oursPath, ours, 0600); err != nil {
		return "", "", "", "", err
	}
	if err := os.WriteFile(theirsPath, theirs, 0600); err != nil {
		return "", "", "", "", err
	}
	return basePath, oursPath, theirsPath, outPath, nil
}

func validateStructuralOutput(content, base, ours, theirs []byte) bool {
	anyInputNonEmpty := len(base) > 0 || len(ours) > 0 || len(theirs) > 0
	if anyInputNonEmpty && len(content) == 0 {
		return false
	}
	return !hasConflictMarkers(content)
}

func hasConflictMarkers(content []byte) bool {
	for line := range bytes.SplitSeq(content, []byte{'\n'}) {
		trimmed := bytes.TrimSuffix(line, []byte{'\r'})
		if bytes.HasPrefix(trimmed, []byte("<<<<<<<")) ||
			bytes.HasPrefix(trimmed, []byte("=======")) ||
			bytes.HasPrefix(trimmed, []byte(">>>>>>>")) {
			return true
		}
	}
	return false
}

func safeStructuralRelPath(relPath string) bool {
	if relPath == "" || strings.ContainsAny(relPath, "\x00\r\n") || strings.HasPrefix(relPath, "/") || filepath.IsAbs(relPath) {
		return false
	}
	for seg := range strings.SplitSeq(relPath, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func parseMergeTreeConflictOutput(out []byte) (string, []string, bool) {
	parts := bytes.Split(out, []byte{0})
	if len(parts) == 0 || !gitcmd.SHAPattern.MatchString(string(parts[0])) {
		return "", nil, false
	}
	seen := make(map[string]bool, len(parts)-1)
	conflicts := make([]string, 0, len(parts)-1)
	for _, raw := range parts[1:] {
		if len(raw) == 0 {
			continue
		}
		path := string(raw)
		if !seen[path] {
			seen[path] = true
			conflicts = append(conflicts, path)
		}
	}
	if len(conflicts) == 0 {
		return "", nil, false
	}
	slices.Sort(conflicts)
	return string(parts[0]), conflicts, true
}
