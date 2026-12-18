package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"vernier/internal/desk"
	"vernier/internal/openspec"
)

func writeDriftRepoFiles(t *testing.T, root string) openspec.Bundle {
	t.Helper()
	const prefix = "openspec/changes/add-export/"
	arch := `system: {id: reporting, name: Отчётность}
people:
  - {id: analyst, name: Аналитик}
external:
  - {id: storage, name: Файлы}
containers:
  - {id: app, name: Сервис экспорта}
components:
  - id: csv-export
    name: Выгрузка CSV
    container: app
    code: [internal/export/csv]
    capabilities: [export-csv]
  - id: excel-export
    name: Выгрузка Excel
    container: app
    code: [internal/export/excel]
    capabilities: [export-excel]
relations:
  - {from: analyst, to: app, label: Запрашивает отчёт}
traces:
  - {component: csv-export, file: internal/export/csv/writer.go, symbol: WriteCSV, test: internal/export/csv/writer_test.go#TestWriteCSV}
`
	adr := "---\nstatus: proposed\naffects_c4: [excel-export]\ncapabilities: [export-excel]\n---\n# ADR-0001: Точность Excel\n\nОкруглять суммы до 2 знаков.\n"
	prop := "---\ntask: VRN-102\nadrs: [ADR-0001]\n---\n# Выгрузка CSV и Excel\n"
	csvSpec := "## ADDED Requirements\n\n### Requirement: Выгрузка CSV\nСистема SHALL формировать CSV в UTF-8.\n\n#### Scenario: Базовый CSV\n- **WHEN** запрошен CSV\n- **THEN** формируется export.csv\n"
	excelSpec := "## ADDED Requirements\n\n### Requirement: Точность Excel\nСистема SHALL округлять суммы в Excel до 2 знаков.\n\n#### Scenario: Итоговая строка\n- **WHEN** формируется Excel\n- **THEN** итоги округляются до 2 знаков\n"

	files := map[string]string{
		"openspec/architecture.yaml":          arch,
		"docs/adr/ADR-0001-excel.md":          adr,
		prefix + "proposal.md":                prop,
		prefix + "specs/export-csv/spec.md":   csvSpec,
		prefix + "specs/export-excel/spec.md": excelSpec,
		prefix + "design.md":                  "# Design\n",
		prefix + "tasks.md":                   "- [ ] R1 CSV\n- [ ] R2 Excel\n",
		"internal/export/csv/writer.go":       "package csv\n\nfunc WriteCSV() {}\n",
		"internal/export/csv/writer_test.go":  "package csv\n\nimport \"testing\"\n\nfunc TestWriteCSV(t *testing.T) {}\n",
		"internal/export/excel/writer.go":     "package excel\n\nfunc WriteExcel() {}\n",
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
	b, err := openspec.Change(root, "add-export", "VRN-102")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func stringSlice(v any) []string {
	raw, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		out = append(out, fmt.Sprint(item))
	}
	return out
}

func TestContextDriftExcelChangedWhileCSVAccepted(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	git := func(args ...string) string { return checkoutGit(t, root, args...) }
	git("init", "--template=", "-b", "main")
	bundle := writeDriftRepoFiles(t, root)
	git("add", ".")
	git("commit", "-m", "baseline")
	baseSHA := git("rev-parse", "HEAD")
	git("switch", "-c", "feat/export")

	s := state{
		Project: "local",
		Repos:   map[string]struct{ Path, Branch string }{"local": {Path: root, Branch: "main"}},
	}
	s.Data.Rev = 15
	s.Data.Tasks = []task{{
		ID:      "t-export",
		Number:  102,
		Title:   "Выгрузка CSV и Excel",
		Kind:    "work",
		Repo:    "local",
		Branch:  "main",
		State:   "results_due",
		Plan:    1,
		Request: 3,
		Verdict: "approve",
		Runs:    []binding{{ID: 50, Plan: 1, Part: "R2", Root: root, Branch: "feat/export", Base: baseSHA}},
		Parts: []part{
			{Key: "R1", Version: 1, Text: "CSV", State: "accepted", Request: 4, Commits: map[string]string{"local": baseSHA}, Paths: []string{"internal/export/csv/", "openspec/changes/add-export/"}},
			{Key: "R2", Version: 1, Text: "Excel", State: "missing", Paths: []string{"internal/export/excel/", "openspec/changes/add-export/"}},
		},
		History: []review{
			{ID: 4, Plan: 1, Key: "R1", Decision: "approve"},
			{ID: 3, Plan: 1, Decision: "approve", OpenSpec: &bundle, Spec: bundle.Markdown()},
		},
	}}

	payload, _ := json.Marshal(s)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(payload)
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	// 1. Clean baseline: no drift.
	first := readContext(t, port, "VRN-102")
	if first["drift_warning"] != nil {
		t.Fatalf("unexpected drift_warning on clean worktree: %v", first)
	}
	work := first["work"].(map[string]any)
	drift := work["drift"].(map[string]any)
	if drift["drifted"] != false || drift["proposal"] != nil {
		t.Fatalf("expected clean drift, got %+v", drift)
	}
	wt := drift["worktree"].(map[string]any)
	if wt["checked"] != true || wt["status"] != "clean" {
		t.Fatalf("expected clean checked worktree, got %+v", wt)
	}
	cursor := first["cursor"].(string)

	// 2. Editing tasks.md and design.md must NOT trigger drift or delta.
	if err := os.WriteFile(filepath.Join(root, "openspec/changes/add-export/tasks.md"), []byte("- [x] R1 CSV\n- [ ] R2 Excel (в процессе)\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "openspec/changes/add-export/design.md"), []byte("# Рабочие заметки\n"), 0600); err != nil {
		t.Fatal(err)
	}
	afterTasks := readContext(t, port, "VRN-102 --since "+cursor)
	if afterTasks["mode"] != "delta" || afterTasks["work"] != nil || afterTasks["drift_warning"] != nil {
		t.Fatalf("tasks.md/design.md edit triggered drift: %+v", afterTasks)
	}

	// 3. Editing Excel spec delta triggers drift ONLY on R2 (Excel); R1 (CSV) remains accepted.
	assertExcelSpecDriftsWithoutCSV(t, root, port, cursor, srv.URL)
}

func assertExcelSpecDriftsWithoutCSV(t *testing.T, root, port, cursor, origin string) {
	t.Helper()
	excelSpecPath := "openspec/changes/add-export/specs/export-excel/spec.md"
	origExcel, err := os.ReadFile(filepath.Join(root, excelSpecPath))
	if err != nil {
		t.Fatal(err)
	}
	changedExcel := strings.ReplaceAll(string(origExcel), "2 знаков", "4 знаков")
	if err := os.WriteFile(filepath.Join(root, excelSpecPath), []byte(changedExcel), 0600); err != nil {
		t.Fatal(err)
	}

	driftedResp := readContext(t, port, "VRN-102 --since "+cursor)
	if driftedResp["mode"] != "delta" || driftedResp["work"] == nil || driftedResp["drift_warning"] == nil {
		t.Fatalf("expected drift delta after Excel spec change, got %+v", driftedResp)
	}
	work := driftedResp["work"].(map[string]any)
	parts := work["parts"].([]any)
	if parts[0].(map[string]any)["state"] != "accepted" {
		t.Fatalf("CSV acceptance must never be revoked: %+v", parts[0])
	}
	drift := work["drift"].(map[string]any)
	if drift["drifted"] != true || drift["plan_url"] != origin+"/#review-3" {
		t.Fatalf("missing drift flag or plan_url: %+v", drift)
	}
	if !slices.Equal(stringSlice(drift["affected_parts"]), []string{"R2"}) {
		t.Fatalf("want only R2 affected, got %+v", drift["affected_parts"])
	}
	if !slices.Equal(stringSlice(drift["unaffected_parts"]), []string{"R1"}) {
		t.Fatalf("want R1 unaffected, got %+v", drift["unaffected_parts"])
	}
	wt := drift["worktree"].(map[string]any)
	if wt["checked"] != true || wt["status"] != "drifted" {
		t.Fatalf("expected drifted worktree, got %+v", wt)
	}
	diffs := wt["differences"].([]any)
	if len(diffs) != 1 {
		t.Fatalf("expected 1 file difference, got %+v", diffs)
	}
	d0 := diffs[0].(map[string]any)
	if d0["path"] != excelSpecPath || d0["kind"] != "modified" || !strings.Contains(fmt.Sprint(d0["changes"]), "4 знаков") {
		t.Fatalf("unexpected diff details: %+v", d0)
	}
	prop := drift["proposal"].(map[string]any)
	cmd := prop["command"].(string)
	if prop["action"] != "replan" || !slices.Equal(stringSlice(prop["affected_parts"]), []string{"R2"}) || !slices.Equal(stringSlice(prop["preserve_accepted"]), []string{"R1"}) {
		t.Fatalf("unexpected replan proposal: %+v", prop)
	}
	if !strings.Contains(cmd, "-impact R2") || strings.Contains(cmd, "-impact R1") {
		t.Fatalf("replan command must target only R2: %q", cmd)
	}

	// 4. Unchanged next turn with updated cursor produces empty work delta.
	cursor2 := driftedResp["cursor"].(string)
	steady := readContext(t, port, "VRN-102 --since "+cursor2)
	if steady["mode"] != "delta" || steady["work"] != nil {
		t.Fatalf("expected empty work delta when drift unchanged: %+v", steady)
	}

	// 5. Adding an unapproved spec markdown under specs/ is reported in delta.
	extraPath := "openspec/changes/add-export/specs/export-excel/extra.md"
	if err := os.WriteFile(filepath.Join(root, extraPath), []byte("### Requirement: Лишнее правило\n"), 0600); err != nil {
		t.Fatal(err)
	}
	addedResp := readContext(t, port, "VRN-102 --since "+cursor2)
	if addedResp["mode"] != "delta" || addedResp["work"] == nil {
		t.Fatalf("expected delta for added spec markdown: %+v", addedResp)
	}
	rawAdded, _ := json.Marshal(addedResp["work"])
	if !strings.Contains(string(rawAdded), extraPath) || !strings.Contains(string(rawAdded), `"kind":"added"`) {
		t.Fatalf("missing added spec file in drift: %s", rawAdded)
	}
}

func TestContextAndNextSourceRevisionDrift(t *testing.T) {
	var snapshot atomic.Value
	baseState := state{Project: "local"}
	baseState.Data.Rev = 20
	baseState.Data.Sources = []source{
		{ID: 1, SourceID: "local", ObjectKey: "Контракт CSV", Title: "Контракт CSV", Revision: "1", Digest: "csv-d1", Body: "CSV: UTF-8, 3 колонки.\n"},
		{ID: 2, SourceID: "local", ObjectKey: "Контракт Excel", Title: "Контракт Excel", Revision: "1", Digest: "xls-d1", Body: "Excel: округлять до 2 знаков.\n"},
	}
	baseState.Data.Tasks = []task{{
		ID:      "t-src",
		Number:  102,
		Title:   "Выгрузка",
		Kind:    "work",
		State:   "results_due",
		Plan:    1,
		Request: 3,
		Verdict: "approve",
		Parts: []part{
			{Key: "R1", Version: 1, Source: 1, Text: "CSV", State: "accepted", Request: 4},
			{Key: "R2", Version: 1, Source: 2, Text: "Excel", State: "missing"},
		},
		History: []review{
			{ID: 4, Plan: 1, Key: "R1", Decision: "approve"},
			{ID: 3, Plan: 1, Decision: "approve", OpenSpec: &openspec.Bundle{Change: "add-export", Files: []openspec.File{{Path: "openspec/architecture.yaml", Body: "frozen"}}}},
		},
	}}
	raw, _ := json.Marshal(baseState)
	snapshot.Store(string(raw))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, snapshot.Load().(string))
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	// 1. Before any new revision: no source drift in next or context.
	nextOut, err := invoke(port, "next VRN-102")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(nextOut, "newer_available") || strings.Contains(nextOut, `"latest"`) {
		t.Fatalf("unexpected newer revision warning before update: %s", nextOut)
	}
	first := readContext(t, port, "VRN-102")
	drift := first["work"].(map[string]any)["drift"].(map[string]any)
	if drift["drifted"] != false || drift["sources"].(map[string]any)["status"] != "clean" {
		t.Fatalf("expected clean sources, got %+v", drift)
	}
	// Because cwd has no matching repo configured in baseState, worktree comparison must explicitly report unavailable.
	wt := drift["worktree"].(map[string]any)
	if wt["checked"] != false || wt["status"] != "unavailable" || wt["warning"] == nil {
		t.Fatalf("expected explicit unavailable worktree warning, got %+v", wt)
	}
	cursor := first["cursor"].(string)

	// 2. Publish revision 2 of Excel contract AND revision 2 of CSV contract while R1 stays accepted.
	updated := baseState
	updated.Data.Rev = 21
	updated.Data.Sources = append([]source{
		{ID: 3, SourceID: "local", ObjectKey: "Контракт Excel", Title: "Контракт Excel", Revision: "2", Digest: "xls-d2", Body: "Excel: сохранять суммы без округления.\n"},
	}, baseState.Data.Sources...)
	raw, _ = json.Marshal(updated)
	snapshot.Store(string(raw))

	// Check next: shows pinned rev 1 and latest rev 2 separately for R2, none for R1.
	nextRaw, err := invoke(port, "next VRN-102")
	if err != nil {
		t.Fatal(err)
	}
	var nextObj object
	if err := json.Unmarshal([]byte(nextRaw), &nextObj); err != nil {
		t.Fatal(err)
	}
	pins := nextObj["sources"].([]any)
	r1Pin := pins[0].(map[string]any)
	r2Pin := pins[1].(map[string]any)
	if r1Pin["newer_available"] != nil || r1Pin["revision"] != "1" || r1Pin["digest"] != "csv-d1" {
		t.Fatalf("unexpected R1 source pin: %+v", r1Pin)
	}
	if r2Pin["revision"] != "1" || r2Pin["digest"] != "xls-d1" || r2Pin["newer_available"] != true {
		t.Fatalf("R2 must preserve pinned version and flag newer_available: %+v", r2Pin)
	}
	r2Latest := r2Pin["latest"].(map[string]any)
	if r2Latest["revision"] != "2" || r2Latest["digest"] != "xls-d2" || r2Pin["plan_url"] != srv.URL+"/#review-3" {
		t.Fatalf("unexpected R2 latest revision: %+v", r2Pin)
	}

	// Check context --since: reports source drift even when worktree is unavailable, without revoking R1 acceptance.
	delta := readContext(t, port, "VRN-102 --since "+cursor)
	if delta["mode"] != "delta" || delta["work"] == nil || delta["drift_warning"] == nil {
		t.Fatalf("expected delta with source drift, got %+v", delta)
	}
	work := delta["work"].(map[string]any)
	if work["parts"].([]any)[0].(map[string]any)["state"] != "accepted" {
		t.Fatalf("R1 acceptance must remain intact: %+v", work["parts"])
	}
	drift = work["drift"].(map[string]any)
	if drift["drifted"] != true || !slices.Equal(stringSlice(drift["affected_parts"]), []string{"R2"}) {
		t.Fatalf("want only R2 affected by Excel source update, got %+v", drift)
	}
	wt = drift["worktree"].(map[string]any)
	if wt["checked"] != false || wt["status"] != "unavailable" {
		t.Fatalf("worktree unavailability must remain explicit alongside source drift: %+v", wt)
	}
	srcDrift := drift["sources"].(map[string]any)
	if srcDrift["status"] != "outdated" {
		t.Fatalf("expected outdated sources, got %+v", srcDrift)
	}
	srcDiffs := srcDrift["differences"].([]any)
	if len(srcDiffs) != 1 || !strings.Contains(fmt.Sprint(srcDiffs[0]), "без округления") {
		t.Fatalf("expected compact source diff, got %+v", srcDiffs)
	}
	prop := drift["proposal"].(map[string]any)
	if !slices.Equal(stringSlice(prop["preserve_accepted"]), []string{"R1"}) {
		t.Fatalf("expected R1 preserved in proposal, got %+v", prop)
	}
}

func TestWorkflowDriftEndToEndWithDesk(t *testing.T) {
	srv, repo := workflowDesk(t)
	git := func(args ...string) string { return checkoutGit(t, repo, args...) }
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	portStr := strconv.Itoa(port)

	cliJSON := func(args ...string) object {
		t.Helper()
		var out bytes.Buffer
		if err := run(t.Context(), append([]string{"-port", portStr}, args...), nil, &out); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		var reply object
		if err := json.Unmarshal(out.Bytes(), &reply); err != nil {
			t.Fatalf("%v: %v: %s", args, err, out.String())
		}
		return reply
	}
	user := localOperator(port)
	t.Cleanup(user.http.CloseIdleConnections)
	human := func(cmd desk.Command) {
		t.Helper()
		raw, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		var reply object
		if err := user.exchange(t.Context(), raw, &reply); err != nil {
			t.Fatalf("human %s: %v", cmd.Action, err)
		}
	}

	// Create task from proposal and publish initial source revision in Desk.
	brief := cliJSON("brief")
	rev := int64(brief["rev"].(float64))
	human(desk.Command{Action: "note", Rev: rev, Title: "Контракт экспорта", Body: "CSV: UTF-8.\nExcel: округлять до 2 знаков.\n"})
	prop := cliJSON("proposal", "-rev", fmt.Sprint(rev+1), "-title", "Выгрузка CSV и Excel", "-body", "Добавить оба формата")
	human(desk.Command{Action: "take", Rev: int64(prop["rev"].(float64)), ID: int64(prop["letter"].(float64)), Repo: brief["project"].(string)})

	st, err := user.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	taskKey := st.Data.Tasks[0].Key()
	var docV1 int64
	for _, src := range st.Data.Sources {
		if src.ObjectKey == "Контракт экспорта" {
			docV1 = src.ID
			break
		}
	}
	if docV1 == 0 {
		t.Fatalf("missing published source in Desk: %+v", st.Data.Sources)
	}

	// Write OpenSpec bundle matching the real task key and commit it.
	bundle := writeDriftRepoFiles(t, repo)
	// Update proposal task key to match Desk's generated task key.
	propFile := filepath.Join(repo, "openspec/changes/add-export/proposal.md")
	propText := fmt.Sprintf("---\ntask: %s\nadrs: [ADR-0001]\n---\n# Выгрузка CSV и Excel\n", taskKey)
	if err := os.WriteFile(propFile, []byte(propText), 0600); err != nil {
		t.Fatal(err)
	}
	_ = bundle
	git("add", ".")
	git("commit", "-m", "docs: add export openspec")

	// Submit and approve plan with OpenSpec change and pinned source on both parts.
	show := cliJSON("show", taskKey)
	planRes := cliJSON(
		"plan", taskKey,
		"-rev", fmt.Sprint(int64(show["rev"].(float64))),
		"-change", "add-export",
		"-row", "Выгрузка CSV", "-source", fmt.Sprint(docV1), "-path", "internal/export/csv/", "-path", "openspec/changes/add-export/",
		"-row", "Выгрузка Excel", "-source", fmt.Sprint(docV1), "-path", "internal/export/excel/", "-path", "openspec/changes/add-export/",
	)
	planReq := int64(planRes["request"].(float64))
	human(desk.Command{Action: "approve", Rev: int64(planRes["rev"].(float64)), ID: planReq})

	// Complete and accept R1 (CSV).
	git("switch", "-c", "feat/export")
	start := cliJSON("start", taskKey, "-rev", fmt.Sprint(int64(cliJSON("show", taskKey)["rev"].(float64))), "-part", "R1")
	if err := os.WriteFile(filepath.Join(repo, "internal/export/csv/writer.go"), []byte("package csv\n\nfunc WriteCSV() { /* done */ }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "internal/export/csv/writer.go")
	git("commit", "-m", "feat: implement CSV export")
	csvSHA := git("rev-parse", "HEAD")
	sub := cliJSON("submit", taskKey, "-rev", fmt.Sprint(int64(start["rev"].(float64))), "-run", fmt.Sprint(int64(start["run"].(float64))), "-part", "R1", "-sha", csvSHA, "-body", "CSV готов")
	human(desk.Command{Action: "approve", Rev: int64(sub["rev"].(float64)), ID: int64(sub["request"].(float64))})

	// Baseline context: R1 accepted, clean worktree, clean sources.
	ctx0 := cliJSON("context", taskKey)
	cursor0 := ctx0["cursor"].(string)
	if ctx0["drift_warning"] != nil || ctx0["work"].(map[string]any)["drift"].(map[string]any)["drifted"] != false {
		t.Fatalf("expected clean context after R1 acceptance: %+v", ctx0)
	}

	// Edit tasks.md only: no drift warning.
	if err := os.WriteFile(filepath.Join(repo, "openspec/changes/add-export/tasks.md"), []byte("- [x] R1 CSV\n- [ ] R2 Excel\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctxTasks := cliJSON("context", taskKey, "--since", cursor0)
	if ctxTasks["mode"] != "delta" || ctxTasks["work"] != nil || ctxTasks["drift_warning"] != nil {
		t.Fatalf("tasks.md edit must not trigger drift: %+v", ctxTasks)
	}

	// Edit Excel spec precision criterion locally: context --since reports drift ONLY for R2; R1 stays accepted.
	assertSpecAndSourceDriftPreserveAcceptance(t, repo, cliJSON, taskKey, cursor0, port, planReq, human)
}

func assertSpecAndSourceDriftPreserveAcceptance(t *testing.T, repo string, cliJSON func(args ...string) object, taskKey string, cursor0 string, port int, planReq int64, human func(cmd desk.Command)) {
	t.Helper()
	excelPath := filepath.Join(repo, "openspec/changes/add-export/specs/export-excel/spec.md")
	excelOrig, err := os.ReadFile(excelPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(excelPath, []byte(strings.ReplaceAll(string(excelOrig), "2 знаков", "4 знаков")), 0600); err != nil {
		t.Fatal(err)
	}
	ctxDrift := cliJSON("context", taskKey, "--since", cursor0)
	if ctxDrift["mode"] != "delta" || ctxDrift["work"] == nil || ctxDrift["drift_warning"] == nil {
		t.Fatalf("expected drift delta on Excel spec edit: %+v", ctxDrift)
	}
	driftObj := ctxDrift["work"].(map[string]any)["drift"].(map[string]any)
	if driftObj["plan_url"] != fmt.Sprintf("http://127.0.0.1:%d/#review-%d", port, planReq) {
		t.Fatalf("unexpected plan_url: %+v", driftObj)
	}
	if !slices.Equal(stringSlice(driftObj["affected_parts"]), []string{"R2"}) {
		t.Fatalf("expected only R2 affected, got %+v", driftObj["affected_parts"])
	}
	if ctxDrift["work"].(map[string]any)["parts"].([]any)[0].(map[string]any)["state"] != "accepted" {
		t.Fatalf("CSV acceptance was unexpectedly changed: %+v", ctxDrift["work"])
	}
	cursor1 := ctxDrift["cursor"].(string)

	// Publish revision 2 of the shared source in Desk: next & context show rev 1 and rev 2 separately; R1 stays accepted!
	curRev := int64(cliJSON("show", taskKey)["rev"].(float64))
	human(desk.Command{Action: "note", Rev: curRev, Title: "Контракт экспорта", Body: "CSV: UTF-8.\nExcel: сохранять числа без округления.\n"})

	nextAfter := cliJSON("next", taskKey)
	pins := nextAfter["sources"].([]any)
	if len(pins) != 2 || pins[0].(map[string]any)["revision"] != "1" || pins[0].(map[string]any)["latest"].(map[string]any)["revision"] != "2" {
		t.Fatalf("next must show pinned rev 1 and latest rev 2 separately: %+v", pins)
	}
	ctxSource := cliJSON("context", taskKey, "--since", cursor1)
	if ctxSource["mode"] != "delta" || ctxSource["work"] == nil {
		t.Fatalf("expected delta after publishing source revision 2: %+v", ctxSource)
	}
	srcObj := ctxSource["work"].(map[string]any)["drift"].(map[string]any)["sources"].(map[string]any)
	if srcObj["status"] != "outdated" || !strings.Contains(fmt.Sprint(srcObj["differences"]), "без округления") {
		t.Fatalf("expected source drift differences, got %+v", srcObj)
	}
	// Confirm R1 acceptance is STILL preserved in Desk itself!
	showAfter := cliJSON("show", taskKey)
	if showAfter["parts"].([]any)[0].(map[string]any)["state"] != "accepted" {
		t.Fatalf("Desk revoked R1 acceptance after source update: %+v", showAfter["parts"])
	}
}
