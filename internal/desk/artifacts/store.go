package artifacts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

// Service owns the transaction that links each blob to its review scope.
type Service struct {
	DB *pgxpool.Pool
}

type Record struct {
	ID         int64  `json:"id"`
	RequestID  int64  `json:"request_id"`
	RunID      int64  `json:"run_id"`
	TaskKey    string `json:"task_key"`
	PartKey    string `json:"part_key"`
	TreeSHA    string `json:"tree_sha"`
	Kind       string `json:"kind"`
	Provenance string `json:"provenance"`
	Caption    string `json:"caption"`
	GroupKey   string `json:"group_key"`
	Variant    string `json:"variant"`
	MediaType  string `json:"media_type"`
	SizeBytes  int64  `json:"size_bytes"`
	BlobSHA256 string `json:"blob_sha256"`
	ContentURL string `json:"content_url"`
	CreatedAt  string `json:"created_at"`
}

// Persist scrubs both fields before computing the content digest or opening the transaction.
func (s *Service) Persist(ctx context.Context, input Input) (Record, int, string) {
	in, err := input.Scrubbed(ctx)
	if err != nil {
		return Record{}, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage
	}
	sum := sha256.Sum256(in.Data)
	blobSHA := hex.EncodeToString(sum[:])
	var inserted dbgen.ReviewArtifactInsertRow
	var httpStatus int
	var errMsg string

	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		reqID, runID, taskKey, partKey, st, msg, rErr := resolveScope(ctx, q, in)
		if rErr != nil || msg != "" {
			httpStatus, errMsg = st, msg
			return rErr
		}
		if err := q.ReviewArtifactUpsertBlob(ctx, dbgen.ReviewArtifactUpsertBlobParams{
			Sha256: blobSHA, MediaType: in.MediaType, SizeBytes: int64(len(in.Data)), Data: in.Data,
		}); err != nil {
			return err
		}
		row, iErr := q.ReviewArtifactInsert(ctx, dbgen.ReviewArtifactInsertParams{
			RequestID: reqID, RunID: runID, TaskKey: taskKey, PartKey: partKey,
			TreeSha: in.TreeSHA, Kind: in.Kind, Provenance: in.Provenance,
			Caption: in.Caption, GroupKey: in.GroupKey, Variant: in.Variant,
			MediaType: in.MediaType, SizeBytes: int64(len(in.Data)), BlobSha256: blobSHA,
		})
		if iErr != nil {
			return iErr
		}
		inserted = row
		return nil
	})
	if errMsg != "" {
		return Record{}, httpStatus, errMsg
	}
	if err != nil {
		return Record{}, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage
	}
	return recordFromRow(inserted), http.StatusOK, ""
}

func resolveScope(ctx context.Context, q *dbgen.Queries, in Input) (reqID, runID int64, taskKey, partKey string, status int, errMsg string, err error) {
	reqID, runID, taskKey, partKey = in.RequestID, in.RunID, in.TaskKey, in.PartKey
	if runID > 0 {
		meta, mErr := q.ReviewArtifactGetRunMeta(ctx, runID)
		if errors.Is(mErr, pgx.ErrNoRows) {
			return 0, 0, "", "", http.StatusNotFound, "Запуск не найден.", nil
		}
		if mErr != nil {
			return 0, 0, "", "", 0, "", mErr
		}
		if taskKey == "" {
			taskKey = meta.TaskKey
		}
		if partKey == "" {
			partKey = meta.PartKey
		}
		if reqID == 0 && meta.RequestID > 0 {
			reqID = meta.RequestID
		}
	}
	if reqID > 0 {
		meta, mErr := q.ReviewArtifactGetRequestMeta(ctx, reqID)
		if errors.Is(mErr, pgx.ErrNoRows) {
			return 0, 0, "", "", http.StatusNotFound, "Запрос ревью не найден.", nil
		}
		if mErr != nil {
			return 0, 0, "", "", 0, "", mErr
		}
		if taskKey == "" {
			taskKey = meta.TaskKey
		}
		if partKey == "" {
			partKey = meta.PartKey
		}
		cnt, cErr := q.ReviewArtifactCountByRequest(ctx, &reqID)
		if cErr != nil {
			return 0, 0, "", "", 0, "", cErr
		}
		if cnt >= MaxPerScope {
			return 0, 0, "", "", http.StatusTooManyRequests, "Превышен лимит артефактов (12) для запроса ревью.", nil
		}
	} else if runID > 0 {
		cnt, cErr := q.ReviewArtifactCountByRun(ctx, &runID)
		if cErr != nil {
			return 0, 0, "", "", 0, "", cErr
		}
		if cnt >= MaxPerScope {
			return 0, 0, "", "", http.StatusTooManyRequests, "Превышен лимит артефактов (12) для запуска.", nil
		}
	}
	return reqID, runID, taskKey, partKey, http.StatusOK, "", nil
}

func recordFromRow(row dbgen.ReviewArtifactInsertRow) Record {
	return Record{
		ID: row.ID, RequestID: row.RequestID, RunID: row.RunID, TaskKey: row.TaskKey, PartKey: row.PartKey,
		TreeSHA: row.TreeSha, Kind: row.Kind, Provenance: row.Provenance, Caption: row.Caption, GroupKey: row.GroupKey, Variant: row.Variant,
		MediaType: row.MediaType, SizeBytes: row.SizeBytes, BlobSHA256: row.BlobSha256,
		ContentURL: fmt.Sprintf("/api/review-artifacts/%d/content", row.ID),
		CreatedAt:  row.CreatedAt.UTC().Format(time.RFC3339),
	}
}
