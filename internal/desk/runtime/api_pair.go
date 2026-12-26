package runtime

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
)

// WorkspaceMode enumerates the two equal operating modes defined by ADR-0063 §2.
type WorkspaceMode string

const (
	WorkspaceModePairLiveThread WorkspaceMode = "pair_live_thread"
	WorkspaceModePlanWaves      WorkspaceMode = "plan_waves"

	// LiveSnapshotRefPrefix isolates ephemeral Tier-2 live checkpoints from submit refs (refs/vernier/runs/*).
	LiveSnapshotRefPrefix = "refs/vernier/live/"
	// NullBlobOID represents a deleted file in Tier-1 blob snapshots.
	NullBlobOID = "0000000000000000000000000000000000000000"
)

// SnapshotTriggerKind classifies why a Tier-2 WorktreeTreeSHA checkpoint was captured (ADR-0063 §3).
type SnapshotTriggerKind string

const (
	SnapshotTriggerTestRun         SnapshotTriggerKind = "test_run"
	SnapshotTriggerEvalCheck       SnapshotTriggerKind = "eval_check"
	SnapshotTriggerHoldEnter       SnapshotTriggerKind = "hold_enter"
	SnapshotTriggerHoldRelease     SnapshotTriggerKind = "hold_release"
	SnapshotTriggerOperatorRequest SnapshotTriggerKind = "operator_request"
	SnapshotTriggerPreSubmit       SnapshotTriggerKind = "pre_submit"
	SnapshotTriggerModeEscalate    SnapshotTriggerKind = "mode_escalate"
)

// SnapshotOriginKind attributes who produced a sub-commit snapshot without polluting EpisodeTrace.
type SnapshotOriginKind string

const (
	SnapshotOriginAgentTool        SnapshotOriginKind = "agent_tool"
	SnapshotOriginHumanDirect      SnapshotOriginKind = "human_direct"
	SnapshotOriginSystemCheckpoint SnapshotOriginKind = "system_checkpoint"
)

// SnapshotActorKind identifies the actor class associated with a snapshot checkpoint.
type SnapshotActorKind string

const (
	SnapshotActorAgent    SnapshotActorKind = "agent"
	SnapshotActorOperator SnapshotActorKind = "operator"
	SnapshotActorSystem   SnapshotActorKind = "system"
)

// WorkspaceModeInvariants encodes the five non-negotiable core invariants of ADR-0063 §8.
// Neither Pair / Live Thread nor Plan / Waves may weaken any of these invariants.
type WorkspaceModeInvariants struct {
	Mode                  WorkspaceMode `json:"mode"`
	A0Required            bool          `json:"a0_required"`
	TwoDIFCEnforced       bool          `json:"two_d_ifc_enforced"`
	NoHumanSurveillance   bool          `json:"no_human_surveillance"`
	StablePrefixPreserved bool          `json:"stable_prefix_preserved"`
	SharedSnapshotModel   bool          `json:"shared_snapshot_model"`
}

// DefaultModeInvariants returns the canonical core invariants for mode.
func DefaultModeInvariants(mode WorkspaceMode) WorkspaceModeInvariants {
	if mode != WorkspaceModePlanWaves {
		mode = WorkspaceModePairLiveThread
	}
	return WorkspaceModeInvariants{
		Mode:                  mode,
		A0Required:            true,
		TwoDIFCEnforced:       true,
		NoHumanSurveillance:   true,
		StablePrefixPreserved: true,
		SharedSnapshotModel:   true,
	}
}

// NormalizeWorkspaceMode parses a canonical mode or legacy session_mode string.
func NormalizeWorkspaceMode(raw string) (WorkspaceMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "pair", string(WorkspaceModePairLiveThread):
		return WorkspaceModePairLiveThread, nil
	case "standard", "wave_worker", "quarantine_spoke", string(WorkspaceModePlanWaves):
		return WorkspaceModePlanWaves, nil
	default:
		return "", deskkit.Problem(fmt.Sprintf("Недопустимый режим рабочей сессии %q (ожидается pair_live_thread или plan_waves)", strings.TrimSpace(raw)))
	}
}

// ParsePairStartMode validates the mode requested on /api/pair/start (fail-closed).
func ParsePairStartMode(mode WorkspaceMode) (WorkspaceMode, error) {
	raw := strings.TrimSpace(string(mode))
	if raw == "" {
		return WorkspaceModePairLiveThread, nil
	}
	norm, err := NormalizeWorkspaceMode(raw)
	if err != nil {
		return "", err
	}
	if norm != WorkspaceModePairLiveThread {
		return "", deskkit.Problem("Запуск через vrn pair поддерживает режим pair_live_thread; для перехода в plan_waves используйте эскалацию сессии")
	}
	return norm, nil
}

// WorkspaceModeFromSessionMode projects persisted work_run.session_mode into WorkspaceMode.
func WorkspaceModeFromSessionMode(sessionMode string) WorkspaceMode {
	switch strings.ToLower(strings.TrimSpace(sessionMode)) {
	case "pair", string(WorkspaceModePairLiveThread):
		return WorkspaceModePairLiveThread
	default:
		return WorkspaceModePlanWaves
	}
}

// SessionModeForWorkspaceMode returns the persisted work_run.session_mode value.
func SessionModeForWorkspaceMode(mode WorkspaceMode) string {
	if mode == WorkspaceModePlanWaves {
		return "standard"
	}
	return "pair"
}

// LiveSnapshotRef returns the isolated ephemeral Git ref name for runID.
func LiveSnapshotRef(runID int64) string {
	if runID <= 0 {
		return ""
	}
	return fmt.Sprintf("%s%d", LiveSnapshotRefPrefix, runID)
}

// WriteBlobSnapshot is a Tier-1 O(1) per-file content-addressed blob snapshot (ADR-0063 §3).
type WriteBlobSnapshot struct {
	Seq         int64              `json:"seq"`
	RunID       int64              `json:"run_id"`
	TaskID      string             `json:"task_id,omitempty"`
	Part        string             `json:"part,omitempty"`
	Repo        string             `json:"repo,omitempty"`
	ToolCallID  string             `json:"tool_call_id,omitempty"`
	FilePath    string             `json:"file_path"`
	PrevBlobOID string             `json:"prev_blob_oid,omitempty"`
	NewBlobOID  string             `json:"new_blob_oid"`
	OriginKind  SnapshotOriginKind `json:"origin_kind"`
	CreatedAt   time.Time          `json:"created_at"`
}

// LiveTreeSnapshot is a Tier-2 whole-tree checkpoint pinned to refs/vernier/live/<run_id>.
type LiveTreeSnapshot struct {
	Seq           int64               `json:"seq"`
	RunID         int64               `json:"run_id"`
	TaskID        string              `json:"task_id,omitempty"`
	Part          string              `json:"part,omitempty"`
	Repo          string              `json:"repo,omitempty"`
	BaseSHA       string              `json:"base_sha"`
	ParentTreeSHA string              `json:"parent_tree_sha,omitempty"`
	TreeSHA       string              `json:"tree_sha"`
	LiveRef       string              `json:"live_ref"`
	FileBlobs     map[string]string   `json:"file_blobs"`
	TriggerKind   SnapshotTriggerKind `json:"trigger_kind"`
	OriginKind    SnapshotOriginKind  `json:"origin_kind"`
	ActorKind     SnapshotActorKind   `json:"actor_kind"`
	CreatedAt     time.Time           `json:"created_at"`
}

// PairEvidenceRecord records one A0 verification result bound to an exact tree_sha.
type PairEvidenceRecord struct {
	Seq         int64     `json:"seq"`
	CheckKey    string    `json:"check_key"`
	TreeSHA     string    `json:"tree_sha"`
	Passed      bool      `json:"passed"`
	ExitCode    int32     `json:"exit_code"`
	EvidenceRef string    `json:"evidence_ref"`
	Summary     string    `json:"summary,omitempty"`
	RecordedAt  time.Time `json:"recorded_at"`
}

// PairPreservedEvidence pairs a preserved A0 record with its validity for the escalated tree_sha.
type PairPreservedEvidence struct {
	Record              PairEvidenceRecord `json:"record"`
	ValidForCurrentTree bool               `json:"valid_for_current_tree"`
	StaleReason         string             `json:"stale_reason,omitempty"`
}

// PairEscalatedPartSpec defines a formal Plan / Waves part created during escalation.
type PairEscalatedPartSpec struct {
	Key            string   `json:"key,omitempty"`
	Text           string   `json:"text"`
	Paths          []string `json:"paths"`
	Depends        []string `json:"depends,omitempty"`
	RequiredChecks []string `json:"required_checks,omitempty"`
}

// PairEscalateRequest describes an operator-approved transition from Pair / Live Thread to Plan / Waves.
type PairEscalateRequest struct {
	Reason            string                  `json:"reason,omitempty"`
	Parts             []PairEscalatedPartSpec `json:"parts,omitempty"`
	Workers           []WaveWorkerSpec        `json:"workers,omitempty"`
	SharedBoundaries  []string                `json:"shared_boundaries,omitempty"`
	CaptureCheckpoint bool                    `json:"capture_checkpoint,omitempty"`
}

// PairLiveThreadState is an immutable read-only view of a Pair / Live Thread session.
type PairLiveThreadState struct {
	RunID          int64                   `json:"run_id"`
	TaskID         string                  `json:"task_id"`
	TaskKey        string                  `json:"task_key"`
	Part           string                  `json:"part"`
	Mode           WorkspaceMode           `json:"mode"`
	SessionMode    string                  `json:"session_mode"`
	Invariants     WorkspaceModeInvariants `json:"invariants"`
	BaseSHA        string                  `json:"base_sha"`
	CurrentTreeSHA string                  `json:"current_tree_sha"`
	LiveRef        string                  `json:"live_ref"`
	AllowedPaths   []string                `json:"allowed_paths"`
	Tainted        bool                    `json:"tainted"`
	TaintSource    string                  `json:"taint_source,omitempty"`
	HoldActive     bool                    `json:"hold_active"`
	WriteSnapshots []WriteBlobSnapshot     `json:"write_snapshots"`
	TreeSnapshots  []LiveTreeSnapshot      `json:"tree_snapshots"`
	Evidence       []PairEvidenceRecord    `json:"evidence"`
}

// PairEscalationHandoff is the lossless transition artifact from Pair / Live Thread to Plan / Waves.
type PairEscalationHandoff struct {
	FromMode           WorkspaceMode           `json:"from_mode"`
	ToMode             WorkspaceMode           `json:"to_mode"`
	FromSessionMode    string                  `json:"from_session_mode"`
	ToSessionMode      string                  `json:"to_session_mode"`
	SourceRunID        int64                   `json:"source_run_id"`
	TaskID             string                  `json:"task_id"`
	TaskKey            string                  `json:"task_key"`
	Repo               string                  `json:"repo"`
	Root               string                  `json:"root"`
	Branch             string                  `json:"branch"`
	BaseSHA            string                  `json:"base_sha"`
	CurrentTreeSHA     string                  `json:"current_tree_sha"`
	LiveRef            string                  `json:"live_ref"`
	EscalatedAt        time.Time               `json:"escalated_at"`
	Reason             string                  `json:"reason"`
	Tainted            bool                    `json:"tainted"`
	TaintSource        string                  `json:"taint_source,omitempty"`
	Invariants         WorkspaceModeInvariants `json:"invariants"`
	AllowedPaths       []string                `json:"allowed_paths"`
	Parts              []PairEscalatedPartSpec `json:"parts"`
	WavePlan           *WavePlanResponse       `json:"wave_plan,omitempty"`
	WriteSnapshots     []WriteBlobSnapshot     `json:"write_snapshots"`
	TreeSnapshots      []LiveTreeSnapshot      `json:"tree_snapshots"`
	Evidence           []PairPreservedEvidence `json:"evidence"`
	ValidEvidenceCount int                     `json:"valid_evidence_count"`
	StaleEvidenceCount int                     `json:"stale_evidence_count"`
	SnapshotDigest     string                  `json:"snapshot_digest"`
}

type PairStartRequest struct {
	Title   string        `json:"title"`
	Paths   []string      `json:"paths"`
	Root    string        `json:"root"`
	Branch  string        `json:"branch"`
	BaseSHA string        `json:"base_sha"`
	Repo    string        `json:"repo,omitempty"`
	Holder  string        `json:"holder,omitempty"`
	Mode    WorkspaceMode `json:"mode,omitempty"`
}

type PairStartResponse struct {
	Rev            int64         `json:"rev"`
	TaskID         string        `json:"task_id"`
	TaskKey        string        `json:"task_key"`
	RunID          int64         `json:"run_id"`
	Part           string        `json:"part"`
	AllowedPaths   []string      `json:"allowed_paths"`
	Branch         string        `json:"branch"`
	Root           string        `json:"root"`
	BaseSHA        string        `json:"base_sha"`
	Mode           WorkspaceMode `json:"mode,omitempty"`
	SessionMode    string        `json:"session_mode,omitempty"`
	LiveRef        string        `json:"live_ref,omitempty"`
	InitialTreeSHA string        `json:"initial_tree_sha,omitempty"`
}

type PairFinishRequest struct {
	RunID               int64                   `json:"run_id"`
	SHA                 string                  `json:"sha,omitempty"`
	Summary             string                  `json:"summary,omitempty"`
	ChecksPassed        bool                    `json:"checks_passed"`
	EscalationOverride  bool                    `json:"escalation_override,omitempty"`
	AutoMerge           bool                    `json:"auto_merge,omitempty"`
	ReflexionOK         *bool                   `json:"reflexion_ok,omitempty"`
	EscalateToPlanWaves bool                    `json:"escalate_to_plan_waves,omitempty"`
	EscalationParts     []PairEscalatedPartSpec `json:"escalation_parts,omitempty"`
}

type PairFinishResponse struct {
	Rev                int64                  `json:"rev"`
	Status             string                 `json:"status"`
	EscalationReasons  []string               `json:"escalation_reasons,omitempty"`
	PolicyProfile      string                 `json:"policy_profile,omitempty"`
	EscalationLevel    string                 `json:"escalation_level,omitempty"`
	ReadyToMerge       bool                   `json:"ready_to_merge,omitempty"`
	Merged             bool                   `json:"merged,omitempty"`
	MergeKind          string                 `json:"merge_kind,omitempty"`
	MergeError         string                 `json:"merge_error,omitempty"`
	RequestID          int64                  `json:"request_id"`
	TaskID             string                 `json:"task_id"`
	TaskKey            string                 `json:"task_key"`
	RunID              int64                  `json:"run_id"`
	Mode               WorkspaceMode          `json:"mode,omitempty"`
	EscalatedMode      WorkspaceMode          `json:"escalated_mode,omitempty"`
	PreservedSnapshots int                    `json:"preserved_snapshots,omitempty"`
	PreservedEvidence  int                    `json:"preserved_evidence,omitempty"`
	LatestTreeSHA      string                 `json:"latest_tree_sha,omitempty"`
	LiveRef            string                 `json:"live_ref,omitempty"`
	EscalationHandoff  *PairEscalationHandoff `json:"escalation_handoff,omitempty"`
}

type PairAbortRequest struct {
	RunID int64 `json:"run_id"`
}

type PairAbortResponse struct {
	Rev            int64         `json:"rev"`
	RunID          int64         `json:"run_id"`
	TaskID         string        `json:"task_id"`
	TaskKey        string        `json:"task_key"`
	Status         string        `json:"status"`
	Mode           WorkspaceMode `json:"mode,omitempty"`
	LiveRefCleaned bool          `json:"live_ref_cleaned,omitempty"`
}

// PairService executes operator-only pair fast-track session transitions.
type PairService interface {
	PairStart(context.Context, PairStartRequest) (PairStartResponse, error)
	PairFinish(context.Context, PairFinishRequest) (PairFinishResponse, error)
	PairAbort(context.Context, PairAbortRequest) (PairAbortResponse, error)
}

// PairLiveThreadEscalator is an optional capability for PairService implementations
// that persist seamless Pair / Live Thread -> Plan / Waves handoffs.
type PairLiveThreadEscalator interface {
	EscalatePairToPlanWaves(context.Context, PairEscalateRequest) (PairEscalationHandoff, error)
}

type pairStartInput struct{ Body PairStartRequest }
type pairStartOutput struct{ Body PairStartResponse }
type pairFinishInput struct{ Body PairFinishRequest }
type pairFinishOutput struct{ Body PairFinishResponse }
type pairAbortInput struct{ Body PairAbortRequest }
type pairAbortOutput struct{ Body PairAbortResponse }

func RegisterPairAPI(api huma.API, service PairService) {
	errs := []int{http.StatusBadRequest, http.StatusForbidden, http.StatusConflict, http.StatusInternalServerError}
	huma.Register(api, huma.Operation{
		OperationID: "post-pair-start", Method: http.MethodPost, Path: "/api/pair/start",
		Summary: "Start an operator-only pair live-thread session", MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *pairStartInput) (*pairStartOutput, error) {
		mode, err := ParsePairStartMode(in.Body.Mode)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		req := in.Body
		req.Mode = mode
		resp, err := service.PairStart(ctx, req)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		enrichPairStartResponse(&resp, mode)
		return &pairStartOutput{Body: resp}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "post-pair-finish", Method: http.MethodPost, Path: "/api/pair/finish",
		Summary: "Finish or escalate an operator-only pair live-thread session", MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *pairFinishInput) (*pairFinishOutput, error) {
		req := in.Body
		if req.EscalateToPlanWaves {
			if _, err := normalizeEscalationParts(ctx, req.EscalationParts); err != nil {
				return nil, deskkit.MapAPIError(err)
			}
			req.EscalationOverride = true
		}
		resp, err := service.PairFinish(ctx, req)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		enrichPairFinishResponse(&resp, req)
		return &pairFinishOutput{Body: resp}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "post-pair-abort", Method: http.MethodPost, Path: "/api/pair/abort",
		Summary: "Abort an active operator-only pair live-thread session", MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *pairAbortInput) (*pairAbortOutput, error) {
		resp, err := service.PairAbort(ctx, in.Body)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		if resp.Mode == "" {
			resp.Mode = WorkspaceModePairLiveThread
		}
		return &pairAbortOutput{Body: resp}, nil
	})
}

func enrichPairStartResponse(resp *PairStartResponse, mode WorkspaceMode) {
	if resp.Mode == "" {
		resp.Mode = mode
	}
	if resp.SessionMode == "" {
		resp.SessionMode = SessionModeForWorkspaceMode(resp.Mode)
	}
	if resp.LiveRef == "" && resp.RunID > 0 {
		resp.LiveRef = LiveSnapshotRef(resp.RunID)
	}
}

func enrichPairFinishResponse(resp *PairFinishResponse, req PairFinishRequest) {
	if resp.Mode == "" {
		resp.Mode = WorkspaceModePairLiveThread
	}
	if resp.LiveRef == "" && resp.RunID > 0 {
		resp.LiveRef = LiveSnapshotRef(resp.RunID)
	}
	if (resp.Status == "escalated" || req.EscalateToPlanWaves) && resp.EscalatedMode == "" {
		resp.EscalatedMode = WorkspaceModePlanWaves
	}
}
