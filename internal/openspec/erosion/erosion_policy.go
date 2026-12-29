package erosion

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v3"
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

// AntiFragmentationPolicy configures optional non-blocking thresholds for
// dual-contour over-fragmentation detection.
type AntiFragmentationPolicy struct {
	MicroFileLines    *int     `yaml:"micro_file_lines"`
	MinDirFiles       *int     `yaml:"min_dir_files"`
	DirMedianLines    *int     `yaml:"dir_median_lines"`
	DirMicroShare     *float64 `yaml:"dir_micro_share"`
	MicroFileMaxFuncs *int     `yaml:"micro_file_max_funcs"`
}

// ErosionPolicy can tighten the built-in budget, never relax it.
type ErosionPolicy struct {
	MaxFuncLines           *int                     `yaml:"max_func_lines"`
	MaxFileLines           *int                     `yaml:"max_file_lines"`
	MaxCloneRatio          *float64                 `yaml:"max_clone_ratio"`
	WarnFileLines          *int                     `yaml:"warn_file_lines"`
	MaxNesting             *int                     `yaml:"max_nesting"`
	MaxCognitiveComplexity *int                     `yaml:"max_cognitive_complexity"`
	AntiFragmentation      *AntiFragmentationPolicy `yaml:"anti_fragmentation"`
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
	if p.MaxCognitiveComplexity != nil {
		if *p.MaxCognitiveComplexity < 1 {
			return ErosionBudget{}, PlanPreflightOptions{}, fmt.Errorf("erosion: max_cognitive_complexity должен быть положительным (>= 1)")
		}
		b.MaxCognitiveComplexity = *p.MaxCognitiveComplexity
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
	if p.AntiFragmentation != nil {
		af, err := resolveAntiFragmentationPolicy(*p.AntiFragmentation, b.MaxFileLines)
		if err != nil {
			return ErosionBudget{}, PlanPreflightOptions{}, err
		}
		b.AntiFragmentation = af
	}
	return b, options, nil
}

func resolveAntiFragmentationPolicy(p AntiFragmentationPolicy, maxFileLines int) (AntiFragmentationBudget, error) {
	var out AntiFragmentationBudget
	if p.MicroFileLines != nil {
		if *p.MicroFileLines < 1 || *p.MicroFileLines > maxFileLines {
			return AntiFragmentationBudget{}, fmt.Errorf("erosion: anti_fragmentation.micro_file_lines должен быть в диапазоне [1, %d]", maxFileLines)
		}
		out.MicroFileLines = *p.MicroFileLines
	}
	if p.MinDirFiles != nil {
		if *p.MinDirFiles < 2 {
			return AntiFragmentationBudget{}, fmt.Errorf("erosion: anti_fragmentation.min_dir_files должен быть >= 2")
		}
		out.MinDirFiles = *p.MinDirFiles
	}
	if p.DirMedianLines != nil {
		if *p.DirMedianLines < 1 || *p.DirMedianLines > maxFileLines {
			return AntiFragmentationBudget{}, fmt.Errorf("erosion: anti_fragmentation.dir_median_lines должен быть в диапазоне [1, %d]", maxFileLines)
		}
		out.DirMedianLines = *p.DirMedianLines
	}
	if p.DirMicroShare != nil {
		if math.IsNaN(*p.DirMicroShare) || *p.DirMicroShare <= 0 || *p.DirMicroShare > 1 {
			return AntiFragmentationBudget{}, fmt.Errorf("erosion: anti_fragmentation.dir_micro_share должен быть в диапазоне (0, 1]")
		}
		out.DirMicroShare = *p.DirMicroShare
	}
	if p.MicroFileMaxFuncs != nil {
		if *p.MicroFileMaxFuncs < 1 {
			return AntiFragmentationBudget{}, fmt.Errorf("erosion: anti_fragmentation.micro_file_max_funcs должен быть >= 1")
		}
		out.MicroFileMaxFuncs = *p.MicroFileMaxFuncs
	}
	return out, nil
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
