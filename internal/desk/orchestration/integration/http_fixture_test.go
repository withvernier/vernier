package integration_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/artifacts"
	"vernier/internal/desk/commands"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

func (a *App) Handler(host string) http.Handler {
	b := a.base()
	creds := b.Credentials()
	featureMux := http.NewServeMux()
	r, api := harness.NewHumaRouter("Vernier Desk API", "",
		harness.SecurityMiddleware(harness.SecurityOptions{
			Host:           host,
			Creds:          creds,
			StreamGetMatch: artifacts.IsContentPath,
			RequireMergeSameOrigin: func(r *http.Request) bool {
				return (r.URL.Path == "/api/git/merge" || r.URL.Path == "/api/git/merge-batch") &&
					r.Method == http.MethodPost && a.project != ""
			},
			BodyLimit: apiBodyLimitForRequest,
			OverridePrincipal: func(r *http.Request, h string, p deskkit.Principal) deskkit.Principal {
				return resolveReviewArtifactImgPrincipal(a, r, h, p)
			},
			CanAccess: canAccessTestAPI,
		}),
		harness.DispatchMiddleware(featureMux),
	)

	a.registerTestStateAndActionAPI(api)
	merge.RegisterChecksAPI(api, a.primaryRepo, a.repos)
	a.registerExtraAPI(featureMux, api)
	if a.project != "" {
		a.registerTestWorkAPI(api)
	}

	r.Get("/*", func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/" || req.URL.Path == "/index.html" {
			creds.IssueOperatorSessionCookie(w, req, host)
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, req)
	})
	return r
}

func canAccessTestAPI(p deskkit.Principal, method, path string) bool {
	if p.Role == deskkit.RoleOperator {
		return true
	}
	if p.Role != deskkit.RoleAgent {
		return false
	}
	switch {
	case path == "/api/state" && method == http.MethodGet:
		return true
	case path == "/api/events" && method == http.MethodGet:
		return true
	case path == "/api/action" && method == http.MethodPost:
		return true
	case path == "/api/agent/merge-checks" && method == http.MethodGet:
		return true
	case path == "/api/hook/binding" && method == http.MethodGet:
		return true
	case method == http.MethodPost && strings.HasPrefix(path, "/api/oob/") && strings.HasSuffix(path, "/check-drift"):
		return true
	case (path == "/api/review-artifacts" && (method == http.MethodPost || method == http.MethodGet)) ||
		(method == http.MethodGet && artifacts.IsContentPath(path)):
		return true
	case strings.HasPrefix(path, "/api/claims") && (method == http.MethodGet || method == http.MethodPost):
		return true
	case (path == "/api/check-write" || path == "/api/check-outcome") && method == http.MethodPost:
		return true
	default:
		return false
	}
}

func (a *App) registerTestStateAndActionAPI(api huma.API) {
	type stateOutput struct {
		Body struct {
			Merges  []gitcheck.Integration         `json:"merges"`
			Project string                         `json:"project"`
			Data    json.RawMessage                `json:"data"`
			Repos   map[string]gitcheck.Repository `json:"repos"`
			Scope   string                         `json:"scope"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "get-state", Method: http.MethodGet, Path: "/api/state",
	}, func(ctx context.Context, _ *struct{}) (*stateOutput, error) {
		raw, err := a.readState(ctx)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			if raw, err = harness.FilterStateForAgent(raw); err != nil {
				return nil, deskkit.MapAPIError(err)
			}
		}
		out := &stateOutput{}
		out.Body.Project = a.project
		out.Body.Repos = a.repos
		out.Body.Data = raw
		out.Body.Merges = a.mergeService().Integrations(ctx, raw)
		return out, nil
	})
	harness.RegisterCoreAPI(api, harness.CoreAPIOptions{
		Base: a.base(), Change: a.change, CheckAgentAction: true, Idempotent: true, SkipState: true,
	})
}

func (a *App) registerTestWorkAPI(api huma.API) {
	type mergeInput struct{ Body integration.MergeRequest }
	type mergeOutput struct{ Body integration.MergeResponse }
	huma.Register(api, huma.Operation{
		OperationID: "post-git-merge", Method: http.MethodPost, Path: "/api/git/merge",
	}, func(ctx context.Context, in *mergeInput) (*mergeOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Слияние в целевую ветку доступно только разработчику в Почте.")
		}
		if in.Body.Background {
			resp, err := a.mergeService().QueueMerge(ctx, "developer", in.Body)
			return &mergeOutput{Body: resp}, deskkit.MapAPIError(err)
		}
		payload := in.Body
		payload.CommandID = ""
		resp, err := commands.ExecuteIdempotent(ctx, commandsFor(a), "developer", "git_merge", in.Body.CommandID, payload, func() (integration.MergeResponse, bool, error) {
			res, err := a.mergeService().MergeFromMail(ctx, in.Body)
			return res, res.Merged, err
		})
		return &mergeOutput{Body: resp}, deskkit.MapAPIError(err)
	})

	type batchInput struct{ Body integration.MergeBatchRequest }
	type batchOutput struct{ Body integration.MergeBatchResponse }
	huma.Register(api, huma.Operation{
		OperationID: "post-git-merge-batch", Method: http.MethodPost, Path: "/api/git/merge-batch",
	}, func(ctx context.Context, in *batchInput) (*batchOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Пакетное слияние в целевую ветку доступно только разработчику в Почте.")
		}
		payload := in.Body
		payload.CommandID = ""
		resp, err := commands.ExecuteIdempotent(ctx, commandsFor(a), "developer", "git_merge_batch", in.Body.CommandID, payload, func() (integration.MergeBatchResponse, bool, error) {
			res, err := a.mergeService().MergeBatchFromMail(ctx, in.Body)
			return res, res.Merged, err
		})
		return &batchOutput{Body: resp}, deskkit.MapAPIError(err)
	})

	type outcomeInput struct{ Body transaction.CheckOutcomeRequest }
	type outcomeOutput struct{ Body transaction.CheckOutcomeResponse }
	huma.Register(api, huma.Operation{
		OperationID: "post-check-outcome", Method: http.MethodPost, Path: "/api/check-outcome",
	}, func(ctx context.Context, in *outcomeInput) (*outcomeOutput, error) {
		resp, err := a.transactions().ExecuteRecordCheckOutcome(ctx, in.Body)
		return &outcomeOutput{Body: resp}, deskkit.MapAPIError(err)
	})

	a.mergeService().EnsureMergePrewarmListener()
}

func operatorCookieForHandler(h http.Handler, host string) *http.Cookie {
	return harness.OperatorCookie(h, host)
}

func attachOperatorSession(req *http.Request, h http.Handler, host string) {
	harness.AttachOperatorSession(req, h, host)
}

type client struct {
	hc      harness.Client
	handler http.Handler
	cookie  *http.Cookie
	snapshot
}

func (c *client) ensureSession(t *testing.T) {
	t.Helper()
	c.hc.Handler = c.handler
	c.hc.EnsureSession(t)
	c.cookie = c.hc.Cookie
}

func (c *client) read(t *testing.T) {
	t.Helper()
	c.hc.Handler = c.handler
	c.hc.Read(t)
	c.cookie = c.hc.Cookie
	c.snapshot = c.hc.Snapshot
}

func (c *client) post(t *testing.T, cmd Command, want int) string {
	t.Helper()
	c.hc.Handler = c.handler
	c.hc.Snapshot = c.snapshot
	task := c.hc.Post(t, cmd, want)
	c.cookie = c.hc.Cookie
	c.snapshot = c.hc.Snapshot
	return task
}

type projectFixture struct {
	client
	app *App
	git func(...string) string
}

func newProjectFixture(t *testing.T) *projectFixture {
	t.Helper()
	t.Setenv("VRN_OV_HUB_REPO", "")
	a := featureProject(t, "")
	root := a.repos[a.project].Path
	runTestGit(t, root, "commit", "--allow-empty", "-m", "test: baseline")
	runTestGit(t, root, "switch", "-c", "feat/one")
	return projectFixtureForApp(t, a)
}

func projectFixtureForApp(t *testing.T, a *App) *projectFixture {
	t.Helper()
	root := a.repos[a.project].Path
	h := a.Handler(testHost)
	f := &projectFixture{
		client: client{hc: harness.Client{Handler: h, CheckNoScope: true, StrictDiff: true}, handler: h},
		app:    a,
		git: func(args ...string) string {
			t.Helper()
			return runTestGit(t, root, args...)
		},
	}
	f.read(t)
	return f
}

func (f *projectFixture) postCheckOutcome(t *testing.T, in transaction.CheckOutcomeRequest, want int) map[string]any {
	t.Helper()
	rec := harness.DoJSON(t, f.handler, testHost, http.MethodPost, "/api/check-outcome", in, func(req *http.Request) {
		attachOperatorSession(req, f.handler, testHost)
	})
	if rec.Code != want {
		t.Fatalf("POST /api/check-outcome HTTP %d want %d: %s", rec.Code, want, rec.Body)
	}
	if want != 200 {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode reply: %v (%s)", err, rec.Body)
	}
	f.read(t)
	return out
}

func (f *projectFixture) recordPassedCheckOutcome(t *testing.T, runID int64, task string, repo gitcheck.Repository, branch, sha, tree, ref string) {
	t.Helper()
	f.postCheckOutcome(t, transaction.CheckOutcomeRequest{
		Rev: f.Rev, Run: runID, Plan: 1, Task: task, Part: "R1",
		Repo: repo.Key, Root: repo.Path, Branch: branch, SHA: sha, TreeSHA: tree, Source: "evaluate",
		Checks: []transaction.CheckOutcomeItem{{CheckKey: "unit", Passed: true, ExitCode: 0, DurationMS: 10, EvidenceRef: ref}},
	}, 200)
}

func postFeature(h http.Handler, cmd Command) *httptest.ResponseRecorder {
	return harness.PostFeature(h, cmd)
}

func acceptedAction(t *testing.T, rec *httptest.ResponseRecorder) transaction.Result {
	t.Helper()
	res, err := harness.DecodeActionResult(rec)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

type criticalLetterView struct {
	ID                 int64
	Task, Status, Body string
	Obsolete           bool
	Critical           *struct {
		Part, Before, Change, Verdict, Reason, Actor string
		PageSHA256                                   string `json:"page_sha256"`
		Plan                                         int
		Allowed                                      bool
	}
}

func criticalSnapshot(t *testing.T, c *client, task, part, want string, letter int64) criticalLetterView {
	t.Helper()
	req := httptest.NewRequest("GET", origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, c.handler, testHost)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	var view struct {
		Data struct {
			Tasks []struct {
				ID    string
				Parts []struct {
					Key      string
					Critical *struct {
						Letter int64
						Status string
					}
				}
			}
			Letters []criticalLetterView
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil || rec.Code != 200 {
		t.Fatalf("state HTTP %d: %v", rec.Code, err)
	}
	var matched bool
	for _, row := range view.Data.Tasks {
		if row.ID != task {
			continue
		}
		for _, p := range row.Parts {
			if p.Key != part {
				continue
			}
			if p.Critical == nil || p.Critical.Status != want || p.Critical.Letter != letter {
				t.Fatalf("%s got %+v, want %s letter %d", part, p.Critical, want, letter)
			}
			matched = true
		}
	}
	if !matched {
		t.Fatalf("part %s not found", part)
	}
	for _, l := range view.Data.Letters {
		if l.ID == letter && l.Task == task && l.Status == "linked" && l.Critical != nil {
			hash, err := hex.DecodeString(l.Critical.PageSHA256)
			if err != nil || len(hash) != 32 {
				t.Fatalf("bad critical page hash for %d", letter)
			}
			return l
		}
	}
	t.Fatalf("missing linked critical letter %d", letter)
	return criticalLetterView{}
}

func criticalAccept(t *testing.T, c *client, cmd Command) transaction.Result {
	t.Helper()
	cmd.Rev = c.Rev
	res := acceptedAction(t, postFeature(c.handler, cmd))
	c.read(t)
	return res
}
