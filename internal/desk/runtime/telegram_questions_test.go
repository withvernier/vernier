package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vernier/internal/desk/dbgen"
)

type fakeQuestionOptionsDB struct {
	rev    int64
	letter json.RawMessage
	err    error
}

func (f *fakeQuestionOptionsDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("unexpected Exec")
}
func (f *fakeQuestionOptionsDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("unexpected Query")
}
func (f *fakeQuestionOptionsDB) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, errors.New("unexpected CopyFrom")
}
func (f *fakeQuestionOptionsDB) QueryRow(_ context.Context, query string, _ ...any) pgx.Row {
	return fakeDecideRow{scanFn: func(dest ...any) error {
		if !strings.Contains(query, "MailGetLetterDetailJSON") {
			return errors.New("unexpected query")
		}
		if f.err != nil {
			return f.err
		}
		*(dest[0].(*int64)) = f.rev
		*(dest[1].(*json.RawMessage)) = f.letter
		return nil
	}}
}

func newTestQuestionBridge(db *fakeQuestionOptionsDB) *TelegramDeskBridge {
	return NewTelegramDeskBridge(TelegramDeskDeps{
		Queries: func() (*dbgen.Queries, error) { return dbgen.New(db), nil },
	})
}

func TestTelegramDeskBridgeGetQuestionOptions(t *testing.T) {
	ctx := context.Background()

	// 1. Public question returns sanitized options.
	b := newTestQuestionBridge(&fakeQuestionOptionsDB{
		rev:    10,
		letter: json.RawMessage(`{"id":77,"private":false,"options":[" PostgreSQL ","SQLite",""]}`),
	})
	opts, err := b.GetQuestionOptions(ctx, "77")
	if err != nil || !slices.Equal(opts, []string{"PostgreSQL", "SQLite"}) {
		t.Fatalf("GetQuestionOptions(public) = (%v, %v), want [PostgreSQL SQLite]", opts, err)
	}

	// 2. Private question fails closed (returns nil, nil).
	bPriv := newTestQuestionBridge(&fakeQuestionOptionsDB{
		rev:    11,
		letter: json.RawMessage(`{"id":78,"private":true,"options":["SecretA","SecretB"]}`),
	})
	if opts, err := bPriv.GetQuestionOptions(ctx, "78"); err != nil || len(opts) != 0 {
		t.Fatalf("GetQuestionOptions(private) = (%v, %v), want (nil, nil)", opts, err)
	}

	// 3. Not found returns nil, nil cleanly.
	bMiss := newTestQuestionBridge(&fakeQuestionOptionsDB{err: pgx.ErrNoRows})
	if opts, err := bMiss.GetQuestionOptions(ctx, "999"); err != nil || len(opts) != 0 {
		t.Fatalf("GetQuestionOptions(no rows) = (%v, %v), want (nil, nil)", opts, err)
	}

	// 4. Invalid question IDs return nil, nil without querying DB.
	bErr := newTestQuestionBridge(&fakeQuestionOptionsDB{err: errors.New("db down")})
	for _, bad := range []string{"", "abc", "0", "-5"} {
		if opts, err := bErr.GetQuestionOptions(ctx, bad); err != nil || len(opts) != 0 {
			t.Fatalf("GetQuestionOptions(%q) = (%v, %v), want (nil, nil)", bad, opts, err)
		}
	}

	// 5. Real DB error is propagated.
	if _, err := bErr.GetQuestionOptions(ctx, "77"); err == nil || !strings.Contains(err.Error(), "db down") {
		t.Fatalf("GetQuestionOptions(db err) = %v, want db down", err)
	}
}
