package desk

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/integrations"
	"vernier/internal/desk/mail"
	"vernier/internal/desk/orchestration/intake"
	"vernier/internal/desk/routes"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
	"vernier/internal/security"
)

const (
	mcpProtocolVersion = integrations.MCPProtocolVersion
	mcpMaxBodyBytes    = integrations.MCPMaxBodyBytes
)

func mcpHandler(a *App) http.Handler {
	return a.newMCPHandler(MCPConfig{})
}

// MCPConfig supplies the host's current consumer and delivery authorization.
// The callbacks run on every request and must use server-verified identity and policy.
type MCPConfig struct {
	// AuthenticateConsumer returns a binding for a verified external-only credential.
	// Return false only for requests outside the external credential scheme.
	AuthenticateConsumer func(*http.Request) (MCPConsumerBinding, bool)
	// ResolvePublication authorizes the caller, destination, and recipient and
	// returns the current audience policy and observed schema pin of the delivery tool.
	ResolvePublication func(context.Context, integrations.PublicationRequest) (integrations.ExternalConsumerPolicy, string, error)
	SendPublication    integrations.MCPBoundActionSender
}

type MCPConsumerBinding struct {
	ID        string
	ChannelID string
	Policy    integrations.ExternalConsumerPolicy
}

const mcpExternalConsumerRole deskkit.PrincipalRole = "external_consumer"

// HandlerWithMCP mounts configured MCP on the Desk HTTP server. The external
// credential is only interpreted at /mcp.
func (a *App) HandlerWithMCP(host string, config MCPConfig) http.Handler {
	desk := a.Handler(host)
	creds := credentials(a)
	cfg := creds.ServerConfig()
	mcp := branchesFor(a).WithProjectIdentityHeader(a.newMCPHandler(config))
	// Apply the shared MCP transport checks. The role gate below also
	// accepts a verified external consumer with a project-bound policy.
	secured := routes.SecurityMiddleware(routes.SecurityOptions{
		Host: host, PublicOrigin: cfg.PublicOrigin, TrustedProxies: cfg.TrustedProxies,
		UIVersion: uiVersion, AllowMCP: true, MCPMaxBodyBytes: mcpMaxBodyBytes,
		MCPProtocolVersion: mcpProtocolVersion,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if config.AuthenticateConsumer != nil {
			binding, external := config.AuthenticateConsumer(r)
			if external {
				a.serveMCPConsumer(w, r, mcp, binding)
				return
			}
		}
		principal := creds.ResolvePrincipal(r, host)
		if cfg.IsRemote() && !principal.IsAgent() && !principal.IsOperator() {
			if principal.Role == RoleUnknown {
				w.Header().Set("WWW-Authenticate", `Bearer realm="vernier"`)
				writeSecurityError(w, r, http.StatusUnauthorized, "Для доступа к /mcp требуется Bearer-токен.")
				return
			}
			writeSecurityError(w, r, http.StatusForbidden, "Недостаточно прав для доступа к /mcp.")
			return
		}
		ctx := deskkit.WithPrincipal(r.Context(), principal)
		mcp.ServeHTTP(w, r.WithContext(ctx))
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp" {
			switch r.Method {
			case http.MethodGet, http.MethodPost, http.MethodDelete:
				secured.ServeHTTP(w, r)
				return
			}
		}
		desk.ServeHTTP(w, r)
	})
}

func (a *App) serveMCPConsumer(w http.ResponseWriter, r *http.Request, next http.Handler, binding MCPConsumerBinding) {
	policy := binding.Policy
	if a.db == nil || strings.TrimSpace(binding.ID) == "" || binding.ChannelID == "" ||
		policy.ProjectID != projectIDForIdentity(a) || policy.Revoked || policy.Validate() != nil {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	var matches bool
	err := a.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT FROM mcp_publication_channel
			WHERE id = $1 AND project_id = $2 AND audience_id = $3 AND connection_id = $4
		)`, binding.ChannelID, policy.ProjectID, policy.AudienceID, policy.ConnectionID).Scan(&matches)
	if err != nil || !matches {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	ctx = deskkit.WithPrincipal(ctx, deskkit.Principal{Role: mcpExternalConsumerRole, ID: binding.ID})
	ctx = integrations.WithMCPExternalConsumer(ctx, policy, binding.ChannelID)
	next.ServeHTTP(w, r.WithContext(ctx))
}

func (a *App) newMCPHandler(config MCPConfig) http.Handler {
	tools := integrations.MCP[SearchResponse]{
		Repo: a.search().Repo,
		ListTasks: func(ctx context.Context, filter string) ([]integrations.MCPTaskSummary, error) {
			return integrations.ListMCPTasks(ctx, a.db, filter)
		},
		Search: func(ctx context.Context, query string) SearchResponse { return mcpSearch(a, ctx, query) },
	}
	if a.db != nil {
		tools.ExternalStore = integrations.NewMCPExternalStore(a.db)
		tools.OutboundActions = a.mcpOutboundActions(config)
		tools.Propose = func(ctx context.Context, title, body string, findings []security.AuditFinding) (int64, string, error) {
			title = mail.NormalizeTitle(title)
			id, err := createMCPProposalLetter(a, ctx, title, body, findings)
			return id, title, err
		}
	}
	return tools.Handler()
}

func (a *App) mcpOutboundActions(config MCPConfig) *integrations.MCPOutboundActions {
	if config.ResolvePublication == nil || config.SendPublication == nil {
		return nil
	}
	return &integrations.MCPOutboundActions{
		Store: integrations.NewMCPBoundActionStore(a.db),
		Send:  config.SendPublication,
		Resolve: func(ctx context.Context, req integrations.PublicationRequest) (integrations.MCPPublicationState, error) {
			p := principalFromContext(ctx)
			if !p.CanReviewOrMerge() && (!p.IsAgent() || p.ID == "agent:mcp") {
				return integrations.MCPPublicationState{}, integrations.ErrApprovalInvalidated
			}
			policy, schemaPin, err := config.ResolvePublication(ctx, req)
			if err != nil {
				return integrations.MCPPublicationState{}, err
			}
			if policy.ProjectID != projectIDForIdentity(a) || !policy.AllowsTool(integrations.MCPToolGetResult) {
				return integrations.MCPPublicationState{}, integrations.ErrApprovalInvalidated
			}
			revision, err := a.mcpPublicationRevision(ctx, policy, req.ResultRef)
			if err != nil {
				return integrations.MCPPublicationState{}, err
			}
			return integrations.MCPPublicationState{
				ResultRevision:   revision,
				PermissionDigest: policy.PermissionFingerprint(),
				ToolSchemaSHA256: schemaPin,
			}, nil
		},
	}
}

func (a *App) mcpPublicationRevision(ctx context.Context, policy integrations.ExternalConsumerPolicy, ref string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Delivery rechecks the revision while holding the approval transaction.
	// Use a separate connection so it can recheck even when the pool is full.
	conn, err := pgx.ConnectConfig(ctx, a.db.Config().ConnConfig)
	if err != nil {
		return 0, err
	}
	defer conn.Close(ctx)
	var result integrations.PublishedResult
	err = conn.QueryRow(ctx, `
		SELECT r.projection
		FROM published_result_revision r JOIN mcp_publication_channel c ON c.id = r.channel_id
		WHERE c.project_id = $1 AND c.audience_id = $2 AND r.result_ref = $3
		  AND ($4 = '' OR c.connection_id = $4)
		ORDER BY r.revision DESC
		LIMIT 1
	`, policy.ProjectID, policy.AudienceID, strings.TrimSpace(ref), policy.ConnectionID).Scan(&result)
	if err != nil {
		return 0, err
	}
	if !policy.PermitsResult(result) {
		return 0, integrations.ErrApprovalInvalidated
	}
	return result.Revision, nil
}

func createMCPProposalLetter(a *App, ctx context.Context, title, body string, findings []security.AuditFinding) (int64, error) {
	txCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var (
		letterID int64
		nextRev  int64
	)
	err := pgx.BeginFunc(txCtx, a.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if _, err := q.LockDeskRevForUpdate(txCtx); err != nil {
			return err
		}
		w := a.transactions().NewWork(txCtx, tx)
		prov := transaction.ProvenanceInput{
			Channel:            "mcp",
			SenderKind:         "agent",
			IngressPrincipalID: "agent:mcp",
			Integrity:          "untrusted",
			Confidentiality:    "public",
			AuditFindings:      findings,
		}
		_, id, _, err := w.ReceiveWithProvenance(Command{
			Sender:  "MCP",
			Title:   title,
			Body:    body,
			Private: false,
		}, "mcp", "", prov, true)
		if err != nil {
			return err
		}
		letterID = id
		nextRev, err = q.BumpDeskRev(txCtx)
		return err
	})
	if err == nil && nextRev > 0 {
		a.stream.Publish(StreamEvent{Rev: nextRev, Kind: "mail", Letter: letterID})
	}
	return letterID, err
}

func mcpSearch(a *App, ctx context.Context, query string) SearchResponse {
	resp, _ := a.search().Search(ctx, query)
	if resp.Hits == nil {
		resp.Hits = []rag.Hit{}
	}
	if resp.GitRef != nil && resp.GitRef.Refs == nil {
		resp.GitRef.Refs = []gitcheck.ResolvedRef{}
	}
	return resp
}

func intakeFor(a *App) *intake.Service {
	return &intake.Service{DB: a.db, Publish: a.stream.Publish, NewWork: a.transactions().NewWork, MapError: mapAPIError}
}
func (a *App) ImportMail(ctx context.Context, dir string) (int, error) {
	return intakeFor(a).ImportMail(ctx, dir)
}
