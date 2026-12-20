package harness

import (
	"context"
	"encoding/json"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/commands"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/events"
	"vernier/internal/desk/integrations"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/projection"
	"vernier/internal/desk/routes"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

// AgentAllowedActions is the default action allowlist for agent principals.
var AgentAllowedActions = map[string]bool{
	"receive": true, "ask": true, "critical": true, "plan": true,
	"start": true, "stop": true, "submit": true, "taint_run": true,
	"consult": true, "handoff_offer": true, "handoff_accept": true,
	"handoff_decline": true, "handoff_cancel": true,
	"record_input_check": true, "sync_input_checks": true,
}

// SecurityOptions configures SecurityMiddleware for test handlers.
type SecurityOptions struct {
	Host                   string
	Creds                  *auth.Credentials
	Permissive             bool
	SecurityHeaders        bool
	AllowMCP               bool
	StreamGetMatch         func(path string) bool
	RequireMergeSameOrigin func(*http.Request) bool
	BodyLimit              func(*http.Request) int64
	OverridePrincipal      func(*http.Request, string, deskkit.Principal) deskkit.Principal
	CanAccess              func(deskkit.Principal, string, string) bool
}

// SecurityMiddleware enforces Desk HTTP origin, CSRF, body-limit, and principal ACL rules.
func SecurityMiddleware(opts SecurityOptions) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if opts.Permissive {
				p := opts.Creds.ResolvePrincipal(r, opts.Host)
				next.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
				return
			}
			if opts.SecurityHeaders {
				w.Header().Set("X-Content-Type-Options", "nosniff")
				w.Header().Set("Referrer-Policy", "no-referrer")
			}
			if r.Host != opts.Host || (strings.HasPrefix(r.URL.Path, "/api/") && r.Header.Get("Sec-Fetch-Site") == "cross-site") {
				deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Откройте приложение по локальному адресу")
				return
			}
			if opts.AllowMCP && r.URL.Path == "/mcp" {
				if !handleMCPGuard(w, r, opts.Host) {
					return
				}
				p := opts.Creds.ResolvePrincipal(r, opts.Host)
				next.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
				return
			}
			if !checkAPIOrigin(w, r, opts) {
				return
			}
			p := opts.Creds.ResolvePrincipal(r, opts.Host)
			if opts.OverridePrincipal != nil {
				p = opts.OverridePrincipal(r, opts.Host, p)
			}
			if strings.HasPrefix(r.URL.Path, "/api/") && opts.CanAccess != nil && !opts.CanAccess(p, r.Method, r.URL.Path) {
				deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недостаточно прав для выполнения операции.")
				return
			}
			next.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
		})
	}
}

func handleMCPGuard(w http.ResponseWriter, r *http.Request, host string) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		http.Error(w, "Межсайтовые запросы к /mcp запрещены", http.StatusForbidden)
		return false
	}
	if orig := r.Header.Get("Origin"); orig != "" && orig != "http://"+host {
		http.Error(w, "Недоступный источник для /mcp", http.StatusForbidden)
		return false
	}
	if r.ContentLength > integrations.MCPMaxBodyBytes {
		http.Error(w, "Тело MCP-запроса превышает 128 КиБ", http.StatusRequestEntityTooLarge)
		return false
	}
	w.Header().Set("MCP-Protocol-Version", integrations.MCPProtocolVersion)
	r.Body = http.MaxBytesReader(w, r.Body, integrations.MCPMaxBodyBytes)
	return true
}

func checkAPIOrigin(w http.ResponseWriter, r *http.Request, opts SecurityOptions) bool {
	hasBearer := strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Authorization"))), "bearer ")
	if r.Method == http.MethodGet && opts.StreamGetMatch != nil && opts.StreamGetMatch(r.URL.Path) {
		site := r.Header.Get("Sec-Fetch-Site")
		if site == "cross-site" || site == "same-site" ||
			(r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+opts.Host) ||
			(!hasBearer && r.Header.Get("X-VRN-Desk") != "1" && site != "same-origin") {
			deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
			return false
		}
		return true
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		return true
	}
	if hasBearer {
		if orig := r.Header.Get("Origin"); orig != "" && orig != "http://"+opts.Host {
			deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
			return false
		}
	} else if r.Header.Get("X-VRN-Desk") != "1" || (r.Method == http.MethodPost && r.Header.Get("Origin") != "http://"+opts.Host) {
		deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
		return false
	}
	if opts.RequireMergeSameOrigin != nil && opts.RequireMergeSameOrigin(r) {
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" || r.Header.Get("Sec-Fetch-Site") != "same-origin" {
			deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Откройте письмо в рабочей почте проекта.")
			return false
		}
	}
	if opts.BodyLimit != nil {
		r.Body = http.MaxBytesReader(w, r.Body, opts.BodyLimit(r))
	}
	return true
}

// NewHumaRouter creates a Chi router with the provided middleware and a Huma API.
func NewHumaRouter(title, openAPIPath string, middleware ...func(http.Handler) http.Handler) (*chi.Mux, huma.API) {
	r := chi.NewRouter()
	for _, mw := range middleware {
		if mw != nil {
			r.Use(mw)
		}
	}
	cfg := huma.DefaultConfig(title, "1.0.0")
	cfg.OpenAPIPath = openAPIPath
	cfg.DocsPath = ""
	cfg.SchemasPath = ""
	cfg.CreateHooks = nil
	return r, humachi.New(r, cfg)
}

// RegisterRootCookie mounts GET / issuing the operator session cookie.
func RegisterRootCookie(r chi.Router, creds *auth.Credentials, host string) {
	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		creds.IssueOperatorSessionCookie(w, req, host)
		w.WriteHeader(http.StatusOK)
	})
}

// CoreAPIOptions configures RegisterCoreAPI.
type CoreAPIOptions struct {
	Base               *Base
	Change             func(context.Context, transaction.Command) (transaction.Result, error)
	CheckAgentAction   bool
	Idempotent         bool
	RegisterRevision   bool
	RegisterCommands   bool
	SkipState          bool
	ActionForbiddenMsg string
}

// RegisterCoreAPI registers standard /api/revision, /api/state, /api/action, /api/commands/{id}.
func RegisterCoreAPI(api huma.API, opts CoreAPIOptions) {
	if opts.RegisterRevision {
		huma.Register(api, huma.Operation{
			OperationID: "get-revision", Method: http.MethodGet, Path: "/api/revision",
		}, func(ctx context.Context, _ *struct{}) (*struct{ Body int64 }, error) {
			rev, err := dbgen.New(opts.Base.DB).GetDeskRev(ctx)
			return &struct{ Body int64 }{Body: rev}, deskkit.MapAPIError(err)
		})
	}
	if !opts.SkipState {
		huma.Register(api, huma.Operation{
			OperationID: "get-state", Method: http.MethodGet, Path: "/api/state",
		}, func(ctx context.Context, _ *struct{}) (*struct {
			Body struct {
				Data  json.RawMessage `json:"data"`
				Scope string          `json:"scope,omitempty"`
			}
		}, error) {
			raw, err := opts.Base.ReadRawState(ctx)
			if err != nil {
				return nil, deskkit.MapAPIError(err)
			}
			if !deskkit.PrincipalFromContext(ctx).IsOperator() {
				if raw, err = projection.FilterStateForAgent(raw); err != nil {
					return nil, deskkit.MapAPIError(err)
				}
			}
			out := &struct {
				Body struct {
					Data  json.RawMessage `json:"data"`
					Scope string          `json:"scope,omitempty"`
				}
			}{}
			out.Body.Data = raw
			return out, nil
		})
	}
	huma.Register(api, huma.Operation{
		OperationID: "post-action", Method: http.MethodPost, Path: "/api/action",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true,
	}, func(ctx context.Context, in *struct {
		Actor string `header:"X-VRN-Actor"`
		Body  transaction.Command
	}) (*struct{ Body transaction.Result }, error) {
		p := deskkit.PrincipalFromContext(ctx)
		if opts.CheckAgentAction && !p.IsOperator() && (!p.IsAgent() || !AgentAllowedActions[strings.TrimSpace(in.Body.Action)]) {
			msg := opts.ActionForbiddenMsg
			if msg == "" {
				msg = "Действие доступно только разработчику в Почте."
			}
			return nil, huma.Error403Forbidden(msg)
		}
		var (
			res transaction.Result
			err error
		)
		if opts.Idempotent {
			payload := in.Body
			payload.CommandID = ""
			res, err = commands.ExecuteIdempotent(ctx, opts.Base.Commands(), p.CommandActor(), "action", in.Body.CommandID, payload, func() (transaction.Result, bool, error) {
				r, e := opts.Change(ctx, in.Body)
				return r, false, e
			})
		} else {
			res, err = opts.Change(ctx, in.Body)
		}
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &struct{ Body transaction.Result }{Body: res}, nil
	})
	if opts.RegisterCommands {
		huma.Register(api, huma.Operation{
			OperationID: "get-command-status", Method: http.MethodGet, Path: "/api/commands/{id}",
		}, func(ctx context.Context, in *struct {
			ID string `path:"id"`
		}) (*struct{ Body commands.CommandRecord }, error) {
			p := deskkit.PrincipalFromContext(ctx)
			rec, err := opts.Base.Commands().GetCommandRecord(ctx, in.ID)
			if err != nil {
				return nil, deskkit.MapAPIError(err)
			}
			if !p.IsOperator() && rec.Actor != string(p.Role) {
				return nil, huma.Error403Forbidden("Доступ к чужой команде запрещён.")
			}
			return &struct{ Body commands.CommandRecord }{Body: rec}, nil
		})
	}
}

// HandleEvents serves the operator/agent SSE stream endpoint.
func HandleEvents(db *pgxpool.Pool, stream *events.Hub, internalErrMsg string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := deskkit.PrincipalFromContext(r.Context())
		topic := ""
		switch p.Role {
		case deskkit.RoleOperator:
			topic = events.SseTopicOperator
		case deskkit.RoleAgent:
			topic = events.SseTopicAgent
		default:
			deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недостаточно прав для подключения к потоку событий.")
			return
		}
		broker := stream.Ensure()
		if db != nil {
			qCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			rev, err := dbgen.New(db).GetDeskRev(qCtx)
			cancel()
			if err != nil {
				msg := internalErrMsg
				if msg == "" {
					msg = "Ошибка чтения ревизии."
				}
				deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, msg)
				return
			}
			broker.ObserveRev(rev)
		}
		broker.ServeTopic(w, r, topic)
	}
}

// WriteJSON writes a JSON response with the given status code.
func WriteJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// RegisterPRAPI wires PR routes with optional lock, provider, and push overrides.
func RegisterPRAPI(
	api huma.API,
	b *Base,
	lock func(context.Context, string) (func(), error),
	provider func() *integrations.ProviderConfig,
	push func() *integrations.PushFunc,
) {
	svc := &integrations.PRService{
		DB: b.DB, Project: b.Project, Repos: b.Repos,
		ActiveBranch: b.ActiveBranch, BaseBranch: b.BaseBranch, Lock: lock,
	}
	remote := integrations.PullRequests{Connect: func(ctx context.Context, url, prov string) (*gitcheck.PRProviderClient, gitcheck.PRAPIRemoteInfo, error) {
		cl := *svc
		if provider != nil {
			cl.Provider = provider()
		}
		return cl.Connect(ctx, url, prov)
	}}
	integrations.RegisterPRAPI(api, svc, remote, func(ctx context.Context, raw []byte) (integrations.PublishResponse, error) {
		del := *svc
		if push != nil {
			if fn := push(); fn != nil {
				del.Push = *fn
			}
		}
		return del.Publish(ctx, raw)
	})
}

// RegisterClaimAPI wires knowledge claim endpoints with idempotent command execution.
func RegisterClaimAPI(api huma.API, b *Base, claims func() *knowledge.Claims) {
	knowledge.ClaimHandlers{
		Claims: claims,
		Create: func(ctx context.Context, op, id string, payload any, apply func() (knowledge.ClaimView, bool, error)) (knowledge.ClaimView, error) {
			return commands.ExecuteIdempotent(ctx, b.Commands(), "developer", op, id, payload, apply)
		},
		Evidence: func(ctx context.Context, op, id string, payload any, apply func() (knowledge.ClaimEvidenceRecord, bool, error)) (knowledge.ClaimEvidenceRecord, error) {
			return commands.ExecuteIdempotent(ctx, b.Commands(), "developer", op, id, payload, apply)
		},
	}.Register(api)
}

// RouteACLRule aliases routes.RouteACLRule for test adapters.
type RouteACLRule = routes.RouteACLRule

// NewRouteRegistry proxies routes.NewRouteRegistry for test adapters.
func NewRouteRegistry[T any]() *routes.RouteRegistry[T] { return routes.NewRouteRegistry[T]() }

// DispatchMiddleware proxies routes.DispatchMiddleware for test adapters.
func DispatchMiddleware(mux *http.ServeMux) func(http.Handler) http.Handler {
	return routes.DispatchMiddleware(mux)
}

// StripProjectAPIPrefix proxies routes.StripProjectAPIPrefix for test adapters.
func StripProjectAPIPrefix(path string) string {
	return routes.StripProjectAPIPrefix(path)
}

// FilterStateForAgent proxies projection.FilterStateForAgent for test adapters.
func FilterStateForAgent(raw json.RawMessage) (json.RawMessage, error) {
	return projection.FilterStateForAgent(raw)
}
