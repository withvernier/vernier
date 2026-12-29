package reviewpolicy

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

// DerivedPathRule declares generated paths that may be excluded from MWIS path conflicts
// and regenerated safely via Regen during merge resolution.
type DerivedPathRule struct {
	Paths []string
	Regen string
}

type rawDerivedPathConfig struct {
	Paths []string `yaml:"paths"`
	Regen string   `yaml:"regen"`
}

func parseDerivedPathsConfig(raw []rawDerivedPathConfig) ([]DerivedPathRule, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	rules := make([]DerivedPathRule, 0, len(raw))
	for i, r := range raw {
		if len(r.Paths) == 0 {
			return nil, fmt.Errorf("правило derived_paths[%d]: укажите хотя бы один путь в paths", i)
		}
		paths := make([]string, 0, len(r.Paths))
		for _, rawPath := range r.Paths {
			norm, err := normalizeDerivedPath(rawPath)
			if err != nil {
				return nil, fmt.Errorf("правило derived_paths[%d]: %w", i, err)
			}
			if !slices.Contains(paths, norm) {
				paths = append(paths, norm)
			}
		}
		regen, err := schedule.ValidateDerivedRegenCommand(r.Regen)
		if err != nil {
			return nil, fmt.Errorf("правило derived_paths[%d]: %w", i, err)
		}
		rules = append(rules, DerivedPathRule{
			Paths: paths,
			Regen: regen,
		})
	}
	return rules, nil
}

func normalizeDerivedPath(raw string) (string, error) {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if s == "" {
		return "", fmt.Errorf("пустой путь в derived_paths")
	}
	if strings.HasPrefix(s, "/") {
		return "", fmt.Errorf("абсолютный путь %q запрещён в derived_paths", raw)
	}
	if strings.ContainsAny(s, "*?[]{}") {
		return "", fmt.Errorf("glob-шаблон %q запрещён в derived_paths", raw)
	}
	for seg := range strings.SplitSeq(s, "/") {
		if seg == ".." {
			return "", fmt.Errorf("переход '..' запрещён в derived_paths: %q", raw)
		}
		if strings.EqualFold(strings.TrimRight(seg, " ."), ".git") {
			return "", fmt.Errorf("путь %q затрагивает .git и запрещён в derived_paths", raw)
		}
	}
	isDir := strings.HasSuffix(s, "/")
	cleaned := path.Clean(strings.TrimSuffix(s, "/"))
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("недопустимый путь %q в derived_paths", raw)
	}
	if isDir {
		return cleaned + "/", nil
	}
	return cleaned, nil
}

// ValidateDerivedPaths validates all configured derived_paths rules, rejecting empty paths, traversal, and unsafe regen commands.
func (p RiskPolicy) ValidateDerivedPaths() error {
	for i, rule := range p.DerivedPathRules {
		if len(rule.Paths) == 0 {
			return fmt.Errorf("правило derived_paths[%d]: укажите хотя бы один путь в paths", i)
		}
		for _, rawPath := range rule.Paths {
			if _, err := normalizeDerivedPath(rawPath); err != nil {
				return fmt.Errorf("правило derived_paths[%d]: %w", i, err)
			}
		}
		if _, err := schedule.ValidateDerivedRegenCommand(rule.Regen); err != nil {
			return fmt.Errorf("правило derived_paths[%d]: %w", i, err)
		}
	}
	return nil
}

// DerivedPaths returns the flattened, deduplicated list of normalized derived paths from policy.
func (p RiskPolicy) DerivedPaths() []string {
	if len(p.DerivedPathRules) == 0 {
		return nil
	}
	var out []string
	for _, rule := range p.DerivedPathRules {
		for _, rawPath := range rule.Paths {
			norm, err := normalizeDerivedPath(rawPath)
			if err != nil {
				continue
			}
			if !slices.Contains(out, norm) {
				out = append(out, norm)
			}
		}
	}
	return out
}

// MatchDerivedRule finds the first derived_paths rule matching target (exact file or directory prefix).
func (p RiskPolicy) MatchDerivedRule(target string) (DerivedPathRule, bool) {
	normTarget, err := normalizeDerivedPath(target)
	if err != nil {
		return DerivedPathRule{}, false
	}
	for _, rule := range p.DerivedPathRules {
		for _, rawPat := range rule.Paths {
			pat, patErr := normalizeDerivedPath(rawPat)
			if patErr != nil {
				continue
			}
			if derivedEntryMatches(pat, normTarget) {
				return DerivedPathRule{
					Paths: slices.Clone(rule.Paths),
					Regen: strings.TrimSpace(rule.Regen),
				}, true
			}
		}
	}
	return DerivedPathRule{}, false
}

// IsDerivedPath reports whether target matches any configured derived_paths entry.
func (p RiskPolicy) IsDerivedPath(target string) bool {
	_, ok := p.MatchDerivedRule(target)
	return ok
}

func derivedEntryMatches(pattern, target string) bool {
	if strings.HasSuffix(pattern, "/") {
		dirNoSlash := strings.TrimSuffix(pattern, "/")
		return target == pattern || strings.TrimSuffix(target, "/") == dirNoSlash || strings.HasPrefix(target, pattern)
	}
	return target == pattern
}
func ParseLegacyDerivedMergeRules(raw []byte) ([]schedule.DerivedRule, error) {
	var doc struct {
		DerivedPaths []schedule.DerivedRule `yaml:"derived_paths"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("некорректная секция derived_paths в %s: %w", RepoPolicyRelPath, err)
	}
	for i, rule := range doc.DerivedPaths {
		cmd, err := schedule.ValidateDerivedRegenCommand(rule.Regen)
		if err != nil {
			return nil, err
		}
		norm, err := gitcheck.NormalizeScope(rule.Paths)
		if err != nil || len(norm) == 0 {
			return nil, errors.New("некорректные пути в derived_paths политики репозитория")
		}
		doc.DerivedPaths[i] = schedule.DerivedRule{Paths: norm, Regen: cmd}
	}
	return doc.DerivedPaths, nil
}

func LoadDerivedMergeRules(ctx context.Context, repo gitcheck.Repository, targetHead string) ([]schedule.DerivedRule, error) {
	schedRepo := schedule.Repo{Path: repo.Path, Branch: repo.Branch}
	raw, err := schedule.ReadDerivedPolicy(ctx, schedRepo, targetHead)
	if err != nil {
		return nil, err
	}
	legacy, err := ParseLegacyDerivedMergeRules(raw)
	if err != nil {
		return nil, err
	}
	for _, rule := range legacy {
		if schedule.IsBuiltinDerivedRule(rule) {
			return schedule.LoadDerivedRules(ctx, schedRepo, targetHead)
		}
	}
	return legacy, nil
}
