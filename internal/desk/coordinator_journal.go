package desk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/security"
)

const (
	defaultJournalListLimit = 50
	maxJournalListLimit     = 200
)

var errJournalEntryNotFound = errors.New("запись дневника координатора не найдена")

type journalListFilter struct {
	Kind       string
	PinnedOnly bool
	EntryDate  string
	DateFrom   string
	DateTo     string
	Query      string
	Limit      int
}

func (e *deskChiefEngine) listJournalEntries(ctx context.Context, f journalListFilter) (CoordinatorJournalListResponse, error) {
	if e.app == nil || e.app.db == nil {
		return CoordinatorJournalListResponse{}, errors.New("база данных не инициализирована")
	}
	kind := strings.ToLower(strings.TrimSpace(f.Kind))
	if kind != "" && !coordinator.ValidJournalKind(kind) {
		return CoordinatorJournalListResponse{}, problem(fmt.Sprintf("Недопустимый тип записи дневника %q", kind))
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
	limit := f.Limit
	if limit <= 0 {
		limit = defaultJournalListLimit
	}
	limit = min(limit, maxJournalListLimit)
	query := strings.TrimSpace(f.Query)

	q := dbgen.New(e.app.db)
	rows, err := q.CoordinatorJournalList(ctx, dbgen.CoordinatorJournalListParams{
		KindFilter: kind, PinnedOnly: f.PinnedOnly, EntryDateFilter: dateExact,
		DateFrom: dateFrom, DateTo: dateTo, SearchQuery: query, RowLimit: int32(limit),
	})
	if err != nil {
		return CoordinatorJournalListResponse{}, err
	}
	total, err := q.CoordinatorJournalCount(ctx, dbgen.CoordinatorJournalCountParams{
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

func (e *deskChiefEngine) getJournalEntry(ctx context.Context, id int64) (CoordinatorJournalEntryView, error) {
	if e.app == nil || e.app.db == nil {
		return CoordinatorJournalEntryView{}, errors.New("база данных не инициализирована")
	}
	if id <= 0 {
		return CoordinatorJournalEntryView{}, errJournalEntryNotFound
	}
	row, err := dbgen.New(e.app.db).CoordinatorJournalGetByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.Confidentiality != coordinator.IntakeConfidentialityPublic) {
		return CoordinatorJournalEntryView{}, errJournalEntryNotFound
	}
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	return mapJournalRow(row.ID, row.EntryDate, row.Kind, row.Title, row.BodyMarkdown, row.FactsJson, row.RefsJson, row.SkillSha, row.TurnID, row.Confidentiality, row.Pinned, row.CreatedAt, row.UpdatedAt), nil
}

func (e *deskChiefEngine) createOperatorJournalNote(ctx context.Context, req CoordinatorJournalNoteRequest) (CoordinatorJournalEntryView, error) {
	if e.app == nil || e.app.db == nil {
		return CoordinatorJournalEntryView{}, errors.New("база данных не инициализирована")
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = coordinator.JournalKindOperatorNote
	}
	if kind != coordinator.JournalKindOperatorNote && kind != coordinator.JournalKindNote {
		return CoordinatorJournalEntryView{}, problem("Для ручной записи разрешены только типы operator_note и note")
	}
	entryDate, err := normalizeJournalDate(req.EntryDate)
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	q := dbgen.New(e.app.db)
	title, body, refs, err := e.sanitizeAndValidateJournalContent(ctx, q, req.Title, req.BodyMarkdown, req.Confidentiality, req.Refs, "Заметка оператора")
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	return e.insertAndMirrorJournalEntry(ctx, q, entryDate, kind, title, body, map[string]any{}, refs, e.computeProjectSkillSHA(), nil, req.Pinned)
}

func (e *deskChiefEngine) setJournalEntryPinned(ctx context.Context, id int64, pinned bool) (CoordinatorJournalEntryView, error) {
	if e.app == nil || e.app.db == nil {
		return CoordinatorJournalEntryView{}, errors.New("база данных не инициализирована")
	}
	if id <= 0 {
		return CoordinatorJournalEntryView{}, errJournalEntryNotFound
	}
	q := dbgen.New(e.app.db)
	row, err := q.CoordinatorJournalSetPinned(ctx, dbgen.CoordinatorJournalSetPinnedParams{ID: id, Pinned: pinned})
	if errors.Is(err, pgx.ErrNoRows) {
		return CoordinatorJournalEntryView{}, errJournalEntryNotFound
	}
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	if mirrorErr := e.syncJournalDateMirror(ctx, q, row.EntryDate); mirrorErr != nil {
		return CoordinatorJournalEntryView{}, mirrorErr
	}
	rev, _ := q.GetDeskRev(ctx)
	e.app.publishEvent(StreamEvent{Rev: rev, Kind: "coordinator_journal", Request: row.ID, Private: false})
	return mapJournalRow(row.ID, row.EntryDate, row.Kind, row.Title, row.BodyMarkdown, row.FactsJson, row.RefsJson, row.SkillSha, row.TurnID, row.Confidentiality, row.Pinned, row.CreatedAt, row.UpdatedAt), nil
}

func (e *deskChiefEngine) generateJournalDigest(ctx context.Context, req CoordinatorJournalDigestRequest) (CoordinatorJournalEntryView, error) {
	if e.app == nil || e.app.db == nil {
		return CoordinatorJournalEntryView{}, errors.New("база данных не инициализирована")
	}
	entryDate, err := normalizeJournalDate(req.EntryDate)
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = coordinator.JournalKindDailyDigest
	}
	if kind != coordinator.JournalKindDailyDigest && kind != coordinator.JournalKindWaveSummary {
		return CoordinatorJournalEntryView{}, problem("Для генерации итога разрешены только типы daily_digest и wave_summary")
	}
	q := dbgen.New(e.app.db)
	_ = q.CoordinatorEnsureSettings(ctx)
	facts, factRefs, skillSHA, err := e.collectDailyJournalFacts(ctx, q, entryDate)
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	factsBytes, _ := json.Marshal(facts)
	cs, _ := q.CoordinatorChiefGetSettings(ctx)
	profileID, profile := e.resolveJournalDigestProfile(cs, req.ProfileID)
	prompt := coordinator.BuildJournalDigestPrompt(entryDate, kind, factsBytes)

	execRes, execErr := e.resolveExecutor().ExecuteTurn(ctx, coordinator.ChiefExecRequest{
		ProfileID: profileID, Profile: profile, WorkDir: e.projectWorkDir(),
		Prompt: prompt, ResumeSessionID: "", Ephemeral: true, Timeout: e.app.coordinatorEngine().executionConfig().ChiefExecutionTimeout(),
	})
	var digestTitle, digestBody string
	var digestRefs []string
	if execErr != nil {
		if !errors.Is(execErr, exec.ErrNotFound) {
			return CoordinatorJournalEntryView{}, problem(fmt.Sprintf("Не удалось сформировать итог дня через %s: %v", profileID, execErr))
		}
		digestTitle, digestBody = buildFactualDigestFallback(entryDate, kind, facts)
		digestRefs = factRefs
		facts["digest_fallback"] = true
	} else {
		parsed, parseErr := coordinator.ParseJournalDigestOutput(execRes.Output)
		if parseErr != nil {
			return CoordinatorJournalEntryView{}, problem(parseErr.Error())
		}
		digestTitle, digestBody, digestRefs = parsed.Title, parsed.BodyMarkdown, mergeJournalRefs(parsed.Refs, factRefs)
	}
	facts["digest_profile"] = profileID
	cleanTitle, cleanBody, verifiedRefs, err := e.sanitizeAndValidateJournalContent(ctx, q, digestTitle, digestBody, coordinator.IntakeConfidentialityPublic, digestRefs, "Итог дня "+entryDate)
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	return e.insertAndMirrorJournalEntry(ctx, q, entryDate, kind, cleanTitle, cleanBody, facts, verifiedRefs, skillSHA, nil, false)
}

func (e *deskChiefEngine) recordChiefTurnJournalNote(ctx context.Context, q *dbgen.Queries, turnID int64, rawNote *coordinator.ChiefJournalNote) error {
	if rawNote == nil {
		return nil
	}
	validated, err := coordinator.ValidateChiefJournalNote(rawNote)
	if err != nil || validated == nil {
		return err
	}
	title, body, refs, err := e.sanitizeAndValidateJournalContent(ctx, q, validated.Title, validated.BodyMarkdown, coordinator.IntakeConfidentialityPublic, validated.Refs, "Попутная заметка Шефа")
	if err != nil {
		return err
	}
	entryDate := time.Now().UTC().Format("2006-01-02")
	tid := turnID
	_, err = e.insertAndMirrorJournalEntry(ctx, q, entryDate, coordinator.JournalKindNote, title, body, map[string]any{}, refs, e.computeProjectSkillSHA(), &tid, validated.Pinned)
	return err
}

func (e *deskChiefEngine) loadJournalContextForPacket(ctx context.Context, q *dbgen.Queries) []coordinator.ChiefJournalContext {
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
		recent = append(recent, toCtx(r.ID, r.EntryDate, r.Kind, r.Title, r.BodyMarkdown, r.RefsJson, r.Confidentiality, r.Pinned))
	}
	return coordinator.SelectJournalPacketEntries(pinned, recent, coordinator.MaxChiefJournalPacketBytes)
}

func (e *deskChiefEngine) insertAndMirrorJournalEntry(
	ctx context.Context, q *dbgen.Queries, entryDate, kind, title, body string,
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
	inserted, err := q.CoordinatorJournalInsert(ctx, dbgen.CoordinatorJournalInsertParams{
		EntryDate: entryDate, Kind: kind, Title: title, BodyMarkdown: body,
		FactsJson: factsRaw, RefsJson: refsRaw, SkillSha: skillSHA, TurnID: turnID, Pinned: pinned,
	})
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	if err := e.syncJournalDateMirror(ctx, q, inserted.EntryDate); err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	rev, _ := q.GetDeskRev(ctx)
	e.app.publishEvent(StreamEvent{Rev: rev, Kind: "coordinator_journal", Request: inserted.ID, Private: false})
	return mapJournalRow(inserted.ID, inserted.EntryDate, inserted.Kind, inserted.Title, inserted.BodyMarkdown, inserted.FactsJson, inserted.RefsJson, inserted.SkillSha, inserted.TurnID, inserted.Confidentiality, inserted.Pinned, inserted.CreatedAt, inserted.UpdatedAt), nil
}

func (e *deskChiefEngine) sanitizeAndValidateJournalContent(
	ctx context.Context, q *dbgen.Queries, rawTitle, rawBody, confidentiality string, explicitRefs []string, defaultTitle string,
) (string, string, []string, error) {
	if conf := strings.TrimSpace(confidentiality); conf != "" && !strings.EqualFold(conf, coordinator.IntakeConfidentialityPublic) {
		return "", "", nil, problem("Дневник координатора принимает только публичные записи (confidentiality=public)")
	}
	cleanTitle, _ := security.StripIngressUnicode(strings.TrimSpace(rawTitle))
	cleanBody, _ := security.StripIngressUnicode(strings.TrimSpace(rawBody))
	if cleanBody == "" {
		return "", "", nil, problem("Текст записи дневника (body_markdown) не может быть пустым")
	}
	if cleanTitle == "" {
		cleanTitle = defaultTitle
	}
	rep, err := security.AuditText(ctx, "coordinator_journal", cleanTitle+"\n"+cleanBody)
	if err != nil {
		return "", "", nil, problem("Ошибка IFC-аудита записи дневника (fail-closed)")
	}
	if rep.HighCount > 0 {
		rules := make([]string, 0, rep.HighCount)
		for _, f := range rep.Findings {
			if f.Severity == security.SeverityHigh {
				rules = append(rules, f.RuleID)
			}
		}
		return "", "", nil, problem(fmt.Sprintf("Запись дневника отклонена IFC-аудитом (%s)", strings.Join(rules, ", ")))
	}
	redTitle, _, err := security.Redact(ctx, cleanTitle)
	if err != nil {
		return "", "", nil, problem("Ошибка очистки секретов заголовка дневника (fail-closed)")
	}
	redBody, _, err := security.Redact(ctx, cleanBody)
	if err != nil {
		return "", "", nil, problem("Ошибка очистки секретов текста дневника (fail-closed)")
	}
	if coordinator.ContainsLLMConfidencePct(redTitle + "\n" + redBody) {
		return "", "", nil, problem("Запись дневника содержит запрещённые проценты уверенности LLM")
	}
	refs := mergeJournalRefs(explicitRefs, coordinator.ExtractVerifiableRefs([]string{redTitle, redBody}))
	for _, ref := range refs {
		if err := e.verifyJournalRef(ctx, q, ref); err != nil {
			return "", "", nil, problem(fmt.Sprintf("Неподтверждённая ссылка %q в дневнике: %v", ref, err))
		}
	}
	return redTitle, redBody, refs, nil
}

func (e *deskChiefEngine) verifyJournalRef(ctx context.Context, q *dbgen.Queries, rawRef string) error {
	ref := strings.TrimSpace(rawRef)
	if ref == "" {
		return errors.New("пустая ссылка")
	}
	if kind, val, ok := splitVerifiableRef(ref); ok {
		switch kind {
		case "letter", "letter_id":
			id, err := strconv.ParseInt(val, 10, 64)
			if err != nil || id <= 0 {
				return errors.New("некорректный letter_id")
			}
			priv, err := q.WorkGetLetterPrivate(ctx, id)
			if err != nil {
				return errors.New("письмо не найдено в БД")
			}
			if priv {
				return errors.New("ссылка на приватное письмо запрещена (IFC)")
			}
			return nil
		case "claim", "claim_id":
			conf, err := q.ClaimGetConfidentiality(ctx, val)
			if err != nil {
				return errors.New("claim не найден в БД")
			}
			if strings.EqualFold(strings.TrimSpace(conf), coordinator.IntakeConfidentialityPrivate) {
				return errors.New("ссылка на приватный claim запрещена (IFC)")
			}
			return nil
		case "intake", "intake_id", "intake_job_id":
			if id, err := strconv.ParseInt(val, 10, 64); err == nil && id > 0 {
				job, err := q.CoordinatorIntakeGetJobByID(ctx, id)
				if err != nil {
					return errors.New("intake job не найден в БД")
				}
				if strings.EqualFold(strings.TrimSpace(job.Confidentiality), coordinator.IntakeConfidentialityPrivate) {
					return errors.New("ссылка на приватный intake запрещена (IFC)")
				}
				return nil
			}
		case "friction", "friction_id":
			ok, err := q.CoordinatorJournalFrictionExists(ctx, val)
			if err != nil || !ok {
				return errors.New("подтверждённый friction-кластер не найден в БД")
			}
			return nil
		}
	}
	return e.verifySingleActionCardRef(ctx, q, ref)
}

func (e *deskChiefEngine) collectDailyJournalFacts(ctx context.Context, q *dbgen.Queries, entryDate string) (map[string]any, []string, string, error) {
	dayStart, err := time.Parse("2006-01-02", entryDate)
	if err != nil {
		return nil, nil, "", problem("Некорректная дата дневника (ожидается YYYY-MM-DD)")
	}
	dayStart = dayStart.UTC()
	dayEnd := dayStart.Add(24 * time.Hour)

	merges, _ := q.CoordinatorJournalFactsMerges(ctx, dbgen.CoordinatorJournalFactsMergesParams{DayStart: dayStart, DayEnd: dayEnd})
	mergedTaskSet := make(map[string]bool)
	mergedTasks := make([]string, 0, len(merges))
	mergedCommits := make([]map[string]string, 0, len(merges))
	var refs []string
	for _, m := range merges {
		taskKey := fmt.Sprintf("VRN-%d", m.Number)
		if m.Number > 0 && !mergedTaskSet[taskKey] {
			mergedTaskSet[taskKey] = true
			mergedTasks = append(mergedTasks, taskKey)
			refs = append(refs, taskKey)
		}
		mergedCommits = append(mergedCommits, map[string]string{"task": taskKey, "part": m.Part, "sha": m.ReviewedCommit, "branch": m.Branch})
	}
	l4Returns, _ := q.CoordinatorJournalFactsL4Returns(ctx, dbgen.CoordinatorJournalFactsL4ReturnsParams{DayStart: dayStart, DayEnd: dayEnd})
	returnMergeCmds, _ := q.CoordinatorJournalFactsReturnMergeCmds(ctx, dbgen.CoordinatorJournalFactsReturnMergeCmdsParams{DayStart: dayStart, DayEnd: dayEnd})
	dispatches, _ := q.CoordinatorJournalFactsDispatches(ctx, dbgen.CoordinatorJournalFactsDispatchesParams{DayStart: dayStart, DayEnd: dayEnd})
	completedDispatches, failedDispatches := 0, 0
	for _, d := range dispatches {
		switch d.Status {
		case coordinator.DispatchCompleted:
			completedDispatches++
		case coordinator.DispatchFailed, coordinator.DispatchStalled:
			failedDispatches++
		}
	}
	cards, _ := q.CoordinatorJournalFactsCardDecisions(ctx, dbgen.CoordinatorJournalFactsCardDecisionsParams{DayStart: dayStart, DayEnd: dayEnd})
	cardByStatus := map[string]int{}
	for _, c := range cards {
		cardByStatus[c.Status]++
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(c.TaskKey)), "VRN-") {
			refs = append(refs, strings.ToUpper(strings.TrimSpace(c.TaskKey)))
		}
	}
	runTok, _ := q.CoordinatorJournalFactsRunTokens(ctx, dbgen.CoordinatorJournalFactsRunTokensParams{DayStart: dayStart, DayEnd: dayEnd})
	sessTok, _ := q.CoordinatorJournalFactsSessionTokens(ctx, dbgen.CoordinatorJournalFactsSessionTokensParams{DayStart: dayStart, DayEnd: dayEnd})
	tokensIn, tokensOut := runTok.TokensIn+sessTok.TokensIn, runTok.TokensOut+sessTok.TokensOut

	frictions, _ := q.CoordinatorJournalFactsConfirmedFrictions(ctx, dbgen.CoordinatorJournalFactsConfirmedFrictionsParams{DayStart: dayStart, DayEnd: dayEnd})
	frictionKeys := make([]string, 0, len(frictions))
	for _, f := range frictions {
		frictionKeys = append(frictionKeys, f.EntityKey)
		refs = append(refs, "friction:"+f.EntityKey)
	}
	settings, _ := q.CoordinatorGetSettings(ctx)
	breakerTrips := 0
	if settings.PausedByBreaker {
		breakerTrips = 1
	}
	skillSHA := e.computeProjectSkillSHA()
	facts := map[string]any{
		"entry_date": entryDate, "merged_tasks": mergedTasks, "merged_commits": mergedCommits,
		"l4_rollbacks": int(l4Returns + returnMergeCmds), "breaker_trips": breakerTrips,
		"paused_by_breaker": settings.PausedByBreaker, "pause_reason": settings.PauseReason,
		"friction_clusters": len(frictionKeys), "friction_keys": frictionKeys,
		"card_decisions": len(cards), "card_decisions_by": cardByStatus,
		"dispatches_total": len(dispatches), "dispatches_completed": completedDispatches,
		"dispatches_failed": failedDispatches, "tokens_in": tokensIn,
		"tokens_out": tokensOut, "tokens_total": tokensIn + tokensOut, "skill_sha": skillSHA,
	}
	return facts, mergeJournalRefs(refs, nil), skillSHA, nil
}

func (e *deskChiefEngine) resolveJournalDigestProfile(cs dbgen.CoordinatorChiefGetSettingsRow, requested string) (string, coordinator.RunnerProfile) {
	coord := e.app.coordinatorEngine()
	coord.mu.RLock()
	cfg, look := coord.runnersCfg, coord.lookPath
	coord.mu.RUnlock()
	if id := strings.TrimSpace(requested); id != "" {
		if pid, prof, ok := coordinator.ResolveProfile(cfg, id, look); ok {
			return pid, prof
		}
	}
	if pid, prof, ok := coordinator.ResolveProfile(cfg, coordinator.JournalDigestProfilePreferred, look); ok {
		return pid, prof
	}
	return e.resolveChiefProfile(cs, "")
}

func (e *deskChiefEngine) computeProjectSkillSHA() string {
	dir := e.projectWorkDir()
	if strings.TrimSpace(dir) == "" {
		return ""
	}
	for _, rel := range []string{filepath.Join("skills", "vernier", "SKILL.md"), filepath.Join(".agents", "skills", "vernier", "SKILL.md")} {
		data, err := os.ReadFile(filepath.Join(dir, rel))
		if err == nil && len(data) > 0 {
			sum := sha256.Sum256(data)
			return hex.EncodeToString(sum[:])
		}
	}
	return ""
}

func (e *deskChiefEngine) journalMirrorPath(entryDate string) (string, error) {
	base := strings.TrimSpace(os.Getenv("VRN_JOURNAL_DIR"))
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return "", errors.New("не удалось определить домашний каталог для зеркала дневника")
		}
		base = filepath.Join(home, ".vernier", "journal")
	}
	return filepath.Join(base, safeJournalProjectSlug(e.projectKey()), entryDate+".md"), nil
}

func (e *deskChiefEngine) syncJournalDateMirror(ctx context.Context, q *dbgen.Queries, entryDate string) error {
	targetPath, err := e.journalMirrorPath(entryDate)
	if err != nil {
		return err
	}
	rows, err := q.CoordinatorJournalListByDate(ctx, entryDate)
	if err != nil {
		return err
	}
	return writeFileAtomic0600(targetPath, []byte(renderJournalDayMarkdown(e.projectKey(), entryDate, rows)))
}
