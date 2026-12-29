package runtime

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/processenv"
	"vernier/internal/schedule"
)

// MissingUIHTML is served on "/" when the embedded UI bundle has not been built.
const MissingUIHTML = `<!doctype html>
<html lang="ru"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Vernier</title>
<style>body{font-family:system-ui,-apple-system,sans-serif;max-width:40rem;margin:4rem auto;padding:0 1.5rem;line-height:1.5;color:#1f2328}code{background:#f3f4f6;padding:.15rem .35rem;border-radius:4px}</style>
</head><body><h1>Vernier Desk UI не собран</h1>
<p>Встроенный бандл <code>internal/desk/ui/dist</code> отсутствует в этом бинарнике.</p>
<p>Соберите UI и перезапустите сервер командой <code>make web-build &amp;&amp; make build</code> или передайте <code>-ui-dir internal/desk/ui/dist</code>.</p>
</body></html>
`

// EmbeddedUIFS returns the ui/dist subtree if an embedded UI bundle exists.
func EmbeddedUIFS(fsys fs.FS) (fs.FS, bool) {
	if _, err := fs.Stat(fsys, "ui/dist/index.html"); err != nil {
		return nil, false
	}
	sub, err := fs.Sub(fsys, "ui/dist")
	return sub, err == nil
}

// ServeUIHandler serves static UI assets with SPA fallback to index.html,
// or MissingUIHTML when ui is nil.
func ServeUIHandler(ui fs.FS) http.Handler {
	if ui != nil {
		fileServer := http.FileServer(http.FS(ui))
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			clean := path.Clean("/" + req.URL.Path)
			rel := strings.TrimPrefix(clean, "/")
			if info, err := fs.Stat(ui, rel); rel == "" || rel == "index.html" || (err == nil && !info.IsDir()) {
				fileServer.ServeHTTP(w, req)
				return
			}
			isBlocked := clean == "/api" || clean == "/files" || clean == "/assets" ||
				strings.HasPrefix(clean, "/api/") || strings.HasPrefix(clean, "/files/") || strings.HasPrefix(clean, "/assets/")
			if req.Method == http.MethodGet && !isBlocked && path.Ext(clean) == "" && strings.Contains(req.Header.Get("Accept"), "text/html") {
				if data, err := fs.ReadFile(ui, "index.html"); err == nil {
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(data)
					return
				}
			}
			http.NotFound(w, req)
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/" || req.URL.Path == "/index.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(MissingUIHTML))
			return
		}
		http.NotFound(w, req)
	})
}

// ComputeUIVersion hashes all embedded UI files under root into a stable 24-hex version string.
func ComputeUIVersion(fsys fs.ReadFileFS, root string) string {
	var paths []string
	_ = fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			paths = append(paths, p)
		}
		return err
	})
	sort.Strings(paths)
	h := sha256.New()
	for _, name := range paths {
		data, err := fsys.ReadFile(name)
		if err != nil {
			panic(err)
		}
		sum := sha256.Sum256(data)
		h.Write([]byte(name))
		h.Write([]byte{0})
		h.Write(sum[:])
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}

func ResolveDefaultDeskPort() int {
	if p, err := strconv.Atoi(processenv.ParseRunnerEnv(nil).Port); err == nil && p >= 1 && p <= 65535 {
		return p
	}
	return 8791
}
func DefaultDeskHost() string { return fmt.Sprintf("127.0.0.1:%d", ResolveDefaultDeskPort()) }
func FetchOpenAPISpecJSON(h http.Handler, host, operatorToken string) ([]byte, error) {
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/openapi.json", nil)
	req.Host = host
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Authorization", "Bearer "+operatorToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		return nil, fmt.Errorf("openapi export failed with HTTP %d: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.Bytes(), nil
}
func APIBodyLimitForRequest(r *http.Request, reviewArtifactLimit, backupUploadLimit int64) int64 {
	if r != nil && r.Method == http.MethodPost {
		switch r.URL.Path {
		case "/api/review-artifacts":
			return reviewArtifactLimit
		case "/api/backup/verify", "/api/backup/restore":
			return backupUploadLimit
		}
	}
	return deskkit.MaxAPIBodyBytes
}
func ResolveSSETopic(p deskkit.Principal, operatorTopic, agentTopic string) (string, bool) {
	if p.Role == deskkit.RoleOperator && p.CanReviewOrMerge() {
		return operatorTopic, true
	}
	if p.Role == deskkit.RoleOperator || p.Role == deskkit.RoleAgent {
		return agentTopic, true
	}
	return "", false
}

// PreLockTaskCollector deduplicates task UUIDs to pre-lock before revision acquisition.
type PreLockTaskCollector struct {
	ctx       context.Context
	q         *dbgen.Queries
	isTaskRef func(string) bool
	seen      map[string]struct{}
	ids       []string
}

func NewPreLockTaskCollector(ctx context.Context, q *dbgen.Queries, isTaskRef func(string) bool) *PreLockTaskCollector {
	return &PreLockTaskCollector{ctx: ctx, q: q, isTaskRef: isTaskRef, seen: make(map[string]struct{})}
}
func (tc *PreLockTaskCollector) Len() int { return len(tc.ids) }
func (tc *PreLockTaskCollector) Add(id string) {
	if id = strings.TrimSpace(id); deskkit.IsUUID(id) {
		if _, dup := tc.seen[id]; !dup {
			tc.seen[id], tc.ids = struct{}{}, append(tc.ids, id)
		}
	}
}
func (tc *PreLockTaskCollector) AddAll(ids []string) {
	for _, id := range ids {
		tc.Add(id)
	}
}
func (tc *PreLockTaskCollector) SortedIDs() []string { slices.Sort(tc.ids); return tc.ids }
func (tc *PreLockTaskCollector) AddByNumber(num int) {
	if num > 0 {
		n32 := int32(num)
		if id, err := tc.q.SubmitGetTaskIDByNumber(tc.ctx, &n32); err == nil {
			tc.Add(id)
		}
	}
}
func (tc *PreLockTaskCollector) AddRef(ref string) {
	if ref = strings.TrimSpace(ref); deskkit.IsUUID(ref) {
		tc.Add(ref)
		return
	}
	if upper := strings.ToUpper(ref); tc.isTaskRef != nil && tc.isTaskRef(upper) {
		if _, numPart, ok := strings.Cut(upper, "-"); ok {
			if num, err := strconv.Atoi(numPart); err == nil {
				tc.AddByNumber(num)
			}
		}
	}
}
func (tc *PreLockTaskCollector) AddRefs(refs []string) {
	for _, ref := range refs {
		tc.AddRef(ref)
	}
}

// ScheduleWaitingBlocker holds a normalized schedule waiting blocker for actionability overlays.
type ScheduleWaitingBlocker struct {
	Task, Part, Reason, Hint     string
	BlockedByTask, BlockedByPart string
}
type ScheduleWaitingReasonMap struct{ Deadlock, PendingResult, PathConflict string }

// BuildScheduleWaitingBlockers filters waiting schedule entries by repoFilter
// and maps their highest-priority blocking reason.
func BuildScheduleWaitingBlockers(waiting []schedule.Waiting, repoFilter string, reasons ScheduleWaitingReasonMap) []ScheduleWaitingBlocker {
	blockers := make([]ScheduleWaitingBlocker, 0, len(waiting))
	for _, w := range waiting {
		if repoFilter != "" && w.Repo != "" && w.Repo != repoFilter {
			continue
		}
		mapped, best, ok := selectScheduleWaitingReason(w.Reasons, reasons)
		if !ok {
			continue
		}
		b := ScheduleWaitingBlocker{Task: w.Task, Part: w.Part, Reason: mapped, Hint: cmp.Or(strings.TrimSpace(w.UnblockHint), strings.TrimSpace(best.Message), strings.TrimSpace(w.Reason))}
		if best.Owner != nil {
			b.BlockedByTask, b.BlockedByPart = best.Owner.Task, best.Owner.Part
		}
		blockers = append(blockers, b)
	}
	return blockers
}

func selectScheduleWaitingReason(reasons []schedule.Reason, mappedReasons ScheduleWaitingReasonMap) (string, schedule.Reason, bool) {
	var bestReason schedule.Reason
	bestMapped, bestPrio := "", 0
	for _, r := range reasons {
		mapped, prio := "", 0
		switch r.Code {
		case schedule.ReasonPendingResultDeadlock:
			mapped, prio = mappedReasons.Deadlock, 3
		case "pending_result":
			mapped, prio = mappedReasons.PendingResult, 2
		case "path_conflict":
			mapped, prio = mappedReasons.PathConflict, 1
		}
		if prio > bestPrio {
			bestMapped, bestReason, bestPrio = mapped, r, prio
		}
	}
	return bestMapped, bestReason, bestPrio > 0
}

// ResolveActionabilityViewer resolves the actor ID used to partition actionability items.
func ResolveActionabilityViewer(ctx context.Context, q *dbgen.Queries) (string, error) {
	p := deskkit.PrincipalFromContext(ctx)
	id := strings.TrimSpace(p.ActorID)
	if p.CanReviewOrMerge() {
		return cmp.Or(id, "local"), nil
	}
	if !p.IsAgent() || id == "" {
		return "", nil
	}
	actor, err := q.IdentityGetActor(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil || actor.Kind != "agent" || actor.DisabledAt != nil {
		return "", err
	}
	return id, nil
}

// TelegramOperatorContext attaches the interactive chat operator principal to ctx.
func TelegramOperatorContext(ctx context.Context) context.Context {
	return deskkit.WithPrincipal(cmp.Or(ctx, context.Background()), deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:telegram"})
}
func ChatOperatorContext(ctx context.Context) context.Context { return TelegramOperatorContext(ctx) }

type (
	ChatPendingItem struct {
		GateLevel, Kind, TaskKey, Part, Title, Summary, QuestionID, Confidentiality string
		ReviewID, Rev                                                               int64
	}
	ChatActionCard struct {
		ID                                                              int64
		Kind, RiskLevel, TaskKey, Part, Title, Summary, Confidentiality string
	}
	ChatWaveState struct {
		Mode                                              string
		MaxParallel, WaveBudget, ActiveRuns, PendingCards int
	}
	// ChatDeskDeps wires Desk database and command callbacks into ChatDeskBridge.
	ChatDeskDeps struct {
		Queries               func() (*dbgen.Queries, error)
		WakeCoordinator       func(ctx context.Context, instruction string) (summary string, cardCount int, err error)
		WakeCoordinatorStream func(ctx context.Context, instruction string, onDelta func(delta string)) (summary string, cardCount int, err error)
		ApplyAnswer           func(ctx context.Context, taskKey string, letterID int64, answer string, rev int64) error
		ResolveRunnerTask     func(ctx context.Context, taskKey string) (taskID, key string, err error)
		ApplyStopRun          func(ctx context.Context, taskID string, runID int64, holder string, rev int64) error
		StopRunnerBestEffort  func(taskID string, runID int64, holder string)
		ApplyDecision         func(ctx context.Context, reviewID, rev int64, action, reason string) error
		DecideActionCard      func(ctx context.Context, cardID int64, decision string) (string, error)
		SetCoordinatorPaused  func(ctx context.Context, paused bool) (mode string, err error)
		GetCoordinatorMode    func(ctx context.Context) (mode string, err error)
		UpdateWaveControl     func(ctx context.Context, action, value string) (ChatWaveState, error)
		ApproveDecisionAction string
		ReturnDecisionAction  string
	}
	// ChatDeskBridge implements core Desk operations for interactive chat surfaces via injected callbacks.
	ChatDeskBridge      struct{ deps ChatDeskDeps }
	TelegramPendingItem = ChatPendingItem
	TelegramActionCard  = ChatActionCard
	TelegramWaveState   = ChatWaveState
	TelegramDeskDeps    = ChatDeskDeps
	TelegramDeskBridge  = ChatDeskBridge
)

func NewChatDeskBridge(deps ChatDeskDeps) *ChatDeskBridge     { return &ChatDeskBridge{deps: deps} }
func NewTelegramDeskBridge(deps ChatDeskDeps) *ChatDeskBridge { return NewChatDeskBridge(deps) }

func (b *ChatDeskBridge) queries() (*dbgen.Queries, error) {
	if b == nil || b.deps.Queries == nil {
		return nil, errors.New("chat bridge: desk app database unavailable")
	}
	return b.deps.Queries()
}
func (b *ChatDeskBridge) ChatStateQueries() (*dbgen.Queries, error)     { return b.queries() }
func (b *ChatDeskBridge) TelegramStateQueries() (*dbgen.Queries, error) { return b.queries() }

func (b *ChatDeskBridge) SendCoordinatorPrompt(ctx context.Context, text string) (string, error) {
	if _, err := b.queries(); err != nil || strings.TrimSpace(text) == "" {
		return "", cmp.Or(err, errors.New("chat bridge: prompt text is empty"))
	}
	summary, cards, err := b.deps.WakeCoordinator(ChatOperatorContext(ctx), strings.TrimSpace(text))
	if err != nil {
		return "", err
	}
	return cmp.Or(strings.TrimSpace(summary), map[bool]string{true: fmt.Sprintf("Координатор обработал запрос (карточек: %d).", cards), false: "Сообщение передано Координатору."}[cards > 0]), nil
}
func (b *ChatDeskBridge) AnswerQuestion(ctx context.Context, taskKey, questionID, text string) (string, error) {
	q, err := b.queries()
	letterID, pErr := strconv.ParseInt(strings.TrimSpace(questionID), 10, 64)
	if err := cmp.Or(err, pErr); err != nil || letterID <= 0 {
		return "", cmp.Or(err, errors.New("chat bridge: invalid question_id"))
	}
	if rev, rErr := q.GetDeskRev(ctx); rErr != nil {
		err = rErr
	} else {
		err = b.deps.ApplyAnswer(ChatOperatorContext(ctx), strings.TrimSpace(taskKey), letterID, strings.TrimSpace(text), rev)
	}
	return fmt.Sprintf("Ответ на вопрос #%d записан.", letterID), err
}
func (b *ChatDeskBridge) GetShiftStatus(ctx context.Context) (string, error) {
	q, err := b.queries()
	if err != nil {
		return "", err
	}
	rev, rErr := q.GetDeskRev(ctx)
	runs, aErr := q.DayListActiveRuns(ctx)
	pendingItems, pErr := b.ListPending(ctx)
	if err := cmp.Or(rErr, aErr, pErr); err != nil {
		return "", err
	}
	blockers := 0
	for _, item := range pendingItems {
		if item.GateLevel == "A3" {
			blockers++
		}
	}
	header := fmt.Sprintf("Смена Vernier (rev %d)\nАктивных запусков: %d\nОжидают решения: %d\nКритических блокеров: %d", rev, len(runs), len(pendingItems), blockers)
	if mode, mErr := b.GetCoordinatorMode(ctx); mErr == nil && strings.TrimSpace(mode) != "" {
		header += "\nРежим Координатора: " + strings.TrimSpace(mode)
	}
	lines := []string{header}
	for i := range min(len(runs), 5) {
		lines = append(lines, fmt.Sprintf("- VRN-%d %s (run #%d)", runs[i].Number, runs[i].Part, runs[i].ID))
	}
	return strings.Join(lines, "\n"), nil
}
func (b *ChatDeskBridge) ListPending(ctx context.Context) ([]ChatPendingItem, error) {
	q, err := b.queries()
	if err != nil {
		return nil, err
	}
	rev, rErr := q.GetDeskRev(ctx)
	blockers, bErr := q.DayListCriticalPriorities(ctx)
	reviews, revErr := q.DayListReviewPriorities(ctx)
	questions, qErr := q.DayListQuestionPriorities(ctx, true)
	merges, mErr := q.DayListMergePriorities(ctx)
	if err := cmp.Or(rErr, bErr, revErr, qErr, mErr); err != nil {
		return nil, err
	}
	items := make([]ChatPendingItem, 0, len(blockers)+len(merges)+len(reviews)+len(questions))
	for _, c := range blockers {
		conf := "public"
		if row, lErr := q.NotifyGetLetterStatusPrivate(ctx, c.LetterID); lErr != nil || row.Private {
			conf = "private"
		}
		items = append(items, ChatPendingItem{GateLevel: "A3", Kind: "critical", TaskKey: formatChatTaskKey(c.Number), Part: strings.TrimSpace(c.Part), Title: strings.TrimSpace(c.ChangeText), Summary: strings.TrimSpace(c.ChangeText), QuestionID: strconv.FormatInt(c.LetterID, 10), Rev: rev, Confidentiality: conf})
	}
	for _, m := range merges {
		partLabel := map[bool]string{true: fmt.Sprintf("частей: %d", m.PartsDue)}[m.PartsDue > 0]
		items = append(items, ChatPendingItem{GateLevel: "A4", Kind: "merge", TaskKey: formatChatTaskKey(m.Number), Part: partLabel, Title: strings.TrimSpace(m.Title), Summary: strings.TrimSpace(m.Title), Rev: rev, Confidentiality: "public"})
	}
	for _, r := range reviews {
		items = append(items, ChatPendingItem{GateLevel: "A2", Kind: strings.TrimSpace(r.Kind), TaskKey: formatChatTaskKey(r.Number), Part: strings.TrimSpace(r.Part), Title: strings.TrimSpace(r.Title), Summary: strings.TrimSpace(r.Title), ReviewID: r.ID, Rev: rev, Confidentiality: "public"})
	}
	slices.SortFunc(questions, func(a, b dbgen.DayListQuestionPrioritiesRow) int { return cmp.Compare(b.LetterID, a.LetterID) })
	for _, qRow := range questions {
		items = append(items, ChatPendingItem{GateLevel: "A1", Kind: "question", TaskKey: formatChatTaskKey(qRow.Number), Title: strings.TrimSpace(qRow.Title), Summary: strings.TrimSpace(qRow.Title), QuestionID: strconv.FormatInt(qRow.LetterID, 10), Rev: rev, Confidentiality: "public"})
	}
	return items, nil
}
func (b *ChatDeskBridge) SetCoordinatorPaused(ctx context.Context, paused bool) (string, error) {
	if _, err := b.queries(); err != nil || b.deps.SetCoordinatorPaused == nil {
		return "", cmp.Or(err, errors.New("chat bridge: coordinator pause callback unavailable"))
	}
	return b.deps.SetCoordinatorPaused(ChatOperatorContext(ctx), paused)
}
func (b *ChatDeskBridge) GetCoordinatorMode(ctx context.Context) (string, error) {
	if b != nil && b.deps.GetCoordinatorMode != nil {
		return b.deps.GetCoordinatorMode(ChatOperatorContext(ctx))
	}
	q, err := b.queries()
	if err != nil {
		return "", err
	}
	st, err := q.CoordinatorGetSettings(ctx)
	return strings.TrimSpace(st.Mode), err
}
func (b *ChatDeskBridge) GetWaveState(ctx context.Context) (ChatWaveState, error) {
	q, err := b.queries()
	if err != nil {
		return ChatWaveState{}, err
	}
	st, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		return ChatWaveState{}, err
	}
	runs, _ := q.DayListActiveRuns(ctx)
	cards, _ := q.CoordinatorCardListPendingPublic(ctx, 32)
	return ChatWaveState{Mode: strings.TrimSpace(st.Mode), MaxParallel: int(st.MaxParallel), WaveBudget: int(st.WaveBudget), ActiveRuns: len(runs), PendingCards: len(cards)}, nil
}
func (b *ChatDeskBridge) UpdateWaveControl(ctx context.Context, action, value string) (ChatWaveState, error) {
	if b.deps.UpdateWaveControl != nil {
		return b.deps.UpdateWaveControl(ChatOperatorContext(ctx), action, value)
	}
	q, err := b.queries()
	if err != nil {
		return ChatWaveState{}, err
	}
	st, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		return ChatWaveState{}, err
	}
	act, val := strings.ToLower(strings.TrimSpace(action)), strings.ToLower(strings.TrimSpace(value))
	mode, parallel, budget, pauseReason := strings.TrimSpace(st.Mode), int(st.MaxParallel), int(st.WaveBudget), st.PauseReason
	switch act {
	case "refresh":
		return b.GetWaveState(ctx)
	case "mode":
		if val != "armed" && val != "suggest" && val != "paused" {
			return ChatWaveState{}, fmt.Errorf("chat bridge: invalid wave mode %q", value)
		}
		mode, pauseReason = val, map[bool]string{true: "paused via chat /wave"}[val == "paused"]
	case "parallel":
		next, ok := applyWaveNumericDelta(parallel, val, 1, 1, 16)
		if !ok {
			return ChatWaveState{}, fmt.Errorf("chat bridge: invalid parallel value %q", value)
		}
		parallel = next
	case "budget":
		if val == "unlim" {
			budget = 0
		} else if next, ok := applyWaveNumericDelta(budget, val, 5, 0, 500); ok {
			budget = next
		} else {
			return ChatWaveState{}, fmt.Errorf("chat bridge: invalid budget value %q", value)
		}
	default:
		return ChatWaveState{}, fmt.Errorf("chat bridge: unsupported wave action %q", action)
	}
	if _, err := q.CoordinatorUpdateSettings(ctx, dbgen.CoordinatorUpdateSettingsParams{Mode: mode, MaxParallel: int32(parallel), WaveBudget: int32(budget), DefaultProfile: st.DefaultProfile, PauseReason: pauseReason, PausedByBreaker: st.PausedByBreaker && mode == "paused"}); err != nil {
		return ChatWaveState{}, err
	}
	return b.GetWaveState(ctx)
}
func applyWaveNumericDelta(cur int, val string, step, minVal, maxVal int) (int, bool) {
	if val == "inc" {
		return min(cur+step, maxVal), true
	}
	if val == "dec" {
		return max(cur-step, minVal), true
	}
	n, err := strconv.Atoi(val)
	return max(minVal, min(n, maxVal)), err == nil
}
func (b *ChatDeskBridge) SendCoordinatorPromptStream(ctx context.Context, text string, onDelta func(delta string)) (string, error) {
	if b == nil || b.deps.WakeCoordinatorStream == nil {
		return b.SendCoordinatorPrompt(ctx, text)
	}
	if _, err := b.queries(); err != nil || strings.TrimSpace(text) == "" {
		return "", cmp.Or(err, errors.New("chat bridge: prompt text is empty"))
	}
	summary, cards, err := b.deps.WakeCoordinatorStream(ChatOperatorContext(ctx), strings.TrimSpace(text), onDelta)
	if err != nil {
		return "", err
	}
	return cmp.Or(strings.TrimSpace(summary), map[bool]string{true: fmt.Sprintf("Координатор обработал запрос (карточек: %d).", cards), false: "Сообщение передано Координатору."}[cards > 0]), nil
}
func formatChatTaskKey(num int32) string {
	return map[bool]string{true: fmt.Sprintf("VRN-%d", num)}[num > 0]
}
func (b *ChatDeskBridge) StopTaskRun(ctx context.Context, taskKey string) (string, error) {
	q, err := b.queries()
	if err != nil {
		return "", err
	}
	taskID, key, err := b.deps.ResolveRunnerTask(ctx, strings.TrimSpace(taskKey))
	if err != nil {
		return "", err
	}
	runs, err := q.HandoffListActiveRunsByTask(ctx, taskID)
	if err != nil || len(runs) == 0 {
		return fmt.Sprintf("Нет активных запусков для %s.", key), err
	}
	for _, run := range runs {
		if rev, rErr := q.GetDeskRev(ctx); rErr != nil {
			return "", rErr
		} else if err := b.deps.ApplyStopRun(ChatOperatorContext(ctx), taskID, run.ID, run.Holder, rev); err != nil {
			return "", err
		}
		b.deps.StopRunnerBestEffort(taskID, run.ID, run.Holder)
	}
	return fmt.Sprintf("Остановлено запусков для %s: %d.", key, len(runs)), nil
}
func (b *ChatDeskBridge) DecideReview(ctx context.Context, reviewID, rev int64, action, reason string) (string, error) {
	act := strings.ToLower(strings.TrimSpace(action))
	if _, err := b.queries(); err != nil || reviewID <= 0 || rev <= 0 || (act != b.deps.ApproveDecisionAction && act != b.deps.ReturnDecisionAction) {
		return "", cmp.Or(err, errors.New("chat bridge: invalid decision parameters"))
	}
	return b.decideReviewWithStaleHandling(ctx, reviewID, rev, act, strings.TrimSpace(reason))
}
func (b *ChatDeskBridge) DecideProposal(ctx context.Context, letterID, rev int64, action string) (string, error) {
	act := strings.ToLower(strings.TrimSpace(action))
	q, err := b.queries()
	if err != nil || letterID <= 0 || rev <= 0 || (act != "take" && act != "dismiss") || b.deps.ApplyDecision == nil {
		return "", cmp.Or(err, errors.New("chat bridge: invalid proposal decision parameters"))
	}
	doneMsg := fmt.Sprintf("✅ Предложение #%d уже обработано ранее.", letterID)
	if row, lErr := q.NotifyGetLetterStatusPrivate(ctx, letterID); lErr == nil {
		if row.Private {
			return "", errors.New("chat bridge: private proposal cannot be decided remotely")
		}
		if row.Status != "pending" {
			return doneMsg, nil
		}
	}
	opCtx := ChatOperatorContext(ctx)
	if err = b.deps.ApplyDecision(opCtx, letterID, rev, act, ""); err != nil {
		if isAlreadyResolvedTelegramErr(err) {
			return doneMsg, nil
		}
		if !isTelegramStaleErr(err) {
			return "", err
		}
		if row, lErr := q.NotifyGetLetterStatusPrivate(ctx, letterID); lErr == nil && row.Status != "pending" {
			return doneMsg, nil
		}
		freshRev, rErr := q.GetDeskRev(ctx)
		if rErr != nil || freshRev <= rev {
			return "", errors.New(telegramReviewStaleErrMsg)
		}
		if err = b.deps.ApplyDecision(opCtx, letterID, freshRev, act, ""); err != nil && !isAlreadyResolvedTelegramErr(err) {
			return "", err
		} else if err != nil {
			return doneMsg, nil
		}
	}
	return map[bool]string{true: fmt.Sprintf("✅ Предложение #%d принято в работу.", letterID), false: fmt.Sprintf("❌ Предложение #%d отклонено.", letterID)}[act == "take"], nil
}
func (b *ChatDeskBridge) ListPendingCards(ctx context.Context) ([]ChatActionCard, error) {
	q, err := b.queries()
	var rows []dbgen.CoordinatorActionCard
	if err == nil {
		coord.ReconcilePendingCardsLightweight(ctx, q)
		rows, err = q.CoordinatorCardListPendingPublic(ctx, 10)
	}
	cards := make([]ChatActionCard, 0, len(rows))
	for _, r := range rows {
		if !strings.EqualFold(strings.TrimSpace(r.Confidentiality), "private") {
			cards = append(cards, ChatActionCard{ID: r.ID, Kind: strings.TrimSpace(r.Kind), RiskLevel: strings.TrimSpace(r.RiskLevel), TaskKey: strings.TrimSpace(r.TaskKey), Part: strings.TrimSpace(r.PartKey), Title: strings.TrimSpace(r.Title), Summary: strings.TrimSpace(r.Summary), Confidentiality: cmp.Or(strings.TrimSpace(r.Confidentiality), "public")})
		}
	}
	return cards, err
}
func (b *ChatDeskBridge) DecideActionCard(ctx context.Context, cardID int64, decision string) (string, error) {
	act := strings.ToLower(strings.TrimSpace(decision))
	if _, err := b.queries(); err != nil || cardID <= 0 || (act != "approve" && act != "dismiss") || b.deps.DecideActionCard == nil {
		return "", cmp.Or(err, errors.New("chat bridge: invalid action card decision parameters"))
	}
	return b.decideActionCardWithStaleHandling(ctx, cardID, act)
}
