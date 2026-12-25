package knowledge

import (
	"bytes"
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

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

// Zones manages project context, content-addressed blobs, and telemetry.
type Zones struct {
	Queries      *dbgen.Queries
	Project      string
	CheckSecrets SecretCheck
}

const (
	MaxBlobBytes      = 100 << 10
	MaxTelemetryBytes = 4096
)

var validBlobSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)

type BlobCreateRequest struct {
	DataBase64     string `json:"data_base64,omitempty"`
	Data           string `json:"data,omitempty"`
	MediaType      string `json:"media_type,omitempty"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
}

type BlobCreateResponse struct {
	SHA256       string `json:"sha256"`
	MediaType    string `json:"media_type"`
	SizeBytes    int64  `json:"size_bytes"`
	Deduplicated bool   `json:"deduplicated"`
}

type BlobGetResponse struct {
	SHA256     string `json:"sha256"`
	MediaType  string `json:"media_type"`
	SizeBytes  int64  `json:"size_bytes"`
	DataBase64 string `json:"data_base64"`
	CreatedAt  string `json:"created_at"`
}

type ContextZoneUpsertRequest struct {
	Zone       string          `json:"zone"`
	EntityType string          `json:"entity_type"`
	EntityKey  string          `json:"entity_key"`
	Title      string          `json:"title,omitempty"`
	Body       string          `json:"body,omitempty"`
	BlobSHA256 string          `json:"blob_sha256,omitempty"`
	Metadata   json.RawMessage `json:"metadata,omitempty"`
}

type ContextZoneRecord struct {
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

type ContextZonesListResponse struct {
	Zone    string              `json:"zone,omitempty"`
	Records []ContextZoneRecord `json:"records"`
}

type TelemetryCreateRequest struct {
	RunID               int64           `json:"run_id,omitempty"`
	DispatchID          int64           `json:"dispatch_id,omitempty"`
	TaskID              string          `json:"task_id,omitempty"`
	Part                string          `json:"part,omitempty"`
	Model               string          `json:"model,omitempty"`
	RunnerProfile       string          `json:"runner_profile,omitempty"`
	SkillSHA            string          `json:"skill_sha,omitempty"`
	Status              string          `json:"status,omitempty"`
	ActorKind           string          `json:"actor_kind,omitempty"`
	TokensIn            int64           `json:"tokens_in,omitempty"`
	TokensOut           int64           `json:"tokens_out,omitempty"`
	CachedTokens        int64           `json:"cached_tokens,omitempty"`
	CacheCreationTokens int64           `json:"cache_creation_tokens,omitempty"`
	ThinkingTokens      int64           `json:"thinking_tokens,omitempty"`
	DurationMS          int64           `json:"duration_ms,omitempty"`
	CostUSD             float64         `json:"cost_usd,omitempty"`
	TelemetryStatus     string          `json:"telemetry_status,omitempty"`
	Ledger              json.RawMessage `json:"ledger,omitempty"`
}

type TelemetryRecord struct {
	ID                  int64           `json:"id"`
	RunID               int64           `json:"run_id"`
	DispatchID          int64           `json:"dispatch_id,omitempty"`
	TaskID              string          `json:"task_id"`
	Part                string          `json:"part,omitempty"`
	Model               string          `json:"model,omitempty"`
	RunnerProfile       string          `json:"runner_profile,omitempty"`
	SkillSHA            string          `json:"skill_sha,omitempty"`
	Status              string          `json:"status,omitempty"`
	ActorKind           string          `json:"actor_kind"`
	TokensIn            int64           `json:"tokens_in"`
	TokensOut           int64           `json:"tokens_out"`
	CachedTokens        int64           `json:"cached_tokens,omitempty"`
	CacheCreationTokens int64           `json:"cache_creation_tokens,omitempty"`
	ThinkingTokens      int64           `json:"thinking_tokens"`
	DurationMS          int64           `json:"duration_ms"`
	CostUSD             float64         `json:"cost_usd"`
	TelemetryStatus     string          `json:"telemetry_status"`
	Ledger              json.RawMessage `json:"ledger"`
	CreatedAt           string          `json:"created_at"`
}

type TelemetryTotals = deskkit.TelemetryTotals

type TelemetryListResponse struct {
	Totals  TelemetryTotals   `json:"totals"`
	Records []TelemetryRecord `json:"records"`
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

type SyncSnapshotResponse struct {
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

func (a *Zones) blobReadableByAgent(ctx context.Context, digest string) (bool, error) {
	// Fail-closed: blob is readable by agent ONLY if referenced by at least one public/non-private
	// confirmed/derived record AND NOT referenced by any private zone or private/untrusted message_provenance.
	q := a.Queries
	if hasRestricted, err := q.ZoneBlobHasRestrictedRef(ctx, digest); err != nil || hasRestricted {
		return false, err
	}
	return q.ZoneBlobHasPublicRef(ctx, digest)
}

func (a *Zones) PutBlobForPrincipal(ctx context.Context, req BlobCreateRequest, p deskkit.Principal) (BlobCreateResponse, error) {
	var raw []byte
	switch {
	case req.DataBase64 != "":
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.DataBase64))
		if err != nil {
			return BlobCreateResponse{}, deskkit.Problem("Некорректный base64 в data_base64")
		}
		raw = decoded
	case req.Data != "":
		raw = []byte(req.Data)
	default:
		return BlobCreateResponse{}, deskkit.Problem("Передайте data_base64 или data")
	}
	if len(raw) > MaxBlobBytes {
		return BlobCreateResponse{}, deskkit.Problem("Размер объекта превышает допустимый предел")
	}

	mediaType := strings.TrimSpace(req.MediaType)
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}
	if len(mediaType) > 128 {
		return BlobCreateResponse{}, deskkit.Problem("Слишком длинный media_type")
	}

	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	if want := strings.ToLower(strings.TrimSpace(req.ExpectedSHA256)); want != "" {
		if !validBlobSHA256.MatchString(want) {
			return BlobCreateResponse{}, deskkit.Problem("Некорректный формат expected_sha256")
		}
		if want != digest {
			return BlobCreateResponse{}, deskkit.Problem("Контрольная сумма SHA-256 содержимого не совпадает с expected_sha256")
		}
	}

	q := a.Queries
	inserted, err := q.ZoneInsertBlob(ctx, dbgen.ZoneInsertBlobParams{
		Sha256: digest, MediaType: mediaType, SizeBytes: int64(len(raw)), Data: raw,
	})
	if err != nil {
		return BlobCreateResponse{}, err
	}
	storedMedia, storedSize, deduplicated := mediaType, int64(len(raw)), false
	if inserted == 0 {
		deduplicated = true
		meta, err := q.ZoneGetBlobMeta(ctx, digest)
		if err != nil {
			return BlobCreateResponse{}, err
		}
		storedMedia, storedSize = meta.MediaType, meta.SizeBytes
		if !p.CanReviewOrMerge() {
			if readable, rErr := a.blobReadableByAgent(ctx, digest); rErr != nil || !readable {
				// Do not leak existence of private/unlinked blobs via deduplication oracle.
				deduplicated, storedMedia, storedSize = false, mediaType, int64(len(raw))
			}
		}
	}
	return BlobCreateResponse{
		SHA256: digest, MediaType: storedMedia, SizeBytes: storedSize, Deduplicated: deduplicated,
	}, nil
}

func (a *Zones) GetBlobForPrincipal(ctx context.Context, shaHex string, p deskkit.Principal) (BlobGetResponse, int, error) {
	digest := strings.ToLower(strings.TrimSpace(shaHex))
	if !validBlobSHA256.MatchString(digest) {
		return BlobGetResponse{}, http.StatusBadRequest, deskkit.Problem("Некорректный SHA-256")
	}
	if !p.CanReviewOrMerge() {
		if !p.IsAgent() && !p.IsOperator() {
			return BlobGetResponse{}, http.StatusForbidden, errors.New("доступ к объекту blob запрещён")
		}
		readable, err := a.blobReadableByAgent(ctx, digest)
		if err != nil {
			return BlobGetResponse{}, http.StatusInternalServerError, err
		}
		if !readable {
			return BlobGetResponse{}, http.StatusForbidden, errors.New("доступ к приватному или непривязанному объекту blob запрещён")
		}
	}
	blob, err := a.Queries.ZoneGetBlob(ctx, digest)
	if errors.Is(err, pgx.ErrNoRows) {
		return BlobGetResponse{}, http.StatusNotFound, errors.New("объект blob не найден")
	}
	if err != nil {
		return BlobGetResponse{}, http.StatusInternalServerError, err
	}
	actual := sha256.Sum256(blob.Data)
	if hex.EncodeToString(actual[:]) != digest {
		return BlobGetResponse{}, http.StatusInternalServerError, errors.New("нарушена целостность blob SHA-256")
	}
	return BlobGetResponse{
		SHA256:     digest,
		MediaType:  blob.MediaType,
		SizeBytes:  blob.SizeBytes,
		DataBase64: base64.StdEncoding.EncodeToString(blob.Data),
		CreatedAt:  blob.CreatedAt.UTC().Format(time.RFC3339),
	}, http.StatusOK, nil
}

func (a *Zones) UpsertContextZoneForPrincipal(ctx context.Context, req ContextZoneUpsertRequest, p deskkit.Principal) (ContextZoneRecord, error) {
	zone := strings.TrimSpace(req.Zone)
	if !isValidContextZone(zone) {
		return ContextZoneRecord{}, deskkit.Problem("Укажите допустимую зону: confirmed, private или derived")
	}
	if zone == ZonePrivate && !p.CanReviewOrMerge() {
		return ContextZoneRecord{}, deskkit.Forbidden("Запись в приватную зону контекста запрещена")
	}
	entityType := strings.TrimSpace(req.EntityType)
	entityKey := strings.TrimSpace(req.EntityKey)
	if entityType == "" || entityKey == "" {
		return ContextZoneRecord{}, deskkit.Problem("Укажите entity_type и entity_key")
	}
	title := strings.TrimSpace(req.Title)
	body := strings.TrimSpace(req.Body)
	if zone == ZoneConfirmed {
		if err := a.CheckSecrets(ctx, title, body); err != nil {
			return ContextZoneRecord{}, err
		}
	}
	q := a.Queries
	blobSHA := strings.ToLower(strings.TrimSpace(req.BlobSHA256))
	var blobParam *string
	if blobSHA != "" {
		if !validBlobSHA256.MatchString(blobSHA) {
			return ContextZoneRecord{}, deskkit.Problem("Некорректный blob_sha256")
		}
		if !p.CanReviewOrMerge() {
			// Enforce ACL and reject linking private, untrusted, or unlinked blobs with a uniform error
			// so POST /api/zones cannot act as an existence oracle or blob-read bypass.
			const uniformDenied = "Указанный blob_sha256 недоступен для привязки агентом"
			readable, err := a.blobReadableByAgent(ctx, blobSHA)
			if err != nil {
				return ContextZoneRecord{}, err
			}
			if !readable {
				return ContextZoneRecord{}, deskkit.Forbidden(uniformDenied)
			}
		}
		exists, err := q.ZoneBlobExists(ctx, blobSHA)
		if err != nil {
			return ContextZoneRecord{}, err
		}
		if !exists {
			if !p.CanReviewOrMerge() {
				return ContextZoneRecord{}, deskkit.Forbidden("Указанный blob_sha256 недоступен для привязки агентом")
			}
			return ContextZoneRecord{}, deskkit.Problem("Указанный blob_sha256 не найден в desk_blobs")
		}
		blobParam = &blobSHA
	}
	meta := req.Metadata
	if len(meta) == 0 {
		meta = json.RawMessage(`{}`)
	} else if !json.Valid(meta) {
		return ContextZoneRecord{}, deskkit.Problem("Поле metadata должно содержать валидный JSON")
	}

	row, err := q.ZoneUpsertContextZone(ctx, dbgen.ZoneUpsertContextZoneParams{
		Zone: zone, EntityType: entityType, EntityKey: entityKey,
		Title: title, Body: body, BlobSha256: blobParam, Column7: meta,
	})
	if err != nil {
		return ContextZoneRecord{}, err
	}
	return toContextZoneRecord(dbgen.ZoneListAllRow(row)), nil
}

func toContextZoneRecord(r dbgen.ZoneListAllRow) ContextZoneRecord {
	rec := ContextZoneRecord{
		ID: r.ID, Zone: r.Zone, EntityType: r.EntityType, EntityKey: r.EntityKey,
		Title: r.Title, Body: r.Body, Metadata: r.Metadata,
		UpdatedAt: r.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if r.BlobSha256 != nil {
		rec.BlobSHA256 = *r.BlobSha256
	}
	return rec
}

func (a *Zones) ListContextZones(ctx context.Context, zoneFilter string, excludePrivate bool) (ContextZonesListResponse, error) {
	z := strings.TrimSpace(zoneFilter)
	if z != "" && !isValidContextZone(z) {
		return ContextZonesListResponse{}, deskkit.Problem("Укажите допустимую зону: confirmed, private или derived")
	}
	if excludePrivate && z == ZonePrivate {
		return ContextZonesListResponse{}, deskkit.Problem("Доступ к приватной зоне контекста запрещён")
	}
	q := a.Queries
	records := make([]ContextZoneRecord, 0)
	switch {
	case z != "":
		rows, err := q.ZoneListByZone(ctx, z)
		if err != nil {
			return ContextZonesListResponse{}, err
		}
		for _, r := range rows {
			records = append(records, toContextZoneRecord(dbgen.ZoneListAllRow(r)))
		}
	case excludePrivate:
		rows, err := q.ZoneListExcludingZone(ctx, ZonePrivate)
		if err != nil {
			return ContextZonesListResponse{}, err
		}
		for _, r := range rows {
			records = append(records, toContextZoneRecord(dbgen.ZoneListAllRow(r)))
		}
	default:
		rows, err := q.ZoneListAll(ctx)
		if err != nil {
			return ContextZonesListResponse{}, err
		}
		for _, r := range rows {
			records = append(records, toContextZoneRecord(r))
		}
	}
	return ContextZonesListResponse{Zone: z, Records: records}, nil
}

func (a *Zones) RecordTelemetry(ctx context.Context, req TelemetryCreateRequest) (TelemetryRecord, error) {
	taskID, part, model := strings.TrimSpace(req.TaskID), strings.TrimSpace(req.Part), strings.TrimSpace(req.Model)
	if req.RunID <= 0 && req.DispatchID <= 0 && taskID == "" {
		return TelemetryRecord{}, deskkit.Problem("Укажите run_id, dispatch_id или task_id для записи телеметрии")
	}
	if req.RunID < 0 || req.DispatchID < 0 || req.TokensIn < 0 || req.TokensOut < 0 || req.CachedTokens < 0 || req.CacheCreationTokens < 0 || req.ThinkingTokens < 0 || req.DurationMS < 0 || req.CostUSD < 0 || math.IsNaN(req.CostUSD) || math.IsInf(req.CostUSD, 0) {
		return TelemetryRecord{}, deskkit.Problem("Метрики телеметрии не могут быть отрицательными")
	}
	actorKind, err := normalizeTelemetryActorKind(req.ActorKind, req.DispatchID)
	if err != nil {
		return TelemetryRecord{}, err
	}
	telemetryStatus, err := normalizeTelemetryStatus(req.TelemetryStatus)
	if err != nil {
		return TelemetryRecord{}, err
	}
	ledger, err := normalizeTelemetryLedger(req.Ledger)
	if err != nil {
		return TelemetryRecord{}, err
	}
	row, err := a.Queries.ZoneInsertTelemetry(ctx, dbgen.ZoneInsertTelemetryParams{
		RunID: req.RunID, TaskID: taskID, Part: part, Model: model,
		TokensIn: req.TokensIn, TokensOut: req.TokensOut, DurationMs: req.DurationMS, CostUsd: req.CostUSD,
		CachedTokens: req.CachedTokens, CacheCreationTokens: req.CacheCreationTokens,
		DispatchID: req.DispatchID, RunnerProfile: strings.TrimSpace(req.RunnerProfile),
		SkillSha: strings.TrimSpace(req.SkillSHA), Status: strings.TrimSpace(req.Status),
		ActorKind: actorKind, ThinkingTokens: req.ThinkingTokens,
		TelemetryStatus: telemetryStatus, Ledger: ledger,
	})
	if err != nil {
		return TelemetryRecord{}, err
	}
	return toTelemetryRecord(dbgen.ZoneListTelemetryRow(row)), nil
}

func normalizeTelemetryActorKind(raw string, dispatchID int64) (string, error) {
	kind := strings.ToLower(strings.TrimSpace(raw))
	if kind == "" {
		if dispatchID > 0 {
			return "worker", nil
		}
		return "manual", nil
	}
	switch kind {
	case "worker", "chief", "intake", "manual":
		return kind, nil
	default:
		return "", deskkit.Problem("Недопустимый actor_kind: допустимы worker, chief, intake или manual")
	}
}

func normalizeTelemetryStatus(raw string) (string, error) {
	st := strings.ToLower(strings.TrimSpace(raw))
	if st == "" {
		return "unknown", nil
	}
	switch st {
	case "complete", "partial", "unreported", "pre_launch_failed", "interrupted", "unknown":
		return st, nil
	default:
		return "", deskkit.Problem("Недопустимый telemetry_status")
	}
}

func normalizeTelemetryLedger(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return json.RawMessage(`{}`), nil
	}
	if len(trimmed) > MaxTelemetryBytes {
		return nil, deskkit.Problem("Размер поля ledger превышает допустимый предел 4 KiB")
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return nil, deskkit.Problem("Поле ledger должно содержать валидный JSON-объект")
	}
	return json.RawMessage(trimmed), nil
}

func toTelemetryRecord(r dbgen.ZoneListTelemetryRow) TelemetryRecord {
	ledger := r.Ledger
	if len(bytes.TrimSpace(ledger)) == 0 {
		ledger = json.RawMessage(`{}`)
	}
	return TelemetryRecord{
		ID: r.ID, RunID: r.RunID, DispatchID: r.DispatchID, TaskID: r.TaskID, Part: r.Part, Model: r.Model,
		RunnerProfile: r.RunnerProfile, SkillSHA: r.SkillSha, Status: r.Status,
		ActorKind: r.ActorKind, TokensIn: r.TokensIn, TokensOut: r.TokensOut,
		CachedTokens: r.CachedTokens, CacheCreationTokens: r.CacheCreationTokens,
		ThinkingTokens: r.ThinkingTokens, DurationMS: r.DurationMs, CostUSD: r.CostUsd,
		TelemetryStatus: r.TelemetryStatus, Ledger: ledger,
		CreatedAt: r.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func (a *Zones) ListTelemetry(ctx context.Context, taskID string, runID int64) (TelemetryListResponse, error) {
	taskID = strings.TrimSpace(taskID)
	if runID < 0 {
		return TelemetryListResponse{}, deskkit.Problem("run_id не может быть отрицательным")
	}
	rows, err := a.Queries.ZoneListTelemetry(ctx, dbgen.ZoneListTelemetryParams{TaskID: taskID, RunID: runID})
	if err != nil {
		return TelemetryListResponse{}, err
	}
	records := make([]TelemetryRecord, 0, len(rows))
	var totals TelemetryTotals
	for _, r := range rows {
		rec := toTelemetryRecord(r)
		records = append(records, rec)
		totals.Records++
		totals.TokensIn += rec.TokensIn
		totals.TokensOut += rec.TokensOut
		totals.DurationMS += rec.DurationMS
		totals.CostUSD += rec.CostUSD
	}
	totals.CostUSD = math.Round(totals.CostUSD*1e6) / 1e6
	return TelemetryListResponse{Totals: totals, Records: records}, nil
}

// BuildSyncSnapshot constructs a deterministic Team Hub sync snapshot containing
// STRICTLY the `confirmed` context zone and ONLY blobs referenced by confirmed records.
// `private` and `derived` zone records are unconditionally excluded.
func (a *Zones) BuildSyncSnapshot(ctx context.Context) (SyncSnapshotResponse, error) {
	q := a.Queries
	rev, err := q.GetDeskRev(ctx)
	if err != nil {
		return SyncSnapshotResponse{}, err
	}
	rows, err := q.ZoneListForSyncSnapshot(ctx, ZoneConfirmed)
	if err != nil {
		return SyncSnapshotResponse{}, err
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
			return SyncSnapshotResponse{}, err
		}
		blobs = append(blobs, syncSnapshotBlob{SHA256: b.Sha256, MediaType: b.MediaType, SizeBytes: b.SizeBytes})
	}
	canonical, err := json.Marshal(syncSnapshotPayload{Project: a.Project, Zone: ZoneConfirmed, Records: records, Blobs: blobs})
	if err != nil {
		return SyncSnapshotResponse{}, err
	}
	sum := sha256.Sum256(canonical)
	return SyncSnapshotResponse{
		Project: a.Project, Rev: rev, Zone: ZoneConfirmed,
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

func ValidBlobSHA256(digest string) bool { return validBlobSHA256.MatchString(digest) }
