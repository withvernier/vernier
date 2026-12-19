package desk

import (
	"encoding/json"
	"net/http"

	deskruntime "vernier/internal/desk/runtime"
)

type pairStartRequest struct {
	Title   string   `json:"title"`
	Paths   []string `json:"paths"`
	Root    string   `json:"root"`
	Branch  string   `json:"branch"`
	BaseSHA string   `json:"base_sha"`
	Repo    string   `json:"repo,omitempty"`
	Holder  string   `json:"holder,omitempty"`
}

type pairStartResponse struct {
	Rev          int64    `json:"rev"`
	TaskID       string   `json:"task_id"`
	TaskKey      string   `json:"task_key"`
	RunID        int64    `json:"run_id"`
	Part         string   `json:"part"`
	AllowedPaths []string `json:"allowed_paths"`
	Branch       string   `json:"branch"`
	Root         string   `json:"root"`
	BaseSHA      string   `json:"base_sha"`
}

type pairFinishRequest struct {
	RunID              int64  `json:"run_id"`
	SHA                string `json:"sha,omitempty"`
	Summary            string `json:"summary,omitempty"`
	ChecksPassed       bool   `json:"checks_passed"`
	EscalationOverride bool   `json:"escalation_override,omitempty"`
	AutoMerge          bool   `json:"auto_merge,omitempty"`
	ReflexionOK        *bool  `json:"reflexion_ok,omitempty"`
}

type pairFinishResponse struct {
	Rev               int64    `json:"rev"`
	Status            string   `json:"status"`
	EscalationReasons []string `json:"escalation_reasons,omitempty"`
	PolicyProfile     string   `json:"policy_profile,omitempty"`
	EscalationLevel   string   `json:"escalation_level,omitempty"`
	ReadyToMerge      bool     `json:"ready_to_merge,omitempty"`
	Merged            bool     `json:"merged,omitempty"`
	MergeKind         string   `json:"merge_kind,omitempty"`
	MergeError        string   `json:"merge_error,omitempty"`
	RequestID         int64    `json:"request_id"`
	TaskID            string   `json:"task_id"`
	TaskKey           string   `json:"task_key"`
	RunID             int64    `json:"run_id"`
}

type pairAbortRequest struct {
	RunID int64 `json:"run_id"`
}

type pairAbortResponse struct {
	Rev     int64  `json:"rev"`
	RunID   int64  `json:"run_id"`
	TaskID  string `json:"task_id"`
	TaskKey string `json:"task_key"`
	Status  string `json:"status"`
}

type waveWorkerSpec = deskruntime.WaveWorkerSpec

type waveSpawnRequest struct {
	ParentRunID int64            `json:"parent_run_id"`
	Workers     []waveWorkerSpec `json:"workers"`
}

type waveWorkerInfo = deskruntime.WaveWorkerInfo

type waveSpawnResponse struct {
	Rev         int64            `json:"rev"`
	WaveID      string           `json:"wave_id"`
	ParentRunID int64            `json:"parent_run_id"`
	TaskID      string           `json:"task_id"`
	TaskKey     string           `json:"task_key"`
	Part        string           `json:"part"`
	Workers     []waveWorkerInfo `json:"workers"`
}

type waveStatusResponse = deskruntime.WaveStatusResponse

func decodeJSONRequest(r *http.Request, dst any) error {
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return problem("Некорректный JSON-запрос")
	}
	return nil
}
