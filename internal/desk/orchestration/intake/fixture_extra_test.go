package intake_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tmaxmax/go-sse"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/observability"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

func branchesFor(a *App) *harness.Base { return a.base() }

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
		RunGit:        harness.RunReadOnlyGit,
	}
	if s.app.db != nil {
		u.Queries = dbgen.New(s.app.db)
		u.ReadState = s.app.base().ReadRawState
	}
	return u
}

func mcpHandler(a *App) http.Handler { return a.mcpHandler() }

func runGitAt(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return desktest.RunGit(t, dir, args...)
}

func seedSearchGitRepo(t *testing.T) (gitcheck.Repository, string) {
	t.Helper()
	dir := t.TempDir()
	desktest.RunGit(t, dir, "init", "-b", "main", "--template=")
	head := harness.WriteAndCommitFiles(t, dir, map[string]string{
		"docs/adr/ADR-0004-inbox-recovery.md": "# ADR-0004\n",
		"internal/desk/http.go":               "package desk\n",
	}, "init: seed docs")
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
		client: newClient(a.Handler(testHost)),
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
	req, err := harness.BuildSSERequest(ctx, rawURL, lastEventID, bearer, actor)
	if err != nil {
		t.Fatal(err)
	}
	res, err := harness.DoSSERequest(req)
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
	ch, done := harness.StreamSSEBody(ctx, res)
	return res, ch, done
}

func nextEventOfType(t *testing.T, ch <-chan sse.Event, wantType string, timeout time.Duration) sse.Event {
	t.Helper()
	ev, closed, timedOut := harness.WaitSSEEvent(ch, wantType, timeout)
	if closed {
		t.Fatalf("SSE stream closed before receiving %q event", wantType)
	}
	if timedOut {
		t.Fatalf("timed out waiting for SSE event %q", wantType)
	}
	return ev
}

func decodeStreamEvent(t *testing.T, raw string) StreamEvent {
	t.Helper()
	ev, err := harness.DecodeStreamEvent(raw)
	if err != nil {
		t.Fatal(err)
	}
	return ev
}
