package reports

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck/factsheet"
)

const provenanceAuditScanLimit = 200

// ProvenanceDeps supplies DB access and task-key matching without coupling reports to core/planning.
type ProvenanceDeps struct {
	DB        *pgxpool.Pool
	IsTaskKey func(string) bool
}

// ReviewProvenanceResponse is the read-only HTTP projection of deterministic HunkProvenance (ADR-0061 §3).
type ReviewProvenanceResponse struct {
	Rev           int64                      `json:"rev"`
	TaskID        string                     `json:"task_id"`
	Task          string                     `json:"task,omitempty"`
	RequestID     int64                      `json:"request_id"`
	Part          string                     `json:"part,omitempty"`
	Repo          string                     `json:"repo,omitempty"`
	BaseSHA       string                     `json:"base_sha,omitempty"`
	BaseTreeSHA   string                     `json:"base_tree_sha,omitempty"`
	HeadSHA       string                     `json:"head_sha,omitempty"`
	TreeSHA       string                     `json:"tree_sha,omitempty"`
	PrevRequestID *int64                     `json:"prev_request_id,omitempty"`
	RunID         int64                      `json:"run_id,omitempty"`
	HasSnapshot   bool                       `json:"has_snapshot"`
	Provenance    factsheet.ProvenanceReport `json:"provenance"`
}

type (
	reviewProvenanceInput struct {
		ID string `path:"id" doc:"Review request ID"`
	}
	taskProvenanceInput struct {
		ID        string `path:"id" doc:"Task UUID, VRN-N key, or numeric ID"`
		Part      string `query:"part" required:"false" doc:"Optional plan part filter (e.g. R1)"`
		RequestID int64  `query:"request_id" required:"false" minimum:"0" doc:"Optional review_request ID filter"`
	}
	provenanceOutput struct {
		CacheControl string `header:"Cache-Control"`
		Body         ReviewProvenanceResponse
	}
	ProjectedReviewRecord struct {
		ID       int64             `json:"id"`
		Plan     int               `json:"plan"`
		Key      string            `json:"key"`
		Commits  map[string]string `json:"commits"`
		Decision string            `json:"decision"`
		Checkout *struct {
			Base string `json:"base"`
			Run  int64  `json:"run"`
		} `json:"checkout"`
		GitSnapshot *ProjectedGitSnapshot     `json:"git_snapshot"`
		FactSheet   *ProjectedFactSheetHolder `json:"fact_sheet"`
	}
	ProjectedGitSnapshot struct {
		Repo        string            `json:"repo"`
		BaseSHA     string            `json:"base_sha"`
		BaseTreeSHA string            `json:"base_tree_sha"`
		HeadSHA     string            `json:"head_sha"`
		TreeSHA     string            `json:"tree_sha"`
		FileBlobs   map[string]string `json:"file_blobs"`
	}
	ProjectedFactSheetHolder struct {
		Provenance *factsheet.ProvenanceReport `json:"provenance"`
	}
	projectedTaskDetail struct {
		ID      string                  `json:"id"`
		Number  int32                   `json:"number"`
		History []ProjectedReviewRecord `json:"history"`
	}
	provenanceTelemetryPayload struct {
		Coverage             string                             `json:"coverage"`
		FilesWritten         int                                `json:"files_written"`
		WriteOps             int                                `json:"write_ops"`
		ReadFiles            []string                           `json:"read_files"`
		WrittenFiles         []string                           `json:"written_files"`
		BlindEditFiles       []string                           `json:"blind_edit_files"`
		WriteBlobSnapshots   []factsheet.WriteBlobSnapshotInput `json:"write_blob_snapshots"`
		HumanDirectEdits     []factsheet.HumanDirectEditInput   `json:"human_direct_edits"`
		EpisodeTrace         *factsheet.ProcessTrace            `json:"episode_trace"`
		EpisodeRetrospective *struct {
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
		} `json:"episode_retrospective"`
		Episode *struct {
			Coverage       string   `json:"coverage"`
			ReadFiles      []string `json:"read_files"`
			WrittenFiles   []string `json:"written_files"`
			BlindEditFiles []string `json:"blind_edit_files"`
		} `json:"episode"`
	}
)

// RequireProvenancePrincipal restricts provenance projections to operator and agent principals.
func RequireProvenancePrincipal(ctx context.Context) error {
	if p := deskkit.PrincipalFromContext(ctx); !p.IsOperator() && !p.IsAgent() {
		return huma.Error403Forbidden("Доступ к проекции происхождения ограничен оператором и агентом.")
	}
	return nil
}

// RegisterProvenanceAPI mounts read-only review and task provenance endpoints.
func RegisterProvenanceAPI(api huma.API, deps ProvenanceDeps) {
	readErrors := []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError}
	huma.Register(api, huma.Operation{
		OperationID: "get-review-provenance", Method: http.MethodGet, Path: "/api/reviews/{id}/provenance",
		Tags: []string{"Work"}, Errors: readErrors,
		Summary: "Read deterministic HunkProvenance projection for a review request without running Git (ADR-0061)",
	}, func(ctx context.Context, in *reviewProvenanceInput) (*provenanceOutput, error) {
		return serveProvenance(ctx, deps.DB, func(q *dbgen.Queries) (ReviewProvenanceResponse, error) {
			reviewID, err := strconv.ParseInt(strings.TrimSpace(in.ID), 10, 64)
			if err != nil || reviewID <= 0 {
				return ReviewProvenanceResponse{}, deskkit.NotFound("Запрос на ревью не найден")
			}
			return readReviewProvenance(ctx, q, reviewID)
		})
	})
	huma.Register(api, huma.Operation{
		OperationID: "get-task-provenance", Method: http.MethodGet, Path: "/api/tasks/{id}/provenance",
		Tags: []string{"Work"}, Errors: readErrors,
		Summary: "Read deterministic HunkProvenance projection for a task part or review request without running Git (ADR-0061)",
	}, func(ctx context.Context, in *taskProvenanceInput) (*provenanceOutput, error) {
		return serveProvenance(ctx, deps.DB, func(q *dbgen.Queries) (ReviewProvenanceResponse, error) {
			return readTaskProvenance(ctx, q, in.ID, in.Part, in.RequestID, deps.IsTaskKey)
		})
	})
}

func serveProvenance(ctx context.Context, db *pgxpool.Pool, fn func(q *dbgen.Queries) (ReviewProvenanceResponse, error)) (*provenanceOutput, error) {
	if err := RequireProvenancePrincipal(ctx); err != nil {
		return nil, err
	}
	if db == nil {
		return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
	}
	var resp ReviewProvenanceResponse
	err := pgx.BeginTxFunc(ctx, db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var txErr error
		resp, txErr = fn(dbgen.New(tx))
		return txErr
	})
	if err != nil {
		return nil, deskkit.MapAPIError(err)
	}
	return &provenanceOutput{CacheControl: "no-store", Body: resp}, nil
}

func readReviewProvenance(ctx context.Context, q *dbgen.Queries, reviewID int64) (ReviewProvenanceResponse, error) {
	row, err := q.MailGetReviewDetailJSON(ctx, reviewID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ReviewProvenanceResponse{}, deskkit.NotFound("Запрос на ревью не найден")
	}
	if err != nil {
		return ReviewProvenanceResponse{}, err
	}
	var rec ProjectedReviewRecord
	if err := json.Unmarshal(row.Review, &rec); err != nil {
		return ReviewProvenanceResponse{}, err
	}
	var taskNum int32
	if row.TaskNumber != nil {
		taskNum = *row.TaskNumber
	}
	var history []ProjectedReviewRecord
	if taskRow, tErr := q.MailGetTaskDetailJSON(ctx, dbgen.MailGetTaskDetailJSONParams{TaskID: row.TaskID}); tErr == nil {
		var taskDoc projectedTaskDetail
		if json.Unmarshal(taskRow.Task, &taskDoc) == nil {
			history = taskDoc.History
		}
	} else if !errors.Is(tErr, pgx.ErrNoRows) {
		return ReviewProvenanceResponse{}, tErr
	}
	return buildReviewProvenance(ctx, q, row.Rev, row.TaskID, taskNum, rec, history)
}

func readTaskProvenance(ctx context.Context, q *dbgen.Queries, rawTaskRef, rawPart string, requestID int64, isTaskKey func(string) bool) (ReviewProvenanceResponse, error) {
	taskID, taskNum, ok := parseProvenanceTaskRef(rawTaskRef, isTaskKey)
	if !ok {
		return ReviewProvenanceResponse{}, deskkit.NotFound("Задача не найдена")
	}
	row, err := q.MailGetTaskDetailJSON(ctx, dbgen.MailGetTaskDetailJSONParams{TaskID: taskID, TaskNumber: taskNum})
	if errors.Is(err, pgx.ErrNoRows) {
		return ReviewProvenanceResponse{}, deskkit.NotFound("Задача не найдена")
	}
	if err != nil {
		return ReviewProvenanceResponse{}, err
	}
	var taskDoc projectedTaskDetail
	if err := json.Unmarshal(row.Task, &taskDoc); err != nil {
		return ReviewProvenanceResponse{}, err
	}
	partFilter := strings.ToUpper(strings.TrimSpace(rawPart))
	selected, found := selectTaskReviewForProvenance(taskDoc.History, partFilter, requestID)
	if !found {
		if requestID > 0 {
			return ReviewProvenanceResponse{}, deskkit.NotFound("Запрос на ревью не найден")
		}
		return ReviewProvenanceResponse{
			Rev: row.Rev, TaskID: taskDoc.ID, Task: formatProvenanceTaskKey(taskDoc.Number), Part: partFilter,
			Provenance: factsheet.ProvenanceReport{
				Epistemic: factsheet.EpistemicNotObserved, Coverage: factsheet.CoverageUnknown, Files: []factsheet.FileProvenance{},
			},
		}, nil
	}
	return buildReviewProvenance(ctx, q, row.Rev, taskDoc.ID, taskDoc.Number, selected, taskDoc.History)
}

func buildReviewProvenance(ctx context.Context, q *dbgen.Queries, rev int64, taskID string, taskNum int32, rec ProjectedReviewRecord, history []ProjectedReviewRecord) (ReviewProvenanceResponse, error) {
	partKey := strings.TrimSpace(rec.Key)
	repoKey, baseSHA, baseTreeSHA, headSHA, treeSHA, hasSnap := resolveSnapshotMeta(rec)
	var runID int64
	if rec.Checkout != nil && rec.Checkout.Run > 0 {
		runID = rec.Checkout.Run
	}
	diffFiles, storedHunks := ExtractDiffFilesAndStoredHunks(rec)
	prevReqID, prevBlobs := findPreviousDecisionBlobs(history, rec.ID, partKey, repoKey)
	in := factsheet.ProvenanceInput{RunID: runID, DiffFiles: diffFiles, PrevDecisionBlobs: prevBlobs}
	if runID > 0 {
		if runMeta, err := q.WaveGetParentRunTaint(ctx, runID); err == nil && runMeta.SessionMode == "pair" {
			for _, df := range diffFiles {
				in.HumanDirectEdits = append(in.HumanDirectEdits, factsheet.HumanDirectEditInput{Path: df.Path, NewBlobOID: df.NewBlobOID})
			}
		} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return ReviewProvenanceResponse{}, err
		}
		telemetryRows, err := q.ZoneListTelemetry(ctx, dbgen.ZoneListTelemetryParams{RunID: runID})
		if err != nil {
			return ReviewProvenanceResponse{}, err
		}
		applyProvenanceTelemetry(&in, telemetryRows)
	}
	acceptedHuman, err := loadAcceptedHumanDirectEdits(ctx, q, rec.ID)
	if err != nil {
		return ReviewProvenanceResponse{}, err
	}
	in.HumanDirectEdits = append(in.HumanDirectEdits, acceptedHuman...)
	report := factsheet.ClassifyHunkProvenance(in)
	AttachStoredHunks(&report, storedHunks)
	return ReviewProvenanceResponse{
		Rev: rev, TaskID: taskID, Task: formatProvenanceTaskKey(taskNum),
		RequestID: rec.ID, Part: partKey, Repo: repoKey,
		BaseSHA: baseSHA, BaseTreeSHA: baseTreeSHA, HeadSHA: headSHA, TreeSHA: treeSHA,
		PrevRequestID: prevReqID, RunID: runID, HasSnapshot: hasSnap, Provenance: report,
	}, nil
}

func resolveSnapshotMeta(rec ProjectedReviewRecord) (repoKey, baseSHA, baseTreeSHA, headSHA, treeSHA string, hasSnap bool) {
	if s := rec.GitSnapshot; s != nil && (strings.TrimSpace(s.TreeSHA) != "" || len(s.FileBlobs) > 0) {
		hasSnap = true
		repoKey, baseSHA, baseTreeSHA = strings.TrimSpace(s.Repo), strings.TrimSpace(s.BaseSHA), strings.TrimSpace(s.BaseTreeSHA)
		headSHA, treeSHA = strings.TrimSpace(s.HeadSHA), strings.TrimSpace(s.TreeSHA)
	}
	if baseSHA == "" && rec.Checkout != nil {
		baseSHA = strings.TrimSpace(rec.Checkout.Base)
	}
	if (repoKey == "" || headSHA == "") && len(rec.Commits) > 0 {
		keys := slices.Sorted(maps.Keys(rec.Commits))
		if repoKey == "" {
			repoKey = strings.TrimSpace(keys[0])
		}
		if headSHA == "" {
			if sha, ok := rec.Commits[repoKey]; ok {
				headSHA = strings.TrimSpace(sha)
			} else {
				headSHA = strings.TrimSpace(rec.Commits[keys[0]])
			}
		}
	}
	return repoKey, baseSHA, baseTreeSHA, headSHA, treeSHA, hasSnap
}

func ExtractDiffFilesAndStoredHunks(rec ProjectedReviewRecord) ([]factsheet.DiffFileBlob, map[string][]factsheet.HunkProvenance) {
	storedByPath := make(map[string]factsheet.FileProvenance)
	storedHunks := make(map[string][]factsheet.HunkProvenance)
	if rec.FactSheet != nil && rec.FactSheet.Provenance != nil {
		for _, fp := range rec.FactSheet.Provenance.Files {
			if norm := normalizeAPIProvenancePath(fp.Path); norm != "" {
				storedByPath[norm] = fp
				if len(fp.Hunks) > 0 {
					storedHunks[norm] = fp.Hunks
				}
			}
		}
	}
	var out []factsheet.DiffFileBlob
	if rec.GitSnapshot != nil && len(rec.GitSnapshot.FileBlobs) > 0 {
		out = make([]factsheet.DiffFileBlob, 0, len(rec.GitSnapshot.FileBlobs))
		for rawPath, rawOID := range rec.GitSnapshot.FileBlobs {
			norm := normalizeAPIProvenancePath(rawPath)
			if norm == "" {
				continue
			}
			oid, status, oldOID := strings.ToLower(strings.TrimSpace(rawOID)), "M", ""
			if strings.Trim(oid, "0") == "" {
				status, oid = "D", ""
			}
			if sf, ok := storedByPath[norm]; ok {
				if st := strings.TrimSpace(sf.Status); st != "" {
					status = st
				}
				oldOID = strings.ToLower(strings.TrimSpace(sf.OldBlobOID))
			}
			out = append(out, factsheet.DiffFileBlob{Path: norm, Status: status, OldBlobOID: oldOID, NewBlobOID: oid})
		}
	} else {
		out = make([]factsheet.DiffFileBlob, 0, len(storedByPath))
		for norm, sf := range storedByPath {
			out = append(out, factsheet.DiffFileBlob{
				Path: norm, Status: strings.TrimSpace(sf.Status),
				OldBlobOID: strings.ToLower(strings.TrimSpace(sf.OldBlobOID)),
				NewBlobOID: strings.ToLower(strings.TrimSpace(sf.NewBlobOID)),
			})
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	slices.SortFunc(out, func(a, b factsheet.DiffFileBlob) int { return cmp.Compare(a.Path, b.Path) })
	return out, storedHunks
}

func AttachStoredHunks(report *factsheet.ProvenanceReport, storedHunks map[string][]factsheet.HunkProvenance) {
	if report == nil || len(storedHunks) == 0 {
		return
	}
	for i := range report.Files {
		fp := &report.Files[i]
		rawHunks := storedHunks[fp.Path]
		if len(fp.Hunks) > 0 || len(rawHunks) == 0 {
			continue
		}
		fp.Hunks = make([]factsheet.HunkProvenance, 0, len(rawHunks))
		for _, h := range rawHunks {
			fp.Hunks = append(fp.Hunks, factsheet.HunkProvenance{
				Path: fp.Path, OldBlobOID: fp.OldBlobOID, NewBlobOID: fp.NewBlobOID,
				HunkHeader: strings.TrimSpace(h.HunkHeader), HunkFingerprint: strings.TrimSpace(h.HunkFingerprint),
				Label: fp.Label, Epistemic: fp.Epistemic, Reason: fp.Reason, RunID: fp.RunID,
			})
		}
	}
}

func findPreviousDecisionBlobs(history []ProjectedReviewRecord, currentRequestID int64, partKey, repoKey string) (*int64, map[string]string) {
	if partKey == "" {
		return nil, nil
	}
	var fallback *ProjectedReviewRecord
	for i := range history {
		h := &history[i]
		if h.ID >= currentRequestID || !strings.EqualFold(strings.TrimSpace(h.Key), partKey) ||
			h.GitSnapshot == nil || len(h.GitSnapshot.FileBlobs) == 0 {
			continue
		}
		if snapRepo := strings.TrimSpace(h.GitSnapshot.Repo); repoKey != "" && snapRepo != "" && snapRepo != repoKey {
			continue
		}
		if strings.TrimSpace(h.Decision) != "" {
			id := h.ID
			return &id, h.GitSnapshot.FileBlobs
		}
		if fallback == nil {
			fallback = h
		}
	}
	if fallback != nil {
		id := fallback.ID
		return &id, fallback.GitSnapshot.FileBlobs
	}
	return nil, nil
}

func loadAcceptedHumanDirectEdits(ctx context.Context, q *dbgen.Queries, requestID int64) ([]factsheet.HumanDirectEditInput, error) {
	if requestID <= 0 {
		return nil, nil
	}
	rows, err := q.IdentityListRecentSecurityAuditLog(ctx, provenanceAuditScanLimit)
	if err != nil {
		return nil, err
	}
	targetID := strconv.FormatInt(requestID, 10)
	var out []factsheet.HumanDirectEditInput
	for _, row := range rows {
		if row.Action != transaction.UnobservedDiffAuditAction || row.TargetType != transaction.UnobservedDiffAuditTarget ||
			row.TargetID != targetID || row.Outcome != transaction.UnobservedDiffAuditOutcome {
			continue
		}
		var detail transaction.UnobservedDiffAuditDetail
		if json.Unmarshal(row.DetailJson, &detail) != nil {
			continue
		}
		for _, p := range detail.AcceptedPaths {
			if norm := normalizeAPIProvenancePath(p); norm != "" {
				// Intentionally omit actor_id to avoid leaking operator identity in provenance output.
				out = append(out, factsheet.HumanDirectEditInput{Path: norm, NewBlobOID: detail.AcceptedBlobs[norm]})
			}
		}
	}
	return out, nil
}

func applyProvenanceTelemetry(in *factsheet.ProvenanceInput, rows []dbgen.ZoneListTelemetryRow) {
	if in == nil || len(rows) == 0 {
		return
	}
	sawFull, degraded := false, false
	trace := &factsheet.ProcessTrace{}
	for _, row := range rows {
		if row.TelemetryStatus == "interrupted" || row.TelemetryStatus == "pre_launch_failed" {
			degraded = true
		}
		if len(row.Ledger) == 0 || string(row.Ledger) == "null" {
			continue
		}
		var rawFields map[string]json.RawMessage
		var payload provenanceTelemetryPayload
		if json.Unmarshal(row.Ledger, &rawFields) != nil || len(rawFields) == 0 || json.Unmarshal(row.Ledger, &payload) != nil {
			continue
		}
		if cov := resolveProvenanceTelemetryCoverage(payload); cov == factsheet.CoverageFull {
			if hasProvenancePathObservation(rawFields, payload) {
				sawFull = true
			} else {
				degraded = true
			}
		} else if cov != "" {
			degraded = true
		}
		mergeProvenanceTelemetryPayload(in, trace, payload)
	}
	in.Coverage = factsheet.CoverageUnknown
	if degraded {
		in.Coverage = factsheet.CoveragePartial
	} else if sawFull {
		in.Coverage = factsheet.CoverageFull
	}
	trace.Coverage = in.Coverage
	if len(trace.ReadFiles) > 0 || len(trace.BlindEditFiles) > 0 || len(trace.TurningPoints) > 0 {
		in.Trace = trace
	}
}

func resolveProvenanceTelemetryCoverage(p provenanceTelemetryPayload) string {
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
		if norm := strings.ToLower(strings.TrimSpace(raw)); norm != "" {
			return norm
		}
	}
	return ""
}

func hasProvenancePathObservation(rawFields map[string]json.RawMessage, p provenanceTelemetryPayload) bool {
	for _, key := range []string{"written_files", "write_blob_snapshots", "blind_edit_files", "episode_trace", "episode_retrospective"} {
		if _, ok := rawFields[key]; ok {
			return true
		}
	}
	if p.Episode != nil && (len(p.Episode.WrittenFiles) > 0 || len(p.Episode.BlindEditFiles) > 0) {
		return true
	}
	return p.FilesWritten == 0 && p.WriteOps == 0
}

func mergeProvenanceTelemetryPayload(in *factsheet.ProvenanceInput, trace *factsheet.ProcessTrace, p provenanceTelemetryPayload) {
	in.ReadFiles = append(in.ReadFiles, p.ReadFiles...)
	in.WrittenFiles = append(in.WrittenFiles, p.WrittenFiles...)
	in.BlindEditFiles = append(in.BlindEditFiles, p.BlindEditFiles...)
	in.WriteBlobSnapshots = append(in.WriteBlobSnapshots, p.WriteBlobSnapshots...)
	for _, he := range p.HumanDirectEdits {
		in.HumanDirectEdits = append(in.HumanDirectEdits, factsheet.HumanDirectEditInput{Path: he.Path, NewBlobOID: he.NewBlobOID})
	}
	if p.EpisodeTrace != nil {
		trace.ReadFiles = append(trace.ReadFiles, p.EpisodeTrace.ReadFiles...)
		trace.BlindEditFiles = append(trace.BlindEditFiles, p.EpisodeTrace.BlindEditFiles...)
		trace.TurningPoints = append(trace.TurningPoints, p.EpisodeTrace.TurningPoints...)
	}
	if p.EpisodeRetrospective != nil {
		for _, tp := range p.EpisodeRetrospective.TurningPoints {
			if strings.EqualFold(strings.TrimSpace(tp.Kind), "blind_edit") && len(tp.Paths) > 0 {
				in.BlindEditFiles = append(in.BlindEditFiles, tp.Paths...)
				trace.TurningPoints = append(trace.TurningPoints, factsheet.TraceTurningPoint{ID: tp.ID, Kind: tp.Kind, Paths: tp.Paths})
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

func selectTaskReviewForProvenance(history []ProjectedReviewRecord, partFilter string, requestID int64) (ProjectedReviewRecord, bool) {
	for _, h := range history {
		key := strings.TrimSpace(h.Key)
		if requestID > 0 {
			if h.ID != requestID {
				continue
			}
			return h, partFilter == "" || strings.EqualFold(key, partFilter)
		}
		if key != "" && (partFilter == "" || strings.EqualFold(key, partFilter)) {
			return h, true
		}
	}
	return ProjectedReviewRecord{}, false
}

func parseProvenanceTaskRef(raw string, isTaskKey func(string) bool) (string, int32, bool) {
	ref := strings.TrimSpace(raw)
	if ref == "" {
		return "", 0, false
	}
	if deskkit.IsUUID(ref) {
		return ref, 0, true
	}
	numStr := ref
	if upper := strings.ToUpper(ref); isTaskKey != nil && isTaskKey(upper) {
		_, numStr, _ = strings.Cut(upper, "-")
	} else if strings.ContainsRune(ref, '-') {
		return "", 0, false
	}
	n, err := strconv.ParseInt(numStr, 10, 32)
	if err != nil || n <= 0 || n > math.MaxInt32 {
		return "", 0, false
	}
	return "", int32(n), true
}

func formatProvenanceTaskKey(taskNum int32) string {
	if taskNum <= 0 {
		return ""
	}
	return fmt.Sprintf("VRN-%d", taskNum)
}

func normalizeAPIProvenancePath(raw string) string {
	p := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/")), "./"), "/")
	if p == "" || p == "." {
		return ""
	}
	if cleaned := path.Clean(p); cleaned != "." && cleaned != ".." && !strings.HasPrefix(cleaned, "../") {
		return cleaned
	}
	return ""
}
