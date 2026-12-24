package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

const replayAsOf = "2026-01-31T12:00:00Z"

type replayTestRecord = map[string]any

func sampleReplayRecord(id, profile, skill, language, verdict string, failed bool) replayTestRecord {
	passed, failures := 1, 0
	if failed {
		passed, failures = 0, 1
	}
	record := replayTestRecord{
		"id": id, "runner_profile": profile, "skill_sha": skill, "recorded_at": replayAsOf,
		"workload": replayTestRecord{"subsystem": "internal/desk", "language": language, "task_kind": "fix", "diff_size": "small"},
		"episode": replayTestRecord{
			"schema_version": 1, "coverage": "full", "total_steps": 1,
			"test_runs": 1, "test_runs_passed": passed, "test_runs_failed": failures,
		},
	}
	if verdict != "" {
		record["first_review"] = replayTestRecord{"at": replayAsOf, "outcome": verdict}
	}
	return record
}

func replayTestBundle(t *testing.T, records []any, candidates ...replayTestRecord) string {
	t.Helper()
	data, err := json.Marshal(replayTestRecord{
		"schema_version": 1, "as_of": replayAsOf, "records": records, "candidates": candidates,
	})
	if err != nil {
		t.Fatal(err)
	}
	return writeReplayTestBundle(t, string(data))
}

func writeReplayTestBundle(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bundle.json")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func runReplayTestCLI(t *testing.T, path string, flags ...string) ([]byte, error) {
	t.Helper()
	var out, stderr bytes.Buffer
	args := append(slices.Clone(flags), "metrics", "replay", path)
	err := runWithProgram(t.Context(), "vrn", args, strings.NewReader(""), &out, &stderr)
	return out.Bytes(), err
}

type replayTestReport struct {
	Status   string `json:"status"`
	Records  int    `json:"input_records"`
	Coverage struct {
		Episodes          int `json:"episodes"`
		Difficult         int `json:"difficult"`
		Partial           int `json:"partial_no_reads"`
		None              int `json:"none"`
		Truncated         int `json:"truncated"`
		UnknownDifficulty int `json:"unknown_difficulty"`
	} `json:"coverage"`
	InvalidRecords     map[string]int `json:"invalid_records"`
	DuplicateRecords   int            `json:"duplicate_records"`
	ConflictingIDs     int            `json:"conflicting_ids"`
	ConflictingRecords int            `json:"conflicting_records"`
	Candidates         []struct {
		Profile string `json:"runner_profile"`
		Skill   string `json:"skill_sha"`
		Status  string `json:"status"`
		Strata  []struct {
			Difficult bool `json:"difficult_only"`
			Yield     struct {
				Denominator int     `json:"denominator"`
				Recent      float64 `json:"recent_equivalent"`
			} `json:"first_pass_yield"`
			TestSamples int `json:"episodes_with_test_outcomes"`
		} `json:"strata"`
	} `json:"candidates"`
	Comparisons []struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
		Strata []struct {
			Difficult bool     `json:"difficult_only"`
			Yield     *float64 `json:"first_pass_yield"`
			Retry     *float64 `json:"retry_incidence"`
			Loop      *float64 `json:"loop_incidence"`
			Failures  *float64 `json:"test_failure_incidence"`
		} `json:"shared_strata"`
	} `json:"comparisons"`
}

func decodeReplayTestReport(t *testing.T, data []byte) replayTestReport {
	t.Helper()
	var report replayTestReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("decode report: %v\n%s", err, data)
	}
	return report
}

func TestRunnerReplayOfflineComparisons(t *testing.T) {
	older := sampleReplayRecord("a-1", "codex", "skill-a", "go", "approve", true)
	older["recorded_at"] = "2026-01-01T12:00:00Z"
	older["first_review"] = replayTestRecord{"at": older["recorded_at"], "outcome": "approve"}
	older["retry"] = true
	regular := sampleReplayRecord("a-2", "codex", "skill-a", "go", "return", false)
	regular["retry"] = false
	difficult := sampleReplayRecord("b-1", "codex", "skill-b", "go", "return", true)
	difficult["episode"].(replayTestRecord)["coverage"] = "partial_no_reads"
	difficult["retry"] = false
	uncovered := sampleReplayRecord("b-2", "codex", "skill-b", "go", "approve", false)
	uncovered["episode"] = replayTestRecord{"schema_version": 1, "coverage": "none", "truncated": true}
	extra := sampleReplayRecord("a-3", "codex", "skill-a", "markdown", "approve", false)
	unmatched := sampleReplayRecord("c-1", "other", "skill-a", "typescript", "approve", true)
	records := []any{older, regular, difficult, uncovered, extra, unmatched}
	candidates := []replayTestRecord{
		{"runner_profile": "z-missing", "skill_sha": "skill-a"},
		{"runner_profile": "codex", "skill_sha": "skill-b"},
		{"runner_profile": "other", "skill_sha": "skill-a"},
		{"runner_profile": "codex", "skill_sha": "skill-a"},
	}

	var requests atomic.Int32
	desk := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer desk.Close()
	t.Setenv("VRN_SERVER_URL", desk.URL)
	marker, runnersConfig := replayRunnerSentinel(t)

	out, err := runReplayTestCLI(t, replayTestBundle(t, records, candidates...))
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(records)
	slices.Reverse(candidates)
	reordered, err := runReplayTestCLI(t, replayTestBundle(t, records, candidates...), "--server=://invalid")
	if err != nil || !bytes.Equal(out, reordered) {
		t.Fatalf("replayed output changed with input order or unavailable Desk (err %v)\n%s\n%s", err, out, reordered)
	}
	if requests.Load() != 0 {
		t.Fatalf("replay contacted Desk %d times", requests.Load())
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("runner invocation marker stat: %v", err)
	}
	if config, err := os.ReadFile(runnersConfig); err != nil || string(config) != replayRunnerConfig {
		t.Fatalf("runners.yaml changed: %q, %v", config, err)
	}

	report := decodeReplayTestReport(t, out)
	if report.Status != "comparable" || report.Coverage.Episodes != 6 || report.Coverage.Difficult != 3 ||
		report.Coverage.Partial != 1 || report.Coverage.None != 1 || report.Coverage.Truncated != 1 ||
		report.Coverage.UnknownDifficulty != 1 || len(report.Candidates) != 4 || len(report.Comparisons) != 6 {
		t.Fatalf("unexpected report: %s", out)
	}
	first, second, absent := report.Candidates[0], report.Candidates[1], report.Candidates[3]
	if first.Profile != "codex" || first.Skill != "skill-a" || second.Skill != "skill-b" ||
		absent.Status != "insufficient_evidence" || len(first.Strata) != 3 || len(second.Strata) != 2 {
		t.Fatalf("unexpected candidate strata: %s", out)
	}
	sample := first.Strata[0]
	if sample.Yield.Denominator != 2 || sample.Yield.Recent != 1.5 || sample.TestSamples != 2 {
		t.Fatalf("unexpected sample and decayed coverage: %+v", sample)
	}
	comparable := report.Comparisons[0]
	if comparable.Status != "comparable" || len(comparable.Strata) != 2 {
		t.Fatalf("unexpected shared workloads: %s", out)
	}
	all, hard := comparable.Strata[0], comparable.Strata[1]
	if all.Difficult || !hard.Difficult || all.Yield == nil || math.Abs(*all.Yield+1.0/6) > 1e-12 ||
		hard.Yield == nil || *hard.Yield != 1 || all.Retry == nil || *all.Retry != 1.0/3 ||
		all.Loop != nil || all.Failures == nil || *all.Failures != -0.5 {
		t.Fatalf("unexpected cohort differences: %s", out)
	}
	for i, reason := range []string{"no_common_workload", "candidate_absent"} {
		comparison := report.Comparisons[i+1]
		if comparison.Status != "insufficient_evidence" || comparison.Reason != reason || len(comparison.Strata) != 0 {
			t.Fatalf("expected %s: %s", reason, out)
		}
	}
}

const replayRunnerConfig = "default_profile: codex\nprofiles:\n  codex:\n    binary: codex\n"

func replayRunnerSentinel(t *testing.T) (string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	configDir := filepath.Join(home, ".vernier")
	if err := os.Mkdir(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(configDir, "runners.yaml")
	if err := os.WriteFile(config, []byte(replayRunnerConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", home)
	marker := filepath.Join(home, "runner-invoked")
	t.Setenv("REPLAY_TEST_RUNNER_MARKER", marker)
	for _, binary := range []string{"codex", "agy", "claude", "gemini", "vrn-desk"} {
		if err := os.WriteFile(filepath.Join(home, binary), []byte("#!/bin/sh\nprintf invoked > \"$REPLAY_TEST_RUNNER_MARKER\"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return marker, config
}

func TestRunnerReplayMalformedAndDuplicateRecords(t *testing.T) {
	valid := sampleReplayRecord("kept", "a", "sha", "go", "", false)
	conflictA := sampleReplayRecord("conflict", "a", "sha", "go", "approve", false)
	conflictB := sampleReplayRecord("conflict", "b", "sha", "go", "approve", false)
	invalidTrace := sampleReplayRecord("bad-trace", "a", "sha", "go", "", false)
	invalidTrace["episode"].(replayTestRecord)["test_runs_failed"] = -1
	futureReview := sampleReplayRecord("bad-review", "b", "sha", "go", "approve", false)
	futureReview["first_review"].(replayTestRecord)["at"] = "2026-02-01T12:00:00Z"
	noOutcome := sampleReplayRecord("missing-outcome", "b", "sha", "go", "", false)
	for _, record := range []replayTestRecord{valid, noOutcome} {
		record["episode"] = replayTestRecord{"schema_version": 1, "coverage": "none"}
	}
	invalidDuplicate := sampleReplayRecord("kept", "a", "sha", "go", "", false)
	delete(invalidDuplicate, "workload")
	records := []any{valid, valid, conflictA, conflictB, conflictA, invalidTrace, futureReview, noOutcome, invalidDuplicate, "bad record"}

	out, err := runReplayTestCLI(t, replayTestBundle(t, records))
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(records)
	reordered, err := runReplayTestCLI(t, replayTestBundle(t, records))
	if err != nil || !bytes.Equal(out, reordered) {
		t.Fatalf("reordered malformed bundle: %v\n%s\n%s", err, out, reordered)
	}
	report := decodeReplayTestReport(t, out)
	if report.Records != 10 || report.Coverage.Episodes != 2 || report.ConflictingIDs != 1 ||
		report.ConflictingRecords != 3 || report.DuplicateRecords != 1 || len(report.InvalidRecords) != 4 {
		t.Fatalf("unexpected import counts: %s", out)
	}
	for _, reason := range []string{"invalid_record_json", "invalid_metadata", "invalid_first_review", "invalid_episode"} {
		if report.InvalidRecords[reason] != 1 {
			t.Fatalf("missing rejection reason %s: %s", reason, out)
		}
	}
	if report.Status != "insufficient_evidence" || len(report.Comparisons) != 1 ||
		report.Comparisons[0].Reason != "no_shared_metric_samples" {
		t.Fatalf("missing observations should not act as zeros: %s", out)
	}
}

func TestRunnerReplayRejectsInvalidBundle(t *testing.T) {
	for name, payload := range map[string]string{
		"unsupported version": `{"schema_version":2,"as_of":"2026-01-31T12:00:00Z","records":[]}`,
		"missing as_of":       `{"schema_version":1,"records":[]}`,
		"missing records":     `{"schema_version":1,"as_of":"2026-01-31T12:00:00Z"}`,
		"multiple objects":    `{"schema_version":1,"as_of":"2026-01-31T12:00:00Z","records":[]} {}`,
	} {
		t.Run(name, func(t *testing.T) {
			if out, err := runReplayTestCLI(t, writeReplayTestBundle(t, payload)); err == nil || len(out) != 0 {
				t.Fatalf("malformed bundle returned %q, err=%v", out, err)
			}
		})
	}
}
