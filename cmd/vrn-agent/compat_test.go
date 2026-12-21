package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/agentcli"
)

type (
	object          = agentcli.Object
	state           = agentcli.State
	source          = agentcli.Source
	letterCriterion = agentcli.LetterCriterion
	letter          = agentcli.Letter
	binding         = agentcli.Binding
	task            = agentcli.Task
	part            = agentcli.Part
	review          = agentcli.Review
	criticalRef     = agentcli.CriticalRef
	criticalLetter  = agentcli.CriticalLetter
	position        = agentcli.Position
	scheduleReport  = agentcli.ScheduleReport
	hookExitError   = agentcli.HookExitError
	initAction      = agentcli.InitAction
	setupFileReport = agentcli.SetupFileReport
	row             = agentcli.Row
	contextCursor   = agentcli.ContextCursor
	questionImpact  = agentcli.QuestionImpact
	fileSnapshot    = agentcli.FileSnapshot
	participation   = agentcli.Participation
)

const (
	contextCursorMaxBytes      = agentcli.ContextCursorMaxBytes
	contextCursorMaxFiles      = agentcli.ContextCursorMaxFiles
	contextFileDigestLength    = agentcli.ContextFileDigestLength
	contextMaterialsLimit      = agentcli.ContextMaterialsLimit
	hookLatencyWarnThresholdMS = agentcli.HookLatencyWarnThresholdM
)

var stale = agentcli.ErrStale

type client struct {
	origin string
	http   *http.Client
}

type bearerTransport struct {
	token string
	base  http.RoundTripper
}

func (b bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+b.token)
	clone.Header.Del("X-VRN-Actor")
	return b.base.RoundTrip(clone)
}

func readWorkflowOperatorToken() string {
	home := os.Getenv("HOME")
	if home == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(home, "desk", "operator.token"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func localOperator(port int) client {
	c := local(port)
	if tok := readWorkflowOperatorToken(); tok != "" {
		base := c.http.Transport
		if base == nil {
			base = http.DefaultTransport
		}
		hc := *c.http
		hc.Transport = bearerTransport{token: tok, base: base}
		c.http = &hc
	}
	return c
}

func local(port int) client {
	c := agentcli.LocalClient(port)
	return client{origin: c.Origin(), http: c.HTTP()}
}

func (c client) inner() agentcli.Client { return agentcli.NewClient(c.origin, c.http) }

func (c client) exchange(ctx context.Context, data []byte, result any) error {
	return c.inner().Exchange(ctx, data, result)
}
func (c client) requestForPart(ctx context.Context, method, path string, data []byte, result any, part string) error {
	return c.inner().RequestForPart(ctx, method, path, data, result, part)
}
func (c client) read(ctx context.Context) (state, error) { return c.inner().Read(ctx) }
func (c client) link(kind string, id int64) string       { return c.inner().Link(kind, id) }
func (c client) brief(s state) object                    { return c.inner().Brief(s) }
func (c client) contextLetters(s state, t task) []object { return c.inner().ContextLetters(s, t) }
func (c client) contextTask(ctx context.Context, s state, key string) (task, object, []object, error) {
	return c.inner().ContextTask(ctx, s, key)
}
func (c client) contextPlan(t task) (object, map[string]string) { return c.inner().ContextPlan(t) }
func (c client) review(s state, id int64) (object, error)       { return c.inner().Review(s, id) }
func (c client) acknowledge(s state, consumer, cursor string) (object, error) {
	return c.inner().Acknowledge(s, consumer, cursor)
}
func (c client) inbox(s state, consumer string) (object, bool, error) {
	return c.inner().Inbox(s, consumer)
}
func (c client) next(ctx context.Context, s state, t task) (object, error) {
	return c.inner().Next(ctx, s, t)
}
func (c client) projectNext(s state, t task, checkout object) (object, error) {
	return c.inner().ProjectNext(s, t, checkout)
}
func (c client) thread(s state, id int64) (object, error) { return c.inner().Thread(s, id) }

func inspectCheckout(ctx context.Context, root, dir string) (object, error) {
	return agentcli.InspectCheckout(ctx, root, dir)
}
func inboxScope(project, consumer string) string { return agentcli.InboxScope(project, consumer) }
func updatePosition(scope string, fn func(*position) (bool, error)) error {
	return agentcli.UpdatePosition(scope, fn)
}
func normalizeLegacyFlags(args []string) []string { return agentcli.NormalizeLegacyFlags(args) }
func contextChanges(out object, scope, since string, rev int64, work object, letters []object, git object, snap fileSnapshot, materials object) {
	agentcli.ContextChanges(out, scope, since, rev, work, letters, git, snap, materials)
}
func shortRef(s string) string { return agentcli.ShortRef(s) }
func fingerprint(v any) string { return agentcli.Fingerprint(v) }
func watchScope(project, consumer, taskID, taskKey string, run int64) string {
	return agentcli.WatchScope(project, consumer, taskID, taskKey, run)
}
func positionPath(scope string) (string, error) { return agentcli.PositionPath(scope) }
func checkBinaryFreshness(ctx context.Context, repoRoot string, inGit bool, exePath string) (object, bool) {
	return agentcli.CheckBinaryFreshness(ctx, repoRoot, inGit, exePath)
}
func checkHookLatency(ctx context.Context, exePath string, probeFn func(ctx context.Context) error) (object, bool) {
	return agentcli.CheckHookLatency(ctx, exePath, probeFn)
}
func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	return agentcli.AtomicWriteFile(path, data, perm)
}
func hasMergeHead(ctx context.Context, dir string) bool { return agentcli.HasMergeHead(ctx, dir) }
func fileConflictMarkerLines(fullPath string) ([]int, error) {
	return agentcli.FileConflictMarkerLines(fullPath)
}
func codexRulesAllowsCtxAgent(data []byte) bool { return agentcli.CodexRulesAllowsCtxAgent(data) }
func unblocksLabel(n int) string                { return agentcli.UnblocksLabel(n) }

// runOperator executes operator-only commands (setup, init, hook, worktree prune)
// for existing compatibility tests in cmd/vrn-agent while `run` enforces strict `vrn-agent`.
func runOperator(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	port := 8791
	rest := args
	if len(rest) >= 2 && (rest[0] == "-port" || rest[0] == "--port") {
		var p int
		for _, ch := range rest[1] {
			if ch < '0' || ch > '9' {
				p = -1
				break
			}
			p = p*10 + int(ch-'0')
		}
		if p > 0 {
			port = p
		}
		rest = rest[2:]
	}
	if len(rest) == 0 {
		return run(ctx, args, in, out)
	}
	switch rest[0] {
	case "setup":
		return agentcli.RunOperatorSetup(rest[1:], out)
	case "init":
		return agentcli.RunOperatorInit(ctx, rest[1:], out)
	case "hook":
		return agentcli.RunOperatorHook(ctx, port, rest[1:], in, out)
	case "worktree":
		return agentcli.RunOperatorWorktree(ctx, rest[1:], out, port)
	default:
		return run(ctx, args, in, out)
	}
}

func TestC4TraceDelegators(t *testing.T) {
	t.Chdir("../..")
	if got := formatPort(0); got != "8791" {
		t.Fatalf("formatPort(0) = %q, want 8791", got)
	}
	if got := formatPort(9123); got != "9123" {
		t.Fatalf("formatPort(9123) = %q, want 9123", got)
	}
	res, err := trace([]string{"ADR-0005"})
	if err != nil || len(res) == 0 {
		t.Fatalf("trace(ADR-0005) = (%v, %v), want non-empty object", res, err)
	}
	if err := checkWrite(t.Context(), 0, nil); err == nil {
		t.Fatal("checkWrite with missing args unexpectedly succeeded")
	}
	if err := acknowledge(t.Context(), 0, nil); err == nil {
		t.Fatal("acknowledge with missing args unexpectedly succeeded")
	}
}
