package harness

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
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

// AgentAllowedActions re-exports the production action allowlist for agent principals.
var AgentAllowedActions = routes.AgentAllowedActions

// SecurityOptions configures SecurityMiddleware for test handlers.
type SecurityOptions struct {
	Host                   string
	Mode                   string
	PublicOrigin           string
	TrustedProxies         []netip.Prefix
	ServerPolicy           *routes.ServerPolicy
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

// SecurityMiddleware invokes the real production routes.SecurityMiddleware so test
// routers enforce the exact same security headers, CrossOriginProtection, MCP guards,
// /files/ ACL, and deny-by-default /api/* ACL logic as production Desk.
func SecurityMiddleware(opts SecurityOptions) func(http.Handler) http.Handler {
	var resolve func(*http.Request, string) deskkit.Principal
	if opts.Creds != nil {
		resolve = opts.Creds.ResolvePrincipal
	}
	return routes.SecurityMiddleware(routes.SecurityOptions{
		Host:                   opts.Host,
		Mode:                   opts.Mode,
		PublicOrigin:           opts.PublicOrigin,
		TrustedProxies:         opts.TrustedProxies,
		ServerPolicy:           opts.ServerPolicy,
		ResolvePrincipal:       resolve,
		Permissive:             opts.Permissive,
		AllowMCP:               opts.AllowMCP,
		MCPMaxBodyBytes:        integrations.MCPMaxBodyBytes,
		MCPProtocolVersion:     integrations.MCPProtocolVersion,
		StreamGetMatch:         opts.StreamGetMatch,
		RequireMergeSameOrigin: opts.RequireMergeSameOrigin,
		BodyLimit:              opts.BodyLimit,
		OverridePrincipal:      opts.OverridePrincipal,
		CanAccess:              opts.CanAccess,
		CheckFilesACL:          true,
	})
}

// DefaultCanAccess enforces the production declarative RouteRegistry ACL rules.
func DefaultCanAccess(p deskkit.Principal, method, path string) bool {
	return routes.DefaultACLRegistry().CanAccessPrincipal(p, method, path, p.ProjectRole != "")
}

// RegisterAuthMux mounts /api/auth/* handlers onto mux for integration test harnesses.
func RegisterAuthMux(mux *http.ServeMux, creds *auth.Credentials) {
	auth.RegisterAuthMux(mux, creds)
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
			rev, err := dbgen.New(opts.Base.db()).GetDeskRev(ctx)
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
			if p.CanReviewOrMerge() {
				topic = events.SseTopicOperator
			} else {
				topic = events.SseTopicAgent
			}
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
	deskkit.WriteJSON(w, status, payload)
}

// RegisterPRAPI wires PR routes with optional lock, provider, and push overrides.
func RegisterPRAPI(
	api huma.API,
	b *Base,
	lock func(context.Context, string) (func(), error),
	provider func() *integrations.ProviderConfig,
	push func() *integrations.PushFunc,
) {
	snap := b.snapshot()
	svc := &integrations.PRService{
		DB: snap.db, Project: snap.project, Repos: snap.repos,
		ActiveBranch: b.ActiveBranch, BaseBranch: b.BaseBranch, Lock: lock,
	}
	remote := integrations.PullRequests{Connect: func(ctx context.Context, url, prov string) (*gitcheck.PRProviderClient, gitcheck.PRAPIRemoteInfo, error) {
		cl := *svc
		if provider != nil {
			cl.Provider = provider()
		}
		return cl.ConnectForPrincipal(ctx, url, prov)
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
