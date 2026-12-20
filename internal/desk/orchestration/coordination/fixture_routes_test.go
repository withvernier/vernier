package coordination_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/observability"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/pgops"
	deskruntime "vernier/internal/desk/runtime"
	"vernier/internal/desk/transaction"
	"vernier/internal/desk/workspace"
	"vernier/internal/research"
)

func registerExtraAPIs(a *App, r chi.Router, api huma.API, host string) {
	registerTestIngestAPI(a, api)
	registerTestMetricsAPI(a, r, api)
	registerTestFrictionAPI(a, r)
	registerTestResearchAPI(a, r)
	registerTestWorkspaceAPI(a, api)
	registerTestRunnersAPI(api, host)
}

func registerTestIngestAPI(a *App, api huma.API) {
	type ingestReq struct {
		Channel    string `json:"channel"`
		ExternalID string `json:"external_id"`
		Sender     string `json:"sender"`
		Title      string `json:"title"`
		Body       string `json:"body"`
		Private    *bool  `json:"private,omitempty"`
	}
	type ingestOut struct {
		Body struct {
			LetterID        int64  `json:"letter_id"`
			Status          string `json:"status"`
			Integrity       string `json:"integrity"`
			Confidentiality string `json:"confidentiality"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "test-post-ingest", Method: http.MethodPost, Path: "/api/ingest",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes,
	}, func(ctx context.Context, in *struct{ Body ingestReq }) (*ingestOut, error) {
		p := deskkit.PrincipalFromContext(ctx)
		if !p.IsOperator() && !p.IsConnector() {
			return nil, huma.Error403Forbidden("Приём внешних сообщений доступен только коннектору или оператору.")
		}
		ch := strings.ToLower(strings.TrimSpace(in.Body.Channel))
		isPriv := ch == "eml" || (in.Body.Private != nil && *in.Body.Private)
		conf := "public"
		if isPriv {
			conf = "private"
		}
		raw := fmt.Sprintf("Channel: %s\nExternal-ID: %s\nFrom: %s\nSubject: %s\n\n%s\n", ch, in.Body.ExternalID, in.Body.Sender, in.Body.Title, in.Body.Body)
		sum := sha256.Sum256([]byte(raw))
		sha := hex.EncodeToString(sum[:])
		var letterID, nextRev int64
		err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
			q := dbgen.New(tx)
			if _, err := q.LockDeskRevForUpdate(ctx); err != nil {
				return err
			}
			if err := q.IngestInsertSanitizedBlob(ctx, dbgen.IngestInsertSanitizedBlobParams{
				Sha256: sha, SizeBytes: int64(len(raw)), Data: []byte(raw),
			}); err != nil {
				return err
			}
			cmd := Command{Sender: in.Body.Sender, Title: in.Body.Title, Body: in.Body.Body, Private: isPriv}
			prov := transaction.ProvenanceInput{
				Channel: ch, SenderKind: "unknown", IngressPrincipalID: p.ID,
				Integrity: "untrusted", Confidentiality: conf, OriginalSHA256: sha, SanitizedBlobSHA256: sha,
			}
			_, lid, finalPriv, err := a.transactions().NewWork(ctx, tx).ReceiveWithProvenance(cmd, ch, in.Body.ExternalID, prov, true)
			if err != nil {
				return err
			}
			letterID, isPriv = lid, finalPriv
			nextRev, err = q.BumpDeskRev(ctx)
			return err
		})
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		a.stream.Publish(StreamEvent{Rev: nextRev, Kind: "mail", Letter: letterID, Private: isPriv})
		out := &ingestOut{}
		out.Body.LetterID, out.Body.Status, out.Body.Integrity, out.Body.Confidentiality = letterID, "pending", "untrusted", conf
		return out, nil
	})
}

func registerTestMetricsAPI(a *App, r chi.Router, api huma.API) {
	m := reportsFor(a).Metrics
	huma.Register(api, huma.Operation{
		OperationID: "test-post-telemetry-event", Method: http.MethodPost, Path: "/api/telemetry/event",
		DefaultStatus: http.StatusAccepted, MaxBodyBytes: deskkit.MaxAPIBodyBytes,
	}, func(_ context.Context, in *struct {
		Body observability.HarnessEventIngestRequest
	}) (*struct{ Body observability.HarnessEventIngestResponse }, error) {
		resp, err := m.Ingest(in.Body)
		return &struct{ Body observability.HarnessEventIngestResponse }{Body: resp}, deskkit.MapAPIError(err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "test-get-optimization-metrics", Method: http.MethodGet, Path: "/api/metrics/optimization",
	}, func(ctx context.Context, in *struct {
		Window string `query:"window" required:"false" default:"7d"`
	}) (*struct{ Body observability.OptimizationMetricsResponse }, error) {
		resp, err := m.Optimization(ctx, in.Window)
		return &struct{ Body observability.OptimizationMetricsResponse }{Body: resp}, deskkit.MapAPIError(err)
	})
	r.Get("/api/metrics/otel", func(w http.ResponseWriter, req *http.Request) {
		records, err := m.OTelRecords(req.Context(), req.URL.Query().Get("window"))
		if err != nil {
			deskkit.WriteSecurityError(w, req, http.StatusBadRequest, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		for _, rec := range records {
			_ = enc.Encode(rec)
		}
	})
	r.Get("/metrics", m.HandlePrometheus)
}

func registerTestFrictionAPI(a *App, r chi.Router) {
	m := reportsFor(a).Metrics
	h := &observability.FrictionHandler{
		Metrics: m,
		CheckTaint: func(ctx context.Context, q *dbgen.Queries, runID int64, taskKey string) error {
			var taskID string
			if strings.TrimSpace(taskKey) != "" {
				if resolved, err := coordination.ResolveChiefTaskID(ctx, q, taskKey); err == nil {
					taskID = resolved
				}
			}
			if runID > 0 {
				st, err := transaction.ReadLineageTaintState(ctx, m.DB, runID, taskID)
				if err == nil && st.IsActiveTaint() {
					return transaction.TaintBlockedError{Message: fmt.Sprintf("IFC taint: blocked for run #%d", runID)}
				}
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return transaction.TaintBlockedError{Message: "IFC taint: check failed"}
				}
			}
			if taskID != "" {
				if coord.HasActiveTaskTaintFailClosed(ctx, q, taskID) {
					return transaction.TaintBlockedError{Message: fmt.Sprintf("IFC taint: blocked for task %s", taskKey)}
				}
				return nil
			}
			if runID == 0 && coord.HasActiveTaintFailClosed(ctx, q) {
				return transaction.TaintBlockedError{Message: "IFC taint: active taint"}
			}
			return nil
		},
		Publish: a.stream.Publish,
	}
	r.Post("/api/agent/friction", h.Submit)
	r.Get("/api/agent/friction", h.List)
	r.Get("/api/coordinator/friction", h.List)
}

func registerTestResearchAPI(a *App, r chi.Router) {
	mux := http.NewServeMux()
	svc := knowledge.ResearchService{
		Client:        func() (*research.Client, error) { return researchClient(a) },
		Log:           pgops.LogNonFatalErr,
		InternalError: "Внутренняя ошибка сервера.",
	}
	if a.db != nil {
		svc.Queries = dbgen.New(a.db)
	}
	rh := knowledge.ResearchHandler{
		Service: svc,
		RecordTaint: func(ctx context.Context, runID int64, taskID, source string) {
			if svc.Queries == nil || runID <= 0 || !deskkit.IsUUID(strings.TrimSpace(taskID)) {
				return
			}
			_, _ = svc.Queries.TaintMarkRun(ctx, dbgen.TaintMarkRunParams{ID: runID, TaskID: strings.TrimSpace(taskID), TaintSource: source})
		},
	}
	mux.HandleFunc("POST /api/agent/research/search", rh.Search)
	mux.HandleFunc("GET /api/agent/research/paper/{id...}", rh.FetchPaper)
	r.Post("/api/agent/research/search", mux.ServeHTTP)
	r.Get("/api/agent/research/paper/*", mux.ServeHTTP)
}

func registerTestWorkspaceAPI(a *App, api huma.API) {
	workspace.RegisterAPI(api, func(ctx context.Context, in workspace.Action) (workspace.Response, error) {
		repo, ok := a.activeRepo()
		if !ok || a.db == nil {
			return workspace.Response{}, huma.Error409Conflict("Нет активного проекта")
		}
		project := workspace.ProjectContext{
			Queries:   dbgen.New(a.db),
			Project:   a.project,
			ConfigDir: a.coordination().CoordinatorEngine().ResolvedConfigDir(),
		}
		return a.workspace.Execute(ctx, project, repo, in)
	})
}

func registerTestRunnersAPI(api huma.API, host string) {
	deskruntime.RegisterRunnerAPI(api, deskruntime.RunnerHandlers{
		List: func(string, string) deskruntime.RunnersListResponse {
			return deskruntime.RunnersListResponse{Presets: []deskruntime.RunnerPresetInfo{}, Runners: []deskruntime.RunnerSession{}}
		},
		Launch: func(context.Context, string, deskruntime.RunnerLaunchRequest) (deskruntime.RunnerSession, error) {
			return deskruntime.RunnerSession{}, deskkit.Problem("not configured")
		},
		Stop: func(context.Context, string) (deskruntime.RunnerSession, error) {
			return deskruntime.RunnerSession{}, deskruntime.ErrRunnerNotFound
		},
	}, host)
}

func (f *mergeFixture) git(args ...string) string {
	f.t.Helper()
	return desktest.RunGit(f.t, f.app.repos[f.app.project].Path, args...)
}

type client struct {
	handler http.Handler
	desktest.Snapshot
}

func (c *client) read(t *testing.T) {
	t.Helper()
	ck := operatorCookieForHandler(c.handler, testHost)
	if ck == nil {
		t.Fatal("GET / did not issue operator session cookie")
	}
	req := httptest.NewRequest(http.MethodGet, origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(ck)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/state = %d: %s", rec.Code, rec.Body.String())
	}
	var view struct{ Data desktest.Snapshot }
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	c.Snapshot = view.Data
}

func (c *client) post(t *testing.T, cmd Command, want int) string {
	t.Helper()
	if cmd.Rev == 0 {
		cmd.Rev = c.Rev
	}
	rec := postFeature(c.handler, cmd)
	if rec.Code != want {
		t.Fatalf("%s HTTP %d, want %d: %s", cmd.Action, rec.Code, want, rec.Body.String())
	}
	c.read(t)
	if want != http.StatusOK {
		return ""
	}
	var res struct{ Task string }
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	return res.Task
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

func criticalAccept(t *testing.T, c *client, cmd Command) transaction.Result {
	t.Helper()
	cmd.Rev = c.Rev
	res := acceptedAction(t, postFeature(c.handler, cmd))
	c.read(t)
	return res
}
