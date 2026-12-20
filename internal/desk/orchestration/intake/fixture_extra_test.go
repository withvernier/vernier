package intake_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmaxmax/go-sse"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/observability"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

type branchMirror struct {
	app    *App
	mu     sync.RWMutex
	base   string
	active string
}

func (b *branchMirror) LoadActivePolicy() transaction.RiskPolicy {
	return transaction.DefaultRiskPolicy()
}

func branchesFor(a *App) *branchMirror {
	a.branchState.app = a
	return &a.branchState
}

func (b *branchMirror) SetBranchMirror(base, active string) {
	b.mu.Lock()
	b.base = strings.TrimSpace(base)
	b.active = strings.TrimSpace(active)
	b.mu.Unlock()
}

func (b *branchMirror) primaryRepo() (gitcheck.Repository, bool) {
	if b == nil || b.app == nil {
		return gitcheck.Repository{}, false
	}
	if b.app.project != "" {
		if repo, ok := b.app.repos[b.app.project]; ok {
			return repo, true
		}
	}
	if len(b.app.repos) == 1 {
		for _, repo := range b.app.repos {
			return repo, true
		}
	}
	return gitcheck.Repository{}, false
}

func (b *branchMirror) BaseBranch() string {
	b.mu.RLock()
	base := b.base
	b.mu.RUnlock()
	if base != "" {
		return base
	}
	if repo, ok := b.primaryRepo(); ok {
		return strings.TrimSpace(repo.Branch)
	}
	return "main"
}

func (b *branchMirror) ActiveBranch() string {
	b.mu.RLock()
	active := b.active
	b.mu.RUnlock()
	if active != "" {
		return active
	}
	return b.BaseBranch()
}

func (b *branchMirror) ActiveRepo() (gitcheck.Repository, bool) {
	repo, ok := b.primaryRepo()
	if !ok {
		return gitcheck.Repository{}, false
	}
	if active := b.ActiveBranch(); active != "" {
		repo.Branch = active
	}
	return repo, true
}

func (b *branchMirror) RepoForBranch(key, branch string) (gitcheck.Repository, bool) {
	r, ok := b.app.repos[key]
	if !ok {
		return gitcheck.Repository{}, false
	}
	if br := strings.TrimSpace(branch); br != "" {
		r.Branch = br
	}
	return r, true
}

type searchFacade struct {
	*knowledge.SearchService
	app *App
}

func (a *App) search() *searchFacade {
	return &searchFacade{SearchService: a.searchService(), app: a}
}

func (s *searchFacade) Zones() *knowledge.Zones {
	return &knowledge.Zones{
		Queries:      dbgen.New(s.app.db),
		Project:      s.app.project,
		CheckSecrets: transaction.CheckNoSecrets,
		RoundUSD:     observability.RoundUSD,
	}
}

func (s *searchFacade) Claims(validID func(string) bool) *knowledge.Claims {
	claims := &knowledge.Claims{
		Queries:      dbgen.New(s.app.db),
		CheckSecrets: transaction.CheckNoSecrets,
		ValidID:      validID,
	}
	if repo, ok := s.app.repos[s.app.project]; s.app.project != "" && ok {
		claims.Repo = &repo
	}
	return claims
}

func (s *searchFacade) Universal() *knowledge.UniversalSearch {
	u := &knowledge.UniversalSearch{
		SearchService: s.SearchService,
		RunGit:        runReadOnlyGit,
	}
	if s.app.db != nil {
		u.Queries = dbgen.New(s.app.db)
		u.ReadState = s.app.readRawState
	}
	return u
}

func mcpHandler(a *App) http.Handler {
	return a.mcpHandler()
}

func runGitAt(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return desktest.RunGit(t, dir, args...)
}

func runReadOnlyGit(ctx context.Context, dir string, args ...string) (string, error) {
	base := []string{"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}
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

func seedSearchGitRepo(t *testing.T) (gitcheck.Repository, string) {
	t.Helper()
	dir := t.TempDir()
	desktest.RunGit(t, dir, "init", "-b", "main", "--template=")
	write := func(rel, body string) {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("docs/adr/ADR-0004-inbox-recovery.md", "# ADR-0004\n")
	write("internal/desk/http.go", "package desk\n")
	desktest.RunGit(t, dir, "add", "--", "docs/adr/ADR-0004-inbox-recovery.md", "internal/desk/http.go")
	desktest.RunGit(t, dir, "commit", "-m", "init: seed docs")
	head := desktest.RunGit(t, dir, "rev-parse", "HEAD")

	repo, err := gitcheck.Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	return repo, head
}

func newProjectFixture(t *testing.T) *projectFixture {
	t.Helper()
	t.Setenv("VRN_OV_HUB_REPO", "")
	a := featureProject(t, "")
	root := a.repos[a.project].Path
	desktest.RunGit(t, root, "commit", "--allow-empty", "-m", "test: baseline")
	desktest.RunGit(t, root, "switch", "-c", "feat/one")
	f := &projectFixture{
		client: client{handler: a.Handler(testHost)},
		app:    a,
		git: func(args ...string) string {
			t.Helper()
			return desktest.RunGit(t, root, args...)
		},
	}
	f.read(t)
	return f
}

func appliedGooseVersions(t *testing.T, ctx context.Context, app *App) []int64 {
	t.Helper()
	rows, err := app.db.Query(ctx, "SELECT version_id FROM ctx_next.goose_db_version WHERE is_applied = true AND version_id > 0 ORDER BY version_id")
	if err != nil {
		t.Fatalf("query goose_db_version: %v", err)
	}
	defer rows.Close()
	var versions []int64
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		versions = append(versions, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return versions
}

func openSSEStreamWithAuth(t *testing.T, ctx context.Context, rawURL, lastEventID, bearer, actor string) (*http.Response, <-chan sse.Event, <-chan error) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatal(err)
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
	hc := &http.Client{Timeout: 0, Transport: &http.Transport{Proxy: nil}}
	res, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		t.Fatalf("GET %s: HTTP %d", rawURL, res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		res.Body.Close()
		t.Fatalf("GET %s: Content-Type=%q, want text/event-stream", rawURL, ct)
	}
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
	return res, ch, done
}

func nextEventOfType(t *testing.T, ch <-chan sse.Event, wantType string, timeout time.Duration) sse.Event {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("SSE stream closed before receiving %q event", wantType)
			}
			if wantType == "" || ev.Type == wantType {
				return ev
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for SSE event %q", wantType)
		}
	}
}

func decodeStreamEvent(t *testing.T, raw string) StreamEvent {
	t.Helper()
	var ev StreamEvent
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		t.Fatalf("invalid StreamEvent JSON %q: %v", raw, err)
	}
	return ev
}
