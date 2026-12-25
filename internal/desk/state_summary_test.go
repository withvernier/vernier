package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/orchestration/mail"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

func taskNumberByID(t *testing.T, f *projectFixture, taskID string) int64 {
	t.Helper()
	for _, tk := range f.Tasks {
		if tk.ID == taskID {
			return tk.Number
		}
	}
	t.Fatalf("task %s not found in fixture snapshot", taskID)
	return 0
}

func submitUnmergedPart(t *testing.T, f *projectFixture, title, branch, relPath, content string, approveResult bool) (taskID string, commitSHA string, planReqID, resultReqID int64) {
	t.Helper()
	repo := f.app.repos[f.app.project]
	baseHead := f.git("rev-parse", "HEAD")

	taskID = f.post(t, Command{Action: "create", Repo: repo.Key, Title: title}, http.StatusOK)
	planRes := acceptedAction(t, postFeature(f.handler, Command{
		Rev:    f.Rev,
		Action: "plan",
		Task:   taskID,
		Rows:   []Criteria{{Text: title, Paths: []string{relPath}}},
	}))
	planReqID = planRes.Request
	f.read(t)
	f.post(t, Command{Action: "approve", ID: planReqID}, http.StatusOK)

	f.git("checkout", "-B", branch, baseHead)
	runID := acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "start", Task: taskID, Part: "R1",
		Root: repo.Path, Branch: branch, SHA: baseHead,
	})).Run
	f.read(t)

	fullPath := filepath.Join(repo.Path, relPath)
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fullPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	f.git("add", relPath)
	f.git("commit", "-m", "test: "+title)
	commitSHA = f.git("rev-parse", "HEAD")

	resultReqID = acceptedAction(t, postFeature(f.handler, Command{
		Rev: f.Rev, Action: "submit", Task: taskID, Part: "R1",
		Root: repo.Path, Branch: branch, Run: runID, SHA: commitSHA, Body: "Submitted " + title,
	})).Request
	f.read(t)
	if approveResult {
		f.post(t, Command{Action: "approve", ID: resultReqID}, http.StatusOK)
	}
	f.git("checkout", repo.Branch)
	return taskID, commitSHA, planReqID, resultReqID
}

func TestCandidateListPendingPartsExcludesClosedTasks(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	const (
		cancelledPath  = "cancelled_shared.txt"
		supersededPath = "superseded_shared.txt"
	)

	cancelledID, _, _, _ := submitUnmergedPart(t, f, "Cancelled review part", "feat/cancelled-review", cancelledPath, "cancelled\n", false)
	supersededID, _, _, _ := submitUnmergedPart(t, f, "Superseded accepted part", "feat/superseded-accepted", supersededPath, "superseded\n", true)
	replacementID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Replacement task"}, http.StatusOK)

	q := dbgen.New(f.app.db)
	before, err := q.CandidateListPendingParts(t.Context(), dbgen.CandidateListPendingPartsParams{
		Repo:   repo.Key,
		Branch: repo.Branch,
	})
	if err != nil {
		t.Fatalf("CandidateListPendingParts before close: %v", err)
	}
	if len(before) != 2 {
		t.Fatalf("expected 2 pending parts before close, got %d: %+v", len(before), before)
	}

	f.post(t, Command{Action: "close_task", Task: cancelledID, Status: "cancelled", Reason: "abandoned"}, http.StatusOK)
	f.post(t, Command{
		Action:       "close_task",
		Task:         supersededID,
		Status:       "superseded",
		Reason:       "replaced",
		SupersededBy: fmt.Sprintf("VRN-%d", taskNumberByID(t, f, replacementID)),
	}, http.StatusOK)

	after, err := q.CandidateListPendingParts(t.Context(), dbgen.CandidateListPendingPartsParams{
		Repo:   repo.Key,
		Branch: repo.Branch,
	})
	if err != nil {
		t.Fatalf("CandidateListPendingParts after close: %v", err)
	}
	if len(after) != 0 {
		t.Fatalf("closed tasks must not remain in CandidateListPendingParts, got %+v", after)
	}

	// A new task touching both paths from the closed tasks can start cleanly without overlap errors.
	activeID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Active successor"}, http.StatusOK)
	planRes := acceptedAction(t, postFeature(f.handler, Command{
		Rev:    f.Rev,
		Action: "plan",
		Task:   activeID,
		Rows:   []Criteria{{Text: "Take over shared files", Paths: []string{cancelledPath, supersededPath}}},
	}))
	f.read(t)
	f.post(t, Command{Action: "approve", ID: planRes.Request}, http.StatusOK)

	activeBase := f.git("rev-parse", "HEAD")
	f.git("checkout", "-B", "feat/active-successor", activeBase)
	startRes := acceptedAction(t, postFeature(f.handler, Command{
		Rev:    f.Rev,
		Action: "start",
		Task:   activeID,
		Part:   "R1",
		Root:   repo.Path,
		Branch: "feat/active-successor",
		SHA:    activeBase,
	}))
	if startRes.Run == 0 {
		t.Fatalf("expected active task start to succeed after closing conflicting tasks")
	}
}

func seedOpenSpecRow(t *testing.T, f *projectFixture, planReqID int64, change, specPath, body string) {
	t.Helper()
	ctx := t.Context()
	if _, err := f.app.db.Exec(ctx, `INSERT INTO desk_spec(request_id, body) VALUES ($1, $2) ON CONFLICT DO NOTHING`, planReqID, "# Full Spec\n"+body); err != nil {
		t.Fatalf("insert desk_spec: %v", err)
	}
	bundle, err := json.Marshal(map[string]any{
		"change": change,
		"files":  []map[string]any{{"path": specPath, "body": body}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.db.Exec(ctx, `INSERT INTO desk_openspec(request_id, bundle) VALUES ($1, $2::jsonb) ON CONFLICT DO NOTHING`, planReqID, string(bundle)); err != nil {
		t.Fatalf("insert desk_openspec: %v", err)
	}
}

func assertSummaryEquivalenceForFixture(t *testing.T, f *projectFixture) {
	t.Helper()
	adapter := mailAdapter{app: f.app, host: testHost}
	summaryState := mail.State{Source: adapter, Enricher: adapter, Cache: mail.NewStateCache()}
	legacyState := mail.State{Source: legacyFullOnlySource{base: adapter}, Enricher: adapter}
	ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleAgent})
	for _, closedLimit := range []int{-1, 0, 1} {
		for _, omitBodies := range []bool{false, true} {
			opts := mail.StateOptions{
				Mode:             mail.StateModeSummary,
				ClosedLimit:      closedLimit,
				IncludeSources:   false,
				OmitLetterBodies: omitBodies,
			}
			got, err := summaryState.SnapshotWithOptions(ctx, opts)
			if err != nil {
				t.Fatalf("summary snapshot closed_limit=%d omit_bodies=%v: %v", closedLimit, omitBodies, err)
			}
			want, err := legacyState.SnapshotWithOptions(ctx, opts)
			if err != nil {
				t.Fatalf("legacy snapshot closed_limit=%d omit_bodies=%v: %v", closedLimit, omitBodies, err)
			}
			if canonicalizeJSONBytes(t, got.Data) != canonicalizeJSONBytes(t, want.Data) {
				t.Fatalf("summary SQL vs Go slim mismatch (closed_limit=%d omit_bodies=%v):\ngot:  %s\nwant: %s", closedLimit, omitBodies, got.Data, want.Data)
			}
			if !reflect.DeepEqual(got.Risks, want.Risks) {
				t.Fatalf("risks mismatch (closed_limit=%d omit_bodies=%v): got=%+v want=%+v", closedLimit, omitBodies, got.Risks, want.Risks)
			}
		}
	}
}

func assertSummaryLettersFiltered(t *testing.T, data json.RawMessage, unrelatedClosedID, cancelledDepID string) {
	t.Helper()
	var letterSnap struct {
		Letters []struct {
			Title  string `json:"title"`
			Status string `json:"status"`
			Task   string `json:"task"`
		} `json:"letters"`
	}
	if err := json.Unmarshal(data, &letterSnap); err != nil {
		t.Fatalf("decode letters from summary snapshot: %v", err)
	}
	var hasDepClosedLetter, hasUntaskedPending bool
	for _, l := range letterSnap.Letters {
		if l.Task == unrelatedClosedID && l.Status != "pending" {
			t.Fatalf("summary at closed_limit=0 retained non-pending letter for omitted closed task %s: %+v", unrelatedClosedID, l)
		}
		if l.Task == cancelledDepID {
			hasDepClosedLetter = true
		}
		if l.Title == "Untasked pending summary letter" && l.Task == "" && l.Status == "pending" {
			hasUntaskedPending = true
		}
	}
	if !hasDepClosedLetter {
		t.Fatalf("expected summary to retain letter linked to referenced closed task %s, got %+v", cancelledDepID, letterSnap.Letters)
	}
	if !hasUntaskedPending {
		t.Fatalf("expected summary to retain untasked pending letter, got %+v", letterSnap.Letters)
	}
}

func TestStateSummaryPreservesDependsAndOpenSpec(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	const bulkyBody = "BULKY_OPENSPEC_SECRET_LINE\n"

	// 1. Completed evidence_complete dependency with an openspec row that must be dropped because task is closed.
	doneID, doneSHA, donePlanReqID, doneResReqID := submitUnmergedPart(t, f, "Completed dependency", "feat/dep-done", "dep_done.txt", "done\n", true)
	if _, err := f.app.db.Exec(t.Context(),
		`INSERT INTO git_proof(request_id, repo, branch, reviewed_commit, observed_head, evidence_ref) VALUES ($1, $2, $3, $4, $4, 'ev:proof')`,
		doneResReqID, repo.Key, repo.Branch, doneSHA,
	); err != nil {
		t.Fatalf("insert git_proof: %v", err)
	}
	seedOpenSpecRow(t, f, donePlanReqID, "done-change", "openspec/changes/done-change/proposal.md", strings.Repeat(bulkyBody, 100))
	f.read(t)
	doneNum := taskNumberByID(t, f, doneID)
	doneKey := fmt.Sprintf("VRN-%d", doneNum)

	// 2. Cancelled task referenced via depends + an unrelated closed task that must stay omitted at closed_limit=0.
	cancelledDepID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Cancelled dependency"}, http.StatusOK)
	f.post(t, Command{Action: "close_task", Task: cancelledDepID, Status: "cancelled", Reason: "dropped"}, http.StatusOK)
	cancelledDepKey := fmt.Sprintf("VRN-%d", taskNumberByID(t, f, cancelledDepID))

	unrelatedClosedID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Unrelated closed"}, http.StatusOK)
	f.post(t, Command{Action: "close_task", Task: unrelatedClosedID, Status: "cancelled", Reason: "noise"}, http.StatusOK)
	f.post(t, Command{Action: "receive", Sender: "Оператор", Title: "Untasked pending summary letter", Body: "Visible in summary"}, http.StatusOK)

	// 3. Active task whose R1 depends on doneKey + doneKey:R1 (and owns the OpenSpec proposal), while R2 depends on cancelledDepKey.
	const proposalPath = "openspec/changes/vrn-a6/proposal.md"
	activeID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Active dependent task"}, http.StatusOK)
	planRes := acceptedAction(t, postFeature(f.handler, Command{
		Rev:    f.Rev,
		Action: "plan",
		Task:   activeID,
		Rows: []Criteria{
			{Text: "Author OpenSpec", Paths: []string{proposalPath}, Depends: []string{doneKey, doneKey + ":R1"}},
			{Text: "Implement code", Paths: []string{"internal/desk/api.go"}, Depends: []string{cancelledDepKey}},
		},
	}))
	f.read(t)
	f.post(t, Command{Action: "approve", ID: planRes.Request}, http.StatusOK)
	seedOpenSpecRow(t, f, planRes.Request, "vrn-a6", proposalPath, strings.Repeat(bulkyBody, 100))

	rec := getDeskJSON(t, f.handler, "/api/state?mode=summary&closed_limit=0&include_sources=false", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET summary = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "BULKY_OPENSPEC_SECRET_LINE") {
		t.Fatalf("summary response leaked bulky openspec file body")
	}
	var snap StateSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	schedSnap, err := schedule.DecodeSnapshot(snap.Data, nil)
	if err != nil {
		t.Fatalf("decode schedule snapshot: %v", err)
	}
	byKey := make(map[string]schedule.Task, len(schedSnap.Tasks))
	for _, tk := range schedSnap.Tasks {
		byKey[tk.Key()] = tk
		if tk.ID == unrelatedClosedID {
			t.Fatalf("unrelated closed task %s must be omitted when closed_limit=0", tk.Key())
		}
	}
	doneTask, ok := byKey[doneKey]
	if !ok || doneTask.State != "evidence_complete" {
		t.Fatalf("expected referenced evidence_complete task %s in summary, got ok=%v task=%+v", doneKey, ok, doneTask)
	}
	if schedule.ApprovedOpenSpec(doneTask) != nil {
		t.Fatalf("closed task %s must not keep openspec in summary", doneKey)
	}

	activeTask := byKey[fmt.Sprintf("VRN-%d", taskNumberByID(t, f, activeID))]
	if unmet := schedule.UnmetDependencies(activeTask, activeTask.Parts[0], byKey); len(unmet) != 0 {
		t.Fatalf("completed dependency %s must not block R1 in summary, got %+v", doneKey, unmet)
	}
	r2Unmet := schedule.UnmetDependencies(activeTask, activeTask.Parts[1], byKey)
	if len(r2Unmet) != 1 || r2Unmet[0].Status != "cancelled" {
		t.Fatalf("cancelled dependency %s should report status=cancelled (not missing), got %+v", cancelledDepKey, r2Unmet)
	}

	bundle := schedule.ApprovedOpenSpec(activeTask)
	if bundle == nil || bundle.Change != "vrn-a6" || len(bundle.Files) != 1 || bundle.Files[0].Path != proposalPath || bundle.Files[0].Body != "" {
		t.Fatalf("unexpected active slim openspec bundle: %+v", bundle)
	}
	blocker := schedule.OpenSpecReadinessBlocker(activeTask, activeTask.Parts[1], bundle)
	if blocker == nil || blocker.Code != "openspec_not_ready" || !slices.Equal(blocker.Providers, []string{"R1"}) {
		t.Fatalf("expected OpenSpecReadinessBlocker on R2 from R1, got %+v", blocker)
	}

	assertSummaryLettersFiltered(t, snap.Data, unrelatedClosedID, cancelledDepID)
	assertSummaryEquivalenceForFixture(t, f)
}

type staticStateSource struct {
	raw json.RawMessage
}

func (s staticStateSource) ReadRawState(context.Context) (json.RawMessage, error) { return s.raw, nil }
func (staticStateSource) Metadata(context.Context) StateSnapshot                  { return StateSnapshot{} }
func (staticStateSource) Integrations(context.Context, json.RawMessage) []gitcheck.Integration {
	return nil
}
func (staticStateSource) RiskPolicy() reviewpolicy.RiskPolicy { return reviewpolicy.DefaultRiskPolicy() }

type noopStateEnricher struct{}

func (noopStateEnricher) FilterAgent(raw json.RawMessage) (json.RawMessage, error)        { return raw, nil }
func (noopStateEnricher) AnnotatePriorities(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }
func (noopStateEnricher) AnnotateMergeWarnings(raw json.RawMessage, _ map[string]gitcheck.Repository) (json.RawMessage, error) {
	return raw, nil
}

func TestStateSummarySlimProjectionUnit(t *testing.T) {
	raw := json.RawMessage(`{
		"rev": 42,
		"tasks": [
			{
				"id": "t-10", "number": 10, "title": "Done dep", "kind": "work", "repo": "r", "state": "evidence_complete", "verdict": "approve", "plan": 1, "request": 100,
				"parts": [{"key": "R1", "state": "accepted"}],
				"history": [{"id": 100, "plan": 1, "openspec": {"change": "old-done", "files": [{"path": "openspec/changes/old-done/proposal.md", "body": "HUGE_CLOSED_BODY"}]}}]
			},
			{
				"id": "t-11", "number": 11, "title": "Unrelated closed", "kind": "work", "repo": "r", "state": "cancelled", "closed_status": "cancelled"
			},
			{
				"id": "t-12", "number": 12, "title": "Open consumer", "kind": "work", "repo": "r", "state": "results_due", "verdict": "approve", "plan": 1, "request": 120,
				"parts": [
					{"key": "R1", "state": "missing", "paths": ["openspec/changes/ch-12/proposal.md"], "depends": ["RINT-10", "RINT-10:R1"]},
					{"key": "R2", "state": "missing", "paths": ["internal/desk/api.go"]}
				],
				"history": [{"id": 120, "plan": 1, "spec": "HUGE_SPEC", "openspec": {"change": "ch-12", "files": [{"path": "openspec/changes/ch-12/proposal.md", "body": "HUGE_OPEN_BODY"}]}}]
			}
		],
		"letters": [
			{"id": 1, "status": "linked", "task": "t-10", "title": "Done dep letter", "body": "keep dep"},
			{"id": 2, "status": "linked", "task": "t-11", "title": "Unrelated closed letter", "body": "drop closed"},
			{"id": 3, "status": "pending", "task": "t-11", "title": "Pending on closed", "body": "keep pending"},
			{"id": 4, "status": "accepted", "task": null, "title": "Untasked letter", "body": "keep untasked"},
			{"id": 5, "status": "linked", "task": "t-12", "title": "Open consumer letter", "body": "keep open"}
		],
		"sources": [{"id": 1, "title": "note"}]
	}`)

	state := mail.State{Source: staticStateSource{raw: raw}, Enricher: noopStateEnricher{}}
	ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleAgent})
	snap, err := state.SnapshotWithOptions(ctx, mail.StateOptions{
		Mode:           mail.StateModeSummary,
		ClosedLimit:    0,
		IncludeSources: false,
	})
	if err != nil {
		t.Fatalf("SnapshotWithOptions: %v", err)
	}
	body := string(snap.Data)
	for _, forbidden := range []string{"HUGE_CLOSED_BODY", "HUGE_OPEN_BODY", "HUGE_SPEC", "Unrelated closed"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("summary projection retained %q: %s", forbidden, body)
		}
	}
	schedSnap, err := schedule.DecodeSnapshot(snap.Data, nil)
	if err != nil {
		t.Fatalf("DecodeSnapshot: %v", err)
	}
	if len(schedSnap.Tasks) != 2 {
		t.Fatalf("expected 2 tasks (referenced closed + open), got %d: %+v", len(schedSnap.Tasks), schedSnap.Tasks)
	}
	byKey := map[string]schedule.Task{}
	for i := range schedSnap.Tasks {
		schedSnap.Tasks[i].TaskPrefix = "RINT"
		byKey[schedSnap.Tasks[i].Key()] = schedSnap.Tasks[i]
	}
	if schedule.ApprovedOpenSpec(byKey["RINT-10"]) != nil {
		t.Fatalf("closed task RINT-10 must not keep openspec")
	}
	openTask := byKey["RINT-12"]
	if unmet := schedule.UnmetDependencies(openTask, openTask.Parts[0], byKey); len(unmet) != 0 {
		t.Fatalf("RINT-10 dependency should be satisfied, got %+v", unmet)
	}
	bundle := schedule.ApprovedOpenSpec(openTask)
	if bundle == nil || bundle.Change != "ch-12" || len(bundle.Files) != 1 || bundle.Files[0].Path != "openspec/changes/ch-12/proposal.md" || bundle.Files[0].Body != "" {
		t.Fatalf("unexpected slim openspec bundle: %+v", bundle)
	}
	if blocker := schedule.OpenSpecReadinessBlocker(openTask, openTask.Parts[1], bundle); blocker == nil || blocker.Code != "openspec_not_ready" {
		t.Fatalf("expected openspec_not_ready blocker on R2, got %+v", blocker)
	}
	var unitLetters struct {
		Letters []struct {
			ID int `json:"id"`
		} `json:"letters"`
	}
	if err := json.Unmarshal(snap.Data, &unitLetters); err != nil {
		t.Fatalf("unmarshal unit letters: %v", err)
	}
	gotLetterIDs := make([]int, 0, len(unitLetters.Letters))
	for _, l := range unitLetters.Letters {
		gotLetterIDs = append(gotLetterIDs, l.ID)
	}
	if !slices.Equal(gotLetterIDs, []int{1, 3, 4, 5}) {
		t.Fatalf("summary unit projection letters = %v, want [1 3 4 5]", gotLetterIDs)
	}
}
