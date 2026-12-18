package openspec

import (
	"slices"
	"testing"
)

func TestTSFileCycles(t *testing.T) {
	for _, tc := range []struct {
		name, tail string
		want       []string
		partial    bool
	}{
		{"open", "export const x=1", nil, false},
		{"closed", `import "./one"`, []string{"a/one.ts:1", "b/main.ts:1", "a/two.ts:1", "a/one.ts"}, false},
		{"type", `import type {X} from "./one"`, nil, false},
		{"named type", `export {type X} from "./one"`, nil, false},
		{"dynamic", `import("./one"); require("./one")`, nil, false},
		{"gap", `import "./absent"`, nil, true},
		{"shortest", `import "./one"; import "../b/main"`, []string{"a/two.ts:1", "b/main.ts:1", "a/two.ts"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeTestFiles(t, dir, map[string]string{
				"a/one.ts": `import {type T,v} from "../b/main";
import type {T} from "../b/main";
export type {X} from "../b/main";
import {type X,type Y} from "../b/main";
export {type K} from "../b/main";
import("../b/main");`,
				"b/main.ts": `export {type X, y} from "../a/two";`,
				"a/two.ts":  tc.tail,
			})
			r, err := CheckReflexion(dir, Architecture{Components: []Component{{ID: "a", Code: []string{"a"}}, {ID: "b", Code: []string{"b"}}}, Relations: []Relation{{From: "a", To: "b", Via: "import"}}})
			if err != nil || len(r.Convergences) != 1 || len(r.Divergences) != 1 {
				t.Fatal(err, r)
			}
			wantValues := 1
			if tc.name == "shortest" {
				wantValues++
			}
			ev := r.Convergences[0].TypeScript
			if ev == nil || !ev.Checked || ev.Types != 4 || ev.Values != wantValues || ev.Partial != tc.partial || !slices.Equal(ev.Cycle, tc.want) {
				t.Fatalf("forward %+v", ev)
			}
			back := r.Divergences[0].TypeScript
			if back == nil || back.Values != 1 || len(back.Cycle) != len(tc.want) {
				t.Fatalf("reverse %+v", back)
			}
		})
	}
}
