package hook

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"vernier/internal/openspec"
)

const (
	defaultCheckTimeoutSec = 120
	maxCheckTimeoutSec     = 600
	maxOutputExcerptBytes  = 4096
	maxCapturedBytes       = 64 * 1024
)

var checkIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ChecksConfig represents the .vrn/checks.json configuration file.
type ChecksConfig struct {
	Checks []CheckSpec `json:"checks"`
}

// CheckSpec configures a single project verification command executed by Stop-gate.
type CheckSpec struct {
	ID          string   `json:"id"`
	Argv        []string `json:"argv"`
	Dir         string   `json:"dir,omitempty"`
	TimeoutSec  int      `json:"timeout_sec,omitempty"`
	Required    *bool    `json:"required,omitempty"`
	WhenChanged []string `json:"when_changed,omitempty"`
}

// IsRequired returns whether a failing check blocks stop (defaults to true when omitted).
func (c CheckSpec) IsRequired() bool {
	if c.Required == nil {
		return true
	}
	return *c.Required
}

// CheckResult captures authoritative process execution metrics for one Stop-gate check.
type CheckResult struct {
	ID            string `json:"id"`
	Required      bool   `json:"required"`
	Passed        bool   `json:"passed"`
	Skipped       bool   `json:"skipped,omitempty"`
	ExitCode      int    `json:"exit_code"`
	DurationMS    int64  `json:"duration_ms"`
	EvidenceRef   string `json:"evidence_ref"`
	OutputExcerpt string `json:"output_excerpt,omitempty"`
}

// StopGateReport summarizes all checks run during the Stop lifecycle event.
type StopGateReport struct {
	Passed bool          `json:"passed"`
	Checks []CheckResult `json:"checks"`
}

// ArchCheckFunc verifies repository architecture (OpenSpec C4 catalog and optional C3 arch rules).
type ArchCheckFunc func(ctx context.Context, workRoot string) (string, error)

// StopGateConfig controls execution of Stop-gate checks.
type StopGateConfig struct {
	WorkRoot         string
	ChecksFile       string
	ArchCheck        ArchCheckFunc
	DefaultTimeout   time.Duration
	ChangedFiles     []string
	StopHookActive   bool
	SkipCleanSession bool
}

// DefaultArchCheck validates the OpenSpec catalog, C4 architecture manifest, and Reflexion AST in workRoot.
func DefaultArchCheck(_ context.Context, workRoot string) (string, error) {
	catalog, err := openspec.Load(workRoot)
	if err != nil {
		return "", err
	}
	summary := fmt.Sprintf(
		"openspec C4 valid: %d specs, %d adrs, %d components, %d traces",
		len(catalog.Specs), len(catalog.ADRs), len(catalog.Architecture.Components), len(catalog.Architecture.Traces),
	)
	if len(catalog.Architecture.Components) > 0 {
		rep, err := openspec.CheckReflexion(workRoot, catalog.Architecture)
		if err != nil {
			return summary, fmt.Errorf("reflexion check failed: %w", err)
		}
		if !rep.OK {
			parts := make([]string, 0, len(rep.Divergences))
			for _, d := range rep.Divergences {
				parts = append(parts, fmt.Sprintf("%s->%s", d.From, d.To))
			}
			return summary, fmt.Errorf("openspec reflexion divergence (%d): %s", len(rep.Divergences), strings.Join(parts, ", "))
		}
		summary = fmt.Sprintf("%s; reflexion ok (%d edges)", summary, rep.ObservedEdges)
	}
	return summary, nil
}

// LoadChecksConfig reads and strictly validates .vrn/checks.json inside workRoot.
// If the file does not exist, exists is false and err is nil.
func LoadChecksConfig(workRoot, checksFile string) (ChecksConfig, bool, error) {
	root, err := validateWorkRoot(workRoot)
	if err != nil {
		return ChecksConfig{}, false, err
	}

	target := checksFile
	if strings.TrimSpace(target) == "" {
		rel, abs, err := resolveSafeWorkPath(root, ".vrn/checks.json")
		if err != nil {
			return ChecksConfig{}, false, fmt.Errorf("некорректный путь .vrn/checks.json (%s): %w", rel, err)
		}
		target = abs
	}

	info, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return ChecksConfig{}, false, nil
	}
	if err != nil {
		return ChecksConfig{}, true, fmt.Errorf("не удалось прочитать конфигурацию проверок: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ChecksConfig{}, true, errors.New("конфигурация проверок должна быть обычным файлом без символических ссылок")
	}
	const maxConfigSize = 256 << 10
	if info.Size() > maxConfigSize {
		return ChecksConfig{}, true, errors.New("конфигурация проверок превышает 256 КиБ")
	}

	raw, err := os.ReadFile(target)
	if err != nil {
		return ChecksConfig{}, true, fmt.Errorf("не удалось прочитать конфигурацию проверок: %w", err)
	}

	var cfg ChecksConfig
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return ChecksConfig{}, true, fmt.Errorf("ошибка формата .vrn/checks.json: %w", err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return ChecksConfig{}, true, errors.New("лишние данные в .vrn/checks.json")
	}

	seen := make(map[string]bool, len(cfg.Checks))
	for i := range cfg.Checks {
		spec := &cfg.Checks[i]
		if !checkIDPattern.MatchString(spec.ID) {
			return ChecksConfig{}, true, fmt.Errorf("некорректный id проверки %q", spec.ID)
		}
		if spec.ID == "arch_check" || spec.ID == "config_invalid" {
			return ChecksConfig{}, true, fmt.Errorf("зарезервированный id проверки %q", spec.ID)
		}
		if seen[spec.ID] {
			return ChecksConfig{}, true, fmt.Errorf("повторный id проверки %q", spec.ID)
		}
		seen[spec.ID] = true

		if len(spec.Argv) == 0 || strings.TrimSpace(spec.Argv[0]) == "" {
			return ChecksConfig{}, true, fmt.Errorf("проверка %q должна задавать непустой argv", spec.ID)
		}
		for _, arg := range spec.Argv {
			if strings.ContainsRune(arg, 0) {
				return ChecksConfig{}, true, fmt.Errorf("недопустимый NUL-байт в argv проверки %q", spec.ID)
			}
		}

		if spec.TimeoutSec == 0 {
			spec.TimeoutSec = defaultCheckTimeoutSec
		} else if spec.TimeoutSec < 0 || spec.TimeoutSec > maxCheckTimeoutSec {
			return ChecksConfig{}, true, fmt.Errorf("проверка %q: timeout_sec должен быть от 1 до %d", spec.ID, maxCheckTimeoutSec)
		}

		if strings.TrimSpace(spec.Dir) != "" {
			if err := validateCheckDir(root, spec.Dir); err != nil {
				return ChecksConfig{}, true, fmt.Errorf("проверка %q: %w", spec.ID, err)
			}
		}
		if err := validateWhenChangedPatterns(spec.ID, spec.WhenChanged); err != nil {
			return ChecksConfig{}, true, err
		}
	}

	return cfg, true, nil
}

// RunStopGate executes all configured checks from .vrn/checks.json plus the mandatory arch_check.
// Invalid config or any failing required check fails closed (Passed == false).
func RunStopGate(ctx context.Context, cfg StopGateConfig) StopGateReport {
	if cfg.StopHookActive {
		return StopGateReport{Passed: true}
	}
	root, err := validateWorkRoot(cfg.WorkRoot)
	if err != nil {
		return StopGateReport{
			Passed: false,
			Checks: []CheckResult{
				makeCheckResult("config_invalid", true, false, 1, 0, err.Error()),
			},
		}
	}

	var (
		changedFiles    []string
		hasChangedFiles bool
	)
	resolveChanged := func() ([]string, bool) {
		if !hasChangedFiles {
			if cfg.ChangedFiles != nil {
				changedFiles, hasChangedFiles = normalizeChangedFiles(cfg.ChangedFiles), true
			} else if files, ok := detectGitChangedFiles(ctx, root); ok {
				changedFiles, hasChangedFiles = files, true
			}
		}
		return changedFiles, hasChangedFiles
	}
	if cfg.SkipCleanSession {
		if files, ok := resolveChanged(); ok && len(files) == 0 {
			return StopGateReport{Passed: true}
		}
	}

	checksCfg, _, err := LoadChecksConfig(root, cfg.ChecksFile)
	if err != nil {
		return StopGateReport{
			Passed: false,
			Checks: []CheckResult{
				makeCheckResult("config_invalid", true, false, 1, 0, err.Error()),
			},
		}
	}

	report := StopGateReport{
		Passed: true,
		Checks: make([]CheckResult, 0, len(checksCfg.Checks)+1),
	}

	for _, spec := range checksCfg.Checks {
		if len(spec.WhenChanged) > 0 {
			if files, ok := resolveChanged(); ok && !matchesAnyWhenChanged(spec.WhenChanged, files) {
				res := makeCheckResult(spec.ID, spec.IsRequired(), true, 0, 0, "skipped: no matching changed files")
				res.Skipped = true
				report.Checks = append(report.Checks, res)
				continue
			}
		}
		res := runSingleCheck(ctx, root, spec, cfg.DefaultTimeout)
		report.Checks = append(report.Checks, res)
		if res.Required && (!res.Passed || res.ExitCode != 0) {
			report.Passed = false
		}
	}

	archFn := cfg.ArchCheck
	if archFn == nil {
		archFn = DefaultArchCheck
	}
	archStart := time.Now()
	archOut, archErr := archFn(ctx, root)
	archDuration := time.Since(archStart).Milliseconds()
	if archErr != nil {
		msg := strings.TrimSpace(archOut)
		if msg != "" {
			msg = msg + "\n" + archErr.Error()
		} else {
			msg = archErr.Error()
		}
		res := makeCheckResult("arch_check", true, false, 1, archDuration, msg)
		report.Checks = append(report.Checks, res)
		report.Passed = false
	} else {
		if strings.TrimSpace(archOut) == "" {
			archOut = "arch_check passed"
		}
		res := makeCheckResult("arch_check", true, true, 0, archDuration, archOut)
		report.Checks = append(report.Checks, res)
	}

	return report
}

// FormatStopFailure returns a short reason and detailed description for failed required checks.
func FormatStopFailure(report StopGateReport) (string, string) {
	var failedIDs []string
	var details []string
	for _, c := range report.Checks {
		if c.Required && (!c.Passed || c.ExitCode != 0) {
			failedIDs = append(failedIDs, c.ID)
			line := fmt.Sprintf("- %s (exit=%d)", c.ID, c.ExitCode)
			if excerpt := strings.TrimSpace(c.OutputExcerpt); excerpt != "" {
				firstLine := excerpt
				if idx := strings.IndexByte(firstLine, '\n'); idx >= 0 {
					firstLine = firstLine[:idx]
				}
				if len(firstLine) > 200 {
					firstLine = firstLine[:200] + "..."
				}
				line += ": " + firstLine
			}
			details = append(details, line)
		}
	}
	if len(failedIDs) == 0 {
		reason := "Остановка заблокирована Stop-gate"
		return reason, reason
	}
	reason := fmt.Sprintf("Остановка заблокирована Stop-gate: не пройдены обязательные проверки (%s)", strings.Join(failedIDs, ", "))
	detail := reason + "\n" + strings.Join(details, "\n") + "\nИсправьте упавшие проверки и повторите завершение."
	return reason, detail
}

func runSingleCheck(ctx context.Context, root string, spec CheckSpec, defaultTimeout time.Duration) CheckResult {
	timeout := time.Duration(spec.TimeoutSec) * time.Second
	if timeout <= 0 {
		if defaultTimeout > 0 {
			timeout = defaultTimeout
		} else {
			timeout = defaultCheckTimeoutSec * time.Second
		}
	}

	checkCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dir := root
	if strings.TrimSpace(spec.Dir) != "" {
		dir = filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(filepath.ToSlash(spec.Dir), "./")))
	}

	// Execute directly with argv without a shell to eliminate shell injection.
	cmd := exec.CommandContext(checkCtx, spec.Argv[0], spec.Argv[1:]...)
	cmd.Dir = dir
	cmd.WaitDelay = 500 * time.Millisecond

	var buf limitedBuffer
	buf.limit = maxCapturedBytes
	cmd.Stdout = &buf
	cmd.Stderr = &buf

	start := time.Now()
	err := cmd.Run()
	durationMS := time.Since(start).Milliseconds()

	output := buf.String()
	exitCode := 0
	passed := true

	if err != nil {
		passed = false
		switch {
		case errors.Is(checkCtx.Err(), context.DeadlineExceeded):
			exitCode = 124
			if output != "" {
				output += "\n"
			}
			output += fmt.Sprintf("timeout after %s", timeout)
		default:
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				exitCode = exitErr.ExitCode()
				if exitCode == 0 {
					exitCode = 1
				}
			} else {
				exitCode = 127
				if output != "" {
					output += "\n"
				}
				output += err.Error()
			}
		}
	}

	return makeCheckResult(spec.ID, spec.IsRequired(), passed, exitCode, durationMS, output)
}

func makeCheckResult(id string, required, passed bool, exitCode int, durationMS int64, rawOutput string) CheckResult {
	if durationMS < 0 {
		durationMS = 0
	}
	excerpt := sanitizeExcerpt(rawOutput, maxOutputExcerptBytes)
	h := sha256.New()
	fmt.Fprintf(h, "%s\n%d\n%t\n", id, exitCode, passed)
	h.Write([]byte(rawOutput))
	evidenceRef := "sha256:" + hex.EncodeToString(h.Sum(nil))
	return CheckResult{
		ID:            id,
		Required:      required,
		Passed:        passed,
		ExitCode:      exitCode,
		DurationMS:    durationMS,
		EvidenceRef:   evidenceRef,
		OutputExcerpt: excerpt,
	}
}

func sanitizeExcerpt(s string, maxBytes int) string {
	s = strings.ReplaceAll(s, "\x00", "")
	s = strings.ToValidUTF8(s, "")
	s = strings.TrimSpace(s)
	if len(s) <= maxBytes {
		return s
	}
	// Truncate cleanly on a UTF-8 rune boundary.
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func validateCheckDir(root, dir string) error {
	if filepath.IsAbs(dir) || strings.ContainsAny(dir, "\x00\r\n\\") {
		return fmt.Errorf("каталог проверки %q должен быть относительным внутри рабочей копии", dir)
	}
	clean := strings.TrimPrefix(filepath.ToSlash(dir), "./")
	clean = strings.TrimSuffix(clean, "/")
	if clean == "" || clean == "." {
		return nil
	}
	if !fs.ValidPath(clean) {
		return fmt.Errorf("каталог проверки %q выходит за пределы рабочей копии", dir)
	}
	current := root
	for _, part := range strings.Split(clean, "/") {
		if part == "" || part == "." || part == ".." || strings.EqualFold(part, ".git") {
			return fmt.Errorf("недопустимый каталог проверки %q", dir)
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return fmt.Errorf("каталог проверки %q недоступен: %w", dir, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("каталог проверки %q содержит символическую ссылку", dir)
		}
		if !info.IsDir() {
			return fmt.Errorf("путь %q не является каталогом", dir)
		}
	}
	return nil
}

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	total := len(p)
	if b.buf.Len() < b.limit {
		remain := b.limit - b.buf.Len()
		if len(p) > remain {
			b.buf.Write(p[:remain])
			b.truncated = true
		} else {
			b.buf.Write(p)
		}
	} else {
		b.truncated = true
	}
	return total, nil
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}

func validateWhenChangedPatterns(checkID string, patterns []string) error {
	for _, raw := range patterns {
		p := strings.TrimSpace(raw)
		if p == "" || strings.ContainsAny(p, "\x00\r\n") {
			return fmt.Errorf("проверка %q: некорректный шаблон when_changed %q", checkID, raw)
		}
		for _, seg := range strings.Split(filepath.ToSlash(p), "/") {
			if seg == "**" || seg == "" {
				continue
			}
			if _, err := path.Match(seg, "x"); err != nil {
				return fmt.Errorf("проверка %q: некорректный glob when_changed %q: %w", checkID, raw, err)
			}
		}
	}
	return nil
}

func normalizeChangedFiles(files []string) []string {
	out := make([]string, 0, len(files))
	for _, raw := range files {
		p := strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(raw))), "./")
		if p != "" && p != "." {
			out = append(out, p)
		}
	}
	return out
}

func detectGitChangedFiles(ctx context.Context, root string) ([]string, bool) {
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		return nil, false
	}
	cmd := exec.CommandContext(ctx, "git", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "status", "--porcelain=v1", "-z", "-uall")
	cmd.Dir = root
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0"}
	out, err := cmd.Output()
	if err != nil {
		return nil, false
	}
	if len(out) == 0 {
		return []string{}, true
	}
	parts := bytes.Split(out, []byte{0})
	files := make([]string, 0, len(parts))
	for i := 0; i < len(parts); i++ {
		rec := parts[i]
		if len(rec) < 4 {
			continue
		}
		if p := string(rec[3:]); p != "" {
			files = append(files, p)
		}
		if (rec[0] == 'R' || rec[0] == 'C' || rec[1] == 'R' || rec[1] == 'C') && i+1 < len(parts) {
			i++
			if orig := string(parts[i]); orig != "" {
				files = append(files, orig)
			}
		}
	}
	return normalizeChangedFiles(files), true
}

func matchesAnyWhenChanged(patterns, files []string) bool {
	for _, f := range files {
		for _, p := range patterns {
			if matchWhenChangedPattern(p, f) {
				return true
			}
		}
	}
	return false
}

func matchWhenChangedPattern(pattern, relPath string) bool {
	p := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(pattern)), "./")
	f := strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(relPath))), "./")
	if p == "" || f == "" {
		return false
	}
	if strings.HasSuffix(p, "/") {
		return strings.HasPrefix(f, p)
	}
	return matchGlobSegments(strings.Split(p, "/"), strings.Split(f, "/"))
}

func matchGlobSegments(pat, seg []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for len(pat) > 1 && pat[1] == "**" {
				pat = pat[1:]
			}
			if len(pat) == 1 {
				return true
			}
			for i := 0; i <= len(seg); i++ {
				if matchGlobSegments(pat[1:], seg[i:]) {
					return true
				}
			}
			return false
		}
		if len(seg) == 0 {
			return false
		}
		if ok, err := path.Match(pat[0], seg[0]); err != nil || !ok {
			return false
		}
		pat, seg = pat[1:], seg[1:]
	}
	return len(seg) == 0
}
