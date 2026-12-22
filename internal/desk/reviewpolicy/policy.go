package reviewpolicy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"
	"gopkg.in/yaml.v3"

	"vernier/internal/desk/deskkit"
	"vernier/internal/eval"
	"vernier/internal/openspec"
)

const (
	RepoPolicyRelPath         = ".vernier/policy.yaml"
	PairHighRiskLineThreshold = 400
	DefaultPolicyProfile      = "standard"
	StrictPolicyProfile       = "strict"
	FailClosedPolicyProfile   = "fail-closed"
)

// PolicyThresholds configures file and line thresholds for risk routing and pair fast-track.
// Local .vernier/policy.yaml may only tighten thresholds relative to built-in ceilings.
type PolicyThresholds struct {
	LowMaxFiles  int
	LowMaxLines  int
	HighMinFiles int
	HighMinLines int
	PairMaxLines int
}

// PolicyRule defines a glob-matched risk and escalation rule.
type PolicyRule struct {
	Name         string
	Patterns     []string
	Tier         RiskTier
	Level        string
	EscalatePair bool
	Reason       string
	BuiltInFloor bool
}

// RiskPolicy holds the Effective risk classification and pair escalation policy.
type RiskPolicy struct {
	Project                ProjectConfig
	Erosion                openspec.ErosionPolicy
	Profile, PlanPreflight string
	Thresholds             PolicyThresholds
	Rules                  []PolicyRule
	PlanCoupling           []PlanCouplingRule
	DerivedPathRules       []DerivedPathRule
	Invalid                bool
	ParseError             string
}

type rawPolicyFile struct {
	Project       ProjectConfig           `yaml:"project"`
	Erosion       openspec.ErosionPolicy  `yaml:"erosion"`
	Worktree      eval.WorktreePolicy     `yaml:"worktree"`
	Version       int                     `yaml:"version"`
	Profile       string                  `yaml:"profile"`
	Thresholds    *rawPolicyThresholds    `yaml:"thresholds"`
	Rules         []rawPolicyRuleConfig   `yaml:"rules"`
	PlanPreflight string                  `yaml:"plan_preflight"`
	PlanCoupling  []rawPlanCouplingConfig `yaml:"plan_coupling"`
	DerivedPaths  []rawDerivedPathConfig  `yaml:"derived_paths"`
}

type rawPolicyThresholds struct {
	LowMaxFiles  *int `yaml:"low_max_files"`
	LowMaxLines  *int `yaml:"low_max_lines"`
	HighMinFiles *int `yaml:"high_min_files"`
	HighMinLines *int `yaml:"high_min_lines"`
	PairMaxLines *int `yaml:"pair_max_lines"`
}

type rawPolicyRuleConfig struct {
	Name         string   `yaml:"name"`
	Paths        []string `yaml:"paths"`
	Risk         string   `yaml:"risk"`
	Level        string   `yaml:"level"`
	EscalatePair bool     `yaml:"escalate_pair"`
	Reason       string   `yaml:"reason"`
}

// DefaultRiskPolicy returns the built-in standard policy with non-downgradable security floor.
func DefaultRiskPolicy() RiskPolicy {
	return RiskPolicy{
		Project:    DefaultProjectConfig(),
		Profile:    DefaultPolicyProfile,
		Thresholds: StandardPolicyThresholds(),
		Rules:      builtInFloorRules(),
	}
}

func StandardPolicyThresholds() PolicyThresholds {
	return PolicyThresholds{
		LowMaxFiles:  riskLowMaxFiles,
		LowMaxLines:  riskLowMaxLines,
		HighMinFiles: riskHighMinFiles,
		HighMinLines: RiskHighMinLines,
		PairMaxLines: PairHighRiskLineThreshold,
	}
}

func StrictPolicyThresholds() PolicyThresholds {
	return PolicyThresholds{
		LowMaxFiles:  3,
		LowMaxLines:  100,
		HighMinFiles: 6,
		HighMinLines: 250,
		PairMaxLines: 200,
	}
}

func builtInFloorRules() []PolicyRule {
	return []PolicyRule{
		{
			Name:         "floor:sql-migrations",
			Patterns:     []string{"**/*.sql", "**/migrations/**", "**/migrations.go"},
			Tier:         RiskHigh,
			Level:        "A3",
			EscalatePair: true,
			Reason:       "Затронуты SQL-схема или миграции БД",
			BuiltInFloor: true,
		},
		{
			Name:         "floor:security-hooks",
			Patterns:     []string{"**/security/**", "internal/security/**", "internal/hook/**"},
			Tier:         RiskHigh,
			Level:        "A3",
			EscalatePair: true,
			Reason:       "Затронуты контур безопасности или хуки",
			BuiltInFloor: true,
		},
		{
			Name:         "floor:gitcheck",
			Patterns:     []string{"internal/gitcheck/**"},
			Tier:         RiskHigh,
			Level:        "A3",
			EscalatePair: true,
			Reason:       "Затронуты проверки Git-инвариантов",
			BuiltInFloor: true,
		},
		{
			Name:         "floor:architecture",
			Patterns:     []string{"openspec/architecture.yaml"},
			Tier:         RiskHigh,
			Level:        "A3",
			EscalatePair: true,
			Reason:       "Затронута архитектурная карта C4",
			BuiltInFloor: true,
		},
		{
			Name:         "floor:policy-config",
			Patterns:     []string{".vernier/policy.yaml", "**/.vernier/policy.yaml"},
			Tier:         RiskHigh,
			Level:        "A3",
			EscalatePair: true,
			Reason:       "Затронута политика риска .vernier/policy.yaml",
			BuiltInFloor: true,
		},
		{
			Name:         "floor:openspec",
			Patterns:     []string{"openspec/**"},
			Level:        "A2",
			EscalatePair: true,
			Reason:       "Затронуты контракты OpenSpec",
			BuiltInFloor: true,
		},
		{
			Name:         "floor:adr",
			Patterns:     []string{"docs/adr/**"},
			Level:        "A2",
			EscalatePair: true,
			Reason:       "Затронуты архитектурные решения ADR",
			BuiltInFloor: true,
		},
	}
}

func FailClosedPolicy(err error) RiskPolicy {
	msg := "неизвестная ошибка разбора"
	if err != nil {
		msg = err.Error()
	}
	return RiskPolicy{
		Project:    DefaultProjectConfig(),
		Profile:    FailClosedPolicyProfile,
		Thresholds: StrictPolicyThresholds(),
		Rules:      builtInFloorRules(),
		Invalid:    true,
		ParseError: msg,
	}
}

// LoadRepoPolicy loads <repoPath>/.vernier/policy.yaml using strict YAML decoding, falling back
// to reading the Git blob on HEAD/main/master when the live file is absent (e.g. bare mirror).
// Missing file returns DefaultRiskPolicy(); any syntax/schema error returns a fail-closed policy.
func LoadRepoPolicy(repoPath string) RiskPolicy {
	return LoadRepoPolicyForBranch(repoPath, "")
}

// LoadRepoPolicyForBranch loads .vernier/policy.yaml from the live working tree first, falling
// back to git show <targetBranch>:.vernier/policy.yaml when the working-tree file is absent.
func LoadRepoPolicyForBranch(repoPath, targetBranch string) RiskPolicy {
	raw, found, err := readRepoPolicyBytes(repoPath, targetBranch)
	if err != nil {
		return FailClosedPolicy(fmt.Errorf("не удалось прочитать %s: %w", RepoPolicyRelPath, err))
	}
	if !found {
		return DefaultRiskPolicy()
	}
	policy, err := ParsePolicyYAML(raw)
	if err != nil {
		return FailClosedPolicy(err)
	}
	return policy
}

const (
	maxPolicyBlobBytes      = 1 << 20
	maxPolicyGitStderrBytes = 4096
)

type limitedPolicyStderr struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedPolicyStderr) Write(p []byte) (int, error) {
	remain := b.limit - b.buf.Len()
	if remain > 0 {
		if len(p) > remain {
			_, _ = b.buf.Write(p[:remain])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func isMissingGitPolicyBlobErr(ctx context.Context, err error, stderr string) bool {
	if ctx.Err() != nil {
		return false
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 128 {
		return false
	}
	msg := strings.TrimSpace(stderr)
	if msg == "" ||
		strings.Contains(msg, "is corrupt") ||
		strings.Contains(msg, "not a git repository") ||
		strings.Contains(msg, "unable to ") ||
		strings.Contains(msg, "error:") {
		return false
	}
	return strings.Contains(msg, "does not exist in ") ||
		strings.Contains(msg, "exists on disk, but not in ") ||
		strings.Contains(msg, "invalid object name ") ||
		strings.Contains(msg, "unknown revision or path not in the working tree")
}

func readGitPolicyBlobAtRef(repoPath, ref string) ([]byte, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git",
		"-C", repoPath,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"show", ref+":"+RepoPolicyRelPath,
	)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, fmt.Errorf("git show %s:%s: %w", ref, RepoPolicyRelPath, err)
	}
	stderr := &limitedPolicyStderr{limit: maxPolicyGitStderrBytes}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return nil, false, fmt.Errorf("git show %s:%s: %w", ref, RepoPolicyRelPath, err)
	}
	out, readErr := io.ReadAll(io.LimitReader(stdout, maxPolicyBlobBytes+1))
	if len(out) > maxPolicyBlobBytes {
		cancel()
		_ = stdout.Close()
		_ = cmd.Wait()
		return nil, false, fmt.Errorf("файл %s в Git превышает %d байт", RepoPolicyRelPath, maxPolicyBlobBytes)
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, false, fmt.Errorf("git show %s:%s: %w", ref, RepoPolicyRelPath, readErr)
	}
	if waitErr == nil {
		return out, true, nil
	}
	errMsg := strings.Join(strings.Fields(stderr.buf.String()), " ")
	if isMissingGitPolicyBlobErr(ctx, waitErr, errMsg) {
		return nil, false, nil
	}
	if errMsg != "" {
		return nil, false, fmt.Errorf("git show %s:%s: %w: %s", ref, RepoPolicyRelPath, waitErr, errMsg)
	}
	return nil, false, fmt.Errorf("git show %s:%s: %w", ref, RepoPolicyRelPath, waitErr)
}

func readRepoPolicyBytes(repoPath, targetBranch string) ([]byte, bool, error) {
	repoPath = strings.TrimSpace(repoPath)
	if repoPath == "" {
		return nil, false, nil
	}
	full := filepath.Join(repoPath, filepath.FromSlash(RepoPolicyRelPath))
	raw, err := os.ReadFile(full)
	if err == nil {
		return raw, true, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, false, err
	}
	return readRepoPolicyFromGitBlob(repoPath, targetBranch)
}

func isGitRepoDir(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return true
	}
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); err == nil {
		if _, objErr := os.Stat(filepath.Join(dir, "objects")); objErr == nil {
			return true
		}
	}
	return false
}

func safePolicyGitRef(ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, " \t\r\n\x00:") {
		return false
	}
	return !strings.Contains(ref, "..")
}

func readRepoPolicyFromGitBlob(repoPath, targetBranch string) ([]byte, bool, error) {
	if !isGitRepoDir(repoPath) {
		return nil, false, nil
	}
	var refs []string
	if b := strings.TrimSpace(targetBranch); b != "" {
		if !safePolicyGitRef(b) {
			return nil, false, fmt.Errorf("некорректная ветка %q", b)
		}
		refs = []string{b}
	} else {
		refs = []string{"HEAD", "main", "master"}
	}
	for _, ref := range refs {
		out, found, err := readGitPolicyBlobAtRef(repoPath, ref)
		if err != nil {
			return nil, false, err
		}
		if found {
			return out, true, nil
		}
	}
	return nil, false, nil
}

// ParsePolicyYAML strictly parses .vernier/policy.yaml bytes and enforces monotonic tightening
// above the built-in non-downgradable security floor.
func ParsePolicyYAML(raw []byte) (RiskPolicy, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return DefaultRiskPolicy(), nil
	}
	var cfg rawPolicyFile
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return RiskPolicy{}, fmt.Errorf("синтаксис/поля %s: %w", RepoPolicyRelPath, err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			return RiskPolicy{}, fmt.Errorf("лишний документ YAML в %s: %w", RepoPolicyRelPath, err)
		}
		return RiskPolicy{}, fmt.Errorf("лишний документ YAML в %s: допускается только один документ", RepoPolicyRelPath)
	}
	if cfg.Version != 0 && cfg.Version != 1 {
		return RiskPolicy{}, fmt.Errorf("неподдерживаемая версия политики: %d (ожидается 1)", cfg.Version)
	}

	if err := cfg.Worktree.Validate(); err != nil {
		return RiskPolicy{}, err
	}
	profileName := strings.ToLower(strings.TrimSpace(cfg.Profile))
	var base PolicyThresholds
	switch profileName {
	case "", DefaultPolicyProfile:
		profileName = DefaultPolicyProfile
		base = StandardPolicyThresholds()
	case StrictPolicyProfile:
		base = StrictPolicyThresholds()
	default:
		return RiskPolicy{}, fmt.Errorf("неизвестный профиль политики %q (допустимы: standard, strict)", cfg.Profile)
	}

	projectCfg, err := ParseProjectConfig(cfg.Project)
	if err != nil {
		return RiskPolicy{}, err
	}
	if _, _, err := cfg.Erosion.Resolve(); err != nil {
		return RiskPolicy{}, err
	}
	thresholds, err := mergeThresholdsMonotonic(base, base, cfg.Thresholds)
	if err != nil {
		return RiskPolicy{}, err
	}
	customRules, err := parsePolicyRules(cfg.Rules)
	if err != nil {
		return RiskPolicy{}, err
	}
	planPreflight, planCoupling, err := parsePlanPreflightConfig(cfg.PlanPreflight, cfg.PlanCoupling)
	if err != nil {
		return RiskPolicy{}, err
	}
	derivedRules, err := parseDerivedPathsConfig(cfg.DerivedPaths)
	if err != nil {
		return RiskPolicy{}, err
	}
	return RiskPolicy{
		Project:          projectCfg,
		Profile:          profileName,
		Erosion:          cfg.Erosion,
		PlanPreflight:    planPreflight,
		Thresholds:       thresholds,
		Rules:            append(builtInFloorRules(), customRules...),
		PlanCoupling:     planCoupling,
		DerivedPathRules: derivedRules,
	}, nil
}

func mergeThresholdsMonotonic(base, ceiling PolicyThresholds, ov *rawPolicyThresholds) (PolicyThresholds, error) {
	out := base
	if ov == nil {
		return out, nil
	}
	clamp := func(name string, ptr *int, cur, maxAllowed int) (int, error) {
		if ptr == nil {
			return cur, nil
		}
		if *ptr <= 0 {
			return 0, fmt.Errorf("порог %s должен быть положительным (получено %d)", name, *ptr)
		}
		return min(*ptr, cur, maxAllowed), nil
	}
	var err error
	if out.LowMaxFiles, err = clamp("low_max_files", ov.LowMaxFiles, out.LowMaxFiles, ceiling.LowMaxFiles); err != nil {
		return out, err
	}
	if out.LowMaxLines, err = clamp("low_max_lines", ov.LowMaxLines, out.LowMaxLines, ceiling.LowMaxLines); err != nil {
		return out, err
	}
	if out.HighMinFiles, err = clamp("high_min_files", ov.HighMinFiles, out.HighMinFiles, ceiling.HighMinFiles); err != nil {
		return out, err
	}
	if out.HighMinLines, err = clamp("high_min_lines", ov.HighMinLines, out.HighMinLines, ceiling.HighMinLines); err != nil {
		return out, err
	}
	if out.PairMaxLines, err = clamp("pair_max_lines", ov.PairMaxLines, out.PairMaxLines, ceiling.PairMaxLines); err != nil {
		return out, err
	}
	if out.LowMaxFiles > out.HighMinFiles {
		out.LowMaxFiles = out.HighMinFiles
	}
	if out.LowMaxLines > out.HighMinLines {
		out.LowMaxLines = out.HighMinLines
	}
	return out, nil
}

func parsePolicyRules(raw []rawPolicyRuleConfig) ([]PolicyRule, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]PolicyRule, 0, len(raw))
	for i, r := range raw {
		name := strings.TrimSpace(r.Name)
		if name == "" {
			name = fmt.Sprintf("rule-%d", i+1)
		}
		if len(r.Paths) == 0 {
			return nil, fmt.Errorf("правило %q: укажите хотя бы один шаблон пути в paths", name)
		}
		patterns := make([]string, 0, len(r.Paths))
		for _, rawPat := range r.Paths {
			pat := normalizePolicyPattern(rawPat)
			if pat == "" {
				return nil, fmt.Errorf("правило %q: пустой шаблон пути", name)
			}
			if !doublestar.ValidatePattern(pat) {
				return nil, fmt.Errorf("правило %q: некорректный glob-шаблон %q", name, rawPat)
			}
			patterns = append(patterns, pat)
		}
		tier, err := parsePolicyTier(r.Risk)
		if err != nil {
			return nil, fmt.Errorf("правило %q: %w", name, err)
		}
		level, err := parsePolicyLevel(r.Level)
		if err != nil {
			return nil, fmt.Errorf("правило %q: %w", name, err)
		}
		escalatePair := r.EscalatePair || PolicyLevelRank(level) >= PolicyLevelRank("A2") || tier == RiskHigh
		out = append(out, PolicyRule{
			Name:         name,
			Patterns:     patterns,
			Tier:         tier,
			Level:        level,
			EscalatePair: escalatePair,
			Reason:       strings.TrimSpace(r.Reason),
		})
	}
	return out, nil
}

func normalizePolicyPattern(raw string) string {
	p := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimPrefix(p, "/")
	if strings.HasSuffix(p, "/") {
		p += "**"
	}
	return strings.ToLower(p)
}

func parsePolicyTier(raw string) (RiskTier, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case string(RiskLow):
		return RiskLow, nil
	case string(RiskMedium):
		return RiskMedium, nil
	case string(RiskHigh):
		return RiskHigh, nil
	default:
		return "", fmt.Errorf("неизвестный уровень риска %q (допустимы: low, medium, high)", raw)
	}
}

func parsePolicyLevel(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if norm, ok := deskkit.NormalizeGateStage(trimmed); ok {
		return norm, nil
	}
	return "", fmt.Errorf("неизвестный уровень эскалации %q (допустимы: A0, A1, A2, A3, A4)", raw)
}
