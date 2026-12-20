package intake_test

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/integrations"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/mail"
	"vernier/internal/desk/observability"
	"vernier/internal/desk/orchestration/intake"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
	"vernier/internal/security"
)

func (a *App) transactions() *transaction.Services {
	return a.base().Transactions(harness.TxOptions{DefaultPolicy: true})
}

func (a *App) ImportMail(ctx context.Context, dir string) (int, error) {
	svc := &intake.Service{
		DB: a.db, Publish: a.base().Hub().Publish, NewWork: a.transactions().NewWork, MapError: deskkit.MapAPIError,
	}
	return svc.ImportMail(ctx, dir)
}

func (a *App) searchService() *knowledge.SearchService {
	br := a.base()
	var hybrid *knowledge.HybridIndex
	if a.db != nil {
		hybrid = &knowledge.HybridIndex{
			DB: a.db, IndexLock: &a.indexMu, Embedder: a.currentEmbedder(),
		}
	}
	return &knowledge.SearchService{
		Repo: br.PrimaryRepo, Active: br.ActiveRepo, BaseBranch: br.BaseBranch,
		Cache: &a.cache, Hybrid: hybrid,
	}
}

func (a *App) mcpHandler() http.Handler {
	tools := integrations.MCP[SearchResponse]{
		Repo: a.searchService().Repo,
		ListTasks: func(ctx context.Context, filter string) ([]integrations.MCPTaskSummary, error) {
			return integrations.ListMCPTasks(ctx, a.db, filter)
		},
		Search: func(ctx context.Context, query string) SearchResponse {
			resp, _ := a.searchService().Search(ctx, query)
			if resp.Hits == nil {
				resp.Hits = []rag.Hit{}
			}
			if resp.GitRef != nil && resp.GitRef.Refs == nil {
				resp.GitRef.Refs = []gitcheck.ResolvedRef{}
			}
			return resp
		},
	}
	if a.db != nil {
		tools.Propose = func(ctx context.Context, title, body string, findings []security.AuditFinding) (int64, string, error) {
			title = mail.NormalizeTitle(title)
			id, err := a.createMCPProposalLetter(ctx, title, body, findings)
			return id, title, err
		}
	}
	return tools.Handler()
}

func (a *App) createMCPProposalLetter(ctx context.Context, title, body string, findings []security.AuditFinding) (int64, error) {
	txCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var letterID int64
	err := pgx.BeginFunc(txCtx, a.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if _, err := q.LockDeskRevForUpdate(txCtx); err != nil {
			return err
		}
		w := a.transactions().NewWork(txCtx, tx)
		prov := transaction.ProvenanceInput{
			Channel: "mcp", SenderKind: "agent", IngressPrincipalID: "agent:mcp",
			Integrity: "untrusted", Confidentiality: "public", AuditFindings: findings,
		}
		_, id, _, err := w.ReceiveWithProvenance(Command{Sender: "MCP", Title: title, Body: body}, "mcp", "", prov, true)
		if err != nil {
			return err
		}
		letterID = id
		_, err = q.BumpDeskRev(txCtx)
		return err
	})
	return letterID, err
}

func (a *App) change(ctx context.Context, c Command) (transaction.Result, error) {
	return a.base().Change(ctx, a.transactions(), c, harness.ChangeOptions{PublishEvent: true})
}

func canAccessAPI(p deskkit.Principal, method, path string) bool {
	if path == "/api/ingest" {
		return p.IsOperator() || p.IsConnector()
	}
	if p.IsOperator() {
		return true
	}
	if !p.IsAgent() {
		return false
	}
	switch {
	case (path == "/api/revision" || path == "/api/state" || path == "/api/day" || path == "/api/events") && method == http.MethodGet:
		return true
	case (path == "/api/action" || path == "/api/search") && method == http.MethodPost:
		return true
	case path == "/api/zones" && (method == http.MethodGet || method == http.MethodPost):
		return true
	case path == "/api/blobs" && method == http.MethodPost:
		return true
	case strings.HasPrefix(path, "/api/blobs/") && method == http.MethodGet:
		return true
	case path == "/api/telemetry" && (method == http.MethodGet || method == http.MethodPost):
		return true
	case strings.HasPrefix(path, "/api/claims") && method == http.MethodGet:
		return true
	default:
		return false
	}
}

func (a *App) registerKnowledgeAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "post-search", Method: http.MethodPost, Path: "/api/search",
	}, func(ctx context.Context, in *struct{ Body knowledge.SearchQueryRequest }) (*struct {
		Status int
		Body   SearchResponse
	}, error) {
		resp, status := a.searchService().Search(ctx, in.Body.Query)
		return &struct {
			Status int
			Body   SearchResponse
		}{Status: status, Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-search-universal", Method: http.MethodPost, Path: "/api/search/universal",
	}, func(ctx context.Context, in *struct{ Body knowledge.UniversalSearchRequest }) (*struct {
		Status int
		Body   UniversalSearchResponse
	}, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Универсальный поиск доступен только оператору.")
		}
		resp, status := a.search().Universal().SearchUniversal(ctx, in.Body)
		return &struct {
			Status int
			Body   UniversalSearchResponse
		}{Status: status, Body: resp}, nil
	})

	zones := func() *knowledge.Zones { return a.search().Zones() }
	knowledge.RegisterZonesAPI(api, zones, a.transactions().CheckAnyActiveRunTaint)
	knowledge.RegisterTelemetryAPI(api, zones)
	knowledge.RegisterSyncAPI(api, func(ctx context.Context) (syncSnapshotResponse, error) {
		return zones().BuildSyncSnapshot(ctx)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-day-summary", Method: http.MethodGet, Path: "/api/day",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body observability.DaySummaryResponse }, error) {
		m := &observability.Metrics{
			DB: a.db, Project: a.project,
			Reports: observability.NewReports(a.db, a.base().ReadRawState, observability.L4Codes{}),
		}
		resp, err := m.DaySummary(ctx)
		return &struct{ Body observability.DaySummaryResponse }{Body: resp}, deskkit.MapAPIError(err)
	})

	harness.RegisterClaimAPI(api, a.base(), func() *knowledge.Claims {
		return a.search().Claims(transaction.SyncUUIDPattern.MatchString)
	})
}

func (a *App) Handler(host string) http.Handler {
	b := a.base()
	creds := b.Credentials()
	r, api := harness.NewHumaRouter("Vernier Intake Test", "", harness.SecurityMiddleware(harness.SecurityOptions{
		Host:            host,
		Creds:           creds,
		SecurityHeaders: true,
		AllowMCP:        true,
		StreamGetMatch:  func(p string) bool { return p == "/api/events" },
		BodyLimit:       func(*http.Request) int64 { return deskkit.MaxAPIBodyBytes },
		CanAccess:       canAccessAPI,
	}))
	harness.RegisterCoreAPI(api, harness.CoreAPIOptions{
		Base: b, Change: a.change, CheckAgentAction: true, Idempotent: true, RegisterRevision: true,
	})
	(&intake.Service{
		DB: a.db, Publish: b.Hub().Publish, NewWork: a.transactions().NewWork, MapError: deskkit.MapAPIError,
	}).RegisterIngestAPI(api)
	a.registerKnowledgeAPI(api)

	r.Get("/api/events", harness.HandleEvents(a.db, b.Hub(), ""))
	mcpH := a.mcpHandler()
	r.Method(http.MethodPost, "/mcp", mcpH)
	r.Method(http.MethodGet, "/mcp", mcpH)
	r.Method(http.MethodDelete, "/mcp", mcpH)
	harness.RegisterRootCookie(r, creds, host)
	return r
}
