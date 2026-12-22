package schedule

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

type openSpecOrderFixture struct {
	dir         string
	prefix      string
	bundle      openspec.Bundle
	contents    map[string]string
	partialSHA  string
	completeSHA string
}

func setupOpenSpecOrderFixture(t *testing.T) openSpecOrderFixture {
	t.Helper()

	dir := t.TempDir()
	const (
		manifest     = "openspec/architecture.yaml"
		prefix       = "openspec/changes/add-export/"
		proposalBody = "---\ntask: VRN-101\nadrs: [ADR-0001]\n---\n# Export\n"
		deltaBody    = "## ADDED Requirements\n\n### Requirement: Export\nSystem SHALL export data.\n#### Scenario: Example\n- **WHEN** asked\n- **THEN** export\n"
	)
	files := map[string]string{
		manifest:                      "components:\n  - {id: desk, capabilities: [mail]}\n",
		"docs/adr/ADR-0001-export.md": "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0001: Export\n",
		prefix + "proposal.md":        proposalBody,
		prefix + "specs/mail/spec.md": deltaBody,
		prefix + "design.md":          "# Design",
		prefix + "tasks.md":           "- [ ] Export",
	}
	for path, body := range files {
		name := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}

	b, err := openspec.Change(dir, "add-export", "VRN-101")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Validate("VRN-101"); err != nil {
		t.Fatal(err)
	}

	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(
			t.Context(),
			"git",
			append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgSign=false"}, args...)...,
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	git("init", "--template=", "-b", "main")
	git("add", manifest, "docs/adr/ADR-0001-export.md")
	git("commit", "-m", "base")

	git("switch", "-c", "partial")
	git("add", prefix+"proposal.md")
	git("commit", "-m", "partial")
	partialSHA := git("rev-parse", "HEAD")

	git("switch", "-c", "complete", "main")
	if err := os.WriteFile(filepath.Join(dir, prefix+"proposal.md"), []byte(proposalBody), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", prefix)
	git("commit", "-m", "complete")
	completeSHA := git("rev-parse", "HEAD")

	contents := make(map[string]string, len(b.Files))
	for _, f := range b.Files {
		contents[f.Path] = f.Body
	}
	return openSpecOrderFixture{
		dir:         dir,
		prefix:      prefix,
		bundle:      b,
		contents:    contents,
		partialSHA:  partialSHA,
		completeSHA: completeSHA,
	}
}

func TestOpenSpecProviderOrderInvariance(t *testing.T) {
	t.Parallel()

	fx := setupOpenSpecOrderFixture(t)
	repo := gitcheck.Repository{Key: "r", Branch: "main", Path: fx.dir}
	if err := repo.CheckPinnedFiles(t.Context(), fx.partialSHA, fx.prefix+"specs", fx.contents); err == nil {
		t.Fatal("expected partial commit to fail CheckPinnedFiles on missing spec files")
	}

	type rowSpec struct {
		paths    []string
		sha      string
		complete bool
	}

	for _, tc := range []struct {
		name string
		rows []rowSpec
	}{
		{
			name: "partial_then_complete",
			rows: []rowSpec{
				{paths: []string{fx.prefix + "proposal.md", "src/export.go"}, sha: fx.partialSHA, complete: false},
				{paths: []string{fx.prefix}, sha: fx.completeSHA, complete: true},
			},
		},
		{
			name: "complete_then_partial",
			rows: []rowSpec{
				{paths: []string{fx.prefix}, sha: fx.completeSHA, complete: true},
				{paths: []string{fx.prefix + "proposal.md", "src/export.go"}, sha: fx.partialSHA, complete: false},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := Task{
				Number:  101,
				Repo:    "r",
				Branch:  "main",
				Plan:    1,
				Request: 1,
				State:   "results_due",
				Verdict: "approve",
				History: []Review{{ID: 1, Plan: 1, OpenSpec: &fx.bundle}},
			}
			var wantCompleteKey string
			for i, row := range tc.rows {
				key := fmt.Sprintf("R%d", i+1)
				if row.complete {
					wantCompleteKey = key
				}
				task.Parts = append(task.Parts, PartSpec{Key: key, State: "missing", Paths: row.paths})
			}

			report := Build(
				t.Context(),
				Snapshot{
					Repos: map[string]Repo{"r": {Path: fx.dir, Branch: "main"}},
					Tasks: []Task{task},
				},
				"",
				Options{},
			)
			if len(report.Compatible) != 1 {
				t.Fatalf("expected exactly 1 compatible part, got %+v (waiting=%+v)", report.Compatible, report.Waiting)
			}
			selected := report.Compatible[0]
			if selected.Part != wantCompleteKey {
				t.Fatalf("expected complete part %s to be selected, got %s (paths=%v)", wantCompleteKey, selected.Part, selected.Paths)
			}
			if len(report.Waiting) != 1 || len(report.Waiting[0].Reasons) != 1 ||
				report.Waiting[0].Reasons[0].Code != "openspec_not_ready" ||
				!slices.Equal(report.Waiting[0].Reasons[0].Providers, []string{wantCompleteKey}) {
				t.Fatalf("expected partial part waiting on %s openspec_not_ready, got %+v", wantCompleteKey, report.Waiting)
			}

			idx := PartOrder(selected.Part) - 1
			if err := repo.CheckPinnedFiles(t.Context(), tc.rows[idx].sha, fx.prefix+"specs", fx.contents); err != nil {
				t.Fatalf("selected part %s failed CheckPinnedFiles: %v", selected.Part, err)
			}
		})
	}
}

func TestOpenSpecThreePartsCompletenessOrderAndUnblock(t *testing.T) {
	t.Parallel()

	const prefix = "openspec/changes/add-export/"
	fullBundle := &openspec.Bundle{
		Change: "add-export",
		Files: []openspec.File{
			{Path: prefix + "proposal.md"},
			{Path: prefix + "specs/mail/spec.md"},
			{Path: prefix + "design.md"},
			{Path: prefix + "tasks.md"},
		},
	}

	type partTemplate struct {
		name     string
		paths    []string
		complete bool
	}

	templates := []partTemplate{
		{name: "partial_proposal", paths: []string{prefix + "proposal.md"}},
		{name: "partial_specs", paths: []string{prefix + "specs/", prefix + "design.md", prefix + "tasks.md"}},
		{name: "complete", paths: []string{prefix}, complete: true},
	}

	perms := [][3]int{
		{0, 1, 2},
		{0, 2, 1},
		{1, 0, 2},
		{1, 2, 0},
		{2, 0, 1},
		{2, 1, 0},
	}

	for _, perm := range perms {
		name := fmt.Sprintf("%s_%s_%s", templates[perm[0]].name, templates[perm[1]].name, templates[perm[2]].name)
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			task := Task{
				Number:  102,
				Repo:    "r",
				Branch:  "main",
				Plan:    1,
				Request: 1,
				State:   "results_due",
				Verdict: "approve",
				History: []Review{{ID: 1, Plan: 1, OpenSpec: fullBundle}},
				Parts:   make([]PartSpec, 0, 3),
			}
			var completeIdx int
			var completeKey string
			var partialKeys []string
			for i, idx := range perm {
				key := fmt.Sprintf("R%d", i+1)
				tpl := templates[idx]
				if tpl.complete {
					completeIdx = i
					completeKey = key
				} else {
					partialKeys = append(partialKeys, key)
				}
				task.Parts = append(task.Parts, PartSpec{Key: key, State: "missing", Paths: tpl.paths})
			}

			report := Build(t.Context(), Snapshot{Tasks: []Task{task}}, "", Options{})
			if len(report.Compatible) != 1 || report.Compatible[0].Part != completeKey {
				t.Fatalf("expected complete part %s to be selected first, got compatible=%+v waiting=%+v", completeKey, report.Compatible, report.Waiting)
			}
			if len(report.Waiting) != 2 {
				t.Fatalf("expected 2 waiting partial parts, got %+v", report.Waiting)
			}
			for _, w := range report.Waiting {
				if len(w.Reasons) != 1 || w.Reasons[0].Code != "openspec_not_ready" || !slices.Contains(w.Reasons[0].Providers, completeKey) {
					t.Fatalf("expected %s waiting on %s openspec_not_ready, got %+v", w.Part, completeKey, w.Reasons)
				}
			}

			taskAfter := task
			taskAfter.Parts = slices.Clone(task.Parts)
			taskAfter.Parts[completeIdx].State = "accepted"

			afterReport := Build(t.Context(), Snapshot{Tasks: []Task{taskAfter}}, "", Options{})
			if len(afterReport.Waiting) != 0 {
				t.Fatalf("expected no waiting parts after complete part is accepted, got %+v", afterReport.Waiting)
			}
			if len(afterReport.Compatible) != 2 {
				t.Fatalf("expected both partial parts ready after complete part is accepted, got %+v", afterReport.Compatible)
			}
			gotReady := []string{afterReport.Compatible[0].Part, afterReport.Compatible[1].Part}
			slices.Sort(gotReady)
			slices.Sort(partialKeys)
			if !slices.Equal(gotReady, partialKeys) {
				t.Fatalf("expected ready parts %v, got %v", partialKeys, gotReady)
			}
		})
	}
}

func runGitInDir(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(
		t.Context(),
		"git",
		append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgSign=false"}, args...)...,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestOpenSpecMissingFileWithoutOwner(t *testing.T) {
	t.Parallel()

	fx := setupOpenSpecOrderFixture(t)
	repo := gitcheck.Repository{Key: "r", Branch: "main", Path: fx.dir}
	if err := repo.CheckPinnedFiles(t.Context(), fx.partialSHA, fx.prefix+"specs", fx.contents); err == nil {
		t.Fatal("expected partial commit to fail CheckPinnedFiles when spec.md is absent")
	}

	task := Task{
		Number:   101,
		Priority: "P1",
		Repo:     "r",
		Branch:   "main",
		Plan:     1,
		Request:  1,
		State:    "results_due",
		Verdict:  "approve",
		History:  []Review{{ID: 1, Plan: 1, OpenSpec: &fx.bundle}},
		Parts: []PartSpec{
			{Key: "R1", State: "missing", Paths: []string{fx.prefix + "proposal.md"}},
			{Key: "R2", State: "missing", Paths: []string{"src/export.go"}},
			{Key: "R3", State: "missing", Paths: []string{"src/export_test.go"}},
		},
	}
	report := Build(t.Context(), Snapshot{
		Repos: map[string]Repo{"r": {Path: fx.dir, Branch: "main"}},
		Tasks: []Task{task},
	}, "", Options{})
	if report.Failure != nil {
		t.Fatalf("unexpected failure: %+v", report.Failure)
	}
	if len(report.Compatible) != 0 {
		t.Fatalf("expected no compatible parts when pinned spec.md has no owner, got %+v", report.Compatible)
	}
	if len(report.Waiting) != 3 {
		t.Fatalf("expected all 3 parts waiting, got %+v", report.Waiting)
	}
	missingPath := fx.prefix + "specs/mail/spec.md"
	for _, w := range report.Waiting {
		if len(w.Reasons) != 1 || w.Reasons[0].Code != "openspec_missing_owner" ||
			!slices.Contains(w.Reasons[0].Files, missingPath) ||
			!strings.Contains(w.Reason, missingPath) {
			t.Fatalf("expected %s blocked by openspec_missing_owner for %s, got %+v", w.Part, missingPath, w)
		}
	}
}

func TestOpenSpecExistingSpecOnBase(t *testing.T) {
	t.Parallel()

	fx := setupOpenSpecOrderFixture(t)
	runGitInDir(t, fx.dir, "switch", "main")
	runGitInDir(t, fx.dir, "restore", "--source=complete", "--", fx.prefix+"specs/")
	runGitInDir(t, fx.dir, "add", fx.prefix+"specs/")
	runGitInDir(t, fx.dir, "commit", "-m", "add pinned spec on main")

	runGitInDir(t, fx.dir, "switch", "-c", "proposal-only")
	runGitInDir(t, fx.dir, "restore", "--source=complete", "--", fx.prefix+"proposal.md")
	runGitInDir(t, fx.dir, "add", fx.prefix+"proposal.md")
	runGitInDir(t, fx.dir, "commit", "-m", "proposal only")
	proposalOnlySHA := runGitInDir(t, fx.dir, "rev-parse", "HEAD")

	repo := gitcheck.Repository{Key: "r", Branch: "main", Path: fx.dir}
	if err := repo.CheckPinnedFiles(t.Context(), proposalOnlySHA, fx.prefix+"specs", fx.contents); err != nil {
		t.Fatalf("expected proposal-only commit to pass CheckPinnedFiles when spec is on main: %v", err)
	}

	tasks := []Task{
		{
			Number:   101,
			Priority: "P0",
			Repo:     "r",
			Branch:   "main",
			Plan:     1,
			Request:  1,
			State:    "results_due",
			Verdict:  "approve",
			History:  []Review{{ID: 1, Plan: 1, OpenSpec: &fx.bundle}},
			Parts: []PartSpec{
				{Key: "R1", State: "missing", Paths: []string{fx.prefix + "proposal.md"}},
				{Key: "R2", State: "missing", Paths: []string{fx.prefix}, Depends: []string{"VRN-102:R1"}},
				{Key: "R3", State: "missing", Paths: []string{"src/export.go"}},
			},
		},
		{
			Number:   102,
			Priority: "P3",
			Repo:     "r",
			Branch:   "main",
			Plan:     1,
			Request:  1,
			State:    "results_due",
			Verdict:  "approve",
			Parts: []PartSpec{
				{Key: "R1", State: "missing", Paths: []string{"src/independent.go"}},
			},
		},
	}
	report := Build(t.Context(), Snapshot{
		Repos: map[string]Repo{"r": {Path: fx.dir, Branch: "main"}},
		Tasks: tasks,
	}, "", Options{})
	if report.Failure != nil {
		t.Fatalf("unexpected failure: %+v", report.Failure)
	}
	foundR1 := slices.ContainsFunc(report.Compatible, func(p Part) bool {
		return p.Task == "VRN-101" && p.Part == "R1"
	})
	if !foundR1 {
		t.Fatalf("expected VRN-101:R1 to be compatible when spec.md already matches main, got compatible=%+v waiting=%+v", report.Compatible, report.Waiting)
	}
}

func TestOpenSpecModifiedSpecOnBase(t *testing.T) {
	t.Parallel()

	fx := setupOpenSpecOrderFixture(t)
	runGitInDir(t, fx.dir, "switch", "main")
	specPath := filepath.Join(fx.dir, fx.prefix+"specs/mail/spec.md")
	if err := os.MkdirAll(filepath.Dir(specPath), 0700); err != nil {
		t.Fatal(err)
	}
	staleSpec := "## ADDED Requirements\n\n### Requirement: Export\nSystem SHALL export old format.\n#### Scenario: Example\n- **WHEN** asked\n- **THEN** export old\n"
	if err := os.WriteFile(specPath, []byte(staleSpec), 0600); err != nil {
		t.Fatal(err)
	}
	runGitInDir(t, fx.dir, "add", fx.prefix+"specs/mail/spec.md")
	runGitInDir(t, fx.dir, "commit", "-m", "stale spec on main")

	// Without any owner for specs/mail/spec.md, modified base file must block with openspec_missing_owner.
	noOwnerTask := Task{
		Number:  101,
		Repo:    "r",
		Branch:  "main",
		Plan:    1,
		Request: 1,
		State:   "results_due",
		Verdict: "approve",
		History: []Review{{ID: 1, Plan: 1, OpenSpec: &fx.bundle}},
		Parts: []PartSpec{
			{Key: "R1", State: "missing", Paths: []string{fx.prefix + "proposal.md"}},
			{Key: "R2", State: "missing", Paths: []string{"src/export.go"}},
		},
	}
	noOwnerRep := Build(t.Context(), Snapshot{
		Repos: map[string]Repo{"r": {Path: fx.dir, Branch: "main"}},
		Tasks: []Task{noOwnerTask},
	}, "", Options{})
	if len(noOwnerRep.Compatible) != 0 {
		t.Fatalf("expected no compatible parts when base spec differs and has no owner, got %+v", noOwnerRep.Compatible)
	}
	missingPath := fx.prefix + "specs/mail/spec.md"
	if len(noOwnerRep.Waiting) != 2 || noOwnerRep.Waiting[0].Reasons[0].Code != "openspec_missing_owner" ||
		!slices.Contains(noOwnerRep.Waiting[0].Reasons[0].Files, missingPath) {
		t.Fatalf("expected openspec_missing_owner for modified base spec %s, got %+v", missingPath, noOwnerRep.Waiting)
	}

	// With an explicit owner R2 covering the full prefix, R2 must run before proposal-only R1.
	withOwnerTask := noOwnerTask
	withOwnerTask.Parts = []PartSpec{
		{Key: "R1", State: "missing", Paths: []string{fx.prefix + "proposal.md"}},
		{Key: "R2", State: "missing", Paths: []string{fx.prefix}},
	}
	withOwnerRep := Build(t.Context(), Snapshot{
		Repos: map[string]Repo{"r": {Path: fx.dir, Branch: "main"}},
		Tasks: []Task{withOwnerTask},
	}, "", Options{})
	if len(withOwnerRep.Compatible) != 1 || withOwnerRep.Compatible[0].Part != "R2" {
		t.Fatalf("expected full owner R2 compatible when base spec differs, got compatible=%+v waiting=%+v", withOwnerRep.Compatible, withOwnerRep.Waiting)
	}
	if len(withOwnerRep.Waiting) != 1 || withOwnerRep.Waiting[0].Part != "R1" ||
		withOwnerRep.Waiting[0].Reasons[0].Code != "openspec_not_ready" ||
		!slices.Contains(withOwnerRep.Waiting[0].Reasons[0].Files, missingPath) {
		t.Fatalf("expected R1 waiting on R2 for modified base spec %s, got %+v", missingPath, withOwnerRep.Waiting)
	}
}
