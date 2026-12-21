package transaction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	deskruntime "vernier/internal/desk/runtime"
)

func insertWaveWorkers(ctx context.Context, q *dbgen.Queries, parent dbgen.PairLockActiveRunRow, parentRunID int64, waveID string, prepared []deskruntime.PreparedWorker) ([]WaveWorkerInfo, error) {
	workers := make([]WaveWorkerInfo, 0, len(prepared))
	for _, pw := range prepared {
		pathsJSON, err := json.Marshal(pw.AllowedPaths)
		if err != nil {
			return nil, err
		}
		inserted, err := q.WaveInsertWorkerRun(ctx, dbgen.WaveInsertWorkerRunParams{
			TaskID:          parent.TaskID,
			PlanRev:         parent.PlanRev,
			Part:            parent.Part,
			Root:            pw.Root,
			Branch:          pw.Branch,
			BaseSha:         pw.BaseSHA,
			Holder:          pw.Holder,
			SessionMode:     pw.Role,
			WaveID:          waveID,
			ParentRunID:     parentRunID,
			AllowedPaths:    json.RawMessage(pathsJSON),
			ConventionBlock: pw.ConventionBlock,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, problem(fmt.Sprintf("Рабочий каталог %q или ветка %q уже заняты активным запуском", pw.Root, pw.Branch))
		}
		if err != nil {
			return nil, err
		}
		workers = append(workers, WaveWorkerInfo{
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

func (a *Services) WaveSpawn(ctx context.Context, req WaveSpawnRequest) (WaveSpawnResponse, error) {
	if req.ParentRunID <= 0 {
		return WaveSpawnResponse{}, problem("Укажите parent_run_id активного родительского запуска")
	}
	if len(req.Workers) == 0 || len(req.Workers) > 32 {
		return WaveSpawnResponse{}, problem("Укажите от 1 до 32 воркеров волны")
	}

	txCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	// Phase 1: Lock-free parent snapshot and Git WorktreeHead/CheckCommit preflight.
	parentSnap, err := dbgen.New(a.DB).RunGetActiveParentForWave(txCtx, req.ParentRunID)
	if err != nil {
		return WaveSpawnResponse{}, err
	}
	prepared, err := deskruntime.PrepareWave(txCtx, parentSnap, req.Workers, a.RepoForBranch)
	if err != nil {
		return WaveSpawnResponse{}, err
	}

	// Phase 2: Short DB transaction guarded by repo advisory lock and per-task item/run locks.
	var resp WaveSpawnResponse
	err = pgx.BeginFunc(txCtx, a.DB, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if parentSnap.Repo != "" {
			if err := q.LockRepoAdvisory(txCtx, parentSnap.Repo); err != nil {
				return err
			}
		}
		if _, err := q.LockItemRevForUpdate(txCtx, parentSnap.TaskID); err != nil {
			return err
		}
		w := Work{txCtx, tx, a}
		parent, err := q.PairLockActiveRun(txCtx, req.ParentRunID)
		if err != nil {
			return err
		}
		if err := deskruntime.VerifyWaveParent(parent, parentSnap, prepared); err != nil {
			return err
		}
		if err := w.CheckRunTaint(req.ParentRunID, parent.TaskID, "wave_spawn"); err != nil {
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
		conventionBlock := ""
		if len(prepared) > 0 {
			conventionBlock = prepared[0].ConventionBlock
		}
		resp = WaveSpawnResponse{
			Rev:             newRev,
			WaveID:          waveID,
			ParentRunID:     req.ParentRunID,
			TaskID:          parent.TaskID,
			TaskKey:         fmt.Sprintf("VRN-%d", RunTaskNumber(parent.Number)),
			Part:            parent.Part,
			ConventionBlock: conventionBlock,
			Workers:         workers,
		}
		return nil
	})
	if err != nil {
		return WaveSpawnResponse{}, err
	}
	a.PublishEvent(StreamEvent{Rev: resp.Rev, Kind: "wave_spawn", Task: resp.TaskID})
	return resp, nil
}

func (w Work) checkWaveConflicts(taskID string, prepared []deskruntime.PreparedWorker) error {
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
	combined, err := buildCombinedWaveSpecs(activeRows, preparedSpecs(prepared))
	if err != nil {
		return err
	}
	if diag := deskruntime.DiagnoseWaveParallelism(combined); len(diag.Overlaps) > 0 {
		return problem(deskruntime.FormatWaveOverlapProblem(diag))
	}
	return nil
}

// DiagnoseWave evaluates pre-launch parallelism readiness against both sibling workers
// and already active worker runs for the parent task.
func (a *Services) DiagnoseWave(ctx context.Context, req WaveSpawnRequest) (WaveDiagnostic, error) {
	if req.ParentRunID <= 0 {
		return WaveDiagnostic{}, problem("Укажите parent_run_id активного родительского запуска")
	}
	if len(req.Workers) == 0 || len(req.Workers) > 32 {
		return WaveDiagnostic{}, problem("Укажите от 1 до 32 воркеров волны")
	}
	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	q := dbgen.New(a.DB)
	parentSnap, err := q.RunGetActiveParentForWave(qCtx, req.ParentRunID)
	if err != nil {
		return WaveDiagnostic{}, err
	}
	activeRows, err := q.WaveListActiveWorkersByTask(qCtx, parentSnap.TaskID)
	if err != nil {
		return WaveDiagnostic{}, err
	}
	combined, err := buildCombinedWaveSpecs(activeRows, req.Workers)
	if err != nil {
		return WaveDiagnostic{}, err
	}
	return deskruntime.DiagnoseWaveParallelism(combined), nil
}

// WaveConventionBlock returns the deterministic Shared Convention Block for a candidate wave.
func (a *Services) WaveConventionBlock(ctx context.Context, req WaveSpawnRequest, sharedBoundaries ...string) (string, error) {
	if req.ParentRunID <= 0 {
		return "", problem("Укажите parent_run_id активного родительского запуска")
	}
	if len(req.Workers) == 0 || len(req.Workers) > 32 {
		return "", problem("Укажите от 1 до 32 воркеров волны")
	}
	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	parentSnap, err := dbgen.New(a.DB).RunGetActiveParentForWave(qCtx, req.ParentRunID)
	if err != nil {
		return "", err
	}
	return deskruntime.WaveConventionForParent(parentSnap, req.Workers, sharedBoundaries...)
}

func buildCombinedWaveSpecs(activeRows []dbgen.WaveListActiveWorkersByTaskRow, incoming []WaveWorkerSpec) ([]WaveWorkerSpec, error) {
	combined := make([]WaveWorkerSpec, 0, len(activeRows)+len(incoming))
	for _, row := range activeRows {
		activePaths, err := DecodeRunPaths(row.AllowedPaths)
		if err != nil {
			return nil, err
		}
		if len(activePaths) == 0 {
			continue
		}
		combined = append(combined, WaveWorkerSpec{
			Holder:       fmt.Sprintf("active#%d (%s)", row.ID, row.Holder),
			Role:         "wave_worker",
			AllowedPaths: activePaths,
		})
	}
	combined = append(combined, incoming...)
	return combined, nil
}

func preparedSpecs(prepared []deskruntime.PreparedWorker) []WaveWorkerSpec {
	out := make([]WaveWorkerSpec, len(prepared))
	for i, pw := range prepared {
		out[i] = WaveWorkerSpec{
			Holder:       pw.Holder,
			Root:         pw.Root,
			Branch:       pw.Branch,
			BaseSHA:      pw.BaseSHA,
			AllowedPaths: pw.AllowedPaths,
			Role:         pw.Role,
		}
	}
	return out
}

func (a *Services) WaveStatus(ctx context.Context, waveID string) (WaveStatusResponse, error) {
	if !deskkit.IsUUID(waveID) {
		return WaveStatusResponse{}, problem("Некорректный формат wave_id (ожидается UUID)")
	}
	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	return deskruntime.WaveStatus(qCtx, dbgen.New(a.DB), waveID)
}

type WaveSpawnRequest = deskruntime.WaveSpawnRequest
type WaveSpawnResponse = deskruntime.WaveSpawnResponse
type WaveWorkerSpec = deskruntime.WaveWorkerSpec
type WaveWorkerInfo = deskruntime.WaveWorkerInfo
type WaveStatusResponse = deskruntime.WaveStatusResponse
type WaveConventionSpec = deskruntime.WaveConventionSpec
type WaveOverlapKind = deskruntime.WaveOverlapKind
type WavePathOverlap = deskruntime.WavePathOverlap
type WaveDiagnostic = deskruntime.WaveDiagnostic
type WavePlanSummary = deskruntime.WavePlanSummary
