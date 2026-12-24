package integrations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/projection"
	"vernier/internal/gitcheck"
)

func TestMCPActionability(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, db := suite.Database(t, desktest.Project)
	var version int
	mcpActionabilityScan(t, db, "SELECT current_setting('server_version_num')::integer / 10000", nil, &version)
	if version != 17 {
		t.Fatalf("PostgreSQL major version = %d, want 17", version)
	}
	task, key := seedMCPActionability(t, db)
	handler := (MCP[struct{}]{
		Repo: func() (gitcheck.Repository, bool) { return gitcheck.Repository{}, false },
		ListTasks: func(ctx context.Context, filter string) ([]MCPTaskSummary, error) {
			return ListMCPTasks(ctx, db, filter)
		},
	}).Handler()
	before := mcpActionabilityRevision(t, db)
	worker := deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:worker", ActorID: "worker"}
	reviewer := deskkit.Principal{Role: deskkit.RoleOperator, ID: "pat:reviewer", ActorID: "reviewer", ProjectRole: deskkit.ProjectRoleMaintainer}

	t.Run("viewer and current step", func(t *testing.T) {
		for _, tc := range []struct {
			principal deskkit.Principal
			filter    string
			part      string
			action    projection.ActionabilityAction
		}{
			{worker, strings.ToLower(key), "R1", projection.ActionSubmit},
			{reviewer, task, "R2", projection.ActionReviewResult},
		} {
			pack := callMCPActionability(t, handler, tc.principal, mcpGetContextPackInput{Task: tc.filter})
			step := assertMCPActionabilityTask(t, pack, task)
			if step.PrimaryPart != tc.part || step.Group != projection.GroupMine || step.PrimaryAction != tc.action ||
				len(step.SecondaryParts) != 1 || step.SecondaryParts[0].Group != projection.GroupOther {
				t.Fatalf("unexpected step for %s: %+v", tc.principal.ID, step)
			}
			page, err := projection.LoadTaskActionability(t.Context(), db, projection.ActionabilityListOptions{
				Viewer: tc.principal.ActorID, Limit: 100,
			})
			if err != nil {
				t.Fatal(err)
			}
			idx := slices.IndexFunc(page.Tasks, func(step projection.TaskActionability) bool { return step.TaskID == task })
			if idx < 0 || !reflect.DeepEqual(step, page.Tasks[idx]) {
				t.Fatalf("MCP step %+v differs from shared projection for task %s", step, task)
			}
		}
	})
	t.Run("read boundaries", func(t *testing.T) {
		viewer := reviewer
		viewer.ProjectRole = deskkit.ProjectRoleViewer
		humanAgent := deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:reviewer", ActorID: "reviewer"}
		for _, principal := range []deskkit.Principal{viewer, humanAgent, {Role: deskkit.RoleAgent, ID: "agent:mcp"}} {
			pack := callMCPActionability(t, handler, principal, mcpGetContextPackInput{Task: task})
			step := assertMCPActionabilityTask(t, pack, task)
			if step.Group != projection.GroupOther || len(step.AvailableActions) != 0 ||
				step.SecondaryParts[0].Group != projection.GroupOther || len(step.SecondaryParts[0].AvailableActions) != 0 {
				t.Fatalf("read-only view for %+v included assigned actions: %+v", principal, step)
			}
		}
		for _, principal := range []deskkit.Principal{{Role: deskkit.RoleUnknown}, {Role: deskkit.RoleConnector}} {
			pack := callMCPActionability(t, handler, principal, mcpGetContextPackInput{Task: task})
			assertEmptyMCPActionability(t, pack)
		}
		request := mcpActionabilityRequest(t, mcpGetContextPackInput{Task: task})
		w := mcpTestExternalRequest(t, handler, mcpTestExternalPolicy(), request)
		if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), task) {
			t.Fatalf("external context-pack response: HTTP %d %s", w.Code, w.Body)
		}
	})
	t.Run("filters", func(t *testing.T) {
		for _, in := range []mcpGetContextPackInput{{Task: "VRN-99999"}, {Query: "unique project query"}} {
			assertEmptyMCPActionability(t, callMCPActionability(t, handler, worker, in))
		}
		pack := callMCPActionability(t, handler, worker, mcpGetContextPackInput{Task: task, Query: "unique project query"})
		assertMCPActionabilityTask(t, pack, task)
	})
	if after := mcpActionabilityRevision(t, db); after != before {
		t.Fatalf("MCP read changed Desk revision from %d to %d", before, after)
	}
}

func seedMCPActionability(t *testing.T, db *pgxpool.Pool) (string, string) {
	t.Helper()
	ctx := t.Context()
	desktest.MustExec(t, ctx, db, "INSERT INTO actor (id, kind) VALUES ('reviewer', 'human'), ('worker', 'agent')")
	var task string
	var number int
	mcpActionabilityScan(t, db, `
		WITH inserted AS (
		    INSERT INTO task (id, kind, title, owner_id)
		    VALUES (gen_random_uuid(), 'work', 'Projected task', 'local') RETURNING id
		)
		INSERT INTO item (task_id) SELECT id FROM inserted RETURNING task_id::text, number
	`, nil, &task, &number)
	desktest.MustExec(t, ctx, db, "INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, 1, 'plan')", task)
	desktest.MustExec(t, ctx, db, `
		INSERT INTO plan_part (task_id, plan_rev, part) VALUES ($1, 1, 'R1'), ($1, 1, 'R2')
	`, task)
	desktest.MustExec(t, ctx, db, `
		INSERT INTO criterion (task_id, code, revision, meaning)
		VALUES ($1, 'R1', 1, 'First'), ($1, 'R2', 1, 'Second')
	`, task)
	desktest.MustExec(t, ctx, db, `
		INSERT INTO part_criterion (task_id, plan_rev, part, code, revision)
		VALUES ($1, 1, 'R1', 'R1', 1), ($1, 1, 'R2', 'R2', 1)
	`, task)
	var request int64
	mcpActionabilityScan(t, db, `
		    INSERT INTO review_request (task_id, plan_rev, reviewer, requested_by, artifact_ref)
		    VALUES ($1, 1, 'reviewer', 'local', 'plan') RETURNING id
	`, []any{task}, &request)
	desktest.MustExec(t, ctx, db, `
		INSERT INTO decision (request_id, actor_id, verdict) VALUES ($1, 'reviewer', 'approve')
	`, request)
	desktest.MustExec(t, ctx, db, `
		INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref)
		VALUES ($1, 1, 'R2', 'reviewer', 'worker', 'result')
	`, task)
	desktest.MustExec(t, ctx, db, `
		INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, holder)
		VALUES ($1, 1, 'R1', 'root', 'branch', 'base', 'worker')
	`, task)
	// Force the requested task beyond the first default page.
	desktest.MustExec(t, ctx, db, `
		WITH inserted AS (
		    INSERT INTO task (id, kind, title, owner_id)
		    SELECT gen_random_uuid(), 'work', 'Other task', 'local' FROM generate_series(1, 55)
		    RETURNING id
		)
		INSERT INTO item (task_id, updated_rev) SELECT id, 1 FROM inserted
	`)
	return task, fmt.Sprintf("VRN-%d", number)
}

func mcpActionabilityScan(t *testing.T, db *pgxpool.Pool, query string, args []any, dest ...any) {
	t.Helper()
	if err := db.QueryRow(t.Context(), query, args...).Scan(dest...); err != nil {
		t.Fatal(err)
	}
}

func mcpActionabilityRevision(t *testing.T, db *pgxpool.Pool) int64 {
	t.Helper()
	var rev int64
	mcpActionabilityScan(t, db, "SELECT rev FROM desk_meta", nil, &rev)
	return rev
}

func mcpActionabilityRequest(t *testing.T, in mcpGetContextPackInput) string {
	t.Helper()
	args, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"sdd_get_context_pack","arguments":%s}}`, args)
}

func callMCPActionability(t *testing.T, h http.Handler, principal deskkit.Principal, in mcpGetContextPackInput) mcpGetContextPackOutput {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(mcpActionabilityRequest(t, in)))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req.WithContext(deskkit.WithPrincipal(t.Context(), principal)))
	res := mcpTestDecodeResult[struct {
		Pack    mcpGetContextPackOutput `json:"structuredContent"`
		IsError bool                    `json:"isError"`
	}](t, w)
	if res.IsError || res.Pack.Tasks == nil || res.Pack.Actionability == nil {
		t.Fatalf("invalid context pack: %s", w.Body)
	}
	return res.Pack
}

func assertMCPActionabilityTask(t *testing.T, pack mcpGetContextPackOutput, task string) projection.TaskActionability {
	t.Helper()
	if len(pack.Tasks) != 1 || len(pack.Actionability) != 1 || pack.Tasks[0].ID != task || pack.Actionability[0].TaskID != task {
		t.Fatalf("expected one task %s with actionability, got tasks %+v, steps %+v", task, pack.Tasks, pack.Actionability)
	}
	return pack.Actionability[0]
}

func assertEmptyMCPActionability(t *testing.T, pack mcpGetContextPackOutput) {
	t.Helper()
	if len(pack.Tasks) != 0 || len(pack.Actionability) != 0 {
		t.Fatalf("expected empty view, got tasks %+v, steps %+v", pack.Tasks, pack.Actionability)
	}
}
