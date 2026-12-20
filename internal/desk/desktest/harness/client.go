package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/tmaxmax/go-sse"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/events"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

// OperatorCookie issues a GET / request and returns the operator session cookie.
func OperatorCookie(h http.Handler, host string) *http.Cookie {
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil)
	req.Host = host
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == auth.OperatorSessionCookieName || ck.Name == auth.OperatorSessionCookieNameForHost(host) {
			return ck
		}
	}
	return nil
}

// AttachOperatorSession attaches an operator session cookie and same-origin header.
func AttachOperatorSession(req *http.Request, h http.Handler, host string) {
	if ck := OperatorCookie(h, host); ck != nil {
		req.AddCookie(ck)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
}

// PostFeature sends a POST /api/action request as an authenticated operator.
func PostFeature(h http.Handler, cmd transaction.Command) *httptest.ResponseRecorder {
	raw, err := json.Marshal(cmd)
	if err != nil {
		panic(err)
	}
	req := httptest.NewRequest(http.MethodPost, desktest.Origin+"/api/action", bytes.NewReader(raw))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", desktest.Origin)
	AttachOperatorSession(req, h, desktest.TestHost)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// DecodeActionResult validates HTTP 200 and decodes transaction.Result.
func DecodeActionResult(rec *httptest.ResponseRecorder) (transaction.Result, error) {
	var result transaction.Result
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &result) != nil {
		return result, fmt.Errorf("action failed: HTTP %d: %s", rec.Code, rec.Body)
	}
	return result, nil
}

// AcceptedAction asserts HTTP 200 and decodes transaction.Result.
func AcceptedAction(t *testing.T, rec *httptest.ResponseRecorder) transaction.Result {
	t.Helper()
	result, err := DecodeActionResult(rec)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// MarshalJSONBody marshals a JSON request body if non-nil.
func MarshalJSONBody(body any) (*bytes.Reader, error) {
	if body == nil {
		return bytes.NewReader(nil), nil
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(raw), nil
}

// SendJSON sends a pre-marshaled JSON HTTP request against a Desk test handler.
func SendJSON(h http.Handler, host, method, path string, rdr *bytes.Reader, hasBody bool, configure func(*http.Request)) *httptest.ResponseRecorder {
	origin := "http://" + host
	req := httptest.NewRequest(method, origin+path, rdr)
	req.Host = host
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	if configure != nil {
		configure(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// DoJSON sends a JSON HTTP request against a Desk test handler.
func DoJSON(t *testing.T, h http.Handler, host, method, path string, body any, configure func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	rdr, err := MarshalJSONBody(body)
	if err != nil {
		t.Fatal(err)
	}
	return SendJSON(h, host, method, path, rdr, body != nil, configure)
}

// Client is a stateful Desk HTTP test client holding the latest Snapshot.
type Client struct {
	Handler      http.Handler
	Cookie       *http.Cookie
	Host         string
	CheckNoScope bool
	StrictDiff   bool
	desktest.Snapshot
}

func (c *Client) host() string {
	if c.Host != "" {
		return c.Host
	}
	return desktest.TestHost
}

func (c *Client) EnsureSession(t *testing.T) {
	t.Helper()
	ck := OperatorCookie(c.Handler, c.host())
	if ck == nil {
		t.Fatalf("GET / did not issue %s cookie", auth.OperatorSessionCookieName)
	}
	c.Cookie = ck
}

func (c *Client) Read(t *testing.T) {
	t.Helper()
	c.EnsureSession(t)
	req := httptest.NewRequest(http.MethodGet, "http://"+c.host()+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(c.Cookie)
	rec := httptest.NewRecorder()
	c.Handler.ServeHTTP(rec, req)
	var view struct {
		Data  desktest.Snapshot
		Scope string
	}
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("state HTTP %d: %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if c.CheckNoScope && view.Scope != "" {
		t.Fatal("OpenViking unexpectedly enabled")
	}
	c.Snapshot = view.Data
}

func (c *Client) Post(t *testing.T, cmd transaction.Command, want int) string {
	t.Helper()
	c.EnsureSession(t)
	before := c.Snapshot
	if cmd.Rev == 0 {
		cmd.Rev = before.Rev
	}
	body, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	origin := "http://" + c.host()
	req := httptest.NewRequest(http.MethodPost, origin+"/api/action", bytes.NewReader(body))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	req.AddCookie(c.Cookie)
	rec := httptest.NewRecorder()
	c.Handler.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("%s HTTP %d, want %d: %s", cmd.Action, rec.Code, want, rec.Body)
	}
	c.Read(t)
	if want != http.StatusOK {
		if c.StrictDiff {
			if diff := cmp.Diff(before, c.Snapshot); diff != "" {
				t.Fatalf("desk state (-want +got):\n%s", diff)
			}
		}
		return ""
	}
	if c.Rev != before.Rev+1 {
		t.Fatalf("%s revision %d after %d", cmd.Action, c.Rev, before.Rev)
	}
	var result struct{ Task string }
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result.Task
}

func (c *Client) CriticalAccept(t *testing.T, cmd transaction.Command) transaction.Result {
	t.Helper()
	cmd.Rev = c.Rev
	res := AcceptedAction(t, PostFeature(c.Handler, cmd))
	c.Read(t)
	return res
}

// AcceptMergeReady drives a task through create -> plan -> approve -> start -> submit -> approve.
func AcceptMergeReady(t *testing.T, c *Client, repo gitcheck.Repository, git func(...string) string, title string) string {
	t.Helper()
	id := c.Post(t, transaction.Command{Action: "create", Repo: repo.Key, Title: title}, http.StatusOK)
	c.Post(t, transaction.Command{Action: "plan", Task: id, Rows: []transaction.Criteria{{Text: title}}}, http.StatusOK)
	current := func() desktest.Card { return c.Tasks[len(c.Tasks)-1] }
	c.Post(t, transaction.Command{Action: "approve", ID: current().Request}, http.StatusOK)
	start := transaction.Command{
		Rev: c.Rev, Action: "start", Task: id, Part: "R1",
		Root: repo.Path, Branch: "feat/one", SHA: git("rev-parse", "HEAD"),
	}
	run := AcceptedAction(t, PostFeature(c.Handler, start)).Run
	c.Read(t)
	if run == 0 {
		t.Fatal("missing run")
	}
	git("commit", "--allow-empty", "-m", "test: "+title)
	sha := git("rev-parse", "HEAD")
	c.Post(t, transaction.Command{
		Action: "submit", Task: id, Part: start.Part, Root: start.Root,
		Branch: start.Branch, Run: run, SHA: sha, Body: "tested",
	}, http.StatusOK)
	c.Post(t, transaction.Command{Action: "approve", ID: current().Parts[0].Request}, http.StatusOK)
	if current().State != "merge_due" {
		t.Fatalf("not waiting for merge: %+v", current())
	}
	return sha
}

// BuildSSERequest constructs an authenticated SSE GET request.
func BuildSSERequest(ctx context.Context, rawURL, lastEventID, bearer, actor string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Accept", "text/event-stream")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	} else if actor != "" {
		req.Header.Set("X-VRN-Actor", actor)
	}
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	return req, nil
}

// DoSSERequest executes an SSE HTTP request with no client timeout or proxy.
func DoSSERequest(req *http.Request) (*http.Response, error) {
	hc := &http.Client{Timeout: 0, Transport: &http.Transport{Proxy: nil}}
	return hc.Do(req)
}

// StreamSSEBody reads SSE events from res.Body in a background goroutine.
func StreamSSEBody(ctx context.Context, res *http.Response) (<-chan sse.Event, <-chan error) {
	ch := make(chan sse.Event, 32)
	done := make(chan error, 1)
	go func() {
		defer close(ch)
		defer close(done)
		for ev, err := range sse.Read(res.Body, nil) {
			if err != nil {
				done <- err
				return
			}
			select {
			case ch <- ev:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch, done
}

// WaitSSEEvent waits for the next SSE event matching wantType.
// Returns (ev, closed, timedOut).
func WaitSSEEvent(ch <-chan sse.Event, wantType string, timeout time.Duration) (sse.Event, bool, bool) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return sse.Event{}, true, false
			}
			if wantType == "" || ev.Type == wantType {
				return ev, false, false
			}
		case <-timer.C:
			return sse.Event{}, false, true
		}
	}
}

// DecodeStreamEvent unmarshals a JSON StreamEvent payload.
func DecodeStreamEvent(raw string) (events.StreamEvent, error) {
	var ev events.StreamEvent
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		return ev, fmt.Errorf("invalid StreamEvent JSON %q: %w", raw, err)
	}
	return ev, nil
}

// UnexpectedSchemaMigration returns the first non-idempotent or duplicated migration name.
func UnexpectedSchemaMigration(executed []string) (name string, count int, unexpected bool) {
	allowed := map[string]bool{
		"000_create_schema.sql":     true,
		"011_trgm_extension.sql":    true,
		"012_search_trgm_index.sql": true,
	}
	seen := make(map[string]int, len(executed))
	for _, n := range executed {
		if seen[n]++; seen[n] > 1 {
			return n, seen[n], false
		}
		if !allowed[n] {
			return n, 1, true
		}
	}
	return "", 0, false
}

// RunReadOnlyGit runs a git command with isolated config and returns raw stdout.
func RunReadOnlyGit(ctx context.Context, dir string, args ...string) (string, error) {
	base := []string{"-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}
	cmd := exec.CommandContext(ctx, "git", append(base, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
	}
	cmd.WaitDelay = 250 * time.Millisecond
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// WriteAndCommitFiles writes multiple files into dir, stages them, commits, and returns HEAD.
func WriteAndCommitFiles(t *testing.T, dir string, files map[string]string, msg string) string {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		desktest.RunGit(t, dir, "add", "--", rel)
	}
	desktest.RunGit(t, dir, "commit", "-m", msg)
	return desktest.RunGit(t, dir, "rev-parse", "HEAD")
}
