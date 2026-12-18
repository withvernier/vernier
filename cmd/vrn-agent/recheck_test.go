package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func recheckFixtureState() string {
	digest1 := strings.Repeat("1", 64)
	digest2 := strings.Repeat("2", 64)
	return fmt.Sprintf(`{
		"data": {
			"rev": 12,
			"tasks": [
				{
					"id": "grp-uuid",
					"number": 100,
					"kind": "group",
					"title": "Отчётность"
				},
				{
					"id": "csv-uuid",
					"number": 1,
					"kind": "work",
					"title": "Выгрузка CSV",
					"state": "evidence_complete",
					"plan": 1,
					"verdict": "approve",
					"parts": [{"key": "R1", "state": "accepted", "request": 10, "version": 1}]
				},
				{
					"id": "excel-uuid",
					"number": 2,
					"kind": "work",
					"title": "Выгрузка Excel",
					"state": "evidence_complete",
					"plan": 1,
					"verdict": "approve",
					"parts": [{"key": "R1", "state": "accepted", "request": 14, "version": 1}]
				},
				{
					"id": "comb-uuid",
					"number": 3,
					"kind": "work",
					"title": "Общая сверка сумм",
					"state": "checks_due",
					"plan": 1,
					"request": 15,
					"verdict": "approve",
					"parts": [{
						"key": "R1",
						"state": "accepted",
						"request": 16,
						"version": 1,
						"checks_due": ["input_versions"],
						"inputs": [
							{"task_id": "csv-uuid", "task": "VRN-1", "title": "Выгрузка CSV", "part": "R1", "request_id": 10, "version": 1, "criterion_rev": 1, "artifact_ref": "sha256:csv1"},
							{"task_id": "excel-uuid", "task": "VRN-2", "title": "Выгрузка Excel", "part": "R1", "request_id": 14, "version": 2, "criterion_rev": 1, "artifact_ref": "sha256:excel2"}
						]
					}],
					"input_checks": [
						{
							"id": 2,
							"plan": 1,
							"part": "R1",
							"digest": %q,
							"status": "pending",
							"is_latest": true,
							"opened_at": "2026-01-02T10:00:00Z",
							"inputs": [
								{"task_id": "csv-uuid", "task": "VRN-1", "title": "Выгрузка CSV", "part": "R1", "request_id": 10, "version": 1, "criterion_rev": 1, "artifact_ref": "sha256:csv1"},
								{"task_id": "excel-uuid", "task": "VRN-2", "title": "Выгрузка Excel", "part": "R1", "request_id": 14, "version": 2, "criterion_rev": 1, "artifact_ref": "sha256:excel2"}
							]
						},
						{
							"id": 1,
							"plan": 1,
							"part": "R1",
							"digest": %q,
							"status": "superseded_passed",
							"is_latest": false,
							"opened_at": "2026-01-01T10:00:00Z",
							"passed": true,
							"evidence": "Суммы CSV v1 и Excel v1 совпадают",
							"actor": "local",
							"observed_at": "2026-01-01T10:05:00Z",
							"inputs": [
								{"task_id": "csv-uuid", "task": "VRN-1", "title": "Выгрузка CSV", "part": "R1", "request_id": 10, "version": 1, "criterion_rev": 1, "artifact_ref": "sha256:csv1"},
								{"task_id": "excel-uuid", "task": "VRN-2", "title": "Выгрузка Excel", "part": "R1", "request_id": 12, "version": 1, "criterion_rev": 1, "artifact_ref": "sha256:excel1"}
							]
						}
					]
				},
				{
					"id": "unbound-uuid",
					"number": 4,
					"kind": "work",
					"title": "Независимый отчёт",
					"state": "results_due",
					"plan": 1,
					"request": 17,
					"verdict": "approve",
					"parts": [{"key": "R1", "state": "missing", "version": 1}]
				},
				{
					"id": "plan-uuid",
					"number": 5,
					"kind": "work",
					"title": "Новая сверка",
					"state": "needs_plan"
				}
			],
			"letters": [],
			"sources": []
		}
	}`, digest2, digest1)
}

func startRecheckServer(t *testing.T, onAction func(http.ResponseWriter, *http.Request)) int {
	t.Helper()
	snap := recheckFixtureState()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/api/state" {
			fmt.Fprint(w, snap)
			return
		}
		if r.Method == "POST" && r.URL.Path == "/api/action" && onAction != nil {
			onAction(w, r)
			return
		}
		http.Error(w, "unexpected", http.StatusBadRequest)
	}))
	t.Cleanup(srv.Close)
	port, err := strconv.Atoi(strings.Split(srv.URL, ":")[2])
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func invokeArgs(t *testing.T, port int, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	full := append([]string{"-port", strconv.Itoa(port)}, args...)
	err := run(t.Context(), full, strings.NewReader("подтверждено из stdin"), &out)
	return out.String(), err
}

func TestRecheckPlanWithDeclaredInputs(t *testing.T) {
	var captured map[string]any
	port := startRecheckServer(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode action: %v", err)
		}
		fmt.Fprint(w, `{"request":42}`)
	})

	got, err := invokeArgs(t, port, "plan", "VRN-5", "-rev", "12",
		"-row", "Сверить суммы CSV и Excel",
		"-input", "VRN-1:R1",
		"-input", "VRN-2:R1",
	)
	if err != nil {
		t.Fatalf("plan with inputs failed: %v", err)
	}
	if !strings.Contains(got, "#review-42") {
		t.Fatalf("expected review link in output: %s", got)
	}
	rows, ok := captured["rows"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("unexpected rows payload: %+v", captured)
	}
	row0 := rows[0].(map[string]any)
	inputs := row0["inputs"].([]any)
	if len(inputs) != 2 {
		t.Fatalf("expected 2 inputs, got %+v", inputs)
	}
	in0 := inputs[0].(map[string]any)
	in1 := inputs[1].(map[string]any)
	if in0["task"] != "csv-uuid" || in0["part"] != "R1" || in1["task"] != "excel-uuid" || in1["part"] != "R1" {
		t.Fatalf("unexpected resolved input refs: %+v", inputs)
	}

	// Invalid -input cases must fail before calling server.
	for _, bad := range [][]string{
		{"plan", "VRN-5", "-rev", "12", "-input", "VRN-1:R1", "-row", "Текст"},
		{"plan", "VRN-5", "-rev", "12", "-row", "Текст", "-input", "VRN-999:R1"},
		{"plan", "VRN-5", "-rev", "12", "-row", "Текст", "-input", "VRN-100:R1"},
		{"plan", "VRN-5", "-rev", "12", "-row", "Текст", "-input", "badformat"},
		{"plan", "VRN-5", "-rev", "12", "-row", "Текст", "-input", "VRN-1:R1", "-input", "VRN-1:R1"},
	} {
		if out, err := invokeArgs(t, port, bad...); err == nil || out != "" {
			t.Fatalf("expected error for %v, got out=%q err=%v", bad, out, err)
		}
	}
}

func TestRecheckBriefNextShow(t *testing.T) {
	port := startRecheckServer(t, nil)
	origin := fmt.Sprintf("http://127.0.0.1:%d", port)

	// 1. brief surfaces pending recheck pair with links to both inputs, without touching unbound task.
	briefRaw, err := invokeArgs(t, port, "brief")
	if err != nil {
		t.Fatalf("brief failed: %v", err)
	}
	var brief map[string]any
	if err := json.Unmarshal([]byte(briefRaw), &brief); err != nil {
		t.Fatal(err)
	}
	tasks := brief["tasks"].([]any)
	var combBrief, unboundBrief map[string]any
	for _, raw := range tasks {
		row := raw.(map[string]any)
		if row["task"] == "VRN-3" {
			combBrief = row
		}
		if row["task"] == "VRN-4" {
			unboundBrief = row
		}
	}
	if combBrief == nil || unboundBrief == nil {
		t.Fatalf("missing tasks in brief: %s", briefRaw)
	}
	if _, has := unboundBrief["rechecks"]; has {
		t.Fatalf("unbound task must not have rechecks in brief: %+v", unboundBrief)
	}
	rechecks := combBrief["rechecks"].([]any)
	if len(rechecks) != 1 {
		t.Fatalf("expected 1 pending recheck in brief, got %+v", rechecks)
	}
	rc := rechecks[0].(map[string]any)
	if rc["id"].(float64) != 2 || rc["status"] != "pending" {
		t.Fatalf("unexpected pending recheck: %+v", rc)
	}
	rcInputs := rc["inputs"].([]any)
	if len(rcInputs) != 2 {
		t.Fatalf("expected 2 input links in recheck, got %+v", rcInputs)
	}
	inCSV := rcInputs[0].(map[string]any)
	inExcel := rcInputs[1].(map[string]any)
	if inCSV["url"] != origin+"/#review-10" || inCSV["task_url"] != origin+"/#VRN-1" || inCSV["version"].(float64) != 1 {
		t.Fatalf("unexpected CSV link in brief: %+v", inCSV)
	}
	if inExcel["url"] != origin+"/#review-14" || inExcel["task_url"] != origin+"/#VRN-2" || inExcel["version"].(float64) != 2 {
		t.Fatalf("unexpected Excel link in brief: %+v", inExcel)
	}

	// 2. next on combined task reports next="checks", pending pair with both links, and history.
	nextRaw, err := invokeArgs(t, port, "next", "VRN-3")
	if err != nil {
		t.Fatalf("next VRN-3 failed: %v", err)
	}
	var nextObj map[string]any
	if err := json.Unmarshal([]byte(nextRaw), &nextObj); err != nil {
		t.Fatal(err)
	}
	if nextObj["next"] != "checks" || nextObj["state"] != "checks_due" {
		t.Fatalf("unexpected next VRN-3 state: %+v", nextObj)
	}
	if len(nextObj["rechecks"].([]any)) != 1 || len(nextObj["input_checks"].([]any)) != 2 {
		t.Fatalf("expected 1 pending recheck and 2 history entries in next: %+v", nextObj)
	}

	// 3. next on unbound task has no recheck fields.
	unboundNextRaw, err := invokeArgs(t, port, "next", "VRN-4")
	if err != nil {
		t.Fatalf("next VRN-4 failed: %v", err)
	}
	var unboundNext map[string]any
	if err := json.Unmarshal([]byte(unboundNextRaw), &unboundNext); err != nil {
		t.Fatal(err)
	}
	if unboundNext["next"] != "prepare_result" {
		t.Fatalf("unexpected unbound next: %+v", unboundNext)
	}
	if _, has := unboundNext["rechecks"]; has {
		t.Fatalf("unbound next must not have rechecks: %+v", unboundNext)
	}
	if _, has := unboundNext["input_checks"]; has {
		t.Fatalf("unbound next must not have input_checks: %+v", unboundNext)
	}

	// 4. show on combined task surfaces pending recheck, links to both inputs, and prior v1 history.
	assertShowSurfacesRecheckHistory(t, port, origin)
}

func assertShowSurfacesRecheckHistory(t *testing.T, port int, origin string) {
	t.Helper()
	showRaw, err := invokeArgs(t, port, "show", "VRN-3")
	if err != nil {
		t.Fatalf("show VRN-3 failed: %v", err)
	}
	var showObj map[string]any
	if err := json.Unmarshal([]byte(showRaw), &showObj); err != nil {
		t.Fatal(err)
	}
	history := showObj["input_checks"].([]any)
	if len(history) != 2 {
		t.Fatalf("expected 2 input_checks in show, got %+v", history)
	}
	prior := history[1].(map[string]any)
	if prior["status"] != "superseded_passed" || prior["evidence"] != "Суммы CSV v1 и Excel v1 совпадают" {
		t.Fatalf("unexpected prior check in show: %+v", prior)
	}
	priorInputs := prior["inputs"].([]any)
	if priorInputs[1].(map[string]any)["url"] != origin+"/#review-12" {
		t.Fatalf("expected prior Excel v1 link #review-12, got %+v", priorInputs[1])
	}

	// 5. show on unbound task has no rechecks/input_checks.
	unboundShowRaw, err := invokeArgs(t, port, "show", "VRN-4")
	if err != nil {
		t.Fatalf("show VRN-4 failed: %v", err)
	}
	var unboundShow map[string]any
	if err := json.Unmarshal([]byte(unboundShowRaw), &unboundShow); err != nil {
		t.Fatal(err)
	}
	if _, has := unboundShow["rechecks"]; has {
		t.Fatalf("unbound show must not have rechecks: %+v", unboundShow)
	}
	if _, has := unboundShow["input_checks"]; has {
		t.Fatalf("unbound show must not have input_checks: %+v", unboundShow)
	}
}

func TestRecheckRecordOutcome(t *testing.T) {
	var captured map[string]any
	port := startRecheckServer(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode action: %v", err)
		}
		fmt.Fprint(w, `{"check":2}`)
	})

	// Pass check #2 with stdin body; digest is automatically pinned from snapshot.
	got, err := invokeArgs(t, port, "check", "VRN-3", "-rev", "12", "-check", "2", "-pass", "-body", "-")
	if err != nil {
		t.Fatalf("check -pass failed: %v", err)
	}
	if captured["action"] != "record_input_check" || captured["passed"] != true || captured["id"].(float64) != 2 || captured["digest"] != strings.Repeat("2", 64) || captured["body"] != "подтверждено из stdin" {
		t.Fatalf("unexpected check payload: %+v", captured)
	}
	if !strings.Contains(got, `"passed":true`) || !strings.Contains(got, "#review-14") {
		t.Fatalf("unexpected check response: %s", got)
	}

	// Fail check #2 with explicit reason.
	got, err = invokeArgs(t, port, "check", "VRN-3", "-rev", "12", "-check", "2", "-fail", "-body", "Расхождение сумм")
	if err != nil {
		t.Fatalf("check -fail failed: %v", err)
	}
	if captured["passed"] != false || captured["body"] != "Расхождение сумм" {
		t.Fatalf("unexpected fail payload: %+v", captured)
	}
	if !strings.Contains(got, `"passed":false`) {
		t.Fatalf("unexpected fail response: %s", got)
	}

	// Invalid invocations must fail cleanly.
	for _, bad := range [][]string{
		{"check", "VRN-3", "-rev", "12", "-check", "2", "-body", "missing verdict"},
		{"check", "VRN-3", "-rev", "12", "-check", "2", "-pass", "-fail", "-body", "both"},
		{"check", "VRN-3", "-rev", "12", "-check", "2", "-fail"},
		{"check", "VRN-3", "-rev", "11", "-check", "2", "-pass"},
		{"check", "VRN-3", "-rev", "12", "-check", "99", "-pass"},
		{"check", "VRN-3", "-rev", "12", "-check", "2", "-pass", "-digest", "not-a-sha"},
	} {
		if out, err := invokeArgs(t, port, bad...); err == nil || out != "" {
			t.Fatalf("expected error for %v, got out=%q err=%v", bad, out, err)
		}
	}
}
