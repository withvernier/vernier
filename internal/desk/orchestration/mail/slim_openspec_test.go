package mail

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
)

func sha256Hex(s string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))
}

func TestSlimOpenSpecBundleComputesBodySHA256AndIsIdempotent(t *testing.T) {
	const (
		asciiBody    = "---\ntask: VRN-982\n---\n# Slim OpenSpec\n"
		emptyBody    = ""
		cyrillicBody = "## Спецификация\n\nСистема SHALL сохранять body_sha256 для UTF-8 — включая кириллицу.\n"
		presetSHA    = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		emptySHA     = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	)
	if got := sha256Hex(emptyBody); got != emptySHA {
		t.Fatalf("sanity check empty sha256 = %q, want %q", got, emptySHA)
	}

	raw := json.RawMessage(fmt.Sprintf(`{
		"change": "vrn-982-r2",
		"files": [
			{"path": "openspec/changes/vrn-982/proposal.md", "body": %q},
			{"path": "openspec/changes/vrn-982/empty.md", "body": ""},
			{"path": "openspec/changes/vrn-982/specs/mail/spec.md", "body": %q},
			{"path": "openspec/changes/vrn-982/already-slim.md", "body_sha256": %q},
			{"path": "openspec/changes/vrn-982/null-body.md", "body": null, "body_sha256": %q},
			{"path": "openspec/changes/vrn-982/stale-hash.md", "body": "fresh", "body_sha256": %q},
			{"path": "openspec/changes/vrn-982/path-only.md"}
		]
	}`, asciiBody, cyrillicBody, presetSHA, presetSHA, presetSHA))

	slimmed, ok := slimOpenSpecBundle(raw)
	if !ok {
		t.Fatalf("slimOpenSpecBundle returned ok=false")
	}

	want := []slimOpenSpecFile{
		{Path: "openspec/changes/vrn-982/proposal.md", BodySHA256: sha256Hex(asciiBody)},
		{Path: "openspec/changes/vrn-982/empty.md", BodySHA256: emptySHA},
		{Path: "openspec/changes/vrn-982/specs/mail/spec.md", BodySHA256: sha256Hex(cyrillicBody)},
		{Path: "openspec/changes/vrn-982/already-slim.md", BodySHA256: presetSHA},
		{Path: "openspec/changes/vrn-982/null-body.md", BodySHA256: presetSHA},
		{Path: "openspec/changes/vrn-982/stale-hash.md", BodySHA256: sha256Hex("fresh")},
		{Path: "openspec/changes/vrn-982/path-only.md", BodySHA256: ""},
	}

	assertSlimOpenSpecJSON(t, "first pass", slimmed, "vrn-982-r2", want)

	// Second pass must be strictly idempotent when body is already stripped.
	second, ok := slimOpenSpecBundle(slimmed)
	if !ok {
		t.Fatalf("second slimOpenSpecBundle returned ok=false")
	}
	assertSlimOpenSpecJSON(t, "second pass", second, "vrn-982-r2", want)
	if string(second) != string(slimmed) {
		t.Fatalf("slimOpenSpecBundle is not idempotent:\nfirst:  %s\nsecond: %s", slimmed, second)
	}
}

func assertSlimOpenSpecJSON(t *testing.T, label string, raw json.RawMessage, wantChange string, wantFiles []slimOpenSpecFile) {
	t.Helper()
	var generic struct {
		Change string           `json:"change"`
		Files  []map[string]any `json:"files"`
	}
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatalf("%s: unmarshal generic: %v", label, err)
	}
	if generic.Change != wantChange {
		t.Fatalf("%s: change = %q, want %q", label, generic.Change, wantChange)
	}
	if len(generic.Files) != len(wantFiles) {
		t.Fatalf("%s: len(files) = %d, want %d", label, len(generic.Files), len(wantFiles))
	}
	for i, gotFile := range generic.Files {
		if _, hasBody := gotFile["body"]; hasBody {
			t.Fatalf("%s: file[%d] leaked body field: %+v", label, i, gotFile)
		}
		if gotPath, _ := gotFile["path"].(string); gotPath != wantFiles[i].Path {
			t.Fatalf("%s: file[%d].path = %q, want %q", label, i, gotPath, wantFiles[i].Path)
		}
		gotSHA, hasSHA := gotFile["body_sha256"].(string)
		if wantFiles[i].BodySHA256 == "" {
			if hasSHA {
				t.Fatalf("%s: file[%d] unexpected body_sha256=%q", label, i, gotSHA)
			}
			continue
		}
		if !hasSHA || gotSHA != wantFiles[i].BodySHA256 {
			t.Fatalf("%s: file[%d].body_sha256 = %q (present=%v), want %q", label, i, gotSHA, hasSHA, wantFiles[i].BodySHA256)
		}
	}
}

type staticSlimOpenSpecSource struct {
	raw json.RawMessage
}

func (s staticSlimOpenSpecSource) ReadRawState(context.Context) (json.RawMessage, error) {
	return s.raw, nil
}
func (staticSlimOpenSpecSource) Metadata(context.Context) StateSnapshot { return StateSnapshot{} }
func (staticSlimOpenSpecSource) Integrations(context.Context, json.RawMessage) []gitcheck.Integration {
	return nil
}
func (staticSlimOpenSpecSource) RiskPolicy() reviewpolicy.RiskPolicy {
	return reviewpolicy.DefaultRiskPolicy()
}

func TestSlimStateSnapshotPreservesOpenSpecBodySHA256(t *testing.T) {
	const (
		cyrillicSpec = "### Requirement: Хэш тела\nПроверка UTF-8.\n"
		emptySHA     = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	)
	raw := json.RawMessage(fmt.Sprintf(`{
		"rev": 7,
		"tasks": [
			{
				"id": "t-open", "number": 982, "title": "Open", "kind": "work", "repo": "r",
				"state": "results_due", "verdict": "approve", "plan": 1, "request": 10,
				"parts": [{"key": "R1", "state": "missing", "paths": ["openspec/changes/ch/proposal.md"]}],
				"history": [{
					"id": 10, "plan": 1,
					"openspec": {
						"change": "ch",
						"files": [
							{"path": "openspec/changes/ch/empty.md", "body": ""},
							{"path": "openspec/changes/ch/specs/mail/spec.md", "body": %q}
						]
					}
				}]
			},
			{
				"id": "t-closed", "number": 981, "title": "Closed", "kind": "work", "repo": "r",
				"state": "evidence_complete", "verdict": "approve", "plan": 1, "request": 9,
				"history": [{
					"id": 9, "plan": 1,
					"openspec": {
						"change": "old",
						"files": [{"path": "openspec/changes/old/proposal.md", "body": "SECRET_CLOSED_BODY"}]
					}
				}]
			}
		],
		"letters": [],
		"sources": []
	}`, cyrillicSpec))

	opts := StateOptions{Mode: StateModeSummary, ClosedLimit: -1, IncludeSources: false}
	ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleAgent})
	snap, err := (State{Source: staticSlimOpenSpecSource{raw: raw}, Enricher: &passThroughEnricher{}}).SnapshotWithOptions(ctx, opts)
	if err != nil {
		t.Fatalf("SnapshotWithOptions: %v", err)
	}
	if strings.Contains(string(snap.Data), "Проверка UTF-8") || strings.Contains(string(snap.Data), "SECRET_CLOSED_BODY") {
		t.Fatalf("summary state leaked openspec body: %s", snap.Data)
	}

	// Re-projecting an already slimmed state must preserve body_sha256 identically.
	reslimmed, err := projectStateData(snap.Data, opts)
	if err != nil {
		t.Fatalf("second projectStateData: %v", err)
	}

	wantFiles := []slimOpenSpecFile{
		{Path: "openspec/changes/ch/empty.md", BodySHA256: emptySHA},
		{Path: "openspec/changes/ch/specs/mail/spec.md", BodySHA256: sha256Hex(cyrillicSpec)},
	}
	for label, payload := range map[string]json.RawMessage{"first": snap.Data, "second": reslimmed} {
		var doc struct {
			Tasks []struct {
				ID      string `json:"id"`
				History []struct {
					OpenSpec json.RawMessage `json:"openspec"`
				} `json:"history"`
			} `json:"tasks"`
		}
		if err := json.Unmarshal(payload, &doc); err != nil {
			t.Fatalf("%s: unmarshal state: %v", label, err)
		}
		if len(doc.Tasks) != 2 {
			t.Fatalf("%s: expected 2 tasks, got %d", label, len(doc.Tasks))
		}
		assertSlimOpenSpecJSON(t, label+" open task", doc.Tasks[0].History[0].OpenSpec, "ch", wantFiles)
		if len(doc.Tasks[1].History[0].OpenSpec) != 0 {
			t.Fatalf("%s: closed task must drop openspec, got %s", label, doc.Tasks[1].History[0].OpenSpec)
		}
	}
}

func TestStateSummarySQLProjectsOpenSpecBodySHA256(t *testing.T) {
	summaryBytes, err := os.ReadFile(filepath.Join("..", "..", "state_summary.sql"))
	if err != nil {
		t.Fatalf("read state_summary.sql: %v", err)
	}
	sqlText := string(summaryBytes)
	for _, fragment := range []string{
		"'body_sha256'",
		"encode(sha256(convert_to(f ->> 'body', 'UTF8')), 'hex')",
		"WHEN f ->> 'body' IS NOT NULL",
		"WHEN coalesce(f ->> 'body_sha256', '') <> ''",
	} {
		if !strings.Contains(sqlText, fragment) {
			t.Fatalf("state_summary.sql missing expected openspec body_sha256 fragment %q", fragment)
		}
	}
}
