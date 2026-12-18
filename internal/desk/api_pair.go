package desk

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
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

type waveWorkerSpec struct {
	Holder       string   `json:"holder"`
	Root         string   `json:"root"`
	Branch       string   `json:"branch"`
	BaseSHA      string   `json:"base_sha"`
	AllowedPaths []string `json:"allowed_paths"`
	Role         string   `json:"role,omitempty"`
}

type waveSpawnRequest struct {
	ParentRunID int64            `json:"parent_run_id"`
	Workers     []waveWorkerSpec `json:"workers"`
}

type waveWorkerInfo struct {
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

type waveSpawnResponse struct {
	Rev         int64            `json:"rev"`
	WaveID      string           `json:"wave_id"`
	ParentRunID int64            `json:"parent_run_id"`
	TaskID      string           `json:"task_id"`
	TaskKey     string           `json:"task_key"`
	Part        string           `json:"part"`
	Workers     []waveWorkerInfo `json:"workers"`
}

type waveTaintEntry struct {
	RunID       int64      `json:"run_id"`
	SessionMode string     `json:"session_mode"`
	TaintSource string     `json:"taint_source"`
	TaintedAt   *time.Time `json:"tainted_at,omitempty"`
}

type waveStatusResponse struct {
	WaveID         string           `json:"wave_id"`
	ParentRunID    int64            `json:"parent_run_id"`
	TaskID         string           `json:"task_id"`
	TaskKey        string           `json:"task_key"`
	Part           string           `json:"part"`
	Status         string           `json:"status"`
	ParentTainted  bool             `json:"parent_tainted"`
	LineageTainted bool             `json:"lineage_tainted"`
	TaintedRuns    []waveTaintEntry `json:"tainted_runs"`
	Workers        []waveWorkerInfo `json:"workers"`
}

func writePairOrWaveError(w http.ResponseWriter, r *http.Request, err error) {
	if err == nil {
		return
	}
	var p problem
	switch {
	case errors.Is(err, ErrTaintBlocked):
		writeSecurityError(w, r, http.StatusForbidden, err.Error())
	case errors.Is(err, stale) || errors.Is(err, pgx.ErrNoRows):
		writeSecurityError(w, r, http.StatusConflict, stale.Error())
	case errors.As(err, &p):
		writeSecurityError(w, r, http.StatusBadRequest, p.Error())
	default:
		log.Printf("ошибка pair/wave операции: %T: %v", err, err)
		writeSecurityError(w, r, http.StatusInternalServerError, internalAPIErrorMessage)
	}
}

func decodeJSONRequest(r *http.Request, dst any) error {
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return problem("Некорректный JSON-запрос")
	}
	return nil
}

func (a *App) handlePairStart(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !p.IsOperator() {
		writeSecurityError(w, r, http.StatusForbidden, "Режим pair доступен только оператору.")
		return
	}
	var req pairStartRequest
	if err := decodeJSONRequest(r, &req); err != nil {
		writePairOrWaveError(w, r, err)
		return
	}
	resp, err := a.pairStart(r.Context(), req)
	if err != nil {
		writePairOrWaveError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (a *App) handlePairFinish(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !p.IsOperator() {
		writeSecurityError(w, r, http.StatusForbidden, "Режим pair доступен только оператору.")
		return
	}
	var req pairFinishRequest
	if err := decodeJSONRequest(r, &req); err != nil {
		writePairOrWaveError(w, r, err)
		return
	}
	resp, err := a.pairFinish(r.Context(), req)
	if err != nil {
		writePairOrWaveError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (a *App) handlePairAbort(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !p.IsOperator() {
		writeSecurityError(w, r, http.StatusForbidden, "Режим pair доступен только оператору.")
		return
	}
	var req pairAbortRequest
	if err := decodeJSONRequest(r, &req); err != nil {
		writePairOrWaveError(w, r, err)
		return
	}
	resp, err := a.pairAbort(r.Context(), req)
	if err != nil {
		writePairOrWaveError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (a *App) handleWaveSpawn(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !p.IsOperator() && !p.IsAgent() {
		writeSecurityError(w, r, http.StatusForbidden, "Доступ к запуску волн запрещён.")
		return
	}
	var req waveSpawnRequest
	if err := decodeJSONRequest(r, &req); err != nil {
		writePairOrWaveError(w, r, err)
		return
	}
	resp, err := a.waveSpawn(r.Context(), req)
	if err != nil {
		writePairOrWaveError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (a *App) handleWaveStatus(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !p.IsOperator() && !p.IsAgent() {
		writeSecurityError(w, r, http.StatusForbidden, "Доступ к статусу волны запрещён.")
		return
	}
	waveID := strings.TrimSpace(chi.URLParam(r, "wave_id"))
	resp, err := a.waveStatus(r.Context(), waveID)
	if errors.Is(err, errWaveNotFound) {
		writeSecurityError(w, r, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		writePairOrWaveError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}
