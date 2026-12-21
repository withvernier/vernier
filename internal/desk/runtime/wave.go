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

// PreparedWorker is a normalized worker with its worktree, scope, and shared convention checked.
type PreparedWorker struct {
	Holder          string
	Root            string
	Branch          string
	BaseSHA         string
	AllowedPaths    []string
	Role            string
	ConventionBlock string
}

// DiagnoseParallelism evaluates path overlaps, package coupling, and suggested DAG layers for the wave.
func (r WaveSpawnRequest) DiagnoseParallelism() WaveDiagnostic {
	return DiagnoseWaveParallelism(r.Workers)
}

// SharedConventionBlock renders the canonical Shared Convention Block for the wave request.
func (r WaveSpawnRequest) SharedConventionBlock(task, part string, parentScope, sharedBoundaries []string) string {
	return BuildSharedConventionBlock(WaveConventionSpec{
		Task:             task,
		Part:             part,
		ParentScope:      parentScope,
		SharedBoundaries: sharedBoundaries,
		Workers:          r.Workers,
	})
}

// FormatWorkerContext prepends the wave's cache-friendly Shared Convention Block before
// the worker's assigned scope summary and task instruction.
func (pw PreparedWorker) FormatWorkerContext(instruction string) string {
	var b strings.Builder
	if conv := strings.TrimSpace(pw.ConventionBlock); conv != "" {
		b.WriteString(conv)
		b.WriteString("\n\n")
	}
	b.WriteString("### Assigned Worker Scope\n")
	fmt.Fprintf(&b, "- Worker: %s\n", nonEmptyOrDash(strings.TrimSpace(pw.Holder)))
	fmt.Fprintf(&b, "- Role: %s\n", nonEmptyOrDash(strings.TrimSpace(pw.Role)))
	fmt.Fprintf(&b, "- Branch: %s\n", nonEmptyOrDash(strings.TrimSpace(pw.Branch)))
	fmt.Fprintf(&b, "- Worktree: %s\n", nonEmptyOrDash(strings.TrimSpace(pw.Root)))
	if pw.Role == "quarantine_spoke" || len(pw.AllowedPaths) == 0 {
		b.WriteString("- Allowed Paths: (read-only)\n")
	} else {
		fmt.Fprintf(&b, "- Allowed Paths: %s\n", strings.Join(pw.AllowedPaths, ", "))
	}
	if instr := strings.TrimSpace(instruction); instr != "" {
		b.WriteString("\n")
		b.WriteString(instr)
		b.WriteString("\n")
	}
	return b.String()
}

// WaveConventionForParent builds the canonical Shared Convention Block using a parent run snapshot.
func WaveConventionForParent(snap dbgen.RunGetActiveParentForWaveRow, specs []WaveWorkerSpec, sharedBoundaries ...string) (string, error) {
	parentNorm, err := waveParentScope(snap.AllowedPaths)
	if err != nil {
		return "", err
	}
	return BuildSharedConventionBlock(WaveConventionSpec{
		Task:             waveTaskLabel(snap),
		Part:             snap.Part,
		ParentScope:      parentNorm,
		SharedBoundaries: sharedBoundaries,
		Workers:          specs,
	}), nil
}

func waveTaskLabel(snap dbgen.RunGetActiveParentForWaveRow) string {
	if num := deskkit.RunTaskNumber(snap.Number); num > 0 {
		return fmt.Sprintf("VRN-%d", num)
	}
	return strings.TrimSpace(snap.TaskID)
}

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

// PrepareWave checks paths, worktrees, and overlap diagnostics before Desk acquires any transaction locks.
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
	normalizedSpecs := make([]WaveWorkerSpec, 0, len(specs))

	for idx, spec := range specs {
		pw, err := prepareSingleWorker(ctx, idx, snap, spec, parentNorm, repo, hasRepo, seenRoots, seenBranches)
		if err != nil {
			return nil, err
		}
		prepared = append(prepared, pw)
		normalizedSpecs = append(normalizedSpecs, WaveWorkerSpec{
			Holder:       pw.Holder,
			Root:         pw.Root,
			Branch:       pw.Branch,
			BaseSHA:      pw.BaseSHA,
			AllowedPaths: pw.AllowedPaths,
			Role:         pw.Role,
		})
	}

	diag := DiagnoseWaveParallelism(normalizedSpecs)
	if len(diag.Overlaps) > 0 {
		return nil, deskkit.Problem(FormatWaveOverlapProblem(diag))
	}

	convention := BuildSharedConventionBlock(WaveConventionSpec{
		Task:        waveTaskLabel(snap),
		Part:        snap.Part,
		ParentScope: parentNorm,
		Workers:     normalizedSpecs,
	})
	for i := range prepared {
		prepared[i].ConventionBlock = convention
	}
	return prepared, nil
}

func prepareSingleWorker(
	ctx context.Context,
	idx int,
	snap dbgen.RunGetActiveParentForWaveRow,
	spec WaveWorkerSpec,
	parentNorm []string,
	repo gitcheck.Repository,
	hasRepo bool,
	seenRoots, seenBranches map[string]bool,
) (PreparedWorker, error) {
	role := strings.TrimSpace(spec.Role)
	if role == "" {
		role = "wave_worker"
	}
	if role != "wave_worker" && role != "quarantine_spoke" {
		return PreparedWorker{}, deskkit.Problem(fmt.Sprintf("воркер #%d: недопустимая роль %q (ожидается wave_worker или quarantine_spoke)", idx+1, role))
	}
	holder, err := deskkit.ParseHolder(spec.Holder, false)
	if err != nil {
		return PreparedWorker{}, deskkit.Problem(fmt.Sprintf("воркер #%d: %s", idx+1, err.Error()))
	}
	root := strings.TrimSpace(spec.Root)
	branch := strings.TrimSpace(spec.Branch)
	baseSHA := strings.TrimSpace(spec.BaseSHA)
	if root == "" || branch == "" {
		return PreparedWorker{}, deskkit.Problem(fmt.Sprintf("воркер #%d: укажите root и branch", idx+1))
	}
	if seenRoots[root] {
		return PreparedWorker{}, deskkit.Problem(fmt.Sprintf("воркер #%d: дублируется рабочий каталог %q внутри волны", idx+1, root))
	}
	if seenBranches[branch] {
		return PreparedWorker{}, deskkit.Problem(fmt.Sprintf("воркер #%d: дублируется ветка %q внутри волны", idx+1, branch))
	}
	seenRoots[root] = true
	seenBranches[branch] = true

	var normPaths []string
	if role == "quarantine_spoke" {
		if len(spec.AllowedPaths) > 0 {
			return PreparedWorker{}, deskkit.Problem(fmt.Sprintf("воркер #%d: quarantine_spoke должен иметь пустой список allowed_paths (ADR-0011)", idx+1))
		}
		normPaths = []string{}
		if hasRepo && snap.Repo != "" {
			baseSHA, err = resolveSpokeBaseSHA(ctx, idx, repo, root, branch, baseSHA)
			if err != nil {
				return PreparedWorker{}, err
			}
		}
	} else {
		if snap.SessionMode == "quarantine_spoke" || len(parentNorm) == 0 {
			return PreparedWorker{}, deskkit.Problem("родительский запуск не обладает правами записи (allowed_paths пуст)")
		}
		if len(spec.AllowedPaths) == 0 {
			return PreparedWorker{}, deskkit.Problem(fmt.Sprintf("воркер #%d: укажите непустой allowed_paths для wave_worker", idx+1))
		}
		normPaths, err = gitcheck.NormalizeScope(spec.AllowedPaths)
		if err != nil {
			return PreparedWorker{}, deskkit.Problem(fmt.Sprintf("воркер #%d: %s", idx+1, err.Error()))
		}
		if err := checkWorkerPaths(idx, normPaths, parentNorm); err != nil {
			return PreparedWorker{}, err
		}
		if hasRepo && snap.Repo != "" {
			head, err := repo.WorktreeHead(ctx, root, branch)
			if err != nil {
				return PreparedWorker{}, deskkit.Problem(fmt.Sprintf("воркер #%d: %s", idx+1, err.Error()))
			}
			if baseSHA != "" && baseSHA != head {
				return PreparedWorker{}, deskkit.Problem(fmt.Sprintf("воркер #%d: base_sha не совпадает с HEAD рабочего дерева", idx+1))
			}
			baseSHA = head
		}
	}

	return PreparedWorker{
		Holder:       holder,
		Root:         root,
		Branch:       branch,
		BaseSHA:      baseSHA,
		Role:         role,
		AllowedPaths: normPaths,
	}, nil
}

func resolveSpokeBaseSHA(ctx context.Context, idx int, repo gitcheck.Repository, root, branch, baseSHA string) (string, error) {
	if baseSHA == "" {
		head, err := repo.WorktreeHead(ctx, root, branch)
		if err != nil {
			return "", deskkit.Problem(fmt.Sprintf("воркер #%d: %s", idx+1, err.Error()))
		}
		return head, nil
	}
	if err := repo.CheckCommit(ctx, baseSHA); err != nil {
		return "", deskkit.Problem(fmt.Sprintf("воркер #%d: %s", idx+1, err.Error()))
	}
	return baseSHA, nil
}
