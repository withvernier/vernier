package branches

import (
	"sync"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Mirror struct {
	BranchMu         sync.RWMutex
	BranchSwitchMu   sync.Mutex
	BaseBranchName   string
	ActiveBranchName string
}
type Service struct {
	*Mirror
	DB              *pgxpool.Pool
	Project         string
	Repos           map[string]gitcheck.Repository
	ListenPortState *RuntimePort
	Identity        *deskkit.ProjectIdentity
	Publish         func(deskkit.StreamEvent)
}
