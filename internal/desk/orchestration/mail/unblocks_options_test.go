package mail_test

import (
	"encoding/json"
	"testing"
	"vernier/internal/desk/orchestration/mail"

	"github.com/google/go-cmp/cmp"
)

func TestUnblocksOptionReasons(t *testing.T) {
	snap := mail.UnblockSnapshot{
		Tasks: []mail.UnblockTask{
			{ID: "a", Kind: "work", Number: 20},
			{ID: "b", Kind: "work", Number: 3},
			{ID: "c", Kind: "work", Number: 1},
		},
		Letters: []mail.UnblockLetter{
			{ID: 1, Task: "a", Options: []string{"one", "two"}, Impacts: []QuestionImpact{
				{Task: "a", Option: "two", Reason: "alternate"},
				{Task: "a", Reason: "common"},
				{Task: "a", Option: "one"},
				{Task: "b"}, {Task: "c"},
			}},
			{ID: 2, Task: "c", Options: []string{"other"}},
		},
	}
	data, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	got := mail.ComputeUnblocks(data)
	first := []UnblockedTask{
		{Task: "VRN-3", TaskID: "b", Reason: "Ждёт ответа на уточнение"},
		{Task: "VRN-20", TaskID: "a", Reason: "common"},
	}
	second := []UnblockedTask{first[0], {Task: "VRN-20", TaskID: "a", Reason: "alternate"}}
	want := map[string]DecisionUnblocks{
		"msg-1": {Count: 2, DependsOnOption: true, Tasks: first, ByOption: []OptionUnblocks{
			{Option: "one", Count: 2, Tasks: first},
			{Option: "two", Count: 2, Tasks: second},
		}},
		"msg-2": {Tasks: []UnblockedTask{}},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("unblocks (-want +got):\n%s", diff)
	}
}

func TestUnblocksOptionUnion(t *testing.T) {
	got := mail.ComputeUnblocks(json.RawMessage(`{
  "tasks":[{"id":"a","kind":"work","number":4},{"id":"b","kind":"work","number":4}],
  "letters":[{"id":7,"task":"b","options":["one","two"],"impacts":[
   {"task":"b","option":"one"},{"task":"a","option":"two"}
  ]}]
 }`))["msg-7"]
	if got.Count != 1 || !got.DependsOnOption || len(got.Tasks) != 2 || got.Tasks[0].TaskID != "a" || got.Tasks[1].TaskID != "b" {
		t.Fatalf("want maximum of one with a sorted union of two: %+v", got)
	}
}
