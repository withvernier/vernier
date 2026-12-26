package runtime

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
	"vernier/internal/security"
)

const defaultSnapshotListLimit, maxSnapshotListLimit, snapshotGitTimeout = 200, 1000, 15 * time.Second

var (
	validSnapshotOrigins  = []string{"agent_observed", "blind_edit", "human_direct", "unobserved_diff", "not_observed"}
	validSnapshotTriggers = []string{"test_run", "eval_check", "hold_enter", "hold_release", "operator_request", "pre_submit"}
	validSnapshotActors   = []string{"agent", "worker", "operator", "system"}
)

// SnapshotService orchestrates Level-1 write-blob snapshots, Level-2 live tree checkpoints,
// DB-only listing, and bounded tree..tree diffs for work runs.
type SnapshotService struct {
	DB         *pgxpool.Pool
	Backend    gitcheck.SnapshotBackend
	RepoLookup func(repoKey, targetBranch string) (gitcheck.Repository, bool)
}

type WriteBlobSnapshotRecord = dbgen.RunWriteBlobSnapshot

type RecordWriteBlobSnapshotRequest struct {
	Seq         int64  `json:"seq,omitempty"`
	ToolCallID  string `json:"tool_call_id,omitempty"`
	FilePath    string `json:"file_path"`
	PrevBlobOID string `json:"prev_blob_oid,omitempty"`
	NewBlobOID  string `json:"new_blob_oid,omitempty"`
	OriginKind  string `json:"origin_kind,omitempty"`
	Deleted     bool   `json:"deleted,omitempty"`
}

type CaptureLiveSnapshotRequest struct {
	Seq           int64             `json:"seq,omitempty"`
	BaseSHA       string            `json:"base_sha,omitempty"`
	ParentTreeSHA string            `json:"parent_tree_sha,omitempty"`
	TreeSHA       string            `json:"tree_sha,omitempty"`
	FileBlobs     map[string]string `json:"file_blobs,omitempty"`
	TriggerKind   string            `json:"trigger_kind,omitempty"`
	OriginKind    string            `json:"origin_kind,omitempty"`
	ActorKind     string            `json:"actor_kind,omitempty"`
}

type LiveSnapshotRecord struct {
	ID            int64             `json:"id"`
	RunID         int64             `json:"run_id"`
	TaskID        string            `json:"task_id"`
	Part          string            `json:"part"`
	Repo          string            `json:"repo"`
	Seq           int64             `json:"seq"`
	BaseSHA       string            `json:"base_sha,omitempty"`
	ParentTreeSHA string            `json:"parent_tree_sha,omitempty"`
	TreeSHA       string            `json:"tree_sha"`
	FileBlobs     map[string]string `json:"file_blobs"`
	TriggerKind   string            `json:"trigger_kind"`
	OriginKind    string            `json:"origin_kind"`
	ActorKind     string            `json:"actor_kind"`
	Ref           string            `json:"ref,omitempty"`
	RefOID        string            `json:"ref_oid,omitempty"`
	CreatedAt     time.Time         `json:"created_at"`
}

type ListRunSnapshotsFilter struct {
	AfterSeq     int64  `query:"after_seq" required:"false" minimum:"0"`
	BlobAfterSeq int64  `query:"blob_after_seq" required:"false" minimum:"0"`
	TriggerKind  string `query:"trigger_kind" required:"false"`
	FilePath     string `query:"file_path" required:"false"`
	Limit        int32  `query:"limit" required:"false" minimum:"0"`
}

type RunSnapshotsResponse struct {
	RunID              int64                     `json:"run_id"`
	TaskID             string                    `json:"task_id"`
	Part               string                    `json:"part"`
	Repo               string                    `json:"repo"`
	BaseSHA            string                    `json:"base_sha,omitempty"`
	LiveRef            string                    `json:"live_ref"`
	Active             bool                      `json:"active"`
	LiveCount          int64                     `json:"live_count"`
	BlobCount          int64                     `json:"blob_count"`
	LiveSnapshots      []LiveSnapshotRecord      `json:"live_snapshots"`
	WriteBlobSnapshots []WriteBlobSnapshotRecord `json:"write_blob_snapshots"`
}

type DiffRunSnapshotsRequest struct {
	FromSeq  int64  `query:"from_seq" required:"false" minimum:"0"`
	ToSeq    int64  `query:"to_seq" required:"false" minimum:"0"`
	FromID   int64  `query:"from_id" required:"false" minimum:"0"`
	ToID     int64  `query:"to_id" required:"false" minimum:"0"`
	FromTree string `query:"from_tree" required:"false"`
	ToTree   string `query:"to_tree" required:"false"`
}

type RunSnapshotDiffResponse struct {
	RunID     int64                `json:"run_id"`
	Repo      string               `json:"repo"`
	BaseTree  string               `json:"base_tree"`
	HeadTree  string               `json:"head_tree"`
	FromSeq   int64                `json:"from_seq,omitempty"`
	ToSeq     int64                `json:"to_seq,omitempty"`
	FromID    int64                `json:"from_id,omitempty"`
	ToID      int64                `json:"to_id,omitempty"`
	Files     []gitcheck.PatchFile `json:"files"`
	Truncated bool                 `json:"truncated,omitempty"`
}

type runSnapshotsListInput struct {
	ID int64 `path:"id" minimum:"1"`
	ListRunSnapshotsFilter
}
type runBodyInput[T any] struct {
	ID   int64 `path:"id" minimum:"1"`
	Body T     `body:""`
}
type runSnapshotsDiffInput struct {
	ID int64 `path:"id" minimum:"1"`
	DiffRunSnapshotsRequest
}

func registerSnapRoute[In, Out any](api huma.API, op huma.Operation, fn func(context.Context, *In) (Out, error)) {
	huma.Register(api, op, func(ctx context.Context, in *In) (*struct{ Body Out }, error) {
		resp, err := fn(ctx, in)
		return &struct{ Body Out }{Body: resp}, deskkit.MapAPIError(err)
	})
}

// RegisterSnapshotsAPI mounts two-tier sub-commit snapshot HTTP routes on api.
func RegisterSnapshotsAPI(api huma.API, service *SnapshotService) {
	rErr := []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError}
	wErr := []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusInternalServerError}
	registerSnapRoute(api, huma.Operation{OperationID: "list-run-snapshots", Method: http.MethodGet, Path: "/api/runs/{id}/snapshots", Tags: []string{"Work"}, Summary: "Read Level-1 write-blob and Level-2 live snapshots for a work_run (DB-only)", Errors: rErr}, func(ctx context.Context, in *runSnapshotsListInput) (RunSnapshotsResponse, error) {
		return service.ListRunSnapshots(ctx, in.ID, in.ListRunSnapshotsFilter)
	})
	registerSnapRoute(api, huma.Operation{OperationID: "create-run-live-snapshot", Method: http.MethodPost, Path: "/api/runs/{id}/snapshots", Tags: []string{"Work"}, Summary: "Capture or record a Level-2 WorktreeTreeSHA checkpoint in refs/vernier/live/<run_id>", MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: wErr}, func(ctx context.Context, in *runBodyInput[CaptureLiveSnapshotRequest]) (LiveSnapshotRecord, error) {
		return service.CaptureLiveSnapshot(ctx, in.ID, in.Body, deskkit.PrincipalFromContext(ctx))
	})
	registerSnapRoute(api, huma.Operation{OperationID: "create-run-write-blob-snapshot", Method: http.MethodPost, Path: "/api/runs/{id}/snapshots/blobs", Tags: []string{"Work"}, Summary: "Record a Level-1 O(1) per-file write blob snapshot for an active work_run", MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: wErr}, func(ctx context.Context, in *runBodyInput[RecordWriteBlobSnapshotRequest]) (WriteBlobSnapshotRecord, error) {
		return service.RecordWriteBlob(ctx, in.ID, in.Body, deskkit.PrincipalFromContext(ctx))
	})
	registerSnapRoute(api, huma.Operation{OperationID: "diff-run-snapshots", Method: http.MethodGet, Path: "/api/runs/{id}/snapshots/diff", Tags: []string{"Work"}, Summary: "Compute bounded tree..tree unified diff between two live checkpoints", Errors: rErr}, func(ctx context.Context, in *runSnapshotsDiffInput) (RunSnapshotDiffResponse, error) {
		return service.DiffRunSnapshots(ctx, in.ID, in.DiffRunSnapshotsRequest)
	})
}

func (s *SnapshotService) backend() gitcheck.SnapshotBackend {
	if s != nil && s.Backend != nil {
		return s.Backend
	}
	return gitcheck.DefaultSnapshotBackend
}

// RecordWriteBlob appends one Level-1 O(1) write-blob snapshot row for an active run.
func (s *SnapshotService) RecordWriteBlob(ctx context.Context, runID int64, req RecordWriteBlobSnapshotRequest, p deskkit.Principal) (row WriteBlobSnapshotRecord, err error) {
	if err = s.requireDB(runID, req.Seq); err != nil {
		return
	}
	filePath, err := normalizeSnapshotFilePath(req.FilePath)
	if err != nil {
		return row, deskkit.BadRequest(err.Error())
	}
	toolCallID := strings.TrimSpace(req.ToolCallID)
	var prevOID, newOID, originKind string
	if err = checkSnapshotFieldsNoSecrets(ctx, filePath, toolCallID); err == nil {
		prevOID, err = normalizeOptionalSnapshotOID(req.PrevBlobOID, "prev_blob_oid")
	}
	if err == nil {
		newOID, err = normalizeOptionalSnapshotOID(req.NewBlobOID, "new_blob_oid")
	}
	if err == nil && req.Deleted && newOID != "" {
		err = deskkit.BadRequest("При deleted=true поле new_blob_oid должно быть пустым.")
	}
	if err == nil {
		originKind, err = normalizeOriginKind(req.OriginKind, p)
	}
	if err != nil {
		return
	}
	if prevOID == "" && newOID == "" && !req.Deleted {
		if err = s.withActiveRepoGit(ctx, runID, "Укажите new_blob_oid или prev_blob_oid.", func(gitCtx context.Context, meta dbgen.RunSnapshotGetRunMetaRow) error {
			var hErr error
			if newOID, hErr = s.backend().HashFileBlob(gitCtx, meta.Root, filePath); hErr != nil {
				return deskkit.BadRequest(hErr.Error(), hErr)
			}
			return nil
		}); err != nil {
			return
		}
	}
	err = s.withLockedActiveRun(ctx, runID, func(q *dbgen.Queries, meta dbgen.RunSnapshotLockRunRow) error {
		if prevOID == "" && newOID == "" {
			if prevRow, pErr := q.RunWriteBlobSnapshotGetLatestByFile(ctx, dbgen.RunWriteBlobSnapshotGetLatestByFileParams{RunID: runID, FilePath: filePath}); errors.Is(pErr, pgx.ErrNoRows) || (pErr == nil && prevRow.NewBlobOid == "") {
				return deskkit.BadRequest("Для фиксации удаления файла укажите prev_blob_oid или дождитесь предыдущего снимка.")
			} else if pErr != nil {
				return pErr
			}
		}
		var iErr error
		row, iErr = q.RunWriteBlobSnapshotInsert(ctx, dbgen.RunWriteBlobSnapshotInsertParams{
			RunID: runID, TaskID: meta.TaskID, Part: meta.Part, Repo: meta.Repo, Seq: req.Seq,
			ToolCallID: toolCallID, FilePath: filePath, PrevBlobOid: prevOID, NewBlobOid: newOID, OriginKind: originKind,
		})
		return mapSnapshotPGError(iErr)
	})
	return row, err
}

// CaptureLiveSnapshot captures a Level-2 WorktreeTreeSHA checkpoint (or records a pre-captured
// C1 checkpoint) and persists an immutable run_live_snapshot row.
func (s *SnapshotService) CaptureLiveSnapshot(ctx context.Context, runID int64, req CaptureLiveSnapshotRequest, p deskkit.Principal) (rec LiveSnapshotRecord, err error) {
	if err = s.requireDB(runID, req.Seq); err != nil {
		return
	}
	triggerKind, originKind, actorKind, err := normalizeLiveSnapshotMeta(req, p)
	if err != nil {
		return
	}
	treeSHA, baseSHA, parentTreeSHA, fileBlobs, err := validateLiveSnapshotPayloads(ctx, req)
	if err != nil {
		return
	}
	var ref, refOID string
	if treeSHA == "" {
		if err = s.withActiveRepoGit(ctx, runID, "Укажите tree_sha для удалённого чекпоинта.", func(gitCtx context.Context, meta dbgen.RunSnapshotGetRunMetaRow) error {
			cp, cErr := s.backend().CaptureLiveCheckpoint(gitCtx, meta.Root, runID)
			if cErr != nil {
				return deskkit.BadRequest(cErr.Error(), cErr)
			}
			treeSHA, ref, refOID = cp.TreeSHA, cp.Ref, cp.RefOID
			baseSHA, parentTreeSHA = cmp.Or(baseSHA, cp.BaseSHA, meta.BaseSha), cmp.Or(parentTreeSHA, cp.ParentTreeSHA)
			if len(fileBlobs) == 0 && len(cp.FileBlobs) > 0 {
				fileBlobs = cp.FileBlobs
			}
			return nil
		}); err != nil {
			return
		}
	}
	rawBlobs, err := json.Marshal(fileBlobs)
	if err != nil {
		return
	}
	var row dbgen.RunLiveSnapshot
	if err = s.withLockedActiveRun(ctx, runID, func(q *dbgen.Queries, meta dbgen.RunSnapshotLockRunRow) error {
		var iErr error
		row, iErr = q.RunLiveSnapshotInsert(ctx, dbgen.RunLiveSnapshotInsertParams{
			RunID: runID, TaskID: meta.TaskID, Part: meta.Part, Repo: meta.Repo, Seq: req.Seq,
			BaseSha: cmp.Or(baseSHA, meta.BaseSha), ParentTreeSha: parentTreeSHA, TreeSha: treeSHA,
			FileBlobs: rawBlobs, TriggerKind: triggerKind, OriginKind: originKind, ActorKind: actorKind,
		})
		return mapSnapshotPGError(iErr)
	}); err != nil {
		return
	}
	if ref == "" {
		ref, _ = gitcheck.LiveSnapshotRef(runID)
	}
	return liveRecordFromRow(row, ref, refOID), nil
}

// ListRunSnapshots reads Level-1 and Level-2 snapshots purely from PostgreSQL without Git subprocesses.
func (s *SnapshotService) ListRunSnapshots(ctx context.Context, runID int64, filter ListRunSnapshotsFilter) (resp RunSnapshotsResponse, err error) {
	if err = s.requireDB(runID, 0); err != nil {
		return
	}
	triggerKind, filePath := strings.TrimSpace(filter.TriggerKind), strings.TrimSpace(filter.FilePath)
	if filter.AfterSeq < 0 || filter.BlobAfterSeq < 0 || filter.Limit < 0 || (triggerKind != "" && !slices.Contains(validSnapshotTriggers, triggerKind)) {
		return resp, deskkit.BadRequest("Некорректные параметры выборки снимков.")
	}
	if filePath != "" {
		if filePath, err = normalizeSnapshotFilePath(filePath); err != nil {
			return resp, deskkit.BadRequest(err.Error())
		}
	}
	meta, err := s.loadRunMeta(ctx, runID, false)
	if err != nil {
		return
	}
	limit, q := cmp.Or(min(filter.Limit, maxSnapshotListLimit), int32(defaultSnapshotListLimit)), dbgen.New(s.DB)
	lives, err := q.RunLiveSnapshotListByRun(ctx, dbgen.RunLiveSnapshotListByRunParams{RunID: runID, AfterSeq: filter.AfterSeq, TriggerKind: triggerKind, LimitRows: limit})
	var blobs []dbgen.RunWriteBlobSnapshot
	var liveCnt, blobCnt int64
	if err == nil {
		blobs, err = q.RunWriteBlobSnapshotListByRun(ctx, dbgen.RunWriteBlobSnapshotListByRunParams{RunID: runID, AfterSeq: filter.BlobAfterSeq, FilePath: filePath, LimitRows: limit})
	}
	if err == nil {
		liveCnt, err = q.RunLiveSnapshotCountByRun(ctx, runID)
	}
	if err == nil {
		blobCnt, err = q.RunWriteBlobSnapshotCountByRun(ctx, runID)
	}
	if err != nil {
		return
	}
	liveRef, _ := gitcheck.LiveSnapshotRef(runID)
	outLives := make([]LiveSnapshotRecord, len(lives))
	for i, r := range lives {
		outLives[i] = liveRecordFromRow(r, liveRef, "")
	}
	return RunSnapshotsResponse{
		RunID: meta.ID, TaskID: meta.TaskID, Part: meta.Part, Repo: meta.Repo, BaseSHA: meta.BaseSha,
		LiveRef: liveRef, Active: meta.EndedAt == nil, LiveCount: liveCnt, BlobCount: blobCnt,
		LiveSnapshots: outLives, WriteBlobSnapshots: blobs,
	}, nil
}

// DiffRunSnapshots computes a bounded, secret-redacted tree..tree diff between two checkpoints of runID.
func (s *SnapshotService) DiffRunSnapshots(ctx context.Context, runID int64, req DiffRunSnapshotsRequest) (resp RunSnapshotDiffResponse, err error) {
	if err = s.requireDB(runID, 0); err != nil {
		return
	}
	meta, err := s.loadRunMeta(ctx, runID, false)
	if err != nil {
		return
	}
	q := dbgen.New(s.DB)
	var allowedTrees map[string]bool
	toRef, toSnap, err := resolveCheckpointSelector(ctx, q, meta, req.ToSeq, req.ToID, req.ToTree, "to", true, &allowedTrees)
	if err != nil {
		return
	}
	fromRef, _, err := resolveCheckpointSelector(ctx, q, meta, req.FromSeq, req.FromID, req.FromTree, "from", false, &allowedTrees)
	if err != nil {
		return
	}
	if fromRef.tree == "" && toSnap != nil {
		fromRef.tree = cmp.Or(toSnap.ParentTreeSha, toSnap.BaseSha)
	}
	if fromRef.tree = cmp.Or(fromRef.tree, meta.BaseSha); fromRef.tree == "" {
		return resp, deskkit.BadRequest("Не удалось определить базовое дерево для diff.")
	}
	repoDir := strings.TrimSpace(meta.Root)
	if s.RepoLookup != nil && meta.Repo != "" {
		if r, ok := s.RepoLookup(meta.Repo, meta.TargetBranch); ok && strings.TrimSpace(r.Path) != "" {
			repoDir = strings.TrimSpace(r.Path)
		}
	}
	if repoDir == "" {
		return resp, deskkit.NotFound("Git-репозиторий запуска недоступен на сервере.")
	}
	gitCtx, cancel := context.WithTimeout(ctx, snapshotGitTimeout)
	defer cancel()
	diff, err := s.backend().DiffTrees(gitCtx, repoDir, fromRef.tree, toRef.tree, 0, 0)
	if err != nil {
		return resp, deskkit.NotFound(err.Error(), err)
	}
	files := slices.Clone(diff.Files)
	for i := range files {
		if redacted, _, rerr := security.Redact(ctx, files[i].Patch); files[i].Patch != "" && rerr == nil {
			files[i].Patch = redacted
		}
	}
	return RunSnapshotDiffResponse{
		RunID: runID, Repo: meta.Repo, BaseTree: diff.Base, HeadTree: diff.Head,
		FromSeq: fromRef.seq, ToSeq: toRef.seq, FromID: fromRef.id, ToID: toRef.id, Files: files, Truncated: diff.Truncated,
	}, nil
}

type resolvedCheckpoint struct {
	tree    string
	seq, id int64
}

func resolveCheckpointSelector(ctx context.Context, q *dbgen.Queries, meta dbgen.RunSnapshotGetRunMetaRow, seq, id int64, tree, prefix string, defaultLatest bool, allowedCache *map[string]bool) (cp resolvedCheckpoint, snap *dbgen.RunLiveSnapshot, err error) {
	trimmedTree := strings.TrimSpace(tree)
	if (seq > 0 && (id > 0 || trimmedTree != "")) || (id > 0 && trimmedTree != "") {
		return cp, nil, deskkit.BadRequest(fmt.Sprintf("Укажите не более одного параметра: %s_seq, %s_id или %s_tree.", prefix, prefix, prefix))
	}
	var row dbgen.RunLiveSnapshot
	switch {
	case id > 0:
		if row, err = q.RunLiveSnapshotGetByID(ctx, id); errors.Is(err, pgx.ErrNoRows) || (err == nil && row.RunID != meta.ID) {
			return cp, nil, deskkit.NotFound("Чекпоинт не найден для этого запуска.")
		}
	case seq > 0:
		if row, err = q.RunLiveSnapshotGetByRunSeq(ctx, dbgen.RunLiveSnapshotGetByRunSeqParams{RunID: meta.ID, Seq: seq}); errors.Is(err, pgx.ErrNoRows) {
			return cp, nil, deskkit.NotFound("Чекпоинт не найден для этого запуска.")
		}
	case trimmedTree != "":
		oid, oErr := normalizeOptionalSnapshotOID(trimmedTree, prefix+"_tree")
		if oErr != nil {
			return cp, nil, oErr
		}
		if *allowedCache == nil {
			rows, lErr := q.RunLiveSnapshotListByRun(ctx, dbgen.RunLiveSnapshotListByRunParams{RunID: meta.ID, LimitRows: maxSnapshotListLimit})
			if lErr != nil {
				return cp, nil, lErr
			}
			m := map[string]bool{meta.BaseSha: meta.BaseSha != ""}
			for _, r := range rows {
				m[r.TreeSha], m[r.ParentTreeSha], m[r.BaseSha] = r.TreeSha != "", r.ParentTreeSha != "", r.BaseSha != ""
			}
			*allowedCache = m
		}
		if !(*allowedCache)[oid] {
			return cp, nil, deskkit.NotFound("Указанный tree_sha не принадлежит снимкам этого запуска.")
		}
		return resolvedCheckpoint{tree: oid}, nil, nil
	case defaultLatest:
		if row, err = q.RunLiveSnapshotGetLatestByRun(ctx, meta.ID); errors.Is(err, pgx.ErrNoRows) {
			return cp, nil, deskkit.NotFound("Для запуска ещё нет чекпойнтных снимков.")
		}
	default:
		return cp, nil, nil
	}
	if err != nil {
		return cp, nil, err
	}
	return resolvedCheckpoint{tree: row.TreeSha, seq: row.Seq, id: row.ID}, &row, nil
}

func (s *SnapshotService) withActiveRepoGit(ctx context.Context, runID int64, emptyRootMsg string, fn func(context.Context, dbgen.RunSnapshotGetRunMetaRow) error) error {
	meta, err := s.loadRunMeta(ctx, runID, true)
	if err != nil {
		return err
	}
	if strings.TrimSpace(meta.Root) == "" {
		return deskkit.BadRequest(emptyRootMsg)
	}
	gitCtx, cancel := context.WithTimeout(ctx, snapshotGitTimeout)
	defer cancel()
	return fn(gitCtx, meta)
}

func (s *SnapshotService) requireDB(runID, seq int64) error {
	if s == nil || s.DB == nil {
		return deskkit.ServiceUnavailable("База данных недоступна.")
	}
	if runID <= 0 || seq < 0 {
		return deskkit.BadRequest("Некорректные параметры запуска или seq.")
	}
	return nil
}

func mapRunMetaErr(err error, endedAt *time.Time, requireActive bool) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return deskkit.NotFound("Запуск не найден.")
	}
	if err == nil && requireActive && endedAt != nil {
		return deskkit.Conflict("Запуск уже завершён; запись новых снимков запрещена.")
	}
	return err
}

func (s *SnapshotService) loadRunMeta(ctx context.Context, runID int64, requireActive bool) (dbgen.RunSnapshotGetRunMetaRow, error) {
	meta, err := dbgen.New(s.DB).RunSnapshotGetRunMeta(ctx, runID)
	return meta, mapRunMetaErr(err, meta.EndedAt, requireActive)
}
func (s *SnapshotService) withLockedActiveRun(ctx context.Context, runID int64, fn func(*dbgen.Queries, dbgen.RunSnapshotLockRunRow) error) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		meta, err := q.RunSnapshotLockRun(ctx, runID)
		if err = mapRunMetaErr(err, meta.EndedAt, true); err != nil {
			return err
		}
		return fn(q, meta)
	})
}
func normalizeSnapshotFilePath(raw string) (string, error) {
	trimmed, clean := strings.TrimSpace(raw), path.Clean(strings.TrimSpace(raw))
	if trimmed == "" || strings.ContainsAny(trimmed, "\\\x00\r\n") || strings.HasPrefix(trimmed, "/") ||
		clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || clean == ".git" || strings.HasPrefix(clean, ".git/") {
		return "", errors.New("недопустимый путь файла file_path")
	}
	return clean, nil
}
func normalizeOptionalSnapshotOID(raw, field string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return "", nil
	}
	if _, err := hex.DecodeString(trimmed); err != nil || (len(trimmed) != 40 && len(trimmed) != 64) {
		return "", deskkit.BadRequest(fmt.Sprintf("некорректный Git OID в поле %s", field))
	}
	return trimmed, nil
}

func checkSnapshotFieldsNoSecrets(ctx context.Context, fields ...string) error {
	for _, f := range fields {
		if strings.TrimSpace(f) == "" {
			continue
		}
		if has, findings, err := security.HasSecrets(ctx, f); err != nil {
			return deskkit.Internal("Не удалось проверить данные снимка на утечку секретов.", err)
		} else if has {
			return deskkit.BadRequest(fmt.Sprintf("Запрещено передавать секреты в параметрах снимка (%s).", security.FormatRuleIDs(findings)))
		}
	}
	return nil
}

func normalizeOriginKind(raw string, p deskkit.Principal) (string, error) {
	v := cmp.Or(strings.TrimSpace(raw), "agent_observed")
	if !slices.Contains(validSnapshotOrigins, v) {
		return "", deskkit.BadRequest("Недопустимый origin_kind.")
	}
	if p.IsAgent() && v == "human_direct" {
		return "", deskkit.Forbidden("Агент не может указывать origin_kind=human_direct.")
	}
	return v, nil
}

func normalizeLiveSnapshotMeta(req CaptureLiveSnapshotRequest, p deskkit.Principal) (triggerKind, originKind, actorKind string, err error) {
	triggerKind = strings.TrimSpace(req.TriggerKind)
	if triggerKind == "" && p.IsOperator() {
		triggerKind = "operator_request"
	}
	if !slices.Contains(validSnapshotTriggers, triggerKind) {
		return "", "", "", deskkit.BadRequest("Укажите корректный trigger_kind.")
	}
	if p.IsAgent() && slices.Contains([]string{"operator_request", "hold_enter", "hold_release"}, triggerKind) {
		return "", "", "", deskkit.Forbidden("Агент не может использовать операторский trigger_kind.")
	}
	if originKind, err = normalizeOriginKind(req.OriginKind, p); err != nil {
		return
	}
	actorKind = cmp.Or(strings.TrimSpace(req.ActorKind), map[bool]string{true: "operator", false: "agent"}[p.IsOperator()])
	if !slices.Contains(validSnapshotActors, actorKind) {
		return "", "", "", deskkit.BadRequest("Недопустимый actor_kind.")
	}
	if p.IsAgent() && (actorKind == "operator" || actorKind == "system") {
		return "", "", "", deskkit.Forbidden("Агент не может указывать actor_kind=operator или system.")
	}
	return
}

func validateLiveSnapshotPayloads(ctx context.Context, req CaptureLiveSnapshotRequest) (treeSHA, baseSHA, parentTreeSHA string, fileBlobs map[string]string, err error) {
	for _, f := range []struct {
		raw, name string
		dst       *string
	}{{req.TreeSHA, "tree_sha", &treeSHA}, {req.BaseSHA, "base_sha", &baseSHA}, {req.ParentTreeSHA, "parent_tree_sha", &parentTreeSHA}} {
		if *f.dst, err = normalizeOptionalSnapshotOID(f.raw, f.name); err != nil {
			return
		}
	}
	fileBlobs = make(map[string]string, len(req.FileBlobs))
	for k, v := range req.FileBlobs {
		clean, pErr := normalizeSnapshotFilePath(k)
		if pErr != nil {
			return "", "", "", nil, deskkit.BadRequest(pErr.Error())
		}
		if err = checkSnapshotFieldsNoSecrets(ctx, clean); err != nil {
			return
		}
		oid, oErr := normalizeOptionalSnapshotOID(v, "file_blobs")
		if oErr != nil || oid == "" {
			return "", "", "", nil, deskkit.BadRequest("Некорректный blob OID в file_blobs.")
		}
		fileBlobs[clean] = oid
	}
	return
}

func mapSnapshotPGError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if mapped, ok := map[string]error{
			"23505": deskkit.Conflict("Снимок с таким seq уже зафиксирован для этого запуска."),
			"23514": deskkit.BadRequest("Некорректные данные sub-commit снимка."),
			"23503": deskkit.NotFound("Связанный запуск не найден."),
		}[pgErr.Code]; ok {
			return mapped
		}
	}
	return err
}

func liveRecordFromRow(r dbgen.RunLiveSnapshot, ref, refOID string) LiveSnapshotRecord {
	blobs := map[string]string{}
	_ = json.Unmarshal(r.FileBlobs, &blobs)
	return LiveSnapshotRecord{
		ID: r.ID, RunID: r.RunID, TaskID: r.TaskID, Part: r.Part, Repo: r.Repo, Seq: r.Seq, BaseSHA: r.BaseSha, ParentTreeSHA: r.ParentTreeSha,
		TreeSHA: r.TreeSha, FileBlobs: blobs, TriggerKind: r.TriggerKind, OriginKind: r.OriginKind, ActorKind: r.ActorKind, Ref: ref, RefOID: refOID, CreatedAt: r.CreatedAt,
	}
}
