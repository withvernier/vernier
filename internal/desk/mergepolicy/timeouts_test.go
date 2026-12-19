package mergepolicy

import (
	"testing"
	"time"
)

func TestMergeTimeoutPolicy(t *testing.T) {
	p, err := Parse([]byte(`{"$limits":{"checks_sec":600},"*":"go test","derived_artifacts":[{"triggers":["a"],"outputs":["b"],"command":"build","timeout_sec":60}]}`))
	if err != nil || p.ChecksTimeout.Duration() != 10*time.Minute || p.DerivedArtifacts[0].TimeoutSec.Duration() != time.Minute || len(p.Checks) != 1 {
		t.Fatal(p, err)
	}
	for _, raw := range []string{
		`{"$limits":{"checks_sec":3}}`, `{"$limits":{"checks_sec":0},"*":"true"}`, `{"$limits":{"checks_sec":3601},"*":"true"}`,
		`{"$limits":{"checks_sec":12,"typo":1},"*":"true"}`, `{"$limits":{},"*":"true"}`,
		`{"derived_artifacts":[{"triggers":["a"],"outputs":["b"],"command":"build","timeout_sec":null}]}`,
	} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Error(raw)
		}
	}
}
