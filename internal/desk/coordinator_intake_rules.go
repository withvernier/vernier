package desk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/security"
)

func mapIntakeErr(err error) error {
	if errors.Is(err, errIntakeJobNotFound) {
		return huma.Error404NotFound(err.Error())
	}
	return mapAPIError(err)
}

func (e *deskIntakeEngine) resolveIntakeProfile(ctx context.Context, q *dbgen.Queries) (string, coordinator.RunnerProfile) {
	coord := e.app.coordinatorEngine()
	coord.mu.RLock()
	cfg, look := coord.runnersCfg, coord.lookPath
	coord.mu.RUnlock()
	requested := ""
	if chief, err := q.CoordinatorChiefGetSettings(ctx); err == nil {
		requested = strings.TrimSpace(chief.IntakeProfile)
	}
	if id, prof, ok := coordinator.ResolveProfile(cfg, requested, look); ok {
		return id, prof
	}
	return "claude", coordinator.BuiltinPresets()["claude"]
}

func (e *deskIntakeEngine) listJobs(ctx context.Context, status string, limit int, includePrivate bool) ([]CoordinatorIntakeJobView, error) {
	if e.app.db == nil {
		return nil, errors.New("база данных не инициализирована")
	}
	if limit <= 0 {
		limit = defaultIntakeListLimit
	}
	rows, err := dbgen.New(e.app.db).CoordinatorIntakeListJobs(ctx, dbgen.CoordinatorIntakeListJobsParams{StatusFilter: strings.TrimSpace(status), IncludePrivate: includePrivate, RowLimit: int32(min(limit, maxIntakeListLimit))})
	if err != nil {
		return nil, err
	}
	out := make([]CoordinatorIntakeJobView, 0, len(rows))
	for _, r := range rows {
		if includePrivate || r.Confidentiality == coordinator.IntakeConfidentialityPublic {
			out = append(out, mapIntakeJobRow(r))
		}
	}
	return out, nil
}

func (e *deskIntakeEngine) getJob(ctx context.Context, id int64, includePrivate bool) (CoordinatorIntakeJobView, error) {
	if e.app.db == nil {
		return CoordinatorIntakeJobView{}, errors.New("база данных не инициализирована")
	}
	row, err := dbgen.New(e.app.db).CoordinatorIntakeGetJobByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !includePrivate && row.Confidentiality != coordinator.IntakeConfidentialityPublic) {
		return CoordinatorIntakeJobView{}, errIntakeJobNotFound
	}
	if err != nil {
		return CoordinatorIntakeJobView{}, err
	}
	return mapIntakeJobRow(row), nil
}

func (e *deskIntakeEngine) readAgentFleetLogs(ctx context.Context, coord *deskCoordinator, id int64, tail int) (AgentFleetLogsResponse, error) {
	if tail <= 0 {
		tail = defaultFleetLogTail
	}
	raw, err := coord.readDispatchLogs(ctx, id, min(tail, maxFleetLogTail))
	if err != nil {
		return AgentFleetLogsResponse{}, err
	}
	clean, _ := security.StripIngressUnicode(raw.Lines)
	if redacted, _, rErr := security.Redact(ctx, clean); rErr == nil {
		clean = redacted
	}
	row, _ := dbgen.New(e.app.db).CoordinatorGetDispatchByID(ctx, id)
	return AgentFleetLogsResponse{DispatchID: raw.DispatchID, TaskKey: row.TaskKey, PartKey: row.PartKey, Status: raw.Status, Lines: clean}, nil
}

func (e *deskIntakeEngine) handleExternalMailSignal(ctx context.Context, letterID int64) {
	if e.app.db == nil || letterID <= 0 {
		return
	}
	rCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var rawState json.RawMessage
	if err := e.app.db.QueryRow(rCtx, stateQuery).Scan(&rawState); err != nil {
		return
	}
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
			if rows, err := dbgen.New(e.app.db).CoordinatorIntakeListJobs(rCtx, dbgen.CoordinatorIntakeListJobsParams{IncludePrivate: true, RowLimit: 50}); err == nil {
				digest := coordinator.CanonicalIntakeDigest(kind, ref, blobSHA, conf)
				for _, r := range rows {
					if r.InputDigest == digest {
						return
					}
				}
			}
		}
		_, _ = e.enqueue(rCtx, CoordinatorIntakeEnqueueRequest{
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

func sanitizeAndStoreIntakeBlob(ctx context.Context, q *dbgen.Queries, raw string) (string, error) {
	cleaned, _ := security.StripIngressUnicode(raw)
	redacted, _, err := security.Redact(ctx, cleaned)
	if err != nil {
		return "", problem("Не удалось очистить секреты перед сохранением в desk_blobs")
	}
	payload := []byte(redacted)
	if len(payload) == 0 || len(payload) > maxBlobBytes {
		return "", problem("Некорректный размер входного текста для intake")
	}
	sum := sha256.Sum256(payload)
	shaHex := hex.EncodeToString(sum[:])
	return shaHex, q.IngestInsertSanitizedBlob(ctx, dbgen.IngestInsertSanitizedBlobParams{Sha256: shaHex, SizeBytes: int64(len(payload)), Data: payload})
}

func deskIntakeAuditText(ctx context.Context, label, text string) ([]string, error) {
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

func mapIntakeJobRow(r dbgen.CoordinatorIntakeJob) CoordinatorIntakeJobView {
	view := CoordinatorIntakeJobView{ID: r.ID, SourceKind: r.SourceKind, SourceRef: r.SourceRef, SourceBlobSHA256: r.SourceBlobSha256, InputDigest: r.InputDigest, Integrity: r.Integrity, Confidentiality: r.Confidentiality, ChunkCount: int(r.ChunkCount), Status: r.Status, ValidationError: r.ValidationError, CreatedAt: r.CreatedAt, CompletedAt: r.CompletedAt}
	if len(r.IntakeBrief) > 2 {
		var brief coordinator.IntakeBrief
		if json.Unmarshal(r.IntakeBrief, &brief) == nil && brief.SourceBlobSHA256 != "" {
			view.IntakeBrief = &brief
		}
	}
	return view
}

func projectAgentFleetStatus(s CoordinatorStatusResponse) AgentFleetStatusResponse {
	dispatches, runners := make([]AgentFleetDispatchView, 0, len(s.Dispatches)), make([]AgentFleetRunnerView, 0, len(s.Runners))
	for _, d := range s.Dispatches {
		dispatches = append(dispatches, AgentFleetDispatchView{ID: d.ID, TaskKey: d.TaskKey, TaskTitle: d.TaskTitle, PartKey: d.PartKey, PlanVersion: d.PlanVersion, Repo: d.Repo, Priority: d.Priority, ProfileID: d.ProfileID, Holder: d.Holder, Status: d.Status, WorkRunID: d.WorkRunID, Branch: d.Branch, ExitCode: d.ExitCode, ErrorMessage: d.ErrorMessage, Paths: d.Paths, CreatedAt: d.CreatedAt, StartedAt: d.StartedAt, LastActivityAt: d.LastActivityAt, EndedAt: d.EndedAt, UpdatedAt: d.UpdatedAt})
	}
	for _, r := range s.Runners {
		runners = append(runners, AgentFleetRunnerView{ID: r.ID, Label: r.Label, Binary: r.Binary, Available: r.Available, HookSupported: r.HookSupported, HookStatus: r.HookStatus, Default: r.Default, Builtin: r.Builtin})
	}
	return AgentFleetStatusResponse{Mode: s.Mode, MaxParallel: s.MaxParallel, WaveBudget: s.WaveBudget, WaveUsed: s.WaveUsed, DefaultProfile: s.DefaultProfile, PauseReason: s.PauseReason, PausedByBreaker: s.PausedByBreaker, Rev: s.Rev, ActiveCount: s.ActiveCount, ReadyCount: s.ReadyCount, StalledCount: s.StalledCount, Dispatches: dispatches, Waiting: s.Waiting, Runners: runners}
}
