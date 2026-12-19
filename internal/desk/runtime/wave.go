package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
)

type WaveWorkerSpec struct {
	Holder       string   `json:"holder"`
	Root         string   `json:"root"`
	Branch       string   `json:"branch"`
	BaseSHA      string   `json:"base_sha"`
	AllowedPaths []string `json:"allowed_paths"`
	Role         string   `json:"role,omitempty"`
}

// PreparedWorker is a normalized worker with its worktree and scope checked.
type PreparedWorker WaveWorkerSpec

// isPathWithinScope verifies strict Progent monotonic narrowing (ADR-0011):
// a worker path (exact file or directory ending with "/") is covered iff it matches
// an exact parent entry or sits strictly inside a parent directory entry ending with "/".
func isPathWithinScope(workerPath string, parentScope []string) bool {
	for _, pp := range parentScope {
		if pp == workerPath {
			return true
		}
		if strings.HasSuffix(pp, "/") && strings.HasPrefix(workerPath, pp) {
			return true
		}
	}
	return false
}

func waveParentScope(raw json.RawMessage) ([]string, error) {
	paths, err := deskkit.DecodeRunPaths(raw)
	if err != nil {
		return nil, err
	}
	norm, err := gitcheck.NormalizeScope(paths)
	if err != nil {
		return nil, deskkit.Problem("Некорректный scope родительского запуска: " + err.Error())
	}
	return norm, nil
}

func checkWorkerPaths(index int, paths, parent []string) error {
	for _, wp := range paths {
		if !isPathWithinScope(wp, parent) {
			return deskkit.Problem(fmt.Sprintf("воркер #%d: путь %q выходит за пределы allowed_paths родителя (нарушение монотонного сужения ADR-0011)", index+1, wp))
		}
	}
	return nil
}

// VerifyWaveParent rechecks the prepared scope against the locked run before insertion.
func VerifyWaveParent(locked dbgen.PairLockActiveRunRow, snap dbgen.RunGetActiveParentForWaveRow, prepared []PreparedWorker) error {
	if locked.TaskID != snap.TaskID || locked.PlanRev != snap.PlanRev || locked.Part != snap.Part ||
		locked.Repo != snap.Repo || locked.TargetBranch != snap.TargetBranch || locked.SessionMode != snap.SessionMode {
		return deskkit.Stale
	}
	norm, err := waveParentScope(locked.AllowedPaths)
	if err != nil {
		return err
	}
	for idx, pw := range prepared {
		if pw.Role == "quarantine_spoke" {
			continue
		}
		if locked.SessionMode == "quarantine_spoke" || len(norm) == 0 {
			return deskkit.Problem("родительский запуск не обладает правами записи (allowed_paths пуст)")
		}
		if err := checkWorkerPaths(idx, pw.AllowedPaths, norm); err != nil {
			return err
		}
	}
	return nil
}

// PrepareWave checks paths and worktrees before Desk acquires any transaction locks.
func PrepareWave(ctx context.Context, snap dbgen.RunGetActiveParentForWaveRow, specs []WaveWorkerSpec,
	repoForBranch func(string, string) (gitcheck.Repository, bool),
) ([]PreparedWorker, error) {
	parentNorm, err := waveParentScope(snap.AllowedPaths)
	if err != nil {
		return nil, err
	}
	repo, hasRepo := repoForBranch(snap.Repo, snap.TargetBranch)
	seenRoots := make(map[string]bool, len(specs))
	seenBranches := make(map[string]bool, len(specs))
	prepared := make([]PreparedWorker, 0, len(specs))

	for idx, spec := range specs {
		role := strings.TrimSpace(spec.Role)
		if role == "" {
			role = "wave_worker"
		}
		if role != "wave_worker" && role != "quarantine_spoke" {
			return nil, deskkit.Problem(fmt.Sprintf("воркер #%d: недопустимая роль %q (ожидается wave_worker или quarantine_spoke)", idx+1, role))
		}
		holder, err := deskkit.ParseHolder(spec.Holder, false)
		if err != nil {
			return nil, deskkit.Problem(fmt.Sprintf("воркер #%d: %s", idx+1, err.Error()))
		}
		root := strings.TrimSpace(spec.Root)
		branch := strings.TrimSpace(spec.Branch)
		baseSHA := strings.TrimSpace(spec.BaseSHA)
		if root == "" || branch == "" {
			return nil, deskkit.Problem(fmt.Sprintf("воркер #%d: укажите root и branch", idx+1))
		}
		if seenRoots[root] {
			return nil, deskkit.Problem(fmt.Sprintf("воркер #%d: дублируется рабочий каталог %q внутри волны", idx+1, root))
		}
		if seenBranches[branch] {
			return nil, deskkit.Problem(fmt.Sprintf("воркер #%d: дублируется ветка %q внутри волны", idx+1, branch))
		}
		seenRoots[root] = true
		seenBranches[branch] = true

		var normPaths []string
		if role == "quarantine_spoke" {
			if len(spec.AllowedPaths) > 0 {
				return nil, deskkit.Problem(fmt.Sprintf("воркер #%d: quarantine_spoke должен иметь пустой список allowed_paths (ADR-0011)", idx+1))
			}
			normPaths = []string{}
			if hasRepo && snap.Repo != "" {
				if baseSHA == "" {
					head, err := repo.WorktreeHead(ctx, root, branch)
					if err != nil {
						return nil, deskkit.Problem(fmt.Sprintf("воркер #%d: %s", idx+1, err.Error()))
					}
					baseSHA = head
				} else if err := repo.CheckCommit(ctx, baseSHA); err != nil {
					return nil, deskkit.Problem(fmt.Sprintf("воркер #%d: %s", idx+1, err.Error()))
				}
			}
		} else {
			if snap.SessionMode == "quarantine_spoke" || len(parentNorm) == 0 {
				return nil, deskkit.Problem("родительский запуск не обладает правами записи (allowed_paths пуст)")
			}
			if len(spec.AllowedPaths) == 0 {
				return nil, deskkit.Problem(fmt.Sprintf("воркер #%d: укажите непустой allowed_paths для wave_worker", idx+1))
			}
			normPaths, err = gitcheck.NormalizeScope(spec.AllowedPaths)
			if err != nil {
				return nil, deskkit.Problem(fmt.Sprintf("воркер #%d: %s", idx+1, err.Error()))
			}
			if err := checkWorkerPaths(idx, normPaths, parentNorm); err != nil {
				return nil, err
			}
			if hasRepo && snap.Repo != "" {
				head, err := repo.WorktreeHead(ctx, root, branch)
				if err != nil {
					return nil, deskkit.Problem(fmt.Sprintf("воркер #%d: %s", idx+1, err.Error()))
				}
				if baseSHA != "" && baseSHA != head {
					return nil, deskkit.Problem(fmt.Sprintf("воркер #%d: base_sha не совпадает с HEAD рабочего дерева", idx+1))
				}
				baseSHA = head
			}
		}

		prepared = append(prepared, PreparedWorker{
			Holder:       holder,
			Root:         root,
			Branch:       branch,
			BaseSHA:      baseSHA,
			Role:         role,
			AllowedPaths: normPaths,
		})
	}

	// Enforce pairwise disjoint allowed_paths among all write workers in the wave.
	for i := 0; i < len(prepared); i++ {
		if len(prepared[i].AllowedPaths) == 0 {
			continue
		}
		for j := i + 1; j < len(prepared); j++ {
			if len(prepared[j].AllowedPaths) == 0 {
				continue
			}
			if overlap := gitcheck.OverlappingPaths(prepared[i].AllowedPaths, prepared[j].AllowedPaths); len(overlap) > 0 {
				return nil, deskkit.Problem(fmt.Sprintf("пересечение allowed_paths между воркерами %s и %s: %s",
					prepared[i].Holder, prepared[j].Holder, deskkit.FormatOverlapPaths(overlap)))
			}
		}
	}
	return prepared, nil
}
