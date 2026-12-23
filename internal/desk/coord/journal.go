package coord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/security"
)

const (
	defaultJournalListLimit = 50
	maxJournalListLimit     = 200
)

var ErrJournalEntryNotFound = errors.New("запись дневника координатора не найдена")

// EventPublisher emits coordinator events onto the project stream.
type EventPublisher interface {
	PublishEvent(deskkit.StreamEvent)
}

// Journal uses the caller's queries so chief notes share the active turn's database context.
type Journal struct {
	Queries          *dbgen.Queries
	Project, WorkDir string
	References       ReferenceVerifier
	Events           EventPublisher
}

type JournalListFilter struct {
	Kind       string
	PinnedOnly bool
	EntryDate  string
	DateFrom   string
	DateTo     string
	Query      string
	Task       string
	Paths      []string
	Limit      int
}

func (e Journal) List(ctx context.Context, f JournalListFilter) (CoordinatorJournalListResponse, error) {
	if e.Queries == nil {
		return CoordinatorJournalListResponse{}, errors.New("база данных не инициализирована")
	}
	kind := strings.ToLower(strings.TrimSpace(f.Kind))
	if kind != "" && !validDeskJournalKind(kind) {
		return CoordinatorJournalListResponse{}, deskkit.Problem(fmt.Sprintf("Недопустимый тип записи дневника %q", kind))
	}
	dateExact, err := parseOptionalJournalDate(f.EntryDate)
	if err != nil {
		return CoordinatorJournalListResponse{}, err
	}
	dateFrom, err := parseOptionalJournalDate(f.DateFrom)
	if err != nil {
		return CoordinatorJournalListResponse{}, err
	}
	dateTo, err := parseOptionalJournalDate(f.DateTo)
	if err != nil {
		return CoordinatorJournalListResponse{}, err
	}
	if strings.TrimSpace(f.Query) == JournalRetrospectiveQuery {
		f.Kind, f.EntryDate, f.DateFrom, f.DateTo = kind, dateExact, dateFrom, dateTo
		return e.listRetrospectiveCandidates(ctx, f, time.Now().UTC())
	}
	if strings.TrimSpace(f.Task) != "" || len(f.Paths) > 0 || kind == JournalKindChronicleNote {
		return e.listChronicleAsJournalResponse(ctx, f)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = defaultJournalListLimit
	}
	limit = min(limit, maxJournalListLimit)
	query := strings.TrimSpace(f.Query)

	rows, err := e.Queries.CoordinatorJournalList(ctx, dbgen.CoordinatorJournalListParams{
		KindFilter: kind, PinnedOnly: f.PinnedOnly, EntryDateFilter: dateExact,
		DateFrom: dateFrom, DateTo: dateTo, SearchQuery: query, RowLimit: int32(limit),
	})
	if err != nil {
		return CoordinatorJournalListResponse{}, err
	}
	total, err := e.Queries.CoordinatorJournalCount(ctx, dbgen.CoordinatorJournalCountParams{
		KindFilter: kind, PinnedOnly: f.PinnedOnly, EntryDateFilter: dateExact,
		DateFrom: dateFrom, DateTo: dateTo, SearchQuery: query,
	})
	if err != nil {
		return CoordinatorJournalListResponse{}, err
	}
	out := make([]CoordinatorJournalEntryView, 0, len(rows))
	for _, r := range rows {
		if r.Confidentiality == coordinator.IntakeConfidentialityPublic {
			out = append(out, mapJournalListRow(r))
		}
	}
	return CoordinatorJournalListResponse{Entries: out, Total: int(total)}, nil
}

func (e Journal) Get(ctx context.Context, id int64) (CoordinatorJournalEntryView, error) {
	if e.Queries == nil {
		return CoordinatorJournalEntryView{}, errors.New("база данных не инициализирована")
	}
	if id <= 0 {
		return CoordinatorJournalEntryView{}, ErrJournalEntryNotFound
	}
	row, err := e.Queries.CoordinatorJournalGetByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.Confidentiality != coordinator.IntakeConfidentialityPublic) {
		return CoordinatorJournalEntryView{}, ErrJournalEntryNotFound
	}
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	return mapJournalRow(row.ID, row.EntryDate, row.Kind, row.Title, row.BodyMarkdown, row.FactsJson, row.RefsJson, row.SkillSha, row.TurnID, row.Confidentiality, row.Pinned, row.CreatedAt, row.UpdatedAt), nil
}

func (e Journal) CreateOperatorNote(ctx context.Context, req CoordinatorJournalNoteRequest) (CoordinatorJournalEntryView, error) {
	if e.Queries == nil {
		return CoordinatorJournalEntryView{}, errors.New("база данных не инициализирована")
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = coordinator.JournalKindOperatorNote
	}
	if kind != coordinator.JournalKindOperatorNote && kind != coordinator.JournalKindNote {
		return CoordinatorJournalEntryView{}, deskkit.Problem("Для ручной записи разрешены только типы operator_note и note")
	}
	entryDate, err := normalizeJournalDate(req.EntryDate)
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	title, body, refs, err := e.sanitizeAndValidateJournalContent(ctx, req.Title, req.BodyMarkdown, req.Confidentiality, req.Refs, "Заметка оператора")
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	return e.insertAndMirrorJournalEntry(ctx, entryDate, kind, title, body, map[string]any{}, refs, e.computeProjectSkillSHA(), nil, req.Pinned)
}

func (e Journal) SetPinned(ctx context.Context, id int64, pinned bool) (CoordinatorJournalEntryView, error) {
	if e.Queries == nil {
		return CoordinatorJournalEntryView{}, errors.New("база данных не инициализирована")
	}
	if id <= 0 {
		return CoordinatorJournalEntryView{}, ErrJournalEntryNotFound
	}
	row, err := e.Queries.CoordinatorJournalSetPinned(ctx, dbgen.CoordinatorJournalSetPinnedParams{ID: id, Pinned: pinned})
	if errors.Is(err, pgx.ErrNoRows) {
		return CoordinatorJournalEntryView{}, ErrJournalEntryNotFound
	}
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	if mirrorErr := e.syncJournalDateMirror(ctx, row.EntryDate); mirrorErr != nil {
		return CoordinatorJournalEntryView{}, mirrorErr
	}
	rev, _ := e.Queries.GetDeskRev(ctx)
	if e.Events != nil {
		e.Events.PublishEvent(deskkit.StreamEvent{Rev: rev, Kind: "coordinator_journal", Request: row.ID, Private: false})
	}
	return mapJournalRow(row.ID, row.EntryDate, row.Kind, row.Title, row.BodyMarkdown, row.FactsJson, row.RefsJson, row.SkillSha, row.TurnID, row.Confidentiality, row.Pinned, row.CreatedAt, row.UpdatedAt), nil
}

func (e Journal) RecordTurnNote(ctx context.Context, turnID int64, rawNote *coordinator.ChiefJournalNote) error {
	if rawNote == nil {
		return nil
	}
	validated, err := coordinator.ValidateChiefJournalNote(rawNote)
	if err != nil || validated == nil {
		return err
	}
	title, body, refs, err := e.sanitizeAndValidateJournalContent(ctx, validated.Title, validated.BodyMarkdown, coordinator.IntakeConfidentialityPublic, validated.Refs, "Попутная заметка Шефа")
	if err != nil {
		return err
	}
	entryDate := time.Now().UTC().Format("2006-01-02")
	tid := turnID
	_, err = e.insertAndMirrorJournalEntry(ctx, entryDate, coordinator.JournalKindNote, title, body, map[string]any{}, refs, e.computeProjectSkillSHA(), &tid, validated.Pinned)
	return err
}

func JournalContext(ctx context.Context, q *dbgen.Queries) []coordinator.ChiefJournalContext {
	if q == nil {
		return nil
	}
	pinnedRows, errP := q.CoordinatorJournalListPinned(ctx, 32)
	recentRows, errR := q.CoordinatorJournalListRecent(ctx, 16)
	if errP != nil && errR != nil {
		return nil
	}
	toCtx := func(id int64, date, kind, title, body string, refsRaw json.RawMessage, conf string, pinned bool) coordinator.ChiefJournalContext {
		return coordinator.ChiefJournalContext{
			ID: id, EntryDate: date, Kind: kind, Title: title,
			Summary: body, Refs: decodeJournalRefs(refsRaw), Pinned: pinned, Confidentiality: conf,
		}
	}
	pinned := make([]coordinator.ChiefJournalContext, 0, len(pinnedRows))
	for _, r := range pinnedRows {
		pinned = append(pinned, toCtx(r.ID, r.EntryDate, r.Kind, r.Title, r.BodyMarkdown, r.RefsJson, r.Confidentiality, r.Pinned))
	}
	recent := make([]coordinator.ChiefJournalContext, 0, len(recentRows))
	for _, r := range recentRows {
		if r.Kind == JournalKindChronicleNote && !r.Pinned {
			continue
		}
		recent = append(recent, toCtx(r.ID, r.EntryDate, r.Kind, r.Title, r.BodyMarkdown, r.RefsJson, r.Confidentiality, r.Pinned))
	}
	return coordinator.SelectJournalPacketEntries(pinned, recent, coordinator.MaxChiefJournalPacketBytes)
}

func (e Journal) insertAndMirrorJournalEntry(
	ctx context.Context, entryDate, kind, title, body string,
	facts map[string]any, refs []string, skillSHA string, turnID *int64, pinned bool,
) (CoordinatorJournalEntryView, error) {
	if facts == nil {
		facts = map[string]any{}
	}
	if refs == nil {
		refs = []string{}
	}
	factsRaw, err := json.Marshal(facts)
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	refsRaw, err := json.Marshal(refs)
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	inserted, err := e.Queries.CoordinatorJournalInsert(ctx, dbgen.CoordinatorJournalInsertParams{
		EntryDate: entryDate, Kind: kind, Title: title, BodyMarkdown: body,
		FactsJson: factsRaw, RefsJson: refsRaw, SkillSha: skillSHA, TurnID: turnID, Pinned: pinned,
	})
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	if err := e.syncJournalDateMirror(ctx, inserted.EntryDate); err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	rev, _ := e.Queries.GetDeskRev(ctx)
	if e.Events != nil {
		e.Events.PublishEvent(deskkit.StreamEvent{Rev: rev, Kind: "coordinator_journal", Request: inserted.ID, Private: false})
	}
	return mapJournalRow(inserted.ID, inserted.EntryDate, inserted.Kind, inserted.Title, inserted.BodyMarkdown, inserted.FactsJson, inserted.RefsJson, inserted.SkillSha, inserted.TurnID, inserted.Confidentiality, inserted.Pinned, inserted.CreatedAt, inserted.UpdatedAt), nil
}

func (e Journal) sanitizeAndValidateJournalContent(
	ctx context.Context, rawTitle, rawBody, confidentiality string, explicitRefs []string, defaultTitle string,
) (string, string, []string, error) {
	if conf := strings.TrimSpace(confidentiality); conf != "" && !strings.EqualFold(conf, coordinator.IntakeConfidentialityPublic) {
		return "", "", nil, deskkit.Problem("Дневник координатора принимает только публичные записи (confidentiality=public)")
	}
	cleanTitle, _ := security.StripIngressUnicode(strings.TrimSpace(rawTitle))
	cleanBody, _ := security.StripIngressUnicode(strings.TrimSpace(rawBody))
	if cleanBody == "" {
		return "", "", nil, deskkit.Problem("Текст записи дневника (body_markdown) не может быть пустым")
	}
	if cleanTitle == "" {
		cleanTitle = defaultTitle
	}
	rep, err := security.AuditText(ctx, "coordinator_journal", cleanTitle+"\n"+cleanBody)
	if err != nil {
		return "", "", nil, deskkit.Problem("Ошибка IFC-аудита записи дневника (fail-closed)")
	}
	if rep.HighCount > 0 {
		rules := make([]string, 0, rep.HighCount)
		for _, f := range rep.Findings {
			if f.Severity == security.SeverityHigh {
				rules = append(rules, f.RuleID)
			}
		}
		return "", "", nil, deskkit.Problem(fmt.Sprintf("Запись дневника отклонена IFC-аудитом (%s)", strings.Join(rules, ", ")))
	}
	redTitle, _, err := security.Redact(ctx, cleanTitle)
	if err != nil {
		return "", "", nil, deskkit.Problem("Ошибка очистки секретов заголовка дневника (fail-closed)")
	}
	redBody, _, err := security.Redact(ctx, cleanBody)
	if err != nil {
		return "", "", nil, deskkit.Problem("Ошибка очистки секретов текста дневника (fail-closed)")
	}
	if coordinator.ContainsLLMConfidencePct(redTitle + "\n" + redBody) {
		return "", "", nil, deskkit.Problem("Запись дневника содержит запрещённые проценты уверенности LLM")
	}
	refs := mergeJournalRefs(explicitRefs, coordinator.ExtractVerifiableRefs([]string{redTitle, redBody}))
	for _, ref := range refs {
		if err := e.verifyJournalRef(ctx, ref); err != nil {
			return "", "", nil, deskkit.Problem(fmt.Sprintf("Неподтверждённая ссылка %q в дневнике: %v", ref, err))
		}
	}
	return redTitle, redBody, refs, nil
}

func (e Journal) verifyJournalRef(ctx context.Context, rawRef string) error {
	ref := strings.TrimSpace(rawRef)
	if ref == "" {
		return errors.New("пустая ссылка")
	}
	if kind, val, ok := SplitVerifiableRef(ref); ok {
		switch kind {
		case "letter", "letter_id":
			id, err := strconv.ParseInt(val, 10, 64)
			if err != nil || id <= 0 {
				return errors.New("некорректный letter_id")
			}
			priv, err := e.Queries.WorkGetLetterPrivate(ctx, id)
			if err != nil {
				return errors.New("письмо не найдено в БД")
			}
			if priv {
				return errors.New("ссылка на приватное письмо запрещена (IFC)")
			}
			return nil
		case "claim", "claim_id":
			conf, err := e.Queries.ClaimGetConfidentiality(ctx, val)
			if err != nil {
				return errors.New("claim не найден в БД")
			}
			if strings.EqualFold(strings.TrimSpace(conf), coordinator.IntakeConfidentialityPrivate) {
				return errors.New("ссылка на приватный claim запрещена (IFC)")
			}
			return nil
		case "intake", "intake_id", "intake_job_id":
			if id, err := strconv.ParseInt(val, 10, 64); err == nil && id > 0 {
				job, err := e.Queries.CoordinatorIntakeGetJobByID(ctx, id)
				if err != nil {
					return errors.New("intake job не найден в БД")
				}
				if strings.EqualFold(strings.TrimSpace(job.Confidentiality), coordinator.IntakeConfidentialityPrivate) {
					return errors.New("ссылка на приватный intake запрещена (IFC)")
				}
				return nil
			}
		case "friction", "friction_id":
			ok, err := e.Queries.CoordinatorJournalFrictionExists(ctx, val)
			if err != nil || !ok {
				return errors.New("подтверждённый friction-кластер не найден в БД")
			}
			return nil
		}
	}
	return e.References.VerifySingleActionCardRef(ctx, e.Queries, ref)
}

func (e Journal) listChronicleAsJournalResponse(ctx context.Context, f JournalListFilter) (CoordinatorJournalListResponse, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = defaultJournalListLimit
	}
	limit = min(limit, maxJournalListLimit)
	rows, err := e.Queries.CoordinatorJournalListChronicleForContext(ctx, dbgen.CoordinatorJournalListChronicleForContextParams{
		TaskKey: normalizeChronicleTaskKey(f.Task), PinnedOnly: f.PinnedOnly,
		SearchQuery: strings.TrimSpace(f.Query), RowLimit: int32(limit),
	})
	if err != nil {
		return CoordinatorJournalListResponse{}, err
	}
	wantPaths, _ := NormalizeChroniclePaths(f.Paths)
	out := make([]CoordinatorJournalEntryView, 0, len(rows))
	for _, r := range rows {
		paths := decodeChroniclePaths(r.PathsJson)
		if len(wantPaths) > 0 && !chroniclePathsOverlap(paths, wantPaths) {
			continue
		}
		freshness := EvaluateChronicleFreshnessContext(ctx, ChronicleFreshnessInput{
			WorkDir: e.WorkDir, Paths: paths, CommitSHA: r.CommitSha,
			SourceInputsDigest: r.SourceInputsDigest, CreatedAt: r.CreatedAt, Pinned: r.Pinned,
		})
		view := mapJournalRow(r.ID, r.EntryDate, r.Kind, r.Title, r.BodyMarkdown, r.FactsJson, r.RefsJson, r.SkillSha, r.TurnID, r.Confidentiality, r.Pinned, r.CreatedAt, r.UpdatedAt)
		if view.FactsJSON == nil {
			view.FactsJSON = map[string]any{}
		}
		view.FactsJSON["task_key"], view.FactsJSON["part_key"] = r.TaskKey, r.PartKey
		view.FactsJSON["run_id"], view.FactsJSON["author_role"] = r.RunID, r.AuthorRole
		view.FactsJSON["paths"], view.FactsJSON["commit_sha"] = paths, r.CommitSha
		view.FactsJSON["blob_sha256"], view.FactsJSON["epistemic_class"] = r.BlobSha256, r.EpistemicClass
		view.FactsJSON["freshness"] = freshness
		out = append(out, view)
	}
	return CoordinatorJournalListResponse{Entries: out, Total: len(out)}, nil
}

func decodeChroniclePaths(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var out []string
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

func chroniclePathsOverlap(entryPaths, queryPaths []string) bool {
	for _, ep := range entryPaths {
		for _, qp := range queryPaths {
			if ep == qp || strings.HasPrefix(ep, strings.TrimSuffix(qp, "/")+"/") || strings.HasPrefix(qp, strings.TrimSuffix(ep, "/")+"/") {
				return true
			}
		}
	}
	return false
}

// CreateChronicleNote validates, sanitizes, and persists a chronicle_note into coordinator_journal.
func (e Journal) CreateChronicleNote(ctx context.Context, req ChronicleWriteRequest) (ChronicleEntryView, error) {
	if e.Queries == nil {
		return ChronicleEntryView{}, errors.New("база данных не инициализирована")
	}
	entryDate, err := normalizeJournalDate(req.EntryDate)
	if err != nil {
		return ChronicleEntryView{}, err
	}
	clean, err := e.prepareChronicleNote(ctx, req)
	if err != nil {
		return ChronicleEntryView{}, err
	}
	if clean.SourceInputsDigest == "" && len(clean.Paths) > 0 && strings.TrimSpace(e.WorkDir) != "" {
		clean.SourceInputsDigest = ComputeChronicleSourceInputsDigest(e.WorkDir, clean.Paths)
	}
	facts := clean.FactsJSON
	if facts == nil {
		facts = map[string]any{}
	}
	factsRaw, err := json.Marshal(facts)
	if err != nil {
		return ChronicleEntryView{}, err
	}
	refsRaw, err := json.Marshal(clean.Refs)
	if err != nil {
		return ChronicleEntryView{}, err
	}
	pathsRaw, err := json.Marshal(clean.Paths)
	if err != nil {
		return ChronicleEntryView{}, err
	}
	inserted, err := e.Queries.CoordinatorJournalInsertChronicle(ctx, dbgen.CoordinatorJournalInsertChronicleParams{
		EntryDate: entryDate, Title: clean.Title, BodyMarkdown: clean.BodyMarkdown,
		FactsJson: factsRaw, RefsJson: refsRaw, SkillSha: e.computeProjectSkillSHA(),
		Pinned: clean.Pinned, TaskKey: clean.TaskKey, PartKey: clean.PartKey,
		RunID: clean.RunID, AuthorRole: clean.AuthorRole, PathsJson: pathsRaw,
		CommitSha: clean.CommitSHA, SourceInputsDigest: clean.SourceInputsDigest,
		BlobSha256: clean.BlobSHA256, EpistemicClass: clean.EpistemicClass,
	})
	if err != nil {
		return ChronicleEntryView{}, err
	}
	if err := e.syncJournalDateMirror(ctx, inserted.EntryDate); err != nil {
		return ChronicleEntryView{}, err
	}
	rev, _ := e.Queries.GetDeskRev(ctx)
	if e.Events != nil {
		e.Events.PublishEvent(deskkit.StreamEvent{Rev: rev, Kind: "coordinator_journal", Request: inserted.ID, Private: false})
	}
	return mapChronicleInsertRow(ctx, inserted, e.WorkDir), nil
}

func (e Journal) prepareChronicleNote(ctx context.Context, req ChronicleWriteRequest) (ChronicleEntryInput, error) {
	clean, err := SanitizeChronicleInput(ctx, req)
	if err != nil {
		return ChronicleEntryInput{}, err
	}
	clean.Refs = mergeJournalRefs(clean.Refs, coordinator.ExtractVerifiableRefs([]string{clean.Title, clean.BodyMarkdown}))
	if clean.TaskKey != "" {
		clean.Refs = mergeJournalRefs(clean.Refs, []string{clean.TaskKey})
	}
	for _, ref := range clean.Refs {
		if err := e.verifyJournalRef(ctx, ref); err != nil {
			return ChronicleEntryInput{}, deskkit.Problem(fmt.Sprintf("Неподтверждённая ссылка %q в chronicle_note: %v", ref, err))
		}
	}
	return clean, nil
}

func mapChronicleInsertRow(ctx context.Context, r dbgen.CoordinatorJournalInsertChronicleRow, workDir string) ChronicleEntryView {
	var facts map[string]any
	if len(r.FactsJson) > 2 {
		_ = json.Unmarshal(r.FactsJson, &facts)
	}
	paths := decodeChroniclePaths(r.PathsJson)
	freshness := EvaluateChronicleFreshnessContext(ctx, ChronicleFreshnessInput{
		WorkDir: workDir, Paths: paths, CommitSHA: r.CommitSha,
		SourceInputsDigest: r.SourceInputsDigest, CreatedAt: r.CreatedAt, Pinned: r.Pinned,
	})
	return ChronicleEntryView{
		ID: r.ID, EntryDate: r.EntryDate, Kind: r.Kind, Title: r.Title, BodyMarkdown: r.BodyMarkdown,
		TaskKey: r.TaskKey, PartKey: r.PartKey, RunID: r.RunID, AuthorRole: r.AuthorRole,
		Paths: paths, CommitSHA: r.CommitSha, SourceInputsDigest: r.SourceInputsDigest,
		BlobSHA256: r.BlobSha256, EpistemicClass: r.EpistemicClass, Freshness: freshness,
		FactsJSON: facts, RefsJSON: decodeJournalRefs(r.RefsJson), SkillSHA: r.SkillSha,
		Confidentiality: r.Confidentiality, Pinned: r.Pinned, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}
