package observability_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/observability"
)

const (
	testPublicQuestionTitle  = "Public architecture question"
	testPrivateQuestionTitle = "Private maintainer escalation"
)

func seedDaySummaryPrivateFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()

	const taskID = "11111111-1111-4111-8111-111111111111"
	pubSHA := strings.Repeat("a", 64)
	privSHA := strings.Repeat("b", 64)

	desktest.MustExec(t, ctx, pool,
		`INSERT INTO task (id, kind, title, owner_id) VALUES ($1, 'work', 'Day summary privacy fixture', 'local')`,
		taskID,
	)
	desktest.MustExec(t, ctx, pool, `INSERT INTO item (task_id) VALUES ($1)`, taskID)

	insertQuestion := func(extID, title string, isPrivate bool) {
		var msgID int64
		err := pool.QueryRow(ctx,
			`INSERT INTO message (account, thread_key, external_id) VALUES ('desk', $1, $1) RETURNING id`,
			extID,
		).Scan(&msgID)
		if err != nil {
			t.Fatalf("insert message %s: %v", extID, err)
		}
		desktest.MustExec(t, ctx, pool,
			`INSERT INTO letter (id, sender, title, body, private, status) VALUES ($1, 'agent', $2, 'body', $3, 'pending')`,
			msgID, title, isPrivate,
		)
		desktest.MustExec(t, ctx, pool, `INSERT INTO message_task (message_id, task_id) VALUES ($1, $2)`, msgID, taskID)
		desktest.MustExec(t, ctx, pool,
			`INSERT INTO question (letter_id, plan_rev, options) VALUES ($1, 1, ARRAY['A', 'B'])`,
			msgID,
		)
	}
	insertQuestion("q-public", testPublicQuestionTitle, false)
	insertQuestion("q-private", testPrivateQuestionTitle, true)

	desktest.MustExec(t, ctx, pool,
		`INSERT INTO desk_blobs (sha256, media_type, size_bytes, data) VALUES ($1, 'text/plain', 3, 'pub'), ($2, 'text/plain', 4, 'priv')`,
		pubSHA, privSHA,
	)
	desktest.MustExec(t, ctx, pool,
		`INSERT INTO context_zones (zone, entity_type, entity_key, title, body, blob_sha256) VALUES
		('confirmed', 'spec', 'pub-spec', 'Public spec', 'public', $1),
		('private', 'mail', 'priv-note', 'Private note', 'secret', $2),
		('derived', 'summary', 'derived-1', 'Derived cache', 'derived', NULL)`,
		pubSHA, privSHA,
	)
}

func TestDaySummaryPrivateIsolationByProjectRole(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, pool := suite.Database(t, desktest.Project)

	ctx := t.Context()
	seedDaySummaryPrivateFixture(t, ctx, pool)
	metrics := &observability.Metrics{DB: pool}

	cases := []struct {
		name        string
		principal   deskkit.Principal
		wantPrivate bool
	}{
		{
			name:        "remote_viewer_denied",
			principal:   deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "user-viewer", ProjectRole: deskkit.ProjectRoleViewer},
			wantPrivate: false,
		},
		{
			name:        "remote_member_denied",
			principal:   deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "user-member", ProjectRole: deskkit.ProjectRoleMember},
			wantPrivate: false,
		},
		{
			name:        "remote_unmapped_operator_denied",
			principal:   deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "user-unmapped"},
			wantPrivate: false,
		},
		{
			name:        "agent_denied",
			principal:   deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:local"},
			wantPrivate: false,
		},
		{
			name:        "connector_denied",
			principal:   deskkit.Principal{Role: deskkit.RoleConnector, ID: "connector:ci"},
			wantPrivate: false,
		},
		{
			name:        "unknown_denied",
			principal:   deskkit.Principal{Role: deskkit.RoleUnknown},
			wantPrivate: false,
		},
		{
			name:        "remote_maintainer_allowed",
			principal:   deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "user-maintainer", ProjectRole: deskkit.ProjectRoleMaintainer},
			wantPrivate: true,
		},
		{
			name:        "remote_admin_allowed",
			principal:   deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "user-admin", ProjectRole: deskkit.ProjectRoleAdmin},
			wantPrivate: true,
		},
		{
			name:        "local_operator_allowed",
			principal:   deskkit.Principal{Role: deskkit.RoleOperator},
			wantPrivate: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := metrics.DaySummary(deskkit.WithPrincipal(ctx, tc.principal))
			if err != nil {
				t.Fatalf("DaySummary(%s): %v", tc.name, err)
			}

			var sawPublic, sawPrivate bool
			for _, item := range resp.Priorities {
				if item.Kind != "question" {
					continue
				}
				switch item.Title {
				case testPublicQuestionTitle:
					sawPublic = true
				case testPrivateQuestionTitle:
					sawPrivate = true
				}
			}
			if !sawPublic {
				t.Fatalf("public question missing from priorities: %+v", resp.Priorities)
			}
			if sawPrivate != tc.wantPrivate {
				t.Fatalf("private question visible = %v, want %v (priorities=%+v)", sawPrivate, tc.wantPrivate, resp.Priorities)
			}

			wantPrivateZone, wantTotalBlobs := 0, 1
			if tc.wantPrivate {
				wantPrivateZone, wantTotalBlobs = 1, 2
			}
			if resp.Zones.Confirmed != 1 || resp.Zones.Derived != 1 ||
				resp.Zones.Private != wantPrivateZone || resp.Zones.TotalBlobs != wantTotalBlobs {
				t.Fatalf("zones = %+v, want confirmed=1 derived=1 private=%d total_blobs=%d",
					resp.Zones, wantPrivateZone, wantTotalBlobs)
			}
		})
	}
}
