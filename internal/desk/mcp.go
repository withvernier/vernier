package desk

import (
	"context"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/integrations"
	"vernier/internal/desk/mail"
	"vernier/internal/desk/orchestration/intake"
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
	tools := integrations.MCP[SearchResponse]{
		Repo: a.search().Repo,
		ListTasks: func(ctx context.Context, filter string) ([]integrations.MCPTaskSummary, error) {
			return integrations.ListMCPTasks(ctx, a.db, filter)
		},
		Search: func(ctx context.Context, query string) SearchResponse { return mcpSearch(a, ctx, query) },
	}
	if a.db != nil {
		tools.Propose = func(ctx context.Context, title, body string, findings []security.AuditFinding) (int64, string, error) {
			title = mail.NormalizeTitle(title)
			id, err := createMCPProposalLetter(a, ctx, title, body, findings)
			return id, title, err
		}
	}
	return tools.Handler()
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

const mailAccount = intake.MailAccount

func intakeFor(a *App) *intake.Service {
	return &intake.Service{DB: a.db, Publish: a.stream.Publish, NewWork: a.transactions().NewWork, MapError: mapAPIError}
}
func (a *App) ImportMail(ctx context.Context, dir string) (int, error) {
	return intakeFor(a).ImportMail(ctx, dir)
}
