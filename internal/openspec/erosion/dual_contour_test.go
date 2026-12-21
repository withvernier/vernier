package erosion

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func makeGoModule(pkg, fnPrefix string, lines int) string {
	var b strings.Builder
	varName := strings.ToLower(fnPrefix) + "Val"
	fmt.Fprintf(&b, "package %s\n\nfunc %s(%s int) int {\n", pkg, fnPrefix, varName)
	bodyLines := max(lines-5, 1)
	for i := range bodyLines {
		fmt.Fprintf(&b, "\t%s += %d\n", varName, i+1)
	}
	fmt.Fprintf(&b, "\treturn %s\n}\n", varName)
	return b.String()
}

func makeTSModule(prefix string, lines int) string {
	var b strings.Builder
	for i := range lines {
		fmt.Fprintf(&b, "export const %sStep%d = (n: number) => n + %d;\n", prefix, i+1, i+1)
	}
	return b.String()
}

func makeLargeGoModule(pkg, fnPrefix string, totalLines int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "package %s\n", pkg)
	current := 1
	fnIdx := 0
	for current+24 <= totalLines {
		fnIdx++
		varName := fmt.Sprintf("%sAcc%d", strings.ToLower(fnPrefix), fnIdx)
		fmt.Fprintf(&b, "\nfunc %s%d(%s int) int {\n", fnPrefix, fnIdx, varName)
		for i := range 20 {
			fmt.Fprintf(&b, "\t%s += %d\n", varName, fnIdx*31+i+1)
		}
		fmt.Fprintf(&b, "\treturn %s\n}\n", varName)
		current += 24
	}
	for current < totalLines {
		b.WriteString("// pad\n")
		current++
	}
	return b.String()
}

func makeMicroGoFile(pkg, fnName string, totalLines int) string {
	var b strings.Builder
	varName := strings.ToLower(fnName) + "Acc"
	fmt.Fprintf(&b, "package %s\n\nfunc %s(%s int) int {\n", pkg, fnName, varName)
	pad := max(totalLines-5, 1)
	for i := range pad {
		fmt.Fprintf(&b, "\t%s += %d\n", varName, i+1)
	}
	fmt.Fprintf(&b, "\treturn %s\n}\n", varName)
	return b.String()
}

func TestDualContourCleanRepoLowRisk(t *testing.T) {
	fsys := fstest.MapFS{
		"pkg/orders/service.go":    {Data: []byte(makeGoModule("orders", "ProcessOrder", 75))},
		"pkg/orders/pricing.go":    {Data: []byte(makeGoModule("orders", "CalcPrice", 80))},
		"pkg/billing/invoice.go":   {Data: []byte(makeGoModule("billing", "BuildInvoice", 70))},
		"pkg/billing/ledger.go":    {Data: []byte(makeGoModule("billing", "RecordEntry", 65))},
		"web/src/checkout/view.ts": {Data: []byte(makeTSModule("checkout", 45))},
	}

	rep, err := CheckErosionFS(fsys, DefaultErosionBudget())
	if err != nil {
		t.Fatalf("CheckErosionFS: %v", err)
	}
	if !rep.OK {
		t.Fatalf("expected OK=true, got violations=%+v", rep.Violations)
	}
	if rep.DualContour == nil {
		t.Fatalf("expected non-nil DualContour summary")
	}
	if rep.DualContour.AgentRisk.Level != RiskLevelLow {
		t.Fatalf("AgentRisk.Level = %q, want %q (%+v)", rep.DualContour.AgentRisk.Level, RiskLevelLow, rep.DualContour.AgentRisk)
	}
	if rep.DualContour.AgentRisk.DeepNestingFiles != 0 || rep.DualContour.AgentRisk.NearLimitFiles != 0 {
		t.Fatalf("unexpected agent risk counts: %+v", rep.DualContour.AgentRisk)
	}
	if rep.DualContour.HumanRisk.Level != RiskLevelLow {
		t.Fatalf("HumanRisk.Level = %q, want %q (%+v)", rep.DualContour.HumanRisk.Level, RiskLevelLow, rep.DualContour.HumanRisk)
	}
	if rep.DualContour.HumanRisk.MicroFilesCount != 0 || len(rep.DualContour.HumanRisk.OverFragmentedDirs) != 0 || rep.DualContour.HumanRisk.FragmentationRatio != 0 {
		t.Fatalf("expected zero human fragmentation on clean repo, got %+v", rep.DualContour.HumanRisk)
	}
}

func TestDualContourOverFragmentationAndNonBlocking(t *testing.T) {
	fsys := fstest.MapFS{
		"pkg/sliced/a.go": {Data: []byte(makeMicroGoFile("sliced", "Alpha", 15))},
		"pkg/sliced/b.go": {Data: []byte(makeMicroGoFile("sliced", "Beta", 15))},
		"pkg/sliced/c.go": {Data: []byte(makeMicroGoFile("sliced", "Gamma", 15))},
		"pkg/sliced/d.go": {Data: []byte(makeMicroGoFile("sliced", "Delta", 15))},
		"pkg/sliced/e.go": {Data: []byte(makeMicroGoFile("sliced", "Epsilon", 15))},
		"pkg/sliced/f.go": {Data: []byte(makeMicroGoFile("sliced", "Zeta", 15))},
	}

	rep, err := CheckErosionFS(fsys, DefaultErosionBudget())
	if err != nil {
		t.Fatalf("CheckErosionFS: %v", err)
	}
	if !rep.OK || len(rep.Violations) != 0 {
		t.Fatalf("DualContour must be non-blocking: ok=%v violations=%+v", rep.OK, rep.Violations)
	}
	if rep.DualContour == nil {
		t.Fatalf("expected non-nil DualContour")
	}
	hr := rep.DualContour.HumanRisk
	if hr.MicroFilesCount != 6 {
		t.Fatalf("MicroFilesCount = %d, want 6", hr.MicroFilesCount)
	}
	if hr.FragmentationRatio != 1 {
		t.Fatalf("FragmentationRatio = %v, want 1", hr.FragmentationRatio)
	}
	if hr.Level != RiskLevelHigh {
		t.Fatalf("HumanRisk.Level = %q, want %q", hr.Level, RiskLevelHigh)
	}
	if len(hr.OverFragmentedDirs) != 1 {
		t.Fatalf("expected 1 over-fragmented dir, got %+v", hr.OverFragmentedDirs)
	}
	spot := hr.OverFragmentedDirs[0]
	if spot.Dir != "pkg/sliced" || spot.FileCount != 6 || spot.MicroFileCount != 6 || spot.MedianLines != 15 {
		t.Fatalf("unexpected fragmentation hotspot: %+v", spot)
	}

	// Add enough normal files so fragmentation_ratio drops below high threshold -> elevated.
	for i := range 10 {
		fsys[fmt.Sprintf("pkg/core/mod%d.go", i)] = &fstest.MapFile{
			Data: []byte(makeGoModule("core", fmt.Sprintf("Work%d", i), 70)),
		}
	}
	mixedRep, err := CheckErosionFS(fsys, DefaultErosionBudget())
	if err != nil {
		t.Fatalf("CheckErosionFS(mixed): %v", err)
	}
	if !mixedRep.OK {
		t.Fatalf("mixed repo must remain OK=true")
	}
	if mixedRep.DualContour.HumanRisk.Level != RiskLevelElevated {
		t.Fatalf("mixed HumanRisk.Level = %q, want %q (%+v)", mixedRep.DualContour.HumanRisk.Level, RiskLevelElevated, mixedRep.DualContour.HumanRisk)
	}
}

func TestDualContourMicroFileExemptions(t *testing.T) {
	fsys := fstest.MapFS{
		"pkg/exempt/doc.go":     {Data: []byte("// Package exempt documents helpers.\npackage exempt\n")},
		"pkg/exempt/embed.go":   {Data: []byte("package exempt\n\nvar Embedded string\n")},
		"pkg/exempt/main.go":    {Data: []byte("package main\n\nfunc main() {}\n")},
		"pkg/exempt/index.ts":   {Data: []byte("export const ready = true;\n")},
		"pkg/exempt/types.ts":   {Data: []byte("export type ID = string;\n")},
		"pkg/exempt/a_test.go":  {Data: []byte(makeMicroGoFile("exempt", "TestA", 12))},
		"pkg/exempt/b_test.go":  {Data: []byte(makeMicroGoFile("exempt", "TestB", 12))},
		"pkg/exempt/c_test.go":  {Data: []byte(makeMicroGoFile("exempt", "TestC", 12))},
		"pkg/exempt/d_test.go":  {Data: []byte(makeMicroGoFile("exempt", "TestD", 12))},
		"pkg/exempt/gen.go":     {Data: []byte("// Code generated by mockgen. DO NOT EDIT.\npackage exempt\n\nfunc Gen() {}\n")},
		"pkg/exempt/service.go": {Data: []byte(makeGoModule("exempt", "Serve", 60))},
	}

	rep, err := CheckErosionFS(fsys, DefaultErosionBudget())
	if err != nil {
		t.Fatalf("CheckErosionFS: %v", err)
	}
	if !rep.OK {
		t.Fatalf("expected OK=true, got violations=%+v", rep.Violations)
	}
	hr := rep.DualContour.HumanRisk
	if hr.MicroFilesCount != 0 {
		t.Fatalf("exempt and test files must not count as micro-files: got %d (%+v)", hr.MicroFilesCount, hr)
	}
	if len(hr.OverFragmentedDirs) != 0 {
		t.Fatalf("exempt and test files must not trigger over_fragmented_dirs: got %+v", hr.OverFragmentedDirs)
	}
	if hr.Level != RiskLevelLow {
		t.Fatalf("HumanRisk.Level = %q, want %q", hr.Level, RiskLevelLow)
	}
}

func TestDualContourAgentRiskSignalsAndNonBlocking(t *testing.T) {
	deepGo := `package deep

func nestedThree(items []int) int {
	total := 0
	if len(items) > 0 {
		for _, v := range items {
			if v > 0 {
				total += v
			}
		}
	}
	return total
}
`
	fsys := fstest.MapFS{
		"pkg/deep/one.go": {Data: []byte(deepGo)},
		"pkg/big/big1.go": {Data: []byte(makeLargeGoModule("big", "StepA", 550))},
	}

	budget := DefaultErosionBudget()
	budget.MaxNesting = 4

	rep, err := CheckErosionFS(fsys, budget)
	if err != nil {
		t.Fatalf("CheckErosionFS: %v", err)
	}
	if !rep.OK || len(rep.Violations) != 0 {
		t.Fatalf("near-limit and max_nesting-1 must remain non-blocking: ok=%v violations=%+v", rep.OK, rep.Violations)
	}
	ar := rep.DualContour.AgentRisk
	if ar.DeepNestingFiles != 1 {
		t.Fatalf("DeepNestingFiles = %d, want 1", ar.DeepNestingFiles)
	}
	if ar.NearLimitFiles != 1 {
		t.Fatalf("NearLimitFiles = %d, want 1", ar.NearLimitFiles)
	}
	if ar.Level != RiskLevelElevated {
		t.Fatalf("AgentRisk.Level = %q, want %q", ar.Level, RiskLevelElevated)
	}

	// Adding two more near-limit files raises AgentRisk.Level to high while staying OK=true.
	fsys["pkg/big/big2.go"] = &fstest.MapFile{Data: []byte(makeLargeGoModule("big", "StepB", 545))}
	fsys["pkg/big/big3.go"] = &fstest.MapFile{Data: []byte(makeLargeGoModule("big", "StepC", 560))}
	highRep, err := CheckErosionFS(fsys, budget)
	if err != nil {
		t.Fatalf("CheckErosionFS(high): %v", err)
	}
	if !highRep.OK {
		t.Fatalf("expected OK=true even with high non-blocking AgentRisk: violations=%+v", highRep.Violations)
	}
	if highRep.DualContour.AgentRisk.NearLimitFiles != 3 || highRep.DualContour.AgentRisk.Level != RiskLevelHigh {
		t.Fatalf("expected NearLimitFiles=3 and Level=high, got %+v", highRep.DualContour.AgentRisk)
	}
}

func TestDualContourAntiFragmentationPolicyAndJSON(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".vernier"), 0o700); err != nil {
		t.Fatal(err)
	}

	validYAML := `version: 1
profile: standard
erosion:
  anti_fragmentation:
    micro_file_lines: 30
    min_dir_files: 3
    dir_median_lines: 32
    dir_micro_share: 0.6
    micro_file_max_funcs: 1
`
	if err := os.WriteFile(filepath.Join(dir, ".vernier", "policy.yaml"), []byte(validYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	budget, err := ProjectErosionBudget(dir)
	if err != nil {
		t.Fatalf("ProjectErosionBudget(valid): %v", err)
	}
	wantAF := AntiFragmentationBudget{
		MicroFileLines:    30,
		MinDirFiles:       3,
		DirMedianLines:    32,
		DirMicroShare:     0.6,
		MicroFileMaxFuncs: 1,
	}
	if budget.AntiFragmentation != wantAF {
		t.Fatalf("AntiFragmentation = %+v, want %+v", budget.AntiFragmentation, wantAF)
	}

	// With custom min_dir_files=3, 3 micro-files of 20 lines trigger over_fragmented_dirs.
	fsys := fstest.MapFS{
		"pkg/tri/a.go": {Data: []byte(makeMicroGoFile("tri", "One", 20))},
		"pkg/tri/b.go": {Data: []byte(makeMicroGoFile("tri", "Two", 20))},
		"pkg/tri/c.go": {Data: []byte(makeMicroGoFile("tri", "Three", 20))},
	}
	rep, err := CheckErosionFS(fsys, budget)
	if err != nil {
		t.Fatalf("CheckErosionFS(custom policy): %v", err)
	}
	if !rep.OK || len(rep.DualContour.HumanRisk.OverFragmentedDirs) != 1 {
		t.Fatalf("expected OK=true and 1 over-fragmented dir with min_dir_files=3, got ok=%v hr=%+v", rep.OK, rep.DualContour.HumanRisk)
	}

	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if !strings.Contains(string(raw), `"dual_contour"`) || !strings.Contains(string(raw), `"over_fragmented_dirs"`) {
		t.Fatalf("expected dual_contour JSON fields, got %s", raw)
	}

	for _, invalid := range []string{
		"micro_file_lines: 0",
		"min_dir_files: 1",
		"dir_median_lines: 601",
		"dir_micro_share: 1.5",
		"micro_file_max_funcs: 0",
	} {
		content := "version: 1\nprofile: standard\nerosion:\n  anti_fragmentation: {" + invalid + "}\n"
		if err := os.WriteFile(filepath.Join(dir, ".vernier", "policy.yaml"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ProjectErosionBudget(dir); err == nil {
			t.Fatalf("expected validation error for anti_fragmentation %q", invalid)
		}
	}
}
