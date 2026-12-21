package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/security"
)

var ErrWaveNotFound = errors.New("волна не найдена")

type WaveWorkerInfo struct {
	RunID           int64      `json:"run_id"`
	ParentRunID     int64      `json:"parent_run_id"`
	WaveID          string     `json:"wave_id"`
	SessionMode     string     `json:"session_mode"`
	Holder          string     `json:"holder"`
	Root            string     `json:"root"`
	Branch          string     `json:"branch"`
	BaseSHA         string     `json:"base_sha"`
	AllowedPaths    []string   `json:"allowed_paths"`
	Tainted         bool       `json:"tainted"`
	TaintSource     string     `json:"taint_source,omitempty"`
	TaintedAt       *time.Time `json:"tainted_at,omitempty"`
	TaintEndorsedAt *time.Time `json:"taint_endorsed_at,omitempty"`
	TaintEndorsedBy string     `json:"taint_endorsed_by,omitempty"`
	Outcome         string     `json:"outcome,omitempty"`
	StartedAt       time.Time  `json:"started_at"`
	EndedAt         *time.Time `json:"ended_at,omitempty"`
}

type WaveTaintEntry struct {
	RunID       int64      `json:"run_id"`
	SessionMode string     `json:"session_mode"`
	TaintSource string     `json:"taint_source"`
	TaintedAt   *time.Time `json:"tainted_at,omitempty"`
}

type WaveStatusResponse struct {
	WaveID          string           `json:"wave_id"`
	ParentRunID     int64            `json:"parent_run_id"`
	TaskID          string           `json:"task_id"`
	TaskKey         string           `json:"task_key"`
	Part            string           `json:"part"`
	Status          string           `json:"status"`
	ConventionBlock string           `json:"convention_block,omitempty"`
	ParentTainted   bool             `json:"parent_tainted"`
	LineageTainted  bool             `json:"lineage_tainted"`
	TaintedRuns     []WaveTaintEntry `json:"tainted_runs"`
	Workers         []WaveWorkerInfo `json:"workers"`
}

// WaveReader only exposes the two lookups required for the status endpoint.
type WaveReader interface {
	WaveListWorkersByWaveID(context.Context, string) ([]dbgen.WaveListWorkersByWaveIDRow, error)
	WaveGetParentRunTaint(context.Context, int64) (dbgen.WaveGetParentRunTaintRow, error)
}

// WaveStatus summarizes the worker outcomes and unendorsed taint in a wave.
func WaveStatus(ctx context.Context, q WaveReader, waveID string) (WaveStatusResponse, error) {
	rows, err := q.WaveListWorkersByWaveID(ctx, waveID)
	if err != nil {
		return WaveStatusResponse{}, err
	}

	var (
		workers         = make([]WaveWorkerInfo, 0, len(rows))
		taintedRuns     = make([]WaveTaintEntry, 0)
		parentRunID     int64
		taskID, part    string
		conventionBlock string
		taskNum         int
		anyActive       bool
		lineageTainted  bool
	)
	for _, row := range rows {
		paths, err := deskkit.DecodeRunPaths(row.AllowedPaths)
		if err != nil {
			return WaveStatusResponse{}, err
		}
		if paths == nil {
			paths = []string{}
		}
		taskID = row.TaskID
		taskNum = deskkit.RunTaskNumber(row.Number)
		part = row.Part
		if conventionBlock == "" && strings.TrimSpace(row.ConventionBlock) != "" {
			conventionBlock = row.ConventionBlock
		}
		item := WaveWorkerInfo{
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
			taintedRuns = append(taintedRuns, WaveTaintEntry{
				RunID:       item.RunID,
				SessionMode: item.SessionMode,
				TaintSource: item.TaintSource,
				TaintedAt:   item.TaintedAt,
			})
		}
		workers = append(workers, item)
	}
	if len(workers) == 0 {
		return WaveStatusResponse{}, ErrWaveNotFound
	}

	parentTainted := false
	if parentRunID > 0 {
		pRow, err := q.WaveGetParentRunTaint(ctx, parentRunID)
		if err != nil {
			return WaveStatusResponse{}, fmt.Errorf("не удалось прочитать статус taint родительского запуска: %w", err)
		}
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
			taintedRuns = append(taintedRuns, WaveTaintEntry{
				RunID:       parentRunID,
				SessionMode: pRow.SessionMode,
				TaintSource: pSt.Source,
				TaintedAt:   pSt.TaintedAt,
			})
		}
	}

	status := "completed"
	if anyActive {
		status = "active"
	}
	return WaveStatusResponse{
		WaveID:          waveID,
		ParentRunID:     parentRunID,
		TaskID:          taskID,
		TaskKey:         fmt.Sprintf("VRN-%d", taskNum),
		Part:            part,
		Status:          status,
		ConventionBlock: conventionBlock,
		ParentTainted:   parentTainted,
		LineageTainted:  lineageTainted,
		TaintedRuns:     taintedRuns,
		Workers:         workers,
	}, nil
}
