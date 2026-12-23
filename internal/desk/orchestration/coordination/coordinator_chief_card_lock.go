package coordination

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/pgops"
)

func (e *ChiefEngine) pushChiefStreamEvent(ctx context.Context, q *dbgen.Queries, ev StreamEvent) {
	if ev.Letter > 0 {
		private, err := q.WorkGetLetterPrivate(ctx, ev.Letter)
		if err != nil || private || ev.Private {
			return
		}
	}
	e.coalescer.Push(coordinator.CoalescerEvent{
		Kind: ev.Kind, Rev: ev.Rev, Task: ev.Task, Letter: ev.Letter, Request: ev.Request, Private: ev.Private,
	})
}

type chiefCardLocks struct {
	inFlight sync.Map
	pool     *pgxpool.Pool // protected by ChiefEngine.mu until the engine stops
}

func (l *chiefCardLocks) close() {
	if l.pool != nil {
		l.pool.Close()
	}
}

func (e *ChiefEngine) chiefCardLockPool(ctx context.Context) (*pgxpool.Pool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stopped {
		return nil, errors.New("chief coordinator is stopped")
	}
	if e.cardLocks.pool != nil {
		return e.cardLocks.pool, nil
	}
	// Card actions also use the Desk pool. Lock sessions must leave it available even at capacity.
	cfg := e.app.DB.Config()
	cfg.MinConns, cfg.MinIdleConns = 0, 0
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	e.cardLocks.pool = pool
	return pool, nil
}

func (e *ChiefEngine) lockChiefCard(ctx context.Context, cardID int64) (func(), error) {
	conflict := coord.ChiefConflictError{Message: fmt.Sprintf("карточка #%d уже обрабатывается", cardID)}
	if _, loaded := e.cardLocks.inFlight.LoadOrStore(cardID, struct{}{}); loaded {
		return nil, conflict
	}
	releaseGuard := true
	defer func() {
		if releaseGuard {
			e.cardLocks.inFlight.Delete(cardID)
		}
	}()

	pool, err := e.chiefCardLockPool(ctx)
	if err != nil {
		return nil, err
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	var locked bool
	if err := conn.QueryRow(ctx, "VALUES (pg_try_advisory_lock($1::bigint))", cardID).Scan(&locked); err != nil {
		// A canceled query can leave the result of acquisition unknown.
		discardChiefCardLockConn(conn)
		return nil, err
	}
	if !locked {
		conn.Release()
		return nil, conflict
	}
	releaseGuard = false
	return func() {
		defer e.cardLocks.inFlight.Delete(cardID)
		unlockChiefCard(conn, cardID)
	}, nil
}

func unlockChiefCard(conn *pgxpool.Conn, cardID int64) {
	ctx, cancel := context.WithTimeout(context.Background(), coordinatorRefreshWindow)
	defer cancel()
	var unlocked bool
	err := conn.QueryRow(ctx, "VALUES (pg_advisory_unlock($1::bigint))", cardID).Scan(&unlocked)
	if err != nil || !unlocked {
		pgops.LogNonFatalErrf(err, "chief.unlock_card(id=%d)", cardID)
		discardChiefCardLockConn(conn)
		return
	}
	conn.Release()
}

func discardChiefCardLockConn(conn *pgxpool.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), coordinatorRefreshWindow)
	defer cancel()
	pgops.LogNonFatalErr("chief.close_card_lock_connection", conn.Hijack().Close(ctx))
}
