package desk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"vernier/internal/desk/knowledge"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func writeKnowledgeFile(t *testing.T, root, name, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func copyVernierCatalog(t *testing.T, root string) {
	t.Helper()
	for _, pattern := range []string{"openspec/architecture.yaml", "openspec/specs/*/spec.md", "docs/adr/ADR-*.md"} {
		entries, err := filepath.Glob("../../" + pattern)
		if err != nil || len(entries) == 0 {
			t.Fatal(pattern, err)
		}
		for _, p := range entries {
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			writeKnowledgeFile(t, root, strings.TrimPrefix(p, "../../"), string(b))
		}
	}
}

func getKnowledgeRaw(t *testing.T, f *mergeFixture, rawURL string, status int) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, origin+rawURL, nil)
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, f.handler, testHost)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != status {
		t.Fatalf("status %d: %.200s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func getKnowledgeSnap(t *testing.T, f *mergeFixture) knowledge.KnowledgeResponse {
	t.Helper()
	body := getKnowledgeRaw(t, f, "/api/knowledge", http.StatusOK)
	var resp knowledge.KnowledgeResponse
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatalf("unmarshal knowledge response: %v", err)
	}
	return resp
}

func assertUpdatedMeta(t *testing.T, label, gotSHA, wantSHA, gotAt string) {
	t.Helper()
	if gotSHA != wantSHA {
		t.Fatalf("%s updated_sha = %q, want %q", label, gotSHA, wantSHA)
	}
	if _, err := time.Parse(time.RFC3339, gotAt); err != nil {
		t.Fatalf("%s updated_at %q invalid RFC3339: %v", label, gotAt, err)
	}
}

func TestKnowledgeTarget(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	get := func(u string, status int) string { return getKnowledgeRaw(t, f, u, status) }
	write := func(name, body string) { writeKnowledgeFile(t, repo.Path, name, body) }
	get("/api/knowledge", 404)
	f.git("switch", "main")
	write("openspec/architecture.yaml", "broken")
	f.git("add", "--", "openspec")
	f.git("commit", "-m", "test: broken")
	get("/api/knowledge", 422)
	copyVernierCatalog(t, repo.Path)
	write("docs/adr/notes.md", "unrelated-document")
	const change = "openspec/changes/check-export/"
	write(change+"proposal.md", "---\ntask: VRN-115\nadrs: []\n---\n# Export")
	write(change+"tasks.md", "- [x] Export")
	write(change+"design.md", "unrelated-document")
	write("openspec/changes/orphan/tasks.md", "unrelated-document")
	write("openspec/changes/archive/previous/tasks.md", "unrelated-document")
	write("openspec/changes/archive/previous/proposal.md", "---\ntask: VRN-120\n---\n# Old")
	write("openspec/specs/other/private.md", "unrelated-document")
	f.git("add", "--", "openspec", "docs/adr")
	f.git("commit", "-m", "test: catalog")
	sha := f.git("rev-parse", "HEAD")
	f.git("switch", "-c", "feat/different")
	write("openspec/specs/mail/spec.md", "unrelated-document")
	write(change+"tasks.md", "unrelated-document")
	f.git("commit", "-am", "test: unrelated branch")
	write("openspec/architecture.yaml", "unrelated-document")
	body := get("/api/knowledge?path=docs/adr/notes.md&branch=feat/different", 200)
	var v struct {
		openspec.Library
		Checklists map[string]openspec.Checklist
		SHA        string
		Branch     string
		Reflexion  *openspec.ReflexionReport
	}
	if err := json.Unmarshal([]byte(body), &v); err != nil || v.SHA != sha || v.Branch != "main" || len(v.Specs) == 0 || len(v.ADRs) == 0 || len(v.Architecture.Components) == 0 || v.Reflexion == nil || strings.Contains(body, "unrelated-document") {
		t.Fatalf("incorrect snapshot at %q: %v", v.SHA, err)
	}
	if len(v.Checklists) != 1 {
		t.Fatalf("expected one checklist, got %d", len(v.Checklists))
	}
	if diff := cmp.Diff(openspec.Checklist{Task: "VRN-115", Body: "- [x] Export"}, v.Checklists["check-export"]); diff != "" {
		t.Fatalf("checklist (-want +got):\n%s", diff)
	}
	f.git("switch", "main")
	if err := os.Symlink("design.md", filepath.Join(repo.Path, change, "tasks-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(repo.Path, change, "tasks-link"), filepath.Join(repo.Path, change, "tasks.md")); err != nil {
		t.Fatal(err)
	}
	f.git("add", "--", change+"tasks.md")
	f.git("commit", "-m", "test: unreadable work list")
	if strings.Contains(get("/api/knowledge", 200), "unrelated-document") {
		t.Fatal("followed a task list symlink")
	}
	link := filepath.Join(repo.Path, "docs/adr/ADR-9999-link.md")
	if err := os.Symlink("notes.md", link); err != nil {
		t.Fatal(err)
	}
	f.git("add", "--", "docs/adr/ADR-9999-link.md")
	f.git("commit", "-m", "test: link")
	get("/api/knowledge", 422)
}

func TestKnowledgeReflexion(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	write := func(name, body string) { writeKnowledgeFile(t, repo.Path, name, body) }

	f.git("switch", "main")
	copyVernierCatalog(t, repo.Path)
	write("go.mod", "module vernier\n\ngo 1.26\n")
	write("internal/desk/sample.go", "package desk\n\nimport (\n\t\"vernier/internal/openspec\"\n\t\"vernier/internal/hook\"\n)\n\nvar _ = openspec.Load\nvar _ = hook.StopGate\n")
	f.git("add", "--", "openspec", "docs/adr", "go.mod", "internal/desk/sample.go")
	f.git("commit", "-m", "test: knowledge with reflexion")

	resp := getKnowledgeSnap(t, f)
	if resp.Reflexion == nil || resp.ReflexionError != "" {
		t.Fatalf("expected reflexion report without error, got %+v err=%q", resp.Reflexion, resp.ReflexionError)
	}
	if resp.Branch != "main" {
		t.Fatalf("expected branch main, got %q", resp.Branch)
	}
	if resp.Reflexion.OK {
		t.Fatalf("expected reflexion.ok == false due to desk->agent divergence, got %+v", resp.Reflexion)
	}
	if resp.Reflexion.ObservedEdges != 2 {
		t.Fatalf("expected 2 observed edges, got %+v", resp.Reflexion)
	}
	if len(resp.Reflexion.Convergences) != 1 || resp.Reflexion.Convergences[0].From != "desk" || resp.Reflexion.Convergences[0].To != "spec-catalog" {
		t.Fatalf("unexpected convergences: %+v", resp.Reflexion.Convergences)
	}
	if len(resp.Reflexion.Divergences) != 1 || resp.Reflexion.Divergences[0].From != "desk" || resp.Reflexion.Divergences[0].To != "agent" {
		t.Fatalf("unexpected divergences: %+v", resp.Reflexion.Divergences)
	}
	if len(resp.Reflexion.Absences) == 0 {
		t.Fatalf("expected non-empty absences, got %+v", resp.Reflexion.Absences)
	}
	// Verify Reflexion evaluates the committed target SHA (not dirty working tree or another branch):
	write("internal/desk/sample.go", "package desk\n\nimport \"vernier/internal/openspec\"\n\nvar _ = openspec.Load\n")
	f.git("add", "--", "internal/desk/sample.go")
	f.git("commit", "-m", "test: clean committed main")
	cleanSHA := f.git("rev-parse", "HEAD")
	// Dirty uncommitted working-tree file introducing desk->agent divergence MUST NOT affect /api/knowledge at cleanSHA.
	write("internal/desk/dirty_uncommitted.go", "package desk\n\nimport \"vernier/internal/hook\"\n\nvar _ = hook.StopGate\n")
	resp2 := getKnowledgeSnap(t, f)
	if resp2.SHA != cleanSHA || resp2.Branch != "main" {
		t.Fatalf("expected committed SHA %s on main, got sha=%q branch=%q", cleanSHA, resp2.SHA, resp2.Branch)
	}
	if resp2.Reflexion == nil || !resp2.Reflexion.OK || len(resp2.Reflexion.Divergences) != 0 {
		t.Fatalf("expected clean reflexion from committed SHA %s despite dirty worktree, got sha=%s reflexion=%+v", cleanSHA, resp2.SHA, resp2.Reflexion)
	}
}

func TestKnowledgeCacheHitPerFileUpdatedAtAndReflexionError(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	write := func(name, body string) { writeKnowledgeFile(t, repo.Path, name, body) }
	getKnowledge := func() knowledge.KnowledgeResponse { return getKnowledgeSnap(t, f) }

	f.git("switch", "main")
	copyVernierCatalog(t, repo.Path)
	write("go.mod", "module vernier\n\ngo 1.26\n")
	f.git("add", "--", "openspec", "docs/adr", "go.mod")
	f.git("commit", "-m", "test: initial catalog")
	sha1 := f.git("rev-parse", "HEAD")

	// Commit 2 touches ONLY one spec; ADRs stay at sha1.
	mailSpecPath := filepath.Join(repo.Path, "openspec/specs/mail/spec.md")
	mailBody, err := os.ReadFile(mailSpecPath)
	if err != nil {
		t.Fatal(err)
	}
	write("openspec/specs/mail/spec.md", string(mailBody)+"\n<!-- updated in commit 2 -->\n")
	f.git("add", "--", "openspec/specs/mail/spec.md")
	f.git("commit", "-m", "test: touch mail spec only")
	sha2 := f.git("rev-parse", "HEAD")

	// Fire concurrent + repeated requests at sha2: singleflight + cache must build snapshot only ONCE.
	var wg sync.WaitGroup
	results := make([]knowledge.KnowledgeResponse, 6)
	for i := range results {
		wg.Go(func() { results[i] = getKnowledge() })
	}
	wg.Wait()
	resp := getKnowledge()

	if got := f.app.knowledgeCache.BuildCount(); got != 1 {
		t.Fatalf("expected 1 cache build across concurrent/repeated requests at same SHA, got %d", got)
	}
	if resp.SHA != sha2 || resp.ReflexionError != "" || resp.Reflexion == nil {
		t.Fatalf("unexpected knowledge response: sha=%q reflexion=%v reflexion_error=%q", resp.SHA, resp.Reflexion != nil, resp.ReflexionError)
	}

	var foundMailSpec, foundADR bool
	for _, s := range resp.Specs {
		if s.Path == "openspec/specs/mail/spec.md" {
			foundMailSpec = true
			assertUpdatedMeta(t, "mail spec", s.UpdatedSHA, sha2[:7], s.UpdatedAt)
		}
	}
	for _, adr := range resp.ADRs {
		foundADR = true
		assertUpdatedMeta(t, "untouched ADR "+adr.ID, adr.UpdatedSHA, sha1[:7], adr.UpdatedAt)
	}
	if !foundMailSpec || !foundADR {
		t.Fatalf("expected both mail spec and ADRs in response: mail=%v adr=%v", foundMailSpec, foundADR)
	}

	// Commit 3 breaks go.mod (directory instead of file) so CheckReflexion returns an error,
	// and advances HEAD so cache misses cleanly and surfaces reflexion_error.
	assertKnowledgeReportsReflexionError(t, f, write, getKnowledge)
}

func assertKnowledgeReportsReflexionError(t *testing.T, f *mergeFixture, write func(name string, body string), getKnowledge func() knowledge.KnowledgeResponse) {
	t.Helper()
	f.git("rm", "-f", "go.mod")
	write("go.mod/placeholder.txt", "not a regular file")
	f.git("add", "--", "go.mod/placeholder.txt")
	f.git("commit", "-m", "test: break go.mod for reflexion error")
	sha3 := f.git("rev-parse", "HEAD")

	errResp := getKnowledge()
	if got := f.app.knowledgeCache.BuildCount(); got != 2 {
		t.Fatalf("expected cache miss on new SHA (2 total builds), got %d", got)
	}
	if errResp.SHA != sha3 {
		t.Fatalf("expected new SHA %q, got %q", sha3, errResp.SHA)
	}
	if errResp.Reflexion != nil {
		t.Fatalf("expected nil reflexion when CheckReflexion fails, got %+v", errResp.Reflexion)
	}
	if strings.TrimSpace(errResp.ReflexionError) == "" {
		t.Fatalf("expected non-empty reflexion_error when CheckReflexion fails")
	}
}

func TestKnowledgeCacheSingleflightCancelAndRetry(t *testing.T) {
	var cache knowledge.Cache
	repo := gitcheck.Repository{Key: "project", Branch: "main"}

	// Pre-canceled context on cache miss must not invoke load.
	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	var preCanceledLoads atomic.Int64
	if _, err := cache.GetOrLoad(canceledCtx, repo, "miss-canceled", func(context.Context) (knowledge.KnowledgeResponse, error) {
		preCanceledLoads.Add(1)
		return knowledge.KnowledgeResponse{SHA: "should-not-run"}, nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled for pre-canceled miss, got %v", err)
	}
	if preCanceledLoads.Load() != 0 {
		t.Fatalf("expected 0 load calls for pre-canceled miss, got %d", preCanceledLoads.Load())
	}

	// Canceling the initiating caller must not break a concurrent waiter on the same key.
	started := make(chan struct{})
	release := make(chan struct{})
	var loads atomic.Int64
	loadFn := func(loadCtx context.Context) (knowledge.KnowledgeResponse, error) {
		if loads.Add(1) == 1 {
			close(started)
		}
		<-release
		if err := loadCtx.Err(); err != nil {
			return knowledge.KnowledgeResponse{}, err
		}
		return knowledge.KnowledgeResponse{SHA: "sha-singleflight", Branch: "main"}, nil
	}

	ctx1, cancel1 := context.WithCancel(context.Background())
	err1Ch := make(chan error, 1)
	go func() {
		_, err := cache.GetOrLoad(ctx1, repo, "k1", loadFn)
		err1Ch <- err
	}()
	<-started

	type result struct {
		resp knowledge.KnowledgeResponse
		err  error
	}
	res2Ch := make(chan result, 1)
	go func() {
		resp, err := cache.GetOrLoad(context.Background(), repo, "k1", loadFn)
		res2Ch <- result{resp: resp, err: err}
	}()

	// Cancel initiator while load is still blocked; wait for initiator to return Canceled.
	cancel1()
	if err := <-err1Ch; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected initiator to get context.Canceled, got %v", err)
	}

	// Unblock shared load: waiter must still succeed with a single build.
	close(release)
	res2 := <-res2Ch
	if res2.err != nil || res2.resp.SHA != "sha-singleflight" {
		t.Fatalf("expected waiter to succeed after initiator cancel, got resp=%+v err=%v", res2.resp, res2.err)
	}
	if got := loads.Load(); got != 1 {
		t.Fatalf("expected 1 load call across initiator+waiter, got %d", got)
	}
	if got := cache.BuildCount(); got != 1 {
		t.Fatalf("expected buildCount == 1, got %d", got)
	}

	// Subsequent call hits cache without invoking load again.
	cached, err := cache.GetOrLoad(context.Background(), repo, "k1", func(context.Context) (knowledge.KnowledgeResponse, error) {
		t.Fatal("unexpected load on cache hit")
		return knowledge.KnowledgeResponse{}, nil
	})
	if err != nil || cached.SHA != "sha-singleflight" {
		t.Fatalf("unexpected cached response: resp=%+v err=%v", cached, err)
	}

	// Failed load must not be cached and next caller retries cleanly.
	boom := errors.New("temporary failure")
	if _, err := cache.GetOrLoad(context.Background(), repo, "k2", func(context.Context) (knowledge.KnowledgeResponse, error) {
		return knowledge.KnowledgeResponse{}, boom
	}); !errors.Is(err, boom) {
		t.Fatalf("expected boom error, got %v", err)
	}
	retried, err := cache.GetOrLoad(context.Background(), repo, "k2", func(context.Context) (knowledge.KnowledgeResponse, error) {
		return knowledge.KnowledgeResponse{SHA: "sha-retried"}, nil
	})
	if err != nil || retried.SHA != "sha-retried" {
		t.Fatalf("expected retry after error to succeed, got resp=%+v err=%v", retried, err)
	}
	if got := cache.BuildCount(); got != 2 {
		t.Fatalf("expected buildCount == 2 after k1 and k2, got %d", got)
	}
}

func TestKnowledgeDocReadAndSecurity(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	write := func(name, body string) { writeKnowledgeFile(t, repo.Path, name, body) }
	doReq := func(method, rawURL, role string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, origin+rawURL, nil)
		req.Header.Set("X-VRN-Desk", "1")
		switch role {
		case "operator":
			attachOperatorSession(req, f.handler, testHost)
		case "agent":
			req.Header.Set("X-VRN-Actor", "agent")
		case "connector":
			req.Header.Set("Authorization", "Bearer "+f.app.ConnectorToken())
		}
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		return rec
	}

	f.git("switch", "main")
	const agentDocBody = "# Agent Guide\n\nCommitted guide body.\n"
	fakeSecret := testSyntheticGitHubPAT()
	write("docs/agent.md", agentDocBody)
	write("README.md", "# Vernier Repo\n\nTop-level overview.\n")
	write("openspec/architecture.yaml", "system: vernier\n")
	write("openspec/specs/mail/spec.md", "# Mail Spec\n\nRequirement body.\n")
	write("openspec/changes/check-export/proposal.md", "---\ntask: VRN-322\n---\n# Export Change\n")
	write("openspec/changes/archive/old/tasks.md", "# Archived\n")
	write("openspec/specs/other/private.md", "# Private Spec\n")
	write("go.mod", "module vernier\n\ngo 1.26\n")
	write("internal/desk/knowledge.go", "package desk\n")
	write("docs/secret.md", "# Leaked\n\ntoken = "+fakeSecret+"\n")
	write("docs/badutf8.md", string([]byte{0xff, 0xfe, 0x00, 0x41}))
	write("docs/huge.md", "# Huge\n"+strings.Repeat("x", maxLocalSearchDocBytes+16))
	if err := os.Symlink("../go.mod", filepath.Join(repo.Path, "docs", "link.md")); err != nil {
		t.Fatal(err)
	}
	f.git("add", "--", "docs", "README.md", "openspec", "go.mod", "internal/desk/knowledge.go")
	f.git("commit", "-m", "test: knowledge doc fixtures")
	mainSHA := f.git("rev-parse", "HEAD")

	// Branch-only and dirty working-tree files must never leak into GET /api/knowledge/doc.
	f.git("switch", "-c", "feat/different")
	write("docs/agent.md", "# Dirty Branch Override\n")
	write("docs/branch-only.md", "# Branch Only\n")
	f.git("add", "--", "docs/agent.md", "docs/branch-only.md")
	f.git("commit", "-m", "test: branch-only edits")
	write("docs/agent.md", "# Dirty Working Tree Override\n")
	write("docs/untracked.md", "# Untracked Dirty File\n")

	assertDoc := func(rawURL, role, wantPath, wantTitle, wantBody, wantCat, wantKind string) {
		t.Helper()
		rec := doReq(http.MethodGet, rawURL, role)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s (%s): status %d: %s", rawURL, role, rec.Code, rec.Body.String())
		}
		var doc knowledge.KnowledgeDocResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatalf("unmarshal %s: %v", rawURL, err)
		}
		if doc.Path != wantPath || doc.Title != wantTitle || doc.Body != wantBody || doc.SHA != mainSHA || doc.Branch != "main" || doc.Category != wantCat || doc.Kind != wantKind {
			t.Fatalf("GET %s got %+v", rawURL, doc)
		}
		assertUpdatedMeta(t, "GET "+rawURL, doc.UpdatedSHA, mainSHA[:7], doc.UpdatedAt)
	}

	gitURI := "viking://resources/git/" + repo.Key + "/docs/agent.md"
	localURI := "viking://resources/local/docs/agent.md"
	assertDoc("/api/knowledge/doc?path=docs/agent.md", "operator", "docs/agent.md", "Agent Guide", agentDocBody, "doc", "doc")
	assertDoc("/api/knowledge/doc?path="+url.QueryEscape(gitURI), "operator", "docs/agent.md", "Agent Guide", agentDocBody, "doc", "doc")
	assertDoc("/api/knowledge/doc?uri="+url.QueryEscape(gitURI), "agent", "docs/agent.md", "Agent Guide", agentDocBody, "doc", "doc")
	assertDoc("/api/knowledge/doc?uri="+url.QueryEscape(localURI), "operator", "docs/agent.md", "Agent Guide", agentDocBody, "doc", "doc")
	assertDoc("/api/knowledge/doc?path=docs/agent.md&uri="+url.QueryEscape(gitURI), "operator", "docs/agent.md", "Agent Guide", agentDocBody, "doc", "doc")
	assertDoc("/api/knowledge/doc?path=README.md", "operator", "README.md", "Vernier Repo", "# Vernier Repo\n\nTop-level overview.\n", "doc", "readme")
	assertDoc("/api/knowledge/doc?path=openspec/specs/mail/spec.md", "operator", "openspec/specs/mail/spec.md", "Mail Spec", "# Mail Spec\n\nRequirement body.\n", "spec", "spec")
	assertDoc("/api/knowledge/doc?path=openspec/changes/check-export/proposal.md", "operator", "openspec/changes/check-export/proposal.md", "Export Change", "---\ntask: VRN-322\n---\n# Export Change\n", "change", "change")
	assertDoc("/api/knowledge/doc?path=openspec/architecture.yaml", "operator", "openspec/architecture.yaml", "openspec/architecture.yaml", "system: vernier\n", "c4", "architecture")

	assertKnowledgeDocRejections(t, doReq, fakeSecret)
}

func assertKnowledgeDocRejections(t *testing.T, doReq func(method, rawURL, role string) *httptest.ResponseRecorder, fakeSecret string) {
	t.Helper()
	cases := []struct {
		name, url, role, method string
		wantCode                int
		forbidStr               string
	}{
		{"missing params", "/api/knowledge/doc", "operator", http.MethodGet, http.StatusBadRequest, ""},
		{"conflicting path and uri", "/api/knowledge/doc?path=docs/agent.md&uri=" + url.QueryEscape("viking://resources/local/README.md"), "operator", http.MethodGet, http.StatusBadRequest, ""},
		{"foreign repoKey", "/api/knowledge/doc?uri=" + url.QueryEscape("viking://resources/git/other-repo/docs/agent.md"), "operator", http.MethodGet, http.StatusForbidden, "Committed guide"},
		{"private uri namespace", "/api/knowledge/doc?uri=" + url.QueryEscape("viking://resources/private/note.md"), "operator", http.MethodGet, http.StatusForbidden, ""},
		{"file scheme", "/api/knowledge/doc?uri=" + url.QueryEscape("file:///etc/passwd"), "operator", http.MethodGet, http.StatusBadRequest, ""},
		{"traversal parent", "/api/knowledge/doc?path=../go.mod", "operator", http.MethodGet, http.StatusBadRequest, "module vernier"},
		{"traversal nested", "/api/knowledge/doc?path=docs/../go.mod", "operator", http.MethodGet, http.StatusBadRequest, "module vernier"},
		{"encoded traversal uri", "/api/knowledge/doc?uri=" + url.QueryEscape("viking://resources/local/docs/%2e%2e/go.mod"), "operator", http.MethodGet, http.StatusBadRequest, "module vernier"},
		{"absolute path", "/api/knowledge/doc?path=/docs/agent.md", "operator", http.MethodGet, http.StatusBadRequest, ""},
		{"backslash path", "/api/knowledge/doc?path=" + url.QueryEscape(`docs\agent.md`), "operator", http.MethodGet, http.StatusBadRequest, ""},
		{"nul byte", "/api/knowledge/doc?path=docs/agent.md%00", "operator", http.MethodGet, http.StatusBadRequest, ""},
		{"hidden segment", "/api/knowledge/doc?path=docs/.env.md", "operator", http.MethodGet, http.StatusBadRequest, ""},
		{"outside root go.mod", "/api/knowledge/doc?path=go.mod", "operator", http.MethodGet, http.StatusBadRequest, "module vernier"},
		{"outside root go source", "/api/knowledge/doc?path=internal/desk/knowledge.go", "operator", http.MethodGet, http.StatusBadRequest, "package desk"},
		{"archive change rejected", "/api/knowledge/doc?path=openspec/changes/archive/old/tasks.md", "operator", http.MethodGet, http.StatusBadRequest, "Archived"},
		{"non-spec file in specs", "/api/knowledge/doc?path=openspec/specs/other/private.md", "operator", http.MethodGet, http.StatusBadRequest, "Private Spec"},
		{"symlink rejected", "/api/knowledge/doc?path=docs/link.md", "operator", http.MethodGet, http.StatusUnprocessableEntity, "module vernier"},
		{"secret blocked", "/api/knowledge/doc?path=docs/secret.md", "operator", http.MethodGet, http.StatusUnprocessableEntity, fakeSecret},
		{"invalid utf8 blocked", "/api/knowledge/doc?path=docs/badutf8.md", "operator", http.MethodGet, http.StatusUnprocessableEntity, ""},
		{"oversized doc blocked", "/api/knowledge/doc?path=docs/huge.md", "operator", http.MethodGet, http.StatusUnprocessableEntity, ""},
		{"missing doc", "/api/knowledge/doc?path=docs/missing.md", "operator", http.MethodGet, http.StatusNotFound, ""},
		{"untracked dirty doc hidden", "/api/knowledge/doc?path=docs/untracked.md", "operator", http.MethodGet, http.StatusNotFound, "Untracked"},
		{"branch-only doc hidden", "/api/knowledge/doc?path=docs/branch-only.md", "operator", http.MethodGet, http.StatusNotFound, "Branch Only"},
		{"connector denied", "/api/knowledge/doc?path=docs/agent.md", "connector", http.MethodGet, http.StatusForbidden, "Committed guide"},
		{"unknown actor denied", "/api/knowledge/doc?path=docs/agent.md", "unknown", http.MethodGet, http.StatusForbidden, "Committed guide"},
		{"agent POST denied", "/api/knowledge/doc?path=docs/agent.md", "agent", http.MethodPost, http.StatusForbidden, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doReq(tc.method, tc.url, tc.role)
			if rec.Code != tc.wantCode {
				t.Fatalf("%s %s (%s): status %d, want %d; body=%s", tc.method, tc.url, tc.role, rec.Code, tc.wantCode, rec.Body.String())
			}
			if tc.forbidStr != "" && strings.Contains(rec.Body.String(), tc.forbidStr) {
				t.Fatalf("response leaked forbidden substring %q: %s", tc.forbidStr, rec.Body.String())
			}
		})
	}
}

func TestKnowledgeShadowModeFallbackCacheGitPriorityAndSymlinks(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	write := func(name, body string) { writeKnowledgeFile(t, repo.Path, name, body) }
	symlink := func(target, rel string) {
		t.Helper()
		dst := filepath.Join(repo.Path, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, dst); err != nil {
			t.Fatal(err)
		}
	}

	// Corporate shadow-mode repo on branch develop with zero openspec committed in Git.
	f.git("switch", "-c", "develop")
	repo.Branch = "develop"
	f.app.repos[f.app.project] = repo
	write("go.mod", "module corpapp\n\ngo 1.26\n")
	write("internal/core/core.go", "package core\n\nfunc Ready() bool { return true }\n")
	write("internal/api/api.go", "package api\n\nimport \"corpapp/internal/core\"\n\nvar _ = core.Ready\n")
	f.git("add", "--", "go.mod", "internal/core/core.go", "internal/api/api.go")
	f.git("commit", "-m", "test: develop code without openspec")
	devSHA := f.git("rev-parse", "HEAD")

	write(".git/info/exclude", "openspec/\ndocs/adr/\n")
	archYAML := "system: {id: corpapp, name: CorpApp}\npeople: [{id: dev, name: Dev}]\nexternal: [{id: db, name: DB}]\ncontainers: [{id: svc, name: Service}]\ncomponents:\n  - {id: api, name: API, container: svc, code: [internal/api], capabilities: [core]}\n  - {id: core, name: Core, container: svc, code: [internal/core], capabilities: [core]}\nrelations:\n  - {from: api, to: core, label: calls}\ntraces:\n  - {component: core, file: internal/core/core.go, symbol: Ready, test: internal/core/core_test.go#TestReady}\n"
	specV1 := "# core Specification\n\n## Purpose\n\nShadow core v1.\n\n## Requirements\n\n### Requirement: Core ready\n\nCore SHALL report ready state.\n\n#### Scenario: Ready\n\n- **WHEN** api calls core\n- **THEN** core returns true\n- Test: `internal/core/core_test.go#TestReady`\n"
	adrV1 := "---\nstatus: accepted\naffects_c4: [api, core]\ncapabilities: [core]\n---\n# ADR-0001: Shadow Mode\n\n## Context\n\nShadow ADR v1.\n"
	write("openspec/architecture.yaml", archYAML)
	write("openspec/specs/core/spec.md", specV1)
	write("docs/adr/ADR-0001-shadow.md", adrV1)
	write("openspec/changes/shadow-task/proposal.md", "---\ntask: VRN-436\nadrs: [ADR-0001]\n---\n# Shadow Task\n")
	write("openspec/changes/shadow-task/tasks.md", "- [x] Shadow ready\n")

	// Symlinks pointing outside repo.Path must never be read or returned.
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.md")
	writeKnowledgeFile(t, outsideDir, "secret.md", "---\nstatus: accepted\naffects_c4: [api]\ncapabilities: [core]\n---\n# ADR-9999: OUTSIDE_SECRET_SENTINEL\n")
	symlink(outsideFile, "docs/adr/ADR-9999-escape.md")
	symlink(outsideFile, "openspec/specs/escape/spec.md")
	symlink(outsideDir, "openspec/specs/escape-dir")

	raw := getKnowledgeRaw(t, f, "/api/knowledge", http.StatusOK)
	if strings.Contains(raw, "OUTSIDE_SECRET_SENTINEL") {
		t.Fatalf("shadow fallback leaked symlink target outside repo: %s", raw)
	}
	var resp knowledge.KnowledgeResponse
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("unmarshal shadow response: %v", err)
	}
	if resp.Branch != "develop" || resp.SHA != devSHA || len(resp.Architecture.Components) != 2 || len(resp.Specs) != 1 || len(resp.ADRs) != 1 {
		t.Fatalf("unexpected shadow snapshot: branch=%q sha=%q comps=%d specs=%d adrs=%d", resp.Branch, resp.SHA, len(resp.Architecture.Components), len(resp.Specs), len(resp.ADRs))
	}
	assertUpdatedMeta(t, "shadow spec", resp.Specs[0].UpdatedSHA, "shadow", resp.Specs[0].UpdatedAt)
	assertUpdatedMeta(t, "shadow ADR", resp.ADRs[0].UpdatedSHA, "shadow", resp.ADRs[0].UpdatedAt)
	if resp.Reflexion == nil || !resp.Reflexion.OK || len(resp.Reflexion.Convergences) != 1 || len(resp.Reflexion.Divergences) != 0 || resp.Checklists["shadow-task"].Task != "VRN-436" {
		t.Fatalf("expected green shadow reflexion and checklist, got reflexion=%+v err=%q lists=%+v", resp.Reflexion, resp.ReflexionError, resp.Checklists)
	}
	_ = getKnowledgeSnap(t, f)
	if got := f.app.knowledgeCache.BuildCount(); got != 1 {
		t.Fatalf("expected 1 cache build before edit, got %d", got)
	}

	// Live cache invalidation on local file edit without restarting App.
	write("openspec/specs/core/spec.md", strings.Replace(specV1, "Shadow core v1.", "Shadow core v2 updated live.", 1))
	write("docs/adr/ADR-0001-shadow.md", strings.Replace(adrV1, "Shadow ADR v1.", "Shadow ADR v2 updated live.", 1))
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(filepath.Join(repo.Path, "openspec/specs/core/spec.md"), future, future)
	_ = os.Chtimes(filepath.Join(repo.Path, "docs/adr/ADR-0001-shadow.md"), future, future)
	respUpdated := getKnowledgeSnap(t, f)
	if got := f.app.knowledgeCache.BuildCount(); got != 2 || !strings.Contains(respUpdated.Specs[0].Body, "Shadow core v2 updated live.") || !strings.Contains(respUpdated.ADRs[0].Body, "Shadow ADR v2 updated live.") {
		t.Fatalf("expected cache invalidation (builds=%d) and updated shadow docs, got spec=%q adr=%q", f.app.knowledgeCache.BuildCount(), respUpdated.Specs[0].Body, respUpdated.ADRs[0].Body)
	}

	// Git priority: once openspec/ is committed in Git target branch, Git wins over disk.
	write("openspec/specs/core/spec.md", strings.Replace(specV1, "Shadow core v1.", "Committed Git Spec Body.", 1))
	f.git("add", "-f", "--", "openspec/architecture.yaml", "openspec/specs/core/spec.md", "docs/adr/ADR-0001-shadow.md")
	f.git("commit", "-m", "test: commit openspec to develop")
	gitSHA := f.git("rev-parse", "HEAD")
	write("openspec/specs/core/spec.md", strings.Replace(specV1, "Shadow core v1.", "Dirty Disk Override.", 1))
	_ = os.Chtimes(filepath.Join(repo.Path, "openspec/specs/core/spec.md"), future.Add(2*time.Second), future.Add(2*time.Second))
	respGit := getKnowledgeSnap(t, f)
	if respGit.SHA != gitSHA || respGit.Specs[0].UpdatedSHA != gitSHA[:7] || !strings.Contains(respGit.Specs[0].Body, "Committed Git Spec Body.") || strings.Contains(respGit.Specs[0].Body, "Dirty Disk Override.") {
		t.Fatalf("Git must win over dirty disk at %s: sha=%q updated=%q body=%q", gitSHA, respGit.SHA, respGit.Specs[0].UpdatedSHA, respGit.Specs[0].Body)
	}
}
