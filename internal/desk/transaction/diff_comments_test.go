package transaction_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type stateDiffComment struct {
	ID         int64  `json:"id"`
	FilePath   string `json:"file_path"`
	LineNumber int    `json:"line_number"`
	LineKey    string `json:"line_key"`
	CommitSHA  string `json:"commit_sha"`
	Body       string `json:"body"`
	Author     string `json:"author"`
	CreatedAt  string `json:"created_at"`
}

type stateWithDiffComments struct {
	Tasks []struct {
		ID    string `json:"id"`
		Parts []struct {
			Key          string             `json:"key"`
			State        string             `json:"state"`
			Reason       string             `json:"reason"`
			DiffComments []stateDiffComment `json:"diff_comments"`
		} `json:"parts"`
		History []struct {
			ID           int64              `json:"id"`
			Key          string             `json:"key"`
			Decision     string             `json:"decision"`
			Reason       string             `json:"reason"`
			DiffComments []stateDiffComment `json:"diff_comments"`
		} `json:"history"`
	} `json:"tasks"`
}

func readStateDiffComments(t *testing.T, app *App, handler http.Handler) stateWithDiffComments {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://"+testHost+"/api/state", nil)
	req.Host = testHost
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/state failed: %d %s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data stateWithDiffComments `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode /api/state: %v", err)
	}
	return env.Data
}

func TestDiffCommentsSavedOnReturnAndExposedInState(t *testing.T) {
	t.Setenv("VRN_OV_HUB_REPO", "")
	app := featureProject(t, "")
	c := client{handler: app.Handler(testHost)}
	c.read(t)

	task := c.post(t, Command{Action: "create", Title: "Diff comments task", Repo: "none"}, 200)
	c.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "Inline remarks"}}}, 200)
	c.post(t, Command{Action: "approve", ID: c.Tasks[0].Request}, 200)

	subRes := acceptedAction(t, postFeature(c.handler, Command{
		Action: "submit",
		Task:   task,
		Part:   "R1",
		Body:   "Ready for review",
		Rev:    c.Rev,
	}))
	c.read(t)

	explicitSHA := "1234567890abcdef1234567890abcdef12345678"
	c.post(t, Command{
		Action: "return",
		ID:     subRes.Request,
		Body:   "",
		DiffComments: []DiffCommentInput{
			{
				FilePath:   "internal/desk/work_submit.go",
				LineNumber: 74,
				LineKey:    "internal/desk/work_submit.go:12",
				CommitSHA:  explicitSHA,
				Body:       "Проверить валидацию пустого комментария",
			},
			{
				FilePath:   "web/src/features/stream/stream-diff-pane.tsx",
				LineNumber: 420,
				Body:       "Передать commitSha в обработчик",
			},
		},
	}, 200)

	snap := readStateDiffComments(t, app, c.handler)
	if len(snap.Tasks) != 1 || len(snap.Tasks[0].Parts) != 1 {
		t.Fatalf("unexpected tasks snapshot: %+v", snap)
	}
	part := snap.Tasks[0].Parts[0]
	if part.State != "returned" {
		t.Fatalf("expected part state returned, got %q", part.State)
	}
	if !strings.Contains(part.Reason, "internal/desk/work_submit.go:74") {
		t.Fatalf("expected auto-synthesized reason to cite file:line, got %q", part.Reason)
	}
	if len(part.DiffComments) != 2 {
		t.Fatalf("expected 2 part diff_comments, got %+v", part.DiffComments)
	}
	if part.DiffComments[0].FilePath != "internal/desk/work_submit.go" ||
		part.DiffComments[0].LineNumber != 74 ||
		part.DiffComments[0].CommitSHA != explicitSHA ||
		part.DiffComments[0].LineKey != "internal/desk/work_submit.go:12" {
		t.Fatalf("unexpected first part diff_comment: %+v", part.DiffComments[0])
	}
	if len(snap.Tasks[0].History) == 0 || len(snap.Tasks[0].History[0].DiffComments) != 2 {
		t.Fatalf("expected 2 history diff_comments, got %+v", snap.Tasks[0].History)
	}

	// Verify DB-level immutability trigger on review_diff_comment.
	for _, stmt := range []string{
		"UPDATE ctx_next.review_diff_comment SET body = 'tampered' WHERE request_id = $1",
		"DELETE FROM ctx_next.review_diff_comment WHERE request_id = $1",
	} {
		if _, err := app.db.Exec(t.Context(), stmt, subRes.Request); err == nil {
			t.Fatalf("review_diff_comment allowed mutation: %s", stmt)
		}
	}
}

func TestDiffCommentsValidationAndGuards(t *testing.T) {
	t.Setenv("VRN_OV_HUB_REPO", "")
	app := featureProject(t, "")
	c := client{handler: app.Handler(testHost)}
	c.read(t)

	task := c.post(t, Command{Action: "create", Title: "Validation task", Repo: "none"}, 200)
	c.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "Validate"}}}, 200)
	c.post(t, Command{Action: "approve", ID: c.Tasks[0].Request}, 200)
	subRes := acceptedAction(t, postFeature(c.handler, Command{
		Action: "submit", Task: task, Part: "R1", Body: "Submitted", Rev: c.Rev,
	}))
	c.read(t)

	cases := []struct {
		name string
		cmd  Command
	}{
		{
			name: "approve with diff_comments rejected",
			cmd: Command{
				Action: "approve", ID: subRes.Request,
				DiffComments: []DiffCommentInput{{FilePath: "a.go", LineNumber: 1, Body: "note"}},
			},
		},
		{
			name: "invalid line number",
			cmd: Command{
				Action: "return", ID: subRes.Request, Body: "fix",
				DiffComments: []DiffCommentInput{{FilePath: "a.go", LineNumber: 0, Body: "note"}},
			},
		},
		{
			name: "path traversal rejected",
			cmd: Command{
				Action: "return", ID: subRes.Request, Body: "fix",
				DiffComments: []DiffCommentInput{{FilePath: "../secret.txt", LineNumber: 5, Body: "note"}},
			},
		},
		{
			name: "invalid sha rejected",
			cmd: Command{
				Action: "return", ID: subRes.Request, Body: "fix",
				DiffComments: []DiffCommentInput{{FilePath: "a.go", LineNumber: 5, CommitSHA: "not-a-sha!", Body: "note"}},
			},
		},
		{
			name: "empty comment body rejected",
			cmd: Command{
				Action: "return", ID: subRes.Request, Body: "fix",
				DiffComments: []DiffCommentInput{{FilePath: "a.go", LineNumber: 5, Body: "   "}},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c.post(t, tc.cmd, 400)
		})
	}
}

func TestDiffCommentsDecideParts(t *testing.T) {
	t.Setenv("VRN_OV_HUB_REPO", "")
	app := featureProject(t, "")
	c := client{handler: app.Handler(testHost)}
	c.read(t)

	task := c.post(t, Command{Action: "create", Title: "Decide parts diff comments", Repo: "none"}, 200)
	c.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "Part 1"}}}, 200)
	c.post(t, Command{Action: "approve", ID: c.Tasks[0].Request}, 200)
	subRes := acceptedAction(t, postFeature(c.handler, Command{
		Action: "submit", Task: task, Part: "R1", Body: "Done", Rev: c.Rev,
	}))
	c.read(t)

	c.post(t, Command{
		Action: "decide",
		Task:   task,
		Decisions: []PartDecision{{
			ID: subRes.Request, Verdict: "approve",
			DiffComments: []DiffCommentInput{{FilePath: "a.go", LineNumber: 3, Body: "not allowed"}},
		}},
	}, 400)

	c.post(t, Command{
		Action: "decide",
		Task:   task,
		Decisions: []PartDecision{{
			ID: subRes.Request, Verdict: "return",
			DiffComments: []DiffCommentInput{{
				FilePath: "internal/desk/decisions.go", LineNumber: 88, CommitSHA: "abcdef1234567", Body: "Сохранить в decideParts",
			}},
		}},
	}, 200)

	snap := readStateDiffComments(t, app, c.handler)
	if len(snap.Tasks[0].Parts[0].DiffComments) != 1 || snap.Tasks[0].Parts[0].DiffComments[0].CommitSHA != "abcdef1234567" {
		t.Fatalf("expected decideParts diff_comment persisted, got %+v", snap.Tasks[0].Parts[0].DiffComments)
	}
}

func TestDiffCommentsMigrationUpgradeOnV4DB(t *testing.T) {
	pool, _ := initTempPGPool(t, "ctx-mig-diffcomments-")
	app := &App{db: pool}
	if _, _, err := migrationsFor(app).migrateWithTrace(t.Context()); err != nil {
		t.Fatalf("initial migrate: %v", err)
	}
	// Simulate an already-v4 DB created prior to 017_review_diff_comments.sql.
	// CASCADE drops the dependent FK from 061_operator_hunk_notes.sql while keeping the table schema probe intact.
	if _, err := pool.Exec(t.Context(), "DROP TABLE ctx_next.review_diff_comment CASCADE"); err != nil {
		t.Fatal(err)
	}
	_, trace, err := migrationsFor(app).migrateWithTrace(t.Context())
	if err != nil {
		t.Fatalf("upgrade migrate: %v", err)
	}
	found := false
	for _, name := range trace {
		if name == "017_review_diff_comments.sql" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected 017_review_diff_comments.sql in trace, got %v", trace)
	}
	var exists bool
	if err := pool.QueryRow(t.Context(), "SELECT to_regclass('ctx_next.review_diff_comment') IS NOT NULL").Scan(&exists); err != nil || !exists {
		t.Fatalf("expected review_diff_comment to exist after upgrade, exists=%v err=%v", exists, err)
	}
	// Repeat migrate must not re-apply 017_review_diff_comments.sql.
	_, trace2, err := migrationsFor(app).migrateWithTrace(t.Context())
	if err != nil {
		t.Fatalf("repeat migrate: %v", err)
	}
	assertNoSchemaDDLReapplied(t, trace2)
}
