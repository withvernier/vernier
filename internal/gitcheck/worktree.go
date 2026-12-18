package gitcheck

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
)

// WorktreeHead resolves only a branch registered to this repository at the supplied root.
func (r Repository) WorktreeHead(ctx context.Context, root, branch string) (string, error) {
	if !filepath.IsAbs(root) || branch == "" || branch == r.Branch {
		return "", errors.New("для задачи нужен рабочий каталог на отдельной ветке")
	}
	listing, err := r.git(ctx, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return "", errors.New("не удалось получить список рабочих деревьев")
	}
	for record := range strings.SplitSeq(listing, "\x00\x00") {
		fields := strings.Split(record, "\x00")
		if fields[0] != "worktree "+root {
			continue
		}
		path, e := filepath.EvalSymlinks(root)
		if e != nil || path != root {
			break
		}
		var sha, ref string
		for _, field := range fields[1:] {
			switch {
			case strings.HasPrefix(field, "HEAD "):
				sha = strings.TrimPrefix(field, "HEAD ")
			case strings.HasPrefix(field, "branch "):
				ref = strings.TrimPrefix(field, "branch ")
			case strings.HasPrefix(field, "prunable"):
				return "", errors.New("рабочее дерево недоступно")
			}
		}
		if ref != "refs/heads/"+branch {
			break
		}
		head, e := r.Head(ctx, branch)
		if e == nil && head == sha {
			return sha, nil
		}
	}
	return "", errors.New("Git не подтвердил рабочую ветку и каталог проекта")
}

func (r Repository) Contains(ctx context.Context, base, head string) bool {
	if !shaPattern.MatchString(base) || !shaPattern.MatchString(head) {
		return false
	}
	_, err := r.git(ctx, "merge-base", "--is-ancestor", base, head)
	return err == nil
}
