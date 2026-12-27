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
	"os"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/schedule"
)

// MissingUIHTML is served on "/" when the embedded UI bundle has not been built.
const MissingUIHTML = `<!doctype html>
<html lang="ru">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Vernier</title>
<style>body{font-family:system-ui,-apple-system,sans-serif;max-width:40rem;margin:4rem auto;padding:0 1.5rem;line-height:1.5;color:#1f2328}code{background:#f3f4f6;padding:.15rem .35rem;border-radius:4px}</style>
</head>
<body>
<h1>Vernier Desk UI не собран</h1>
<p>Встроенный бандл <code>internal/desk/ui/dist</code> отсутствует в этом бинарнике.</p>
<p>Соберите UI и перезапустите сервер командой <code>make web-build &amp;&amp; make build</code> или передайте <code>-ui-dir internal/desk/ui/dist</code>.</p>
</body>
</html>
`

// EmbeddedUIFS returns the ui/dist subtree if an embedded UI bundle exists.
func EmbeddedUIFS(fsys fs.FS) (fs.FS, bool) {
	if _, err := fs.Stat(fsys, "ui/dist/index.html"); err != nil {
		return nil, false
	}
	sub, err := fs.Sub(fsys, "ui/dist")
	if err != nil {
		return nil, false
	}
	return sub, true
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
		if err != nil || d.IsDir() {
			return err
		}
		paths = append(paths, p)
		return nil
	})
	sort.Strings(paths)
	h := sha256.New()
	for _, name := range paths {
		data, err := fsys.ReadFile(name)
		if err != nil {
			panic(err)
		}
		h.Write([]byte(name))
		h.Write([]byte{0})
		sum := sha256.Sum256(data)
		h.Write(sum[:])
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}

// ResolveDefaultDeskPort returns the default Desk HTTP port, honoring VRN_PORT when valid.
func ResolveDefaultDeskPort() int {
	raw := strings.TrimSpace(os.Getenv("VRN_PORT"))
	if p, err := strconv.Atoi(raw); err == nil && p >= 1 && p <= 65535 {
		return p
	}
	return 8791
}

// DefaultDeskHost returns the loopback host:port used for local Desk requests.
func DefaultDeskHost() string { return fmt.Sprintf("127.0.0.1:%d", ResolveDefaultDeskPort()) }

// FetchOpenAPISpecJSON executes an in-memory GET /api/openapi.json request against h.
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

// APIBodyLimitForRequest returns the maximum allowed request body size in bytes.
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

// ResolveSSETopic selects the SSE topic authorized for principal p.
func ResolveSSETopic(p deskkit.Principal, operatorTopic, agentTopic string) (string, bool) {
	switch p.Role {
	case deskkit.RoleOperator:
		if p.CanReviewOrMerge() {
			return operatorTopic, true
		}
		return agentTopic, true
	case deskkit.RoleAgent:
		return agentTopic, true
	default:
		return "", false
	}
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
	id = strings.TrimSpace(id)
	if !deskkit.IsUUID(id) {
		return
	}
	if _, dup := tc.seen[id]; dup {
		return
	}
	tc.seen[id] = struct{}{}
	tc.ids = append(tc.ids, id)
}

func (tc *PreLockTaskCollector) AddAll(ids []string) {
	for _, id := range ids {
		tc.Add(id)
	}
}

func (tc *PreLockTaskCollector) SortedIDs() []string {
	slices.Sort(tc.ids)
	return tc.ids
}

func (tc *PreLockTaskCollector) AddByNumber(num int) {
	if num <= 0 {
		return
	}
	n32 := int32(num)
	if id, err := tc.q.SubmitGetTaskIDByNumber(tc.ctx, &n32); err == nil {
		tc.Add(id)
	}
}

func (tc *PreLockTaskCollector) AddRef(ref string) {
	ref = strings.TrimSpace(ref)
	if deskkit.IsUUID(ref) {
		tc.Add(ref)
		return
	}
	upper := strings.ToUpper(ref)
	if tc.isTaskRef == nil || !tc.isTaskRef(upper) {
		return
	}
	if _, numPart, ok := strings.Cut(upper, "-"); ok {
		if num, err := strconv.Atoi(numPart); err == nil {
			tc.AddByNumber(num)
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

// ScheduleWaitingReasonMap maps schedule reason codes to projection overlay reason strings.
type ScheduleWaitingReasonMap struct {
	Deadlock, PendingResult, PathConflict string
}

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
		blocker := ScheduleWaitingBlocker{
			Task:   w.Task,
			Part:   w.Part,
			Reason: mapped,
			Hint:   cmp.Or(strings.TrimSpace(w.UnblockHint), strings.TrimSpace(best.Message), strings.TrimSpace(w.Reason)),
		}
		if best.Owner != nil {
			blocker.BlockedByTask, blocker.BlockedByPart = best.Owner.Task, best.Owner.Part
		}
		blockers = append(blockers, blocker)
	}
	return blockers
}

func selectScheduleWaitingReason(reasons []schedule.Reason, mappedReasons ScheduleWaitingReasonMap) (string, schedule.Reason, bool) {
	var bestReason schedule.Reason
	var bestMapped string
	bestPrio := 0
	for _, r := range reasons {
		var mapped string
		var prio int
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
	// An agent token can belong to a human. It only acts as a viewer of
	// assigned work when its actor is an active agent.
	actor, err := q.IdentityGetActor(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if actor.Kind == "agent" && actor.DisabledAt == nil {
		return id, nil
	}
	return "", nil
}

// TelegramOperatorContext attaches the telegram operator principal to ctx.
func TelegramOperatorContext(ctx context.Context) context.Context {
	return deskkit.WithPrincipal(cmp.Or(ctx, context.Background()), deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:telegram"})
}

// TelegramPendingItem describes a pending A1 question, A2 review, or A3 critical blocker.
type TelegramPendingItem struct {
	GateLevel, Kind, TaskKey, Part string
	Title, Summary, QuestionID     string
	ReviewID, Rev                  int64
	Confidentiality                string
}

// TelegramActionCard describes a pending public Coordinator Action Card.
type TelegramActionCard struct {
	ID                                            int64
	Kind, RiskLevel, TaskKey, Part                string
	Title, Summary, Confidentiality               string
}

// TelegramDeskDeps wires Desk database and command callbacks into TelegramDeskBridge.
type TelegramDeskDeps struct {
	Queries               func() (*dbgen.Queries, error)
	WakeCoordinator       func(ctx context.Context, instruction string) (summary string, cardCount int, err error)
	ApplyAnswer           func(ctx context.Context, taskKey string, letterID int64, answer string, rev int64) error
	ResolveRunnerTask     func(ctx context.Context, taskKey string) (taskID, key string, err error)
	ApplyStopRun          func(ctx context.Context, taskID string, runID int64, holder string, rev int64) error
	StopRunnerBestEffort  func(taskID string, runID int64, holder string)
	ApplyDecision         func(ctx context.Context, reviewID, rev int64, action, reason string) error
	DecideActionCard      func(ctx context.Context, cardID int64, decision string) (string, error)
	SetCoordinatorPaused  func(ctx context.Context, paused bool) (mode string, err error)
	GetCoordinatorMode    func(ctx context.Context) (mode string, err error)
	ApproveDecisionAction string
	ReturnDecisionAction  string
}

// TelegramDeskBridge implements plugindesk.TelegramDeskActions via injected callbacks.
type TelegramDeskBridge struct{ deps TelegramDeskDeps }

func NewTelegramDeskBridge(deps TelegramDeskDeps) *TelegramDeskBridge {
	return &TelegramDeskBridge{deps: deps}
}

func (b *TelegramDeskBridge) queries() (*dbgen.Queries, error) {
	if b == nil || b.deps.Queries == nil {
		return nil, errors.New("telegram bridge: desk app database unavailable")
	}
	return b.deps.Queries()
}

func (b *TelegramDeskBridge) SendCoordinatorPrompt(ctx context.Context, text string) (string, error) {
	if _, err := b.queries(); err != nil || strings.TrimSpace(text) == "" {
		return "", cmp.Or(err, errors.New("telegram bridge: prompt text is empty"))
	}
	summary, cards, err := b.deps.WakeCoordinator(TelegramOperatorContext(ctx), strings.TrimSpace(text))
	if err != nil {
		return "", err
	}
	fallback := map[bool]string{true: fmt.Sprintf("Координатор обработал запрос (карточек: %d).", cards), false: "Сообщение передано Координатору."}[cards > 0]
	return cmp.Or(strings.TrimSpace(summary), fallback), nil
}

func (b *TelegramDeskBridge) AnswerQuestion(ctx context.Context, taskKey, questionID, text string) (string, error) {
	q, err := b.queries()
	letterID, pErr := strconv.ParseInt(strings.TrimSpace(questionID), 10, 64)
	if err := cmp.Or(err, pErr); err != nil || letterID <= 0 {
		return "", cmp.Or(err, errors.New("telegram bridge: invalid question_id"))
	}
	if rev, rErr := q.GetDeskRev(ctx); rErr != nil {
		err = rErr
	} else {
		err = b.deps.ApplyAnswer(TelegramOperatorContext(ctx), strings.TrimSpace(taskKey), letterID, strings.TrimSpace(text), rev)
	}
	return fmt.Sprintf("Ответ на вопрос #%d записан.", letterID), err
}

func (b *TelegramDeskBridge) GetShiftStatus(ctx context.Context) (string, error) {
	q, err := b.queries()
	if err != nil {
		return "", err
	}
	rev, rErr := q.GetDeskRev(ctx)
	runs, aErr := q.DayListActiveRuns(ctx)
	reqs, qErr := q.DayListLifecycleRequests(ctx)
	blockers, bErr := q.DayListCriticalPriorities(ctx)
	if err := cmp.Or(rErr, aErr, qErr, bErr); err != nil {
		return "", err
	}
	pending := 0
	for _, r := range reqs {
		if strings.TrimSpace(r.Verdict) == "" {
			pending++
		}
	}
	header := fmt.Sprintf("Смена Vernier (rev %d)\nАктивных запусков: %d\nОжидают решения: %d\nКритических блокеров: %d", rev, len(runs), pending, len(blockers))
	if mode, mErr := b.GetCoordinatorMode(ctx); mErr == nil && strings.TrimSpace(mode) != "" {
		header += "\nРежим Координатора: " + strings.TrimSpace(mode)
	}
	lines := []string{header}
	for i := range min(len(runs), 5) {
		lines = append(lines, fmt.Sprintf("- VRN-%d %s (run #%d)", runs[i].Number, runs[i].Part, runs[i].ID))
	}
	return strings.Join(lines, "\n"), nil
}

func (b *TelegramDeskBridge) ListPending(ctx context.Context) ([]TelegramPendingItem, error) {
	q, err := b.queries()
	if err != nil {
		return nil, err
	}
	rev, rErr := q.GetDeskRev(ctx)
	blockers, bErr := q.DayListCriticalPriorities(ctx)
	reviews, revErr := q.DayListReviewPriorities(ctx)
	questions, qErr := q.DayListQuestionPriorities(ctx, true)
	if err := cmp.Or(rErr, bErr, revErr, qErr); err != nil {
		return nil, err
	}
	items := make([]TelegramPendingItem, 0, len(blockers)+len(reviews)+len(questions))
	for _, c := range blockers {
		conf := "public"
		if row, lErr := q.NotifyGetLetterStatusPrivate(ctx, c.LetterID); lErr != nil || row.Private {
			conf = "private"
		}
		items = append(items, TelegramPendingItem{
			GateLevel:       "A3",
			Kind:            "critical",
			TaskKey:         formatTelegramTaskKey(c.Number),
			Part:            strings.TrimSpace(c.Part),
			Title:           strings.TrimSpace(c.ChangeText),
			Summary:         strings.TrimSpace(c.ChangeText),
			QuestionID:      strconv.FormatInt(c.LetterID, 10),
			Rev:             rev,
			Confidentiality: conf,
		})
	}
	for _, r := range reviews {
		items = append(items, TelegramPendingItem{
			GateLevel:       "A2",
			Kind:            strings.TrimSpace(r.Kind),
			TaskKey:         formatTelegramTaskKey(r.Number),
			Part:            strings.TrimSpace(r.Part),
			Title:           strings.TrimSpace(r.Title),
			Summary:         strings.TrimSpace(r.Title),
			ReviewID:        r.ID,
			Rev:             rev,
			Confidentiality: "public",
		})
	}
	slices.SortFunc(questions, func(a, b dbgen.DayListQuestionPrioritiesRow) int { return cmp.Compare(b.LetterID, a.LetterID) })
	if len(questions) > 5 {
		questions = questions[:5]
	}
	for _, qRow := range questions {
		items = append(items, TelegramPendingItem{
			GateLevel:       "A1",
			Kind:            "question",
			TaskKey:         formatTelegramTaskKey(qRow.Number),
			Title:           strings.TrimSpace(qRow.Title),
			Summary:         strings.TrimSpace(qRow.Title),
			QuestionID:      strconv.FormatInt(qRow.LetterID, 10),
			Rev:             rev,
			Confidentiality: "public",
		})
	}
	return items, nil
}

func (b *TelegramDeskBridge) SetCoordinatorPaused(ctx context.Context, paused bool) (string, error) {
	if _, err := b.queries(); err != nil {
		return "", err
	}
	if b.deps.SetCoordinatorPaused == nil {
		return "", errors.New("telegram bridge: coordinator pause callback unavailable")
	}
	return b.deps.SetCoordinatorPaused(TelegramOperatorContext(ctx), paused)
}

func (b *TelegramDeskBridge) GetCoordinatorMode(ctx context.Context) (string, error) {
	if b != nil && b.deps.GetCoordinatorMode != nil {
		return b.deps.GetCoordinatorMode(TelegramOperatorContext(ctx))
	}
	q, err := b.queries()
	if err != nil {
		return "", err
	}
	st, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(st.Mode), nil
}

func formatTelegramTaskKey(num int32) string {
	if num > 0 {
		return fmt.Sprintf("VRN-%d", num)
	}
	return ""
}

func (b *TelegramDeskBridge) StopTaskRun(ctx context.Context, taskKey string) (string, error) {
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
		rev, err := q.GetDeskRev(ctx)
		if err == nil {
			err = b.deps.ApplyStopRun(TelegramOperatorContext(ctx), taskID, run.ID, run.Holder, rev)
		}
		if err != nil {
			return "", err
		}
		b.deps.StopRunnerBestEffort(taskID, run.ID, run.Holder)
	}
	return fmt.Sprintf("Остановлено запусков для %s: %d.", key, len(runs)), nil
}

func (b *TelegramDeskBridge) DecideReview(ctx context.Context, reviewID, rev int64, action, reason string) (string, error) {
	act := strings.ToLower(strings.TrimSpace(action))
	if _, err := b.queries(); err != nil || reviewID <= 0 || rev <= 0 || (act != b.deps.ApproveDecisionAction && act != b.deps.ReturnDecisionAction) {
		return "", cmp.Or(err, errors.New("telegram bridge: invalid decision parameters"))
	}
	err := b.deps.ApplyDecision(TelegramOperatorContext(ctx), reviewID, rev, act, strings.TrimSpace(reason))
	return fmt.Sprintf("Решение %s для review #%d применено (origin=human_direct).", act, reviewID), err
}

func (b *TelegramDeskBridge) ListPendingCards(ctx context.Context) ([]TelegramActionCard, error) {
	q, err := b.queries()
	if err != nil {
		return nil, err
	}
	coord.ReconcilePendingCardsLightweight(ctx, q)
	rows, err := q.CoordinatorCardListPendingPublic(ctx, 10)
	if err != nil {
		return nil, err
	}
	cards := make([]TelegramActionCard, 0, len(rows))
	for _, r := range rows {
		if strings.EqualFold(strings.TrimSpace(r.Confidentiality), "private") {
			continue
		}
		cards = append(cards, TelegramActionCard{ID: r.ID, Kind: strings.TrimSpace(r.Kind), RiskLevel: strings.TrimSpace(r.RiskLevel), TaskKey: strings.TrimSpace(r.TaskKey), Part: strings.TrimSpace(r.PartKey), Title: strings.TrimSpace(r.Title), Summary: strings.TrimSpace(r.Summary), Confidentiality: cmp.Or(strings.TrimSpace(r.Confidentiality), "public")})
	}
	return cards, nil
}

func (b *TelegramDeskBridge) DecideActionCard(ctx context.Context, cardID int64, decision string) (string, error) {
	act := strings.ToLower(strings.TrimSpace(decision))
	if _, err := b.queries(); err != nil || cardID <= 0 || (act != "approve" && act != "dismiss") {
		return "", cmp.Or(err, errors.New("telegram bridge: invalid action card decision parameters"))
	}
	if b.deps.DecideActionCard == nil {
		return "", errors.New("telegram bridge: action card decision callback unavailable")
	}
	return b.deps.DecideActionCard(TelegramOperatorContext(ctx), cardID, act)
}
