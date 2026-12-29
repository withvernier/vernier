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
	revErr error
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
		switch {
		case strings.Contains(query, "GetDeskRev"):
			if f.revErr != nil {
				return f.revErr
			}
			*(dest[0].(*int64)) = f.rev
			return nil
		case strings.Contains(query, "MailGetLetterDetailJSON"):
			if f.err != nil {
				return f.err
			}
			*(dest[0].(*int64)) = f.rev
			*(dest[1].(*json.RawMessage)) = f.letter
			return nil
		default:
			return errors.New("unexpected query")
		}
	}}
}

func newTestQuestionBridge(db *fakeQuestionOptionsDB) *ChatDeskBridge {
	return NewChatDeskBridge(ChatDeskDeps{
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

func TestTelegramDeskBridgeAnswerQuestion(t *testing.T) {
	ctx := context.Background()

	// 1. Happy path trims inputs, passes current rev, and returns confirmation.
	var gotTaskKey, gotAnswer string
	var gotLetterID, gotRev int64
	b := NewChatDeskBridge(ChatDeskDeps{
		Queries: func() (*dbgen.Queries, error) { return dbgen.New(&fakeQuestionOptionsDB{rev: 42}), nil },
		ApplyAnswer: func(_ context.Context, taskKey string, letterID int64, answer string, rev int64) error {
			gotTaskKey, gotLetterID, gotAnswer, gotRev = taskKey, letterID, answer, rev
			return nil
		},
	})
	reply, err := b.AnswerQuestion(ctx, " VRN-1407 ", " 77 ", " PostgreSQL ")
	if err != nil {
		t.Fatalf("AnswerQuestion(happy) err = %v", err)
	}
	if reply != "Ответ на вопрос #77 записан." {
		t.Fatalf("AnswerQuestion(happy) reply = %q, want confirmation", reply)
	}
	if gotTaskKey != "VRN-1407" || gotLetterID != 77 || gotAnswer != "PostgreSQL" || gotRev != 42 {
		t.Fatalf("ApplyAnswer args = (%q, %d, %q, %d), want (VRN-1407, 77, PostgreSQL, 42)", gotTaskKey, gotLetterID, gotAnswer, gotRev)
	}

	// 2. pgx.ErrNoRows and already-resolved errors map to human-readable fail-closed Russian error.
	resolvedCases := []struct {
		name string
		err  error
	}{
		{name: "pgx_no_rows", err: pgx.ErrNoRows},
		{name: "wrapped_pgx_no_rows", err: errors.Join(errors.New("answer question"), pgx.ErrNoRows)},
		{name: "string_no_rows", err: errors.New("query failed: no rows in result set")},
		{name: "not_current", err: errors.New("letter is not current or not assigned")},
	}
	for _, tc := range resolvedCases {
		t.Run(tc.name, func(t *testing.T) {
			bridge := NewChatDeskBridge(ChatDeskDeps{
				Queries: func() (*dbgen.Queries, error) { return dbgen.New(&fakeQuestionOptionsDB{rev: 43}), nil },
				ApplyAnswer: func(context.Context, string, int64, string, int64) error {
					return tc.err
				},
			})
			msg, err := bridge.AnswerQuestion(ctx, "VRN-1407", "77", "PostgreSQL")
			if err == nil {
				t.Fatalf("AnswerQuestion(%s) succeeded with %q, want fail-closed error", tc.name, msg)
			}
			if msg != "" {
				t.Fatalf("AnswerQuestion(%s) reply = %q on error, want empty", tc.name, msg)
			}
			if errors.Is(err, pgx.ErrNoRows) || strings.Contains(strings.ToLower(err.Error()), "no rows in result set") {
				t.Fatalf("AnswerQuestion(%s) leaked raw pgx error: %v", tc.name, err)
			}
			if !strings.Contains(err.Error(), "#77") || !strings.Contains(err.Error(), "/pending") {
				t.Fatalf("AnswerQuestion(%s) err = %q, want readable Russian message with #77 and /pending", tc.name, err.Error())
			}
		})
	}

	// 3. Unexpected errors propagate as-is with empty reply.
	bErr := NewChatDeskBridge(ChatDeskDeps{
		Queries: func() (*dbgen.Queries, error) { return dbgen.New(&fakeQuestionOptionsDB{rev: 44}), nil },
		ApplyAnswer: func(context.Context, string, int64, string, int64) error {
			return errors.New("db write timeout")
		},
	})
	if msg, err := bErr.AnswerQuestion(ctx, "VRN-1407", "77", "PostgreSQL"); err == nil || msg != "" || !strings.Contains(err.Error(), "db write timeout") {
		t.Fatalf("AnswerQuestion(unexpected err) = (%q, %v), want empty reply + db write timeout", msg, err)
	}

	// 4. Invalid question IDs fail closed without calling ApplyAnswer.
	called := false
	bBadID := NewChatDeskBridge(ChatDeskDeps{
		Queries: func() (*dbgen.Queries, error) { return dbgen.New(&fakeQuestionOptionsDB{rev: 45}), nil },
		ApplyAnswer: func(context.Context, string, int64, string, int64) error {
			called = true
			return nil
		},
	})
	for _, bad := range []string{"", "abc", "0", "-5"} {
		if msg, err := bBadID.AnswerQuestion(ctx, "VRN-1407", bad, "text"); err == nil || msg != "" {
			t.Fatalf("AnswerQuestion(%q) = (%q, %v), want error", bad, msg, err)
		}
	}
	if called {
		t.Fatal("ApplyAnswer must not be called for invalid question IDs")
	}

	// 5. Missing callback and GetDeskRev failure fail closed.
	bNilCB := NewChatDeskBridge(ChatDeskDeps{
		Queries: func() (*dbgen.Queries, error) { return dbgen.New(&fakeQuestionOptionsDB{rev: 46}), nil },
	})
	if _, err := bNilCB.AnswerQuestion(ctx, "VRN-1407", "77", "text"); err == nil {
		t.Fatal("AnswerQuestion with nil ApplyAnswer must fail")
	}
	bRevErr := NewChatDeskBridge(ChatDeskDeps{
		Queries: func() (*dbgen.Queries, error) {
			return dbgen.New(&fakeQuestionOptionsDB{revErr: errors.New("rev unavailable")}), nil
		},
		ApplyAnswer: func(context.Context, string, int64, string, int64) error {
			t.Fatal("ApplyAnswer must not run when GetDeskRev fails")
			return nil
		},
	})
	if _, err := bRevErr.AnswerQuestion(ctx, "VRN-1407", "77", "text"); err == nil || !strings.Contains(err.Error(), "rev unavailable") {
		t.Fatalf("AnswerQuestion(rev err) = %v, want rev unavailable", err)
	}
}
