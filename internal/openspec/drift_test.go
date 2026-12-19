package openspec

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func setupDriftFixture(t *testing.T) (string, Bundle, []PartScope) {
	t.Helper()
	dir := t.TempDir()
	const prefix = "openspec/changes/add-export/"
	archBody := `system: {id: reporting, name: Отчётность}
people:
  - {id: analyst, name: Аналитик}
external:
  - {id: storage, name: Файлы}
containers:
  - {id: app, name: Сервис экспорта}
components:
  - id: csv-export
    name: Выгрузка CSV
    container: app
    code: [internal/export/csv]
    capabilities: [export-csv]
  - id: excel-export
    name: Выгрузка Excel
    container: app
    code: [internal/export/excel]
    capabilities: [export-excel]
relations:
  - {from: analyst, to: app, label: Запрашивает отчёт}
traces:
  - {component: csv-export, file: internal/export/csv/writer.go, symbol: WriteCSV, test: internal/export/csv/writer_test.go#TestWriteCSV}
`
	adrExcel := `---
status: proposed
affects_c4: [excel-export]
capabilities: [export-excel]
---
# ADR-0001: Точность выгрузки Excel

Сохранять числа в Excel с точностью до 2 знаков.
`
	propBody := "---\ntask: VRN-122\nadrs: [ADR-0001]\n---\n# Выгрузка CSV и Excel\n"
	csvDelta := "## ADDED Requirements\n\n### Requirement: Выгрузка CSV\nСистема SHALL выгружать CSV в UTF-8.\n\n#### Scenario: Базовый CSV\n- **WHEN** запрошен CSV\n- **THEN** формируется export.csv\n"
	excelDelta := "## ADDED Requirements\n\n### Requirement: Точность Excel\nСистема SHALL округлять суммы в Excel до 2 знаков.\n\n#### Scenario: Итоговая строка\n- **WHEN** формируется отчёт Excel\n- **THEN** итоги округляются до 2 знаков\n"

	files := map[string]string{
		manifest:                              archBody,
		"docs/adr/ADR-0001-excel.md":          adrExcel,
		prefix + "proposal.md":                propBody,
		prefix + "specs/export-csv/spec.md":   csvDelta,
		prefix + "specs/export-excel/spec.md": excelDelta,
		prefix + "design.md":                  "# Design\n",
		prefix + "tasks.md":                   "- [ ] R1 CSV\n- [ ] R2 Excel\n",
	}
	for rel, body := range files {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	bundle, err := Change(dir, "add-export", "VRN-122")
	if err != nil {
		t.Fatal(err)
	}
	parts := []PartScope{
		{Key: "R1", Paths: []string{"internal/export/csv/", "openspec/changes/add-export/"}},
		{Key: "R2", Paths: []string{"internal/export/excel/", "openspec/changes/add-export/"}},
	}
	return dir, bundle, parts
}

func writeFixtureFile(t *testing.T, dir, rel, body string) {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCompareWorktreeIgnoresWorkingFiles(t *testing.T) {
	dir, bundle, parts := setupDriftFixture(t)

	got, err := bundle.CompareWorktree(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Drifted || len(got.Differences) != 0 || len(got.AffectedParts(parts)) != 0 {
		t.Fatalf("expected clean worktree, got %+v", got)
	}

	// Editing tasks.md and design.md must never trigger requirement drift.
	writeFixtureFile(t, dir, "openspec/changes/add-export/tasks.md", "- [x] R1 CSV\n- [ ] R2 Excel (в работе)\n")
	writeFixtureFile(t, dir, "openspec/changes/add-export/design.md", "# Обновлённые рабочие заметки\n")
	got, err = bundle.CompareWorktree(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Drifted || len(got.Differences) != 0 || len(got.AffectedParts(parts)) != 0 {
		t.Fatalf("working files triggered drift: %+v", got)
	}

	// Even if a bundle somehow included tasks.md or design.md, they are excluded from contract drift.
	withWorking := bundle
	withWorking.Files = append(slices.Clone(bundle.Files),
		File{Path: "openspec/changes/add-export/tasks.md", Body: "old"},
		File{Path: "openspec/changes/add-export/design.md", Body: "old"},
	)
	got, err = withWorking.CompareWorktree(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Drifted {
		t.Fatalf("explicitly excluded working files triggered drift: %+v", got)
	}
}

func TestCompareWorktreeMapsSpecDeltaViaC4ToSinglePart(t *testing.T) {
	dir, bundle, parts := setupDriftFixture(t)

	excelSpec := "openspec/changes/add-export/specs/export-excel/spec.md"
	updated := "## ADDED Requirements\n\n### Requirement: Точность Excel\nСистема SHALL округлять суммы в Excel до 4 знаков.\n\n#### Scenario: Итоговая строка\n- **WHEN** формируется отчёт Excel\n- **THEN** итоги округляются до 4 знаков\n"
	writeFixtureFile(t, dir, excelSpec, updated)

	got, err := bundle.CompareWorktree(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Drifted || len(got.Differences) != 1 {
		t.Fatalf("expected 1 file drift, got %+v", got)
	}
	diff := got.Differences[0]
	if diff.Path != excelSpec || diff.Kind != "modified" || diff.BeforeSHA256 == "" || diff.AfterSHA256 == "" || diff.BeforeSHA256 == diff.AfterSHA256 {
		t.Fatalf("unexpected file drift metadata: %+v", diff)
	}
	if !slices.Equal(diff.Capabilities, []string{"export-excel"}) ||
		!slices.Equal(diff.Components, []string{"excel-export"}) ||
		!slices.Equal(diff.CodePaths, []string{"internal/export/excel"}) {
		t.Fatalf("unexpected C4 mapping: %+v", diff)
	}
	joined := strings.Join(diff.Changes, "\n")
	if !strings.Contains(joined, "Точность Excel") || !strings.Contains(joined, "2 знаков") || !strings.Contains(joined, "4 знаков") {
		t.Fatalf("expected compact diff summary, got %+v", diff.Changes)
	}

	affected := got.AffectedParts(parts)
	if !slices.Equal(affected, []string{"R2"}) {
		t.Fatalf("want only R2 affected, got %v", affected)
	}
	mapped := got.MapParts(parts)
	if mapped[0].Drifted || !mapped[1].Drifted || !slices.Equal(mapped[1].Files, []string{excelSpec}) {
		t.Fatalf("unexpected per-part mapping: %+v", mapped)
	}
}

func TestCompareWorktreeADRManifestProposalAndAddedOrMissingFiles(t *testing.T) {
	t.Run("ADR maps to affected component only", func(t *testing.T) {
		dir, bundle, parts := setupDriftFixture(t)
		adrPath := "docs/adr/ADR-0001-excel.md"
		writeFixtureFile(t, dir, adrPath, "---\nstatus: accepted\naffects_c4: [excel-export]\ncapabilities: [export-excel]\n---\n# ADR-0001: Точность выгрузки Excel\n\nСохранять числа в Excel без округления.\n")

		got, err := bundle.CompareWorktree(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Drifted || len(got.Differences) != 1 || got.Differences[0].Path != adrPath {
			t.Fatalf("unexpected ADR drift: %+v", got)
		}
		if !slices.Equal(got.AffectedParts(parts), []string{"R2"}) {
			t.Fatalf("want only R2 affected by Excel ADR, got %v", got.AffectedParts(parts))
		}
	})

	t.Run("added markdown under specs is detected", func(t *testing.T) {
		dir, bundle, parts := setupDriftFixture(t)
		extraScoped := "openspec/changes/add-export/specs/export-excel/extra.md"
		writeFixtureFile(t, dir, extraScoped, "### Requirement: Дополнительное правило Excel\n")
		// Hidden dotfiles must be ignored.
		writeFixtureFile(t, dir, "openspec/changes/add-export/specs/.DS_Store", "junk")

		got, err := bundle.CompareWorktree(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Drifted || len(got.Differences) != 1 || got.Differences[0].Kind != "added" || got.Differences[0].Path != extraScoped {
			t.Fatalf("unexpected added spec drift: %+v", got)
		}
		if !slices.Equal(got.AffectedParts(parts), []string{"R2"}) {
			t.Fatalf("want only R2 affected by added excel spec, got %v", got.AffectedParts(parts))
		}

		// Adding a spec for an unmapped capability affects all parts conservatively.
		extraUnknown := "openspec/changes/add-export/specs/export-pdf/spec.md"
		writeFixtureFile(t, dir, extraUnknown, "### Requirement: PDF\n")
		got, err = bundle.CompareWorktree(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Differences) != 2 || !slices.Equal(got.AffectedParts(parts), []string{"R1", "R2"}) {
			t.Fatalf("expected unknown spec to affect all parts, got %+v", got)
		}
	})

	t.Run("missing pinned file and symlink are reported", func(t *testing.T) {
		dir, bundle, parts := setupDriftFixture(t)
		csvSpec := "openspec/changes/add-export/specs/export-csv/spec.md"
		if err := os.Remove(filepath.Join(dir, csvSpec)); err != nil {
			t.Fatal(err)
		}
		got, err := bundle.CompareWorktree(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Drifted || len(got.Differences) != 1 || got.Differences[0].Kind != "missing" || !slices.Equal(got.AffectedParts(parts), []string{"R1"}) {
			t.Fatalf("unexpected missing file drift: %+v", got)
		}

		// Replacing a contract file with a symlink must be caught by OpenRoot/sourceBytes.
		if err := os.Symlink(filepath.Join(dir, "openspec/changes/add-export/design.md"), filepath.Join(dir, csvSpec)); err != nil {
			t.Fatal(err)
		}
		got, err = bundle.CompareWorktree(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Drifted || len(got.Differences) != 1 || got.Differences[0].Kind != "modified" {
			t.Fatalf("expected symlink to be flagged as modified drift, got %+v", got)
		}
	})

	t.Run("architecture component edit maps to component part only", func(t *testing.T) {
		dir, bundle, parts := setupDriftFixture(t)
		var orig string
		for _, f := range bundle.Files {
			if f.Path == manifest {
				orig = f.Body
			}
		}
		updated := strings.Replace(orig, "name: Выгрузка Excel", "name: Выгрузка Excel (обновлено)", 1)
		writeFixtureFile(t, dir, manifest, updated)

		got, err := bundle.CompareWorktree(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Drifted || !slices.Equal(got.AffectedParts(parts), []string{"R2"}) {
			t.Fatalf("expected only R2 affected by excel-export manifest change, got %+v %v", got, got.AffectedParts(parts))
		}
	})

	t.Run("proposal edit affects all parts", func(t *testing.T) {
		dir, bundle, parts := setupDriftFixture(t)
		writeFixtureFile(t, dir, "openspec/changes/add-export/proposal.md", "---\ntask: VRN-122\nadrs: [ADR-0001]\n---\n# Изменённый объем задачи\n")

		got, err := bundle.CompareWorktree(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Drifted || !got.AllParts || !slices.Equal(got.AffectedParts(parts), []string{"R1", "R2"}) {
			t.Fatalf("expected proposal change to affect all parts, got %+v", got)
		}
	})

	t.Run("missing worktree directory returns error", func(t *testing.T) {
		_, bundle, _ := setupDriftFixture(t)
		if _, err := bundle.CompareWorktree(filepath.Join(t.TempDir(), "does-not-exist")); err == nil {
			t.Fatal("expected error for missing directory")
		}
	})
}

func TestParseBundleMarkdownRoundTrip(t *testing.T) {
	_, bundle, _ := setupDriftFixture(t)
	rendered := bundle.Markdown()
	parsed, err := ParseBundleMarkdown(rendered)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(bundle, parsed); diff != "" {
		t.Fatalf("round trip (-want +got):\n%s", diff)
	}

	// Tampered content must fail SHA-256 verification.
	tampered := strings.Replace(rendered, "2 знаков", "4 знаков", 1)
	if _, err := ParseBundleMarkdown(tampered); err == nil {
		t.Fatal("expected error for tampered markdown snapshot")
	}
	if _, err := ParseBundleMarkdown("# Plain markdown\nbody\n"); err == nil {
		t.Fatal("expected error for plain markdown")
	}
}

func TestDiffSummaryPlainText(t *testing.T) {
	lines := DiffSummary("Для CSV использовать UTF-8.\nВ Excel округлять до 2 знаков.\n", "Для CSV использовать UTF-8.\nВ Excel сохранять без округления.\n")
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "- В Excel округлять до 2 знаков.") || !strings.Contains(joined, "+ В Excel сохранять без округления.") {
		t.Fatalf("unexpected diff summary: %+v", lines)
	}
}
