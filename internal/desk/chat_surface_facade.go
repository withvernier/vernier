package desk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/tmaxmax/go-sse"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/desk/pgops"
	"vernier/internal/desk/plugindesk"
	"vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
	"vernier/pkg/pluginapi"
)

const chatReloadMarkerFilename = "chat-reload-marker.json"

type appChatSurfaceFacade struct {
	*runtime.ChatDeskBridge
	app *App
}
type chatReloadMarker struct {
	Project, RepoPath, Branch, ShortSHA, Status, Detail string
	PID, StartedAt                                      int64
}

var _ plugindesk.DeskChatFacade = appChatSurfaceFacade{}
var chatReloadMu, chatReloadInFlight = sync.Mutex{}, map[string]bool{}

func newAppChatSurfaceFacade(a *App) plugindesk.DeskChatFacade {
	startChatStreamSubscriber(a, sseTopicOperator, func(ctx context.Context, ev coordination.StreamEvent) { handleChatCardStreamEvent(ctx, a, ev) })
	startChatStreamSubscriber(a, sseTopicAgent, func(_ context.Context, ev coordination.StreamEvent) { handleChatWatchedTaskStreamEvent(a, ev) })
	f := appChatSurfaceFacade{app: a}
	f.ChatDeskBridge = runtime.NewChatDeskBridge(buildChatDeskDeps(f))
	return f
}
func chatDeskQueries(a *App) (*dbgen.Queries, error) {
	if a == nil || a.db == nil {
		return nil, errors.New("chat surface: desk database unavailable")
	}
	return dbgen.New(a.db), nil
}
func chatApplyCmd(a *App, ctx context.Context, cmd Command) error {
	_, err := applyChange(a, ctx, cmd)
	return err
}
func chatMD(text string, buttons ...[]pluginapi.ChatButton) plugindesk.ChatSemanticMessage {
	return plugindesk.ChatSemanticMessage{Text: text, Format: pluginapi.ChatFormatMarkdown, Buttons: buttons}
}
func buildChatDeskDeps(f appChatSurfaceFacade) runtime.ChatDeskDeps {
	a := f.app
	wake := func(ctx context.Context, text string) (string, int, error) {
		r, err := a.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: text, Force: true})
		return r.Turn.TurnSummary, len(r.Cards), err
	}
	return runtime.ChatDeskDeps{
		Queries: func() (*dbgen.Queries, error) { return chatDeskQueries(a) }, ApproveDecisionAction: pluginapi.IngressDecisionApprove, ReturnDecisionAction: pluginapi.IngressDecisionReturn,
		WakeCoordinator: wake,
		WakeCoordinatorStream: func(ctx context.Context, text string, onDelta func(string)) (string, int, error) {
			return runtime.RunChiefWakeStream(ctx, a.coordination().ChiefEngine().StreamHub(), func(c context.Context) (string, int, error) { return wake(c, text) }, onDelta)
		},
		ApplyAnswer: func(ctx context.Context, tk string, id int64, ans string, rev int64) error {
			return chatApplyCmd(a, ctx, Command{Action: "answer", Task: tk, ID: id, Answer: ans, Rev: rev})
		},
		ResolveRunnerTask: func(ctx context.Context, tk string) (string, string, error) {
			return runners(a).ResolveRunnerTask(ctx, tk)
		},
		ApplyStopRun: func(ctx context.Context, tid string, rid int64, h string, rev int64) error {
			return chatApplyCmd(a, ctx, Command{Action: "stop", Task: tid, Run: rid, Holder: h, Rev: rev})
		},
		StopRunnerBestEffort: func(tid string, rid int64, h string) { runners(a).StopRunnerWorkRunBestEffort(tid, rid, h) },
		ApplyDecision:        f.applyDecision,
		DecideActionCard:     f.decideActionCard,
		SetCoordinatorPaused: func(ctx context.Context, paused bool) (string, error) {
			if _, err := chatDeskQueries(a); err != nil {
				return "", err
			}
			r, err := a.coordination().CoordinatorEngine().UpdateMode(ctx, coordination.CoordinatorModeRequest{Mode: map[bool]string{true: "paused", false: "armed"}[paused], PauseReason: map[bool]string{true: "paused via chat surface"}[paused]})
			return r.Mode, err
		},
		GetCoordinatorMode: func(ctx context.Context) (string, error) {
			q, err := chatDeskQueries(a)
			if err != nil {
				return "", err
			}
			st, err := q.CoordinatorGetSettings(ctx)
			return st.Mode, err
		},
	}
}
func (f appChatSurfaceFacade) applyDecision(ctx context.Context, reviewID, rev int64, action, reason string) error {
	if q, err := chatDeskQueries(f.app); err == nil {
		if crit, err := q.ResolveCriticalActionRequest(ctx, reviewID); err == nil {
			if st, sErr := q.CriticalGetGateStatus(ctx, dbgen.CriticalGetGateStatusParams{TaskID: crit.TaskID, Part: crit.Part}); sErr == nil && st == "pending" {
				return chatApplyCmd(f.app, ctx, Command{Action: "decide_critical", Task: crit.TaskID, Plan: int(crit.PlanRev), Part: crit.Part, ID: reviewID, Verdict: action, ConfirmL3: true, PageSHA256: crit.PageSha256, Body: reason, Rev: rev, Sender: "human_direct"})
			}
		}
	}
	return chatApplyCmd(f.app, ctx, Command{Action: action, ID: reviewID, Rev: rev, Body: reason, Sender: "human_direct"})
}
func (f appChatSurfaceFacade) decideActionCard(ctx context.Context, cardID int64, decision string) (string, error) {
	chiefDec := map[string]string{"approve": "accept", "dismiss": "reject"}[strings.ToLower(strings.TrimSpace(decision))]
	q, err := chatDeskQueries(f.app)
	if err != nil || chiefDec == "" {
		return "", cmp.Or(err, errors.New("chat surface: invalid action card decision"))
	}
	card, err := q.CoordinatorCardGetByID(ctx, cardID)
	if err != nil {
		return "", map[bool]error{true: errors.New("карточка не найдена"), false: err}[errors.Is(err, pgx.ErrNoRows)]
	}
	if strings.EqualFold(strings.TrimSpace(card.Confidentiality), "private") {
		return "", errors.New("chat surface: private action card cannot be decided remotely")
	}
	res, err := f.app.coordination().ChiefEngine().DecideCard(ctx, cardID, coordination.CoordinatorCardDecideRequest{Decision: chiefDec, ExpectedStateDigest: card.StateDigest, Note: "decided via chat.interactive"})
	note := strings.TrimSpace(res.ExecutionNote)
	if err != nil || note == "" {
		return "", err
	}
	return map[bool]string{true: fmt.Sprintf("❌ Карточка #%d отклонена: %s", cardID, note), false: fmt.Sprintf("✅ Карточка #%d принята: %s", cardID, note)}[chiefDec == "reject"], nil
}
func (f appChatSurfaceFacade) ChatStateStore(projectID, pluginID string) (plugindesk.ChatBridgeStateStore, error) {
	q, err := chatDeskQueries(f.app)
	if err != nil {
		return nil, err
	}
	return plugindesk.NewPGChatBridgeStateStoreFromQueries(q, projectID, pluginID)
}
func (f appChatSurfaceFacade) ListPending(ctx context.Context) ([]plugindesk.ChatPendingItem, error) {
	items, err := f.ChatDeskBridge.ListPending(ctx)
	out := make([]plugindesk.ChatPendingItem, len(items))
	for i, it := range items {
		out[i] = plugindesk.ChatPendingItem{GateLevel: it.GateLevel, Kind: it.Kind, TaskKey: it.TaskKey, Part: it.Part, Title: it.Title, Summary: it.Summary, QuestionID: it.QuestionID, ReviewID: it.ReviewID, Rev: it.Rev, Confidentiality: it.Confidentiality}
	}
	return out, err
}
func (f appChatSurfaceFacade) ListPendingCards(ctx context.Context) ([]plugindesk.ChatActionCard, error) {
	cards, err := f.ChatDeskBridge.ListPendingCards(ctx)
	out := make([]plugindesk.ChatActionCard, len(cards))
	for i, c := range cards {
		out[i] = plugindesk.ChatActionCard{ID: c.ID, Kind: c.Kind, RiskLevel: c.RiskLevel, TaskKey: c.TaskKey, Part: c.Part, Title: c.Title, Summary: c.Summary, Confidentiality: c.Confidentiality}
	}
	return out, err
}
func (f appChatSurfaceFacade) GetWaveState(ctx context.Context) (plugindesk.ChatWaveState, error) {
	st, err := f.ChatDeskBridge.GetWaveState(ctx)
	return plugindesk.ChatWaveState{Mode: st.Mode, MaxParallel: st.MaxParallel, WaveBudget: st.WaveBudget, ActiveRuns: st.ActiveRuns, PendingCards: st.PendingCards}, err
}
func (f appChatSurfaceFacade) UpdateWaveControl(ctx context.Context, action, value string) (plugindesk.ChatWaveState, error) {
	st, err := f.ChatDeskBridge.UpdateWaveControl(ctx, action, value)
	return plugindesk.ChatWaveState{Mode: st.Mode, MaxParallel: st.MaxParallel, WaveBudget: st.WaveBudget, ActiveRuns: st.ActiveRuns, PendingCards: st.PendingCards}, err
}
func (f appChatSurfaceFacade) activeProjectRepo() (string, gitcheck.Repository, error) {
	if _, err := chatDeskQueries(f.app); err != nil {
		return "", gitcheck.Repository{}, errors.New("desk недоступен")
	}
	proj := strings.TrimSpace(f.app.project)
	if repo, ok := f.app.repos[proj]; proj != "" && ok && strings.TrimSpace(repo.Path) != "" && !strings.EqualFold(strings.TrimSpace(repo.Key), "demo") {
		return proj, repo, nil
	}
	return "", gitcheck.Repository{}, errors.New("репозиторий активного проекта не подключён")
}
func (f appChatSurfaceFacade) readLiveMerge(ctx context.Context) (string, gitcheck.Repository, int64, []gitcheck.Integration, map[string]string, error) {
	proj, repo, err := f.activeProjectRepo()
	rawState, rev := json.RawMessage(nil), int64(0)
	if err == nil {
		err = f.app.db.QueryRow(ctx, stateQuery).Scan(&rawState)
	}
	if err == nil {
		rev, err = dbgen.New(f.app.db).GetDeskRev(ctx)
	}
	if err != nil {
		return "", gitcheck.Repository{}, 0, nil, nil, err
	}
	var snap stateSnapshotForMerge
	_ = json.Unmarshal(rawState, &snap)
	titles := make(map[string]string, len(snap.Tasks))
	for _, t := range snap.Tasks {
		if t.Number > 0 {
			titles[fmt.Sprintf("VRN-%d", t.Number)] = strings.TrimSpace(t.Title)
		}
	}
	return proj, repo, max(rev, snap.Rev), f.app.mergeService().Integrations(ctx, rawState), titles, nil
}
func (f appChatSurfaceFacade) ListMerges(ctx context.Context) (plugindesk.ChatMergeList, error) {
	proj, repo, rev, plans, titles, err := f.readLiveMerge(runtime.ChatOperatorContext(ctx))
	if err != nil {
		return plugindesk.ChatMergeList{}, err
	}
	_, reloadable := resolveProjectReloadSpec(repo.Path)
	out := plugindesk.ChatMergeList{Project: projectDisplayName(proj, repo), Rev: rev, Reloadable: reloadable}
	for _, p := range plans {
		tk, ready := primaryTaskKeyForPlan(p), isIntegrationPlanReady(p)
		item := plugindesk.ChatMergeItem{TaskKey: tk, Title: titles[tk], Source: strings.TrimSpace(p.Source), Target: cmp.Or(strings.TrimSpace(p.Target), repo.Branch), SHA: strings.TrimSpace(p.SHA), Rev: rev, CanMerge: ready, MergeMode: strings.TrimSpace(p.MergeMode), Warnings: slices.Clone(p.Warnings)}
		if ready {
			out.Ready = append(out.Ready, item)
		} else {
			item.MergeBlocked = integrationBlockedReason(p)
			out.Blocked = append(out.Blocked, item)
		}
	}
	return out, nil
}
func (f appChatSurfaceFacade) ExecuteMergeTask(ctx context.Context, taskKey string, _ int64) (plugindesk.ChatMergeResult, error) {
	opCtx := runtime.ChatOperatorContext(ctx)
	proj, repo, rev, plans, _, err := f.readLiveMerge(opCtx)
	key := strings.ToUpper(strings.TrimSpace(taskKey))
	idx := slices.IndexFunc(plans, func(p gitcheck.Integration) bool { return planMatchesTaskKey(p, key) })
	if err != nil || idx < 0 {
		return plugindesk.ChatMergeResult{}, cmp.Or(err, fmt.Errorf("задача %s не найдена в очереди A4-слияния", key))
	}
	m := plans[idx]
	if !isIntegrationPlanReady(m) {
		return plugindesk.ChatMergeResult{}, fmt.Errorf("слияние %s заблокировано: %s", key, integrationBlockedReason(m))
	}
	target := cmp.Or(strings.TrimSpace(m.Target), repo.Branch)
	resp, err := f.app.mergeService().MergeFromMail(opCtx, integration.MergeRequest{Rev: rev, Repo: proj, Source: m.Source, Target: target, SHA: m.SHA, TargetHead: m.TargetHead, SyncHead: m.SyncHead, UpdateCheckout: m.UpdateCheckout, Confirm: true})
	_, reloadable := resolveProjectReloadSpec(repo.Path)
	tasks := slices.Clone(m.Tasks)
	if len(tasks) == 0 {
		tasks = []string{key}
	}
	return plugindesk.ChatMergeResult{Project: projectDisplayName(proj, repo), Target: target, MergedTasks: tasks, MergedCount: len(tasks), Mode: resp.Mode, Verified: resp.Verified, Rev: resp.Rev, CleanupWarning: resp.CleanupWarning, Reloadable: reloadable}, err
}
func (f appChatSurfaceFacade) ExecuteMergeAll(ctx context.Context, _ int64) (plugindesk.ChatMergeResult, error) {
	opCtx := runtime.ChatOperatorContext(ctx)
	proj, repo, rev, plans, _, err := f.readLiveMerge(opCtx)
	if err != nil {
		return plugindesk.ChatMergeResult{}, err
	}
	preferred := cmp.Or(strings.TrimSpace(branchesFor(f.app).ActiveBranch()), repo.Branch)
	ready, blocked := selectReadyPlansForBatch(plans, preferred)
	if len(ready) == 0 {
		return plugindesk.ChatMergeResult{}, map[bool]error{true: fmt.Errorf("нет готовых к слиянию задач (заблокировано: %d)", blocked), false: errors.New("нет задач, ожидающих A4-слияния")}[blocked > 0]
	}
	if len(ready) == 1 {
		return f.ExecuteMergeTask(ctx, primaryTaskKeyForPlan(ready[0]), rev)
	}
	target, sources, seen := cmp.Or(strings.TrimSpace(ready[0].Target), preferred), make([]string, 0, min(len(ready), 24)), map[string]struct{}{}
	for _, p := range ready {
		if _, dup := seen[p.Source]; !dup && len(sources) < 24 {
			seen[p.Source], sources = struct{}{}, append(sources, p.Source)
		}
	}
	resp, err := f.app.mergeService().MergeBatchFromMail(opCtx, integration.MergeBatchRequest{Rev: rev, Repo: proj, Target: target, TargetHead: ready[0].TargetHead, Sources: sources, UpdateCheckout: ready[0].UpdateCheckout, Confirm: true})
	merged := collectBatchMergedTasks(resp)
	_, reloadable := resolveProjectReloadSpec(repo.Path)
	return plugindesk.ChatMergeResult{Project: projectDisplayName(proj, repo), Target: cmp.Or(strings.TrimSpace(resp.Target), target), MergedTasks: merged, MergedCount: max(resp.MergedCount, len(merged)), Mode: resp.Mode, Verified: resp.Verified, Rev: resp.Rev, Reloadable: reloadable}, err
}
func (f appChatSurfaceFacade) InspectReloadTarget(ctx context.Context) (plugindesk.ChatReloadTarget, error) {
	proj, repo, err := f.activeProjectRepo()
	if err != nil {
		return plugindesk.ChatReloadTarget{}, err
	}
	repoPath := filepath.Clean(repo.Path)
	spec, configured := resolveProjectReloadSpec(repoPath)
	branch, shortSHA := readRepoGitHead(ctx, repoPath, repo.Branch)
	runs, _ := dbgen.New(f.app.db).DayListActiveRuns(ctx)
	runLines := make([]string, 0, min(len(runs), maxReloadActiveRunsShown))
	for i := range min(len(runs), maxReloadActiveRunsShown) {
		runLines = append(runLines, fmt.Sprintf("VRN-%d %s (run #%d)", runs[i].Number, runs[i].Part, runs[i].ID))
	}
	chatReloadMu.Lock()
	inProg := chatReloadInFlight[repoPath]
	chatReloadMu.Unlock()
	return plugindesk.ChatReloadTarget{Project: projectDisplayName(proj, repo), RepoPath: repoPath, Branch: branch, ShortSHA: shortSHA, Strategy: spec.Strategy, Configured: configured, InProgress: inProg, ActiveRuns: len(runs), ActiveRunLines: runLines}, nil
}
func (f appChatSurfaceFacade) StartProjectReload(ctx context.Context, onFailure func(plugindesk.ChatReloadNotification)) (plugindesk.ChatReloadResult, error) {
	proj, repo, err := f.activeProjectRepo()
	if err != nil {
		return plugindesk.ChatReloadResult{}, err
	}
	repoPath, projName := filepath.Clean(repo.Path), projectDisplayName(proj, repo)
	spec, configured := resolveProjectReloadSpec(repoPath)
	chatReloadMu.Lock()
	busy := chatReloadInFlight[repoPath]
	if configured && !busy {
		chatReloadInFlight[repoPath] = true
	}
	chatReloadMu.Unlock()
	if !configured || busy {
		return plugindesk.ChatReloadResult{}, map[bool]error{true: fmt.Errorf("пересборка проекта %s уже выполняется", projName), false: fmt.Errorf("для проекта %s не настроен скрипт пересборки", projName)}[configured]
	}
	branch, shortSHA := readRepoGitHead(ctx, repoPath, repo.Branch)
	markerPath, outBuf := filepath.Join(filepath.Clean(cmp.Or(strings.TrimSpace(f.app.authRoot), os.TempDir())), chatReloadMarkerFilename), &boundedTailBuffer{max: maxReloadOutputBytes}
	m := chatReloadMarker{Project: projName, RepoPath: repoPath, Branch: branch, ShortSHA: shortSHA, PID: int64(os.Getpid()), StartedAt: time.Now().UTC().Unix(), Status: "pending"}
	waitFn, err := (func() error)(nil), writeChatReloadMarker(markerPath, m)
	if err == nil {
		waitFn, err = startDetachedReloadProcess(repoPath, spec, append(os.Environ(), "VERNIER_WAIT_DESK_PID="+strconv.Itoa(os.Getpid()), "VERNIER_APP_DST="+cmp.Or(strings.TrimSpace(os.Getenv("VERNIER_APP_DST")), defaultVernierAppBundleDst)), outBuf)
	}
	clear := func() { chatReloadMu.Lock(); delete(chatReloadInFlight, repoPath); chatReloadMu.Unlock() }
	if err != nil {
		_ = os.Remove(markerPath)
		clear()
		return plugindesk.ChatReloadResult{}, err
	}
	go func() {
		defer clear()
		if waitErr := waitFn(); waitErr != nil {
			tail := cmp.Or(outBuf.TailLines(maxReloadTailLines), waitErr.Error())
			if onFailure != nil {
				_ = os.Remove(markerPath)
				onFailure(plugindesk.ChatReloadNotification{Project: m.Project, Branch: m.Branch, ShortSHA: m.ShortSHA, Detail: tail})
				return
			}
			m.Status, m.Detail = "failed", tail
			_ = writeChatReloadMarker(markerPath, m)
		}
	}()
	return plugindesk.ChatReloadResult{Project: projName, RepoPath: repoPath, Branch: branch, ShortSHA: shortSHA, Strategy: spec.Strategy}, nil
}
func (f appChatSurfaceFacade) ConsumeReloadNotification(ctx context.Context) (*plugindesk.ChatReloadNotification, error) {
	proj, repo, err := f.activeProjectRepo()
	if err != nil {
		return nil, nil
	}
	markerPath, repoPath := filepath.Join(filepath.Clean(cmp.Or(strings.TrimSpace(f.app.authRoot), os.TempDir())), chatReloadMarkerFilename), filepath.Clean(repo.Path)
	var m chatReloadMarker
	if raw, err := os.ReadFile(markerPath); err != nil {
		return nil, map[bool]error{true: nil, false: err}[errors.Is(err, os.ErrNotExist)]
	} else if json.Unmarshal(raw, &m) != nil || (strings.TrimSpace(m.RepoPath) != "" && filepath.Clean(m.RepoPath) != repoPath) || (m.Status == "pending" && m.PID == int64(os.Getpid())) {
		return nil, nil
	}
	_ = os.Remove(markerPath)
	branch, shortSHA := readRepoGitHead(ctx, repoPath, cmp.Or(m.Branch, repo.Branch))
	return &plugindesk.ChatReloadNotification{Project: cmp.Or(strings.TrimSpace(m.Project), projectDisplayName(proj, repo)), Branch: cmp.Or(branch, m.Branch), ShortSHA: cmp.Or(shortSHA, m.ShortSHA), Success: m.Status != "failed", Detail: strings.TrimSpace(m.Detail)}, nil
}
func writeChatReloadMarker(path string, m chatReloadMarker) error {
	data, err := json.Marshal(m)
	if err = cmp.Or(err, os.MkdirAll(filepath.Dir(path), 0o700)); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
func (f appChatSurfaceFacade) RunDeveloperCommand(ctx context.Context, action, target string, redaction pluginapi.NotifyRedactionMode) (plugindesk.ChatSemanticMessage, error) {
	q, err := chatDeskQueries(f.app)
	if err != nil {
		return plugindesk.ChatSemanticMessage{}, err
	}
	fn := map[string]func() (plugindesk.ChatSemanticMessage, error){
		"fleet":         func() (plugindesk.ChatSemanticMessage, error) { return f.devFleetMD(ctx, q, redaction) },
		"logs":          func() (plugindesk.ChatSemanticMessage, error) { return f.devLogsMD(ctx, q, target, redaction) },
		"doctor":        func() (plugindesk.ChatSemanticMessage, error) { return f.devDoctorMD(ctx, q) },
		"git":           func() (plugindesk.ChatSemanticMessage, error) { return f.devGitMD(ctx, redaction) },
		"breaker":       func() (plugindesk.ChatSemanticMessage, error) { return f.devBreakerMD(ctx, q) },
		"retry":         func() (plugindesk.ChatSemanticMessage, error) { return f.devRetryMD(ctx, q, target) },
		"prune":         func() (plugindesk.ChatSemanticMessage, error) { return f.devPruneMD(ctx, q, false) },
		"prune:confirm": func() (plugindesk.ChatSemanticMessage, error) { return f.devPruneMD(ctx, q, true) },
	}[strings.ToLower(strings.TrimSpace(action))]
	if fn == nil {
		return plugindesk.ChatSemanticMessage{}, plugindesk.ErrChatActionUnsupported
	}
	return fn()
}
func (f appChatSurfaceFacade) devFleetMD(ctx context.Context, q *dbgen.Queries, redaction pluginapi.NotifyRedactionMode) (plugindesk.ChatSemanticMessage, error) {
	_ = q.CoordinatorEnsureSettings(ctx)
	st, sErr := q.CoordinatorGetSettings(ctx)
	rows, rErr := q.CoordinatorListDispatches(ctx, developerFleetScanLimit)
	if err := cmp.Or(sErr, rErr); err != nil {
		return plugindesk.ChatSemanticMessage{}, err
	}
	active, failed, queued := []string(nil), []string(nil), 0
	for _, r := range rows {
		lbl := fmt.Sprintf("• `#%d %s %s` (%s)", r.ID, strings.TrimSpace(r.TaskKey), strings.TrimSpace(r.PartKey), strings.TrimSpace(r.Status)) + map[bool]string{true: " — " + strings.TrimSpace(r.ErrorMessage)}[redaction != pluginapi.NotifyRedactionMetadataOnly && strings.TrimSpace(r.ErrorMessage) != ""]
		switch strings.ToLower(strings.TrimSpace(r.Status)) {
		case coordinator.DispatchRunning, coordinator.DispatchStalled, "starting":
			active = append(active, lbl)
		case coordinator.DispatchPendingConfirm, coordinator.DispatchQueued, "approved":
			queued++
		case coordinator.DispatchFailed, coordinator.DispatchStopped:
			failed = append(failed, lbl)
		}
	}
	failed = failed[:min(len(failed), developerFailedShownLimit)]
	return chatMD(fmt.Sprintf("**🚢 Fleet Координатора**\n• Режим: `%s` · Слоты: **%d/%d** · Очередь: **%d** · Волна: **%d/%d**", st.Mode, len(active), st.MaxParallel, queued, st.WaveUsed, st.WaveBudget) + map[bool]string{true: "\n\n**Активные:**\n" + strings.Join(active, "\n")}[len(active) > 0] + map[bool]string{true: "\n\n**Недавние сбои:**\n" + strings.Join(failed, "\n")}[len(failed) > 0]), nil
}
func (f appChatSurfaceFacade) devLogsMD(ctx context.Context, q *dbgen.Queries, target string, redaction pluginapi.NotifyRedactionMode) (plugindesk.ChatSemanticMessage, error) {
	t, row, err := strings.TrimSpace(target), dbgen.CoordinatorDispatch{}, error(nil)
	if id, pErr := strconv.ParseInt(t, 10, 64); t != "" && pErr == nil && id > 0 {
		row, err = q.CoordinatorGetDispatchByID(ctx, id)
		err = map[bool]error{true: fmt.Errorf("запуск #%d не найден", id), false: err}[errors.Is(err, pgx.ErrNoRows)]
	} else if rows, lErr := q.CoordinatorListDispatches(ctx, developerFleetScanLimit); lErr != nil || len(rows) == 0 {
		err = cmp.Or(lErr, errors.New("нет запусков для чтения логов"))
	} else if idx := slices.IndexFunc(rows, func(r dbgen.CoordinatorDispatch) bool {
		return t == "" || strings.EqualFold(strings.TrimSpace(r.TaskKey), t)
	}); idx < 0 {
		err = fmt.Errorf("запусков для %s не найдено", t)
	} else {
		row = rows[idx]
	}
	if err != nil {
		return plugindesk.ChatSemanticMessage{}, err
	}
	hdr, raw := fmt.Sprintf("**📜 Логи запуска `#%d` (`%s %s`, %s)**", row.ID, strings.TrimSpace(row.TaskKey), strings.TrimSpace(row.PartKey), strings.TrimSpace(row.Status)), ""
	if redaction == pluginapi.NotifyRedactionMetadataOnly {
		return chatMD(hdr + "\n• Содержимое лога скрыто политикой `metadata_only`."), nil
	}
	if eng := f.app.coordination().CoordinatorEngine(); eng != nil && eng.ResolveSupervisor() != nil {
		raw, _ = eng.ResolveSupervisor().ReadLogTail(row.ID, 40)
	}
	if strings.TrimSpace(raw) == "" && strings.TrimSpace(row.LogPath) != "" {
		raw, _ = coord.ReadTailFromFile(row.LogPath, 40)
	}
	clean := scrubDeveloperLogSecrets(ctx, raw)
	return chatMD(hdr + map[bool]string{true: "\n```\n" + strings.ReplaceAll(clean, "```", "'''") + "\n```", false: "\n• Лог пока пуст."}[clean != ""]), nil
}
func (f appChatSurfaceFacade) devDoctorMD(ctx context.Context, q *dbgen.Queries) (plugindesk.ChatSemanticMessage, error) {
	proj, repo, rErr := f.activeProjectRepo()
	name, disk := map[bool]string{true: projectDisplayName(proj, repo), false: cmp.Or(f.app.project, "desk")}[rErr == nil], map[bool]string{true: repo.Path, false: cmp.Or(strings.TrimSpace(f.app.authRoot), ".")}[rErr == nil]
	pCtx, cancel := context.WithTimeout(cmp.Or(ctx, context.Background()), developerDBPingTimeout)
	defer cancel()
	pgOK, mode, runs := f.app.db.Ping(pCtx) == nil, "unknown", 0
	if pgOK {
		_ = q.CoordinatorEnsureSettings(pCtx)
		st, _ := q.CoordinatorGetSettings(pCtx)
		rs, _ := q.DayListActiveRuns(pCtx)
		mode, runs = cmp.Or(st.Mode, mode), len(rs)
	}
	mb, pct, ok := statFreeDiskSpace(disk)
	return chatMD(fmt.Sprintf("**🩺 Doctor (`%s`)**\n• PostgreSQL: **%s** · Координатор: `%s` · Активных запусков: **%d**", name, map[bool]string{true: "OK", false: "ERROR"}[pgOK], mode, runs) + map[bool]string{true: fmt.Sprintf("\n• Диск: **%d MiB** свободно (%.1f%%)", mb, pct)}[ok]), nil
}
func (f appChatSurfaceFacade) devGitMD(ctx context.Context, redaction pluginapi.NotifyRedactionMode) (plugindesk.ChatSemanticMessage, error) {
	proj, repo, err := f.activeProjectRepo()
	if err != nil {
		return plugindesk.ChatSemanticMessage{}, err
	}
	target := cmp.Or(strings.TrimSpace(branchesFor(f.app).ActiveBranch()), strings.TrimSpace(repo.Branch), "main")
	active, sha := readRepoGitHead(ctx, repo.Path, target)
	gCtx, cancel := context.WithTimeout(cmp.Or(ctx, context.Background()), developerGitCmdTimeout)
	defer cancel()
	out, _ := exec.CommandContext(gCtx, "git", "-C", repo.Path, "status", "--porcelain").Output()
	dirty := len(slices.DeleteFunc(strings.Split(strings.TrimSpace(string(out)), "\n"), func(s string) bool { return strings.TrimSpace(s) == "" }))
	res := fmt.Sprintf("**🌿 Git (`%s`)**\n• Ветка: `%s` → `%s` (`%s`) · Дерево: **%s**", projectDisplayName(proj, repo), active, target, sha, map[bool]string{true: "clean", false: fmt.Sprintf("dirty (%d)", dirty)}[dirty == 0])
	if redaction != pluginapi.NotifyRedactionMetadataOnly {
		logOut, _ := exec.CommandContext(gCtx, "git", "-C", repo.Path, "log", "-n", strconv.Itoa(developerGitCommitLimit), "--format=%h %s (%cr)", target).Output()
		for _, ln := range strings.Split(strings.TrimSpace(string(logOut)), "\n") {
			res += map[bool]string{true: "\n• `" + strings.ReplaceAll(strings.TrimSpace(ln), "`", "'") + "`"}[strings.TrimSpace(ln) != ""]
		}
	}
	return chatMD(res), nil
}
func (f appChatSurfaceFacade) devBreakerMD(ctx context.Context, q *dbgen.Queries) (plugindesk.ChatSemanticMessage, error) {
	opCtx := runtime.ChatOperatorContext(ctx)
	_ = q.CoordinatorEnsureSettings(opCtx)
	cur, err := q.CoordinatorGetSettings(opCtx)
	if err != nil {
		return plugindesk.ChatSemanticMessage{}, err
	}
	if eng := f.app.coordination().CoordinatorEngine(); eng != nil {
		if sup, ok := eng.ResolveSupervisor().(supervisorBreakerController); ok && sup != nil {
			sup.ResetBreaker()
		}
	}
	updated, err := q.CoordinatorUpdateSettings(opCtx, dbgen.CoordinatorUpdateSettingsParams{Mode: map[bool]string{true: coordinator.ModeSuggest, false: cur.Mode}[cur.Mode == coordinator.ModePaused], MaxParallel: cur.MaxParallel, WaveBudget: cur.WaveBudget, DefaultProfile: cur.DefaultProfile})
	if rev, rErr := q.GetDeskRev(opCtx); err == nil && rErr == nil {
		f.app.stream.Publish(deskkit.StreamEvent{Rev: rev, Kind: "coordinator", Private: true})
	}
	return chatMD(fmt.Sprintf("⚡ **Breaker сброшен** · Режим Координатора: `%s`", updated.Mode)), err
}
func (f appChatSurfaceFacade) devRetryMD(ctx context.Context, q *dbgen.Queries, target string) (plugindesk.ChatSemanticMessage, error) {
	opCtx := runtime.ChatOperatorContext(ctx)
	rows, err := q.CoordinatorListDispatches(ctx, developerFleetScanLimit)
	if err != nil {
		return plugindesk.ChatSemanticMessage{}, err
	}
	eng, retried := f.app.coordination().CoordinatorEngine(), 0
	for _, p := range rows {
		repoKey, effProfile := cmp.Or(strings.TrimSpace(p.Repo), strings.TrimSpace(f.app.project)), cmp.Or(strings.TrimSpace(p.ProfileID), "default")
		if retried >= developerRetryBatchLimit || !isRetryableDispatchStatus(p.Status) || repoKey == "" || (f.app.project != "" && repoKey != f.app.project) || (target != "" && strconv.FormatInt(p.ID, 10) != target && !strings.EqualFold(strings.TrimSpace(p.TaskKey), target)) {
			continue
		}
		if p.Status == coordinator.DispatchStalled && eng != nil && eng.Dispatcher().Supervisor != nil {
			pgops.LogNonFatalErrf(eng.Dispatcher().Supervisor.StopDispatch(opCtx, p.ID), "chat.dev.retry.stop_stalled(id=%d)", p.ID)
		}
		if pgx.BeginFunc(opCtx, f.app.db, func(tx pgx.Tx) error {
			txq := dbgen.New(tx)
			err := coord.CheckParallelCapacity(opCtx, txq)
			if err == nil {
				_ = txq.CoordinatorDeletePendingForTaskPart(opCtx, dbgen.CoordinatorDeletePendingForTaskPartParams{TaskKey: p.TaskKey, PartKey: p.PartKey})
				_, err = txq.CoordinatorInsertQueuedRetry(opCtx, dbgen.CoordinatorInsertQueuedRetryParams{TaskID: p.TaskID, TaskKey: p.TaskKey, TaskTitle: p.TaskTitle, PartKey: p.PartKey, PlanVersion: p.PlanVersion, Repo: repoKey, Priority: p.Priority, ProfileID: effProfile, Holder: coord.Holder(effProfile, p.TaskKey, p.PartKey), BaseRef: p.BaseRef, StackBasePart: p.StackBasePart, StackBaseBranch: p.StackBaseBranch, StackBaseSha: p.StackBaseSha, TriggerEvent: "chat_dev_retry", TriggerRev: p.TriggerRev, Paths: p.Paths})
			}
			return err
		}) == nil {
			retried++
		}
	}
	return map[bool]plugindesk.ChatSemanticMessage{true: chatMD(fmt.Sprintf("🔁 Повторно поставлено в очередь: **%d**", retried)), false: {Text: "Нет failed/stalled запусков для повтора.", Format: pluginapi.ChatFormatPlain}}[retried > 0], nil
}
func (f appChatSurfaceFacade) devPruneMD(ctx context.Context, q *dbgen.Queries, execute bool) (plugindesk.ChatSemanticMessage, error) {
	proj, repo, err := f.activeProjectRepo()
	if err != nil {
		return plugindesk.ChatSemanticMessage{}, err
	}
	protected := map[string]bool{filepath.Clean(repo.Path): true}
	add := func(p string) {
		if strings.TrimSpace(p) != "" {
			protected[filepath.Clean(p)] = true
		}
	}
	ids, _ := q.RunSnapshotListActiveRunIDsByRepo(ctx, proj)
	for _, id := range ids {
		m, _ := q.RunSnapshotGetRunMeta(ctx, id)
		add(m.Root)
	}
	ds, _ := q.CoordinatorListActiveDispatches(ctx)
	for _, d := range ds {
		add(d.WorktreePath)
	}
	if execute {
		res, err := repo.PruneSafeWorktrees(ctx, developerWorktreeStaleAfter, protected)
		return chatMD(fmt.Sprintf("🧹 **Очистка worktree (`%s`)**: удалено **%d**, ошибок **%d**", projectDisplayName(proj, repo), len(res.Pruned), len(res.Errors))), err
	}
	audit, err := repo.ClassifyStaleWorktrees(ctx, developerWorktreeStaleAfter, protected)
	return chatMD(fmt.Sprintf("**🧹 Аудит worktree (`%s`)**\n• Готовы к очистке: **%d** · Требуют внимания: **%d**", projectDisplayName(proj, repo), len(audit.SafeToPrune), len(audit.NeedsAttention)), map[bool][][]pluginapi.ChatButton{true: plugindesk.BuildChatDeveloperPruneConfirmButtons()}[err == nil && len(audit.SafeToPrune) > 0]...), err
}
func handleChatCardStreamEvent(ctx context.Context, a *App, ev coordination.StreamEvent) {
	if a == nil || a.db == nil || ev.Private {
		return
	}
	if rt := currentPlugins(a); rt != nil && rt.ChatBridgeManager() != nil {
		rt.ChatBridgeManager().RecordProcessedEventKind(ev.Kind, 1)
	}
	if ev.Kind == "coordinator_card" && ev.Request > 0 {
		qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if r, err := dbgen.New(a.db).CoordinatorCardGetByID(qCtx, ev.Request); err == nil {
			pushChatActionCards(qCtx, a, []coordination.CoordinatorActionCardView{{ID: r.ID, Kind: r.Kind, RiskLevel: r.RiskLevel, TaskKey: r.TaskKey, PartKey: r.PartKey, Title: r.Title, Summary: r.Summary, Confidentiality: r.Confidentiality, Status: r.Status}})
		}
	}
}
func startChatStreamSubscriber(a *App, topic string, handle func(context.Context, coordination.StreamEvent)) {
	if a == nil {
		return
	}
	a.warmupMu.Lock()
	ctx := a.warmupCtx
	if ctx == nil || ctx.Err() != nil {
		a.warmupMu.Unlock()
		return
	}
	a.warmupWG.Add(2)
	a.warmupMu.Unlock()
	evCh := make(chan coordination.StreamEvent, 32)
	go func() {
		defer func() { close(evCh); a.warmupWG.Done() }()
		_ = a.stream.Subscribe(ctx, sse.Subscription{Client: &coordination.CoordinatorSSEAdapter{Events: evCh}, Topics: []string{topic}})
	}()
	go func() {
		defer a.warmupWG.Done()
		for ev := range evCh {
			handle(ctx, ev)
		}
	}()
}
func pushChatActionCards(ctx context.Context, a *App, cards []coordination.CoordinatorActionCardView) {
	rt := currentPlugins(a)
	if rt == nil || rt.ChatBridgeManager() == nil || rt.ChatBridgeManager().Count() == 0 {
		return
	}
	for _, c := range cards {
		if c.ID > 0 && c.Status == "pending" && !strings.EqualFold(strings.TrimSpace(c.Confidentiality), "private") {
			_ = rt.ChatBridgeManager().NotifyActionCardAll(ctx, plugindesk.ChatActionCard{ID: c.ID, Kind: c.Kind, RiskLevel: c.RiskLevel, TaskKey: c.TaskKey, Part: c.PartKey, Title: c.Title, Summary: c.Summary, Confidentiality: c.Confidentiality}, "live")
		}
	}
}
func handleChatWatchedTaskStreamEvent(a *App, ev coordination.StreamEvent) {
	taskKey, ok := plugindesk.NormalizeWatchTaskKey(ev.Task)
	meta, sig := classifyWatchedTaskEvent(ev.Kind)
	rt := currentPlugins(a)
	if a == nil || ev.Private || !ok || !sig || rt == nil || rt.ChatBridgeManager() == nil || !rt.ChatBridgeManager().IsTaskWatchedAny(taskKey) {
		return
	}
	payload := buildWatchedTaskNotifyPayload(taskKey, ev, meta)
	if meta.autoUnwatch {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = rt.NotifyWatchedTaskEventSync(ctx, taskKey, payload)
		cancel()
		for _, b := range rt.ChatBridgeManager().Bridges() {
			b.UnwatchTask(taskKey)
		}
	} else {
		rt.NotifyWatchedTaskEvent(taskKey, payload)
	}
	wakeChiefForWatchedTask(a, taskKey, ev)
}
