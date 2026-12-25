package transaction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/security"
)

const (
	HunkNoteStatusActive           = "active"
	HunkNoteStatusResolved         = "resolved"
	HunkNoteStatusPromoted         = "promoted"
	HunkNoteConfidentialityPrivate = "private"

	maxHunkNoteBodyRunes     = 4000
	maxHunkNoteFilePathRunes = 512
	maxHunkNoteHeaderRunes   = 512
	maxHunkNoteLineKeyRunes  = 600
	maxHunkNotePartRunes     = 64
	maxHunkNoteRepoRunes     = 160
)

var hunkFingerprintPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// OperatorHunkNote is a private operator hunk note or team review thread reply (ADR-0062, ADR-0063).
type OperatorHunkNote struct {
	ID                int64     `json:"id"`
	ParentNoteID      *int64    `json:"parent_note_id,omitempty"`
	TaskID            string    `json:"task_id"`
	Part              string    `json:"part"`
	RequestID         *int64    `json:"request_id,omitempty"`
	LiveSnapshotID    *int64    `json:"live_snapshot_id,omitempty"`
	TreeSHA           string    `json:"tree_sha,omitempty"`
	Repo              string    `json:"repo"`
	FilePath          string    `json:"file_path"`
	BlobOID           string    `json:"blob_oid,omitempty"`
	HunkHeader        string    `json:"hunk_header,omitempty"`
	HunkFingerprint   string    `json:"hunk_fingerprint,omitempty"`
	LineKey           string    `json:"line_key,omitempty"`
	AuthorID          string    `json:"author_id"`
	Body              string    `json:"body"`
	Status            string    `json:"status"`
	PromotedCommentID *int64    `json:"promoted_comment_id,omitempty"`
	Confidentiality   string    `json:"confidentiality"`
	Stale             bool      `json:"stale"`
	CurrentBlobOID    string    `json:"current_blob_oid,omitempty"`
	LatestRequestID   *int64    `json:"latest_request_id,omitempty"`
	LatestTreeSHA     string    `json:"latest_tree_sha,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type ListOperatorHunkNotesInput struct {
	TaskRef   string
	Part      string
	RequestID *int64
	Status    string
}

type OperatorHunkNotesListResponse struct {
	TaskID          string             `json:"task_id"`
	Confidentiality string             `json:"confidentiality"`
	Notes           []OperatorHunkNote `json:"notes"`
}

type CreateOperatorHunkNoteInput struct {
	TaskRef         string `json:"-"`
	ParentNoteID    *int64 `json:"parent_note_id,omitempty" required:"false"`
	Part            string `json:"part,omitempty" required:"false"`
	RequestID       *int64 `json:"request_id,omitempty" required:"false"`
	LiveSnapshotID  *int64 `json:"live_snapshot_id,omitempty" required:"false"`
	TreeSHA         string `json:"tree_sha,omitempty" required:"false"`
	Repo            string `json:"repo,omitempty" required:"false"`
	FilePath        string `json:"file_path,omitempty" required:"false"`
	BlobOID         string `json:"blob_oid,omitempty" required:"false"`
	HunkHeader      string `json:"hunk_header,omitempty" required:"false"`
	HunkFingerprint string `json:"hunk_fingerprint,omitempty" required:"false"`
	LineKey         string `json:"line_key,omitempty" required:"false"`
	Body            string `json:"body"`
}

type UpdateOperatorHunkNoteInput struct {
	TaskRef string  `json:"-"`
	NoteID  int64   `json:"-"`
	Body    *string `json:"body,omitempty" required:"false"`
	Status  *string `json:"status,omitempty" required:"false"`
}

type DeleteOperatorHunkNoteResponse struct {
	Deleted bool  `json:"deleted"`
	ID      int64 `json:"id"`
}

type hunkNoteSnapshotState struct {
	requestID int64
	treeSHA   string
	fileBlobs map[string]string
}

type hunkNoteSnapshotKey struct {
	part, repo string
	requestID  int64
}

// requireOperatorHunkNoteAccess enforces 2D IFC private = project-human-only
// (admin/maintainer in remote mode, local operator in local mode) fail-closed
// before any storage lookup so unauthorized roles get no existence oracle.
func requireOperatorHunkNoteAccess(ctx context.Context) error {
	if !deskkit.PrincipalFromContext(ctx).CanReviewOrMerge() {
		return deskkit.Forbidden("Доступ к приватным заметкам ограничен ролями проекта.")
	}
	return nil
}

func (s *Services) withHunkNotesTx(ctx context.Context, taskRef string, readOnly bool, fn func(q *dbgen.Queries, projectID, taskID string) error) error {
	if err := requireOperatorHunkNoteAccess(ctx); err != nil {
		return err
	}
	if s == nil || s.DB == nil {
		return deskkit.Internal(deskkit.InternalAPIErrorMessage)
	}
	opts := pgx.TxOptions{}
	if readOnly {
		opts = pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	}
	return pgx.BeginTxFunc(ctx, s.DB, opts, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		projectID, taskID, err := resolveHunkNotesScope(ctx, q, s.Project, taskRef)
		if err != nil {
			return err
		}
		return fn(q, projectID, taskID)
	})
}

func sanitizeHunkNoteField(raw string) string {
	cleaned, _ := security.StripIngressUnicode(raw)
	return strings.TrimSpace(strings.TrimPrefix(cleaned, "\uFEFF"))
}

func auditHunkNoteFields(ctx context.Context, path string, fields ...string) error {
	if err := CheckNoSecrets(ctx, fields...); err != nil {
		return err
	}
	var nonEmpty []string
	for _, field := range fields {
		if strings.TrimSpace(field) != "" {
			nonEmpty = append(nonEmpty, field)
		}
	}
	if len(nonEmpty) == 0 {
		return nil
	}
	report, err := security.AuditText(ctx, path, strings.Join(nonEmpty, "\n"))
	if err != nil {
		return problem("Не удалось проверить текст на безопасность. Повторите попытку позже.")
	}
	if !report.OK || report.HighCount > 0 {
		seen := make(map[string]bool, len(report.Findings))
		rules := make([]string, 0, len(report.Findings))
		for _, f := range report.Findings {
			if id := strings.TrimSpace(f.RuleID); id != "" && !seen[id] {
				seen[id] = true
				rules = append(rules, id)
			}
		}
		slices.Sort(rules)
		if len(rules) == 0 {
			return problem("Текст отклонён проверкой безопасности.")
		}
		return problem(fmt.Sprintf("Текст отклонён проверкой безопасности (%s). Удалите недопустимые фрагменты.", strings.Join(rules, ", ")))
	}
	return nil
}

func validateHunkNoteAnchors(p dbgen.InsertOperatorHunkNoteParams) error {
	fp := p.FilePath
	if fp == "" || len([]rune(fp)) > maxHunkNoteFilePathRunes || strings.Contains(fp, "\x00") ||
		strings.Contains(fp, "..") || strings.HasPrefix(fp, "/") || strings.HasPrefix(fp, `\`) {
		return problem("Укажите корректный путь файла для заметки")
	}
	if len([]rune(p.Part)) > maxHunkNotePartRunes || p.Repo == "" || len([]rune(p.Repo)) > maxHunkNoteRepoRunes {
		return problem("Укажите корректные часть и репозиторий для заметки")
	}
	if (p.TreeSha != "" && !snapshotFullSHAPattern.MatchString(p.TreeSha)) ||
		(p.BlobOid != "" && !snapshotFullSHAPattern.MatchString(p.BlobOid)) ||
		(p.HunkFingerprint != "" && !hunkFingerprintPattern.MatchString(p.HunkFingerprint)) {
		return problem("Некорректные криптографические якоря (tree_sha, blob_oid или hunk_fingerprint) в заметке")
	}
	if len([]rune(p.HunkHeader)) > maxHunkNoteHeaderRunes || len([]rune(p.LineKey)) > maxHunkNoteLineKeyRunes {
		return problem("Слишком длинный hunk_header или line_key в заметке")
	}
	if p.LiveSnapshotID != nil && *p.LiveSnapshotID <= 0 {
		return problem("Некорректный live_snapshot_id в заметке")
	}
	return nil
}

func resolveHunkNotesScope(ctx context.Context, q *dbgen.Queries, repo, taskRef string) (string, string, error) {
	if strings.TrimSpace(repo) == "" {
		return "", "", deskkit.Conflict("Нет активного проекта.")
	}
	proj, err := q.GetProjectIdentity(ctx, repo)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", deskkit.Conflict("Проект не привязан к репозиторию.")
	}
	if err != nil {
		return "", "", err
	}
	taskID, err := resolveHunkNotesTaskID(ctx, q, taskRef)
	return proj.ProjectID, taskID, err
}

func resolveHunkNotesTaskID(ctx context.Context, q *dbgen.Queries, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", deskkit.NotFound("Задача не найдена")
	}
	if deskkit.IsUUID(ref) {
		row, err := q.WorkGetTaskForCloseByID(ctx, ref)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", deskkit.NotFound("Задача не найдена")
		}
		return row.ID, err
	}
	upper, numStr := strings.ToUpper(ref), ref
	if planning.IsTask(upper) {
		_, numStr, _ = strings.Cut(upper, "-")
	}
	num, err := strconv.Atoi(numStr)
	if err != nil || num <= 0 {
		return "", deskkit.NotFound("Задача не найдена")
	}
	num32 := int32(num)
	row, err := q.WorkGetTaskForCloseByNumber(ctx, &num32)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", deskkit.NotFound("Задача не найдена")
	}
	return row.ID, err
}

func loadHunkNoteForTask(ctx context.Context, q *dbgen.Queries, projectID, taskID string, noteID int64, notFoundMsg string) (dbgen.OperatorHunkNote, error) {
	row, err := q.GetOperatorHunkNote(ctx, dbgen.GetOperatorHunkNoteParams{ID: noteID, ProjectID: projectID})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.TaskID != taskID) {
		return dbgen.OperatorHunkNote{}, deskkit.NotFound(notFoundMsg)
	}
	return row, err
}

func parseSnapshotFileBlobs(raw json.RawMessage) map[string]string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var blobs map[string]string
	if err := json.Unmarshal(raw, &blobs); err != nil {
		return nil
	}
	return blobs
}

func loadLatestSnapshotState(ctx context.Context, q *dbgen.Queries, cache map[hunkNoteSnapshotKey]*hunkNoteSnapshotState, taskID, part, repo string, fallbackReqID *int64) (*hunkNoteSnapshotState, error) {
	key := hunkNoteSnapshotKey{part: part, repo: repo}
	if part == "" && fallbackReqID != nil {
		key.requestID = *fallbackReqID
	}
	if cached, ok := cache[key]; ok {
		return cached, nil
	}
	if part != "" {
		p := part
		row, err := q.GetLatestPartGitSnapshot(ctx, dbgen.GetLatestPartGitSnapshotParams{TaskID: taskID, Part: &p, Repo: repo})
		if err == nil {
			state := &hunkNoteSnapshotState{requestID: row.RequestID, treeSHA: strings.ToLower(strings.TrimSpace(row.TreeSha)), fileBlobs: parseSnapshotFileBlobs(row.FileBlobs)}
			cache[key] = state
			return state, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	if fallbackReqID != nil && *fallbackReqID > 0 {
		row, err := q.ReviewGitSnapshotGet(ctx, *fallbackReqID)
		if err == nil {
			state := &hunkNoteSnapshotState{requestID: row.RequestID, treeSHA: strings.ToLower(strings.TrimSpace(row.TreeSha)), fileBlobs: parseSnapshotFileBlobs(row.FileBlobs)}
			cache[key] = state
			return state, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	cache[key] = nil
	return nil, nil
}

func computeHunkNoteStale(row dbgen.OperatorHunkNote, snap *hunkNoteSnapshotState) (stale bool, currentBlob string, latestReqID *int64, latestTree string) {
	if snap == nil {
		return false, "", nil, ""
	}
	reqID := snap.requestID
	latestReqID, latestTree = &reqID, snap.treeSHA
	if row.BlobOid != "" {
		if cur, ok := snap.fileBlobs[row.FilePath]; ok {
			currentBlob = strings.ToLower(strings.TrimSpace(cur))
			return !strings.EqualFold(currentBlob, row.BlobOid), currentBlob, latestReqID, latestTree
		}
		if (row.RequestID != nil && *row.RequestID == snap.requestID) || (row.TreeSha != "" && snap.treeSHA != "" && strings.EqualFold(row.TreeSha, snap.treeSHA)) {
			return false, "", latestReqID, latestTree
		}
		return true, "", latestReqID, latestTree
	}
	if row.TreeSha != "" && snap.treeSHA != "" && !strings.EqualFold(row.TreeSha, snap.treeSHA) {
		return true, "", latestReqID, latestTree
	}
	return false, "", latestReqID, latestTree
}

func toOperatorHunkNoteDTO(ctx context.Context, q *dbgen.Queries, cache map[hunkNoteSnapshotKey]*hunkNoteSnapshotState, row dbgen.OperatorHunkNote) (OperatorHunkNote, error) {
	snap, err := loadLatestSnapshotState(ctx, q, cache, row.TaskID, row.Part, row.Repo, row.RequestID)
	if err != nil {
		return OperatorHunkNote{}, err
	}
	isStale, currentBlob, latestReqID, latestTreeSHA := computeHunkNoteStale(row, snap)
	return OperatorHunkNote{
		ID: row.ID, ParentNoteID: row.ParentNoteID, TaskID: row.TaskID, Part: row.Part,
		RequestID: row.RequestID, LiveSnapshotID: row.LiveSnapshotID, TreeSHA: row.TreeSha,
		Repo: row.Repo, FilePath: row.FilePath, BlobOID: row.BlobOid,
		HunkHeader: row.HunkHeader, HunkFingerprint: row.HunkFingerprint, LineKey: row.LineKey,
		AuthorID: row.AuthorID, Body: row.Body, Status: row.Status, PromotedCommentID: row.PromotedCommentID,
		Confidentiality: HunkNoteConfidentialityPrivate, Stale: isStale, CurrentBlobOID: currentBlob,
		LatestRequestID: latestReqID, LatestTreeSHA: latestTreeSHA, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}, nil
}

// ListOperatorHunkNotes returns private operator notes for a task with stale status
// computed deterministically from review_request_git_snapshot.file_blobs.
func (s *Services) ListOperatorHunkNotes(ctx context.Context, in ListOperatorHunkNotesInput) (OperatorHunkNotesListResponse, error) {
	if err := requireOperatorHunkNoteAccess(ctx); err != nil {
		return OperatorHunkNotesListResponse{}, err
	}
	status, part := strings.TrimSpace(in.Status), strings.TrimSpace(in.Part)
	if status != "" && status != HunkNoteStatusActive && status != HunkNoteStatusResolved && status != HunkNoteStatusPromoted {
		return OperatorHunkNotesListResponse{}, problem("Некорректный фильтр status для заметок")
	}
	if in.RequestID != nil && *in.RequestID <= 0 {
		return OperatorHunkNotesListResponse{}, problem("Некорректный фильтр request_id для заметок")
	}
	var resp OperatorHunkNotesListResponse
	err := s.withHunkNotesTx(ctx, in.TaskRef, true, func(q *dbgen.Queries, projectID, taskID string) error {
		var partArg, statusArg *string
		if part != "" {
			partArg = &part
		}
		if status != "" {
			statusArg = &status
		}
		rows, err := q.ListOperatorHunkNotesByTask(ctx, dbgen.ListOperatorHunkNotesByTaskParams{
			ProjectID: projectID, TaskID: taskID, Part: partArg, RequestID: in.RequestID, Status: statusArg,
		})
		if err != nil {
			return err
		}
		cache := make(map[hunkNoteSnapshotKey]*hunkNoteSnapshotState)
		notes := make([]OperatorHunkNote, 0, len(rows))
		for _, row := range rows {
			dto, err := toOperatorHunkNoteDTO(ctx, q, cache, row)
			if err != nil {
				return err
			}
			notes = append(notes, dto)
		}
		resp = OperatorHunkNotesListResponse{TaskID: taskID, Confidentiality: HunkNoteConfidentialityPrivate, Notes: notes}
		return nil
	})
	return resp, err
}

func firstNonEmptyStr(primary, fallback string) string {
	if primary != "" {
		return primary
	}
	return fallback
}

func inheritParentNoteAnchors(parent dbgen.OperatorHunkNote, p *dbgen.InsertOperatorHunkNoteParams) error {
	if p.FilePath != "" && p.FilePath != parent.FilePath {
		return problem("Ответ в треде должен относиться к тому же файлу")
	}
	p.FilePath = firstNonEmptyStr(p.FilePath, parent.FilePath)
	p.Part = firstNonEmptyStr(p.Part, parent.Part)
	p.Repo = firstNonEmptyStr(p.Repo, parent.Repo)
	p.TreeSha = firstNonEmptyStr(p.TreeSha, parent.TreeSha)
	p.BlobOid = firstNonEmptyStr(p.BlobOid, parent.BlobOid)
	p.HunkHeader = firstNonEmptyStr(p.HunkHeader, parent.HunkHeader)
	p.HunkFingerprint = firstNonEmptyStr(p.HunkFingerprint, parent.HunkFingerprint)
	p.LineKey = firstNonEmptyStr(p.LineKey, parent.LineKey)
	if p.RequestID == nil {
		p.RequestID = parent.RequestID
	}
	if p.LiveSnapshotID == nil {
		p.LiveSnapshotID = parent.LiveSnapshotID
	}
	return nil
}

func fillHunkNoteSnapshotAnchor(ctx context.Context, q *dbgen.Queries, p *dbgen.InsertOperatorHunkNoteParams) error {
	if p.TreeSha != "" && p.BlobOid != "" {
		return nil
	}
	var snap *hunkNoteSnapshotState
	if p.RequestID != nil && *p.RequestID > 0 {
		row, err := q.ReviewGitSnapshotGet(ctx, *p.RequestID)
		if err == nil {
			snap = &hunkNoteSnapshotState{requestID: row.RequestID, treeSHA: strings.ToLower(strings.TrimSpace(row.TreeSha)), fileBlobs: parseSnapshotFileBlobs(row.FileBlobs)}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	if snap == nil {
		var err error
		snap, err = loadLatestSnapshotState(ctx, q, map[hunkNoteSnapshotKey]*hunkNoteSnapshotState{}, p.TaskID, p.Part, p.Repo, p.RequestID)
		if err != nil || snap == nil {
			return err
		}
	}
	if p.TreeSha == "" && snapshotFullSHAPattern.MatchString(snap.treeSHA) {
		p.TreeSha = snap.treeSHA
	}
	if p.BlobOid == "" && snap.fileBlobs != nil {
		if cur := strings.ToLower(strings.TrimSpace(snap.fileBlobs[p.FilePath])); snapshotFullSHAPattern.MatchString(cur) {
			p.BlobOid = cur
		}
	}
	return nil
}

// CreateOperatorHunkNote creates a private operator note or threaded reply on a hunk.
func (s *Services) CreateOperatorHunkNote(ctx context.Context, in CreateOperatorHunkNoteInput) (OperatorHunkNote, error) {
	if err := requireOperatorHunkNoteAccess(ctx); err != nil {
		return OperatorHunkNote{}, err
	}
	body := sanitizeHunkNoteField(in.Body)
	if body == "" || len([]rune(body)) > maxHunkNoteBodyRunes {
		return OperatorHunkNote{}, problem("Заполните текст заметки (до 4000 символов)")
	}
	if (in.RequestID != nil && *in.RequestID <= 0) || (in.ParentNoteID != nil && *in.ParentNoteID <= 0) {
		return OperatorHunkNote{}, problem("Некорректный request_id или parent_note_id для заметки")
	}
	params := dbgen.InsertOperatorHunkNoteParams{
		ParentNoteID: in.ParentNoteID, Part: strings.TrimSpace(in.Part), RequestID: in.RequestID,
		LiveSnapshotID: in.LiveSnapshotID, TreeSha: strings.ToLower(strings.TrimSpace(in.TreeSHA)),
		Repo: strings.TrimSpace(in.Repo), FilePath: sanitizeHunkNoteField(in.FilePath),
		BlobOid: strings.ToLower(strings.TrimSpace(in.BlobOID)), HunkHeader: sanitizeHunkNoteField(in.HunkHeader),
		HunkFingerprint: strings.ToLower(strings.TrimSpace(in.HunkFingerprint)),
		LineKey:         sanitizeHunkNoteField(in.LineKey), AuthorID: currentActorID(ctx), Body: body,
	}
	var out OperatorHunkNote
	err := s.withHunkNotesTx(ctx, in.TaskRef, false, func(q *dbgen.Queries, projectID, taskID string) error {
		params.ProjectID, params.TaskID = projectID, taskID
		if in.ParentNoteID != nil {
			parent, err := loadHunkNoteForTask(ctx, q, projectID, taskID, *in.ParentNoteID, "Родительская заметка не найдена")
			if err != nil {
				return err
			}
			if err := inheritParentNoteAnchors(parent, &params); err != nil {
				return err
			}
		}
		if params.RequestID != nil {
			sub, err := q.AutonomyGetSubmitContext(ctx, *params.RequestID)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && sub.TaskID != taskID) {
				return deskkit.NotFound("Запрос ревью не найден")
			}
			if err != nil {
				return err
			}
			params.Part = firstNonEmptyStr(params.Part, strings.TrimSpace(sub.Part))
			params.Repo = firstNonEmptyStr(params.Repo, strings.TrimSpace(sub.Repo))
		}
		params.Repo = firstNonEmptyStr(params.Repo, strings.TrimSpace(s.Project))
		if err := validateHunkNoteAnchors(params); err != nil {
			return err
		}
		if err := auditHunkNoteFields(ctx, "operator_hunk_note", params.FilePath, params.LineKey, params.HunkHeader, params.Body); err != nil {
			return err
		}
		if err := fillHunkNoteSnapshotAnchor(ctx, q, &params); err != nil {
			return err
		}
		row, err := q.InsertOperatorHunkNote(ctx, params)
		if err != nil {
			return err
		}
		out, err = toOperatorHunkNoteDTO(ctx, q, map[hunkNoteSnapshotKey]*hunkNoteSnapshotState{}, row)
		return err
	})
	return out, err
}

// UpdateOperatorHunkNote edits body and/or active|resolved status of a non-promoted private note.
func (s *Services) UpdateOperatorHunkNote(ctx context.Context, in UpdateOperatorHunkNoteInput) (OperatorHunkNote, error) {
	if err := requireOperatorHunkNoteAccess(ctx); err != nil {
		return OperatorHunkNote{}, err
	}
	if in.NoteID <= 0 || (in.Body == nil && in.Status == nil) {
		return OperatorHunkNote{}, problem("Укажите корректный идентификатор и текст или статус заметки")
	}
	var bodyArg, statusArg *string
	if in.Body != nil {
		cleaned := sanitizeHunkNoteField(*in.Body)
		if cleaned == "" || len([]rune(cleaned)) > maxHunkNoteBodyRunes {
			return OperatorHunkNote{}, problem("Заполните текст заметки (до 4000 символов)")
		}
		if err := auditHunkNoteFields(ctx, "operator_hunk_note", cleaned); err != nil {
			return OperatorHunkNote{}, err
		}
		bodyArg = &cleaned
	}
	if in.Status != nil {
		st := strings.TrimSpace(*in.Status)
		if st == HunkNoteStatusPromoted {
			return OperatorHunkNote{}, problem("Для перевода заметки в комментарий ревью используйте явный promote")
		}
		if st != HunkNoteStatusActive && st != HunkNoteStatusResolved {
			return OperatorHunkNote{}, problem("Допустимые статусы заметки: active или resolved")
		}
		statusArg = &st
	}
	var out OperatorHunkNote
	err := s.withHunkNotesTx(ctx, in.TaskRef, false, func(q *dbgen.Queries, projectID, taskID string) error {
		existing, err := loadHunkNoteForTask(ctx, q, projectID, taskID, in.NoteID, "Заметка не найдена")
		if err != nil {
			return err
		}
		if existing.Status == HunkNoteStatusPromoted {
			return deskkit.Conflict("Продвинутая заметка недоступна для редактирования")
		}
		updated, err := q.UpdateOperatorHunkNote(ctx, dbgen.UpdateOperatorHunkNoteParams{
			ID: in.NoteID, ProjectID: projectID, Body: bodyArg, Status: statusArg,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return deskkit.Conflict("Продвинутая заметка недоступна для редактирования")
		}
		if err != nil {
			return err
		}
		out, err = toOperatorHunkNoteDTO(ctx, q, map[hunkNoteSnapshotKey]*hunkNoteSnapshotState{}, updated)
		return err
	})
	return out, err
}

// DeleteOperatorHunkNote deletes a private note (cascading replies while preserving review_diff_comment).
func (s *Services) DeleteOperatorHunkNote(ctx context.Context, taskRef string, noteID int64) (DeleteOperatorHunkNoteResponse, error) {
	if err := requireOperatorHunkNoteAccess(ctx); err != nil {
		return DeleteOperatorHunkNoteResponse{}, err
	}
	if noteID <= 0 {
		return DeleteOperatorHunkNoteResponse{}, problem("Некорректный идентификатор заметки")
	}
	err := s.withHunkNotesTx(ctx, taskRef, false, func(q *dbgen.Queries, projectID, taskID string) error {
		if _, err := loadHunkNoteForTask(ctx, q, projectID, taskID, noteID, "Заметка не найдена"); err != nil {
			return err
		}
		affected, err := q.DeleteOperatorHunkNote(ctx, dbgen.DeleteOperatorHunkNoteParams{ID: noteID, ProjectID: projectID})
		if err != nil {
			return err
		}
		if affected == 0 {
			return deskkit.NotFound("Заметка не найдена")
		}
		return nil
	})
	if err != nil {
		return DeleteOperatorHunkNoteResponse{}, err
	}
	return DeleteOperatorHunkNoteResponse{Deleted: true, ID: noteID}, nil
}
