package agentcli

import (
	"testing"
	"vernier/internal/openspec"
)

func TestReflexionObservationOutput(t *testing.T) {
	report := openspec.ReflexionReport{OK: true, Diagnostics: []openspec.ReflexionDiagnostic{{Component: "web", Reason: "parse_error", Path: "x.ts"}}}
	for _, full := range []bool{false, true} {
		out := formatReflexionOutput(openspec.Architecture{}, report, true, full)
		if got, ok := out["diagnostics"].([]openspec.ReflexionDiagnostic); !ok || len(got) != 1 || got[0] != report.Diagnostics[0] {
			t.Fatal(out)
		}
	}
}
