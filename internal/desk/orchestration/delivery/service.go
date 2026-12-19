package delivery

import (
	"context"
	"sync/atomic"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/jira"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	DB                *pgxpool.Pool
	Project           string
	Repos             map[string]gitcheck.Repository
	Jira              *jira.Client
	StateQuery        string
	Facts             *atomic.Pointer[CompletionFactsStore]
	NewWork           func(context.Context, pgx.Tx) transaction.Work
	Publish           func(deskkit.StreamEvent)
	BaseBranch        func() string
	ResolveSearchFact func(context.Context, string, string) SearchIndexFact
}
