package runtime

import (
	"fmt"
	"strings"

	"vernier/internal/desk/deskkit"
)

const maxWavePlanWorkers = 32

// WavePlanRequest describes a read-only pre-launch wave planning query.
type WavePlanRequest struct {
	TaskKey          string           `json:"task_key,omitempty"`
	Part             string           `json:"part,omitempty"`
	ParentScope      []string         `json:"parent_scope,omitempty"`
	SharedBoundaries []string         `json:"shared_boundaries,omitempty"`
	Workers          []WaveWorkerSpec `json:"workers"`
}

// WavePlanWorkerSummary describes a canonically normalized worker in a planned wave.
type WavePlanWorkerSummary struct {
	Label        string   `json:"label"`
	Holder       string   `json:"holder,omitempty"`
	Role         string   `json:"role"`
	Branch       string   `json:"branch,omitempty"`
	Root         string   `json:"root,omitempty"`
	AllowedPaths []string `json:"allowed_paths"`
}

// WavePlanResponse previews canonical workers, path overlaps, DAG layers, and the Shared Convention Block.
type WavePlanResponse struct {
	TaskKey             string                  `json:"task_key,omitempty"`
	Part                string                  `json:"part,omitempty"`
	Workers             []WavePlanWorkerSummary `json:"workers"`
	Overlaps            []WavePathOverlap       `json:"overlaps"`
	SuggestedLayers     [][]string              `json:"suggested_layers"`
	RecommendSequential bool                    `json:"recommend_sequential"`
	Reason              string                  `json:"reason,omitempty"`
	PackageCoupling     float64                 `json:"package_coupling"`
	ConventionBlock     string                  `json:"convention_block"`
}

// PlanWave computes a deterministic, read-only preview of wave workers, overlaps,
// DAG execution layers, and Shared Convention Block without touching Git or DB state.
func PlanWave(req WavePlanRequest) (WavePlanResponse, error) {
	if len(req.Workers) == 0 || len(req.Workers) > maxWavePlanWorkers {
		return WavePlanResponse{}, deskkit.Problem(fmt.Sprintf("Укажите от 1 до %d воркеров волны", maxWavePlanWorkers))
	}
	for idx, spec := range req.Workers {
		role := strings.TrimSpace(spec.Role)
		if role == "" {
			role = "wave_worker"
		}
		if role != "wave_worker" && role != "quarantine_spoke" {
			return WavePlanResponse{}, deskkit.Problem(fmt.Sprintf("воркер #%d: недопустимая роль %q (ожидается wave_worker или quarantine_spoke)", idx+1, role))
		}
		if role == "quarantine_spoke" && len(spec.AllowedPaths) > 0 {
			return WavePlanResponse{}, deskkit.Problem(fmt.Sprintf("воркер #%d: quarantine_spoke должен иметь пустой список allowed_paths (ADR-0011)", idx+1))
		}
	}

	taskKey := strings.TrimSpace(req.TaskKey)
	part := strings.TrimSpace(req.Part)
	canonical := canonicalizeWorkers(req.Workers)
	summary := AnalyzeWaveSpec(WaveConventionSpec{
		Task:             taskKey,
		Part:             part,
		ParentScope:      req.ParentScope,
		SharedBoundaries: req.SharedBoundaries,
		Workers:          req.Workers,
	})

	workers := make([]WavePlanWorkerSummary, len(canonical))
	for i, cw := range canonical {
		paths := cw.paths
		if paths == nil {
			paths = []string{}
		}
		workers[i] = WavePlanWorkerSummary{
			Label:        cw.label,
			Holder:       cw.holder,
			Role:         cw.role,
			Branch:       cw.branch,
			Root:         cw.root,
			AllowedPaths: paths,
		}
	}

	overlaps := summary.Diagnostic.Overlaps
	if overlaps == nil {
		overlaps = []WavePathOverlap{}
	}
	layers := summary.Diagnostic.SuggestedLayers
	if layers == nil {
		layers = [][]string{}
	}

	return WavePlanResponse{
		TaskKey:             taskKey,
		Part:                part,
		Workers:             workers,
		Overlaps:            overlaps,
		SuggestedLayers:     layers,
		RecommendSequential: summary.Diagnostic.RecommendSequential,
		Reason:              summary.Diagnostic.Reason,
		PackageCoupling:     summary.Diagnostic.PackageCoupling,
		ConventionBlock:     summary.ConventionBlock,
	}, nil
}
