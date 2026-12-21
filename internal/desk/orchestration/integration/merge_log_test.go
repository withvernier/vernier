package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/merge"
	"vernier/internal/gitcheck"
)

type harnessMergeLogRow struct {
	SourceSHA string
	MergeKind string
	TaskID    *string
	RequestID *int64
}

func seedMergeLogTaskAndRequest(t *testing.T, pool *pgxpool.Pool, idx int) (string, int64) {
	t.Helper()
	ctx := t.Context()
	taskID := fmt.Sprintf("11111111-1111-4111-8111-%012d", idx)
	bodyRef := fmt.Sprintf("plan://merge-log-%d", idx)
	if _, err := pool.Exec(ctx,
		`INSERT INTO task (id, kind, title, owner_id) VALUES ($1::uuid, 'work', $2, 'operator')`,
		taskID, fmt.Sprintf("Merge log seed %d", idx),
	); err != nil {
		t.Fatalf("insert task %d: %v", idx, err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1::uuid, 'R1', 1, 'Seed criterion')`,
		taskID,
	); err != nil {
		t.Fatalf("insert criterion %d: %v", idx, err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO plan (task_id, rev, body_ref) VALUES ($1::uuid, 1, $2)`,
		taskID, bodyRef,
	); err != nil {
		t.Fatalf("insert plan %d: %v", idx, err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO plan_part (task_id, plan_rev, part) VALUES ($1::uuid, 1, 'R1')`,
		taskID,
	); err != nil {
		t.Fatalf("insert plan_part %d: %v", idx, err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO part_criterion (task_id, plan_rev, part, code, revision) VALUES ($1::uuid, 1, 'R1', 'R1', 1)`,
		taskID,
	); err != nil {
		t.Fatalf("insert part_criterion %d: %v", idx, err)
	}
	var reqID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO review_request (task_id, plan_rev, reviewer, requested_by, artifact_ref, requested_at)
		 VALUES ($1::uuid, 1, 'operator', 'agent', $2, $3) RETURNING id`,
		taskID, bodyRef, time.Now().UTC(),
	).Scan(&reqID); err != nil {
		t.Fatalf("insert review_request %d: %v", idx, err)
	}
	return taskID, reqID
}

func readHarnessMergeLogRow(t *testing.T, pool *pgxpool.Pool, repoKey, branch, appliedSHA string) harnessMergeLogRow {
	t.Helper()
	var row harnessMergeLogRow
	err := pool.QueryRow(t.Context(), `
		SELECT source_sha, merge_kind, task_id::text, request_id
		FROM harness_merge_log
		WHERE repo = $1 AND branch = $2 AND applied_sha = $3
	`, repoKey, branch, appliedSHA).Scan(&row.SourceSHA, &row.MergeKind, &row.TaskID, &row.RequestID)
	if err != nil {
		t.Fatalf("query harness_merge_log(%s, %s, %s): %v", repoKey, branch, appliedSHA, err)
	}
	return row
}

func initMergeLogGitRepo(t *testing.T) (gitcheck.Repository, func(string, string) string) {
	t.Helper()
	dir := t.TempDir()
	desktest.RunGit(t, dir, "init", "--template=", "-b", "main")
	commitFile := func(rel, body string) string {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		desktest.RunGit(t, dir, "add", rel)
		desktest.RunGit(t, dir, "commit", "-m", "commit "+rel)
		return desktest.RunGit(t, dir, "rev-parse", "HEAD")
	}
	commitFile("README.md", "base\n")
	return gitcheck.Repository{Key: "repo-log", Path: dir, Branch: "main"}, commitFile
}

func verifyMergeLogUpsertBackfill(t *testing.T, pool *pgxpool.Pool, task1 string, req1 int64, task2 string, req2 int64) {
	t.Helper()
	q := dbgen.New(pool)
	appliedFull := strings.Repeat("a", 40)
	src1 := strings.Repeat("1", 40)
	src2 := strings.Repeat("2", 40)

	if err := q.MergeInsertHarnessLog(t.Context(), dbgen.MergeInsertHarnessLogParams{
		Repo:       "repo-upsert",
		Branch:     "main",
		AppliedSha: appliedFull,
		SourceSha:  "",
		MergeKind:  "three_way",
	}); err != nil {
		t.Fatalf("initial insert: %v", err)
	}
	initial := readHarnessMergeLogRow(t, pool, "repo-upsert", "main", appliedFull)
	if initial.SourceSHA != "" || initial.TaskID != nil || initial.RequestID != nil {
		t.Fatalf("expected empty initial row, got %+v", initial)
	}

	if err := q.MergeInsertHarnessLog(t.Context(), dbgen.MergeInsertHarnessLogParams{
		Repo:       "repo-upsert",
		Branch:     "main",
		AppliedSha: appliedFull,
		SourceSha:  src1,
		MergeKind:  "three_way",
		TaskID:     &task1,
		RequestID:  &req1,
	}); err != nil {
		t.Fatalf("backfill insert: %v", err)
	}
	filled := readHarnessMergeLogRow(t, pool, "repo-upsert", "main", appliedFull)
	if filled.SourceSHA != src1 || filled.TaskID == nil || *filled.TaskID != task1 || filled.RequestID == nil || *filled.RequestID != req1 {
		t.Fatalf("expected backfilled row (%s, %s, %d), got %+v", src1, task1, req1, filled)
	}

	if err := q.MergeInsertHarnessLog(t.Context(), dbgen.MergeInsertHarnessLogParams{
		Repo:       "repo-upsert",
		Branch:     "main",
		AppliedSha: appliedFull,
		SourceSha:  src2,
		MergeKind:  "three_way",
		TaskID:     &task2,
		RequestID:  &req2,
	}); err != nil {
		t.Fatalf("second conflict insert: %v", err)
	}
	preserved := readHarnessMergeLogRow(t, pool, "repo-upsert", "main", appliedFull)
	if preserved.SourceSHA != src1 || preserved.TaskID == nil || *preserved.TaskID != task1 || preserved.RequestID == nil || *preserved.RequestID != req1 {
		t.Fatalf("existing non-empty fields were overwritten: got %+v", preserved)
	}

	appliedPartial := strings.Repeat("b", 40)
	if err := q.MergeInsertHarnessLog(t.Context(), dbgen.MergeInsertHarnessLogParams{
		Repo:       "repo-upsert",
		Branch:     "main",
		AppliedSha: appliedPartial,
		SourceSha:  src1,
		MergeKind:  "ff",
	}); err != nil {
		t.Fatalf("partial initial insert: %v", err)
	}
	if err := q.MergeInsertHarnessLog(t.Context(), dbgen.MergeInsertHarnessLogParams{
		Repo:       "repo-upsert",
		Branch:     "main",
		AppliedSha: appliedPartial,
		SourceSha:  src2,
		MergeKind:  "ff",
		TaskID:     &task2,
		RequestID:  &req2,
	}); err != nil {
		t.Fatalf("partial backfill insert: %v", err)
	}
	partial := readHarnessMergeLogRow(t, pool, "repo-upsert", "main", appliedPartial)
	if partial.SourceSHA != src1 || partial.TaskID == nil || *partial.TaskID != task2 || partial.RequestID == nil || *partial.RequestID != req2 {
		t.Fatalf("partial backfill mismatch: got %+v", partial)
	}
}

func verifyRecordReviewedMergeCanceledCtx(t *testing.T, pool *pgxpool.Pool, task1 string, req1 int64) {
	t.Helper()
	repo, commitFile := initMergeLogGitRepo(t)
	headSHA := commitFile("single.txt", "done\n")
	sourceSHA := strings.Repeat("3", 40)

	svc := &Service{DB: pool}
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()

	svc.recordReviewedMerge(
		canceledCtx,
		repo,
		gitcheck.Integration{SHA: sourceSHA},
		gitcheck.MergeModeThreeWay,
		task1,
		[]int64{req1},
	)

	row := readHarnessMergeLogRow(t, pool, repo.Key, repo.Branch, headSHA)
	if row.SourceSHA != sourceSHA || row.MergeKind != "three_way" ||
		row.TaskID == nil || *row.TaskID != task1 ||
		row.RequestID == nil || *row.RequestID != req1 {
		t.Fatalf("recordReviewedMerge with canceled ctx wrote %+v, want source=%s task=%s req=%d", row, sourceSHA, task1, req1)
	}
}

func verifyRecordReviewedBatchMergeCanceledCtx(t *testing.T, pool *pgxpool.Pool, task1 string, req1 int64, task2 string, req2 int64) {
	t.Helper()
	q := dbgen.New(pool)
	repo := gitcheck.Repository{Key: "repo-batch-log", Branch: "main"}
	commit1 := strings.Repeat("c", 40)
	commit2 := strings.Repeat("d", 40)
	commitExtra := strings.Repeat("e", 40)
	appliedHead := strings.Repeat("f", 40)
	src1 := strings.Repeat("4", 40)
	sync1 := strings.Repeat("5", 40)
	src2 := strings.Repeat("6", 40)

	if err := q.MergeInsertHarnessLog(t.Context(), dbgen.MergeInsertHarnessLogParams{
		Repo:       repo.Key,
		Branch:     repo.Branch,
		AppliedSha: commitExtra,
		SourceSha:  "",
		MergeKind:  "three_way",
	}); err != nil {
		t.Fatalf("seed empty extra row: %v", err)
	}

	svc := &Service{DB: pool}
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()

	planReqs := []batchPlanRequests{
		{
			Plan:          gitcheck.Integration{SHA: src1, SyncHead: sync1},
			requestIDs:    []int64{req1},
			primaryTaskID: task1,
		},
		{
			Plan:          gitcheck.Integration{SHA: src2},
			requestIDs:    []int64{req2},
			primaryTaskID: task2,
		},
	}
	svc.recordReviewedBatchMerge(canceledCtx, repo, appliedHead, []string{commit1, commit2, commitExtra}, planReqs)

	cases := []struct {
		name       string
		appliedSHA string
		wantSource string
		wantTask   string
		wantReq    int64
	}{
		{"first_plan_commit", commit1, sync1, task1, req1},
		{"second_plan_commit", commit2, src2, task2, req2},
		{"extra_intermediate_commit", commitExtra, src2, task2, req2},
		{"final_applied_head", appliedHead, src2, task2, req2},
	}
	for _, tc := range cases {
		row := readHarnessMergeLogRow(t, pool, repo.Key, repo.Branch, tc.appliedSHA)
		if row.SourceSHA != tc.wantSource || row.TaskID == nil || *row.TaskID != tc.wantTask ||
			row.RequestID == nil || *row.RequestID != tc.wantReq {
			t.Fatalf("%s (%s): got %+v, want source=%s task=%s req=%d", tc.name, tc.appliedSHA, row, tc.wantSource, tc.wantTask, tc.wantReq)
		}
	}
}

func TestMergeLogUpsertAndPostCommitAttribution(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, pool := suite.Database(t, desktest.Project)

	task1, req1 := seedMergeLogTaskAndRequest(t, pool, 1)
	task2, req2 := seedMergeLogTaskAndRequest(t, pool, 2)

	t.Run("upsert_backfills_missing_fields_without_overwriting_existing", func(t *testing.T) {
		verifyMergeLogUpsertBackfill(t, pool, task1, req1, task2, req2)
	})
	t.Run("recordReviewedMerge_persists_with_canceled_parent_ctx", func(t *testing.T) {
		verifyRecordReviewedMergeCanceledCtx(t, pool, task1, req1)
	})
	t.Run("recordReviewedBatchMerge_persists_all_commits_with_task_links_under_canceled_ctx", func(t *testing.T) {
		verifyRecordReviewedBatchMergeCanceledCtx(t, pool, task1, req1, task2, req2)
	})
	t.Run("batch_rejects_local_policy_change_at_same_rev", func(t *testing.T) {
		verifyBatchRejectsLocalPolicyChangeAtSameRev(t, pool)
	})
}

func verifyBatchRejectsLocalPolicyChangeAtSameRev(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	stateQuery := desktest.ReadDeskSQL(t, "state.sql")

	repo, commitFile := initMergeLogGitRepo(t)
	baseMain := desktest.RunGit(t, repo.Path, "rev-parse", "main")

	desktest.RunGit(t, repo.Path, "switch", "-c", "feat/pol-a", baseMain)
	shaA := commitFile("pkg/a.txt", "alpha\n")

	desktest.RunGit(t, repo.Path, "switch", "-c", "feat/pol-b", baseMain)
	shaB := commitFile("pkg/b.txt", "beta\n")

	desktest.RunGit(t, repo.Path, "switch", "main")
	targetHead := commitFile("main_only.txt", "main\n")
	desktest.RunGit(t, repo.Path, "switch", "feat/pol-a")

	var data json.RawMessage
	if err := pool.QueryRow(t.Context(), stateQuery).Scan(&data); err != nil {
		t.Fatalf("read state snapshot: %v", err)
	}
	snap, err := merge.ParseSnapshot(data)
	if err != nil {
		t.Fatalf("parse snapshot: %v", err)
	}

	plans := []gitcheck.Integration{
		{
			Repo:       repo.Key,
			Source:     "feat/pol-a",
			Target:     "main",
			TargetHead: targetHead,
			SHA:        shaA,
			Commits:    []string{shaA},
			MergeMode:  gitcheck.MergeModeThreeWay,
			CanMerge:   true,
		},
		{
			Repo:       repo.Key,
			Source:     "feat/pol-b",
			Target:     "main",
			TargetHead: targetHead,
			SHA:        shaB,
			Commits:    []string{shaB},
			MergeMode:  gitcheck.MergeModeThreeWay,
			CanMerge:   true,
		},
	}

	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)
	preparedSuite, err := BatchIntegrationSuite(t.Context(), repo, targetHead, plans, data)
	if err != nil {
		t.Fatalf("prepare BatchIntegrationSuite: %v", err)
	}
	verified, compat, err := repo.CheckBatchIntegration(t.Context(), targetHead, plans, preparedSuite.ID, preparedSuite.Run(repo))
	if err != nil {
		t.Fatalf("CheckBatchIntegration: %v", err)
	}

	svc := &Service{
		DB:         pool,
		StateQuery: stateQuery,
		Repositories: Repositories{
			Project: repo.Key,
			Repos:   map[string]gitcheck.Repository{repo.Key: repo},
		},
	}
	input := MergeBatchRequest{
		Rev:        snap.Rev,
		Repo:       repo.Key,
		Target:     "main",
		TargetHead: targetHead,
		Confirm:    true,
		Sources:    []string{"feat/pol-a", "feat/pol-b"},
	}
	prep := preparedBatchMerge{
		rev:      snap.Rev,
		plans:    verified.Plans(),
		Suite:    preparedSuite,
		verified: verified,
		compat:   compat,
	}

	t.Run("changed_check_command_returns_stale_and_leaves_main_untouched", func(t *testing.T) {
		t.Setenv("VRN_MERGE_CHECKS", `{"*":"true # policy drifted"}`)
		_, _, applyErr := svc.applyPreparedBatchMerge(t.Context(), input, repo, prep)
		if !errors.Is(applyErr, stale) {
			t.Fatalf("expected stale on local policy change at same rev, got: %v", applyErr)
		}
		if got := desktest.RunGit(t, repo.Path, "rev-parse", "main"); got != targetHead {
			t.Fatalf("main moved after rejected batch policy drift: %s != %s", got, targetHead)
		}
	})

	t.Run("newly_added_holdout_protected_path_blocks_apply_and_leaves_main_untouched", func(t *testing.T) {
		t.Setenv("VRN_MERGE_CHECKS", `{
			"*": "true",
			"holdout-pkg-a": {
				"command": "true",
				"holdout": true,
				"protected_paths": ["pkg/a.txt"]
			}
		}`)
		_, _, applyErr := svc.applyPreparedBatchMerge(t.Context(), input, repo, prep)
		if applyErr == nil || !strings.Contains(applyErr.Error(), "pkg/a.txt") {
			t.Fatalf("expected holdout protected_paths error at same rev, got: %v", applyErr)
		}
		if got := desktest.RunGit(t, repo.Path, "rev-parse", "main"); got != targetHead {
			t.Fatalf("main moved after rejected batch holdout policy drift: %s != %s", got, targetHead)
		}
	})
}
