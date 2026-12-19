package agentcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/openspec"
)

func serveCompactFixture(t *testing.T, s state) string {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/state" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
}

func sampleCompactState() state {
	visible := false
	longPlanJSON := `[{"Paths":["internal/agentcli/a.go","internal/agentcli/b.go","internal/agentcli/c.go","internal/agentcli/d.go","internal/agentcli/e.go","internal/agentcli/f.go"],"Text":"R1: ` + strings.Repeat("описание части плана ", 20) + `"}]`
	s := state{Project: "demo"}
	s.Data.Rev = 77
	s.Data.Sources = []source{{
		ID: 1, Title: "Исходное письмо контракта", Revision: "3", Digest: "abcdef1234567890abcdef1234567890",
		Body: strings.Repeat("Подробный текст исходного источника. ", 40),
	}}
	s.Data.Letters = []letter{{
		ID: 55, Task: "t541", Private: &visible, Status: "accepted", Title: "Critical notice",
		Body:     strings.Repeat("Подробности критического изменения. ", 30),
		Critical: &criticalLetter{Part: "R1", Plan: 1, Change: "API break", Reason: "Need approval", Allowed: true},
	}}
	s.Data.Tasks = []task{
		{
			ID: "t541", Number: 541, Title: "P1: Компактные режимы brief, show, next и индексный L0 для context",
			Kind: "work", State: "results_due", Plan: 1, Request: 1082, Verdict: "approve",
			Parts: []part{
				{
					Key: "R1", Version: 1, State: "missing", Source: 1,
					Text:           "R1: Компактная выдача для brief/show/next и индексный L0",
					Paths:          []string{"internal/agentcli/a.go", "internal/agentcli/b.go", "internal/agentcli/c.go", "internal/agentcli/d.go", "internal/agentcli/e.go", "internal/agentcli/f.go"},
					RequiredChecks: []string{"go test ./internal/agentcli"},
				},
				{
					Key: "R2", Version: 1, State: "missing",
					Text:  "R2: Короткий список путей",
					Paths: []string{"internal/agentcli/x.go", "internal/agentcli/y.go"},
				},
			},
			History: []review{
				{
					ID: 1082, Plan: 1, Decision: "approve", Ref: "sha256:plan1",
					At: "2026-12-18T10:00:00Z", When: "2026-12-18T10:05:00Z",
					Body:     longPlanJSON,
					Spec:     strings.Repeat("Полный текст спецификации. ", 40),
					OpenSpec: &openspec.Bundle{Change: "compact-cli-outputs"},
				},
				{
					ID: 1083, Plan: 1, Key: "R1", Decision: "return", Ref: "sha256:res1",
					At: "2026-12-18T11:00:00Z", When: "2026-12-18T11:05:00Z",
					Body:   strings.Repeat("Длинный отчёт исполнителя. ", 30),
					Reason: "Добавить проверку границ",
				},
			},
		},
		{
			ID: "t542", Number: 542, Title: "P1: Конфликтующая задача на те же пути",
			Kind: "work", State: "results_due", Plan: 1, Request: 1084, Verdict: "approve",
			Parts: []part{{
				Key: "R1", Version: 1, State: "missing",
				Text:  "R1: Конфликтующая часть",
				Paths: []string{"internal/agentcli/a.go", "internal/agentcli/z.go"},
			}},
		},
	}
	return s
}

func TestBriefDefaultUnchangedAndCompactMode(t *testing.T) {
	s := sampleCompactState()
	for i := range s.Data.Tasks {
		s.Data.Tasks[i].Repo = "demo"
		s.Data.Tasks[i].Branch = "main"
	}
	port := serveCompactFixture(t, s)

	var defOut, compOut, readyDefOut, readyCompOut bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "-port", port, "brief"}, strings.NewReader(""), &defOut); err != nil {
		t.Fatalf("brief default failed: %v", err)
	}
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "-port", port, "brief", "-compact"}, strings.NewReader(""), &compOut); err != nil {
		t.Fatalf("brief -compact failed: %v", err)
	}

	var defMap, compMap map[string]any
	if err := json.Unmarshal(defOut.Bytes(), &defMap); err != nil {
		t.Fatalf("unmarshal default brief: %v", err)
	}
	if err := json.Unmarshal(compOut.Bytes(), &compMap); err != nil {
		t.Fatalf("unmarshal compact brief: %v", err)
	}
	if _, hasTopCompact := defMap["compact"]; hasTopCompact {
		t.Fatalf("default brief must not break schema with top-level compact flag: %s", defOut.String())
	}
	if compMap["compact"] != true || compMap["rev"] != float64(77) || compMap["project"] != "demo" {
		t.Fatalf("compact brief missing core fields: %+v", compMap)
	}
	sched, _ := compMap["schedule"].(map[string]any)
	compatible, _ := sched["compatible"].([]any)
	waiting, _ := sched["waiting"].([]any)
	if len(compatible) == 0 || len(waiting) == 0 {
		t.Fatalf("expected compatible and waiting entries in schedule, got %+v", sched)
	}
	for _, entry := range compatible {
		row := entry.(map[string]any)
		if _, dupTitle := row["title"]; dupTitle {
			t.Fatalf("brief -compact schedule.compatible must not duplicate task title: %+v", row)
		}
		if _, hasPaths := row["paths"]; hasPaths {
			t.Fatalf("brief -compact schedule.compatible must omit paths array: %+v", row)
		}
		if row["paths_count"] == nil {
			t.Fatalf("brief -compact schedule.compatible must include paths_count: %+v", row)
		}
	}
	for _, entry := range waiting {
		row := entry.(map[string]any)
		if _, dupTitle := row["title"]; dupTitle {
			t.Fatalf("brief -compact schedule.waiting must not duplicate task title: %+v", row)
		}
		if _, hasHint := row["unblock_hint"]; hasHint {
			t.Fatalf("brief -compact schedule.waiting must omit verbose unblock_hint: %+v", row)
		}
		if row["paths_count"] == nil || row["codes"] == nil {
			t.Fatalf("brief -compact schedule.waiting missing paths_count or codes: %+v", row)
		}
	}
	if compOut.Len() >= defOut.Len() {
		t.Fatalf("expected brief -compact (%dB) smaller than default brief (%dB)", compOut.Len(), defOut.Len())
	}

	if err := RunAgent(t.Context(), "vrn", []string{"agent", "-port", port, "brief", "-ready"}, strings.NewReader(""), &readyDefOut); err != nil {
		t.Fatalf("brief -ready failed: %v", err)
	}
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "-port", port, "brief", "-ready", "-compact"}, strings.NewReader(""), &readyCompOut); err != nil {
		t.Fatalf("brief -ready -compact failed: %v", err)
	}
	if !strings.Contains(readyDefOut.String(), `"paths":[`) || strings.Contains(readyCompOut.String(), `"paths":[`) || !strings.Contains(readyCompOut.String(), `"paths_count":`) {
		t.Fatalf("brief -ready -compact should replace paths with paths_count:\ndef=%s\ncomp=%s", readyDefOut.String(), readyCompOut.String())
	}
}

func TestShowDefaultUnchangedAndCompactMode(t *testing.T) {
	port := serveCompactFixture(t, sampleCompactState())

	var defOut, compBefore, compAfter bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "-port", port, "show", "VRN-541"}, strings.NewReader(""), &defOut); err != nil {
		t.Fatalf("show default failed: %v", err)
	}
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "-port", port, "show", "-compact", "VRN-541"}, strings.NewReader(""), &compBefore); err != nil {
		t.Fatalf("show -compact VRN-541 failed: %v", err)
	}
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "-port", port, "show", "VRN-541", "--compact"}, strings.NewReader(""), &compAfter); err != nil {
		t.Fatalf("show VRN-541 --compact failed: %v", err)
	}
	if compBefore.String() != compAfter.String() {
		t.Fatalf("show -compact output differs by flag order:\nbefore=%s\nafter=%s", compBefore.String(), compAfter.String())
	}
	if !strings.Contains(defOut.String(), `"internal/agentcli/f.go"`) || !strings.Contains(defOut.String(), `\"Paths\"`) {
		t.Fatalf("default show must retain full paths and raw plan body: %s", defOut.String())
	}
	if strings.Contains(compBefore.String(), `\"Paths\"`) || strings.Contains(compBefore.String(), "Полный текст спецификации") {
		t.Fatalf("show -compact must strip raw plan JSON and spec bodies: %s", compBefore.String())
	}

	var comp struct {
		Compact bool             `json:"compact"`
		Task    string           `json:"task"`
		History []map[string]any `json:"history"`
		Parts   []map[string]any `json:"parts"`
		Sources []map[string]any `json:"sources"`
		Mail    []map[string]any `json:"mail"`
	}
	if err := json.Unmarshal(compBefore.Bytes(), &comp); err != nil {
		t.Fatalf("unmarshal compact show: %v", err)
	}
	if !comp.Compact || comp.Task != "VRN-541" || len(comp.History) != 2 || len(comp.Parts) != 2 {
		t.Fatalf("unexpected compact show envelope: %+v", comp)
	}
	h0 := comp.History[0]
	if h0["title"] == nil || h0["status"] != "approve" || h0["at"] != "2026-12-18T10:00:00Z" || h0["when"] != "2026-12-18T10:05:00Z" || h0["change"] != "compact-cli-outputs" {
		t.Fatalf("compact show history[0] missing step metadata: %+v", h0)
	}
	if _, hasBody := h0["body"]; hasBody {
		t.Fatalf("compact show history[0] must not include raw body: %+v", h0)
	}
	if _, hasSpec := h0["openspec"]; hasSpec {
		t.Fatalf("compact show history[0] must not include raw openspec bundle: %+v", h0)
	}

	r1 := comp.Parts[0]
	r1Paths, _ := r1["paths"].([]any)
	if r1["paths_count"] != float64(6) || len(r1Paths) != compactPathsThreshold {
		t.Fatalf("long paths list must be truncated to %d with paths_count=6, got %+v", compactPathsThreshold, r1)
	}
	r2 := comp.Parts[1]
	r2Paths, _ := r2["paths"].([]any)
	if r2["paths_count"] != float64(2) || len(r2Paths) != 2 {
		t.Fatalf("short paths list must stay intact with paths_count=2, got %+v", r2)
	}
	if _, hasSrcBody := comp.Sources[0]["body"]; hasSrcBody {
		t.Fatalf("compact show sources must omit body: %+v", comp.Sources[0])
	}
	if _, hasMailBody := comp.Mail[0]["body"]; hasMailBody {
		t.Fatalf("compact show mail must omit body: %+v", comp.Mail[0])
	}
	if compBefore.Len()*2 >= defOut.Len() {
		t.Fatalf("expected show -compact (%dB) to be at least 2x smaller than default (%dB)", compBefore.Len(), defOut.Len())
	}
}

func TestNextDefaultUnchangedAndCompactMode(t *testing.T) {
	port := serveCompactFixture(t, sampleCompactState())

	var defOut, compOut bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "-port", port, "next", "VRN-541"}, strings.NewReader(""), &defOut); err != nil {
		t.Fatalf("next default failed: %v", err)
	}
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "-port", port, "next", "-compact", "VRN-541"}, strings.NewReader(""), &compOut); err != nil {
		t.Fatalf("next -compact failed: %v", err)
	}
	var defMap, compMap map[string]any
	if err := json.Unmarshal(defOut.Bytes(), &defMap); err != nil {
		t.Fatalf("unmarshal default next: %v", err)
	}
	if err := json.Unmarshal(compOut.Bytes(), &compMap); err != nil {
		t.Fatalf("unmarshal compact next: %v", err)
	}
	if _, hasCompact := defMap["compact"]; hasCompact || defMap["plan_url"] == nil {
		t.Fatalf("default next schema altered: %s", defOut.String())
	}
	if compMap["compact"] != true || compMap["next"] != "prepare_result" || compMap["task"] != "VRN-541" {
		t.Fatalf("compact next missing core fields: %+v", compMap)
	}
	if _, hasPlanURL := compMap["plan_url"]; hasPlanURL {
		t.Fatalf("compact next should omit redundant plan_url: %+v", compMap)
	}
	parts, _ := compMap["parts"].([]any)
	if len(parts) != 2 {
		t.Fatalf("expected 2 parts in compact next, got %+v", parts)
	}
	p0 := parts[0].(map[string]any)
	if _, hasPaths := p0["paths"]; hasPaths || p0["paths_count"] != float64(6) {
		t.Fatalf("compact next part must replace paths with paths_count=6, got %+v", p0)
	}
	if compOut.Len() >= defOut.Len() {
		t.Fatalf("expected next -compact (%dB) smaller than default (%dB)", compOut.Len(), defOut.Len())
	}
}

func TestHelpDocumentsCompactAndIndexL0(t *testing.T) {
	if !strings.Contains(usage, "brief [-holder AGENT] [-ready] [-compact]") ||
		!strings.Contains(usage, "next [-compact] VRN-N") ||
		!strings.Contains(usage, "show [-compact] VRN-N") {
		t.Fatalf("usage missing -compact flags:\n%s", usage)
	}
	var ctxHelp, inboxHelp bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "context", "--help"}, strings.NewReader(""), &ctxHelp); err != nil {
		t.Fatalf("context --help failed: %v", err)
	}
	if !strings.Contains(ctxHelp.String(), "индексный") {
		t.Fatalf("context --help should document index-only l0:\n%s", ctxHelp.String())
	}
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "inbox", "--help"}, strings.NewReader(""), &inboxHelp); err != nil {
		t.Fatalf("inbox --help failed: %v", err)
	}
	if !strings.Contains(inboxHelp.String(), "курсор подтверждения для ack") {
		t.Fatalf("inbox --help should document summary cursor for ack:\n%s", inboxHelp.String())
	}
}

func TestNextMergeWaitCompactKeepsDecisionFacts(t *testing.T) {
	work := mergeWaitFixture()
	work.Parts[0].ChecksDue = []string{strings.Repeat("long check", 15)}
	work.Parts[1].Depends = []string{"R1"}
	full, err := local(8791).projectNext(state{}, work, nil)
	if err != nil {
		t.Fatal(err)
	}
	compact := compactNextOutput(full)
	wait := compact["merge_wait"].(*mergeWait)
	if compact["next"] != "wait_result" || wait.Readiness != "results_due" || len(wait.Accepted) != 1 ||
		wait.Accepted[0].ApprovedAt != work.History[1].When || wait.Accepted[0].Request != 12 ||
		wait.Accepted[0].SHA != strings.Repeat("a", 12) || wait.Unfinished["R2"] != "review" ||
		len(wait.Depends["R2"]) != 1 || wait.Depends["R2"][0] != "R1" || wait.CheckCounts["R1"] != 1 {
		t.Fatalf("compact wait missing decision facts: %+v", wait)
	}
	original := full["merge_wait"].(*mergeWait)
	if len(original.Accepted[0].SHA) != 40 || len(original.ChecksDue["R1"]) != 1 {
		t.Fatalf("compact projection mutated the full report: %+v", original)
	}
	raw, err := json.Marshal(compact)
	if err != nil || bytes.Contains(raw, []byte("long check")) || !bytes.Contains(raw, []byte(`"checks_due_count":{"R1":1}`)) {
		t.Fatalf("unexpected compact checks: %s (%v)", raw, err)
	}
}
