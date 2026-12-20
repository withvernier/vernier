package integration_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/observability"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func writeRepoFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func seedOOBOpenSpecCatalog(t *testing.T, f *projectFixture) {
	t.Helper()
	root := f.app.repos[f.app.project].Path
	f.git("switch", "main")
	writeRepoFile(t, root, "go.mod", "module example.com/oobtest\n\ngo 1.24\n")
	writeRepoFile(t, root, "internal/billing/billing.go", "package billing\n\nfunc Charge() int { return 1 }\n")
	writeRepoFile(t, root, "internal/billing/billing_test.go", "package billing\n\nimport \"testing\"\n\nfunc TestCharge(t *testing.T) {}\n")
	writeRepoFile(t, root, "internal/api/api.go", "package api\n\nimport \"example.com/oobtest/internal/billing\"\n\nfunc Handle() int { return billing.Charge() }\n")
	writeRepoFile(t, root, "internal/api/api_test.go", "package api\n\nimport \"testing\"\n\nfunc TestHandle(t *testing.T) {}\n")
	writeRepoFile(t, root, "openspec/specs/billing-core/spec.md", "# billing-core Specification\n\n## Purpose\n\nBilling rules.\n\n## Requirements\n\n### Requirement: Charge execution\nBilling SHALL charge accurately.\n\n#### Scenario: Charge succeeds\n- **WHEN** Charge runs\n- **THEN** it returns 1\n- Test: `internal/billing/billing_test.go#TestCharge`\n")
	writeRepoFile(t, root, "docs/adr/ADR-0001-billing.md", "---\nstatus: accepted\naffects_c4: [billing]\ncapabilities: [billing-core]\n---\n# ADR-0001: Billing core boundary\n\n## Контекст\n\nBilling is isolated.\n\n## Решение\n\nKeep billing independent from api.\n")
	writeRepoFile(t, root, "openspec/architecture.yaml", `system:
  id: oobtest
  name: OOB Test System
people:
  - id: operator
    name: Operator
external:
  - id: bank
    name: Bank
containers:
  - id: server
    name: Server
components:
  - id: api
    name: API
    container: server
    code: [internal/api]
    capabilities: [billing-core]
  - id: billing
    name: Billing
    container: server
    code: [internal/billing]
    capabilities: [billing-core]
relations:
  - from: operator
    to: api
    label: calls
  - from: api
    to: billing
    label: charges
  - from: billing
    to: bank
    label: settles
traces:
  - component: api
    file: internal/api/api.go
    symbol: Handle
    test: internal/api/api_test.go#TestHandle
  - component: billing
    file: internal/billing/billing.go
    symbol: Charge
    test: internal/billing/billing_test.go#TestCharge
`)
	f.git("add", "--", ".")
	f.git("commit", "-m", "chore: seed openspec catalog")
	if _, err := f.app.search().ReadKnowledge(t.Context()); err != nil {
		t.Fatalf("seeded openspec catalog invalid: %v", err)
	}
	f.git("switch", "feat/one")
}

func doOOBJSON(t *testing.T, h http.Handler, method, path string, asAgent bool, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(raw)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, origin+path, rdr)
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if asAgent {
		req.Header.Set("X-VRN-Actor", "agent")
	} else {
		attachOperatorSession(req, h, testHost)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestOOBFirstRunCursorNoHistoricalSpam(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	f.git("switch", "main")
	writeRepoFile(t, repo.Path, "hist1.txt", "1\n")
	f.git("add", "hist1.txt")
	f.git("commit", "-m", "hist: one")
	writeRepoFile(t, repo.Path, "hist2.txt", "2\n")
	f.git("add", "hist2.txt")
	f.git("commit", "-m", "hist: two")
	head := f.git("rev-parse", "main")
	f.git("switch", "feat/one")

	f.read(t)
	revBefore := f.Rev

	if err := f.app.mergeService().ObserveOutOfBandCommits(t.Context()); err != nil {
		t.Fatal(err)
	}
	var cursor string
	if err := f.app.db.QueryRow(t.Context(), `select last_seen_sha from git_main_cursor where repo=$1 and branch=$2`, repo.Key, repo.Branch).Scan(&cursor); err != nil {
		t.Fatalf("cursor not initialized: %v", err)
	}
	if cursor != head {
		t.Fatalf("cursor=%s want %s", cursor, head)
	}
	var oobCount int
	if err := f.app.db.QueryRow(t.Context(), `select count(*) from git_oob_commit`).Scan(&oobCount); err != nil {
		t.Fatal(err)
	}
	if oobCount != 0 {
		t.Fatalf("first run spammed %d OOB commits", oobCount)
	}
	f.read(t)
	if f.Rev != revBefore {
		t.Fatalf("first run bumped rev from %d to %d", revBefore, f.Rev)
	}
	// Second run with unchanged HEAD is a no-op.
	if err := f.app.mergeService().ObserveOutOfBandCommits(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := f.app.db.QueryRow(t.Context(), `select count(*) from git_oob_commit`).Scan(&oobCount); err != nil {
		t.Fatal(err)
	}
	if oobCount != 0 {
		t.Fatalf("no-op run created %d OOB commits", oobCount)
	}
}

func TestOOBHarnessFFAndThreeWayMergeZeroFalsePositives(t *testing.T) {
	f := newMergeFixture(t)
	dir := isolateMergeHome(t)
	repo := f.app.repos[f.app.project]

	// Initialize cursor at baseline.
	if err := f.app.mergeService().ObserveOutOfBandCommits(t.Context()); err != nil {
		t.Fatal(err)
	}

	// 1. Multi-commit FF merge via harness (two accepted commits on feat/one merged together).
	f.git("switch", "feat/one")
	id1 := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "ff task 1"}, 200)
	f.post(t, Command{Action: "plan", Task: id1, Rows: []Criteria{{Text: "ff change 1", Paths: []string{"ff1.txt"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	start1 := Command{Rev: f.Rev, Action: "start", Task: id1, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: f.git("rev-parse", "HEAD")}
	run1 := acceptedAction(t, postFeature(f.handler, start1)).Run
	f.read(t)
	writeRepoFile(t, repo.Path, "ff1.txt", "a\n")
	f.git("add", "ff1.txt")
	f.git("commit", "-m", "feat: ff step 1")
	sha1a := f.git("rev-parse", "HEAD")
	f.post(t, Command{Action: "submit", Task: id1, Part: "R1", Root: repo.Path, Branch: "feat/one", Run: run1, SHA: sha1a, Body: "tested"}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Parts[0].Request}, 200)

	id1b := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "ff task 2"}, 200)
	f.post(t, Command{Action: "plan", Task: id1b, Rows: []Criteria{{Text: "ff change 2", Paths: []string{"ff2.txt"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[1].Request}, 200)
	start1b := Command{Rev: f.Rev, Action: "start", Task: id1b, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: sha1a}
	run1b := acceptedAction(t, postFeature(f.handler, start1b)).Run
	f.read(t)
	writeRepoFile(t, repo.Path, "ff2.txt", "b\n")
	f.git("add", "ff2.txt")
	f.git("commit", "-m", "feat: ff step 2")
	sha1 := f.git("rev-parse", "HEAD")
	f.post(t, Command{Action: "submit", Task: id1b, Part: "R1", Root: repo.Path, Branch: "feat/one", Run: run1b, SHA: sha1, Body: "tested"}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[1].Parts[0].Request}, 200)

	rec := f.merge(t, f.confirmation(sha1))
	if rec.Code != 200 {
		t.Fatalf("FF merge failed: %d %s", rec.Code, rec.Body.String())
	}
	var logKind string
	if err := f.app.db.QueryRow(t.Context(), `select merge_kind from harness_merge_log where applied_sha=$1`, sha1).Scan(&logKind); err != nil || logKind != "ff" {
		t.Fatalf("expected harness_merge_log ff for %s, got %q err=%v", sha1, logKind, err)
	}
	if err := f.app.mergeService().ObserveOutOfBandCommits(t.Context()); err != nil {
		t.Fatal(err)
	}
	var oobCount int
	if err := f.app.db.QueryRow(t.Context(), `select count(*) from git_oob_commit`).Scan(&oobCount); err != nil {
		t.Fatal(err)
	}
	if oobCount != 0 {
		t.Fatalf("FF merge triggered %d OOB false positives", oobCount)
	}

	// 2. 3-way merge via harness.
	f.git("switch", "feat/one")
	id2 := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "3way task"}, 200)
	f.post(t, Command{Action: "plan", Task: id2, Rows: []Criteria{{Text: "3way change", Paths: []string{"tw.txt"}, RequiredChecks: []string{"unit"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[2].Request}, 200)
	start2 := Command{Rev: f.Rev, Action: "start", Task: id2, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: f.git("rev-parse", "HEAD")}
	run2 := acceptedAction(t, postFeature(f.handler, start2)).Run
	f.read(t)
	writeRepoFile(t, repo.Path, "tw.txt", "tw\n")
	f.git("add", "tw.txt")
	f.git("commit", "-m", "feat: three-way branch commit")
	sha2 := f.git("rev-parse", "HEAD")
	tree2 := f.git("rev-parse", "--verify", sha2+"^{tree}")
	f.recordPassedCheckOutcome(t, run2, id2, repo, "feat/one", sha2, tree2, "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	f.post(t, Command{
		Action: "submit", Task: id2, Part: "R1", Root: repo.Path, Branch: "feat/one", Run: run2, SHA: sha2, Body: "tested",
		Evidence: []openspec.ScenarioEvidence{{Scenario: "unit", Status: "passed", Test: "TestUnit", SHA: sha2, TreeSHA: tree2, Report: validEvalScenarioReport(sha2, tree2)}},
	}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[2].Parts[0].Request}, 200)

	// Advance main directly to force a 3-way merge, and advance cursor past this baseline commit.
	f.git("switch", "main")
	writeRepoFile(t, repo.Path, "main-only.txt", "m\n")
	f.git("add", "main-only.txt")
	f.git("commit", "-m", "chore: diverge main")
	divergedMain := f.git("rev-parse", "main")
	f.git("switch", "feat/one")
	if _, err := f.app.db.Exec(t.Context(), `update git_main_cursor set last_seen_sha=$3 where repo=$1 and branch=$2`, repo.Key, repo.Branch, divergedMain); err != nil {
		t.Fatal(err)
	}
	rawPolicy, _ := json.Marshal(map[string]any{
		"*": map[string]any{"command": "true", "accept_verified_scenarios": true},
	})
	if err := os.WriteFile(filepath.Join(dir, repo.Key+".json"), rawPolicy, 0o600); err != nil {
		t.Fatal(err)
	}
	f.read(t)
	rec = f.merge(t, f.confirmation(sha2))
	if rec.Code != 200 {
		t.Fatalf("3-way merge failed: %d %s", rec.Code, rec.Body.String())
	}
	mergedHead := f.git("rev-parse", "main")
	if err := f.app.db.QueryRow(t.Context(), `select merge_kind from harness_merge_log where applied_sha=$1`, mergedHead).Scan(&logKind); err != nil || logKind != "three_way" {
		t.Fatalf("expected harness_merge_log three_way for %s, got %q err=%v", mergedHead, logKind, err)
	}
	if err := f.app.mergeService().ObserveOutOfBandCommits(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := f.app.db.QueryRow(t.Context(), `select count(*) from git_oob_commit`).Scan(&oobCount); err != nil {
		t.Fatal(err)
	}
	if oobCount != 0 {
		t.Fatalf("3-way merge triggered %d OOB false positives", oobCount)
	}
}

func TestOOBDirectCommitImpactDriftAndResolution(t *testing.T) {
	f := newProjectFixture(t)
	seedOOBOpenSpecCatalog(t, f)
	repo := f.app.repos[f.app.project]

	// Start an active run whose scope overlaps internal/billing/.
	f.read(t)
	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Billing refactor"}, 200)
	f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{{Text: "update billing", Paths: []string{"internal/billing/"}}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, 200)
	f.git("switch", "-C", "feat/billing", "main")
	start := Command{Rev: f.Rev, Action: "start", Task: taskID, Part: "R1", Root: repo.Path, Branch: "feat/billing", SHA: f.git("rev-parse", "HEAD")}
	if acceptedAction(t, postFeature(f.handler, start)).Run == 0 {
		t.Fatal("missing run")
	}
	f.read(t)

	// Record a claim verified against internal/billing/billing.go before the OOB commit.
	oldContent, err := os.ReadFile(filepath.Join(repo.Path, "internal/billing/billing.go"))
	if err != nil {
		t.Fatal(err)
	}
	oldSum := sha256.Sum256(oldContent)
	claimRec := doOOBJSON(t, f.handler, http.MethodPost, "/api/claims", false, map[string]any{
		"statement": "Billing Charge returns 1",
		"topic_key": "billing",
		"scope":     map[string]any{"paths": []string{"internal/billing/billing.go"}},
	})
	if claimRec.Code != 200 && claimRec.Code != 201 {
		t.Fatalf("create claim: %d %s", claimRec.Code, claimRec.Body.String())
	}
	var createdClaim knowledge.ClaimView
	if err := json.Unmarshal(claimRec.Body.Bytes(), &createdClaim); err != nil {
		t.Fatal(err)
	}
	evRec := doOOBJSON(t, f.handler, http.MethodPost, "/api/claims/"+createdClaim.ID+"/evidence", false, map[string]any{
		"kind":     "observation",
		"relation": "supports",
		"source_ref": map[string]any{
			"inputs": []map[string]any{{
				"kind":           "git_file",
				"path":           "internal/billing/billing.go",
				"content_sha256": hex.EncodeToString(oldSum[:]),
			}},
		},
	})
	if evRec.Code != 200 && evRec.Code != 201 {
		t.Fatalf("add claim evidence: %d %s", evRec.Code, evRec.Body.String())
	}

	// Initialize cursor at current main.
	if err := f.app.mergeService().ObserveOutOfBandCommits(t.Context()); err != nil {
		t.Fatal(err)
	}

	// Direct commit to main touching internal/billing/billing.go (also introducing a forbidden import to trigger Reflexion drift!).
	f.git("switch", "main")
	writeRepoFile(t, repo.Path, "internal/billing/billing.go", "package billing\n\nimport _ \"example.com/oobtest/internal/api\"\n\nfunc Charge() int { return 42 }\n")
	f.git("add", "internal/billing/billing.go")
	f.git("commit", "-m", "hotfix: bump billing charge directly")
	oobSHA := f.git("rev-parse", "main")
	f.git("switch", "feat/billing")

	revBefore := f.Rev
	if err := f.app.mergeService().ObserveOutOfBandCommits(t.Context()); err != nil {
		t.Fatal(err)
	}

	// Verify /api/state contains oob_commits and channel='git' letter.
	oob := assertOOBStateAndRunImpact(t, f, revBefore, oobSHA, taskID)

	// Verify /api/day reports pending OOB commit.
	dayRec := doOOBJSON(t, f.handler, http.MethodGet, "/api/day", false, nil)
	if dayRec.Code != 200 {
		t.Fatalf("GET /api/day: %d %s", dayRec.Code, dayRec.Body.String())
	}
	var dayResp observability.DaySummaryResponse
	if err := json.Unmarshal(dayRec.Body.Bytes(), &dayResp); err != nil {
		t.Fatal(err)
	}
	if dayResp.OutOfBandCount != 1 || len(dayResp.OutOfBand) != 1 || dayResp.OutOfBand[0].CommitSHA != oobSHA {
		t.Fatalf("unexpected day summary OOB: count=%d items=%+v", dayResp.OutOfBandCount, dayResp.OutOfBand)
	}

	// Verify POST /api/oob/{id}/check-drift works for both operator and agent and returns stale_claims + divergences.
	assertOOBDriftAndOperatorResolution(t, f, oob, oobSHA, createdClaim, taskID, repo)
}

type oobStateView struct {
	ID                 int64                    `json:"id"`
	CommitSHA          string                   `json:"commit_sha"`
	AffectedC4         []string                 `json:"affected_c4"`
	AffectedSpecs      []string                 `json:"affected_specs"`
	AffectedADRs       []string                 `json:"affected_adrs"`
	ActiveTaskOverlaps []deskkit.OOBTaskOverlap `json:"active_task_overlaps"`
	ReflexionOK        *bool                    `json:"reflexion_ok"`
	LetterID           int64                    `json:"letter_id"`
	Status             string                   `json:"status"`
}

func assertOOBStateAndRunImpact(t *testing.T, f *projectFixture, revBefore int64, oobSHA string, taskID string) oobStateView {
	t.Helper()
	stateRec := doOOBJSON(t, f.handler, http.MethodGet, "/api/state", false, nil)
	if stateRec.Code != 200 {
		t.Fatalf("GET /api/state: %d %s", stateRec.Code, stateRec.Body.String())
	}
	var stateEnv struct {
		Data struct {
			Rev        int64          `json:"rev"`
			OOBCommits []oobStateView `json:"oob_commits"`
			Letters    []struct {
				ID         int64  `json:"id"`
				Title      string `json:"title"`
				Status     string `json:"status"`
				Provenance *struct {
					Channel         string `json:"channel"`
					Integrity       string `json:"integrity"`
					Confidentiality string `json:"confidentiality"`
					SuggestedTaskID string `json:"suggested_task_id"`
				} `json:"provenance"`
			} `json:"letters"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stateRec.Body.Bytes(), &stateEnv); err != nil {
		t.Fatal(err)
	}
	stateDoc := stateEnv.Data
	if stateDoc.Rev <= revBefore || len(stateDoc.OOBCommits) != 1 {
		t.Fatalf("expected 1 OOB commit and bumped rev, got rev=%d (was %d) count=%d", stateDoc.Rev, revBefore, len(stateDoc.OOBCommits))
	}
	oob := stateDoc.OOBCommits[0]
	if oob.CommitSHA != oobSHA || oob.Status != "pending" || oob.LetterID == 0 {
		t.Fatalf("unexpected OOB record: %+v", oob)
	}
	if !slices.Contains(oob.AffectedC4, "billing") || !slices.Contains(oob.AffectedSpecs, "billing-core") || !slices.Contains(oob.AffectedADRs, "ADR-0001") {
		t.Fatalf("missing C4/Spec/ADR mapping: c4=%v specs=%v adrs=%v", oob.AffectedC4, oob.AffectedSpecs, oob.AffectedADRs)
	}
	if len(oob.ActiveTaskOverlaps) != 1 || oob.ActiveTaskOverlaps[0].TaskID != taskID || !slices.Contains(oob.ActiveTaskOverlaps[0].OverlappingPaths, "internal/billing/billing.go") {
		t.Fatalf("unexpected overlaps: %+v", oob.ActiveTaskOverlaps)
	}
	if oob.ReflexionOK == nil || *oob.ReflexionOK {
		t.Fatalf("expected reflexion_ok=false for undeclared billing->api import, got %v", oob.ReflexionOK)
	}
	foundLetter := false
	for _, l := range stateDoc.Letters {
		if l.ID == oob.LetterID {
			foundLetter = true
			if l.Provenance == nil || l.Provenance.Channel != "git" || l.Provenance.Integrity != "untrusted" || l.Provenance.SuggestedTaskID != taskID {
				t.Fatalf("unexpected letter provenance: %+v", l.Provenance)
			}
			if !strings.Contains(l.Title, "Прямой коммит в main:") {
				t.Fatalf("unexpected title: %q", l.Title)
			}
		}
	}
	if !foundLetter {
		t.Fatalf("OOB letter %d not found in /api/state", oob.LetterID)
	}
	return oob
}

func assertOOBDriftAndOperatorResolution(t *testing.T, f *projectFixture, oob oobStateView, oobSHA string, createdClaim knowledge.ClaimView, taskID string, repo gitcheck.Repository) {
	t.Helper()
	for _, asAgent := range []bool{false, true} {
		driftRec := doOOBJSON(t, f.handler, http.MethodPost, fmt.Sprintf("/api/oob/%d/check-drift", oob.ID), asAgent, nil)
		if driftRec.Code != 200 {
			t.Fatalf("check-drift (agent=%v): %d %s", asAgent, driftRec.Code, driftRec.Body.String())
		}
		var drift integration.OobDriftCheckResponse
		if err := json.Unmarshal(driftRec.Body.Bytes(), &drift); err != nil {
			t.Fatal(err)
		}
		if drift.ID != oob.ID || drift.CommitSHA != oobSHA || drift.ReflexionOK == nil || *drift.ReflexionOK {
			t.Fatalf("unexpected drift status: %+v", drift)
		}
		if len(drift.Divergences) == 0 || drift.Divergences[0].From != "billing" || drift.Divergences[0].To != "api" {
			t.Fatalf("expected billing->api divergence, got %+v", drift.Divergences)
		}
		if len(drift.StaleClaims) != 1 || drift.StaleClaims[0].ClaimID != createdClaim.ID {
			t.Fatalf("expected stale claim %s, got %+v", createdClaim.ID, drift.StaleClaims)
		}
	}

	// Test operator resolution: link, take, and dismiss update git_oob_commit.status & linked_task_id.
	f.read(t)
	f.post(t, Command{Action: "link", ID: oob.LetterID, Task: taskID}, 200)
	var st string
	var linked *string
	if err := f.app.db.QueryRow(t.Context(), `select status, linked_task_id::text from git_oob_commit where id=$1`, oob.ID).Scan(&st, &linked); err != nil {
		t.Fatal(err)
	}
	if st != "linked" || linked == nil || *linked != taskID {
		t.Fatalf("after link: status=%q linked=%v want linked/%s", st, linked, taskID)
	}

	// Create 2 more direct commits to test take & dismiss.
	f.git("switch", "main")
	writeRepoFile(t, repo.Path, "oob-take.txt", "t\n")
	f.git("add", "oob-take.txt")
	f.git("commit", "-m", "hotfix: needs new task")
	takeSHA := f.git("rev-parse", "main")
	writeRepoFile(t, repo.Path, "oob-dismiss.txt", "d\n")
	f.git("add", "oob-dismiss.txt")
	f.git("commit", "-m", "chore: harmless typo")
	dismissSHA := f.git("rev-parse", "main")
	f.git("switch", "feat/billing")

	if err := f.app.mergeService().ObserveOutOfBandCommits(t.Context()); err != nil {
		t.Fatal(err)
	}
	var takeLetterID, dismissLetterID int64
	if err := f.app.db.QueryRow(t.Context(), `select letter_id from git_oob_commit where commit_sha=$1`, takeSHA).Scan(&takeLetterID); err != nil {
		t.Fatal(err)
	}
	if err := f.app.db.QueryRow(t.Context(), `select letter_id from git_oob_commit where commit_sha=$1`, dismissSHA).Scan(&dismissLetterID); err != nil {
		t.Fatal(err)
	}
	f.read(t)
	newTaskID := f.post(t, Command{Action: "take", ID: takeLetterID, Repo: repo.Key, Title: "Follow-up from OOB"}, 200)
	f.post(t, Command{Action: "dismiss", ID: dismissLetterID}, 200)

	if err := f.app.db.QueryRow(t.Context(), `select status, linked_task_id::text from git_oob_commit where commit_sha=$1`, takeSHA).Scan(&st, &linked); err != nil {
		t.Fatal(err)
	}
	if st != "task_created" || linked == nil || *linked != newTaskID {
		t.Fatalf("after take: status=%q linked=%v want task_created/%s", st, linked, newTaskID)
	}
	if err := f.app.db.QueryRow(t.Context(), `select status, linked_task_id::text from git_oob_commit where commit_sha=$1`, dismissSHA).Scan(&st, &linked); err != nil {
		t.Fatal(err)
	}
	if st != "dismissed" || linked != nil {
		t.Fatalf("after dismiss: status=%q linked=%v want dismissed/nil", st, linked)
	}
}

func TestOOBOverlapsExcludeBaseAncestorsAndKeepLaterCommits(t *testing.T) {
	f := newProjectFixture(t)
	seedOOBOpenSpecCatalog(t, f)
	repo := f.app.repos[f.app.project]
	commitMain := func(rel, content, msg string, observe bool) string {
		f.git("switch", "main")
		writeRepoFile(t, repo.Path, rel, content)
		f.git("add", rel)
		f.git("commit", "-m", msg)
		if observe {
			if err := f.app.mergeService().ObserveOutOfBandCommits(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		return f.git("rev-parse", "main")
	}
	startTask := func(title, branch string) (string, int64) {
		f.read(t)
		tid := f.post(t, Command{Action: "create", Repo: repo.Key, Title: title}, 200)
		f.post(t, Command{Action: "plan", Task: tid, Rows: []Criteria{{Text: "billing", Paths: []string{"internal/billing/"}}}}, 200)
		f.post(t, Command{Action: "approve", ID: f.Tasks[len(f.Tasks)-1].Request}, 200)
		f.git("switch", "-C", branch, "main")
		return tid, acceptedAction(t, postFeature(f.handler, Command{Rev: f.Rev, Action: "start", Task: tid, Part: "R1", Root: repo.Path, Branch: branch, SHA: f.git("rev-parse", "HEAD")})).Run
	}
	assertOverlaps := func(sha string, want ...string) {
		rec := doOOBJSON(t, f.handler, http.MethodPost, "/api/oob/"+sha+"/check-drift", true, nil)
		var resp integration.OobDriftCheckResponse
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &resp) != nil {
			t.Fatalf("check-drift %s: %d %s", sha, rec.Code, rec.Body.String())
		}
		got := make([]string, 0, len(resp.ActiveTaskOverlaps))
		for _, ov := range resp.ActiveTaskOverlaps {
			got = append(got, ov.TaskID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("OOB %s overlaps=%v want %v", sha[:7], got, want)
		}
	}
	if err := f.app.mergeService().ObserveOutOfBandCommits(t.Context()); err != nil {
		t.Fatal(err)
	}
	oldTaskID, oldRun := startTask("Old billing run", "feat/old-billing")
	oldOOB := commitMain("internal/billing/billing.go", "package billing\n\nfunc Charge() int { return 2 }\n", "hotfix: old oob", true)
	assertOverlaps(oldOOB, oldTaskID)
	f.read(t)
	f.post(t, Command{Action: "stop", Task: oldTaskID, Run: oldRun}, 200)
	commitMain("README.md", "advance main\n", "chore: advance main past old oob", false)
	newTaskID, _ := startTask("New billing run", "feat/new-billing")
	assertOverlaps(oldOOB)
	newOOB := commitMain("internal/billing/billing.go", "package billing\n\nfunc Charge() int { return 3 }\n", "hotfix: newer oob", true)
	assertOverlaps(newOOB, newTaskID)
}

func TestOOBFilterTimestampFallbackWithoutRunBase(t *testing.T) {
	ts := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	older, newer := ts.Add(-24*time.Hour), ts.Add(24*time.Hour)
	scopes := []merge.ActiveTaskScope{
		{TaskID: "t-old", TaskKey: "VRN-1", CreatedAt: &older, Paths: []string{"internal/desk/"}},
		{TaskID: "t-new", TaskKey: "VRN-2", CreatedAt: &newer, Paths: []string{"internal/desk/"}},
		{TaskID: "t-same", TaskKey: "VRN-3", BaseSHA: "abc123", Paths: []string{"internal/desk/"}},
	}
	eligible := merge.FilterActiveTaskScopesForOOB(t.Context(), gitcheck.Repository{}, merge.OOBCommitRef{SHA: "abc123", CommittedAt: &ts}, scopes)
	if got := integration.ComputeOOBTaskOverlaps(eligible, []string{"internal/desk/oob_git.go"}); len(got) != 1 || got[0].TaskID != "t-old" {
		t.Fatalf("expected only t-old overlap after filter, got %+v", got)
	}
}
