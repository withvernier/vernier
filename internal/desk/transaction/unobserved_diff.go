package transaction

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck/factsheet"
)

const (
	UnobservedDiffErrorCode     = "unobserved_diff"
	UnobservedDiffAuditAction   = "unobserved_diff_accept_human_direct"
	UnobservedDiffAuditOutcome  = "accepted_human_direct"
	UnobservedDiffAuditTarget   = "review_request"
	unobservedDiffOriginHuman   = "human_direct"
	unobservedDiffActorOperator = "operator"
)

// ErrUnobservedDiffBlocked signals that submit was rejected due to unexplained
// diff paths under full trace coverage (ADR-0061 §3).
var ErrUnobservedDiffBlocked = errors.New("unobserved_diff: обнаружены ненаблюдённые изменения")

// UnobservedDiffError is a structured HTTP 422 refusal returned when submit
// finds diff(base, head) paths without observed agent writes or confirmed
// human_direct facts under full trace coverage.
type UnobservedDiffError struct {
	Title           string   `json:"title"`
	Status          int      `json:"status"`
	Detail          string   `json:"detail"`
	Code            string   `json:"code"`
	Part            string   `json:"part,omitempty"`
	RunID           int64    `json:"run_id,omitempty"`
	Coverage        string   `json:"coverage"`
	Epistemic       string   `json:"epistemic"`
	UnobservedPaths []string `json:"unobserved_paths"`
}

func (e *UnobservedDiffError) Error() string {
	if e == nil {
		return ""
	}
	return e.Detail
}

// GetStatus satisfies huma.StatusError and commands error classification with HTTP 422.
func (e *UnobservedDiffError) GetStatus() int {
	if e == nil || e.Status <= 0 {
		return http.StatusUnprocessableEntity
	}
	return e.Status
}

func (e *UnobservedDiffError) Unwrap() error        { return ErrUnobservedDiffBlocked }
func (e *UnobservedDiffError) Is(target error) bool { return target == ErrUnobservedDiffBlocked }

// UnobservedDiffAuditDetail is persisted in append-only security_audit_log when
// an operator explicitly accepts an unobserved_diff remainder as human_direct.
type UnobservedDiffAuditDetail struct {
	TaskID        string            `json:"task_id"`
	Part          string            `json:"part"`
	PlanRev       int               `json:"plan_rev"`
	RunID         int64             `json:"run_id"`
	RequestID     int64             `json:"request_id"`
	Repo          string            `json:"repo"`
	BaseSHA       string            `json:"base_sha,omitempty"`
	HeadSHA       string            `json:"head_sha"`
	Origin        string            `json:"origin"`
	ActorKind     string            `json:"actor_kind"`
	AcceptedPaths []string          `json:"accepted_paths"`
	AcceptedBlobs map[string]string `json:"accepted_blobs,omitempty"`
}

type unobservedDiffAcceptance struct {
	taskID        string
	part          string
	planRev       int
	runID         int64
	repo          string
	baseSHA       string
	headSHA       string
	actorID       string
	acceptedPaths []string
	acceptedBlobs map[string]string
}

type telemetryLedgerPayload struct {
	Coverage             string                             `json:"coverage"`
	FilesWritten         int                                `json:"files_written"`
	WriteOps             int                                `json:"write_ops"`
	ReadFiles            []string                           `json:"read_files"`
	WrittenFiles         []string                           `json:"written_files"`
	BlindEditFiles       []string                           `json:"blind_edit_files"`
	WriteBlobSnapshots   []factsheet.WriteBlobSnapshotInput `json:"write_blob_snapshots"`
	HumanDirectEdits     []factsheet.HumanDirectEditInput   `json:"human_direct_edits"`
	EpisodeTrace         *factsheet.ProcessTrace            `json:"episode_trace"`
	EpisodeRetrospective *telemetryRetrospectivePayload     `json:"episode_retrospective"`
	Episode              *telemetryEpisodePayload           `json:"episode"`
}

type telemetryRetrospectivePayload struct {
	Coverage      string `json:"coverage"`
	TurningPoints []struct {
		ID    string   `json:"id"`
		Kind  string   `json:"kind"`
		Paths []string `json:"paths"`
	} `json:"turning_points"`
	TestArcs []struct {
		EditsBefore   []string `json:"edits_before"`
		NewReadsAfter []string `json:"new_reads_after"`
		EditsAfter    []string `json:"edits_after"`
	} `json:"test_arcs"`
}

type telemetryEpisodePayload struct {
	Coverage       string   `json:"coverage"`
	ReadFiles      []string `json:"read_files"`
	WrittenFiles   []string `json:"written_files"`
	BlindEditFiles []string `json:"blind_edit_files"`
}

func (w Work) checkUnobservedDiff(c Command) (*unobservedDiffAcceptance, error) {
	var operatorActor string
	if c.AcceptUnobserved {
		actor, err := requireOperatorAcceptUnobserved(w.Context)
		if err != nil {
			return nil, err
		}
		operatorActor = actor
	}
	if c.Run <= 0 {
		return nil, nil
	}
	q := dbgen.New(w.Tx)
	runCtx, err := q.TestGuardGetActiveRunContext(w.Context, dbgen.TestGuardGetActiveRunContextParams{
		ID:     c.Run,
		TaskID: c.Task,
		Part:   c.Part,
	})
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(runCtx.Repo) == "" || strings.TrimSpace(c.SHA) == "" {
		return nil, nil
	}
	repo, ok := w.Services.Repos[runCtx.Repo]
	if !ok {
		return nil, problem("Репозиторий не подключен")
	}
	var diffBlobs map[string]string
	if pf := ActionPreflightFromContext(w.Context); pf.matchesDiffBlobs(runCtx.Repo, runCtx.BaseSha, c.SHA) {
		diffBlobs, err = pf.diffBlobs, pf.diffBlobsErr
	} else {
		diffBlobs, err = repo.DiffFileBlobs(w.Context, runCtx.BaseSha, c.SHA)
	}
	if err != nil {
		return nil, problem(fmt.Sprintf("%s: проверка unobserved_diff не выполнена: %s", c.Part, err))
	}
	if len(diffBlobs) == 0 {
		return nil, nil
	}

	in, err := w.buildSubmitProvenanceInput(q, c, runCtx.Repo, diffBlobs)
	if err != nil {
		return nil, err
	}
	res := factsheet.DetectUnobservedDiff(in)
	if !res.Blocking {
		return nil, nil
	}
	if !c.AcceptUnobserved {
		return nil, newUnobservedDiffError(c.Part, c.Run, res)
	}

	acceptedPaths, acceptedBlobs := selectAcceptedUnobservedPaths(res.UnobservedPaths, c.AcceptUnobservedPaths, diffBlobs)
	for _, p := range acceptedPaths {
		in.HumanDirectEdits = append(in.HumanDirectEdits, factsheet.HumanDirectEditInput{
			Path:       p,
			NewBlobOID: acceptedBlobs[p],
			ActorID:    operatorActor,
		})
	}
	after := factsheet.DetectUnobservedDiff(in)
	if after.Blocking {
		return nil, newUnobservedDiffError(c.Part, c.Run, after)
	}
	return &unobservedDiffAcceptance{
		taskID:        c.Task,
		part:          c.Part,
		planRev:       int(runCtx.PlanRev),
		runID:         c.Run,
		repo:          runCtx.Repo,
		baseSHA:       runCtx.BaseSha,
		headSHA:       c.SHA,
		actorID:       operatorActor,
		acceptedPaths: acceptedPaths,
		acceptedBlobs: acceptedBlobs,
	}, nil
}

func (w Work) recordUnobservedDiffAccepted(acc *unobservedDiffAcceptance, requestID int64) error {
	if acc == nil || len(acc.acceptedPaths) == 0 || requestID <= 0 {
		return nil
	}
	detailJSON, err := json.Marshal(UnobservedDiffAuditDetail{
		TaskID:        acc.taskID,
		Part:          acc.part,
		PlanRev:       acc.planRev,
		RunID:         acc.runID,
		RequestID:     requestID,
		Repo:          acc.repo,
		BaseSHA:       acc.baseSHA,
		HeadSHA:       acc.headSHA,
		Origin:        unobservedDiffOriginHuman,
		ActorKind:     unobservedDiffActorOperator,
		AcceptedPaths: acc.acceptedPaths,
		AcceptedBlobs: acc.acceptedBlobs,
	})
	if err != nil {
		return err
	}
	_, err = dbgen.New(w.Tx).IdentityInsertSecurityAuditLog(w.Context, dbgen.IdentityInsertSecurityAuditLogParams{
		ActorID:    acc.actorID,
		Action:     UnobservedDiffAuditAction,
		TargetType: UnobservedDiffAuditTarget,
		TargetID:   strconv.FormatInt(requestID, 10),
		Outcome:    UnobservedDiffAuditOutcome,
		DetailJson: json.RawMessage(detailJSON),
	})
	return err
}

func (w Work) buildSubmitProvenanceInput(
	q *dbgen.Queries,
	c Command,
	repoKey string,
	diffBlobs map[string]string,
) (factsheet.ProvenanceInput, error) {
	in := factsheet.ProvenanceInput{
		RunID:     c.Run,
		DiffFiles: diffFileBlobsFromMap(diffBlobs),
	}
	part := c.Part
	if prevSnap, err := q.GetLatestPartGitSnapshot(w.Context, dbgen.GetLatestPartGitSnapshotParams{
		TaskID: c.Task,
		Part:   &part,
		Repo:   repoKey,
	}); err == nil && len(prevSnap.FileBlobs) > 0 && string(prevSnap.FileBlobs) != "null" {
		var prevBlobs map[string]string
		if json.Unmarshal(prevSnap.FileBlobs, &prevBlobs) == nil && len(prevBlobs) > 0 {
			in.PrevDecisionBlobs = prevBlobs
		}
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return factsheet.ProvenanceInput{}, err
	}

	if runMeta, err := q.RunGetActiveParentForWave(w.Context, c.Run); err == nil && runMeta.SessionMode == "pair" {
		actor := currentActorID(w.Context)
		for _, df := range in.DiffFiles {
			in.HumanDirectEdits = append(in.HumanDirectEdits, factsheet.HumanDirectEditInput{
				Path:       df.Path,
				NewBlobOID: df.NewBlobOID,
				ActorID:    actor,
			})
		}
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return factsheet.ProvenanceInput{}, err
	}

	telemetryRows, err := q.ZoneListTelemetry(w.Context, dbgen.ZoneListTelemetryParams{RunID: c.Run})
	if err != nil {
		return factsheet.ProvenanceInput{}, err
	}
	applyTelemetryToProvenance(&in, telemetryRows)
	return in, nil
}

func applyTelemetryToProvenance(in *factsheet.ProvenanceInput, rows []dbgen.ZoneListTelemetryRow) {
	if in == nil || len(rows) == 0 {
		return
	}
	sawFull := false
	degraded := false
	trace := &factsheet.ProcessTrace{}

	for _, row := range rows {
		if row.TelemetryStatus == "interrupted" || row.TelemetryStatus == "pre_launch_failed" {
			degraded = true
		}
		if len(row.Ledger) == 0 || string(row.Ledger) == "null" {
			continue
		}
		var rawFields map[string]json.RawMessage
		if err := json.Unmarshal(row.Ledger, &rawFields); err != nil || len(rawFields) == 0 {
			continue
		}
		var payload telemetryLedgerPayload
		if err := json.Unmarshal(row.Ledger, &payload); err != nil {
			continue
		}

		cov := resolveTelemetryCoverage(payload)
		if cov == factsheet.CoverageFull {
			if hasPathLevelObservation(rawFields, payload) {
				sawFull = true
			} else {
				// Counter-only legacy ledger without per-file write records degrades honestly (ADR-0027).
				degraded = true
			}
		} else if cov != "" {
			degraded = true
		}

		mergeLedgerPayloadIntoProvenance(in, trace, payload)
	}

	switch {
	case degraded:
		in.Coverage = factsheet.CoveragePartial
	case sawFull:
		in.Coverage = factsheet.CoverageFull
	default:
		in.Coverage = factsheet.CoverageUnknown
	}
	trace.Coverage = in.Coverage
	if len(trace.ReadFiles) > 0 || len(trace.BlindEditFiles) > 0 || len(trace.TurningPoints) > 0 {
		in.Trace = trace
	}
}

func resolveTelemetryCoverage(p telemetryLedgerPayload) string {
	candidates := []string{p.Coverage}
	if p.EpisodeTrace != nil {
		candidates = append(candidates, p.EpisodeTrace.Coverage)
	}
	if p.EpisodeRetrospective != nil {
		candidates = append(candidates, p.EpisodeRetrospective.Coverage)
	}
	if p.Episode != nil {
		candidates = append(candidates, p.Episode.Coverage)
	}
	for _, raw := range candidates {
		norm := strings.ToLower(strings.TrimSpace(raw))
		if norm == "" {
			continue
		}
		return norm
	}
	return ""
}

func hasPathLevelObservation(rawFields map[string]json.RawMessage, p telemetryLedgerPayload) bool {
	for _, key := range []string{
		"written_files",
		"write_blob_snapshots",
		"blind_edit_files",
		"episode_trace",
		"episode_retrospective",
	} {
		if _, ok := rawFields[key]; ok {
			return true
		}
	}
	if p.Episode != nil && (len(p.Episode.WrittenFiles) > 0 || len(p.Episode.BlindEditFiles) > 0) {
		return true
	}
	return p.FilesWritten == 0 && p.WriteOps == 0
}

func mergeLedgerPayloadIntoProvenance(
	in *factsheet.ProvenanceInput,
	trace *factsheet.ProcessTrace,
	p telemetryLedgerPayload,
) {
	in.ReadFiles = append(in.ReadFiles, p.ReadFiles...)
	in.WrittenFiles = append(in.WrittenFiles, p.WrittenFiles...)
	in.BlindEditFiles = append(in.BlindEditFiles, p.BlindEditFiles...)
	in.WriteBlobSnapshots = append(in.WriteBlobSnapshots, p.WriteBlobSnapshots...)
	in.HumanDirectEdits = append(in.HumanDirectEdits, p.HumanDirectEdits...)

	if p.EpisodeTrace != nil {
		trace.ReadFiles = append(trace.ReadFiles, p.EpisodeTrace.ReadFiles...)
		trace.BlindEditFiles = append(trace.BlindEditFiles, p.EpisodeTrace.BlindEditFiles...)
		trace.TurningPoints = append(trace.TurningPoints, p.EpisodeTrace.TurningPoints...)
	}
	if p.EpisodeRetrospective != nil {
		for _, tp := range p.EpisodeRetrospective.TurningPoints {
			if strings.EqualFold(strings.TrimSpace(tp.Kind), "blind_edit") && len(tp.Paths) > 0 {
				in.BlindEditFiles = append(in.BlindEditFiles, tp.Paths...)
				trace.TurningPoints = append(trace.TurningPoints, factsheet.TraceTurningPoint{
					ID:    tp.ID,
					Kind:  tp.Kind,
					Paths: tp.Paths,
				})
			}
		}
		for _, arc := range p.EpisodeRetrospective.TestArcs {
			in.WrittenFiles = append(in.WrittenFiles, arc.EditsBefore...)
			in.WrittenFiles = append(in.WrittenFiles, arc.EditsAfter...)
			in.ReadFiles = append(in.ReadFiles, arc.NewReadsAfter...)
		}
	}
	if p.Episode != nil {
		in.ReadFiles = append(in.ReadFiles, p.Episode.ReadFiles...)
		in.WrittenFiles = append(in.WrittenFiles, p.Episode.WrittenFiles...)
		in.BlindEditFiles = append(in.BlindEditFiles, p.Episode.BlindEditFiles...)
	}
}

func requireOperatorAcceptUnobserved(ctx context.Context) (string, error) {
	p := deskkit.PrincipalFromContext(ctx)
	if !p.CanReviewOrMerge() {
		return "", deskkit.Forbidden("Явное принятие unobserved_diff как human_direct доступно только оператору с правами ревью")
	}
	actor := strings.TrimSpace(p.ActorID)
	if actor == "" {
		actor = "local"
	}
	if actor == AutonomyActorSystem || actor == AutonomyActorCoordinator || strings.EqualFold(actor, "agent") {
		return "", deskkit.Forbidden("Явное принятие unobserved_diff должно быть выполнено человеком, а не агентом")
	}
	return actor, nil
}

func selectAcceptedUnobservedPaths(
	unobserved []string,
	requested []string,
	diffBlobs map[string]string,
) ([]string, map[string]string) {
	allowed := make(map[string]bool, len(requested))
	for _, raw := range requested {
		if norm := normalizeUnobservedPath(raw); norm != "" {
			allowed[norm] = true
		}
	}
	accepted := make([]string, 0, len(unobserved))
	blobs := make(map[string]string, len(unobserved))
	for _, p := range unobserved {
		norm := normalizeUnobservedPath(p)
		if norm == "" {
			continue
		}
		if len(allowed) > 0 && !allowed[norm] {
			continue
		}
		accepted = append(accepted, norm)
		if oid := strings.ToLower(strings.TrimSpace(diffBlobs[norm])); oid != "" && strings.Trim(oid, "0") != "" {
			blobs[norm] = oid
		}
	}
	slices.Sort(accepted)
	return accepted, blobs
}

func diffFileBlobsFromMap(blobs map[string]string) []factsheet.DiffFileBlob {
	out := make([]factsheet.DiffFileBlob, 0, len(blobs))
	for rawPath, rawOID := range blobs {
		norm := normalizeUnobservedPath(rawPath)
		if norm == "" {
			continue
		}
		oid := strings.ToLower(strings.TrimSpace(rawOID))
		status := "M"
		if strings.Trim(oid, "0") == "" {
			status = "D"
			oid = ""
		}
		out = append(out, factsheet.DiffFileBlob{
			Path:       norm,
			Status:     status,
			NewBlobOID: oid,
		})
	}
	slices.SortFunc(out, func(a, b factsheet.DiffFileBlob) int {
		return cmp.Compare(a.Path, b.Path)
	})
	return out
}

func normalizeUnobservedPath(raw string) string {
	p := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimPrefix(p, "/")
	if p == "" || p == "." {
		return ""
	}
	cleaned := path.Clean(p)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return ""
	}
	return cleaned
}

func newUnobservedDiffError(part string, runID int64, res factsheet.UnobservedDiffResult) *UnobservedDiffError {
	paths := slices.Clone(res.UnobservedPaths)
	slices.Sort(paths)
	detail := fmt.Sprintf(
		"%s: обнаружены ненаблюдённые изменения (unobserved_diff, %d): %s. Запуск #%d остаётся открытым: оператор может явно принять остаток как human_direct (accept_unobserved=true) или остановить/вернуть запуск.",
		part,
		len(paths),
		strings.Join(paths, ", "),
		runID,
	)
	return &UnobservedDiffError{
		Title:           http.StatusText(http.StatusUnprocessableEntity),
		Status:          http.StatusUnprocessableEntity,
		Detail:          detail,
		Code:            UnobservedDiffErrorCode,
		Part:            part,
		RunID:           runID,
		Coverage:        res.Coverage,
		Epistemic:       res.Epistemic,
		UnobservedPaths: paths,
	}
}
