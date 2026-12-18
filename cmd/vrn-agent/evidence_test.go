package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"vernier/internal/openspec"
)

func TestPlanRequiredChecksCLI(t *testing.T) {
	var posted atomic.Int32
	port := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		posted.Add(1)
		var payload struct {
			Action string `json:"action"`
			Rows   []row  `json:"rows"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode plan payload: %v", err)
		}
		if payload.Action != "plan" || len(payload.Rows) != 1 {
			t.Errorf("unexpected payload: %+v", payload)
		}
		if !slices.Equal(payload.Rows[0].RequiredChecks, []string{"CSV", "Excel"}) {
			t.Errorf("unexpected required_checks: %+v", payload.Rows[0].RequiredChecks)
		}
		fmt.Fprint(w, `{"request":71,"task":"u"}`)
	})

	var out bytes.Buffer
	err := run(context.Background(), []string{
		"-port", port, "plan", "VRN-102", "-rev", "12",
		"-row", "Экспорт таблиц", "-check", "CSV", "-check", "Excel",
	}, strings.NewReader(""), &out)
	if err != nil || posted.Load() != 1 || !strings.Contains(out.String(), "#review-71") {
		t.Fatalf("plan with -check failed: out=%q err=%v posted=%d", out.String(), err, posted.Load())
	}

	// Reject -check before -row or duplicate -check before sending POST.
	for _, args := range [][]string{
		{"-port", port, "plan", "VRN-102", "-rev", "12", "-check", "CSV", "-row", "Export"},
		{"-port", port, "plan", "VRN-102", "-rev", "12", "-row", "Export", "-check", "CSV", "-check", "CSV"},
	} {
		out.Reset()
		if err := run(context.Background(), args, strings.NewReader(""), &out); err == nil {
			t.Fatalf("expected error for args %v", args)
		}
	}
	if posted.Load() != 1 {
		t.Fatalf("invalid -check flags must not POST, posted=%d", posted.Load())
	}
}

func TestSubmitEvidenceCLI(t *testing.T) {
	dir := t.TempDir()
	evFile := filepath.Join(dir, "evidence.json")
	evJSON := `[
		{"scenario":"Экспорт CSV","c4_test":"internal/desk/evidence_test.go#TestCSV","test":"internal/desk/evidence_test.go#TestCSV","status":"passed","report":"PASS TestCSV"},
		{"scenario":"Экспорт Excel","c4_test":"internal/desk/evidence_test.go#TestExcel","test":"internal/desk/evidence_test.go#TestExcel","status":"skipped","report":"SKIP TestExcel"}
	]`
	if err := os.WriteFile(evFile, []byte(evJSON), 0600); err != nil {
		t.Fatal(err)
	}

	var posted atomic.Int32
	port := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		posted.Add(1)
		var payload struct {
			Action   string                      `json:"action"`
			Part     string                      `json:"part"`
			Evidence []openspec.ScenarioEvidence `json:"evidence"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode submit payload: %v", err)
		}
		if payload.Action != "submit" || payload.Part != "R1" || len(payload.Evidence) != 2 {
			t.Errorf("unexpected submit payload: %+v", payload)
		}
		if payload.Evidence[0].Status != openspec.EvidencePassed || payload.Evidence[1].Status != openspec.EvidenceSkipped {
			t.Errorf("unexpected evidence statuses: %+v", payload.Evidence)
		}
		fmt.Fprint(w, `{"request":81,"task":"u"}`)
	})

	// Submit reading evidence from JSON file.
	var out bytes.Buffer
	err := run(context.Background(), []string{
		"-port", port, "submit", "VRN-102", "-rev", "12", "-part", "R1", "-body", "Сборка зелёная", "-evidence", evFile,
	}, strings.NewReader(""), &out)
	if err != nil || !strings.Contains(out.String(), "#review-81") {
		t.Fatalf("submit with -evidence file failed: out=%q err=%v", out.String(), err)
	}

	// Submit reading wrapped evidence object from stdin.
	out.Reset()
	wrapped := `{"evidence":` + evJSON + `}`
	err = run(context.Background(), []string{
		"-port", port, "submit", "VRN-102", "-rev", "12", "-part", "R1", "-body", "Сборка зелёная", "-evidence", "-",
	}, strings.NewReader(wrapped), &out)
	if err != nil || posted.Load() != 2 {
		t.Fatalf("submit with -evidence stdin failed: out=%q err=%v posted=%d", out.String(), err, posted.Load())
	}

	// Reject invalid evidence payloads before posting.
	badStatusFile := filepath.Join(dir, "bad-status.json")
	os.WriteFile(badStatusFile, []byte(`[{"scenario":"CSV","test":"t#CSV","status":"green"}]`), 0600)
	c4OnlyPassedFile := filepath.Join(dir, "c4-only.json")
	os.WriteFile(c4OnlyPassedFile, []byte(`[{"scenario":"CSV","c4_test":"t#CSV","status":"passed"}]`), 0600)
	badTreeFile := filepath.Join(dir, "bad-tree.json")
	os.WriteFile(badTreeFile, []byte(`[{"scenario":"CSV","test":"t#CSV","status":"passed","tree_sha":"not-hex"}]`), 0600)

	for _, args := range [][]string{
		{"-port", port, "submit", "VRN-102", "-rev", "12", "-part", "R1", "-body", "ok", "-evidence", badStatusFile},
		{"-port", port, "submit", "VRN-102", "-rev", "12", "-part", "R1", "-body", "ok", "-evidence", c4OnlyPassedFile},
		{"-port", port, "submit", "VRN-102", "-rev", "12", "-part", "R1", "-body", "ok", "-evidence", badTreeFile},
		{"-port", port, "submit", "VRN-102", "-rev", "12", "-part", "R1", "-body", "-", "-evidence", "-"},
	} {
		out.Reset()
		if err := run(context.Background(), args, strings.NewReader("body"), &out); err == nil {
			t.Fatalf("expected rejection for %v", args)
		}
	}
	if posted.Load() != 2 {
		t.Fatalf("rejected evidence commands must not POST, posted=%d", posted.Load())
	}
}

func TestReviewOutputsSummaryStatusesC4SeparationAndHistory(t *testing.T) {
	shaA := strings.Repeat("a", 40)
	shaB := strings.Repeat("b", 40)
	treeB := strings.Repeat("e", 40)
	planBody, _ := json.Marshal([]row{{
		Text:           "Экспорт CSV и Excel",
		RequiredChecks: []string{"Экспорт CSV", "Экспорт Excel"},
	}})

	s := reviewEvidenceHistoryState(shaB, treeB, shaA, planBody)

	rawState, _ := json.Marshal(s)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/api/state" {
			io.WriteString(w, string(rawState))
			return
		}
		w.WriteHeader(404)
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	got12, err := invoke(port, "review 12")
	if err != nil {
		t.Fatalf("review 12 error: %v", err)
	}
	var rev12 struct {
		RequiredChecks  []string `json:"required_checks"`
		Criteria        []row    `json:"criteria"`
		EvidenceSummary struct {
			Label           string `json:"label"`
			Ready           bool   `json:"ready"`
			RequiredTotal   int    `json:"required_total"`
			RequiredPassed  int    `json:"required_passed"`
			RequiredSkipped int    `json:"required_skipped"`
			OptionalTotal   int    `json:"optional_total"`
			OptionalFailed  int    `json:"optional_failed"`
			OptionalMissing int    `json:"optional_missing"`
		} `json:"evidence_summary"`
		Scenarios []struct {
			Scenario    string `json:"scenario"`
			Required    bool   `json:"required"`
			Status      string `json:"status"`
			StatusLabel string `json:"status_label"`
			C4Test      string `json:"c4_test"`
			Foundation  struct {
				Test               string `json:"test"`
				RequirementVersion string `json:"requirement_version"`
				SHA                string `json:"sha"`
				TreeSHA            string `json:"tree_sha"`
				Report             string `json:"report"`
			} `json:"foundation"`
		} `json:"scenarios"`
	}
	if err := json.Unmarshal([]byte(got12), &rev12); err != nil {
		t.Fatalf("unmarshal review 12: %v\n%s", err, got12)
	}
	if rev12.EvidenceSummary.Label != "Проверен 1 из 2" || rev12.EvidenceSummary.Ready {
		t.Fatalf("unexpected summary: %+v", rev12.EvidenceSummary)
	}
	if !slices.Equal(rev12.RequiredChecks, []string{"Экспорт CSV", "Экспорт Excel"}) {
		t.Fatalf("unexpected required_checks: %+v", rev12.RequiredChecks)
	}
	if len(rev12.Criteria) != 1 || rev12.Criteria[0].Text != "Экспорт CSV и Excel" {
		t.Fatalf("plan criteria altered: %+v", rev12.Criteria)
	}
	if len(rev12.Scenarios) != 4 {
		t.Fatalf("expected 4 scenarios, got %d", len(rev12.Scenarios))
	}
	// Verify all 4 distinct statuses and labels, plus separation of C4 test link vs execution foundation.
	wantStatuses := [][2]string{
		{"passed", "Проверен"},
		{"skipped", "Пропущен"},
		{"failed", "Ошибка"},
		{"missing", "Нет данных"},
	}
	for i, want := range wantStatuses {
		sc := rev12.Scenarios[i]
		if sc.Status != want[0] || sc.StatusLabel != want[1] {
			t.Fatalf("scenario %d: got (%q, %q), want %+v", i, sc.Status, sc.StatusLabel, want)
		}
	}
	if rev12.Scenarios[0].C4Test != "internal/desk/evidence_test.go#TestCSV" ||
		rev12.Scenarios[0].Foundation.Test != "internal/desk/evidence_test.go#TestCSV" ||
		rev12.Scenarios[0].Foundation.RequirementVersion != "sha256:csvv1" ||
		rev12.Scenarios[0].Foundation.SHA != shaB ||
		rev12.Scenarios[0].Foundation.TreeSHA != treeB ||
		rev12.Scenarios[0].Foundation.Report != "PASS TestCSV (0.02s)" {
		t.Fatalf("unexpected CSV scenario foundation: %+v", rev12.Scenarios[0])
	}
	// Missing scenario still shows declarative C4 link separately while executed test is empty.
	if rev12.Scenarios[3].C4Test != "internal/desk/evidence_test.go#TestJSON" || rev12.Scenarios[3].Foundation.Test != "" {
		t.Fatalf("C4 link must stay separate from executed test: %+v", rev12.Scenarios[3])
	}

	// Prior SHA A review (request 11) preserves its own historical evidence independently.
	got11, err := invoke(port, "review 11")
	if err != nil {
		t.Fatalf("review 11 error: %v", err)
	}
	if !strings.Contains(got11, `"label":"Проверен 0 из 2"`) || !strings.Contains(got11, shaA) {
		t.Fatalf("prior SHA A review did not retain its own evidence: %s", got11)
	}
}

func reviewEvidenceHistoryState(shaB string, treeB string, shaA string, planBody []byte) state {
	var s state
	s.Project = "local"
	s.Data.Rev = 15
	s.Data.Tasks = []task{{
		Number:  130,
		ID:      "t-130",
		Title:   "Показать проверенные сценарии",
		Kind:    "work",
		Plan:    1,
		Request: 10,
		Verdict: "approve",
		State:   "results_due",
		Parts: []part{{
			Key:            "R1",
			Version:        1,
			Text:           "Экспорт CSV и Excel",
			State:          "review",
			Request:        12,
			RequiredChecks: []string{"Экспорт CSV", "Экспорт Excel"},
			ChecksDue:      []string{"Экспорт Excel"},
		}},
		History: []review{
			{
				ID:      12,
				Plan:    1,
				Key:     "R1",
				Body:    "Сборка зелёная (SHA B): CSV проверен, Excel пропущен",
				Ref:     "sha256:req12",
				Commits: map[string]string{"local": shaB},
				Evidence: []openspec.ScenarioEvidence{
					{
						Capability:         "mail",
						Requirement:        "Экспорт CSV",
						Scenario:           "Экспорт CSV",
						Required:           true,
						RequirementVersion: "sha256:csvv1",
						C4Test:             "internal/desk/evidence_test.go#TestCSV",
						Test:               "internal/desk/evidence_test.go#TestCSV",
						Status:             openspec.EvidencePassed,
						SHA:                shaB,
						TreeSHA:            treeB,
						Report:             "PASS TestCSV (0.02s)",
					},
					{
						Capability:         "mail",
						Requirement:        "Экспорт Excel",
						Scenario:           "Экспорт Excel",
						Required:           true,
						RequirementVersion: "sha256:excelv1",
						C4Test:             "internal/desk/evidence_test.go#TestExcel",
						Test:               "internal/desk/evidence_test.go#TestExcel",
						Status:             openspec.EvidenceSkipped,
						SHA:                shaB,
						Report:             "SKIP TestExcel (fixture off)",
					},
					{
						Scenario: "Необязательный PDF",
						Required: false,
						C4Test:   "internal/desk/evidence_test.go#TestPDF",
						Test:     "internal/desk/evidence_test.go#TestPDF",
						Status:   openspec.EvidenceFailed,
						SHA:      shaB,
						Report:   "FAIL TestPDF",
					},
					{
						Scenario: "Необязательный JSON",
						Required: false,
						C4Test:   "internal/desk/evidence_test.go#TestJSON",
						Status:   openspec.EvidenceMissing,
					},
				},
			},
			{
				ID:       11,
				Plan:     1,
				Key:      "R1",
				Body:     "Первая подача (SHA A)",
				Ref:      "sha256:req11",
				Decision: "return",
				Reason:   "Нужны тесты",
				Commits:  map[string]string{"local": shaA},
				Evidence: []openspec.ScenarioEvidence{
					{
						Scenario:           "Экспорт CSV",
						Required:           true,
						RequirementVersion: "sha256:csvv1",
						C4Test:             "internal/desk/evidence_test.go#TestCSV",
						Status:             openspec.EvidenceMissing,
					},
					{
						Scenario:           "Экспорт Excel",
						Required:           true,
						RequirementVersion: "sha256:excelv1",
						C4Test:             "internal/desk/evidence_test.go#TestExcel",
						Status:             openspec.EvidenceMissing,
					},
				},
			},
			{
				ID:       10,
				Plan:     1,
				Body:     string(planBody),
				Ref:      "sha256:plan10",
				Decision: "approve",
			},
		},
	}}
	return s
}

// Submit requires commit and tree IDs for passed evidence and preserves missing evidence.
func TestSubmitEvidenceAutoFillsAndPreservesTreeSHA(t *testing.T) {
	root, head := setupHookRepo(t)
	commitTree := checkoutGit(t, root, "rev-parse", "--verify", head+"^{tree}")
	wrongTree := strings.Repeat("f", 40)
	if wrongTree == commitTree {
		wrongTree = strings.Repeat("e", 40)
	}

	s := state{
		Project: "local",
		Repos:   map[string]struct{ Path, Branch string }{"local": {Path: root, Branch: "main"}},
	}
	s.Data.Rev = 20
	s.Data.Tasks = []task{{
		ID: "task-uuid-188", Number: 188, Repo: "local", Branch: "main", Plan: 1, Request: 1, Verdict: "approve", State: "results_due",
		Runs:  []binding{{ID: 5, Part: "R1", Plan: 1, Root: root, Branch: "feat/hook", Base: head, Holder: "agent"}},
		Parts: []part{{Key: "R1", State: "missing"}},
	}}
	rawState, _ := json.Marshal(s)

	var gotEvidence [][]openspec.ScenarioEvidence
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/state":
			io.WriteString(w, string(rawState))
		case r.Method == "POST" && r.URL.Path == "/api/action":
			var payload struct {
				Evidence []openspec.ScenarioEvidence `json:"evidence"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode submit: %v", err)
			}
			gotEvidence = append(gotEvidence, payload.Evidence)
			fmt.Fprint(w, `{"request":99,"task":"task-uuid-188"}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldWD)

	submit := func(items ...openspec.ScenarioEvidence) error {
		t.Helper()
		raw, err := json.Marshal(items)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		return run(t.Context(), []string{
			"-port", port, "submit", "VRN-188", "-rev", "20", "-part", "R1",
			"-run", "5", "-sha", head, "-holder", "agent", "-body", "Verified", "-evidence", "-",
		}, bytes.NewReader(raw), &out)
	}
	passed := openspec.ScenarioEvidence{
		Scenario: "VerifiedScenario", Test: "pkg/demo_test.go#TestDemo", Status: "passed",
		SHA: head, TreeSHA: commitTree,
		Report: fmt.Sprintf("eval=passed commit=%s tree=%s dirty=false checks=1 evidence_sha256=%s",
			head, commitTree, strings.Repeat("1", 64)),
	}
	for _, tc := range []struct {
		name, sha, tree, wantError string
	}{
		{"missing commit", "", commitTree, "непустой SHA коммита"},
		{"missing tree", head, "", "непустой tree_sha"},
		{"wrong tree", head, wrongTree, "не совпадает с деревом"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := passed
			item.SHA, item.TreeSHA = tc.sha, tc.tree
			if err := submit(item); err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("submit error = %v, want %q", err, tc.wantError)
			}
		})
	}
	if len(gotEvidence) != 0 {
		t.Fatalf("invalid evidence reached Desk: %+v", gotEvidence)
	}
	missing := openspec.ScenarioEvidence{Scenario: "MissingScenario", Status: "missing"}
	if err := submit(passed, missing); err != nil {
		t.Fatalf("submit failed: %v", err)
	}
	if len(gotEvidence) != 1 {
		t.Fatalf("expected one submission, got %d", len(gotEvidence))
	}
	if !slices.Equal(gotEvidence[0], []openspec.ScenarioEvidence{passed, missing}) {
		t.Fatalf("unexpected evidence payload: %+v", gotEvidence)
	}
}
