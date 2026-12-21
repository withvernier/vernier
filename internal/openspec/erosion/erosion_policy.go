package erosion

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

const (
	DefaultPreflightErosionWarnLines  = 520
	DefaultPreflightErosionLimitLines = DefaultMaxFileLines
)

// PlanPreflightOptions configures deterministic preflight thresholds.
type PlanPreflightOptions struct {
	ErosionWarnLines  int
	ErosionLimitLines int
}

// ErosionPolicy can tighten the built-in budget, never relax it.
type ErosionPolicy struct {
	MaxFuncLines  *int     `yaml:"max_func_lines"`
	MaxFileLines  *int     `yaml:"max_file_lines"`
	MaxCloneRatio *float64 `yaml:"max_clone_ratio"`
	WarnFileLines *int     `yaml:"warn_file_lines"`
	MaxNesting    *int     `yaml:"max_nesting"`
}

func (p ErosionPolicy) Resolve() (ErosionBudget, PlanPreflightOptions, error) {
	b := DefaultErosionBudget()
	if p.MaxFuncLines != nil {
		b.MaxFuncLines = *p.MaxFuncLines
	}
	if p.MaxFileLines != nil {
		b.MaxFileLines = *p.MaxFileLines
	}
	if p.MaxCloneRatio != nil {
		b.MaxCloneRatio = *p.MaxCloneRatio
	}
	if p.MaxNesting != nil {
		if *p.MaxNesting < 1 {
			return ErosionBudget{}, PlanPreflightOptions{}, fmt.Errorf("erosion: max_nesting должен быть положительным (>= 1)")
		}
		b.MaxNesting = *p.MaxNesting
	}
	warn := min(DefaultPreflightErosionWarnLines, b.MaxFileLines)
	if p.WarnFileLines != nil {
		warn = *p.WarnFileLines
	}
	options := PlanPreflightOptions{ErosionLimitLines: b.MaxFileLines, ErosionWarnLines: warn}
	if b.MaxFuncLines < 1 || b.MaxFuncLines > DefaultMaxFuncLines || b.MaxFileLines < 1 || b.MaxFileLines > DefaultMaxFileLines ||
		math.IsNaN(b.MaxCloneRatio) || b.MaxCloneRatio <= 0 || b.MaxCloneRatio > DefaultMaxCloneRatio ||
		warn < 1 || warn > min(DefaultPreflightErosionWarnLines, b.MaxFileLines) {
		return ErosionBudget{}, PlanPreflightOptions{}, fmt.Errorf("erosion: требуются положительные лимиты, максимум %d строк функции, %d файла, доля повторов %g, предупреждение до %d строк и не выше лимита файла", DefaultMaxFuncLines, DefaultMaxFileLines, DefaultMaxCloneRatio, DefaultPreflightErosionWarnLines)
	}
	return b, options, nil
}

// ProjectErosionBudget reads only the erosion section of .vernier/policy.yaml.
func ProjectErosionBudget(dir string) (ErosionBudget, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return ErosionBudget{}, err
	}
	for {
		raw, err := os.ReadFile(filepath.Join(root, ".vernier", "policy.yaml"))
		if err == nil {
			var cfg struct {
				Erosion ErosionPolicy  `yaml:"erosion"`
				Other   map[string]any `yaml:",inline"`
			}
			dec := yaml.NewDecoder(bytes.NewReader(raw))
			dec.KnownFields(true)
			if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
				return ErosionBudget{}, err
			}
			if dec.Decode(new(any)) != io.EOF {
				return ErosionBudget{}, errors.New("ожидается один документ .vernier/policy.yaml")
			}
			b, _, err := cfg.Erosion.Resolve()
			return b, err
		}
		if !errors.Is(err, os.ErrNotExist) {
			return ErosionBudget{}, err
		}
		_, gitErr := os.Stat(filepath.Join(root, ".git"))
		if gitErr == nil || root == filepath.Dir(root) {
			return DefaultErosionBudget(), nil
		}
		root = filepath.Dir(root)
	}
}
