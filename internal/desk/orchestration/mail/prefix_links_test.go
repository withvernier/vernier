package mail

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
)

func TestParseTaskDetailIDWithPrefix(t *testing.T) {
	const sampleUUID = "11111111-2222-3333-4444-555555555555"
	tests := []struct {
		name       string
		prefix     string
		raw        string
		wantID     string
		wantNumber int32
		wantOK     bool
	}{
		{"APP accepts APP-101", "APP", "APP-101", "", 101, true},
		{"APP accepts lowercase app-101", "APP", "app-101", "", 101, true},
		{"APP trims whitespace", " app ", "  APP-101  ", "", 101, true},
		{"APP accepts numeric ID", "APP", "101", "", 101, true},
		{"APP accepts UUID", "APP", sampleUUID, sampleUUID, 0, true},
		{"APP rejects foreign prefix OTHER-101", "APP", "OTHER-101", "", 0, false},
		{"APP rejects VRN-101", "APP", "VRN-101", "", 0, false},
		{"VRN accepts VRN-101", "VRN", "VRN-101", "", 101, true},
		{"empty prefix defaults to VRN", "", "vrn-101", "", 101, true},
		{"VRN accepts numeric ID", "VRN", "101", "", 101, true},
		{"VRN accepts UUID", "VRN", sampleUUID, sampleUUID, 0, true},
		{"VRN rejects APP-101", "VRN", "APP-101", "", 0, false},
		{"rejects whitespace only", "APP", "   ", "", 0, false},
		{"rejects zero", "APP", "0", "", 0, false},
		{"rejects negative number", "APP", "-101", "", 0, false},
		{"rejects leading zero numeric", "APP", "0101", "", 0, false},
		{"rejects plus signed numeric", "APP", "+101", "", 0, false},
		{"rejects APP-0", "APP", "APP-0", "", 0, false},
		{"rejects APP-0101", "APP", "APP-0101", "", 0, false},
		{"rejects int32 overflow", "APP", "APP-9999999999999", "", 0, false},
		{"rejects garbage", "APP", "not-a-task", "", 0, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotID, gotNum, gotOK := parseTaskDetailIDWithPrefix(tc.raw, tc.prefix)
			if gotOK != tc.wantOK || gotID != tc.wantID || gotNum != tc.wantNumber {
				t.Fatalf("parseTaskDetailIDWithPrefix(%q, %q) = (%q, %d, %v), want (%q, %d, %v)",
					tc.raw, tc.prefix, gotID, gotNum, gotOK, tc.wantID, tc.wantNumber, tc.wantOK)
			}
		})
	}
}

type stubDetailSource struct {
	taskCalls      int
	lastTaskID     string
	lastTaskNumber int32
	taskRaw        json.RawMessage
	reviewTaskID   string
	reviewTaskNum  int32
	reviewRaw      json.RawMessage
}

func (s *stubDetailSource) ReadTaskDetail(_ context.Context, taskID string, taskNumber int32) (int64, json.RawMessage, error) {
	s.taskCalls++
	s.lastTaskID = taskID
	s.lastTaskNumber = taskNumber
	if len(s.taskRaw) == 0 {
		return 0, nil, pgx.ErrNoRows
	}
	return 7, s.taskRaw, nil
}

func (*stubDetailSource) ReadLetterDetail(context.Context, int64) (int64, json.RawMessage, error) {
	return 0, nil, pgx.ErrNoRows
}

func (s *stubDetailSource) ReadReviewDetail(_ context.Context, _ int64) (int64, string, int32, json.RawMessage, error) {
	return 7, s.reviewTaskID, s.reviewTaskNum, s.reviewRaw, nil
}

func TestReadTaskAndReviewDetailRespectProjectPrefix(t *testing.T) {
	const sampleUUID = "11111111-2222-3333-4444-555555555555"
	detailStub := &stubDetailSource{
		taskRaw: json.RawMessage(`{"id":"11111111-2222-3333-4444-555555555555","number":101,"title":"Sample","superseded_by":"VRN-102","parts":[{"key":"R1","state":"missing","inputs":[{"task_id":"22222222-2222-3333-4444-555555555555","task":"VRN-102","part":"R1"}]}]}`),
		reviewTaskID:  sampleUUID,
		reviewTaskNum: 101,
		reviewRaw:     json.RawMessage(`{"id":55,"key":"R1"}`),
	}
	api := API[any]{
		State: State{
			Source: taskPrefixStateSource{
				policy: reviewpolicy.RiskPolicy{Project: reviewpolicy.ProjectConfig{TaskPrefix: "APP"}},
			},
			Enricher: &passThroughEnricher{},
		},
		Detail: detailStub,
	}
	opCtx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})

	for _, badRef := range []string{"VRN-101", "OTHER-101", "APP-0"} {
		_, err := api.readTaskDetail(opCtx, badRef)
		var statusErr huma.StatusError
		if !errors.As(err, &statusErr) || statusErr.GetStatus() != http.StatusNotFound {
			t.Fatalf("readTaskDetail(%q): expected 404, got %v", badRef, err)
		}
	}
	if detailStub.taskCalls != 0 {
		t.Fatalf("expected 0 DB calls for rejected prefixes, got %d", detailStub.taskCalls)
	}

	for _, tc := range []struct {
		ref    string
		wantID string
		wantN  int32
	}{
		{ref: "APP-101", wantN: 101},
		{ref: "app-101", wantN: 101},
		{ref: "101", wantN: 101},
		{ref: sampleUUID, wantID: sampleUUID},
	} {
		resp, err := api.readTaskDetail(opCtx, tc.ref)
		if err != nil {
			t.Fatalf("readTaskDetail(%q): %v", tc.ref, err)
		}
		if detailStub.lastTaskID != tc.wantID || detailStub.lastTaskNumber != tc.wantN {
			t.Fatalf("readTaskDetail(%q) forwarded (%q, %d), want (%q, %d)",
				tc.ref, detailStub.lastTaskID, detailStub.lastTaskNumber, tc.wantID, tc.wantN)
		}
		var task deskclient.Task
		if err := json.Unmarshal(resp.Task, &task); err != nil {
			t.Fatalf("unmarshal task detail: %v", err)
		}
		if task.SupersededBy != "APP-102" || len(task.Parts) != 1 || len(task.Parts[0].Inputs) != 1 || task.Parts[0].Inputs[0].Task != "APP-102" {
			t.Fatalf("expected task detail links rewritten to APP-102, got superseded_by=%q parts=%+v", task.SupersededBy, task.Parts)
		}
	}

	revResp, err := api.readReviewDetail(opCtx, "55")
	if err != nil {
		t.Fatalf("readReviewDetail: %v", err)
	}
	if revResp.Task != "APP-101" {
		t.Fatalf("expected review detail task=APP-101, got %q", revResp.Task)
	}
}

type prefixLinksTestSource struct {
	policy     reviewpolicy.RiskPolicy
	fullRaw    json.RawMessage
	summaryRaw json.RawMessage
}

func (s prefixLinksTestSource) ReadRawState(context.Context) (json.RawMessage, error) {
	return s.fullRaw, nil
}
func (s prefixLinksTestSource) Metadata(context.Context) StateSnapshot { return StateSnapshot{} }
func (s prefixLinksTestSource) Integrations(context.Context, json.RawMessage) []gitcheck.Integration {
	return nil
}
func (s prefixLinksTestSource) RiskPolicy() reviewpolicy.RiskPolicy { return s.policy }

type prefixLinksSummarySource struct {
	prefixLinksTestSource
}

func (s prefixLinksSummarySource) ReadSummaryRawState(context.Context, StateOptions) (json.RawMessage, error) {
	return s.summaryRaw, nil
}

func prefixLinksFixturePayload(includeSpec bool) json.RawMessage {
	history := `[{"id":10,"plan":1}]`
	if includeSpec {
		history = `[{"id":10,"plan":1,"spec":"BULKY_SPEC"}]`
	}
	return json.RawMessage(`{"rev":15,"tasks":[` +
		`{"id":"t-100","number":100,"title":"Consumer","kind":"work","state":"results_due","superseded_by":"VRN-101","superseded_by_number":101,` +
		`"parts":[{"key":"R1","state":"missing","inputs":[{"task_id":"t-101","task":"VRN-101","task_number":101,"title":"Target","part":"R1"}],` +
		`"input_check":{"id":9,"plan":1,"part":"R1","status":"pending","is_latest":true,"inputs":[{"task_id":"t-101","task":"VRN-101","title":"Target","part":"R1"}]}}],` +
		`"input_checks":[{"id":9,"plan":1,"part":"R1","status":"pending","is_latest":true,"inputs":[{"task_id":"t-101","task":"VRN-101","title":"Target","part":"R1"}]}],` +
		`"history":` + history + `},` +
		`{"id":"t-101","number":101,"title":"Target","kind":"work","state":"results_due","superseded_by":null,"superseded_by_number":null,"parts":[{"key":"R1","state":"accepted"}]},` +
		`{"id":"t-102","number":102,"title":"Legacy","kind":"work","state":"results_due","superseded_by":"VRN-101","parts":[{"key":"R1","state":"missing","inputs":[{"task_id":"t-101","task":"VRN-101","title":"Target","part":"R1"}]}]},` +
		`{"id":"t-103","number":103,"title":"RawRef","kind":"work","state":"superseded","closed_status":"superseded","superseded_by":"external-ref","superseded_by_number":null}` +
		`],"letters":[],"sources":[]}`)
}

func decodeClientSnapshot(t *testing.T, label string, snap StateSnapshot) deskclient.State {
	t.Helper()
	encoded, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("%s marshal: %v", label, err)
	}
	var cs deskclient.State
	if err := json.Unmarshal(encoded, &cs); err != nil {
		t.Fatalf("%s unmarshal deskclient.State: %v", label, err)
	}
	return cs
}

func assertClientPrefixLinks(t *testing.T, label string, cs deskclient.State, wantPrefix, wantTarget string) {
	t.Helper()
	if cs.TaskPrefix != wantPrefix {
		t.Fatalf("%s: task_prefix=%q want %q", label, cs.TaskPrefix, wantPrefix)
	}
	for _, idx := range []int{0, 2} {
		tk := cs.Data.Tasks[idx]
		if tk.SupersededBy != wantTarget {
			t.Fatalf("%s task[%d]: superseded_by=%q want %q", label, idx, tk.SupersededBy, wantTarget)
		}
		found, err := cs.Lookup(tk.SupersededBy)
		if err != nil || found.Number != 101 || found.Key() != wantTarget {
			t.Fatalf("%s task[%d]: Lookup(%q) = (%s,%d,%v), want %s", label, idx, tk.SupersededBy, found.Key(), found.Number, err, wantTarget)
		}
		gotIn := tk.Parts[0].Inputs[0].Task
		if gotIn != wantTarget {
			t.Fatalf("%s task[%d]: inputs[0].task=%q want %q", label, idx, gotIn, wantTarget)
		}
		foundIn, err := cs.Lookup(gotIn)
		if err != nil || foundIn.Number != 101 || foundIn.Key() != wantTarget {
			t.Fatalf("%s task[%d]: Lookup(input %q) = (%s,%d,%v), want %s", label, idx, gotIn, foundIn.Key(), foundIn.Number, err, wantTarget)
		}
	}
	if got := cs.Data.Tasks[0].Parts[0].InputCheck.Inputs[0].Task; got != wantTarget {
		t.Fatalf("%s: part.input_check.inputs[0].task=%q want %q", label, got, wantTarget)
	}
	if got := cs.Data.Tasks[0].InputChecks[0].Inputs[0].Task; got != wantTarget {
		t.Fatalf("%s: task.input_checks[0].inputs[0].task=%q want %q", label, got, wantTarget)
	}
	if got := cs.Data.Tasks[3].SupersededBy; got != "external-ref" {
		t.Fatalf("%s: expected raw superseded_by preserved, got %q", label, got)
	}
}

func assertProjectionLinkParity(t *testing.T, full, summarySQL, summaryGo deskclient.State) {
	t.Helper()
	for _, idx := range []int{0, 2, 3} {
		if full.Data.Tasks[idx].SupersededBy != summarySQL.Data.Tasks[idx].SupersededBy ||
			full.Data.Tasks[idx].SupersededBy != summaryGo.Data.Tasks[idx].SupersededBy {
			t.Fatalf("superseded_by mismatch for task[%d]: full=%q summarySQL=%q summaryGo=%q",
				idx, full.Data.Tasks[idx].SupersededBy, summarySQL.Data.Tasks[idx].SupersededBy, summaryGo.Data.Tasks[idx].SupersededBy)
		}
	}
	for _, idx := range []int{0, 2} {
		fIn := full.Data.Tasks[idx].Parts[0].Inputs[0].Task
		sSQL := summarySQL.Data.Tasks[idx].Parts[0].Inputs[0].Task
		sGo := summaryGo.Data.Tasks[idx].Parts[0].Inputs[0].Task
		if fIn != sSQL || fIn != sGo {
			t.Fatalf("inputs[0].task mismatch for task[%d]: full=%q summarySQL=%q summaryGo=%q", idx, fIn, sSQL, sGo)
		}
	}
}

func TestSnapshotFormatsPrefixLinksAcrossFullAndSummaryProjections(t *testing.T) {
	opCtx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})
	summaryOpts := StateOptions{Mode: StateModeSummary, ClosedLimit: -1, IncludeSources: false}

	for _, tc := range []struct {
		name       string
		taskPrefix string
		wantPrefix string
	}{
		{"custom APP prefix", "APP", "APP"},
		{"default VRN prefix", "", "VRN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantTarget := tc.wantPrefix + "-101"
			baseSource := prefixLinksTestSource{
				policy:     reviewpolicy.RiskPolicy{Project: reviewpolicy.ProjectConfig{TaskPrefix: tc.taskPrefix}},
				fullRaw:    prefixLinksFixturePayload(true),
				summaryRaw: prefixLinksFixturePayload(false),
			}
			fullSnap, err := (State{Source: baseSource, Enricher: &passThroughEnricher{}}).SnapshotWithOptions(opCtx, DefaultStateOptions())
			if err != nil {
				t.Fatalf("full snapshot: %v", err)
			}
			summarySQLSnap, err := (State{Source: prefixLinksSummarySource{baseSource}, Enricher: &passThroughEnricher{}}).SnapshotWithOptions(opCtx, summaryOpts)
			if err != nil {
				t.Fatalf("summary SQL snapshot: %v", err)
			}
			summaryGoSnap, err := (State{Source: baseSource, Enricher: &passThroughEnricher{}}).SnapshotWithOptions(opCtx, summaryOpts)
			if err != nil {
				t.Fatalf("summary Go snapshot: %v", err)
			}

			fullClient := decodeClientSnapshot(t, "full", fullSnap)
			summarySQLClient := decodeClientSnapshot(t, "summarySQL", summarySQLSnap)
			summaryGoClient := decodeClientSnapshot(t, "summaryGo", summaryGoSnap)

			assertClientPrefixLinks(t, "full", fullClient, tc.wantPrefix, wantTarget)
			assertClientPrefixLinks(t, "summarySQL", summarySQLClient, tc.wantPrefix, wantTarget)
			assertClientPrefixLinks(t, "summaryGo", summaryGoClient, tc.wantPrefix, wantTarget)
			assertProjectionLinkParity(t, fullClient, summarySQLClient, summaryGoClient)
		})
	}
}

func TestStateSQLAndSummarySQLProjectTaskLinkNumbersSymmetrically(t *testing.T) {
	fullBytes, err := os.ReadFile(filepath.Join("..", "..", "state.sql"))
	if err != nil {
		t.Fatalf("read state.sql: %v", err)
	}
	summaryBytes, err := os.ReadFile(filepath.Join("..", "..", "state_summary.sql"))
	if err != nil {
		t.Fatalf("read state_summary.sql: %v", err)
	}
	checks := []struct {
		name string
		sql  string
		want []string
	}{
		{
			name: "state.sql",
			sql:  string(fullBytes),
			want: []string{
				"SELECT si.number AS superseded_by_number,",
				"LEFT JOIN item si ON si.task_id = CASE WHEN pg_input_is_valid(t.superseded_by_task, 'uuid') THEN t.superseded_by_task::uuid END",
				"'task_id',pi.input_task_id,'task','VRN-'||ii.number,'task_number',ii.number,'title',it.title,'part',pi.input_part,",
			},
		},
		{
			name: "state_summary.sql",
			sql:  string(summaryBytes),
			want: []string{
				"SELECT si.number AS superseded_by_number,",
				"LEFT JOIN item si ON si.task_id = CASE WHEN pg_input_is_valid(st.superseded_by_task, 'uuid') THEN st.superseded_by_task::uuid END",
				"'task_id',pi.input_task_id,'task','VRN-'||ii.number,'task_number',ii.number,'title',it.title,'part',pi.input_part,",
			},
		},
	}
	for _, c := range checks {
		for _, fragment := range c.want {
			if !strings.Contains(c.sql, fragment) {
				t.Fatalf("%s missing expected projection fragment: %s", c.name, fragment)
			}
		}
	}
}
