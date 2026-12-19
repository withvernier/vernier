package agentcli

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
)

func TestCodeImpactRiskpathAndForwardHorizon(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	const risk = "internal/desk/riskpath/paths.go"
	const horizon = "web/src/lib/reality-graph/forward-horizon.ts"
	out := runCodeCLI(t, "impact", risk, horizon, "-dir", root)
	writes := impactRows(t, out, "write_candidates")
	if got := impactRowPaths(writes); !slices.Equal(got, []string{risk, horizon}) {
		t.Fatalf("unexpected write scope: %v", got)
	}
	read := impactRows(t, out, "read_context")
	assertImpactRow(t, read, "internal/desk/reviewpolicy/risk.go", "go_import_reference")
	assertImpactRow(t, read, "web/src/lib/reality-graph.ts", "ts_reexport")
	assertImpactRow(t, read, "web/src/features/desk/sliding/use-desk-connections.ts", "ts_import_binding")
	tests := impactRows(t, out, "verification_targets")
	assertImpactRow(t, tests, "internal/desk/riskpath/paths_test.go", "go_package_reference")
	assertImpactRow(t, tests, "web/test/reality-graph.test.ts", "ts_import_binding")
	contracts := impactRows(t, out, "contract_dependencies")
	assertImpactRow(t, contracts, "openspec/specs/mail/spec.md", "spec_test")
	assertImpactRow(t, contracts, "docs/adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md", "adr_path_reference")
	adrs := impactRows(t, out, "adrs")
	allADRs, err := filepath.Glob(filepath.Join(root, "docs", "adr", "ADR-*.md"))
	if err != nil {
		t.Fatal(err)
	}
	if len(adrs) >= len(allADRs) || slices.Contains(impactRowPaths(adrs), "docs/adr/ADR-0018-vernier-rebrand.md") {
		t.Fatalf("impact included unrelated ADRs: %+v", adrs)
	}
	for _, key := range []string{"targets", "target_symbols", "impacted_files", "impacted_tests", "recommended_paths", "coverage", "c4_components", "specs"} {
		if _, ok := out[key]; !ok {
			t.Errorf("impact omitted existing field %s", key)
		}
	}
}

func TestCodeImpactContractsIgnoreBodyKeywordMatches(t *testing.T) {
	root := setupPolyglotCodeRepo(t)
	writeRepoFiles(t, root, map[string]string{
		"docs/adr/ADR-0002-unrelated.md": "---\nstatus: accepted\naffects_c4: [billing-go]\ncapabilities: [billing-core]\n---\n# Unrelated\n\nText mentions orders-java and orders-api.\n",
	})
	out := runCodeCLI(t, "impact", "service/src/main/java/ru/OrderService.java", "-dir", root)
	adrs := impactRows(t, out, "adrs")
	if got := impactRowPaths(adrs); !slices.Equal(got, []string{"docs/adr/ADR-0001-orders-spring.md"}) {
		t.Fatalf("unexpected ADR links: %v", got)
	}
}

func impactRows(t *testing.T, out map[string]any, field string) []map[string]any {
	t.Helper()
	raw, ok := out[field].([]any)
	if !ok {
		t.Fatalf("missing impact array %s: %v", field, out[field])
	}
	rows := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		row, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("invalid %s entry %v", field, item)
		}
		rows = append(rows, row)
	}
	return rows
}

func impactRowPaths(rows []map[string]any) []string {
	var paths []string
	for _, row := range rows {
		paths = append(paths, fmt.Sprint(row["path"]))
	}
	return paths
}

func assertImpactRow(t *testing.T, rows []map[string]any, path, kind string) {
	t.Helper()
	for _, row := range rows {
		if row["path"] == path && row["kind"] == kind {
			return
		}
	}
	t.Fatalf("missing %s evidence for %s", kind, path)
}
