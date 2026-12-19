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
	deskruntime "vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func insertWaveWorkers(ctx context.Context, q *dbgen.Queries, parent dbgen.PairLockActiveRunRow, parentRunID int64, waveID string, prepared []deskruntime.PreparedWorker) ([]waveWorkerInfo, error) {
	workers := make([]waveWorkerInfo, 0, len(prepared))
	for _, pw := range prepared {
		pathsJSON, err := json.Marshal(pw.AllowedPaths)
		if err != nil {
			return nil, err
		}
		inserted, err := q.WaveInsertWorkerRun(ctx, dbgen.WaveInsertWorkerRunParams{
			TaskID:       parent.TaskID,
			PlanRev:      parent.PlanRev,
			Part:         parent.Part,
			Root:         pw.Root,
			Branch:       pw.Branch,
			BaseSha:      pw.BaseSHA,
			Holder:       pw.Holder,
			SessionMode:  pw.Role,
			WaveID:       waveID,
			ParentRunID:  parentRunID,
			AllowedPaths: json.RawMessage(pathsJSON),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, problem(fmt.Sprintf("Рабочий каталог %q или ветка %q уже заняты активным запуском", pw.Root, pw.Branch))
		}
		if err != nil {
			return nil, err
		}
		workers = append(workers, waveWorkerInfo{
			RunID:        inserted.ID,
			ParentRunID:  parentRunID,
			WaveID:       waveID,
			SessionMode:  pw.Role,
			Holder:       pw.Holder,
			Root:         pw.Root,
			Branch:       pw.Branch,
			BaseSHA:      pw.BaseSHA,
			AllowedPaths: pw.AllowedPaths,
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
	prepared, err := deskruntime.PrepareWave(txCtx, parentSnap, req.Workers, a.repoForBranch)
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
		if err := deskruntime.VerifyWaveParent(parent, parentSnap, prepared); err != nil {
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

func (w work) checkWaveConflicts(taskID string, prepared []deskruntime.PreparedWorker) error {
	q := dbgen.New(w.Tx)
	for _, pw := range prepared {
		occ, err := q.WaveFindActiveOccupation(w.Context, dbgen.WaveFindActiveOccupationParams{
			Root:   pw.Root,
			Branch: pw.Branch,
		})
		if err == nil {
			if occ.Root == pw.Root {
				return problem(fmt.Sprintf("Рабочий каталог %q уже занят активным запуском #%d", pw.Root, occ.ID))
			}
			return problem(fmt.Sprintf("Ветка %q уже занята активным запуском #%d", pw.Branch, occ.ID))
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
			if len(pw.AllowedPaths) == 0 {
				continue
			}
			if overlap := gitcheck.OverlappingPaths(pw.AllowedPaths, activePaths); len(overlap) > 0 {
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

	return deskruntime.WaveStatus(qCtx, dbgen.New(a.db), waveID)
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
		if errors.Is(err, deskruntime.ErrWaveNotFound) {
			return nil, huma.Error404NotFound(err.Error())
		}
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &waveStatusOutput{Body: resp}, nil
	})
}
