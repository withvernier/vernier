package desk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/security"
)

const (
	reviewArtifactMaxImageBytes   = 2 << 20   // 2 MiB
	reviewArtifactMaxTextBytes    = 256 << 10 // 256 KiB
	reviewArtifactMaxRequestBytes = 4 << 20   // 4 MiB JSON envelope for base64 image uploads
	reviewArtifactMaxPerScope     = 12
	reviewArtifactMaxCaptionRunes = 300
	reviewArtifactMaxGroupRunes   = 100
)

var (
	reviewArtifactTreeSHARe = regexp.MustCompile(`^[0-9a-f]{40}$`)
	reviewArtifactTaskKeyRe = regexp.MustCompile(`^VRN-[0-9]+$`)
	reviewArtifactPartKeyRe = regexp.MustCompile(`^R[0-9]+$`)

	artifactScrubJSONSecretRe = regexp.MustCompile(`(?i)("(?:[a-z0-9_-]*(?:password|passwd|secret|api_?key|access_token|refresh_token|client_secret|auth_token|private_key|token)|cookie|set-cookie|authorization)"\s*:\s*")([^"\\]*(?:\\.[^"\\]*)*)(")`)
	artifactScrubHeaderRe     = regexp.MustCompile(`(?im)^(\s*(?:authorization|cookie|set-cookie|x-api-key|x-auth-token|x-vrn-token)\s*:\s*)([^\r\n]+)$`)
	artifactScrubBearerRe     = regexp.MustCompile(`(?i)\b(Bearer\s+)([A-Za-z0-9._~+/=-]{8,})`)
	artifactScrubKVSecretRe   = regexp.MustCompile(`(?i)\b([A-Za-z0-9_]*(?:password|passwd|secret|api_?key|access_token|refresh_token|client_secret|auth_token|private_key|token)\s*=\s*)([^\s&"'` + "`" + `;,}\]]+)`)
	artifactScrubKnownTokenRe = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16}|sk-[A-Za-z0-9_-]{20,})\b`)
	artifactScrubURLCredsRe   = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^/\s:@]+:[^/\s@]+@)`)
	artifactScrubEmailRe      = regexp.MustCompile(`\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b`)
)

func init() {
	RegisterFeatureMux("review-artifacts", registerReviewArtifactsMux)
	roles := []PrincipalRole{RoleOperator, RoleAgent}
	RegisterRouteACL(RouteACLRule{Method: http.MethodPost, Path: "/api/review-artifacts", AllowedRoles: roles})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: "/api/review-artifacts", AllowedRoles: roles})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: "/api/review-artifacts/{id}/content", AllowedRoles: roles})
}

func registerReviewArtifactsMux(mux *http.ServeMux, a *App) {
	mux.HandleFunc("POST /api/review-artifacts", a.handleCreateReviewArtifact)
	mux.HandleFunc("GET /api/review-artifacts", a.handleListReviewArtifacts)
	mux.HandleFunc("GET /api/review-artifacts/{id}/content", a.handleGetReviewArtifactContent)
}

func isReviewArtifactContentPath(p string) bool {
	rest, ok := strings.CutPrefix(p, "/api/review-artifacts/")
	if !ok {
		return false
	}
	idStr, ok := strings.CutSuffix(rest, "/content")
	if !ok || idStr == "" {
		return false
	}
	for i := 0; i < len(idStr); i++ {
		if idStr[i] < '0' || idStr[i] > '9' {
			return false
		}
	}
	return true
}

func apiBodyLimitForRequest(r *http.Request) int64 {
	if r != nil && r.Method == http.MethodPost && r.URL.Path == "/api/review-artifacts" {
		return reviewArtifactMaxRequestBytes
	}
	return maxAPIBodyBytes
}

func (a *App) resolveReviewArtifactImgPrincipal(r *http.Request, host string, p Principal) Principal {
	if p.Role == RoleUnknown && r.Method == http.MethodGet && isReviewArtifactContentPath(r.URL.Path) &&
		r.Header.Get("Sec-Fetch-Site") == "same-origin" && a.hasValidOperatorSessionCookie(r, host) {
		return Principal{Role: RoleOperator, ID: "operator:session"}
	}
	return p
}

type createReviewArtifactRequest struct {
	RequestID     int64  `json:"request_id"`
	RunID         int64  `json:"run_id"`
	TaskKey       string `json:"task_key"`
	PartKey       string `json:"part_key"`
	TreeSHA       string `json:"tree_sha"`
	Kind          string `json:"kind"`
	Provenance    string `json:"provenance"`
	Caption       string `json:"caption"`
	GroupKey      string `json:"group_key"`
	Variant       string `json:"variant"`
	MediaType     string `json:"media_type"`
	ContentBase64 string `json:"content_base64"`
	ContentText   string `json:"content_text"`
}

type reviewArtifactDTO struct {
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

type validatedArtifactInput struct {
	requestID, runID                                              int64
	taskKey, partKey, treeSHA, kind, provenance, caption, groupKey, variant, mediaType string
	rawData                                                       []byte
}

func isAllowedArtifactImageMIME(mt string) bool {
	return mt == "image/png" || mt == "image/webp" || mt == "image/jpeg"
}

func isAllowedArtifactTextMIME(mt string) bool {
	return mt == "text/plain" || mt == "application/json"
}

func isAllowedArtifactMIME(mt string) bool {
	return isAllowedArtifactImageMIME(mt) || isAllowedArtifactTextMIME(mt)
}

func normalizeArtifactMIME(raw string) string {
	mt, _, _ := strings.Cut(raw, ";")
	return strings.ToLower(strings.TrimSpace(mt))
}

func validateArtifactPayload(req createReviewArtifactRequest) (validatedArtifactInput, error) {
	if req.RequestID < 0 || req.RunID < 0 {
		return validatedArtifactInput{}, errors.New("request_id и run_id должны быть неотрицательными")
	}
	taskKey, partKey := strings.ToUpper(strings.TrimSpace(req.TaskKey)), strings.ToUpper(strings.TrimSpace(req.PartKey))
	if taskKey != "" && !reviewArtifactTaskKeyRe.MatchString(taskKey) {
		return validatedArtifactInput{}, fmt.Errorf("некорректный task_key %q", req.TaskKey)
	}
	if partKey != "" && !reviewArtifactPartKeyRe.MatchString(partKey) {
		return validatedArtifactInput{}, fmt.Errorf("некорректный part_key %q", req.PartKey)
	}
	if req.RequestID == 0 && req.RunID == 0 && (taskKey == "" || partKey == "") {
		return validatedArtifactInput{}, errors.New("укажите request_id, run_id или пару task_key + part_key")
	}
	treeSHA := strings.ToLower(strings.TrimSpace(req.TreeSHA))
	if !reviewArtifactTreeSHARe.MatchString(treeSHA) {
		return validatedArtifactInput{}, errors.New("tree_sha должен быть 40-символьным hex SHA")
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	switch kind {
	case "screenshot", "command_log", "http_trace", "terminal_capture":
	default:
		return validatedArtifactInput{}, fmt.Errorf("недопустимый kind %q", req.Kind)
	}
	provenance := strings.ToLower(strings.TrimSpace(req.Provenance))
	if provenance == "" {
		provenance = "agent_uploaded"
	}
	if provenance != "harness_captured" && provenance != "agent_uploaded" {
		return validatedArtifactInput{}, fmt.Errorf("недопустимый provenance %q", req.Provenance)
	}
	variant := strings.ToLower(strings.TrimSpace(req.Variant))
	switch variant {
	case "", "before", "after", "desktop", "mobile":
	default:
		return validatedArtifactInput{}, fmt.Errorf("недопустимый variant %q", req.Variant)
	}
	mediaType := normalizeArtifactMIME(req.MediaType)
	if !isAllowedArtifactMIME(mediaType) {
		return validatedArtifactInput{}, fmt.Errorf("недопустимый media_type %q", req.MediaType)
	}
	if (kind == "screenshot") != isAllowedArtifactImageMIME(mediaType) {
		return validatedArtifactInput{}, errors.New("несоответствие kind и media_type")
	}
	caption, groupKey := strings.TrimSpace(req.Caption), strings.TrimSpace(req.GroupKey)
	if strings.ContainsAny(caption, "\r\n\x00") || utf8.RuneCountInString(caption) > reviewArtifactMaxCaptionRunes {
		return validatedArtifactInput{}, errors.New("caption должен быть однострочным до 300 символов")
	}
	if strings.ContainsAny(groupKey, "\r\n\x00") || utf8.RuneCountInString(groupKey) > reviewArtifactMaxGroupRunes {
		return validatedArtifactInput{}, errors.New("group_key должен быть однострочным до 100 символов")
	}
	rawData, err := decodeArtifactContent(mediaType, req.ContentBase64, req.ContentText)
	if err != nil {
		return validatedArtifactInput{}, err
	}
	if err := verifyArtifactMagicBytes(mediaType, rawData); err != nil {
		return validatedArtifactInput{}, err
	}
	return validatedArtifactInput{
		requestID: req.RequestID, runID: req.RunID, taskKey: taskKey, partKey: partKey,
		treeSHA: treeSHA, kind: kind, provenance: provenance, caption: caption,
		groupKey: groupKey, variant: variant, mediaType: mediaType, rawData: rawData,
	}, nil
}

func decodeArtifactContent(mediaType, contentBase64, contentText string) ([]byte, error) {
	hasB64, hasText := strings.TrimSpace(contentBase64) != "", contentText != ""
	if hasB64 == hasText {
		return nil, errors.New("передайте ровно одно поле: content_base64 или content_text")
	}
	var data []byte
	if hasB64 {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(contentBase64))
		if err != nil {
			return nil, errors.New("некорректная кодировка content_base64")
		}
		data = decoded
	} else {
		if !isAllowedArtifactTextMIME(mediaType) {
			return nil, errors.New("content_text допускается только для text/plain и application/json")
		}
		data = []byte(contentText)
	}
	if len(data) == 0 {
		return nil, errors.New("содержимое артефакта не может быть пустым")
	}
	maxBytes := reviewArtifactMaxTextBytes
	if isAllowedArtifactImageMIME(mediaType) {
		maxBytes = reviewArtifactMaxImageBytes
	}
	if len(data) > maxBytes {
		return nil, fmt.Errorf("размер артефакта %d байт превышает лимит %d байт для %s", len(data), maxBytes, mediaType)
	}
	return data, nil
}

func verifyArtifactMagicBytes(mediaType string, data []byte) error {
	switch mediaType {
	case "image/png":
		if len(data) < 8 || !bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) || http.DetectContentType(data) != "image/png" {
			return errors.New("содержимое не соответствует сигнатуре PNG (image/png)")
		}
	case "image/jpeg":
		if len(data) < 3 || data[0] != 0xff || data[1] != 0xd8 || data[2] != 0xff || http.DetectContentType(data) != "image/jpeg" {
			return errors.New("содержимое не соответствует сигнатуре JPEG (image/jpeg)")
		}
	case "image/webp":
		if len(data) < 12 || !bytes.Equal(data[:4], []byte("RIFF")) || !bytes.Equal(data[8:12], []byte("WEBP")) || http.DetectContentType(data) != "image/webp" {
			return errors.New("содержимое не соответствует сигнатуре WebP (image/webp)")
		}
	case "text/plain":
		if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
			return errors.New("text/plain должен быть валидным UTF-8 без NUL-байтов")
		}
	case "application/json":
		if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) || !json.Valid(data) {
			return errors.New("application/json должен быть валидным UTF-8 JSON")
		}
	default:
		return fmt.Errorf("недопустимый media_type %q", mediaType)
	}
	return nil
}

func scrubArtifactText(ctx context.Context, raw string, isJSON bool) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return raw, nil
	}
	out, _, err := security.Redact(ctx, raw)
	if err != nil {
		return "", fmt.Errorf("ошибка IFC-очистки артефакта: %w", err)
	}
	out = artifactScrubJSONSecretRe.ReplaceAllStringFunc(out, func(match string) string {
		parts := artifactScrubJSONSecretRe.FindStringSubmatch(match)
		if len(parts) != 4 || strings.HasPrefix(parts[2], "[REDACTED:") {
			return match
		}
		return parts[1] + "[REDACTED:secret]" + parts[3]
	})
	if !isJSON {
		out = artifactScrubHeaderRe.ReplaceAllStringFunc(out, func(match string) string {
			parts := artifactScrubHeaderRe.FindStringSubmatch(match)
			if len(parts) != 3 || strings.HasPrefix(strings.TrimSpace(parts[2]), "[REDACTED:") {
				return match
			}
			return parts[1] + "[REDACTED:header]"
		})
		out = artifactScrubKVSecretRe.ReplaceAllStringFunc(out, func(match string) string {
			parts := artifactScrubKVSecretRe.FindStringSubmatch(match)
			if len(parts) != 3 || strings.HasPrefix(parts[2], "[REDACTED:") {
				return match
			}
			return parts[1] + "[REDACTED:secret]"
		})
	}
	out = artifactScrubKnownTokenRe.ReplaceAllString(out, "[REDACTED:token]")
	out = artifactScrubBearerRe.ReplaceAllString(out, "${1}[REDACTED:bearer]")
	out = artifactScrubURLCredsRe.ReplaceAllString(out, "${1}[REDACTED:credentials]@")
	return artifactScrubEmailRe.ReplaceAllString(out, "[REDACTED:email]"), nil
}

func (a *App) handleCreateReviewArtifact(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.db == nil {
		writeSecurityError(w, r, http.StatusServiceUnavailable, "База данных недоступна.")
		return
	}
	var req createReviewArtifactRequest
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeSecurityError(w, r, http.StatusRequestEntityTooLarge, "Размер запроса превышает допустимый лимит 4 МиБ.")
			return
		}
		writeSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос.")
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос.")
		return
	}
	in, err := validateArtifactPayload(req)
	if err != nil {
		writeSecurityError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	finalData := in.rawData
	if isAllowedArtifactTextMIME(in.mediaType) {
		scrubbed, scrubErr := scrubArtifactText(r.Context(), string(in.rawData), in.mediaType == "application/json")
		if scrubErr != nil {
			writeSecurityError(w, r, http.StatusInternalServerError, internalAPIErrorMessage)
			return
		}
		finalData = []byte(scrubbed)
	}
	if in.caption != "" {
		scrubbedCaption, scrubErr := scrubArtifactText(r.Context(), in.caption, false)
		if scrubErr != nil {
			writeSecurityError(w, r, http.StatusInternalServerError, internalAPIErrorMessage)
			return
		}
		in.caption = scrubbedCaption
	}
	dto, status, errMsg := a.persistReviewArtifact(r.Context(), in, finalData)
	if errMsg != "" {
		writeSecurityError(w, r, status, errMsg)
		return
	}
	writeArtifactJSON(w, http.StatusOK, dto)
}

func (a *App) persistReviewArtifact(ctx context.Context, in validatedArtifactInput, data []byte) (reviewArtifactDTO, int, string) {
	sum := sha256.Sum256(data)
	blobSHA := hex.EncodeToString(sum[:])
	var inserted dbgen.ReviewArtifactInsertRow
	var httpStatus int
	var errMsg string

	err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		reqID, runID, taskKey, partKey, st, msg, rErr := resolveArtifactScopeInTx(ctx, q, in)
		if rErr != nil || msg != "" {
			httpStatus, errMsg = st, msg
			return rErr
		}
		if err := q.ReviewArtifactUpsertBlob(ctx, dbgen.ReviewArtifactUpsertBlobParams{
			Sha256: blobSHA, MediaType: in.mediaType, SizeBytes: int64(len(data)), Data: data,
		}); err != nil {
			return err
		}
		row, iErr := q.ReviewArtifactInsert(ctx, dbgen.ReviewArtifactInsertParams{
			RequestID: reqID, RunID: runID, TaskKey: taskKey, PartKey: partKey,
			TreeSha: in.treeSHA, Kind: in.kind, Provenance: in.provenance,
			Caption: in.caption, GroupKey: in.groupKey, Variant: in.variant,
			MediaType: in.mediaType, SizeBytes: int64(len(data)), BlobSha256: blobSHA,
		})
		if iErr != nil {
			return iErr
		}
		inserted = row
		return nil
	})
	if errMsg != "" {
		return reviewArtifactDTO{}, httpStatus, errMsg
	}
	if err != nil {
		return reviewArtifactDTO{}, http.StatusInternalServerError, internalAPIErrorMessage
	}
	return reviewArtifactRowToDTO(inserted.ID, inserted.RequestID, inserted.RunID, inserted.TaskKey, inserted.PartKey, inserted.TreeSha, inserted.Kind, inserted.Provenance, inserted.Caption, inserted.GroupKey, inserted.Variant, inserted.MediaType, inserted.SizeBytes, inserted.BlobSha256, inserted.CreatedAt), http.StatusOK, ""
}

func resolveArtifactScopeInTx(ctx context.Context, q *dbgen.Queries, in validatedArtifactInput) (reqID, runID int64, taskKey, partKey string, status int, errMsg string, err error) {
	reqID, runID, taskKey, partKey = in.requestID, in.runID, in.taskKey, in.partKey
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
		if cnt >= reviewArtifactMaxPerScope {
			return 0, 0, "", "", http.StatusTooManyRequests, "Превышен лимит артефактов (12) для запроса ревью.", nil
		}
	} else if runID > 0 {
		cnt, cErr := q.ReviewArtifactCountByRun(ctx, &runID)
		if cErr != nil {
			return 0, 0, "", "", 0, "", cErr
		}
		if cnt >= reviewArtifactMaxPerScope {
			return 0, 0, "", "", http.StatusTooManyRequests, "Превышен лимит артефактов (12) для запуска.", nil
		}
	}
	return reqID, runID, taskKey, partKey, http.StatusOK, "", nil
}

func (a *App) handleListReviewArtifacts(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.db == nil {
		writeSecurityError(w, r, http.StatusServiceUnavailable, "База данных недоступна.")
		return
	}
	reqID, hasReq, err := parsePositiveQueryID(r, "request_id")
	if err != nil {
		writeSecurityError(w, r, http.StatusBadRequest, "Некорректный параметр request_id.")
		return
	}
	runID, hasRun, err := parsePositiveQueryID(r, "run_id")
	if err != nil {
		writeSecurityError(w, r, http.StatusBadRequest, "Некорректный параметр run_id.")
		return
	}
	if !hasReq && !hasRun {
		writeSecurityError(w, r, http.StatusBadRequest, "Укажите request_id или run_id.")
		return
	}
	q := dbgen.New(a.db)
	items := make([]reviewArtifactDTO, 0)
	if hasReq {
		rows, qErr := q.ReviewArtifactListByRequest(r.Context(), reqID)
		if qErr != nil {
			writeSecurityError(w, r, http.StatusInternalServerError, internalAPIErrorMessage)
			return
		}
		for _, row := range rows {
			items = append(items, reviewArtifactRowToDTO(row.ID, row.RequestID, row.RunID, row.TaskKey, row.PartKey, row.TreeSha, row.Kind, row.Provenance, row.Caption, row.GroupKey, row.Variant, row.MediaType, row.SizeBytes, row.BlobSha256, row.CreatedAt))
		}
	} else {
		rows, qErr := q.ReviewArtifactListByRun(r.Context(), &runID)
		if qErr != nil {
			writeSecurityError(w, r, http.StatusInternalServerError, internalAPIErrorMessage)
			return
		}
		for _, row := range rows {
			items = append(items, reviewArtifactRowToDTO(row.ID, row.RequestID, row.RunID, row.TaskKey, row.PartKey, row.TreeSha, row.Kind, row.Provenance, row.Caption, row.GroupKey, row.Variant, row.MediaType, row.SizeBytes, row.BlobSha256, row.CreatedAt))
		}
	}
	writeArtifactJSON(w, http.StatusOK, map[string]any{"artifacts": items})
}

func (a *App) handleGetReviewArtifactContent(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.db == nil {
		writeSecurityError(w, r, http.StatusServiceUnavailable, "База данных недоступна.")
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		writeSecurityError(w, r, http.StatusBadRequest, "Некорректный идентификатор артефакта.")
		return
	}
	row, err := dbgen.New(a.db).ReviewArtifactGetContent(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeSecurityError(w, r, http.StatusNotFound, "Артефакт не найден.")
		return
	}
	if err != nil {
		writeSecurityError(w, r, http.StatusInternalServerError, internalAPIErrorMessage)
		return
	}
	mediaType := normalizeArtifactMIME(row.MediaType)
	if !isAllowedArtifactMIME(mediaType) {
		writeSecurityError(w, r, http.StatusForbidden, "Тип содержимого артефакта запрещён.")
		return
	}
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'")
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.Header().Set("Content-Length", strconv.Itoa(len(row.Data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(row.Data)
}

func parsePositiveQueryID(r *http.Request, key string) (int64, bool, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return 0, false, nil
	}
	val, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || val <= 0 {
		return 0, false, errors.New("invalid id")
	}
	return val, true, nil
}

func reviewArtifactRowToDTO(
	id, reqID, runID int64,
	taskKey, partKey, treeSHA, kind, provenance, caption, groupKey, variant, mediaType string,
	sizeBytes int64, blobSHA string, createdAt time.Time,
) reviewArtifactDTO {
	return reviewArtifactDTO{
		ID: id, RequestID: reqID, RunID: runID, TaskKey: taskKey, PartKey: partKey,
		TreeSHA: treeSHA, Kind: kind, Provenance: provenance, Caption: caption,
		GroupKey: groupKey, Variant: variant, MediaType: mediaType, SizeBytes: sizeBytes,
		BlobSHA256: blobSHA, ContentURL: fmt.Sprintf("/api/review-artifacts/%d/content", id),
		CreatedAt: createdAt.UTC().Format(time.RFC3339),
	}
}

func writeArtifactJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
