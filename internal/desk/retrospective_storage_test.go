package desk

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
)

const (
	retroProject = "10000000-0000-0000-0000-000000000001"
	retroForeign = "10000000-0000-0000-0000-000000000002"
	retroRepo    = "20000000-0000-0000-0000-000000000001"
	retroSibling = "20000000-0000-0000-0000-000000000002"
	retroOutside = "20000000-0000-0000-0000-000000000003"
	retroTask    = "30000000-0000-0000-0000-000000000001"
)

func retrospectiveDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	requireDeskPostgres(t)
	_, pool := createSharedTestDB(t, testPGTemplateProj)
	ctx := t.Context()
	// The production project binding is installed after the database migrations.
	mustExec(t, ctx, pool, "CREATE TABLE IF NOT EXISTS desk_project (repo text PRIMARY KEY)")
	mustExec(t, ctx, pool, mustLoadMigrationSQL("014_alter_desk_project_ids.sql"))
	mustExec(t, ctx, pool, `INSERT INTO desk_project(repo, project_id, repository_id)
		VALUES ('retrospective-a', $1, $2), ('retrospective-b', $1, $3), ('retrospective-c', $4, $5)`,
		retroProject, retroRepo, retroSibling, retroForeign, retroOutside)
	return pool
}

func retrospectiveID(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(t.Context(), query, args...).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func seedRetrospectiveSubmission(t *testing.T, pool *pgxpool.Pool, sha string) (int64, int64, int64) {
	t.Helper()
	ctx := t.Context()
	mustExec(t, ctx, pool, "INSERT INTO task(id, kind, title, owner_id) VALUES ($1, 'work', 'Task', 'local')", retroTask)
	taskNumber := retrospectiveID(t, pool, "INSERT INTO item(task_id, repo) VALUES ($1, 'retrospective-a') RETURNING number", retroTask)
	mustExec(t, ctx, pool, "INSERT INTO criterion(task_id, code, revision, meaning) VALUES ($1, 'C1', 1, 'criterion')", retroTask)
	mustExec(t, ctx, pool, "INSERT INTO plan(task_id, rev, body_ref) VALUES ($1, 1, 'plan:1')", retroTask)
	mustExec(t, ctx, pool, `INSERT INTO plan_part(task_id, plan_rev, part, target_branches)
		VALUES ($1, 1, 'R1', '{"retrospective-a":"main"}')`, retroTask)
	mustExec(t, ctx, pool, "INSERT INTO part_criterion(task_id, plan_rev, part, code, revision) VALUES ($1, 1, 'R1', 'C1', 1)", retroTask)
	plan := retrospectiveID(t, pool, `INSERT INTO review_request(task_id, plan_rev, reviewer, requested_by, artifact_ref)
		VALUES ($1, 1, 'local', 'agent:test', 'plan:1') RETURNING id`, retroTask)
	mustExec(t, ctx, pool, "INSERT INTO decision(request_id, actor_id, verdict) VALUES ($1, 'local', 'approve')", plan)
	request := retrospectiveID(t, pool, `INSERT INTO review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
		VALUES ($1, 1, 'R1', 'local', 'agent:test', 'result:1', jsonb_build_object('retrospective-a', $2::text)) RETURNING id`,
		retroTask, sha)
	run := retrospectiveID(t, pool, `INSERT INTO work_run(task_id, plan_rev, part, root, branch, base_sha, ended_at, outcome, request_id)
		VALUES ($1, 1, 'R1', '/fixture', 'fixture', $2, now(), 'submitted', $3) RETURNING id`, retroTask, sha, request)
	return taskNumber, run, request
}

func seedRetrospectiveHistory(t *testing.T, pool *pgxpool.Pool, at time.Time, sha string) (int64, int64, map[string]int64) {
	t.Helper()
	ctx := t.Context()
	number, run, request := seedRetrospectiveSubmission(t, pool, sha)
	ids := make(map[string]int64)
	ids["worker_telemetry"] = retrospectiveID(t, pool, `INSERT INTO run_telemetry(run_id, part, created_at, ledger)
		VALUES ($1, 'R1', $2, '{"episode_retrospective":{"schema_version":1,"final_diff_files":["src/a.go"]}}') RETURNING id`, run, at)
	mustExec(t, ctx, pool, `INSERT INTO run_telemetry(task_id, part, created_at)
		SELECT 'VRN-' || $1::integer::text, 'R1', $2 FROM generate_series(1, 251)`, number, at.Add(-time.Hour))
	mustExec(t, ctx, pool, "INSERT INTO run_telemetry(run_id, actor_kind, created_at) VALUES ($1, 'chief', $2)", run, at)
	for _, check := range []struct{ source, key, kind string }{
		{"evaluate", "eval-1", "evaluate"}, {"stop_gate", "arch_check", "arch_check"},
	} {
		ids[check.kind] = retrospectiveID(t, pool, `INSERT INTO run_check_outcome
			(run_id, task_id, plan_rev, part, check_key, source, code_sha, passed, evidence_ref, output_excerpt, observed_at)
			VALUES ($1, $2, 1, 'R1', $3, $4, $5, false, 'evidence:check', 'private prose', $6) RETURNING id`,
			run, retroTask, check.key, check.source, sha, at)
	}
	mustExec(t, ctx, pool, `INSERT INTO desk_blobs(sha256, size_bytes, data) VALUES ($1, 13, 'private prose')`, strings.Repeat("b", 64))
	ids["evaluate_artifact"] = retrospectiveID(t, pool, `INSERT INTO review_artifacts
		(run_id, tree_sha, kind, provenance, caption, media_type, size_bytes, blob_sha256, created_at)
		VALUES ($1, $2, 'command_log', 'harness_captured', 'evaluate FAIL: private prose', 'text/plain', 13, $3, $4) RETURNING id`,
		run, sha, strings.Repeat("b", 64), at)
	ids["test_guard"] = retrospectiveID(t, pool, `INSERT INTO test_guard_outcome
		(task_id, plan_rev, part, run_id, code_sha, passed, findings_digest, findings, evidence_ref, observed_at)
		VALUES ($1, 1, 'R1', $2, $3, false, repeat('a',64),
			'[{"file":"src/a.go","message":"private prose"},{"file":"src/a.go"}]', 'evidence:guard', $4) RETURNING id`,
		retroTask, run, sha, at)
	event := retrospectiveID(t, pool, `INSERT INTO harness_event(project_key, run_id, kind)
		VALUES ('retrospective-a', $1, 'hook_block') RETURNING id`, run)
	ids["friction"] = retrospectiveID(t, pool, `INSERT INTO agent_friction_report
		(project_key, run_id, category, summary, corroboration_status, corroborating_event_ids, created_at)
		VALUES ('retrospective-a', $1, 'hook_false_positive', 'private prose', 'corroborated', jsonb_build_array($2::bigint), $3) RETURNING id`,
		run, event, at)
	mustExec(t, ctx, pool, `INSERT INTO agent_friction_report(project_key, run_id, category, summary, corroboration_status, created_at)
		VALUES ('retrospective-a', $1, 'slow_tests', 'uncorroborated', 'uncorroborated', $2),
		       ('retrospective-c', $1, 'slow_tests', 'foreign', 'corroborated', $2)`, run, at)
	mustExec(t, ctx, pool, `INSERT INTO decision(request_id, actor_id, verdict, reason, decided_at)
		VALUES ($1, 'local', 'return', 'private prose', $2)`, request, at)
	ids["operator_return"] = request
	ids["review_correction"] = retrospectiveID(t, pool, `INSERT INTO review_diff_comment
		(request_id, file_path, line_number, body, created_at)
		VALUES ($1, 'src/a.go', 12, 'private prose', $2) RETURNING id`, request, at)
	return run, request, ids
}

func TestRetrospectiveEvidenceScopesAndBounds(t *testing.T) {
	pool := retrospectiveDB(t)
	ctx := t.Context()
	at := time.Now().UTC().Truncate(time.Second)
	sha := strings.Repeat("a", 40)
	run, request, ids := seedRetrospectiveHistory(t, pool, at, sha)
	for _, repo := range []string{"retrospective-b", "retrospective-c"} {
		mustExec(t, ctx, pool, `WITH new_task AS (
			INSERT INTO task(id, kind, title, owner_id) VALUES (gen_random_uuid(), 'work', 'Other task', 'local') RETURNING id
		), new_item AS (
			INSERT INTO item(task_id, repo) SELECT id, $1 FROM new_task RETURNING task_id
		) INSERT INTO run_telemetry(task_id, created_at) SELECT task_id::text, $2 FROM new_item`, repo, at)
	}

	q := dbgen.New(pool)
	params := dbgen.RetrospectiveListEvidenceParams{ProjectID: retroProject, Since: at, Until: at.Add(time.Hour), RowLimit: 30}
	projectRows, err := q.RetrospectiveListEvidence(ctx, params)
	if err != nil || len(projectRows) != len(ids)+1 {
		t.Fatalf("project history = %+v, %v", projectRows, err)
	}
	if !slices.ContainsFunc(projectRows, func(row dbgen.RetrospectiveListEvidenceRow) bool {
		return row.RepositoryID == retroSibling
	}) || slices.ContainsFunc(projectRows, func(row dbgen.RetrospectiveListEvidenceRow) bool {
		return row.RepositoryID == retroOutside
	}) {
		t.Fatalf("project history must include the sibling repository only within the project: %+v", projectRows)
	}
	repository := retroRepo
	params.RepositoryID = &repository
	repoRows, err := q.RetrospectiveListEvidence(ctx, params)
	if err != nil || len(repoRows) != len(ids) {
		t.Fatalf("repository history = %+v, %v", repoRows, err)
	}
	for _, row := range repoRows {
		if row.ID != ids[row.Source] || row.TaskID != retroTask || row.RunID != run ||
			row.RequestID != request || !row.ObservedAt.Equal(at) || row.RepositoryID != retroRepo {
			t.Errorf("evidence correlation = %+v", row)
		}
		if row.Source == "evaluate_artifact" {
			if row.TreeSha != sha {
				t.Errorf("artifact tree = %q", row.TreeSha)
			}
		} else if row.CommitSha != sha {
			t.Errorf("%s commit = %q", row.Source, row.CommitSha)
		}
		if slices.Contains([]string{"worker_telemetry", "test_guard", "review_correction"}, row.Source) && string(row.Paths) != `["src/a.go"]` {
			t.Errorf("%s paths = %s", row.Source, row.Paths)
		}
		encoded, err := json.Marshal(row)
		if err != nil || strings.Contains(string(encoded), "private prose") {
			t.Errorf("evidence exposed authored text: %s, %v", encoded, err)
		}
	}
	repository = retroOutside
	if rows, err := q.RetrospectiveListEvidence(ctx, params); err != nil || len(rows) != 0 {
		t.Fatalf("mismatched project and repo = %+v, %v", rows, err)
	}
	repository = retroRepo
	params.Since, params.Until, params.RowLimit = at.Add(-time.Hour), at, 1000
	params.SourceFilter = "worker_telemetry"
	legacy, err := q.RetrospectiveListEvidence(ctx, params)
	if err != nil || len(legacy) != 250 {
		t.Fatalf("legacy history count = %d, %v", len(legacy), err)
	}
	if legacy[0].RunID != 0 || legacy[0].TaskID != retroTask || legacy[0].Outcome != "unknown" || string(legacy[0].Paths) != "[]" ||
		legacy[0].ID <= legacy[1].ID || !legacy[0].ObservedAt.Equal(params.Since) {
		t.Fatalf("legacy history = %+v, %+v", legacy[0], legacy[1])
	}
	params.RowLimit = 1
	if rows, err := q.RetrospectiveListEvidence(ctx, params); err != nil || len(rows) != 1 || rows[0].ID != legacy[0].ID {
		t.Fatalf("limited legacy history = %+v, %v", rows, err)
	}
}

func TestRetrospectiveCandidateConcurrentUpsert(t *testing.T) {
	pool := retrospectiveDB(t)
	ctx := t.Context()
	q := dbgen.New(pool)
	at := time.Now().UTC().Truncate(time.Second)
	candidate := dbgen.RetrospectiveUpsertCandidateParams{
		ProjectID: retroProject, RepositoryID: retroRepo, CandidateKey: "candidate-a",
		EvidenceDigest: "evidence-a", Score: 10, ObservedAt: at,
		Title: "Candidate", BodyMarkdown: "Derived facts", CommitSha: strings.Repeat("a", 40),
		Facts: json.RawMessage(`{}`), Refs: json.RawMessage(`[]`), Paths: json.RawMessage(`["src/a.go"]`),
	}
	const writers = 12
	results := make(chan dbgen.RetrospectiveUpsertCandidateRow, writers)
	errs := make(chan error, writers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			row, err := q.RetrospectiveUpsertCandidate(ctx, candidate)
			results <- row
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var id int64
	for row := range results {
		if id == 0 {
			id = row.ID
		}
		if row.ID != id || !row.ObservedAt.Equal(at) {
			t.Fatalf("concurrent candidate = %+v, identity %d and observation %s expected", row, id, at)
		}
	}
	candidate.ObservedAt = at.Add(time.Hour)
	same, err := q.RetrospectiveUpsertCandidate(ctx, candidate)
	if err != nil || same.ID != id || !same.ObservedAt.Equal(at) {
		t.Fatalf("unchanged candidate = %+v, %v", same, err)
	}
	one := retrospectiveID(t, pool, "SELECT count(*) FROM coordinator_journal WHERE retrospective_key = $1", candidate.CandidateKey)
	if one != 1 {
		t.Fatalf("journal candidate count = %d", one)
	}
	candidate.EvidenceDigest = "evidence-b"
	changed, err := q.RetrospectiveUpsertCandidate(ctx, candidate)
	if err != nil || changed.ID != id || !changed.ObservedAt.Equal(candidate.ObservedAt) {
		t.Fatalf("updated candidate = %+v, %v", changed, err)
	}
	verifyRetrospectiveRanking(t, pool, candidate, id)
}

func verifyRetrospectiveRanking(t *testing.T, pool *pgxpool.Pool, candidate dbgen.RetrospectiveUpsertCandidateParams, id int64) {
	t.Helper()
	ctx := t.Context()
	q := dbgen.New(pool)
	at := candidate.ObservedAt
	for _, other := range []struct {
		key, repo string
		score     int32
		at        time.Time
	}{
		{"lower", retroRepo, 9, at.Add(time.Minute)},
		{"tie", retroRepo, 10, at},
		{"stale", retroRepo, 99, at.Add(-time.Hour)},
		{candidate.CandidateKey, retroSibling, 99, at},
	} {
		input := candidate
		input.CandidateKey, input.RepositoryID, input.Score, input.ObservedAt = other.key, other.repo, other.score, other.at
		row, err := q.RetrospectiveUpsertCandidate(ctx, input)
		if err != nil || row.ID == id {
			t.Fatalf("distinct candidate %s in %s = %+v, %v", input.CandidateKey, input.RepositoryID, row, err)
		}
	}
	foreign := candidate
	foreign.RepositoryID = retroOutside
	if _, err := q.RetrospectiveUpsertCandidate(ctx, foreign); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("mismatched candidate scope: %v", err)
	}
	mustExec(t, ctx, pool, `INSERT INTO coordinator_journal(kind, title, body_markdown, facts_json)
		VALUES ('chronicle_note', 'Manual note', 'Human text', '{"candidate_key":"candidate-a","score":999}')`)
	rows, err := q.RetrospectiveListRankedCandidates(ctx, dbgen.RetrospectiveListRankedCandidatesParams{
		ProjectID: retroProject, RepositoryID: retroRepo, Since: at, Until: at.Add(time.Hour), RowLimit: 2,
	})
	if err != nil || len(rows) != 2 || rows[0].ID != id || rows[0].CandidateKey != candidate.CandidateKey ||
		rows[0].SourceInputsDigest != candidate.EvidenceDigest || rows[1].CandidateKey != "tie" {
		t.Fatalf("ranked candidates = %+v, %v", rows, err)
	}
}
