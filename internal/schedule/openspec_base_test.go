package schedule

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"vernier/internal/openspec"
)

func makeSlimBundle(t *testing.T, full openspec.Bundle) openspec.Bundle {
	t.Helper()

	type slimFile struct {
		Path       string `json:"path"`
		BodySHA256 string `json:"body_sha256"`
	}
	wire := struct {
		Change string     `json:"change"`
		Files  []slimFile `json:"files"`
	}{
		Change: full.Change,
		Files:  make([]slimFile, len(full.Files)),
	}
	for i, f := range full.Files {
		wire.Files[i] = slimFile{
			Path:       f.Path,
			BodySHA256: openspec.SHA256Hex(f.Body),
		}
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		t.Fatalf("marshal slim bundle: %v", err)
	}
	var slim openspec.Bundle
	if err := json.Unmarshal(raw, &slim); err != nil {
		t.Fatalf("unmarshal slim bundle: %v", err)
	}
	return slim
}

func TestOpenSpecSlimBundleJSONRoundTrip(t *testing.T) {
	t.Parallel()

	fx := setupOpenSpecOrderFixture(t)
	slim := makeSlimBundle(t, fx.bundle)
	if slim.Change != fx.bundle.Change || len(slim.Files) != len(fx.bundle.Files) {
		t.Fatalf("unexpected slim bundle metadata: %+v", slim)
	}
	for i, f := range slim.Files {
		if f.Body != "" {
			t.Fatalf("expected slim file %s body to be empty, got %q", f.Path, f.Body)
		}
		want := openspec.SHA256Hex(fx.bundle.Files[i].Body)
		if got := slim.FileBodySHA256(f.Path); got != want {
			t.Fatalf("expected body_sha256 %s for %s, got %s", want, f.Path, got)
		}
		if !slim.MatchesFileBody(f, fx.bundle.Files[i].Body) {
			t.Fatalf("expected slim bundle to match original body for %s", f.Path)
		}
		if slim.MatchesFileBody(f, fx.bundle.Files[i].Body+"\ndrift") {
			t.Fatalf("expected slim bundle to reject modified body for %s", f.Path)
		}
	}

	reencoded, err := json.Marshal(slim)
	if err != nil {
		t.Fatalf("re-marshal slim bundle: %v", err)
	}
	var roundTrip openspec.Bundle
	if err := json.Unmarshal(reencoded, &roundTrip); err != nil {
		t.Fatalf("re-unmarshal slim bundle: %v", err)
	}
	for i, f := range fx.bundle.Files {
		want := openspec.SHA256Hex(f.Body)
		if got := roundTrip.FileBodySHA256(f.Path); got != want {
			t.Fatalf("round-trip lost body_sha256 for %s: want %s, got %s", f.Path, want, got)
		}
		if roundTrip.Files[i].Path != f.Path || roundTrip.Files[i].Body != "" {
			t.Fatalf("unexpected round-trip file[%d]: %+v", i, roundTrip.Files[i])
		}
	}
}

func TestOpenSpecSlimBodySHA256MatchesBase(t *testing.T) {
	t.Parallel()

	fx := setupOpenSpecOrderFixture(t)
	runGitInDir(t, fx.dir, "switch", "main")
	runGitInDir(t, fx.dir, "restore", "--source=complete", "--", fx.prefix+"specs/")
	runGitInDir(t, fx.dir, "add", fx.prefix+"specs/")
	runGitInDir(t, fx.dir, "commit", "-m", "add pinned spec on main")

	slim := makeSlimBundle(t, fx.bundle)
	for _, tc := range []struct {
		name   string
		bundle *openspec.Bundle
	}{
		{name: "full", bundle: &fx.bundle},
		{name: "slim", bundle: &slim},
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
				History: []Review{{ID: 1, Plan: 1, OpenSpec: tc.bundle}},
				Parts: []PartSpec{
					{Key: "R1", State: "missing", Paths: []string{fx.prefix + "proposal.md"}},
					{Key: "R2", State: "missing", Paths: []string{"src/export.go"}, Depends: []string{"R1"}},
				},
			}
			rep := Build(t.Context(), Snapshot{
				Repos: map[string]Repo{"r": {Path: fx.dir, Branch: "main"}},
				Tasks: []Task{task},
			}, "", Options{})
			if rep.Failure != nil {
				t.Fatalf("unexpected failure: %+v", rep.Failure)
			}
			if len(rep.Compatible) != 1 || rep.Compatible[0].Part != "R1" {
				t.Fatalf("expected R1 ready for %s snapshot, got compatible=%+v waiting=%+v", tc.name, rep.Compatible, rep.Waiting)
			}
			if len(rep.Waiting) != 1 || rep.Waiting[0].Part != "R2" {
				t.Fatalf("expected only R2 waiting for %s snapshot, got %+v", tc.name, rep.Waiting)
			}
		})
	}
}

func TestOpenSpecSlimBodySHA256ModifiedBase(t *testing.T) {
	t.Parallel()

	fx := setupOpenSpecOrderFixture(t)
	runGitInDir(t, fx.dir, "switch", "main")
	specPath := filepath.Join(fx.dir, fx.prefix+"specs/mail/spec.md")
	if err := os.MkdirAll(filepath.Dir(specPath), 0700); err != nil {
		t.Fatal(err)
	}
	staleSpec := "## ADDED Requirements\n\n### Requirement: Export\nSystem SHALL export stale format.\n#### Scenario: Example\n- **WHEN** asked\n- **THEN** export stale\n"
	if err := os.WriteFile(specPath, []byte(staleSpec), 0600); err != nil {
		t.Fatal(err)
	}
	runGitInDir(t, fx.dir, "add", fx.prefix+"specs/mail/spec.md")
	runGitInDir(t, fx.dir, "commit", "-m", "stale spec on main")

	slim := makeSlimBundle(t, fx.bundle)
	specRel := fx.prefix + "specs/mail/spec.md"
	for _, tc := range []struct {
		name   string
		bundle *openspec.Bundle
	}{
		{name: "full", bundle: &fx.bundle},
		{name: "slim", bundle: &slim},
	} {
		t.Run(tc.name+"_missing_owner", func(t *testing.T) {
			task := Task{
				Number:  101,
				Repo:    "r",
				Branch:  "main",
				Plan:    1,
				Request: 1,
				State:   "results_due",
				Verdict: "approve",
				History: []Review{{ID: 1, Plan: 1, OpenSpec: tc.bundle}},
				Parts: []PartSpec{
					{Key: "R1", State: "missing", Paths: []string{fx.prefix + "proposal.md"}},
					{Key: "R2", State: "missing", Paths: []string{"src/export.go"}},
				},
			}
			rep := Build(t.Context(), Snapshot{
				Repos: map[string]Repo{"r": {Path: fx.dir, Branch: "main"}},
				Tasks: []Task{task},
			}, "", Options{})
			if len(rep.Compatible) != 0 {
				t.Fatalf("expected no compatible parts on modified base (%s), got %+v", tc.name, rep.Compatible)
			}
			if len(rep.Waiting) != 2 || rep.Waiting[0].Reasons[0].Code != "openspec_missing_owner" ||
				!slices.Contains(rep.Waiting[0].Reasons[0].Files, specRel) {
				t.Fatalf("expected openspec_missing_owner for %s (%s), got %+v", specRel, tc.name, rep.Waiting)
			}
		})
	}
}

func TestOpenSpecExtraSpecOnBaseWithoutOwner(t *testing.T) {
	t.Parallel()

	fx := setupOpenSpecOrderFixture(t)
	runGitInDir(t, fx.dir, "switch", "main")
	runGitInDir(t, fx.dir, "restore", "--source=complete", "--", fx.prefix)
	extraRel := fx.prefix + "specs/old/spec.md"
	extraPath := filepath.Join(fx.dir, extraRel)
	if err := os.MkdirAll(filepath.Dir(extraPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(extraPath, []byte("# Old spec\n"), 0600); err != nil {
		t.Fatal(err)
	}
	nonMDPath := filepath.Join(fx.dir, fx.prefix+"specs/old/notes.txt")
	if err := os.WriteFile(nonMDPath, []byte("ignored non-markdown\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGitInDir(t, fx.dir, "add", fx.prefix)
	runGitInDir(t, fx.dir, "commit", "-m", "all pinned plus extra spec on main")

	slim := makeSlimBundle(t, fx.bundle)
	for _, tc := range []struct {
		name   string
		bundle *openspec.Bundle
	}{
		{name: "full", bundle: &fx.bundle},
		{name: "slim", bundle: &slim},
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
				History: []Review{{ID: 1, Plan: 1, OpenSpec: tc.bundle}},
				Parts: []PartSpec{
					{Key: "R1", State: "missing", Paths: []string{"src/export.go"}},
					{Key: "R2", State: "missing", Paths: []string{"src/export_test.go"}, Depends: []string{"R1"}},
				},
			}
			rep := Build(t.Context(), Snapshot{
				Repos: map[string]Repo{"r": {Path: fx.dir, Branch: "main"}},
				Tasks: []Task{task},
			}, "", Options{})
			if rep.Failure != nil {
				t.Fatalf("unexpected failure: %+v", rep.Failure)
			}
			if len(rep.Compatible) != 0 {
				t.Fatalf("expected no compatible parts when extra spec %s has no owner (%s), got %+v", extraRel, tc.name, rep.Compatible)
			}
			if len(rep.Waiting) != 2 {
				t.Fatalf("expected both parts waiting (%s), got %+v", tc.name, rep.Waiting)
			}
			for _, w := range rep.Waiting {
				hasMissing := slices.ContainsFunc(w.Reasons, func(r Reason) bool {
					return r.Code == "openspec_missing_owner" &&
						slices.Equal(r.Files, []string{extraRel})
				})
				if !hasMissing {
					t.Fatalf("expected %s blocked by openspec_missing_owner for %s (%s), got %+v", w.Part, extraRel, tc.name, w.Reasons)
				}
			}
		})
	}
}

func TestOpenSpecExtraSpecOnBaseWithOwner(t *testing.T) {
	t.Parallel()

	fx := setupOpenSpecOrderFixture(t)
	runGitInDir(t, fx.dir, "switch", "main")
	runGitInDir(t, fx.dir, "restore", "--source=complete", "--", fx.prefix)
	extraRel := fx.prefix + "specs/old/spec.md"
	extraPath := filepath.Join(fx.dir, extraRel)
	if err := os.MkdirAll(filepath.Dir(extraPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(extraPath, []byte("# Old spec\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGitInDir(t, fx.dir, "add", fx.prefix)
	runGitInDir(t, fx.dir, "commit", "-m", "all pinned plus extra spec on main")

	task := Task{
		Number:  101,
		Repo:    "r",
		Branch:  "main",
		Plan:    1,
		Request: 1,
		State:   "results_due",
		Verdict: "approve",
		History: []Review{{ID: 1, Plan: 1, OpenSpec: &fx.bundle}},
		Parts: []PartSpec{
			{Key: "R1", State: "missing", Paths: []string{fx.prefix + "specs/"}},
			{Key: "R2", State: "missing", Paths: []string{"src/export.go"}},
		},
	}
	rep := Build(t.Context(), Snapshot{
		Repos: map[string]Repo{"r": {Path: fx.dir, Branch: "main"}},
		Tasks: []Task{task},
	}, "", Options{})
	if rep.Failure != nil {
		t.Fatalf("unexpected failure: %+v", rep.Failure)
	}
	if len(rep.Compatible) != 1 || rep.Compatible[0].Part != "R1" {
		t.Fatalf("expected owner R1 compatible for extra spec %s, got compatible=%+v waiting=%+v", extraRel, rep.Compatible, rep.Waiting)
	}
	if len(rep.Waiting) != 1 || rep.Waiting[0].Part != "R2" || len(rep.Waiting[0].Reasons) != 1 ||
		rep.Waiting[0].Reasons[0].Code != "openspec_not_ready" ||
		!slices.Equal(rep.Waiting[0].Reasons[0].Files, []string{extraRel}) ||
		!slices.Equal(rep.Waiting[0].Reasons[0].Providers, []string{"R1"}) {
		t.Fatalf("expected R2 waiting on R1 openspec_not_ready for %s, got %+v", extraRel, rep.Waiting)
	}

	taskAfter := task
	taskAfter.Parts = slices.Clone(task.Parts)
	taskAfter.Parts[0].State = "accepted"
	afterRep := Build(t.Context(), Snapshot{
		Repos: map[string]Repo{"r": {Path: fx.dir, Branch: "main"}},
		Tasks: []Task{taskAfter},
	}, "", Options{})
	if len(afterRep.Compatible) != 1 || afterRep.Compatible[0].Part != "R2" || len(afterRep.Waiting) != 0 {
		t.Fatalf("expected R2 ready after extra-spec owner R1 is accepted, got compatible=%+v waiting=%+v", afterRep.Compatible, afterRep.Waiting)
	}
}
