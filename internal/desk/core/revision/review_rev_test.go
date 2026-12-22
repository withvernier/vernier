package revision

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
)

type stubReviewRow struct {
	dbgen.DBTX
	owner string
	err   error
}

func (r stubReviewRow) QueryRow(context.Context, string, ...any) pgx.Row { return r }

func (r stubReviewRow) Scan(args ...any) error {
	if r.err != nil {
		return r.err
	}
	*args[0].(*string) = r.owner
	return nil
}

func TestCheckSingleReviewRev(t *testing.T) {
	dbErr := errors.New("temporary read error")
	cases := []struct {
		name      string
		task      string
		owner     string
		updated   int64
		readErr   error
		wantErr   error
		wantStale bool
	}{
		{
			name:    "approve ok",
			task:    "task-a",
			owner:   "task-a",
			updated: 4,
		},
		{
			name:      "task updated after snapshot rev",
			task:      "",
			owner:     "task-a",
			updated:   6,
			wantErr:   stale,
			wantStale: true,
		},
		{
			name:      "caller task mismatch",
			task:      "task-b",
			owner:     "task-a",
			updated:   4,
			wantErr:   stale,
			wantStale: true,
		},
		{
			name:      "missing inbox row",
			task:      "task-a",
			updated:   4,
			readErr:   pgx.ErrNoRows,
			wantErr:   stale,
			wantStale: true,
		},
		{
			name:    "read error distinct from stale",
			task:    "task-a",
			updated: 4,
			readErr: dbErr,
			wantErr: dbErr,
		},
		{
			name:      "other owner",
			task:      "task-a",
			owner:     "task-b",
			updated:   4,
			wantErr:   stale,
			wantStale: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := dbgen.New(stubReviewRow{owner: tc.owner, err: tc.readErr})
			c := Command{Action: "approve", Task: tc.task, ID: 1, Rev: 5}
			err := checkSingleReviewRev(t.Context(), q, c, []string{"task-a"}, tc.updated, 7)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got %v, want %v", err, tc.wantErr)
			}
			if !tc.wantStale && errors.Is(err, stale) {
				t.Fatalf("got stale error %v, want non-stale %v", err, tc.wantErr)
			}
		})
	}
}
