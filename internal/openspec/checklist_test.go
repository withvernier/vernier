package openspec

import (
	"slices"
	"testing"
)

func TestChecklistsExtractADRsAndCapabilities(t *testing.T) {
	files := map[string]string{
		"openspec/changes/reality-graph/proposal.md": "---\ntask: VRN-280\nadrs: [ADR-0014, ADR-0015]\n---\n# Graph\n",
		"openspec/changes/reality-graph/tasks.md":    "- [ ] build graph\n",
		"openspec/changes/reality-graph/specs/work-review/spec.md": "## ADDED Requirements\n",
		"openspec/changes/reality-graph/specs/mail/spec.md":        "## MODIFIED Requirements\n",
		"openspec/changes/archive/2026-12-13-old/tasks.md":         "- [x] old\n",
	}

	if !IsChecklistDocument("openspec/changes/reality-graph/specs/mail/spec.md") {
		t.Fatalf("expected delta spec path to match IsChecklistDocument")
	}
	if IsChecklistDocument("openspec/changes/archive/2026-12-13-old/tasks.md") {
		t.Fatalf("archived tasks.md must be excluded")
	}

	got := Checklists(files)
	cl, ok := got["reality-graph"]
	if !ok {
		t.Fatalf("expected reality-graph checklist, got %#v", got)
	}
	if cl.Task != "VRN-280" {
		t.Fatalf("unexpected task: %q", cl.Task)
	}
	if !slices.Equal(cl.ADRs, []string{"ADR-0014", "ADR-0015"}) {
		t.Fatalf("unexpected ADRs: %#v", cl.ADRs)
	}
	if !slices.Equal(cl.Capabilities, []string{"mail", "work-review"}) {
		t.Fatalf("unexpected capabilities: %#v", cl.Capabilities)
	}
}
