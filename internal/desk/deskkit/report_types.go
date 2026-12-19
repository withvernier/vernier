package deskkit

type TelemetryTotals struct {
	Records    int     `json:"records"`
	TokensIn   int64   `json:"tokens_in"`
	TokensOut  int64   `json:"tokens_out"`
	DurationMS int64   `json:"duration_ms"`
	CostUSD    float64 `json:"cost_usd"`
}

type oobTaskOverlap struct {
	TaskKey          string   `json:"task_key"`
	TaskID           string   `json:"task_id"`
	OverlappingPaths []string `json:"overlapping_paths"`
}
type OOBTaskOverlap = oobTaskOverlap
