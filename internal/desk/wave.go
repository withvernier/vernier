package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
	"vernier/internal/security"
)

var (
	uuidPattern     = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	errWaveNotFound = errors.New("волна не найдена")
)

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

type preparedWorker struct {
	holder       string
	root         string
	branch       string
	baseSHA      string
	role         string
	allowedPaths []string
}

func verifyWaveParentUnchanged(locked dbgen.PairLockActiveRunRow, snap dbgen.RunGetActiveParentForWaveRow, prepared []preparedWorker) error {
	if locked.TaskID != snap.TaskID || locked.PlanRev != snap.PlanRev || locked.Part != snap.Part ||
		locked.Repo != snap.Repo || locked.TargetBranch != snap.TargetBranch || locked.SessionMode != snap.SessionMode {
		return stale
	}
	paths, err := decodeRunPaths(locked.AllowedPaths)
	if err != nil {
		return err
	}
	norm, err := gitcheck.NormalizeScope(paths)
	if err != nil {
		return problem("Некорректный scope родительского запуска: " + err.Error())
	}
	for idx, pw := range prepared {
		if pw.role == "quarantine_spoke" {
			continue
		}
		if locked.SessionMode == "quarantine_spoke" || len(norm) == 0 {
			return problem("родительский запуск не обладает правами записи (allowed_paths пуст)")
		}
		for _, wp := range pw.allowedPaths {
			if !isPathWithinScope(wp, norm) {
				return problem(fmt.Sprintf("воркер #%d: путь %q выходит за пределы allowed_paths родителя (нарушение монотонного сужения ADR-0011)", idx+1, wp))
			}
		}
	}
	return nil
}

func insertWaveWorkers(ctx context.Context, q *dbgen.Queries, parent dbgen.PairLockActiveRunRow, parentRunID int64, waveID string, prepared []preparedWorker) ([]waveWorkerInfo, error) {
	workers := make([]waveWorkerInfo, 0, len(prepared))
	for _, pw := range prepared {
		pathsJSON, err := json.Marshal(pw.allowedPaths)
		if err != nil {
			return nil, err
		}
		inserted, err := q.WaveInsertWorkerRun(ctx, dbgen.WaveInsertWorkerRunParams{
			TaskID:       parent.TaskID,
			PlanRev:      parent.PlanRev,
			Part:         parent.Part,
			Root:         pw.root,
			Branch:       pw.branch,
			BaseSha:      pw.baseSHA,
			Holder:       pw.holder,
			SessionMode:  pw.role,
			WaveID:       waveID,
			ParentRunID:  parentRunID,
			AllowedPaths: json.RawMessage(pathsJSON),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, problem(fmt.Sprintf("Рабочий каталог %q или ветка %q уже заняты активным запуском", pw.root, pw.branch))
		}
		if err != nil {
			return nil, err
		}
		workers = append(workers, waveWorkerInfo{
			RunID:        inserted.ID,
			ParentRunID:  parentRunID,
			WaveID:       waveID,
			SessionMode:  pw.role,
			Holder:       pw.holder,
			Root:         pw.root,
			Branch:       pw.branch,
			BaseSHA:      pw.baseSHA,
			AllowedPaths: pw.allowedPaths,
			StartedAt:    inserted.StartedAt,
		})
	}
	return workers, nil
}

func (a *App) waveSpawn(ctx context.Context, req waveSpawnRequest) (waveSpawnResponse, error) {
	if req.ParentRunID <= 0 {
		return waveSpawnResponse{}, problem("Укажите parent_run_id активного родительского запуска")
	}
	if len(req.Workers) == 0 || len(req.Workers) > 32 {
		return waveSpawnResponse{}, problem("Укажите от 1 до 32 воркеров волны")
	}

	txCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	// Phase 1: Lock-free parent snapshot and Git WorktreeHead/CheckCommit preflight.
	parentSnap, err := dbgen.New(a.db).RunGetActiveParentForWave(txCtx, req.ParentRunID)
	if err != nil {
		return waveSpawnResponse{}, err
	}
	parentPaths, err := decodeRunPaths(parentSnap.AllowedPaths)
	if err != nil {
		return waveSpawnResponse{}, err
	}
	parentNorm, err := gitcheck.NormalizeScope(parentPaths)
	if err != nil {
		return waveSpawnResponse{}, problem("Некорректный scope родительского запуска: " + err.Error())
	}
	prepared, err := a.prepareWaveWorkers(txCtx, parentSnap.Repo, parentSnap.TargetBranch, parentSnap.SessionMode, parentNorm, req.Workers)
	if err != nil {
		return waveSpawnResponse{}, err
	}

	// Phase 2: Short DB transaction guarded by repo advisory lock and per-task item/run locks.
	var resp waveSpawnResponse
	err = pgx.BeginFunc(txCtx, a.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if parentSnap.Repo != "" {
			if err := q.LockRepoAdvisory(txCtx, parentSnap.Repo); err != nil {
				return err
			}
		}
		if _, err := q.LockItemRevForUpdate(txCtx, parentSnap.TaskID); err != nil {
			return err
		}
		w := work{txCtx, tx, a}
		parent, err := q.PairLockActiveRun(txCtx, req.ParentRunID)
		if err != nil {
			return err
		}
		if err := verifyWaveParentUnchanged(parent, parentSnap, prepared); err != nil {
			return err
		}
		if err := w.checkRunTaint(req.ParentRunID, parent.TaskID, "wave_spawn"); err != nil {
			return err
		}
		if err := w.checkWaveConflicts(parent.TaskID, prepared); err != nil {
			return err
		}
		waveID, err := q.WaveGenUUID(txCtx)
		if err != nil {
			return err
		}
		workers, err := insertWaveWorkers(txCtx, q, parent, req.ParentRunID, waveID, prepared)
		if err != nil {
			return err
		}
		newRev, err := q.BumpDeskRev(txCtx)
		if err != nil {
			return err
		}
		if _, err := q.BumpItemRev(txCtx, dbgen.BumpItemRevParams{
			TaskID:    parent.TaskID,
			GlobalRev: newRev,
		}); err != nil {
			return err
		}
		resp = waveSpawnResponse{
			Rev:         newRev,
			WaveID:      waveID,
			ParentRunID: req.ParentRunID,
			TaskID:      parent.TaskID,
			TaskKey:     fmt.Sprintf("VRN-%d", runTaskNumber(parent.Number)),
			Part:        parent.Part,
			Workers:     workers,
		}
		return nil
	})
	if err != nil {
		return waveSpawnResponse{}, err
	}
	a.publishEvent(StreamEvent{Rev: resp.Rev, Kind: "wave_spawn", Task: resp.TaskID})
	return resp, nil
}

func (a *App) prepareWaveWorkers(
	ctx context.Context,
	repoKey, targetBranch, parentMode string,
	parentNorm []string,
	specs []waveWorkerSpec,
) ([]preparedWorker, error) {
	repo, hasRepo := a.repoForBranch(repoKey, targetBranch)
	seenRoots := make(map[string]bool, len(specs))
	seenBranches := make(map[string]bool, len(specs))
	prepared := make([]preparedWorker, 0, len(specs))

	for idx, spec := range specs {
		role := strings.TrimSpace(spec.Role)
		if role == "" {
			role = "wave_worker"
		}
		if role != "wave_worker" && role != "quarantine_spoke" {
			return nil, problem(fmt.Sprintf("воркер #%d: недопустимая роль %q (ожидается wave_worker или quarantine_spoke)", idx+1, role))
		}
		holder, err := parseHolder(spec.Holder, false)
		if err != nil {
			return nil, problem(fmt.Sprintf("воркер #%d: %s", idx+1, err.Error()))
		}
		root := strings.TrimSpace(spec.Root)
		branch := strings.TrimSpace(spec.Branch)
		baseSHA := strings.TrimSpace(spec.BaseSHA)
		if root == "" || branch == "" {
			return nil, problem(fmt.Sprintf("воркер #%d: укажите root и branch", idx+1))
		}
		if seenRoots[root] {
			return nil, problem(fmt.Sprintf("воркер #%d: дублируется рабочий каталог %q внутри волны", idx+1, root))
		}
		if seenBranches[branch] {
			return nil, problem(fmt.Sprintf("воркер #%d: дублируется ветка %q внутри волны", idx+1, branch))
		}
		seenRoots[root] = true
		seenBranches[branch] = true

		var normPaths []string
		if role == "quarantine_spoke" {
			if len(spec.AllowedPaths) > 0 {
				return nil, problem(fmt.Sprintf("воркер #%d: quarantine_spoke должен иметь пустой список allowed_paths (ADR-0011)", idx+1))
			}
			normPaths = []string{}
			if hasRepo && repoKey != "" {
				if baseSHA == "" {
					head, err := repo.WorktreeHead(ctx, root, branch)
					if err != nil {
						return nil, problem(fmt.Sprintf("воркер #%d: %s", idx+1, err.Error()))
					}
					baseSHA = head
				} else if err := repo.CheckCommit(ctx, baseSHA); err != nil {
					return nil, problem(fmt.Sprintf("воркер #%d: %s", idx+1, err.Error()))
				}
			}
		} else {
			if parentMode == "quarantine_spoke" || len(parentNorm) == 0 {
				return nil, problem("родительский запуск не обладает правами записи (allowed_paths пуст)")
			}
			if len(spec.AllowedPaths) == 0 {
				return nil, problem(fmt.Sprintf("воркер #%d: укажите непустой allowed_paths для wave_worker", idx+1))
			}
			normPaths, err = gitcheck.NormalizeScope(spec.AllowedPaths)
			if err != nil {
				return nil, problem(fmt.Sprintf("воркер #%d: %s", idx+1, err.Error()))
			}
			for _, wp := range normPaths {
				if !isPathWithinScope(wp, parentNorm) {
					return nil, problem(fmt.Sprintf("воркер #%d: путь %q выходит за пределы allowed_paths родителя (нарушение монотонного сужения ADR-0011)", idx+1, wp))
				}
			}
			if hasRepo && repoKey != "" {
				head, err := repo.WorktreeHead(ctx, root, branch)
				if err != nil {
					return nil, problem(fmt.Sprintf("воркер #%d: %s", idx+1, err.Error()))
				}
				if baseSHA != "" && baseSHA != head {
					return nil, problem(fmt.Sprintf("воркер #%d: base_sha не совпадает с HEAD рабочего дерева", idx+1))
				}
				baseSHA = head
			}
		}

		prepared = append(prepared, preparedWorker{
			holder:       holder,
			root:         root,
			branch:       branch,
			baseSHA:      baseSHA,
			role:         role,
			allowedPaths: normPaths,
		})
	}

	// Enforce pairwise disjoint allowed_paths among all write workers in the wave.
	for i := 0; i < len(prepared); i++ {
		if len(prepared[i].allowedPaths) == 0 {
			continue
		}
		for j := i + 1; j < len(prepared); j++ {
			if len(prepared[j].allowedPaths) == 0 {
				continue
			}
			if overlap := gitcheck.OverlappingPaths(prepared[i].allowedPaths, prepared[j].allowedPaths); len(overlap) > 0 {
				return nil, problem(fmt.Sprintf("пересечение allowed_paths между воркерами %s и %s: %s",
					prepared[i].holder, prepared[j].holder, formatOverlapPaths(overlap)))
			}
		}
	}
	return prepared, nil
}

func (w work) checkWaveConflicts(taskID string, prepared []preparedWorker) error {
	q := dbgen.New(w.Tx)
	for _, pw := range prepared {
		occ, err := q.WaveFindActiveOccupation(w.Context, dbgen.WaveFindActiveOccupationParams{
			Root:   pw.root,
			Branch: pw.branch,
		})
		if err == nil {
			if occ.Root == pw.root {
				return problem(fmt.Sprintf("Рабочий каталог %q уже занят активным запуском #%d", pw.root, occ.ID))
			}
			return problem(fmt.Sprintf("Ветка %q уже занята активным запуском #%d", pw.branch, occ.ID))
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}

	activeRows, err := q.WaveListActiveWorkersByTask(w.Context, taskID)
	if err != nil {
		return err
	}
	for _, row := range activeRows {
		activePaths, err := decodeRunPaths(row.AllowedPaths)
		if err != nil {
			return err
		}
		if len(activePaths) == 0 {
			continue
		}
		for _, pw := range prepared {
			if len(pw.allowedPaths) == 0 {
				continue
			}
			if overlap := gitcheck.OverlappingPaths(pw.allowedPaths, activePaths); len(overlap) > 0 {
				return problem(fmt.Sprintf("путь %s уже занят активным воркером #%d (%s)",
					formatOverlapPaths(overlap), row.ID, row.Holder))
			}
		}
	}
	return nil
}

func (a *App) waveStatus(ctx context.Context, waveID string) (waveStatusResponse, error) {
	if !uuidPattern.MatchString(waveID) {
		return waveStatusResponse{}, problem("Некорректный формат wave_id (ожидается UUID)")
	}
	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	q := dbgen.New(a.db)
	rows, err := q.WaveListWorkersByWaveID(qCtx, waveID)
	if err != nil {
		return waveStatusResponse{}, err
	}

	var (
		workers        = make([]waveWorkerInfo, 0, len(rows))
		taintedRuns    = make([]waveTaintEntry, 0)
		parentRunID    int64
		taskID, part   string
		taskNum        int
		anyActive      bool
		lineageTainted bool
	)
	for _, row := range rows {
		paths, err := decodeRunPaths(row.AllowedPaths)
		if err != nil {
			return waveStatusResponse{}, err
		}
		if paths == nil {
			paths = []string{}
		}
		taskID = row.TaskID
		taskNum = runTaskNumber(row.Number)
		part = row.Part
		item := waveWorkerInfo{
			RunID:           row.ID,
			ParentRunID:     row.ParentRunID,
			WaveID:          waveID,
			SessionMode:     row.SessionMode,
			Holder:          row.Holder,
			Root:            row.Root,
			Branch:          row.Branch,
			BaseSHA:         row.BaseSha,
			AllowedPaths:    paths,
			Tainted:         row.Tainted,
			TaintSource:     row.TaintSource,
			TaintedAt:       row.TaintedAt,
			TaintEndorsedAt: row.TaintEndorsedAt,
			TaintEndorsedBy: row.TaintEndorsedBy,
			Outcome:         row.Outcome,
			StartedAt:       row.StartedAt,
			EndedAt:         row.EndedAt,
		}
		if parentRunID == 0 {
			parentRunID = item.ParentRunID
		}
		if item.EndedAt == nil {
			anyActive = true
		}
		st := security.TaintState{
			Tainted:    item.Tainted,
			Source:     item.TaintSource,
			TaintedAt:  item.TaintedAt,
			EndorsedAt: item.TaintEndorsedAt,
			EndorsedBy: item.TaintEndorsedBy,
		}
		if st.IsActiveTaint() {
			lineageTainted = true
			taintedRuns = append(taintedRuns, waveTaintEntry{
				RunID:       item.RunID,
				SessionMode: item.SessionMode,
				TaintSource: item.TaintSource,
				TaintedAt:   item.TaintedAt,
			})
		}
		workers = append(workers, item)
	}
	if len(workers) == 0 {
		return waveStatusResponse{}, errWaveNotFound
	}

	parentTainted := false
	if parentRunID > 0 {
		if pRow, err := q.WaveGetParentRunTaint(qCtx, parentRunID); err == nil {
			pSt := security.TaintState{
				Tainted:    pRow.Tainted,
				Source:     pRow.TaintSource,
				TaintedAt:  pRow.TaintedAt,
				EndorsedAt: pRow.TaintEndorsedAt,
				EndorsedBy: pRow.TaintEndorsedBy,
			}
			if pSt.IsActiveTaint() {
				parentTainted = true
				lineageTainted = true
				taintedRuns = append(taintedRuns, waveTaintEntry{
					RunID:       parentRunID,
					SessionMode: pRow.SessionMode,
					TaintSource: pSt.Source,
					TaintedAt:   pSt.TaintedAt,
				})
			}
		}
	}

	status := "completed"
	if anyActive {
		status = "active"
	}
	return waveStatusResponse{
		WaveID:         waveID,
		ParentRunID:    parentRunID,
		TaskID:         taskID,
		TaskKey:        fmt.Sprintf("VRN-%d", taskNum),
		Part:           part,
		Status:         status,
		ParentTainted:  parentTainted,
		LineageTainted: lineageTainted,
		TaintedRuns:    taintedRuns,
		Workers:        workers,
	}, nil
}

type waveSpawnInput struct {
	Body waveSpawnRequest
}

type waveSpawnOutput struct {
	Body waveSpawnResponse
}

type waveStatusInput struct {
	WaveID string `path:"wave_id"`
}

type waveStatusOutput struct {
	Body waveStatusResponse
}

func (a *App) registerWaveAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID:      "post-wave-spawn",
		Method:           http.MethodPost,
		Path:             "/api/waves/spawn",
		Summary:          "Spawn a wave of isolated child worker runs with monotonic scope narrowing",
		MaxBodyBytes:     maxAPIBodyBytes,
		SkipValidateBody: true,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusConflict,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *waveSpawnInput) (*waveSpawnOutput, error) {
		p := principalFromContext(ctx)
		if !p.IsOperator() && !p.IsAgent() {
			return nil, huma.Error403Forbidden("Доступ к запуску волн запрещён.")
		}
		resp, err := a.waveSpawn(ctx, in.Body)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &waveSpawnOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-wave-status",
		Method:      http.MethodGet,
		Path:        "/api/waves/{wave_id}",
		Summary:     "Read wave worker statuses and lineage-scoped taint summary",
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *waveStatusInput) (*waveStatusOutput, error) {
		p := principalFromContext(ctx)
		if !p.IsOperator() && !p.IsAgent() {
			return nil, huma.Error403Forbidden("Доступ к статусу волны запрещён.")
		}
		resp, err := a.waveStatus(ctx, strings.TrimSpace(in.WaveID))
		if errors.Is(err, errWaveNotFound) {
			return nil, huma.Error404NotFound(err.Error())
		}
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &waveStatusOutput{Body: resp}, nil
	})
}
