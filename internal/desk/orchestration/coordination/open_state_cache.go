package coordination

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
)

const openStateLoadTimeout = 30 * time.Second

type openStateFlight struct {
	done chan struct{}
	raw  json.RawMessage
	err  error
}

type openStateCache struct {
	mu        sync.Mutex
	cachedRev int64
	cachedRaw json.RawMessage
	inFlight  map[int64]*openStateFlight
}

// ReadOpenState returns the rev-cached, singleflight-coalesced open desk state snapshot.
// When StateSummaryQuery is configured, it queries state_summary.sql with
// closedLimit=0 and includeSources=false (preserving closed dependencies of open
// tasks via open_dep_numbers). Otherwise it falls back to StateQuery.
func (a *Services) ReadOpenState(ctx context.Context) (json.RawMessage, error) {
	if a == nil || a.DB == nil {
		return nil, errors.New("coordination database is not configured")
	}
	rev, err := dbgen.New(a.DB).GetDeskRev(ctx)
	if err != nil {
		return nil, err
	}
	return a.openStateCache.getOrLoad(ctx, rev, a.DB, a.StateSummaryQuery, a.StateQuery)
}

func (c *openStateCache) getOrLoad(
	ctx context.Context, rev int64, db *pgxpool.Pool, summaryQuery, fallbackQuery string,
) (json.RawMessage, error) {
	c.mu.Lock()
	if len(c.cachedRaw) > 0 && c.cachedRev == rev {
		raw := bytes.Clone(c.cachedRaw)
		c.mu.Unlock()
		return raw, nil
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	flight, exists := c.inFlight[rev]
	if !exists {
		if c.inFlight == nil {
			c.inFlight = make(map[int64]*openStateFlight)
		}
		flight = &openStateFlight{done: make(chan struct{})}
		c.inFlight[rev] = flight
		trimmedSummary := strings.TrimSpace(summaryQuery)
		trimmedFallback := strings.TrimSpace(fallbackQuery)
		go func() {
			runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), openStateLoadTimeout)
			defer cancel()
			raw, qErr := queryOpenState(runCtx, db, trimmedSummary, trimmedFallback)
			c.finishFlight(rev, flight, raw, qErr)
		}()
	}
	c.mu.Unlock()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-flight.done:
		if flight.err != nil {
			return nil, flight.err
		}
		return bytes.Clone(flight.raw), nil
	}
}

func (c *openStateCache) finishFlight(rev int64, flight *openStateFlight, raw json.RawMessage, err error) {
	flight.raw = raw
	flight.err = err
	c.mu.Lock()
	if err == nil && len(raw) > 0 && (len(c.cachedRaw) == 0 || rev >= c.cachedRev) {
		c.cachedRev = rev
		c.cachedRaw = bytes.Clone(raw)
	}
	delete(c.inFlight, rev)
	c.mu.Unlock()
	close(flight.done)
}

func queryOpenState(ctx context.Context, db *pgxpool.Pool, summaryQuery, fallbackQuery string) (json.RawMessage, error) {
	var raw json.RawMessage
	switch {
	case summaryQuery != "":
		if err := db.QueryRow(ctx, summaryQuery, 0, false).Scan(&raw); err != nil {
			return nil, err
		}
	case fallbackQuery != "":
		if err := db.QueryRow(ctx, fallbackQuery).Scan(&raw); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("state query is not configured")
	}
	return raw, nil
}
