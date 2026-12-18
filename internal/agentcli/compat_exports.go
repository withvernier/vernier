package agentcli

import (
	"context"
	"io"
	"net/http"
	"os"
	"time"
)

// Exported type aliases, constants, and thin helpers for compatibility shims and
// integration tests in cmd/vrn-agent without duplicating CLI implementation.
type (
	Object          = object
	State           = state
	Source          = source
	LetterCriterion = letterCriterion
	Letter          = letter
	Binding         = binding
	Handoff         = handoff
	Task            = task
	Part            = part
	Review          = review
	CriticalRef     = criticalRef
	CriticalLetter  = criticalLetter
	Position        = position
	Checkpoint      = checkpoint
	ScheduleReport  = scheduleReport
	Client          = client
	HookExitError   = hookExitError
	InitAction      = initAction
	SetupFileReport = setupFileReport
	Row             = row
	ContextCursor   = contextCursor
	QuestionImpact  = questionImpact
	FileSnapshot    = fileSnapshot
	Participation   = participation
	CLIContext      = cliContext
)

const (
	ContextCursorMaxBytes     = contextCursorMaxBytes
	ContextCursorMaxFiles     = contextCursorMaxFiles
	ContextFileDigestLength   = contextFileDigestLength
	ContextMaterialsLimit     = contextMaterialsLimit
	HookLatencyWarnThresholdM = hookLatencyWarnThresholdMS
)

var ErrStale = stale

func LocalClient(port int) Client { return local(port) }

func NewClient(origin string, hc *http.Client) Client {
	return client{origin: origin, actor: "", http: hc, stream: hc}
}

func (c Client) Origin() string     { return c.origin }
func (c Client) HTTP() *http.Client { return c.http }

func (c Client) Exchange(ctx context.Context, data []byte, result any) error {
	return c.exchange(ctx, data, result)
}
func (c Client) RequestForPart(ctx context.Context, method, path string, data []byte, result any, part string) error {
	return c.requestForPart(ctx, method, path, data, result, part)
}
func (c Client) Read(ctx context.Context) (State, error)             { return c.read(ctx) }
func (c Client) Link(kind string, id int64) string                   { return c.link(kind, id) }
func (c Client) Brief(s State) Object                                { return c.brief(s) }
func (c Client) ContextLetters(s State, t Task) []Object             { return c.contextLetters(s, t) }
func (c Client) ContextTask(ctx context.Context, s State, key string) (Task, Object, []Object, error) {
	return c.contextTask(ctx, s, key)
}
func (c Client) ContextPlan(t Task) (Object, map[string]string) { return c.contextPlan(t) }
func (c Client) Review(s State, id int64) (Object, error)       { return c.review(s, id) }
func (c Client) Acknowledge(s State, consumer, cursor string) (Object, error) {
	return c.acknowledge(s, consumer, cursor)
}
func (c Client) Inbox(s State, consumer string) (Object, bool, error) {
	return c.inbox(s, consumer)
}
func (c Client) Next(ctx context.Context, s State, t Task) (Object, error) { return c.next(ctx, s, t) }
func (c Client) ProjectNext(s State, t Task, checkout Object) (Object, error) {
	return c.projectNext(s, t, checkout)
}
func (c Client) Thread(s State, id int64) (Object, error) { return c.thread(s, id) }

func FilterCriticalLinks(s *State) { s.filterCriticalLinks() }

func InspectCheckout(ctx context.Context, root, dir string) (Object, error) {
	return inspectCheckout(ctx, root, dir)
}
func InboxScope(project, consumer string) string { return inboxScope(project, consumer) }
func UpdatePosition(scope string, fn func(*Position) (bool, error)) error {
	return updatePosition(scope, fn)
}
func TraceCatalog(args []string) (Object, error) {
	return catalogCommand("arch", append([]string{"trace"}, args...))
}
func ContextChanges(out Object, scope, since string, rev int64, work Object, letters []Object, git Object, snap FileSnapshot, materials Object) {
	contextChanges(out, scope, since, rev, work, letters, git, snap, materials)
}
func ShortRef(s string) string                                     { return shortRef(s) }
func Fingerprint(v any) string                                     { return fingerprint(v) }
func WatchScope(project, consumer, taskID, taskKey string, run int64) string {
	return watchScope(project, consumer, taskID, taskKey, run)
}
func PositionPath(scope string) (string, error) { return positionPath(scope) }
func CheckBinaryFreshness(ctx context.Context, repoRoot string, inGit bool, exePath string) (Object, bool) {
	return checkBinaryFreshness(ctx, repoRoot, inGit, exePath)
}
func CheckHookLatency(ctx context.Context, exePath string, probeFn func(ctx context.Context) error) (Object, bool) {
	return checkHookLatency(ctx, exePath, probeFn)
}
func AtomicWriteFile(path string, data []byte, perm os.FileMode) error {
	return atomicWriteFile(path, data, perm)
}
func HasMergeHead(ctx context.Context, dir string) bool { return hasMergeHead(ctx, dir) }
func FileConflictMarkerLines(fullPath string) ([]int, error) {
	return fileConflictMarkerLines(fullPath)
}
func CodexRulesAllowsCtxAgent(data []byte) bool { return codexRulesAllowsCtxAgent(data) }
func UnblocksLabel(n int) string                { return unblocksLabel(n) }

func WriteJSONWithErr(out io.Writer, res Object, err error) error {
	rc := &cliContext{out: out}
	return rc.writeJSON(res, err)
}

func (t Task) Key() string { return t.key() }

func NewFileSnapshot(scope string, files map[string]string) FileSnapshot {
	return fileSnapshot{scope: scope, files: files}
}

func SetWaitInterval(d time.Duration) (restore func()) {
	orig := waitInterval
	waitInterval = d
	return func() { waitInterval = orig }
}
