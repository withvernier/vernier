package coord

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestPromptPartContextFallback(t *testing.T) {
	data := json.RawMessage(`{"rev":42,"tasks":[{"id":"task","parts":[{"key":" R1 ","text":" criterion ","reason":" retry ","required_checks":["check"]}]}]}`)
	for _, tc := range []struct {
		name       string
		raw        json.RawMessage
		task, part string
		want       PromptPartContext
	}{
		{"malformed", json.RawMessage(`{`), "task", "r1", PromptPartContext{}},
		{"different task", data, "other", "R1", PromptPartContext{DeskRev: 42}},
		{"different part", data, "task", "R2", PromptPartContext{DeskRev: 42}},
		{"normalized", data, " task ", " r1 ", PromptPartContext{DeskRev: 42, Criterion: "criterion", ReturnReason: "retry", RequiredChecks: []string{"check"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ExtractPromptPartContext(tc.raw, tc.task, tc.part); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
