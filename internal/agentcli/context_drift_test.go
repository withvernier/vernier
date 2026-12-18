package agentcli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestContextDriftDetectsCodePathRenameAndPreservesAccepted(t *testing.T) {
	s, sha, git := pendingFixture(t)
	root := s.Repos[s.Project].Path
	s.Data.Rev = 905

	if err := os.MkdirAll(filepath.Join(root, "svc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "svc", "alpha.go"), []byte("package svc\n\nfunc Alpha() string { return \"a\" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "svc", "obsolete.go"), []byte("package svc\n\nfunc Obsolete() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "svc/")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "feat: add svc files")
	git("mv", "svc/alpha.go", "svc/beta.go")
	git("rm", "svc/obsolete.go")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "refactor: rename alpha and delete obsolete")

	// Task has NO OpenSpec bundle and NO pinned sources, yet code path drift must still be reported.
	tItem := task{
		ID: "t-code-drift", Number: 345, Title: "P1 · Code drift", Kind: "work",
		Repo: s.Project, Branch: "main", Plan: 1, Request: 21, Verdict: "approve", State: "results_due",
		Parts: []part{
			{Key: "R1", State: "accepted", Commits: map[string]string{s.Project: sha}, Paths: []string{"svc/obsolete.go"}},
			{Key: "R2", State: "missing", Paths: []string{"svc/alpha.go", "svc/brand_new.go"}},
		},
	}

	drift, warning := local(8791).contextDrift(s, tItem, object{"root": root})
	if drift == nil || warning == "" {
		t.Fatalf("expected code path drift and warning, got drift=%+v warning=%q", drift, warning)
	}
	if drift["drifted"] != true {
		t.Fatalf("expected drifted=true, got %+v", drift)
	}
	affected, _ := drift["affected_parts"].([]string)
	unaffected, _ := drift["unaffected_parts"].([]string)
	if !slices.Equal(affected, []string{"R2"}) || !slices.Equal(unaffected, []string{"R1"}) {
		t.Fatalf("expected only unfinished R2 affected and accepted R1 preserved: affected=%v unaffected=%v", affected, unaffected)
	}
	prop, ok := drift["proposal"].(object)
	if !ok || prop["action"] != "replan" {
		t.Fatalf("expected replan proposal, got %+v", drift["proposal"])
	}
	if preserve, _ := prop["preserve_accepted"].([]string); !slices.Equal(preserve, []string{"R1"}) {
		t.Fatalf("expected R1 in preserve_accepted, got %+v", prop)
	}
	pathDriftObj, ok := drift["plan_path_drift"].(object)
	if !ok || pathDriftObj["status"] != "drifted" {
		t.Fatalf("expected plan_path_drift summary, got %+v", drift["plan_path_drift"])
	}
	partRows, _ := drift["parts"].([]object)
	if len(partRows) != 2 || partRows[1]["path_drifted"] != true {
		t.Fatalf("expected path_drifted=true on R2 part row, got %+v", partRows)
	}
	r2Proposal, _ := partRows[1]["proposal"].(string)
	if !strings.Contains(r2Proposal, "svc/alpha.go -> svc/beta.go") {
		t.Fatalf("expected rename details in R2 proposal, got %q", r2Proposal)
	}
}
