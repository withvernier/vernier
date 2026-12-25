package transaction_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/dbgen"
)

type projectedGitSnapshot struct {
	Repo        string            `json:"repo"`
	BaseSHA     string            `json:"base_sha"`
	BaseTreeSHA string            `json:"base_tree_sha"`
	HeadSHA     string            `json:"head_sha"`
	TreeSHA     string            `json:"tree_sha"`
	FileBlobs   map[string]string `json:"file_blobs"`
}

func TestReviewGitSnapshotPersistedOnSubmitAndProjected(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	f.git("switch", "main")
	writeRepoFile(t, repo.Path, "keep.go", "package demo\n\nfunc Keep() int { return 1 }\n")
	writeRepoFile(t, repo.Path, "obsolete.go", "package demo\n\nfunc Old() {}\n")
	f.git("add", "keep.go", "obsolete.go")
	f.git("commit", "-m", "chore: seed base files")
	f.git("switch", "feat/one")
	f.git("reset", "--hard", "main")
	baseSHA := f.git("rev-parse", "HEAD")
	baseTree := f.git("rev-parse", "--verify", baseSHA+"^{tree}")

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Git snapshot submit"}, 200)
	f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{
		{Text: "Update files", Paths: []string{"keep.go", "obsolete.go", "pkg/snap/snap.go"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	run1 := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "start", Task: taskID, Part: "R1",
		Root: repo.Path, Branch: "feat/one", SHA: baseSHA, Holder: "agent",
	})).Run
	f.read(t)

	writeRepoFile(t, repo.Path, "keep.go", "package demo\n\nfunc Keep() int { return 2 }\n")
	writeRepoFile(t, repo.Path, "pkg/snap/snap.go", "package snap\n\nfunc Version() int { return 1 }\n")
	if err := os.Remove(filepath.Join(repo.Path, "obsolete.go")); err != nil {
		t.Fatal(err)
	}
	f.git("add", "-A")
	f.git("commit", "-m", "feat: first iteration")
	head1 := f.git("rev-parse", "HEAD")
	tree1 := f.git("rev-parse", "--verify", head1+"^{tree}")
	keepBlob1 := f.git("rev-parse", head1+":keep.go")
	snapBlob1 := f.git("rev-parse", head1+":pkg/snap/snap.go")

	req1 := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
		Run: run1, Root: repo.Path, Branch: "feat/one",
		SHA: head1, Holder: "agent", Body: "First iteration snapshot",
	})).Request
	f.read(t)

	want1 := projectedGitSnapshot{
		Repo:        repo.Key,
		BaseSHA:     baseSHA,
		BaseTreeSHA: baseTree,
		HeadSHA:     head1,
		TreeSHA:     tree1,
		FileBlobs: map[string]string{
			"keep.go":          keepBlob1,
			"pkg/snap/snap.go": snapBlob1,
			"obsolete.go":      strings.Repeat("0", 40),
		},
	}
	assertReviewGitSnapshotRow(t, f, req1, want1)
	assertGitSnapshotProjections(t, f, taskID, req1, want1)

	for _, stmt := range []string{
		"UPDATE review_request_git_snapshot SET repo = 'tampered' WHERE request_id = $1",
		"DELETE FROM review_request_git_snapshot WHERE request_id = $1",
	} {
		if _, err := f.app.db.Exec(t.Context(), stmt, req1); err == nil {
			t.Fatalf("review_request_git_snapshot allowed mutation: %s", stmt)
		}
	}

	// Second iteration after return: reset branch to baseSHA, keep keep.go identical, update pkg/snap/snap.go.
	f.post(t, Command{Action: "return", ID: req1, Body: "Bump snap version"}, 200)
	f.git("reset", "--hard", baseSHA)
	run2 := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "start", Task: taskID, Part: "R1",
		Root: repo.Path, Branch: "feat/one", SHA: baseSHA, Holder: "agent",
	})).Run
	f.read(t)

	writeRepoFile(t, repo.Path, "keep.go", "package demo\n\nfunc Keep() int { return 2 }\n")
	writeRepoFile(t, repo.Path, "pkg/snap/snap.go", "package snap\n\nfunc Version() int { return 2 }\n")
	if err := os.Remove(filepath.Join(repo.Path, "obsolete.go")); err != nil {
		t.Fatal(err)
	}
	f.git("add", "-A")
	f.git("commit", "-m", "feat: second iteration")
	head2 := f.git("rev-parse", "HEAD")
	tree2 := f.git("rev-parse", "--verify", head2+"^{tree}")
	snapBlob2 := f.git("rev-parse", head2+":pkg/snap/snap.go")

	req2 := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
		Run: run2, Root: repo.Path, Branch: "feat/one",
		SHA: head2, Holder: "agent", Body: "Second iteration snapshot",
	})).Request
	f.read(t)

	if tree2 == tree1 || snapBlob2 == snapBlob1 {
		t.Fatalf("expected distinct tree and blob on second submit: tree1=%s tree2=%s", tree1, tree2)
	}
	want2 := projectedGitSnapshot{
		Repo:        repo.Key,
		BaseSHA:     baseSHA,
		BaseTreeSHA: baseTree,
		HeadSHA:     head2,
		TreeSHA:     tree2,
		FileBlobs: map[string]string{
			"keep.go":          keepBlob1,
			"pkg/snap/snap.go": snapBlob2,
			"obsolete.go":      strings.Repeat("0", 40),
		},
	}
	assertReviewGitSnapshotRow(t, f, req2, want2)
}

func TestReturnMergeCopiesReviewGitSnapshot(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	baseSHA := f.git("rev-parse", "HEAD")
	baseTree := f.git("rev-parse", "--verify", baseSHA+"^{tree}")

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Return merge copy snapshot"}, 200)
	f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{
		{Text: "Add feature", Paths: []string{"feature.go"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	runID := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "start", Task: taskID, Part: "R1",
		Root: repo.Path, Branch: "feat/one", SHA: baseSHA, Holder: "agent",
	})).Run
	f.read(t)

	writeRepoFile(t, repo.Path, "feature.go", "package demo\n\nfunc Feature() int { return 42 }\n")
	f.git("add", "feature.go")
	f.git("commit", "-m", "feat: add feature")
	headSHA := f.git("rev-parse", "HEAD")
	headTree := f.git("rev-parse", "--verify", headSHA+"^{tree}")
	featBlob := f.git("rev-parse", headSHA+":feature.go")

	origReq := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
		Run: runID, Root: repo.Path, Branch: "feat/one",
		SHA: headSHA, Holder: "agent", Body: "Ready for merge",
	})).Request
	f.read(t)
	f.post(t, Command{Action: "approve", ID: origReq}, 200)

	retRes := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "return_merge", Task: taskID, ID: origReq, Part: "R1",
		SHA: headSHA, Body: "Нужна доработка после очереди слияния",
	}))
	f.read(t)
	if retRes.Request <= origReq {
		t.Fatalf("expected new review request on return_merge, got %d (orig %d)", retRes.Request, origReq)
	}

	want := projectedGitSnapshot{
		Repo:        repo.Key,
		BaseSHA:     baseSHA,
		BaseTreeSHA: baseTree,
		HeadSHA:     headSHA,
		TreeSHA:     headTree,
		FileBlobs:   map[string]string{"feature.go": featBlob},
	}
	assertReviewGitSnapshotRow(t, f, retRes.Request, want)
	assertGitSnapshotProjections(t, f, taskID, retRes.Request, want)
}

func TestReturnMergeRebuildsLegacyReviewGitSnapshot(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	baseSHA := f.git("rev-parse", "HEAD")
	baseTree := f.git("rev-parse", "--verify", baseSHA+"^{tree}")

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Return merge legacy rebuild"}, 200)
	f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{
		{Text: "Legacy part", Paths: []string{"legacy.go"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	runID := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "start", Task: taskID, Part: "R1",
		Root: repo.Path, Branch: "feat/one", SHA: baseSHA, Holder: "agent",
	})).Run
	f.read(t)

	writeRepoFile(t, repo.Path, "legacy.go", "package demo\n\nfunc Legacy() string { return \"ok\" }\n")
	f.git("add", "legacy.go")
	f.git("commit", "-m", "feat: legacy commit")
	headSHA := f.git("rev-parse", "HEAD")
	headTree := f.git("rev-parse", "--verify", headSHA+"^{tree}")
	legacyBlob := f.git("rev-parse", headSHA+":legacy.go")

	// Seed a pre-059 approved review request without review_request_git_snapshot.
	q := dbgen.New(f.app.db)
	part := "R1"
	commitsJSON, _ := json.Marshal(map[string]string{repo.Key: headSHA})
	legacyReq, err := q.WorkInsertResultReviewRequest(t.Context(), dbgen.WorkInsertResultReviewRequestParams{
		TaskID: taskID, PlanRev: 1, Part: &part,
		ArtifactRef: "sha256:legacyref", Commits: commitsJSON,
		Reviewer: "reviewer", RequestedBy: "agent",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.WorkInsertSubmission(t.Context(), dbgen.WorkInsertSubmissionParams{
		RequestID: legacyReq, Body: "Legacy submission",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.db.Exec(t.Context(),
		`UPDATE work_run SET ended_at = now(), outcome = 'submitted', request_id = $1 WHERE id = $2`, legacyReq, runID,
	); err != nil {
		t.Fatal(err)
	}
	reason := "Approved before migration 059"
	if err := q.WorkInsertDecision(t.Context(), dbgen.WorkInsertDecisionParams{
		RequestID: legacyReq, Verdict: "approve", Reason: &reason, ActorID: "reviewer",
	}); err != nil {
		t.Fatal(err)
	}
	f.read(t)

	retRes := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "return_merge", Task: taskID, ID: legacyReq, Part: "R1",
		SHA: headSHA, Body: "Rebuild snapshot on return_merge",
	}))
	f.read(t)

	want := projectedGitSnapshot{
		Repo:        repo.Key,
		BaseSHA:     baseSHA,
		BaseTreeSHA: baseTree,
		HeadSHA:     headSHA,
		TreeSHA:     headTree,
		FileBlobs:   map[string]string{"legacy.go": legacyBlob},
	}
	assertReviewGitSnapshotRow(t, f, retRes.Request, want)
}

func TestReviewGitSnapshotDiffCommentLineKeySecretBlocked(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	baseSHA := f.git("rev-parse", "HEAD")

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "LineKey secret guard"}, 200)
	f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{
		{Text: "Guarded file", Paths: []string{"safe.go"}},
	}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)

	runID := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "start", Task: taskID, Part: "R1",
		Root: repo.Path, Branch: "feat/one", SHA: baseSHA, Holder: "agent",
	})).Run
	f.read(t)

	writeRepoFile(t, repo.Path, "safe.go", "package demo\n\nfunc Safe() bool { return true }\n")
	f.git("add", "safe.go")
	f.git("commit", "-m", "feat: safe")
	headSHA := f.git("rev-parse", "HEAD")

	reqID := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
		Run: runID, Root: repo.Path, Branch: "feat/one",
		SHA: headSHA, Holder: "agent", Body: "Submitted safe.go",
	})).Request
	f.read(t)

	ghp := testSyntheticGitHubPAT()
	aws := testSyntheticAWSKey()
	baseRev := f.Rev

	cases := []struct {
		name   string
		cmd    Command
		secret string
	}{
		{
			name: "return with github pat in line_key",
			cmd: Command{
				Action: "return", ID: reqID, Rev: baseRev, Body: "Поправить ключ",
				DiffComments: []DiffCommentInput{{
					FilePath: "safe.go", LineNumber: 3, LineKey: "add:3:" + ghp, Body: "Обычный комментарий",
				}},
			},
			secret: ghp,
		},
		{
			name: "decide return with aws key in line_key",
			cmd: Command{
				Action: "decide", Task: taskID, Rev: baseRev,
				Decisions: []PartDecision{{
					ID: reqID, Verdict: "return", Reason: "Проверить",
					DiffComments: []DiffCommentInput{{
						FilePath: "safe.go", LineNumber: 3, LineKey: "ctx:" + aws, Body: "Без секретов в тексте",
					}},
				}},
			},
			secret: aws,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, body := postCommandRaw(t, f.handler, tc.cmd)
			if code != http.StatusBadRequest {
				t.Fatalf("got HTTP %d, want 400: %s", code, body)
			}
			if strings.Contains(body, tc.secret) {
				t.Fatalf("response leaked secret from line_key: %s", body)
			}
			if !strings.Contains(body, "секрет") {
				t.Fatalf("expected secret rejection message, got: %s", body)
			}
		})
	}

	// Approve and verify return_merge also rejects a secret in line_key.
	f.post(t, Command{Action: "approve", ID: reqID}, 200)
	code, body := postCommandRaw(t, f.handler, Command{
		Action: "return_merge", Task: taskID, ID: reqID, Part: "R1", SHA: headSHA, Rev: f.Rev,
		DiffComments: []DiffCommentInput{{
			FilePath: "safe.go", LineNumber: 3, LineKey: "merge:" + ghp, Body: "Замечание",
		}},
	})
	if code != http.StatusBadRequest || strings.Contains(body, ghp) || !strings.Contains(body, "секрет") {
		t.Fatalf("expected return_merge line_key secret rejection, got HTTP %d: %s", code, body)
	}

	// Benign line_key passes cleanly.
	f.post(t, Command{
		Action: "return_merge", Task: taskID, ID: reqID, Part: "R1", SHA: headSHA,
		DiffComments: []DiffCommentInput{{
			FilePath: "safe.go", LineNumber: 3, LineKey: "safe.go:add:3", Body: "Уточнить возвращаемое значение",
		}},
	}, 200)
}

func TestReviewGitSnapshotFallbackSHADeterministic(t *testing.T) {
	t.Setenv("VRN_OV_HUB_REPO", "")
	app := featureProject(t, "")
	c := client{handler: app.Handler(testHost)}
	c.read(t)

	taskID := c.post(t, Command{Action: "create", Title: "Deterministic fallback SHA", Repo: "none"}, 200)
	c.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{{Text: "Multi-repo fallback"}}}, 200)
	c.post(t, Command{Action: "approve", ID: c.Tasks[0].Request}, 200)

	// Approve a multi-repo plan rev 2 so review_request.commits accepts 5 repo keys under DB triggers.
	targetsJSON := `{"zeta":"main","00-bad":"main","mid":"main","beta":"main","alpha":"main"}`
	if _, err := app.db.Exec(t.Context(), `INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, 2, 'sha256:multirepoplan')`, taskID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.db.Exec(t.Context(), `INSERT INTO plan_part (task_id, plan_rev, part, target_branches) VALUES ($1, 2, 'R1', $2::jsonb)`, taskID, targetsJSON); err != nil {
		t.Fatal(err)
	}
	if _, err := app.db.Exec(t.Context(), `
		INSERT INTO part_criterion (task_id, plan_rev, part, code, revision)
		SELECT task_id, 2, 'R1', code, revision FROM part_criterion WHERE task_id = $1 AND plan_rev = 1 AND part = 'R1'
	`, taskID); err != nil {
		t.Fatal(err)
	}
	var reviewer string
	if err := app.db.QueryRow(t.Context(), `SELECT reviewer FROM review_request WHERE task_id = $1 LIMIT 1`, taskID).Scan(&reviewer); err != nil {
		t.Fatal(err)
	}
	var planReqID int64
	if err := app.db.QueryRow(t.Context(), `
		INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
		VALUES ($1, 2, NULL, $2, 'agent', 'sha256:multirepoplan', '{}'::jsonb)
		RETURNING id
	`, taskID, reviewer).Scan(&planReqID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.db.Exec(t.Context(), `
		INSERT INTO decision (request_id, actor_id, verdict, reason) VALUES ($1, $2, 'approve', 'ok')
	`, planReqID, reviewer); err != nil {
		t.Fatal(err)
	}

	shaAlpha := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	shaBeta := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	shaMid := "cccccccccccccccccccccccccccccccccccccccc"
	shaZeta := "dddddddddddddddddddddddddddddddddddddddd"
	multiCommits, err := json.Marshal(map[string]string{
		"zeta":   shaZeta,
		"00-bad": "not-a-valid-sha",
		"mid":    shaMid,
		"beta":   shaBeta,
		"alpha":  shaAlpha,
	})
	if err != nil {
		t.Fatal(err)
	}

	q := dbgen.New(app.db)
	part := "R1"
	for i := range 12 {
		reqID, err := q.WorkInsertResultReviewRequest(t.Context(), dbgen.WorkInsertResultReviewRequestParams{
			TaskID: taskID, PlanRev: 2, Part: &part,
			ArtifactRef: "sha256:det-" + strings.Repeat("a", i+1),
			Commits:     multiCommits,
			Reviewer:    reviewer, RequestedBy: "agent",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := q.WorkInsertSubmission(t.Context(), dbgen.WorkInsertSubmissionParams{
			RequestID: reqID, Body: "Multi-repo submission",
		}); err != nil {
			t.Fatal(err)
		}
		c.read(t)
		c.post(t, Command{
			Action: "return",
			ID:     reqID,
			DiffComments: []DiffCommentInput{{
				FilePath: "internal/desk/transaction/work_submit.go", LineNumber: 120,
				LineKey: "work_submit.go:120", Body: "Проверить fallback SHA",
			}},
		}, 200)

		var gotSHA string
		if err := app.db.QueryRow(t.Context(),
			`SELECT commit_sha FROM review_diff_comment WHERE request_id = $1`, reqID,
		).Scan(&gotSHA); err != nil {
			t.Fatalf("iter %d: query review_diff_comment: %v", i, err)
		}
		if gotSHA != shaAlpha {
			t.Fatalf("iter %d: fallback commit_sha = %q, want deterministic %q", i, gotSHA, shaAlpha)
		}
	}
}

func writeRepoFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertReviewGitSnapshotRow(t *testing.T, f *projectFixture, reqID int64, want projectedGitSnapshot) {
	t.Helper()
	row, err := dbgen.New(f.app.db).ReviewGitSnapshotGet(t.Context(), reqID)
	if err != nil {
		t.Fatalf("ReviewGitSnapshotGet(%d): %v", reqID, err)
	}
	var blobs map[string]string
	if err := json.Unmarshal(row.FileBlobs, &blobs); err != nil {
		t.Fatalf("unmarshal file_blobs: %v (%s)", err, string(row.FileBlobs))
	}
	got := projectedGitSnapshot{
		Repo:        row.Repo,
		BaseSHA:     row.BaseSha,
		BaseTreeSHA: row.BaseTreeSha,
		HeadSHA:     row.HeadSha,
		TreeSHA:     row.TreeSha,
		FileBlobs:   blobs,
	}
	assertProjectedGitSnapshotEqual(t, "db", got, want)
}

func assertGitSnapshotProjections(t *testing.T, f *projectFixture, taskID string, reqID int64, want projectedGitSnapshot) {
	t.Helper()
	var stateRaw json.RawMessage
	if err := f.app.db.QueryRow(t.Context(), stateQuery).Scan(&stateRaw); err != nil {
		t.Fatalf("query state.sql: %v", err)
	}
	assertStatePayloadHasGitSnapshot(t, "state.sql", stateRaw, reqID, want)

	summaryBytes, err := os.ReadFile(filepath.Join("..", "state_summary.sql"))
	if err != nil {
		t.Fatalf("read state_summary.sql: %v", err)
	}
	var summaryRaw json.RawMessage
	if err := f.app.db.QueryRow(t.Context(), string(summaryBytes), -1, false).Scan(&summaryRaw); err != nil {
		t.Fatalf("query state_summary.sql: %v", err)
	}
	assertStatePayloadHasGitSnapshot(t, "state_summary.sql", summaryRaw, reqID, want)

	q := dbgen.New(f.app.db)
	taskDetail, err := q.MailGetTaskDetailJSON(t.Context(), dbgen.MailGetTaskDetailJSONParams{TaskID: taskID})
	if err != nil {
		t.Fatalf("MailGetTaskDetailJSON: %v", err)
	}
	assertTaskJSONHasGitSnapshot(t, "MailGetTaskDetailJSON", taskDetail.Task, reqID, want)

	revDetail, err := q.MailGetReviewDetailJSON(t.Context(), reqID)
	if err != nil {
		t.Fatalf("MailGetReviewDetailJSON: %v", err)
	}
	var revObj struct {
		GitSnapshot *projectedGitSnapshot `json:"git_snapshot"`
	}
	if err := json.Unmarshal(revDetail.Review, &revObj); err != nil {
		t.Fatalf("decode review detail: %v", err)
	}
	if revObj.GitSnapshot == nil {
		t.Fatalf("MailGetReviewDetailJSON missing git_snapshot for req %d", reqID)
	}
	assertProjectedGitSnapshotEqual(t, "MailGetReviewDetailJSON", *revObj.GitSnapshot, want)
}

func assertStatePayloadHasGitSnapshot(t *testing.T, label string, raw json.RawMessage, reqID int64, want projectedGitSnapshot) {
	t.Helper()
	var doc struct {
		Tasks []json.RawMessage `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Tasks) == 0 {
		t.Fatalf("%s: decode tasks failed (len=%d err=%v)", label, len(doc.Tasks), err)
	}
	assertTaskJSONHasGitSnapshot(t, label, doc.Tasks[0], reqID, want)
}

func assertTaskJSONHasGitSnapshot(t *testing.T, label string, taskRaw json.RawMessage, reqID int64, want projectedGitSnapshot) {
	t.Helper()
	var task struct {
		Parts []struct {
			Key         string                `json:"key"`
			GitSnapshot *projectedGitSnapshot `json:"git_snapshot"`
		} `json:"parts"`
		History []struct {
			ID          int64                 `json:"id"`
			Key         string                `json:"key"`
			GitSnapshot *projectedGitSnapshot `json:"git_snapshot"`
		} `json:"history"`
	}
	if err := json.Unmarshal(taskRaw, &task); err != nil {
		t.Fatalf("%s: decode task failed: %v", label, err)
	}
	if len(task.Parts) == 0 || task.Parts[0].GitSnapshot == nil {
		t.Fatalf("%s: missing part git_snapshot", label)
	}
	assertProjectedGitSnapshotEqual(t, label+" part", *task.Parts[0].GitSnapshot, want)
	for _, h := range task.History {
		if h.ID == reqID {
			if h.GitSnapshot == nil {
				t.Fatalf("%s: missing history git_snapshot for req %d", label, reqID)
			}
			assertProjectedGitSnapshotEqual(t, label+" history", *h.GitSnapshot, want)
			return
		}
	}
	t.Fatalf("%s: missing history entry %d", label, reqID)
}

func assertProjectedGitSnapshotEqual(t *testing.T, label string, got, want projectedGitSnapshot) {
	t.Helper()
	if got.Repo != want.Repo ||
		got.BaseSHA != want.BaseSHA ||
		got.BaseTreeSHA != want.BaseTreeSHA ||
		got.HeadSHA != want.HeadSHA ||
		got.TreeSHA != want.TreeSHA ||
		!maps.Equal(got.FileBlobs, want.FileBlobs) {
		t.Fatalf("%s: git_snapshot mismatch:\ngot:  %+v\nwant: %+v", label, got, want)
	}
}
