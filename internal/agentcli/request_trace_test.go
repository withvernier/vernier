package agentcli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/openspec"
)

type decodedRequestTrace struct {
	OK                  bool                        `json:"ok"`
	Stack               string                      `json:"stack"`
	Files               []string                    `json:"files"`
	CodeSymbols         []openspec.TraceCodeSymbol  `json:"code_symbols"`
	DIWiring            []openspec.TraceDIWiring    `json:"di_wiring"`
	CallEdges           []openspec.TraceCallEdge    `json:"call_edges"`
	Resolutions         []openspec.TraceResolution  `json:"resolutions"`
	Gaps                []openspec.TraceGap         `json:"gaps"`
	CmdEntries          []openspec.CmdEntryCheck    `json:"cmd_entries"`
	ExposedSpecs        []openspec.ExposedSpecCheck `json:"exposed_specs"`
	ReflexionProvesCall bool                        `json:"reflexion_proves_call"`
}

type decodedArchCheckResponse struct {
	OK            bool                     `json:"ok"`
	ReflexionOK   *bool                    `json:"reflexion_ok"`
	ObservedEdges int                      `json:"observed_edges"`
	Convergences  []openspec.ReflexionEdge `json:"convergences"`
	Divergences   []openspec.ReflexionEdge `json:"divergences"`
	RequestTrace  *decodedRequestTrace     `json:"request_trace"`
	Materials     *struct {
		Stage        string               `json:"stage"`
		Components   []string             `json:"components"`
		Items        []object             `json:"items"`
		RequestTrace *decodedRequestTrace `json:"request_trace"`
	} `json:"materials"`
	Remediation *openspec.Remediation `json:"remediation"`
}

const (
	traceFixtureADR = `---
status: accepted
affects_c4: [handler]
capabilities: [billing]
---

# ADR-0001: Billing

## Context

Billing handler uses Saver contract.
`
	traceFixtureArchYAML = `system:
  id: traceapp
  name: TraceApp
people:
  - id: dev
    name: Dev
external:
  - id: ledger
    name: Ledger
containers:
  - id: app
    name: App
components:
  - id: handler
    name: Handler
    container: app
    code:
      - internal/handler
      - cmd/app
    capabilities:
      - billing
  - id: repo
    name: Repo
    container: app
    code:
      - internal/repo
    capabilities:
      - billing
  - id: wire
    name: Wire
    container: app
    code:
      - internal/wire
    capabilities:
      - billing
relations:
  - from: dev
    to: app
    label: Uses app
  - from: handler
    to: repo
    label: Uses repo contract
  - from: repo
    to: ledger
    label: Writes ledger
  - from: wire
    to: handler
    label: Constructs handler
  - from: wire
    to: repo
    label: Constructs repo
traces:
  - component: handler
    file: internal/handler/handler.go
    symbol: Serve
    test: internal/handler/handler_test.go#TestServe
`
	traceFixtureBillingSpec = `# billing Specification

## Purpose

Invoice persistence capability.

## Requirements

### Requirement: Save invoice

System SHALL persist invoice records.

#### Scenario: Persist invoice

- **WHEN** Serve is called
- **THEN** Saver persists the invoice
- Test: ` + "`internal/handler/handler_test.go#TestServe`" + `
`
)

func writeTraceFixture(t *testing.T, withWiring bool, extra map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":                           "module example.com/traceapp\n\ngo 1.24\n",
		"docs/adr/ADR-0001-billing.md":     traceFixtureADR,
		"openspec/architecture.yaml":       traceFixtureArchYAML,
		"openspec/specs/billing/spec.md":   traceFixtureBillingSpec,
		"internal/handler/handler_test.go": "package handler\n\nimport \"testing\"\n\nfunc TestServe(t *testing.T) {}\n",
		"cmd/app/main.go":                  "package main\n\nfunc main() {}\n",
		"internal/repo/repo.go": `package repo

type Store struct{}

func NewStore() *Store { return &Store{} }

func (*Store) Save() error { return nil }
`,
		"internal/handler/handler.go": `package handler

import "example.com/traceapp/internal/repo"

type Saver interface {
	Save() error
}

type Handler struct {
	Repo Saver
}

func (h *Handler) Serve() error {
	_ = repo.NewStore
	return h.Repo.Save()
}
`,
	}
	if withWiring {
		files["internal/wire/wire.go"] = `package wire

import (
	"example.com/traceapp/internal/handler"
	"example.com/traceapp/internal/repo"
)

func Build() *handler.Handler {
	return &handler.Handler{
		Repo: repo.NewStore(),
	}
}
`
	} else {
		files["internal/wire/wire.go"] = "package wire\n"
	}
	for rel, body := range extra {
		files[rel] = body
	}
	for rel, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func runAgentJSON(t *testing.T, args []string) ([]byte, error) {
	t.Helper()
	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn", append([]string{"agent"}, args...), strings.NewReader(""), &out)
	return out.Bytes(), err
}

func TestArchCheckRequestTrace_GoBoundAndMaterials(t *testing.T) {
	dir := writeTraceFixture(t, true, nil)

	raw, err := runAgentJSON(t, []string{
		"arch", "check", "-request-trace", "-materials",
		"-path", "internal/handler/handler.go",
		"-dir", dir,
	})
	if err != nil {
		t.Fatalf("arch check -request-trace failed: %v\nout=%s", err, string(raw))
	}

	var resp decodedArchCheckResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal response: %v\nraw=%s", err, string(raw))
	}
	if !resp.OK || resp.RequestTrace == nil || !resp.RequestTrace.OK {
		t.Fatalf("expected ok request_trace, got %+v", resp)
	}
	rt := resp.RequestTrace
	if rt.Stack != "go" || rt.ReflexionProvesCall {
		t.Fatalf("expected stack=go and reflexion_proves_call=false, got %+v", rt)
	}
	if len(rt.CodeSymbols) != 1 || rt.CodeSymbols[0].Kind != openspec.TraceEvidenceCodeSymbol || !rt.CodeSymbols[0].Bound || rt.CodeSymbols[0].Line == 0 {
		t.Fatalf("expected 1 bound code_symbol with line, got %+v", rt.CodeSymbols)
	}
	if len(rt.DIWiring) != 1 || rt.DIWiring[0].Kind != openspec.TraceEvidenceDIWiring || rt.DIWiring[0].BindingKind != "constructor" {
		t.Fatalf("expected 1 constructor di_wiring, got %+v", rt.DIWiring)
	}
	if len(rt.CallEdges) != 1 || !slices.Equal(rt.CallEdges[0].Evidence, []string{openspec.TraceEvidenceCodeSymbol, openspec.TraceEvidenceDIWiring}) {
		t.Fatalf("expected 1 call_edge backed by code_symbol+di_wiring, got %+v", rt.CallEdges)
	}
	if len(rt.Gaps) != 0 {
		t.Fatalf("expected 0 gaps, got %+v", rt.Gaps)
	}

	var sawImport, sawReflexion bool
	for _, res := range rt.Resolutions {
		if res.ProvesCall {
			t.Fatalf("resolution must never prove a call: %+v", res)
		}
		if res.Kind == openspec.TraceResolutionImport {
			sawImport = true
		}
		if res.Kind == openspec.TraceResolutionReflexion {
			sawReflexion = true
		}
	}
	if !sawImport || !sawReflexion {
		t.Fatalf("expected both import_resolution and reflexion_convergence in resolutions, got %+v", rt.Resolutions)
	}
	if len(rt.CmdEntries) != 1 || !rt.CmdEntries[0].OK || rt.CmdEntries[0].Package != "main" {
		t.Fatalf("expected valid cmd/app package main entry, got %+v", rt.CmdEntries)
	}
	if len(rt.ExposedSpecs) != 1 || !rt.ExposedSpecs[0].OK || rt.ExposedSpecs[0].Slug != "billing" {
		t.Fatalf("expected valid exposed spec billing, got %+v", rt.ExposedSpecs)
	}
	if resp.Materials == nil || resp.Materials.Stage != "implementation" || resp.Materials.RequestTrace == nil || len(resp.Materials.RequestTrace.CallEdges) != 1 {
		t.Fatalf("expected implementation materials with request_trace, got %+v", resp.Materials)
	}
}

func TestArchCheckReflexionDoesNotSubstituteRequestTrace(t *testing.T) {
	dir := writeTraceFixture(t, false, nil)

	// 1. Plain -reflexion remains backwards-compatible and reports convergence handler -> repo.
	plainRaw, err := runAgentJSON(t, []string{"arch", "check", "-reflexion", "-dir", dir})
	if err != nil {
		t.Fatalf("plain arch check -reflexion failed: %v\nout=%s", err, string(plainRaw))
	}
	var plain decodedArchCheckResponse
	if err := json.Unmarshal(plainRaw, &plain); err != nil {
		t.Fatalf("unmarshal plain reflexion: %v", err)
	}
	if !plain.OK || len(plain.Convergences) == 0 || len(plain.Divergences) != 0 || plain.RequestTrace != nil {
		t.Fatalf("unexpected plain reflexion output: %+v", plain)
	}

	// 2. Combined -reflexion + -path: reflexion converges, yet missing DI wiring leaves request_trace failing with 0 call_edges.
	combRaw, err := runAgentJSON(t, []string{"arch", "check", "-reflexion", "-path", "internal/handler/handler.go", "-dir", dir})
	if err != nil {
		t.Fatalf("non-strict combined check failed: %v\nout=%s", err, string(combRaw))
	}
	var comb decodedArchCheckResponse
	if err := json.Unmarshal(combRaw, &comb); err != nil {
		t.Fatalf("unmarshal combined response: %v", err)
	}
	if comb.ReflexionOK == nil || !*comb.ReflexionOK || len(comb.Convergences) == 0 {
		t.Fatalf("expected reflexion_ok=true with convergences, got %+v", comb)
	}
	if comb.OK {
		t.Fatalf("top-level ok must be false when request_trace has missing_di_wiring gap even if reflexion converged")
	}
	if comb.RequestTrace == nil || comb.RequestTrace.OK || len(comb.RequestTrace.CallEdges) != 0 {
		t.Fatalf("reflexion convergence must not create call_edges: %+v", comb.RequestTrace)
	}
	if len(comb.RequestTrace.Gaps) != 1 || comb.RequestTrace.Gaps[0].Kind != openspec.TraceGapMissingDIWiring {
		t.Fatalf("expected missing_di_wiring gap, got %+v", comb.RequestTrace.Gaps)
	}
	hasRefRes := slices.ContainsFunc(comb.RequestTrace.Resolutions, func(r openspec.TraceResolution) bool {
		return r.Kind == openspec.TraceResolutionReflexion && !r.ProvesCall
	})
	if !hasRefRes {
		t.Fatalf("expected reflexion_convergence resolution with proves_call=false, got %+v", comb.RequestTrace.Resolutions)
	}
	if comb.Remediation == nil || comb.Remediation.RuleID != "arch.request-trace.missing-di-wiring" {
		t.Fatalf("expected missing-di-wiring remediation, got %+v", comb.Remediation)
	}

	// 3. Strict mode fails when request_trace has gaps even though reflexion has 0 divergences.
	strictRaw, strictErr := runAgentJSON(t, []string{"arch", "check", "-reflexion", "-strict", "-path", "internal/handler/handler.go", "-dir", dir})
	if strictErr == nil || !strings.Contains(strictErr.Error(), "missing_di_wiring") {
		t.Fatalf("expected strict error mentioning missing_di_wiring, got err=%v out=%s", strictErr, string(strictRaw))
	}
}

func TestArchCheckRequestTrace_NonGoCmdExposedAndErrors(t *testing.T) {
	dir := writeTraceFixture(t, true, map[string]string{
		"web/app.ts":          "export const answer = 42;\n",
		"cmd/broken/wrong.go": "package notmain\n\nfunc helper() {}\n",
	})

	// Explicit non-go stack returns unsupported_stack gap and fails in -strict mode.
	tsRaw, tsErr := runAgentJSON(t, []string{
		"arch", "check", "-request-trace", "-strict",
		"-path", "internal/handler/handler.go", "-stack", "ts", "-dir", dir,
	})
	if tsErr == nil || !strings.Contains(tsErr.Error(), openspec.TraceGapUnsupportedStack) {
		t.Fatalf("expected strict unsupported_stack error, got err=%v out=%s", tsErr, string(tsRaw))
	}
	var tsResp decodedArchCheckResponse
	if err := json.Unmarshal(tsRaw, &tsResp); err != nil {
		t.Fatalf("unmarshal ts response: %v", err)
	}
	if tsResp.OK || tsResp.RequestTrace == nil || len(tsResp.RequestTrace.CallEdges) != 0 || tsResp.Remediation == nil || tsResp.Remediation.RuleID != "arch.request-trace.unsupported-stack" {
		t.Fatalf("unexpected non-go stack response: %+v", tsResp)
	}

	// Non-Go file path + bad cmd package + missing exposed slug produce explicit gaps.
	gapRaw, err := runAgentJSON(t, []string{
		"arch", "check", "-path", "web/app.ts",
		"-cmd-path", "cmd/broken", "-exposed-slug", "missing-cap",
		"-dir", dir,
	})
	if err != nil {
		t.Fatalf("non-strict gap check failed: %v\nout=%s", err, string(gapRaw))
	}
	var gapResp decodedArchCheckResponse
	if err := json.Unmarshal(gapRaw, &gapResp); err != nil {
		t.Fatalf("unmarshal gap response: %v", err)
	}
	if gapResp.OK || gapResp.RequestTrace == nil {
		t.Fatalf("expected non-ok gap response, got %+v", gapResp)
	}
	kinds := map[string]bool{}
	for _, g := range gapResp.RequestTrace.Gaps {
		kinds[g.Kind] = true
	}
	for _, want := range []string{openspec.TraceGapUnsupportedStack, openspec.TraceGapCmdPackageMain, openspec.TraceGapMissingExposedSpec} {
		if !kinds[want] {
			t.Fatalf("missing expected gap kind %q in %+v", want, gapResp.RequestTrace.Gaps)
		}
	}

	// Invalid flag combinations and path traversal are rejected.
	for _, bad := range [][]string{
		{"arch", "check", "-erosion", "-request-trace", "-dir", dir},
		{"arch", "check", "-path", "../escape.go", "-dir", dir},
		{"arch", "check", "-path", ".worktrees/sub/a.go", "-dir", dir},
	} {
		if _, err := runAgentJSON(t, bad); err == nil {
			t.Fatalf("expected error for invalid args %v", bad)
		}
	}
}

func TestArchTracePathIncludesRequestTrace(t *testing.T) {
	dir := writeTraceFixture(t, true, nil)
	t.Chdir(dir)

	fileRaw, err := runAgentJSON(t, []string{"arch", "trace", "internal/handler/handler.go"})
	if err != nil {
		t.Fatalf("arch trace file failed: %v\nout=%s", err, string(fileRaw))
	}
	var fileView struct {
		ComponentTraces []openspec.Trace     `json:"component_traces"`
		RequestTrace    *decodedRequestTrace `json:"request_trace"`
	}
	if err := json.Unmarshal(fileRaw, &fileView); err != nil {
		t.Fatalf("unmarshal file trace view: %v", err)
	}
	if len(fileView.ComponentTraces) != 1 || fileView.RequestTrace == nil || !fileView.RequestTrace.OK || len(fileView.RequestTrace.CallEdges) != 1 || fileView.RequestTrace.ReflexionProvesCall {
		t.Fatalf("expected component_traces and bound request_trace, got %+v", fileView)
	}

	compRaw, err := runAgentJSON(t, []string{"arch", "trace", "handler"})
	if err != nil {
		t.Fatalf("arch trace component failed: %v\nout=%s", err, string(compRaw))
	}
	if strings.Contains(string(compRaw), `"request_trace"`) {
		t.Fatalf("component-name arch trace must not attach path request_trace: %s", string(compRaw))
	}
}

func TestImplementationMaterialsWithRequestTrace(t *testing.T) {
	boundDir := writeTraceFixture(t, true, map[string]string{
		"web/app.ts": "export const ui = true;\n",
	})
	cat, err := openspec.Load(boundDir)
	if err != nil {
		t.Fatal(err)
	}
	lib := catalogToLibrary(cat)
	c := client{}

	// 1. Implementation stage gets request_trace alongside C4 items and criterion.
	implFocus := &part{Key: "R2", Text: "Wire handler trace", Paths: []string{"internal/handler/handler.go"}, Version: 1, State: "missing"}
	tk := task{ID: "t331", Number: 331, Title: "Trace", Kind: "work", Repo: "local", Branch: "main", State: "results_due", Plan: 1, Parts: []part{*implFocus}}
	gitObj := object{"checkout": object{"root": boundDir}}

	implMat, err := c.contextMaterialsWithRequestTrace(state{}, tk, object{"next": "start"}, gitObj, &lib, "git:abc123456789", "", implFocus, nil, "", "", nil)
	if err != nil {
		t.Fatalf("contextMaterialsWithRequestTrace(impl) error: %v", err)
	}
	if implMat["stage"] != "implementation" {
		t.Fatalf("expected implementation stage, got %v", implMat["stage"])
	}
	rtRaw, err := json.Marshal(implMat["request_trace"])
	if err != nil {
		t.Fatal(err)
	}
	var rt decodedRequestTrace
	if err := json.Unmarshal(rtRaw, &rt); err != nil {
		t.Fatal(err)
	}
	if !rt.OK || len(rt.CallEdges) != 1 || rt.ReflexionProvesCall {
		t.Fatalf("expected bound request_trace in implementation materials, got %+v", rt)
	}

	// 2. Unbound Go file with passing reflexion report: request_trace still reports gap & 0 call_edges.
	unboundDir := writeTraceFixture(t, false, nil)
	preRef := &openspec.ReflexionReport{
		OK:            true,
		ObservedEdges: 1,
		Convergences:  []openspec.ReflexionEdge{{From: "handler", To: "repo", Samples: []string{"internal/handler/handler.go -> internal/repo"}}},
	}
	unboundMat, err := BuildImplementationMaterialsWithTrace(lib, unboundDir, []string{"internal/handler/handler.go"}, "git:abc123456789", openspec.RequestTraceQuery{Reflexion: preRef})
	if err != nil {
		t.Fatalf("BuildImplementationMaterialsWithTrace(unbound) error: %v", err)
	}
	unboundRaw, _ := json.Marshal(unboundMat["request_trace"])
	var unboundRT decodedRequestTrace
	if err := json.Unmarshal(unboundRaw, &unboundRT); err != nil {
		t.Fatal(err)
	}
	if unboundRT.OK || len(unboundRT.CallEdges) != 0 || len(unboundRT.Gaps) != 1 || unboundRT.Gaps[0].Kind != openspec.TraceGapMissingDIWiring {
		t.Fatalf("reflexion must not substitute for missing di_wiring in implementation materials: %+v", unboundRT)
	}

	// 3. Non-Go file in implementation stage yields explicit unsupported_stack gap.
	nonGoFocus := &part{Key: "R2", Text: "UI file", Paths: []string{"web/app.ts"}, Version: 1, State: "missing"}
	nonGoMat, err := c.contextMaterialsWithRequestTrace(state{}, tk, object{"next": "start"}, gitObj, &lib, "git:abc123456789", "", nonGoFocus, nil, "", "", nil)
	if err != nil {
		t.Fatalf("contextMaterialsWithRequestTrace(non-go) error: %v", err)
	}
	nonGoRaw, _ := json.Marshal(nonGoMat["request_trace"])
	var nonGoRT decodedRequestTrace
	if err := json.Unmarshal(nonGoRaw, &nonGoRT); err != nil {
		t.Fatal(err)
	}
	if nonGoRT.OK || len(nonGoRT.Gaps) == 0 || nonGoRT.Gaps[0].Kind != openspec.TraceGapUnsupportedStack {
		t.Fatalf("expected unsupported_stack gap for non-go implementation file, got %+v", nonGoRT)
	}

	// 4. Planning and review stages must NOT receive request_trace.
	planTask := tk
	planTask.State = "needs_plan"
	planMat, err := c.contextMaterialsWithRequestTrace(state{}, planTask, object{"next": "plan"}, gitObj, &lib, "git:abc123456789", "", nil, nil, "", "", nil)
	if err != nil {
		t.Fatalf("contextMaterialsWithRequestTrace(plan) error: %v", err)
	}
	if _, exists := planMat["request_trace"]; exists {
		t.Fatalf("planning materials must not include request_trace: %+v", planMat)
	}

	revFocus := &part{Key: "R2", Text: "Review", Paths: []string{"internal/handler/handler.go"}, Version: 1, State: "review"}
	revMat, err := c.contextMaterialsWithRequestTrace(state{}, tk, object{"next": "wait_result"}, gitObj, &lib, "git:abc123456789", "", revFocus, nil, "", "", nil)
	if err != nil {
		t.Fatalf("contextMaterialsWithRequestTrace(review) error: %v", err)
	}
	if _, exists := revMat["request_trace"]; exists {
		t.Fatalf("review materials must not include request_trace: %+v", revMat)
	}
}
