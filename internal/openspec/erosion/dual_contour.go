package erosion

import (
	"cmp"
	"math"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	RiskLevelLow      = "low"
	RiskLevelElevated = "elevated"
	RiskLevelHigh     = "high"

	DefaultDualContourNestingRef = 5

	DefaultMicroFileLines    = 35
	DefaultMicroFileMaxFuncs = 2
	DefaultMinDirFiles       = 4
	DefaultDirMedianLines    = 40
	DefaultDirMicroShare     = 0.50
)

// AntiFragmentationBudget configures optional thresholds for the non-blocking
// human-ergonomics anti-fragmentation detector. Zero values use built-in defaults.
type AntiFragmentationBudget struct {
	MicroFileLines    int     `json:"micro_file_lines,omitempty"`
	MinDirFiles       int     `json:"min_dir_files,omitempty"`
	DirMedianLines    int     `json:"dir_median_lines,omitempty"`
	DirMicroShare     float64 `json:"dir_micro_share,omitempty"`
	MicroFileMaxFuncs int     `json:"micro_file_max_funcs,omitempty"`
}

// DualContourSummary provides non-blocking two-contour risk telemetry.
// Contour 1 estimates autonomous agent edit degradation risk; Contour 2 tracks
// human ergonomics and micro-file over-fragmentation hotspots.
type DualContourSummary struct {
	AgentRisk AgentContourRisk `json:"agent_risk"`
	HumanRisk HumanContourRisk `json:"human_risk"`
}

// AgentContourRisk summarizes complexity pressures that raise degradation risk
// during autonomous agent edits.
type AgentContourRisk struct {
	DeepNestingFiles int     `json:"deep_nesting_files"`
	NearLimitFiles   int     `json:"near_limit_files"`
	CloneRatio       float64 `json:"clone_ratio"`
	Level            string  `json:"risk_level"`
}

// HumanContourRisk summarizes over-fragmentation signals that harm human
// readability and navigation.
type HumanContourRisk struct {
	MicroFilesCount    int                    `json:"micro_files_count"`
	OverFragmentedDirs []FragmentationHotspot `json:"over_fragmented_dirs,omitempty"`
	FragmentationRatio float64                `json:"fragmentation_ratio"`
	Level              string                 `json:"risk_level"`
}

// FragmentationHotspot describes a directory exhibiting micro-file over-fragmentation.
type FragmentationHotspot struct {
	Dir            string `json:"dir"`
	FileCount      int    `json:"file_count"`
	MicroFileCount int    `json:"micro_file_count"`
	MedianLines    int    `json:"median_lines"`
}

type fileObservation struct {
	rel        string
	scope      string
	lines      int
	funcCount  int
	maxNesting int
}

func normalizeAntiFragmentation(cfg AntiFragmentationBudget) AntiFragmentationBudget {
	if cfg.MicroFileLines <= 0 {
		cfg.MicroFileLines = DefaultMicroFileLines
	}
	if cfg.MinDirFiles <= 0 {
		cfg.MinDirFiles = DefaultMinDirFiles
	}
	if cfg.DirMedianLines <= 0 {
		cfg.DirMedianLines = DefaultDirMedianLines
	}
	if cfg.DirMicroShare <= 0 || math.IsNaN(cfg.DirMicroShare) {
		cfg.DirMicroShare = DefaultDirMicroShare
	}
	if cfg.MicroFileMaxFuncs <= 0 {
		cfg.MicroFileMaxFuncs = DefaultMicroFileMaxFuncs
	}
	return cfg
}

func buildDualContourSummary(observations []fileObservation, cloneRatio float64, budget ErosionBudget) *DualContourSummary {
	budget = normalizeBudget(budget)
	afCfg := normalizeAntiFragmentation(budget.AntiFragmentation)
	agentRisk := computeAgentContourRisk(observations, cloneRatio, budget)
	humanRisk := computeHumanContourRisk(observations, afCfg)
	return &DualContourSummary{
		AgentRisk: agentRisk,
		HumanRisk: humanRisk,
	}
}

func computeAgentContourRisk(observations []fileObservation, cloneRatio float64, budget ErosionBudget) AgentContourRisk {
	deepNestingThreshold := DefaultDualContourNestingRef - 1
	if budget.MaxNesting > 0 {
		deepNestingThreshold = max(1, budget.MaxNesting-1)
	}
	nearLimitThreshold := max(1, (budget.MaxFileLines*9+9)/10)

	deepNestingFiles := 0
	nearLimitFiles := 0
	for _, obs := range observations {
		if obs.maxNesting >= deepNestingThreshold {
			deepNestingFiles++
		}
		if obs.lines >= nearLimitThreshold {
			nearLimitFiles++
		}
	}

	return AgentContourRisk{
		DeepNestingFiles: deepNestingFiles,
		NearLimitFiles:   nearLimitFiles,
		CloneRatio:       cloneRatio,
		Level:            classifyAgentRiskLevel(deepNestingFiles, nearLimitFiles, cloneRatio, budget.MaxCloneRatio),
	}
}

func classifyAgentRiskLevel(deepNestingFiles, nearLimitFiles int, cloneRatio, maxCloneRatio float64) string {
	cloneHigh := maxCloneRatio > 0 && cloneRatio >= maxCloneRatio*0.90 && cloneRatio > 0
	cloneElevated := maxCloneRatio > 0 && cloneRatio >= maxCloneRatio*0.70 && cloneRatio > 0
	if deepNestingFiles >= 3 || nearLimitFiles >= 3 || cloneHigh ||
		(deepNestingFiles >= 1 && nearLimitFiles >= 1 && cloneElevated) {
		return RiskLevelHigh
	}
	if deepNestingFiles >= 1 || nearLimitFiles >= 1 || cloneElevated {
		return RiskLevelElevated
	}
	return RiskLevelLow
}

func computeHumanContourRisk(observations []fileObservation, cfg AntiFragmentationBudget) HumanContourRisk {
	byDir := make(map[string][]fileObservation)
	nonTestFiles := 0
	microFiles := 0

	for _, obs := range observations {
		if obs.scope == "test" {
			continue
		}
		nonTestFiles++
		if isExemptMicroFile(obs.rel) {
			continue
		}
		if obs.lines < cfg.MicroFileLines {
			microFiles++
		}
		dir := path.Dir(filepath.ToSlash(obs.rel))
		byDir[dir] = append(byDir[dir], obs)
	}

	var hotspots []FragmentationHotspot
	for dir, files := range byDir {
		if len(files) < cfg.MinDirFiles {
			continue
		}
		lineCounts := make([]int, len(files))
		microCount := 0
		microFewFuncs := 0
		for i, f := range files {
			lineCounts[i] = f.lines
			if f.lines < cfg.MicroFileLines {
				microCount++
				if f.funcCount <= cfg.MicroFileMaxFuncs {
					microFewFuncs++
				}
			}
		}
		median := intMedian(lineCounts)
		microShare := float64(microFewFuncs) / float64(len(files))
		if median < cfg.DirMedianLines || microShare >= cfg.DirMicroShare {
			hotspots = append(hotspots, FragmentationHotspot{
				Dir:            dir,
				FileCount:      len(files),
				MicroFileCount: microCount,
				MedianLines:    median,
			})
		}
	}

	slices.SortFunc(hotspots, func(a, b FragmentationHotspot) int {
		return cmp.Compare(a.Dir, b.Dir)
	})

	fragRatio := 0.0
	if nonTestFiles > 0 {
		fragRatio = math.Round((float64(microFiles)/float64(nonTestFiles))*10000) / 10000
	}

	return HumanContourRisk{
		MicroFilesCount:    microFiles,
		OverFragmentedDirs: hotspots,
		FragmentationRatio: fragRatio,
		Level:              classifyHumanRiskLevel(len(hotspots), microFiles, fragRatio),
	}
}

func classifyHumanRiskLevel(hotspotCount, microFiles int, fragRatio float64) string {
	if hotspotCount >= 3 || (hotspotCount >= 1 && fragRatio >= 0.40) || (microFiles >= 10 && fragRatio >= 0.50) {
		return RiskLevelHigh
	}
	if hotspotCount >= 1 || (microFiles >= DefaultMinDirFiles && fragRatio >= 0.25) {
		return RiskLevelElevated
	}
	return RiskLevelLow
}

func isExemptMicroFile(rel string) bool {
	base := strings.ToLower(path.Base(filepath.ToSlash(rel)))
	switch base {
	case "doc.go", "embed.go", "main.go",
		"index.ts", "index.tsx", "index.js", "index.jsx",
		"types.ts", "types.d.ts",
		"__init__.py", "mod.rs", "lib.rs":
		return true
	}
	return false
}

func intMedian(vals []int) int {
	if len(vals) == 0 {
		return 0
	}
	sorted := slices.Clone(vals)
	slices.Sort(sorted)
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}
