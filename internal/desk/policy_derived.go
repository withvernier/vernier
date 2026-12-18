package desk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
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
		rules = append(rules, DerivedPathRule{
			Paths: paths,
			Regen: strings.TrimSpace(r.Regen),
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
	for seg := range strings.SplitSeq(s, "/") {
		if seg == ".." {
			return "", fmt.Errorf("переход '..' запрещён в derived_paths: %q", raw)
		}
		if strings.EqualFold(seg, ".git") {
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

// ValidateDerivedPaths validates all configured derived_paths rules, rejecting empty paths and traversal.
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
func validateDerivedRegenCommand(raw string) (string, error) {
	cmd := strings.TrimSpace(raw)
	if cmd == "" || strings.ContainsAny(cmd, "\x00\r\n") {
		return "", errors.New("некорректная команда regen в derived_paths")
	}
	lower := strings.ToLower(cmd)
	for _, bad := range []string{"sudo ", "sudo\t", "mkfs", "dd if=", ":(){"} {
		if strings.Contains(lower, bad) {
			return "", errors.New("небезопасная команда regen в derived_paths")
		}
	}
	for rest := lower; ; {
		idx := strings.Index(rest, "rm -rf /")
		if idx < 0 {
			return cmd, nil
		}
		after := rest[idx+len("rm -rf /"):]
		if after == "" || strings.ContainsAny(after[:1], " \t;|&*") {
			return "", errors.New("небезопасная команда regen в derived_paths")
		}
		rest = after
	}
}

func parseLegacyDerivedMergeRules(raw []byte) ([]derivedMergeRule, error) {
	var doc struct {
		DerivedPaths []derivedMergeRule `yaml:"derived_paths"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("некорректная секция derived_paths в %s: %w", repoPolicyRelPath, err)
	}
	for i, rule := range doc.DerivedPaths {
		cmd, err := validateDerivedRegenCommand(rule.Regen)
		if err != nil {
			return nil, err
		}
		norm, err := gitcheck.NormalizeScope(rule.Paths)
		if err != nil || len(norm) == 0 {
			return nil, errors.New("некорректные пути в derived_paths политики репозитория")
		}
		doc.DerivedPaths[i] = derivedMergeRule{Paths: norm, Regen: cmd}
	}
	return doc.DerivedPaths, nil
}

func loadDerivedMergeRules(ctx context.Context, repo gitcheck.Repository, targetHead string) ([]derivedMergeRule, error) {
	schedRepo := schedule.Repo{Path: repo.Path, Branch: repo.Branch}
	raw, err := schedule.ReadDerivedPolicy(ctx, schedRepo, targetHead)
	if err != nil {
		return nil, err
	}
	legacy, err := parseLegacyDerivedMergeRules(raw)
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

func regenerateLegacyConflicts(ctx context.Context, gitDir, workDir, tmpRoot, base string, matched, policy []derivedMergeRule) (string, error) {
	var commands, allowed []string
	for _, rule := range matched {
		if !slices.Contains(commands, rule.Regen) {
			commands = append(commands, rule.Regen)
		}
	}
	for _, command := range commands {
		if err := runDerivedCommand(ctx, workDir, command); err != nil {
			return "", err
		}
	}
	for _, rule := range policy {
		allowed = append(allowed, rule.Paths...)
	}
	tree, _, err := stageAndVerifyDerivedTree(ctx, gitDir, workDir, base, filepath.Join(tmpRoot, "after.index"), allowed)
	return tree, err
}

func verifyBuiltinDerivedOutputs(ctx context.Context, gitDir, workDir, base, index string, rule derivedMergeRule) (string, error) {
	scope := []string{"internal/desk/dbgen/"}
	if rule.Regen == schedule.DerivedAPI {
		scope = []string{"web/openapi.json", "web/src/api/generated/"}
	}
	tree, changed, err := stageAndVerifyDerivedTree(ctx, gitDir, workDir, base, index, scope)
	if err != nil {
		return "", err
	}
	for _, path := range changed {
		if slices.Contains(rule.Paths, path) {
			continue
		}
		entry, err := runScratchGit(ctx, gitDir, workDir, index, "ls-tree", base, "--", path)
		if err != nil || entry != "" || !generatedWorkFile(rule.Regen, workDir, path) {
			return "", fmt.Errorf("перегенерация изменила путь %q вне разрешённых outputs", path)
		}
	}
	return tree, nil
}

func generatedWorkFile(recipe, workDir, path string) bool {
	file, err := os.Open(filepath.Join(workDir, filepath.FromSlash(path)))
	if err != nil {
		return false
	}
	defer file.Close()
	header, err := io.ReadAll(io.LimitReader(file, 256))
	return err == nil && schedule.GeneratedOutput(recipe, path, string(header))
}

func checkBuiltinRegenInputs(workDir, recipe string) error {
	if err := filepath.WalkDir(workDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("символическая ссылка в дереве перегенерации: %s", entry.Name())
		}
		return nil
	}); err != nil {
		return err
	}
	if recipe != schedule.DerivedSQL {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(workDir, "sqlc.yaml"))
	if err != nil {
		return err
	}
	var config struct {
		Plugins []yaml.Node
		SQL     []struct{ Codegen []yaml.Node }
	}
	if err := yaml.Unmarshal(raw, &config); err != nil {
		return err
	}
	if len(config.Plugins) > 0 || slices.ContainsFunc(config.SQL, func(v struct{ Codegen []yaml.Node }) bool {
		return len(v.Codegen) > 0
	}) {
		return errors.New("сторонние плагины sqlc запрещены при перегенерации derived_paths")
	}
	return nil
}
