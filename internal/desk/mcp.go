package desk

import (
	"context"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/integrations"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
	"vernier/internal/security"
)

const (
	mcpProtocolVersion = integrations.MCPProtocolVersion
	mcpMaxBodyBytes    = integrations.MCPMaxBodyBytes
)

func (a *App) mcpHandler() http.Handler {
	tools := integrations.MCP[SearchResponse]{
		Repo: a.searchRepo,
		ListTasks: func(ctx context.Context, filter string) ([]integrations.MCPTaskSummary, error) {
			return integrations.ListMCPTasks(ctx, a.db, filter)
		},
		Search: a.mcpSearch,
	}
	if a.db != nil {
		tools.Propose = func(ctx context.Context, title, body string, findings []security.AuditFinding) (int64, string, error) {
			title = normalizeImportedTitle(title)
			id, err := a.createMCPProposalLetter(ctx, title, body, findings)
			return id, title, err
		}
	}
	return tools.Handler()
}

func (a *App) createMCPProposalLetter(ctx context.Context, title, body string, findings []security.AuditFinding) (int64, error) {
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
		w := work{txCtx, tx, a}
		prov := provenanceInput{
			Channel:            "mcp",
			SenderKind:         "agent",
			IngressPrincipalID: "agent:mcp",
			Integrity:          "untrusted",
			Confidentiality:    "public",
			AuditFindings:      findings,
		}
		_, id, _, err := w.receiveWithProvenance(Command{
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
		a.publishEvent(StreamEvent{Rev: nextRev, Kind: "mail", Letter: letterID})
	}
	return letterID, err
}

func (a *App) mcpSearch(ctx context.Context, query string) SearchResponse {
	resp, _ := a.searchContext(ctx, query)
	if resp.Hits == nil {
		resp.Hits = []rag.Hit{}
	}
	if resp.GitRef != nil && resp.GitRef.Refs == nil {
		resp.GitRef.Refs = []gitcheck.ResolvedRef{}
	}
	return resp
}
