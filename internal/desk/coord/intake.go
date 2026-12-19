package coord

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/schedule"
	"vernier/internal/security"
)

const (
	defaultIntakeListLimit, MaxIntakeListLimit = 50, 200
	defaultFleetLogTail, maxFleetLogTail       = 120, 500
)

var ErrIntakeJobNotFound = errors.New("задание intake не найдено")

type CoordinatorIntakeJobView struct {
	ID               int64                    `json:"id"`
	SourceKind       string                   `json:"source_kind"`
	SourceRef        string                   `json:"source_ref"`
	SourceBlobSHA256 string                   `json:"source_blob_sha256"`
	InputDigest      string                   `json:"input_digest"`
	Integrity        string                   `json:"integrity"`
	Confidentiality  string                   `json:"confidentiality"`
	ChunkCount       int                      `json:"chunk_count"`
	Status           string                   `json:"status"`
	IntakeBrief      *coordinator.IntakeBrief `json:"intake_brief,omitempty"`
	ValidationError  string                   `json:"validation_error,omitempty"`
	CreatedAt        time.Time                `json:"created_at"`
	CompletedAt      *time.Time               `json:"completed_at,omitempty"`
}

type CoordinatorIntakeListResponse struct {
	Jobs []CoordinatorIntakeJobView `json:"jobs"`
}

type CoordinatorIntakeEnqueueRequest struct {
	SourceKind       string `json:"source_kind"`
	SourceRef        string `json:"source_ref"`
	SourceBlobSHA256 string `json:"source_blob_sha256,omitempty"`
	LetterID         int64  `json:"letter_id,omitempty"`
	Header           string `json:"header,omitempty"`
	Body             string `json:"body,omitempty"`
	Confidentiality  string `json:"confidentiality,omitempty"`
	Sync             bool   `json:"sync,omitempty"`
}

type AgentFleetDispatchView struct {
	ID             int64      `json:"id"`
	TaskKey        string     `json:"task_key"`
	TaskTitle      string     `json:"task_title"`
	PartKey        string     `json:"part_key"`
	PlanVersion    int64      `json:"plan_version"`
	Repo           string     `json:"repo,omitempty"`
	Priority       int        `json:"priority"`
	ProfileID      string     `json:"profile_id,omitempty"`
	Holder         string     `json:"holder,omitempty"`
	Status         string     `json:"status"`
	WorkRunID      int64      `json:"work_run_id,omitempty"`
	Branch         string     `json:"branch,omitempty"`
	ExitCode       *int       `json:"exit_code,omitempty"`
	ErrorMessage   string     `json:"error_message,omitempty"`
	Paths          []string   `json:"paths"`
	CreatedAt      time.Time  `json:"created_at"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	LastActivityAt *time.Time `json:"last_activity_at,omitempty"`
	EndedAt        *time.Time `json:"ended_at,omitempty"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

type AgentFleetRunnerView struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	Binary        string `json:"binary"`
	Available     bool   `json:"available"`
	HookSupported bool   `json:"hook_supported"`
	HookStatus    string `json:"hook_status"`
	Default       bool   `json:"default"`
	Builtin       bool   `json:"builtin"`
}

type AgentFleetStatusResponse struct {
	Mode            string                   `json:"mode"`
	MaxParallel     int                      `json:"max_parallel"`
	WaveBudget      int                      `json:"wave_budget"`
	WaveUsed        int                      `json:"wave_used"`
	DefaultProfile  string                   `json:"default_profile,omitempty"`
	PauseReason     string                   `json:"pause_reason,omitempty"`
	PausedByBreaker bool                     `json:"paused_by_breaker"`
	Rev             int64                    `json:"rev"`
	ActiveCount     int                      `json:"active_count"`
	ReadyCount      int                      `json:"ready_count"`
	StalledCount    int                      `json:"stalled_count"`
	Dispatches      []AgentFleetDispatchView `json:"dispatches"`
	Waiting         []schedule.Waiting       `json:"waiting"`
	Runners         []AgentFleetRunnerView   `json:"runners"`
}

type AgentFleetLogsResponse struct {
	DispatchID int64  `json:"dispatch_id"`
	TaskKey    string `json:"task_key,omitempty"`
	PartKey    string `json:"part_key,omitempty"`
	Status     string `json:"status"`
	Lines      string `json:"lines"`
}

// CoordinatorManualRun represents an active work_run started outside the coordinator.
type CoordinatorManualRun struct {
	RunID     int64      `json:"run_id"`
	TaskKey   string     `json:"task_key"`
	PartKey   string     `json:"part_key,omitempty"`
	Title     string     `json:"title,omitempty"`
	Holder    string     `json:"holder,omitempty"`
	Branch    string     `json:"branch,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"`
}

// CoordinatorStatusResponse is returned by GET /api/coordinator/status.
type CoordinatorStatusResponse struct {
	Mode            string                       `json:"mode"`
	MaxParallel     int                          `json:"max_parallel"`
	WaveBudget      int                          `json:"wave_budget"`
	WaveUsed        int                          `json:"wave_used"`
	DefaultProfile  string                       `json:"default_profile,omitempty"`
	PauseReason     string                       `json:"pause_reason,omitempty"`
	PausedByBreaker bool                         `json:"paused_by_breaker"`
	Rev             int64                        `json:"rev"`
	ActiveCount     int                          `json:"active_count"`
	ReadyCount      int                          `json:"ready_count"`
	StalledCount    int                          `json:"stalled_count"`
	TotalActiveRuns int                          `json:"total_active_runs"`
	Dispatches      []coordinator.Dispatch       `json:"dispatches"`
	ManualRuns      []CoordinatorManualRun       `json:"manual_runs"`
	Waiting         []schedule.Waiting           `json:"waiting"`
	Runners         []coordinator.DetectedRunner `json:"runners"`
	ConfigError     string                       `json:"config_error,omitempty"`
}

func ResolveIntakeProfile(ctx context.Context, q *dbgen.Queries, cfg coordinator.RunnersConfig, look func(string) (string, error)) (string, coordinator.RunnerProfile) {
	requested := ""
	if chief, err := q.CoordinatorChiefGetSettings(ctx); err == nil {
		requested = strings.TrimSpace(chief.IntakeProfile)
	}
	if id, prof, ok := coordinator.ResolveProfile(cfg, requested, look); ok {
		return id, prof
	}
	return "claude", coordinator.BuiltinPresets()["claude"]
}

func ListIntakeJobs(ctx context.Context, q *dbgen.Queries, status string, limit int, includePrivate bool) ([]CoordinatorIntakeJobView, error) {
	if q == nil {
		return nil, errors.New("база данных не инициализирована")
	}
	if limit <= 0 {
		limit = defaultIntakeListLimit
	}
	rows, err := q.CoordinatorIntakeListJobs(ctx, dbgen.CoordinatorIntakeListJobsParams{StatusFilter: strings.TrimSpace(status), IncludePrivate: includePrivate, RowLimit: int32(min(limit, MaxIntakeListLimit))})
	if err != nil {
		return nil, err
	}
	out := make([]CoordinatorIntakeJobView, 0, len(rows))
	for _, r := range rows {
		if includePrivate || r.Confidentiality == coordinator.IntakeConfidentialityPublic {
			out = append(out, MapIntakeJobRow(r))
		}
	}
	return out, nil
}

func GetIntakeJob(ctx context.Context, q *dbgen.Queries, id int64, includePrivate bool) (CoordinatorIntakeJobView, error) {
	if q == nil {
		return CoordinatorIntakeJobView{}, errors.New("база данных не инициализирована")
	}
	row, err := q.CoordinatorIntakeGetJobByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !includePrivate && row.Confidentiality != coordinator.IntakeConfidentialityPublic) {
		return CoordinatorIntakeJobView{}, ErrIntakeJobNotFound
	}
	if err != nil {
		return CoordinatorIntakeJobView{}, err
	}
	return MapIntakeJobRow(row), nil
}

func ReadAgentFleetLogs(ctx context.Context, q *dbgen.Queries, readLogs func(context.Context, int64, int) (coordinator.LogsResponse, error), id int64, tail int) (AgentFleetLogsResponse, error) {
	if tail <= 0 {
		tail = defaultFleetLogTail
	}
	raw, err := readLogs(ctx, id, min(tail, maxFleetLogTail))
	if err != nil {
		return AgentFleetLogsResponse{}, err
	}
	clean, _ := security.StripIngressUnicode(raw.Lines)
	if redacted, _, rErr := security.Redact(ctx, clean); rErr == nil {
		clean = redacted
	}
	row, _ := q.CoordinatorGetDispatchByID(ctx, id)
	return AgentFleetLogsResponse{DispatchID: raw.DispatchID, TaskKey: row.TaskKey, PartKey: row.PartKey, Status: raw.Status, Lines: clean}, nil
}

func HandleExternalMail(rCtx context.Context, q *dbgen.Queries, rawState json.RawMessage, letterID int64, enqueue func(context.Context, CoordinatorIntakeEnqueueRequest) (CoordinatorIntakeJobView, error)) {
	var snap struct {
		Letters []struct {
			ID                  int64 `json:"id"`
			Sender, Title, Body string
			Private             bool `json:"private"`
			Provenance          *struct {
				Channel             string `json:"channel"`
				SenderKind          string `json:"sender_kind"`
				Integrity           string `json:"integrity"`
				Confidentiality     string `json:"confidentiality"`
				SanitizedBlobSHA256 string `json:"sanitized_blob_sha256"`
			} `json:"provenance"`
		} `json:"letters"`
	}
	if json.Unmarshal(rawState, &snap) != nil {
		return
	}
	for _, l := range snap.Letters {
		if l.ID != letterID || l.Provenance == nil || l.Provenance.Integrity != coordinator.IntakeIntegrityUntrusted {
			continue
		}
		conf := coordinator.IntakeConfidentialityPublic
		if l.Private || l.Provenance.Confidentiality == coordinator.IntakeConfidentialityPrivate {
			conf = coordinator.IntakeConfidentialityPrivate
		}
		kind, ref := mapProvenanceToIntakeSource(l.Provenance.Channel, l.Provenance.SenderKind), fmt.Sprintf("letter:%d", l.ID)
		blobSHA := strings.ToLower(strings.TrimSpace(l.Provenance.SanitizedBlobSHA256))
		if blobSHA != "" {
			if rows, err := q.CoordinatorIntakeListJobs(rCtx, dbgen.CoordinatorIntakeListJobsParams{IncludePrivate: true, RowLimit: 50}); err == nil {
				digest := coordinator.CanonicalIntakeDigest(kind, ref, blobSHA, conf)
				for _, r := range rows {
					if r.InputDigest == digest {
						return
					}
				}
			}
		}
		_, _ = enqueue(rCtx, CoordinatorIntakeEnqueueRequest{
			SourceKind: kind, SourceRef: ref, SourceBlobSHA256: blobSHA, LetterID: l.ID,
			Header: fmt.Sprintf("From: %s\nSubject: %s", l.Sender, l.Title), Body: l.Body, Confidentiality: conf,
		})
		return
	}
}

func mapProvenanceToIntakeSource(channel, senderKind string) string {
	switch ch := strings.ToLower(strings.TrimSpace(channel)); ch {
	case coordinator.IntakeSourceEML, coordinator.IntakeSourceJira, coordinator.IntakeSourceMCP:
		return ch
	default:
		if strings.EqualFold(strings.TrimSpace(senderKind), coordinator.IntakeSourceExternalAI) {
			return coordinator.IntakeSourceExternalAI
		}
		return coordinator.IntakeSourceDerived
	}
}

func SanitizeAndStoreIntakeBlob(ctx context.Context, q *dbgen.Queries, raw string, maxBlobBytes int) (string, error) {
	cleaned, _ := security.StripIngressUnicode(raw)
	redacted, _, err := security.Redact(ctx, cleaned)
	if err != nil {
		return "", deskkit.Problem("Не удалось очистить секреты перед сохранением в desk_blobs")
	}
	payload := []byte(redacted)
	if len(payload) == 0 || len(payload) > maxBlobBytes {
		return "", deskkit.Problem("Некорректный размер входного текста для intake")
	}
	sum := sha256.Sum256(payload)
	shaHex := hex.EncodeToString(sum[:])
	return shaHex, q.IngestInsertSanitizedBlob(ctx, dbgen.IngestInsertSanitizedBlobParams{Sha256: shaHex, SizeBytes: int64(len(payload)), Data: payload})
}

func DeskIntakeAuditText(ctx context.Context, label, text string) ([]string, error) {
	rep, err := security.AuditText(ctx, label, text)
	if err != nil || rep.HighCount == 0 {
		return nil, err
	}
	out := make([]string, 0, rep.HighCount)
	for _, f := range rep.Findings {
		if f.Severity == security.SeverityHigh {
			out = append(out, fmt.Sprintf("%s: %s", f.RuleID, f.Description))
		}
	}
	return out, nil
}

func MapIntakeJobRow(r dbgen.CoordinatorIntakeJob) CoordinatorIntakeJobView {
	view := CoordinatorIntakeJobView{ID: r.ID, SourceKind: r.SourceKind, SourceRef: r.SourceRef, SourceBlobSHA256: r.SourceBlobSha256, InputDigest: r.InputDigest, Integrity: r.Integrity, Confidentiality: r.Confidentiality, ChunkCount: int(r.ChunkCount), Status: r.Status, ValidationError: r.ValidationError, CreatedAt: r.CreatedAt, CompletedAt: r.CompletedAt}
	if len(r.IntakeBrief) > 2 {
		var brief coordinator.IntakeBrief
		if json.Unmarshal(r.IntakeBrief, &brief) == nil && brief.SourceBlobSHA256 != "" {
			view.IntakeBrief = &brief
		}
	}
	return view
}

func ProjectAgentFleetStatus(s CoordinatorStatusResponse) AgentFleetStatusResponse {
	dispatches, runners := make([]AgentFleetDispatchView, 0, len(s.Dispatches)), make([]AgentFleetRunnerView, 0, len(s.Runners))
	for _, d := range s.Dispatches {
		dispatches = append(dispatches, AgentFleetDispatchView{ID: d.ID, TaskKey: d.TaskKey, TaskTitle: d.TaskTitle, PartKey: d.PartKey, PlanVersion: d.PlanVersion, Repo: d.Repo, Priority: d.Priority, ProfileID: d.ProfileID, Holder: d.Holder, Status: d.Status, WorkRunID: d.WorkRunID, Branch: d.Branch, ExitCode: d.ExitCode, ErrorMessage: d.ErrorMessage, Paths: d.Paths, CreatedAt: d.CreatedAt, StartedAt: d.StartedAt, LastActivityAt: d.LastActivityAt, EndedAt: d.EndedAt, UpdatedAt: d.UpdatedAt})
	}
	for _, r := range s.Runners {
		runners = append(runners, AgentFleetRunnerView{ID: r.ID, Label: r.Label, Binary: r.Binary, Available: r.Available, HookSupported: r.HookSupported, HookStatus: r.HookStatus, Default: r.Default, Builtin: r.Builtin})
	}
	return AgentFleetStatusResponse{Mode: s.Mode, MaxParallel: s.MaxParallel, WaveBudget: s.WaveBudget, WaveUsed: s.WaveUsed, DefaultProfile: s.DefaultProfile, PauseReason: s.PauseReason, PausedByBreaker: s.PausedByBreaker, Rev: s.Rev, ActiveCount: s.ActiveCount, ReadyCount: s.ReadyCount, StalledCount: s.StalledCount, Dispatches: dispatches, Waiting: s.Waiting, Runners: runners}
}
