package desk

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
)

const (
	ZoneConfirmed = "confirmed"
	ZonePrivate   = "private"
	ZoneDerived   = "derived"

	maxBlobBytes = 100 << 10
)

var validBlobSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)

type blobCreateRequest struct {
	DataBase64     string `json:"data_base64,omitempty"`
	Data           string `json:"data,omitempty"`
	MediaType      string `json:"media_type,omitempty"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
}

type blobCreateResponse struct {
	SHA256       string `json:"sha256"`
	MediaType    string `json:"media_type"`
	SizeBytes    int64  `json:"size_bytes"`
	Deduplicated bool   `json:"deduplicated"`
}

type blobGetResponse struct {
	SHA256     string `json:"sha256"`
	MediaType  string `json:"media_type"`
	SizeBytes  int64  `json:"size_bytes"`
	DataBase64 string `json:"data_base64"`
	CreatedAt  string `json:"created_at"`
}

type contextZoneUpsertRequest struct {
	Zone       string          `json:"zone"`
	EntityType string          `json:"entity_type"`
	EntityKey  string          `json:"entity_key"`
	Title      string          `json:"title,omitempty"`
	Body       string          `json:"body,omitempty"`
	BlobSHA256 string          `json:"blob_sha256,omitempty"`
	Metadata   json.RawMessage `json:"metadata,omitempty"`
}

type contextZoneRecord struct {
	ID         int64           `json:"id"`
	Zone       string          `json:"zone"`
	EntityType string          `json:"entity_type"`
	EntityKey  string          `json:"entity_key"`
	Title      string          `json:"title"`
	Body       string          `json:"body"`
	BlobSHA256 string          `json:"blob_sha256,omitempty"`
	Metadata   json.RawMessage `json:"metadata"`
	UpdatedAt  string          `json:"updated_at"`
}

type contextZonesListResponse struct {
	Zone    string              `json:"zone,omitempty"`
	Records []contextZoneRecord `json:"records"`
}

type telemetryCreateRequest struct {
	RunID      int64   `json:"run_id,omitempty"`
	TaskID     string  `json:"task_id,omitempty"`
	Part       string  `json:"part,omitempty"`
	Model      string  `json:"model,omitempty"`
	TokensIn   int64   `json:"tokens_in,omitempty"`
	TokensOut  int64   `json:"tokens_out,omitempty"`
	DurationMS int64   `json:"duration_ms,omitempty"`
	CostUSD    float64 `json:"cost_usd,omitempty"`
}

type telemetryRecord struct {
	ID         int64   `json:"id"`
	RunID      int64   `json:"run_id"`
	TaskID     string  `json:"task_id"`
	Part       string  `json:"part,omitempty"`
	Model      string  `json:"model,omitempty"`
	TokensIn   int64   `json:"tokens_in"`
	TokensOut  int64   `json:"tokens_out"`
	DurationMS int64   `json:"duration_ms"`
	CostUSD    float64 `json:"cost_usd"`
	CreatedAt  string  `json:"created_at"`
}

type telemetryTotals struct {
	Records    int     `json:"records"`
	TokensIn   int64   `json:"tokens_in"`
	TokensOut  int64   `json:"tokens_out"`
	DurationMS int64   `json:"duration_ms"`
	CostUSD    float64 `json:"cost_usd"`
}

type telemetryListResponse struct {
	Totals  telemetryTotals   `json:"totals"`
	Records []telemetryRecord `json:"records"`
}

type syncSnapshotBlob struct {
	SHA256    string `json:"sha256"`
	MediaType string `json:"media_type"`
	SizeBytes int64  `json:"size_bytes"`
}

type syncSnapshotRecord struct {
	EntityType string          `json:"entity_type"`
	EntityKey  string          `json:"entity_key"`
	Title      string          `json:"title"`
	Body       string          `json:"body"`
	BlobSHA256 string          `json:"blob_sha256,omitempty"`
	Metadata   json.RawMessage `json:"metadata"`
}

type syncSnapshotPayload struct {
	Project string               `json:"project"`
	Zone    string               `json:"zone"`
	Records []syncSnapshotRecord `json:"records"`
	Blobs   []syncSnapshotBlob   `json:"blobs"`
}

type syncSnapshotResponse struct {
	Project        string               `json:"project"`
	Rev            int64                `json:"rev"`
	Zone           string               `json:"zone"`
	SnapshotSHA256 string               `json:"snapshot_sha256"`
	Records        []syncSnapshotRecord `json:"records"`
	Blobs          []syncSnapshotBlob   `json:"blobs"`
}

func isValidContextZone(z string) bool {
	return z == ZoneConfirmed || z == ZonePrivate || z == ZoneDerived
}

func (a *App) putBlob(ctx context.Context, req blobCreateRequest) (blobCreateResponse, error) {
	return a.putBlobForPrincipal(ctx, req, Principal{Role: RoleOperator, ID: "operator:internal"})
}

func (a *App) blobReadableByAgent(ctx context.Context, digest string) (bool, error) {
	// Fail-closed: blob is readable by agent ONLY if referenced by at least one public/non-private
	// confirmed/derived record AND NOT referenced by any private zone or private/untrusted message_provenance.
	q := dbgen.New(a.db)
	if hasRestricted, err := q.ZoneBlobHasRestrictedRef(ctx, digest); err != nil || hasRestricted {
		return false, err
	}
	return q.ZoneBlobHasPublicRef(ctx, digest)
}

func (a *App) putBlobForPrincipal(ctx context.Context, req blobCreateRequest, p Principal) (blobCreateResponse, error) {
	var raw []byte
	switch {
	case req.DataBase64 != "":
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.DataBase64))
		if err != nil {
			return blobCreateResponse{}, problem("Некорректный base64 в data_base64")
		}
		raw = decoded
	case req.Data != "":
		raw = []byte(req.Data)
	default:
		return blobCreateResponse{}, problem("Передайте data_base64 или data")
	}
	if len(raw) > maxBlobBytes {
		return blobCreateResponse{}, problem("Размер объекта превышает допустимый предел")
	}

	mediaType := strings.TrimSpace(req.MediaType)
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}
	if len(mediaType) > 128 {
		return blobCreateResponse{}, problem("Слишком длинный media_type")
	}

	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	if want := strings.ToLower(strings.TrimSpace(req.ExpectedSHA256)); want != "" {
		if !validBlobSHA256.MatchString(want) {
			return blobCreateResponse{}, problem("Некорректный формат expected_sha256")
		}
		if want != digest {
			return blobCreateResponse{}, problem("Контрольная сумма SHA-256 содержимого не совпадает с expected_sha256")
		}
	}

	q := dbgen.New(a.db)
	inserted, err := q.ZoneInsertBlob(ctx, dbgen.ZoneInsertBlobParams{
		Sha256: digest, MediaType: mediaType, SizeBytes: int64(len(raw)), Data: raw,
	})
	if err != nil {
		return blobCreateResponse{}, err
	}
	storedMedia, storedSize, deduplicated := mediaType, int64(len(raw)), false
	if inserted == 0 {
		deduplicated = true
		meta, err := q.ZoneGetBlobMeta(ctx, digest)
		if err != nil {
			return blobCreateResponse{}, err
		}
		storedMedia, storedSize = meta.MediaType, meta.SizeBytes
		if !p.IsOperator() {
			if readable, rErr := a.blobReadableByAgent(ctx, digest); rErr != nil || !readable {
				// Do not leak existence of private/unlinked blobs via deduplication oracle.
				deduplicated, storedMedia, storedSize = false, mediaType, int64(len(raw))
			}
		}
	}
	return blobCreateResponse{
		SHA256: digest, MediaType: storedMedia, SizeBytes: storedSize, Deduplicated: deduplicated,
	}, nil
}

func (a *App) getBlob(ctx context.Context, shaHex string) (blobGetResponse, int, error) {
	return a.getBlobForPrincipal(ctx, shaHex, Principal{Role: RoleOperator, ID: "operator:internal"})
}

func (a *App) getBlobForPrincipal(ctx context.Context, shaHex string, p Principal) (blobGetResponse, int, error) {
	digest := strings.ToLower(strings.TrimSpace(shaHex))
	if !validBlobSHA256.MatchString(digest) {
		return blobGetResponse{}, http.StatusBadRequest, problem("Некорректный SHA-256")
	}
	if !p.IsOperator() {
		if !p.IsAgent() {
			return blobGetResponse{}, http.StatusForbidden, errors.New("доступ к объекту blob запрещён")
		}
		readable, err := a.blobReadableByAgent(ctx, digest)
		if err != nil {
			return blobGetResponse{}, http.StatusInternalServerError, err
		}
		if !readable {
			return blobGetResponse{}, http.StatusForbidden, errors.New("доступ к приватному или непривязанному объекту blob запрещён для агента")
		}
	}
	blob, err := dbgen.New(a.db).ZoneGetBlob(ctx, digest)
	if errors.Is(err, pgx.ErrNoRows) {
		return blobGetResponse{}, http.StatusNotFound, errors.New("объект blob не найден")
	}
	if err != nil {
		return blobGetResponse{}, http.StatusInternalServerError, err
	}
	actual := sha256.Sum256(blob.Data)
	if hex.EncodeToString(actual[:]) != digest {
		return blobGetResponse{}, http.StatusInternalServerError, errors.New("нарушена целостность blob SHA-256")
	}
	return blobGetResponse{
		SHA256:     digest,
		MediaType:  blob.MediaType,
		SizeBytes:  blob.SizeBytes,
		DataBase64: base64.StdEncoding.EncodeToString(blob.Data),
		CreatedAt:  blob.CreatedAt.UTC().Format(time.RFC3339),
	}, http.StatusOK, nil
}

func (a *App) upsertContextZone(ctx context.Context, req contextZoneUpsertRequest) (contextZoneRecord, error) {
	return a.upsertContextZoneForPrincipal(ctx, req, Principal{Role: RoleOperator, ID: "operator:internal"})
}

func (a *App) upsertContextZoneForPrincipal(ctx context.Context, req contextZoneUpsertRequest, p Principal) (contextZoneRecord, error) {
	zone := strings.TrimSpace(req.Zone)
	if !isValidContextZone(zone) {
		return contextZoneRecord{}, problem("Укажите допустимую зону: confirmed, private или derived")
	}
	entityType := strings.TrimSpace(req.EntityType)
	entityKey := strings.TrimSpace(req.EntityKey)
	if entityType == "" || entityKey == "" {
		return contextZoneRecord{}, problem("Укажите entity_type и entity_key")
	}
	title := strings.TrimSpace(req.Title)
	body := strings.TrimSpace(req.Body)
	if zone == ZoneConfirmed {
		if err := checkNoSecrets(ctx, title, body); err != nil {
			return contextZoneRecord{}, err
		}
	}
	q := dbgen.New(a.db)
	blobSHA := strings.ToLower(strings.TrimSpace(req.BlobSHA256))
	var blobParam *string
	if blobSHA != "" {
		if !validBlobSHA256.MatchString(blobSHA) {
			return contextZoneRecord{}, problem("Некорректный blob_sha256")
		}
		if !p.IsOperator() {
			// Enforce ACL and reject linking private, untrusted, or unlinked blobs with a uniform error
			// so POST /api/zones cannot act as an existence oracle or blob-read bypass.
			const uniformDenied = "Указанный blob_sha256 недоступен для привязки агентом"
			readable, err := a.blobReadableByAgent(ctx, blobSHA)
			if err != nil {
				return contextZoneRecord{}, err
			}
			if !readable {
				return contextZoneRecord{}, huma.Error403Forbidden(uniformDenied)
			}
		}
		exists, err := q.ZoneBlobExists(ctx, blobSHA)
		if err != nil {
			return contextZoneRecord{}, err
		}
		if !exists {
			if !p.IsOperator() {
				return contextZoneRecord{}, huma.Error403Forbidden("Указанный blob_sha256 недоступен для привязки агентом")
			}
			return contextZoneRecord{}, problem("Указанный blob_sha256 не найден в desk_blobs")
		}
		blobParam = &blobSHA
	}
	meta := req.Metadata
	if len(meta) == 0 {
		meta = json.RawMessage(`{}`)
	} else if !json.Valid(meta) {
		return contextZoneRecord{}, problem("Поле metadata должно содержать валидный JSON")
	}

	row, err := q.ZoneUpsertContextZone(ctx, dbgen.ZoneUpsertContextZoneParams{
		Zone: zone, EntityType: entityType, EntityKey: entityKey,
		Title: title, Body: body, BlobSha256: blobParam, Column7: meta,
	})
	if err != nil {
		return contextZoneRecord{}, err
	}
	return toContextZoneRecord(dbgen.ZoneListAllRow(row)), nil
}

func toContextZoneRecord(r dbgen.ZoneListAllRow) contextZoneRecord {
	rec := contextZoneRecord{
		ID: r.ID, Zone: r.Zone, EntityType: r.EntityType, EntityKey: r.EntityKey,
		Title: r.Title, Body: r.Body, Metadata: r.Metadata,
		UpdatedAt: r.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if r.BlobSha256 != nil {
		rec.BlobSHA256 = *r.BlobSha256
	}
	return rec
}

func (a *App) listContextZones(ctx context.Context, zoneFilter string, excludePrivate bool) (contextZonesListResponse, error) {
	z := strings.TrimSpace(zoneFilter)
	if z != "" && !isValidContextZone(z) {
		return contextZonesListResponse{}, problem("Укажите допустимую зону: confirmed, private или derived")
	}
	if excludePrivate && z == ZonePrivate {
		return contextZonesListResponse{}, problem("Доступ к приватной зоне контекста запрещён")
	}
	q := dbgen.New(a.db)
	records := make([]contextZoneRecord, 0)
	switch {
	case z != "":
		rows, err := q.ZoneListByZone(ctx, z)
		if err != nil {
			return contextZonesListResponse{}, err
		}
		for _, r := range rows {
			records = append(records, toContextZoneRecord(dbgen.ZoneListAllRow(r)))
		}
	case excludePrivate:
		rows, err := q.ZoneListExcludingZone(ctx, ZonePrivate)
		if err != nil {
			return contextZonesListResponse{}, err
		}
		for _, r := range rows {
			records = append(records, toContextZoneRecord(dbgen.ZoneListAllRow(r)))
		}
	default:
		rows, err := q.ZoneListAll(ctx)
		if err != nil {
			return contextZonesListResponse{}, err
		}
		for _, r := range rows {
			records = append(records, toContextZoneRecord(r))
		}
	}
	return contextZonesListResponse{Zone: z, Records: records}, nil
}

func (a *App) recordTelemetry(ctx context.Context, req telemetryCreateRequest) (telemetryRecord, error) {
	taskID, part, model := strings.TrimSpace(req.TaskID), strings.TrimSpace(req.Part), strings.TrimSpace(req.Model)
	if req.RunID <= 0 && taskID == "" {
		return telemetryRecord{}, problem("Укажите run_id или task_id для записи телеметрии")
	}
	if req.RunID < 0 || req.TokensIn < 0 || req.TokensOut < 0 || req.DurationMS < 0 || req.CostUSD < 0 || math.IsNaN(req.CostUSD) || math.IsInf(req.CostUSD, 0) {
		return telemetryRecord{}, problem("Метрики телеметрии не могут быть отрицательными")
	}
	row, err := dbgen.New(a.db).ZoneInsertTelemetry(ctx, dbgen.ZoneInsertTelemetryParams{
		RunID: req.RunID, TaskID: taskID, Part: part, Model: model,
		TokensIn: req.TokensIn, TokensOut: req.TokensOut, DurationMs: req.DurationMS, CostUsd: req.CostUSD,
	})
	if err != nil {
		return telemetryRecord{}, err
	}
	return toTelemetryRecord(row), nil
}

func toTelemetryRecord(r dbgen.RunTelemetry) telemetryRecord {
	return telemetryRecord{
		ID: r.ID, RunID: r.RunID, TaskID: r.TaskID, Part: r.Part, Model: r.Model,
		TokensIn: r.TokensIn, TokensOut: r.TokensOut, DurationMS: r.DurationMs, CostUSD: r.CostUsd,
		CreatedAt: r.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func (a *App) listTelemetry(ctx context.Context, taskID string, runID int64) (telemetryListResponse, error) {
	taskID = strings.TrimSpace(taskID)
	if runID < 0 {
		return telemetryListResponse{}, problem("run_id не может быть отрицательным")
	}
	rows, err := dbgen.New(a.db).ZoneListTelemetry(ctx, dbgen.ZoneListTelemetryParams{TaskID: taskID, RunID: runID})
	if err != nil {
		return telemetryListResponse{}, err
	}
	records := make([]telemetryRecord, 0, len(rows))
	var totals telemetryTotals
	for _, r := range rows {
		rec := toTelemetryRecord(r)
		records = append(records, rec)
		totals.Records++
		totals.TokensIn += rec.TokensIn
		totals.TokensOut += rec.TokensOut
		totals.DurationMS += rec.DurationMS
		totals.CostUSD += rec.CostUSD
	}
	totals.CostUSD = roundUSD(totals.CostUSD)
	return telemetryListResponse{Totals: totals, Records: records}, nil
}

func roundUSD(v float64) float64 { return math.Round(v*1e6) / 1e6 }

// buildSyncSnapshot constructs a deterministic Team Hub sync snapshot containing
// STRICTLY the `confirmed` context zone and ONLY blobs referenced by confirmed records.
// `private` and `derived` zone records are unconditionally excluded.
func (a *App) buildSyncSnapshot(ctx context.Context) (syncSnapshotResponse, error) {
	q := dbgen.New(a.db)
	rev, err := q.GetDeskRev(ctx)
	if err != nil {
		return syncSnapshotResponse{}, err
	}
	rows, err := q.ZoneListForSyncSnapshot(ctx, ZoneConfirmed)
	if err != nil {
		return syncSnapshotResponse{}, err
	}
	records := make([]syncSnapshotRecord, 0, len(rows))
	blobSHAs := make(map[string]struct{})
	for _, r := range rows {
		rec := syncSnapshotRecord{
			EntityType: r.EntityType, EntityKey: r.EntityKey,
			Title: r.Title, Body: r.Body, Metadata: canonicalJSON(r.Metadata),
		}
		if r.BlobSha256 != nil && *r.BlobSha256 != "" {
			rec.BlobSHA256 = *r.BlobSha256
			blobSHAs[*r.BlobSha256] = struct{}{}
		}
		records = append(records, rec)
	}
	sortedSHAs := make([]string, 0, len(blobSHAs))
	for sha := range blobSHAs {
		sortedSHAs = append(sortedSHAs, sha)
	}
	sort.Strings(sortedSHAs)
	blobs := make([]syncSnapshotBlob, 0, len(sortedSHAs))
	for _, sha := range sortedSHAs {
		b, err := q.ZoneGetBlobMeta(ctx, sha)
		if err != nil {
			return syncSnapshotResponse{}, err
		}
		blobs = append(blobs, syncSnapshotBlob{SHA256: b.Sha256, MediaType: b.MediaType, SizeBytes: b.SizeBytes})
	}
	canonical, err := json.Marshal(syncSnapshotPayload{Project: a.project, Zone: ZoneConfirmed, Records: records, Blobs: blobs})
	if err != nil {
		return syncSnapshotResponse{}, err
	}
	sum := sha256.Sum256(canonical)
	return syncSnapshotResponse{
		Project: a.project, Rev: rev, Zone: ZoneConfirmed,
		SnapshotSHA256: hex.EncodeToString(sum[:]), Records: records, Blobs: blobs,
	}, nil
}

func canonicalJSON(raw []byte) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage(`{}`)
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return json.RawMessage(`{}`)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return json.RawMessage(b)
}
