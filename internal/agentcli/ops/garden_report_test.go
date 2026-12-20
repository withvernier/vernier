package ops_test

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"strings"
	"testing"

	"vernier/internal/agentcli/ops"
)

func TestGardenRecommendations(t *testing.T) {
	repo := t.TempDir()
	writeTestFile(t, repo, "openspec/changes/active/tasks.md", "- [X] Landed\n  1. [ ] Follow-up\n")
	writeTestFile(t, repo, "openspec/changes/complete/tasks.md", "- [x] Landed\n~~~md\n- [ ] Example, not real work\n~~~\n")
	writeTestFile(t, repo, "openspec/changes/empty/tasks.md", "# Work items\n")
	writeTestFile(t, repo, "openspec/changes/unknown/proposal.md", "# Proposal\n")
	writeTestFile(t, repo, "openspec/changes/archive/old/tasks.md", "- [x] Landed\n")
	writeTestFile(t, repo, "docs/adr/ADR-0001-proposed.md", "---\r\nstatus: proposed\r\n---\r\n# Proposed\r\n")
	writeTestFile(t, repo, "docs/adr/ADR-0002-accepted.md", "---\nstatus: accepted\n---\n# Accepted\n")
	writeTestFile(t, repo, "docs/adr/ADR-0003-unresolved.md", "---\nstatus: ???\n---\n# Unresolved\n")
	before := gardenFixtureSnapshot(t, repo)
	report, _ := ops.CheckGarden(repo)
	got := report["recommendations"].([]ops.GardenRecommendation)

	want := []struct{ kind, id, status, source, reason, nextCmd string }{
		{"change", "active", "active", "openspec/changes/active/tasks.md", "1 из 2", ""},
		{"change", "complete", "archive_candidate", "openspec/changes/complete/tasks.md", "все пункты", "vrn agent spec archive complete --dry-run"},
		{"change", "empty", "insufficient_data", "openspec/changes/empty/tasks.md", "нет распознанных пунктов", ""},
		{"change", "unknown", "insufficient_data", "openspec/changes/unknown/", "Нет доступного файла", ""},
		{"adr", "ADR-0001", "decision_pending", "docs/adr/ADR-0001-proposed.md", "proposed", ""},
		{"adr", "ADR-0002", "recorded", "docs/adr/ADR-0002-accepted.md", "accepted", ""},
		{"adr", "ADR-0003", "insufficient_data", "docs/adr/ADR-0003-unresolved.md", "не распознан", ""},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d recommendations, want %d: %+v", len(got), len(want), got)
	}
	for i, entry := range got {
		expect := want[i]
		if entry.Kind != expect.kind || entry.ID != expect.id || entry.Status != expect.status ||
			entry.Source != expect.source || !strings.Contains(entry.Reason, expect.reason) ||
			entry.NextStep == "" || entry.NextCmd != expect.nextCmd {
			t.Errorf("recommendation %d: got %+v, want %+v with a next step", i, entry, expect)
		}
		if _, err := fs.Stat(os.DirFS(repo), strings.TrimSuffix(entry.Source, "/")); err != nil {
			t.Errorf("cannot follow source link %q: %v", entry.Source, err)
		}
	}

	first, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(first), `"next_cmd":"vrn agent spec archive complete --dry-run"`) {
		t.Fatalf("expected next_cmd in marshaled garden report JSON, got: %s", first)
	}
	repeated, _ := ops.CheckGarden(repo)
	second, err := json.Marshal(repeated)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("same snapshot gave different reports:\n%s\n%s", first, second)
	}
	if after := gardenFixtureSnapshot(t, repo); !maps.Equal(before, after) {
		t.Fatal("doctor -garden changed the fixture")
	}
}

func gardenFixtureSnapshot(t *testing.T, repo string) map[string]string {
	t.Helper()
	root := os.DirFS(repo)
	snapshot := map[string]string{}
	err := fs.WalkDir(root, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			snapshot[path+"/"] = ""
			return nil
		}
		raw, err := fs.ReadFile(root, path)
		if err != nil {
			return err
		}
		snapshot[path] = string(raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}
