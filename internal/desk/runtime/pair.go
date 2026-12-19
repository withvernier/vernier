package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
)

// CheckPairCheckout verifies the pinned base, allowed paths and test integrity.
// The caller holds the run lock and validates authorization before calling it.
func CheckPairCheckout(ctx context.Context, repo gitcheck.Repository, root, branch, base, requested, part string, allowed []string) (string, gitcheck.TestWeakeningReport, error) {
	var empty gitcheck.TestWeakeningReport
	head, err := repo.WorktreeHead(ctx, root, branch)
	if err != nil {
		return "", empty, err
	}
	sha := strings.TrimSpace(requested)
	if sha == "" {
		sha = head
	} else if sha != head {
		return "", empty, fmt.Errorf("Указанный SHA не совпадает с HEAD рабочего дерева")
	}
	if !repo.Contains(ctx, base, sha) {
		return "", empty, fmt.Errorf("HEAD не содержит исходный коммит pair-запуска")
	}
	if err := repo.CheckDiff(ctx, base, sha, allowed); err != nil {
		return "", empty, fmt.Errorf("%s: %w", part, err)
	}
	report, err := repo.CheckTestWeakening(ctx, base, sha)
	if err != nil {
		return "", empty, fmt.Errorf("Проверка ослабления тестов не выполнена: %w", err)
	}
	return sha, report, nil
}

type PairStartInput struct {
	Project, Repo, Title          string
	Paths                         []string
	Holder, Root, Branch, BaseSHA string
}

type PreparedPairStart struct {
	RepoKey, Title                string
	Paths                         []string
	Holder, Root, Branch, BaseSHA string
}

// PreparePairStart validates all inputs before the caller acquires database locks.
func PreparePairStart(ctx context.Context, in PairStartInput, activeBranch string, resolve func(string, string) (gitcheck.Repository, bool), checkSecrets func(context.Context, ...string) error, parseHolder func(string, bool) (string, error)) (PreparedPairStart, error) {
	var out PreparedPairStart
	if in.Project == "" {
		return out, deskkit.Problem("Режим pair доступен только для подключённого рабочего проекта")
	}
	out.RepoKey = strings.TrimSpace(in.Repo)
	if out.RepoKey == "" {
		out.RepoKey = in.Project
	}
	if out.RepoKey != in.Project {
		return out, deskkit.Problem("Репозиторий не совпадает с подключённым рабочим проектом")
	}
	repo, ok := resolve(out.RepoKey, activeBranch)
	if !ok {
		return out, deskkit.Problem("Репозиторий не подключен")
	}
	out.Title = strings.TrimSpace(in.Title)
	if out.Title == "" || len([]rune(out.Title)) > 160 {
		return out, deskkit.Problem("Укажите название задачи до 160 символов")
	}
	if err := checkSecrets(ctx, out.Title); err != nil {
		return out, err
	}
	if len(in.Paths) == 0 {
		return out, deskkit.Problem("Укажите хотя бы один разрешённый путь (paths)")
	}
	paths, err := gitcheck.NormalizeScope(in.Paths)
	if err != nil {
		return out, deskkit.Problem(err.Error())
	}
	rawHolder := strings.TrimSpace(in.Holder)
	if rawHolder == "" {
		rawHolder = "operator"
	}
	out.Holder, err = parseHolder(rawHolder, false)
	if err != nil {
		return out, err
	}
	out.Root, out.Branch = strings.TrimSpace(in.Root), strings.TrimSpace(in.Branch)
	sha, err := repo.WorktreeHead(ctx, out.Root, out.Branch)
	if err != nil {
		return out, deskkit.Problem(err.Error())
	}
	if base := strings.TrimSpace(in.BaseSHA); base != "" && base != sha {
		return out, deskkit.Problem("base_sha не совпадает с HEAD рабочего дерева")
	}
	out.Paths, err = pairScope(out.Root, paths)
	if err != nil {
		return out, deskkit.Problem(err.Error())
	}
	out.BaseSHA = sha
	return out, nil
}

// pairScope resolves validated operands in the verified checkout. Missing paths
// stay exact unless the operator explicitly requested a future directory.
func pairScope(root string, paths []string) ([]string, error) {
	tree, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("не удалось открыть рабочее дерево pair: %w", err)
	}
	defer tree.Close()
	for i, name := range paths {
		if strings.HasSuffix(name, "/") {
			continue
		}
		info, err := tree.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("не удалось проверить путь pair %q: %w", name, err)
		}
		if info.IsDir() {
			paths[i] += "/"
		}
	}
	// Apply the same symlink, nested repository and file checks as check-write.
	if err := gitcheck.CheckWritePaths(root, paths, paths); err != nil {
		return nil, err
	}
	return gitcheck.NormalizeScope(paths)
}
