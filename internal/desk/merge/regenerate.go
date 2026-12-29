package merge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"

	"vernier/internal/schedule"
)

func RegenerateDerivedConflicts(ctx context.Context, gitDir, workDir, tmpRoot, base string, conflicts []string, rules, policy []schedule.DerivedRule, timeout time.Duration) (string, error) {
	if !schedule.IsBuiltinDerivedRule(rules[0]) {
		return regenerateLegacyConflicts(ctx, gitDir, workDir, tmpRoot, base, rules, policy, timeout)
	}
	repeatDir := filepath.Join(tmpRoot, "repeat")
	if err := os.Mkdir(repeatDir, 0700); err != nil {
		return "", err
	}
	workIdx := filepath.Join(tmpRoot, "work.index")
	repeatIdx := filepath.Join(tmpRoot, "repeat.index")
	if _, err := RunScratchGit(ctx, gitDir, repeatDir, repeatIdx, "read-tree", base); err != nil {
		return "", err
	}
	if _, err := RunScratchGit(ctx, gitDir, repeatDir, repeatIdx, "checkout-index", "-a", "-f"); err != nil {
		return "", err
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type regenTarget struct {
		dir string
		idx string
	}
	targets := [2]regenTarget{
		{dir: workDir, idx: workIdx},
		{dir: repeatDir, idx: repeatIdx},
	}
	var trees [2]string
	var errs [2]error
	var wg sync.WaitGroup
	for i, target := range targets {
		wg.Add(1)
		go func(slot int, t regenTarget) {
			defer wg.Done()
			tree, err := runBuiltinDerivedRegenOnce(runCtx, gitDir, t.dir, t.idx, base, conflicts, rules, timeout)
			if err != nil {
				errs[slot] = err
				cancel()
				return
			}
			trees[slot] = tree
		}(i, target)
	}
	wg.Wait()

	for _, err := range errs {
		if err != nil {
			return "", err
		}
	}
	if trees[0] != trees[1] {
		return "", errors.New("перегенерация derived_paths невоспроизводима")
	}
	return trees[0], nil
}

func runBuiltinDerivedRegenOnce(ctx context.Context, gitDir, dir, idx, base string, conflicts []string, rules []schedule.DerivedRule, timeout time.Duration) (string, error) {
	tree := base
	for _, rule := range rules {
		if err := runMergeRegen(ctx, dir, rule.Regen, timeout); err != nil {
			return "", err
		}
		nextTree, err := verifyBuiltinDerivedOutputs(ctx, gitDir, dir, tree, idx, rule)
		if err != nil {
			return "", err
		}
		tree = nextTree
	}
	for _, path := range conflicts {
		if err := VerifyDerivedWorkFile(dir, path); err != nil {
			return "", err
		}
	}
	return tree, nil
}

func runMergeRegen(ctx context.Context, workDir, recipe string, timeout time.Duration) error {
	if err := checkBuiltinRegenInputs(workDir, recipe); err != nil {
		return err
	}
	switch recipe {
	case schedule.DerivedSQL:
		return RunDerivedWithTimeout(ctx, workDir, "go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.29.0 generate", timeout)
	case schedule.DerivedAPI:
		web := filepath.Join(workDir, "web")
		modules := filepath.Join(web, "node_modules")
		if _, err := os.Lstat(modules); !errors.Is(err, os.ErrNotExist) {
			return errors.New("недопустимый путь web/node_modules в дереве слияния")
		}
		if err := RunDerivedWithTimeout(ctx, workDir, "go run -mod=readonly scripts/gen_openapi.go -out web/openapi.json", timeout); err != nil {
			return err
		}
		err := RunDerivedWithTimeout(ctx, web, "bun install --frozen-lockfile --ignore-scripts && bun ./node_modules/.bin/orval --config orval.config.ts", timeout)
		return errors.Join(err, os.RemoveAll(modules))
	default:
		return errors.New("неподдерживаемая команда перегенерации derived_paths")
	}
}

func regenerateLegacyConflicts(ctx context.Context, gitDir, workDir, tmpRoot, base string, matched, policy []schedule.DerivedRule, timeout time.Duration) (string, error) {
	var commands, allowed []string
	for _, rule := range matched {
		if !slices.Contains(commands, rule.Regen) {
			commands = append(commands, rule.Regen)
		}
	}
	for _, command := range commands {
		if err := RunDerivedWithTimeout(ctx, workDir, command, timeout); err != nil {
			return "", err
		}
	}
	for _, rule := range policy {
		allowed = append(allowed, rule.Paths...)
	}
	tree, _, err := StageAndVerifyDerivedTree(ctx, gitDir, workDir, base, filepath.Join(tmpRoot, "after.index"), allowed)
	return tree, err
}

func verifyBuiltinDerivedOutputs(ctx context.Context, gitDir, workDir, base, index string, rule schedule.DerivedRule) (string, error) {
	scope := []string{"internal/desk/dbgen/"}
	if rule.Regen == schedule.DerivedAPI {
		scope = []string{"web/openapi.json", "web/src/api/generated/"}
	}
	tree, changed, err := StageAndVerifyDerivedTree(ctx, gitDir, workDir, base, index, scope)
	if err != nil {
		return "", err
	}
	for _, path := range changed {
		if slices.Contains(rule.Paths, path) {
			continue
		}
		entry, err := RunScratchGit(ctx, gitDir, workDir, index, "ls-tree", base, "--", path)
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
