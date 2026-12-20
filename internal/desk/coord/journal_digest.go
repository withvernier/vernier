package coord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

// DigestRuntime resolves runner config, chief profile, executor and timeout at digest generation time.
type DigestRuntime interface {
	Runners() (coordinator.RunnersConfig, func(string) (string, error))
	ChiefProfile(cs dbgen.CoordinatorChiefGetSettingsRow, requested string) (string, coordinator.RunnerProfile)
	Executor() coordinator.ChiefExecutor
	Timeout() time.Duration
}

func (e Journal) GenerateDigest(ctx context.Context, req CoordinatorJournalDigestRequest, runtime DigestRuntime) (CoordinatorJournalEntryView, error) {
	if e.Queries == nil {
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
		return CoordinatorJournalEntryView{}, deskkit.Problem("Для генерации итога разрешены только типы daily_digest и wave_summary")
	}
	_ = e.Queries.CoordinatorEnsureSettings(ctx)
	facts, factRefs, skillSHA, err := e.collectDailyJournalFacts(ctx, entryDate)
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	factsBytes, _ := json.Marshal(facts)
	cs, _ := e.Queries.CoordinatorChiefGetSettings(ctx)
	profileID, profile := resolveDigestProfile(runtime, cs, req.ProfileID)
	prompt := coordinator.BuildJournalDigestPrompt(entryDate, kind, factsBytes)

	execRes, execErr := runtime.Executor().ExecuteTurn(ctx, coordinator.ChiefExecRequest{
		ProfileID: profileID, Profile: profile, WorkDir: e.WorkDir,
		Prompt: prompt, ResumeSessionID: "", Ephemeral: true, Timeout: runtime.Timeout(),
	})
	var digestTitle, digestBody string
	var digestRefs []string
	if execErr != nil {
		if !errors.Is(execErr, exec.ErrNotFound) {
			return CoordinatorJournalEntryView{}, deskkit.Problem(fmt.Sprintf("Не удалось сформировать итог дня через %s: %v", profileID, execErr))
		}
		digestTitle, digestBody = buildFactualDigestFallback(entryDate, kind, facts)
		digestRefs = factRefs
		facts["digest_fallback"] = true
	} else {
		parsed, parseErr := coordinator.ParseJournalDigestOutput(execRes.Output)
		if parseErr != nil {
			return CoordinatorJournalEntryView{}, deskkit.Problem(parseErr.Error())
		}
		digestTitle, digestBody, digestRefs = parsed.Title, parsed.BodyMarkdown, mergeJournalRefs(parsed.Refs, factRefs)
	}
	facts["digest_profile"] = profileID
	cleanTitle, cleanBody, verifiedRefs, err := e.sanitizeAndValidateJournalContent(ctx, digestTitle, digestBody, coordinator.IntakeConfidentialityPublic, digestRefs, "Итог дня "+entryDate)
	if err != nil {
		return CoordinatorJournalEntryView{}, err
	}
	return e.insertAndMirrorJournalEntry(ctx, entryDate, kind, cleanTitle, cleanBody, facts, verifiedRefs, skillSHA, nil, false)
}

func (e Journal) collectDailyJournalFacts(ctx context.Context, entryDate string) (map[string]any, []string, string, error) {
	dayStart, err := time.Parse("2006-01-02", entryDate)
	if err != nil {
		return nil, nil, "", deskkit.Problem("Некорректная дата дневника (ожидается YYYY-MM-DD)")
	}
	dayStart = dayStart.UTC()
	dayEnd := dayStart.Add(24 * time.Hour)

	merges, _ := e.Queries.CoordinatorJournalFactsMerges(ctx, dbgen.CoordinatorJournalFactsMergesParams{DayStart: dayStart, DayEnd: dayEnd})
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
	l4Returns, _ := e.Queries.CoordinatorJournalFactsL4Returns(ctx, dbgen.CoordinatorJournalFactsL4ReturnsParams{DayStart: dayStart, DayEnd: dayEnd})
	returnMergeCmds, _ := e.Queries.CoordinatorJournalFactsReturnMergeCmds(ctx, dbgen.CoordinatorJournalFactsReturnMergeCmdsParams{DayStart: dayStart, DayEnd: dayEnd})
	dispatches, _ := e.Queries.CoordinatorJournalFactsDispatches(ctx, dbgen.CoordinatorJournalFactsDispatchesParams{DayStart: dayStart, DayEnd: dayEnd})
	completedDispatches, failedDispatches := 0, 0
	for _, d := range dispatches {
		switch d.Status {
		case coordinator.DispatchCompleted:
			completedDispatches++
		case coordinator.DispatchFailed, coordinator.DispatchStalled:
			failedDispatches++
		}
	}
	cards, _ := e.Queries.CoordinatorJournalFactsCardDecisions(ctx, dbgen.CoordinatorJournalFactsCardDecisionsParams{DayStart: dayStart, DayEnd: dayEnd})
	cardByStatus := map[string]int{}
	for _, c := range cards {
		cardByStatus[c.Status]++
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(c.TaskKey)), "VRN-") {
			refs = append(refs, strings.ToUpper(strings.TrimSpace(c.TaskKey)))
		}
	}
	runTok, _ := e.Queries.CoordinatorJournalFactsRunTokens(ctx, dbgen.CoordinatorJournalFactsRunTokensParams{DayStart: dayStart, DayEnd: dayEnd})
	sessTok, _ := e.Queries.CoordinatorJournalFactsSessionTokens(ctx, dbgen.CoordinatorJournalFactsSessionTokensParams{DayStart: dayStart, DayEnd: dayEnd})
	tokensIn, tokensOut := runTok.TokensIn+sessTok.TokensIn, runTok.TokensOut+sessTok.TokensOut

	frictions, _ := e.Queries.CoordinatorJournalFactsConfirmedFrictions(ctx, dbgen.CoordinatorJournalFactsConfirmedFrictionsParams{DayStart: dayStart, DayEnd: dayEnd})
	frictionKeys := make([]string, 0, len(frictions))
	for _, f := range frictions {
		frictionKeys = append(frictionKeys, f.EntityKey)
		refs = append(refs, "friction:"+f.EntityKey)
	}
	settings, _ := e.Queries.CoordinatorGetSettings(ctx)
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

func resolveDigestProfile(r DigestRuntime, cs dbgen.CoordinatorChiefGetSettingsRow, requested string) (string, coordinator.RunnerProfile) {
	cfg, look := r.Runners()
	if id := strings.TrimSpace(requested); id != "" {
		if pid, prof, ok := coordinator.ResolveProfile(cfg, id, look); ok {
			return pid, prof
		}
	}
	if pid, prof, ok := coordinator.ResolveProfile(cfg, coordinator.JournalDigestProfilePreferred, look); ok {
		return pid, prof
	}
	return r.ChiefProfile(cs, "")
}

func buildFactualDigestFallback(entryDate, kind string, facts map[string]any) (string, string) {
	prefix := "Итог дня"
	if kind == coordinator.JournalKindWaveSummary {
		prefix = "Итог волны"
	}
	merged, _ := facts["merged_tasks"].([]string)
	l4, _ := facts["l4_rollbacks"].(int)
	breaker, _ := facts["breaker_trips"].(int)
	cards, _ := facts["card_decisions"].(int)
	tokens, _ := facts["tokens_total"].(int64)
	title := fmt.Sprintf("%s %s: влито %d, откаты A4 %d", prefix, entryDate, len(merged), l4)
	mergedText := "нет"
	if len(merged) > 0 {
		mergedText = strings.Join(merged, ", ")
	}
	body := fmt.Sprintf(
		"- Влитые задачи: %s\n- Откаты A4: %d\n- Сработки FailFastBreaker: %d\n- Решения по Action Cards: %d\n- Суммарные токены: %d",
		mergedText, l4, breaker, cards, tokens,
	)
	return title, body
}
