package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"vernier/internal/openspec"
)

func materialsGitRepo(t *testing.T, extraCSVTraces int) (string, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var csvTraces strings.Builder
	csvTraces.WriteString("  - {component: csv-export, file: internal/csv/writer.go, symbol: WriteCSV, test: internal/csv/writer_test.go#TestWriteCSV}\n")
	for i := range extraCSVTraces {
		fmt.Fprintf(&csvTraces, "  - {component: csv-export, file: internal/csv/part_%d.go, symbol: FormatCSV%d, test: internal/csv/part_%d_test.go#TestFormatCSV%d}\n", i, i, i, i)
	}
	files := map[string]string{
		"openspec/architecture.yaml": fmt.Sprintf(`system: {id: exporter, name: Exporter}
people: [{id: developer, name: Разработчик}]
external: [{id: storage, name: Файлы}]
containers: [{id: app, name: Сервис отчётов}]
components:
  - id: csv-export
    name: Экспорт CSV
    container: app
    code: [internal/csv]
    capabilities: [csv-export]
  - id: excel-export
    name: Экспорт Excel
    container: app
    code: [internal/excel]
    capabilities: [excel-export]
relations:
  - {from: developer, to: app, label: Запрашивает отчёт}
  - {from: csv-export, to: storage, label: Сохраняет CSV}
  - {from: excel-export, to: storage, label: Сохраняет XLSX}
traces:
%s  - {component: excel-export, file: internal/excel/sheet.go, symbol: BuildSheet, test: internal/excel/sheet_test.go#TestBuildSheet}
  - {component: excel-export, file: internal/excel/style.go, symbol: ApplyStyle, test: internal/excel/style_test.go#TestApplyStyle}
`, csvTraces.String()),
		"openspec/specs/csv-export/spec.md": `# csv-export
## Requirements
### Requirement: Выгрузка CSV
Экспорт SHALL формировать CSV с разделителем точка с запятой.
#### Scenario: Стандартная таблица CSV
- **WHEN** выгружается таблица в CSV
- **THEN** используется разделитель точка с запятой
- Test: ` + "`internal/csv/writer_test.go#TestWriteCSV`" + `
`,
		"openspec/specs/excel-export/spec.md": `# excel-export
## Requirements
### Requirement: Выгрузка Excel
Экспорт SHALL формировать книгу XLSX с двумя знаками после запятой.
#### Scenario: Форматирование сумм Excel
- **WHEN** выгружаются суммы в Excel
- **THEN** сохраняются два знака после запятой
- Test: ` + "`internal/excel/sheet_test.go#TestBuildSheet`" + `
- Test: ` + "`internal/excel/numbers_test.go#TestExcelDecimals`" + `
`,
		"docs/adr/ADR-0001-csv-format.md": `---
status: accepted
affects_c4: [csv-export]
capabilities: [csv-export]
---
# ADR-0001: Формат CSV
`,
		"docs/adr/ADR-0002-excel-engine.md": `---
status: accepted
affects_c4: [excel-export]
capabilities: [excel-export]
---
# ADR-0002: Библиотека XLSX
`,
	}
	for rel, body := range files {
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string { return checkoutGit(t, root, args...) }
	git("init", "--template=", "-b", "main")
	git("add", ".")
	git("commit", "-m", "catalog baseline")
	head := git("rev-parse", "HEAD")
	return root, head
}

func assertMaterialProvenance(t *testing.T, items []any) {
	t.Helper()
	for _, raw := range items {
		m := raw.(map[string]any)
		for _, field := range []string{"kind", "title", "reason", "version", "open"} {
			if s, ok := m[field].(string); !ok || strings.TrimSpace(s) == "" {
				t.Fatalf("material missing %s: %+v", field, m)
			}
		}
	}
}

func newMaterialsStateServer(t *testing.T, snap *atomic.Value) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/agent/coordinator/journal":
			_ = json.NewEncoder(w).Encode(map[string]any{"entries": []any{}})
		case "/api/state":
			io.WriteString(w, snap.Load().(string))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
}

func TestContextMaterialsThreeStages(t *testing.T) {
	root, head := materialsGitRepo(t, 0)
	t.Chdir(root)
	checkoutGit(t, root, "switch", "-c", "feat/excel")
	checkoutGit(t, root, "commit", "--allow-empty", "-m", "excel work")
	workSHA := checkoutGit(t, root, "rev-parse", "HEAD")

	var snap atomic.Value
	store := func(s state) {
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		snap.Store(string(raw))
	}

	s := state{
		Project: "local",
		Repos:   map[string]struct{ Path, Branch string }{"local": {root, "main"}},
	}
	s.Data.Rev = 1
	s.Data.Sources = []source{
		{ID: 11, Title: "Спецификация отчёта Excel", Revision: "3", Digest: "abcdef1234567890", Body: "SECRET_SOURCE_BODY"},
	}
	bundle := &openspec.Bundle{
		Change: "add-excel",
		Files: []openspec.File{
			{Path: "openspec/changes/add-excel/proposal.md", Body: "---\ntask: VRN-201\nadrs: [ADR-0002]\n---\n# Excel\n"},
			{Path: "openspec/changes/add-excel/specs/excel-export/spec.md", Body: "## ADDED Requirements\n### Requirement: Excel\nSHALL export.\n#### Scenario: One\n- **WHEN** run\n- **THEN** ok\n"},
		},
	}

	// Stage 1: Planning (plan_review).
	s.Data.Tasks = []task{{
		ID: "t201", Number: 201, Title: "Экспорт Excel", Kind: "work",
		Repo: "local", Branch: "main",
		State: "plan_review", Plan: 1, Request: 10,
		Parts: []part{
			{Key: "R1", Text: "Сформировать лист XLSX", Paths: []string{"internal/excel/"}, Source: 11, Version: 1, State: "missing"},
		},
		History: []review{
			{ID: 10, Plan: 1, OpenSpec: bundle},
		},
	}}
	store(s)

	server := newMaterialsStateServer(t, &snap)
	defer server.Close()
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")

	planCursor := assertPlanContextMaterials(t, port, head)

	// Stage 2: Implementation (results_due + active run on feat/excel).
	s.Data.Rev = 2
	s.Data.Tasks[0].State = "results_due"
	s.Data.Tasks[0].Verdict = "approve"
	s.Data.Tasks[0].History[0].Decision = "approve"
	s.Data.Tasks[0].Runs = []binding{{ID: 40, Plan: 1, Part: "R1", Root: root, Branch: "feat/excel", Base: head}}
	store(s)

	implResp := readContext(t, port, "VRN-201 --since "+planCursor)
	if implResp["mode"] != "delta" || implResp["next"] != "resume" {
		t.Fatalf("expected delta+resume, got mode=%v next=%v", implResp["mode"], implResp["next"])
	}
	implMat := implResp["materials"].(map[string]any)
	if implMat["stage"] != "implementation" || implMat["part"] != "R1" {
		t.Fatalf("unexpected implementation materials header: %+v", implMat)
	}
	implItems := implMat["items"].([]any)
	assertMaterialProvenance(t, implItems)
	var sawComp, sawSymbol, sawCriterion bool
	for _, raw := range implItems {
		m := raw.(map[string]any)
		switch m["kind"] {
		case "component":
			if m["id"] == "excel-export" && m["open"] == "arch trace excel-export" {
				sawComp = true
			}
		case "symbol":
			if m["symbol"] == "BuildSheet" && m["open"] == "internal/excel/sheet.go" {
				sawSymbol = true
			}
		case "criterion":
			sawCriterion = true
		case "test":
			t.Fatalf("unexpected test kind on implementation stage: %+v", m)
		}
	}
	if !sawComp || !sawSymbol || !sawCriterion {
		t.Fatalf("implementation must include C4 component, symbol, and criterion; got %+v", implItems)
	}
	implCursor := implResp["cursor"].(string)

	// Stage 3: Review / Acceptance (submitted report + accepted with git_proof -> merge_due).
	s.Data.Rev = 3
	s.Data.Tasks[0].State = "merge_due"
	s.Data.Tasks[0].Runs = nil
	s.Data.Tasks[0].Parts[0].State = "accepted"
	s.Data.Tasks[0].Parts[0].Request = 15
	s.Data.Tasks[0].Parts[0].Commits = map[string]string{"local": workSHA}
	s.Data.Tasks[0].History = append(s.Data.Tasks[0].History, review{
		ID:       15,
		Plan:     1,
		Key:      "R1",
		Decision: "approve",
		Body:     "Реализован лист Excel, прогнаны тесты go test ./internal/excel/...",
		Commits:  map[string]string{"local": workSHA},
		Proof:    "verified-tree:" + shortRef(workSHA),
	})
	store(s)

	assertReviewContextMaterials(t, port, implCursor, workSHA)
}

func assertPlanContextMaterials(t *testing.T, port string, head string) string {
	t.Helper()
	planResp := readContext(t, port, "VRN-201")
	if planResp["next"] != "wait_plan" {
		t.Fatalf("expected wait_plan, got %v", planResp["next"])
	}
	planRaw, _ := json.Marshal(planResp)
	if strings.Contains(string(planRaw), "SECRET_SOURCE_BODY") {
		t.Fatal("source body must not leak into context")
	}
	planMat := planResp["materials"].(map[string]any)
	if planMat["stage"] != "planning" || planMat["source"] != "git:"+shortRef(head) {
		t.Fatalf("unexpected planning materials header: %+v", planMat)
	}
	planItems := planMat["items"].([]any)
	assertMaterialProvenance(t, planItems)
	var sawSpec, sawADR, sawSource bool
	for _, raw := range planItems {
		m := raw.(map[string]any)
		switch m["kind"] {
		case "spec":
			if m["id"] == "excel-export" && m["open"] == "spec show excel-export" {
				sawSpec = true
			}
		case "adr":
			if m["id"] == "ADR-0002" && m["open"] == "adr show ADR-0002" {
				sawADR = true
			}
		case "source":
			if m["id"] == "source-11" && strings.Contains(m["version"].(string), "source rev 3") {
				sawSource = true
			}
		case "symbol", "test":
			t.Fatalf("unexpected kind %v on planning stage: %+v", m["kind"], m)
		}
	}
	if !sawSpec || !sawADR || !sawSource {
		t.Fatalf("planning must include spec, ADR, and pinned source; got %+v", planItems)
	}
	planCursor := planResp["cursor"].(string)
	return planCursor
}

func assertReviewContextMaterials(t *testing.T, port string, implCursor string, workSHA string) {
	t.Helper()
	revResp := readContext(t, port, "VRN-201 --since "+implCursor)
	if revResp["mode"] != "delta" || revResp["next"] != "developer_merge" {
		t.Fatalf("expected delta+developer_merge, got mode=%v next=%v", revResp["mode"], revResp["next"])
	}
	revMat := revResp["materials"].(map[string]any)
	if revMat["stage"] != "review" || revMat["part"] != "R1" {
		t.Fatalf("unexpected review materials header: %+v", revMat)
	}
	revItems := revMat["items"].([]any)
	assertMaterialProvenance(t, revItems)
	if len(revItems) < 3 {
		t.Fatalf("expected C4 and OpenSpec test declarations, got %+v", revItems)
	}
	for _, raw := range revItems {
		m := raw.(map[string]any)
		if m["kind"] != "test" || m["verified"] != false || !strings.Contains(m["note"].(string), "не подтверждает") {
			t.Fatalf("review catalog item must be unverified test declaration: %+v", m)
		}
	}
	evidence := revMat["evidence"].([]any)
	assertMaterialProvenance(t, evidence)
	if len(evidence) != 1 {
		t.Fatalf("expected 1 execution evidence record, got %+v", evidence)
	}
	ev := evidence[0].(map[string]any)
	if ev["kind"] != "evidence" || ev["status"] != "approve" || ev["commit"] != workSHA || ev["git_proof"] != "verified-tree:"+shortRef(workSHA) || ev["open"] != "review 15" {
		t.Fatalf("unexpected evidence record: %+v", ev)
	}
}

func TestContextMaterialsDecisionsAndBlockersPriority(t *testing.T) {
	root, _ := materialsGitRepo(t, 14) // 15 CSV traces -> exceeds contextMaterialsLimit (8)
	t.Chdir(root)

	s := state{
		Project: "local",
		Repos:   map[string]struct{ Path, Branch string }{"local": {root, "main"}},
	}
	s.Data.Rev = 5
	s.Data.Tasks = []task{{
		ID: "t202", Number: 202, Title: "CSV с блокировкой", Kind: "work",
		Repo: "local", Branch: "main",
		State: "results_due", Plan: 1, Request: 1, Verdict: "approve",
		Parts: []part{
			{
				Key:      "R1",
				Text:     "Изменить разделитель CSV",
				Paths:    []string{"internal/csv/"},
				Version:  1,
				State:    "missing",
				Critical: &criticalRef{Letter: 50, Status: "pending"},
			},
		},
		History: []review{{ID: 1, Plan: 1, Decision: "approve"}},
	}}
	s.Data.Letters = []letter{
		{ID: 50, Task: "t202", Private: new(false), Critical: &criticalLetter{Part: "R1", Plan: 1, Change: "смена разделителя", Allowed: true}},
		{ID: 51, Task: "t202", Private: new(false), Title: "Уточнение", Options: []string{"Точка с запятой", "Запятая"}},
	}
	raw, _ := json.Marshal(s)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(raw)
	}))
	defer server.Close()
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")

	got := readContext(t, port, "VRN-202")
	if got["next"] != "wait_critical" {
		t.Fatalf("expected wait_critical, got %v", got["next"])
	}
	levels := got["participation"].(map[string]any)
	if levels["critical"] != "A3" || levels["clarify"] != "A1" {
		t.Fatalf("decisions/blockers participation missing: %+v", levels)
	}
	if len(got["critical"].([]any)) != 1 || len(got["questions"].([]any)) != 1 {
		t.Fatalf("expected critical blocker and L1 question preserved: critical=%v questions=%v", got["critical"], got["questions"])
	}
	mat := got["materials"].(map[string]any)
	items := mat["items"].([]any)
	if len(items) > contextMaterialsLimit || mat["omitted"].(float64) <= 0 {
		t.Fatalf("expected bounded materials with omitted > 0, got len=%d omitted=%v total=%v", len(items), mat["omitted"], mat["total"])
	}
}

func TestContextMaterialsPartIsolation(t *testing.T) {
	// CSV has 12 traces (more than budget 8), Excel has 2 traces.
	// Active part R2 (Excel) must NEVER be crowded out by accepted part R1 (CSV).
	root, head := materialsGitRepo(t, 11)
	t.Chdir(root)

	s := state{
		Project: "local",
		Repos:   map[string]struct{ Path, Branch string }{"local": {root, "main"}},
	}
	s.Data.Rev = 8
	s.Data.Tasks = []task{{
		ID: "t203", Number: 203, Title: "CSV и Excel", Kind: "work",
		Repo: "local", Branch: "main",
		State: "results_due", Plan: 1, Request: 1, Verdict: "approve",
		Parts: []part{
			{Key: "R1", Text: "Экспорт CSV", Paths: []string{"internal/csv/"}, State: "accepted", Request: 2, Commits: map[string]string{"local": head}},
			{Key: "R2", Text: "Экспорт Excel", Paths: []string{"internal/excel/"}, State: "missing", Version: 1},
		},
		History: []review{
			{ID: 1, Plan: 1, Decision: "approve"},
			{ID: 2, Plan: 1, Key: "R1", Decision: "approve", Body: "CSV принят", Commits: map[string]string{"local": head}},
		},
	}}
	raw, _ := json.Marshal(s)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(raw)
	}))
	defer server.Close()
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")

	// Auto-focus selects the single unfinished part R2 (Excel).
	got := readContext(t, port, "VRN-203")
	mat := got["materials"].(map[string]any)
	if mat["part"] != "R2" || mat["stage"] != "implementation" {
		t.Fatalf("expected auto-focus on R2 implementation, got %+v", mat)
	}
	others := mat["other_parts"].([]any)
	if len(others) != 1 || others[0] != "R1" {
		t.Fatalf("expected other_parts=[R1], got %+v", others)
	}
	items := mat["items"].([]any)
	assertMaterialProvenance(t, items)
	var sawExcelComp, sawExcelSym bool
	for _, rawItem := range items {
		m := rawItem.(map[string]any)
		blob := fmt.Sprint(m)
		if strings.Contains(blob, "csv-export") || strings.Contains(blob, "internal/csv") {
			t.Fatalf("unrelated CSV part leaked into R2 materials: %+v", m)
		}
		if m["kind"] == "component" && m["id"] == "excel-export" {
			sawExcelComp = true
		}
		if m["kind"] == "symbol" && m["symbol"] == "BuildSheet" {
			sawExcelSym = true
		}
	}
	if !sawExcelComp || !sawExcelSym {
		t.Fatalf("expected Excel component and symbol, got %+v", items)
	}

	// Explicit --part R1 switches to accepted R1 review stage with CSV tests and R1 evidence only.
	r1 := readContext(t, port, "VRN-203 --part R1")
	r1Mat := r1["materials"].(map[string]any)
	if r1Mat["part"] != "R1" || r1Mat["stage"] != "review" {
		t.Fatalf("expected R1 review stage, got %+v", r1Mat)
	}
	for _, rawItem := range r1Mat["items"].([]any) {
		if strings.Contains(fmt.Sprint(rawItem), "excel") {
			t.Fatalf("unrelated Excel leaked into --part R1: %+v", rawItem)
		}
	}
	if len(r1Mat["evidence"].([]any)) != 1 {
		t.Fatalf("expected R1 acceptance evidence, got %+v", r1Mat["evidence"])
	}

	// Invalid --part must fail cleanly.
	if _, err := invoke(port, "context VRN-203 --part R9"); err == nil {
		t.Fatal("expected error for unknown --part R9")
	}
}

func TestContextMaterialsTestReferenceNotPassed(t *testing.T) {
	root, _ := materialsGitRepo(t, 0)
	t.Chdir(root)

	// Task is in checks_due / review stage, catalog declares tests, but NO submission or proof exists.
	s := state{
		Project: "local",
		Repos:   map[string]struct{ Path, Branch string }{"local": {root, "main"}},
	}
	s.Data.Rev = 3
	s.Data.Tasks = []task{{
		ID: "t204", Number: 204, Title: "Проверка без отчёта", Kind: "work",
		Repo: "local", Branch: "main",
		State: "checks_due", Plan: 1, Request: 1, Verdict: "approve",
		Parts: []part{
			{Key: "R1", Text: "Экспорт Excel", Paths: []string{"internal/excel/"}, State: "review"},
		},
		History: []review{{ID: 1, Plan: 1, Decision: "approve"}},
	}}
	raw, _ := json.Marshal(s)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(raw)
	}))
	defer server.Close()
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")

	got := readContext(t, port, "VRN-204")
	mat := got["materials"].(map[string]any)
	if mat["stage"] != "review" {
		t.Fatalf("expected review stage, got %+v", mat)
	}
	items := mat["items"].([]any)
	if len(items) == 0 {
		t.Fatal("expected test declarations from Git catalog")
	}
	for _, rawItem := range items {
		m := rawItem.(map[string]any)
		if m["kind"] != "test" || m["verified"] != false {
			t.Fatalf("test declaration must NEVER appear verified: %+v", m)
		}
		if !strings.Contains(m["note"].(string), "не подтверждает") {
			t.Fatalf("expected explicit unverified note: %+v", m)
		}
	}
	evidence := mat["evidence"].([]any)
	if len(evidence) != 0 {
		t.Fatalf("expected empty evidence when no run/submission recorded, got %+v", evidence)
	}
}

func TestContextMaterialsGitSurvivesUnavailableSearchIndex(t *testing.T) {
	root, head := materialsGitRepo(t, 0)
	t.Chdir(root)

	s := state{
		Project: "local",
		Repos:   map[string]struct{ Path, Branch string }{"local": {root, "main"}},
	}
	s.Data.Rev = 4
	s.Data.Tasks = []task{{
		ID: "t205", Number: 205, Title: "Поиск недоступен", Kind: "work",
		Repo: "local", Branch: "main",
		State: "results_due", Plan: 1, Request: 1, Verdict: "approve",
		Parts: []part{
			{Key: "R1", Text: "Экспорт Excel", Paths: []string{"internal/excel/"}, State: "missing"},
		},
		History: []review{{ID: 1, Plan: 1, Decision: "approve"}},
	}}
	raw, _ := json.Marshal(s)
	var finds atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/state":
			w.Write(raw)
		case "/api/agent/coordinator/journal":
			_ = json.NewEncoder(w).Encode(map[string]any{"entries": []any{}})
		case "/api/search":
			finds.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(503)
			io.WriteString(w, `{"available":false,"status":"index_unavailable","scope":"viking://resources/test/","backend":"openviking","reason":"Индекс поиска недоступен.","hits":[]}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer server.Close()
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")

	// Without --search: OpenViking is never called, Git catalog links are visible.
	noSearch := readContext(t, port, "VRN-205")
	if finds.Load() != 0 {
		t.Fatalf("context must not query OpenViking without --search, got %d calls", finds.Load())
	}
	if noSearch["materials"].(map[string]any)["source"] != "git:"+shortRef(head) {
		t.Fatalf("expected git catalog source, got %+v", noSearch["materials"])
	}

	// With --search when OpenViking returns 503: search error is reported separately, Git catalog links stay intact!
	withSearch := readContext(t, port, "VRN-205 --search Excel")
	if finds.Load() != 1 {
		t.Fatalf("expected 1 search call, got %d", finds.Load())
	}
	searchObj := withSearch["search"].(map[string]any)
	if searchObj["available"] != false || (searchObj["warning"] == nil && searchObj["reason"] == "") {
		t.Fatalf("expected unavailable search diagnostic, got %+v", searchObj)
	}
	mat := withSearch["materials"].(map[string]any)
	items := mat["items"].([]any)
	if mat["source"] != "git:"+shortRef(head) || len(items) < 3 {
		t.Fatalf("Git catalog materials must remain visible when OpenViking fails: %+v", mat)
	}
	assertMaterialProvenance(t, items)
}
