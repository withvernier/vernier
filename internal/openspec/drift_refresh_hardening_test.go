package openspec

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func makeSlimBundleForTest(t *testing.T, change, relPath, body string, slim bool) Bundle {
	t.Helper()
	entry := map[string]string{"path": relPath, "body": body}
	if slim {
		entry["body_sha256"] = SHA256Hex(body)
		delete(entry, "body")
	}
	raw, err := json.Marshal(map[string]any{"change": change, "files": []any{entry}})
	if err != nil {
		t.Fatal(err)
	}
	var b Bundle
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSlimBundleCompareWorktreeAndCompareBundles(t *testing.T) {
	dir := t.TempDir()
	const rel = "openspec/changes/demo/proposal.md"
	writeFixtureFile(t, dir, rel, "Alpha")

	slimAlpha := makeSlimBundleForTest(t, "demo", rel, "Alpha", true)
	slimBeta := makeSlimBundleForTest(t, "demo", rel, "Beta", true)
	fullAlpha := makeSlimBundleForTest(t, "demo", rel, "Alpha", false)
	fullBeta := makeSlimBundleForTest(t, "demo", rel, "Beta", false)

	drift, err := slimAlpha.CompareWorktree(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slimAlpha.MatchesFileBody(slimAlpha.Files[0], "Alpha") || drift.Drifted {
		t.Fatalf("unchanged worktree reported drift for slim snapshot: %+v", drift)
	}

	// Uppercase digest in slim snapshot still matches worktree without false drift.
	upperSlim := slimAlpha
	upperSlim.FileDigests = map[string]string{rel: strings.ToUpper(SHA256Hex("Alpha"))}
	if drift, err = upperSlim.CompareWorktree(dir); err != nil || drift.Drifted {
		t.Fatalf("uppercase slim digest caused drift: err=%v drift=%+v", err, drift)
	}

	// Real modification in worktree is detected with original and new digests.
	writeFixtureFile(t, dir, rel, "Beta")
	drift, err = slimAlpha.CompareWorktree(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !drift.Drifted || len(drift.Differences) != 1 {
		t.Fatalf("expected 1 drift for changed slim snapshot, got %+v", drift)
	}
	fd := drift.Differences[0]
	if fd.Kind != "modified" || fd.BeforeSHA256 != SHA256Hex("Alpha") || fd.AfterSHA256 != SHA256Hex("Beta") || len(fd.Changes) == 0 {
		t.Fatalf("unexpected slim FileDrift: %+v", fd)
	}

	// Missing worktree file keeps recorded BeforeSHA256.
	if err := os.Remove(filepath.Join(dir, rel)); err != nil {
		t.Fatal(err)
	}
	drift, err = slimAlpha.CompareWorktree(dir)
	if err != nil || !drift.Drifted || len(drift.Differences) != 1 || drift.Differences[0].Kind != "missing" || drift.Differences[0].BeforeSHA256 != SHA256Hex("Alpha") {
		t.Fatalf("unexpected missing slim drift: err=%v drift=%+v", err, drift)
	}

	// CompareBundles detects digest differences across slim and mixed snapshots.
	diffs, err := CompareBundles(slimAlpha, slimBeta)
	if err != nil || len(diffs) != 1 || diffs[0].Status != "modified" || diffs[0].Patch == "" {
		t.Fatalf("slim vs slim different: err=%v diffs=%+v", err, diffs)
	}
	if same, err := CompareBundles(slimAlpha, slimAlpha); err != nil || len(same) != 0 {
		t.Fatalf("slim vs slim equal: err=%v diffs=%+v", err, same)
	}
	if sameMixed, err := CompareBundles(slimAlpha, fullAlpha); err != nil || len(sameMixed) != 0 {
		t.Fatalf("slim vs full equal: err=%v diffs=%+v", err, sameMixed)
	}
	if diffMixed, err := CompareBundles(slimAlpha, fullBeta); err != nil || len(diffMixed) != 1 || diffMixed[0].Status != "modified" {
		t.Fatalf("slim vs full different: err=%v diffs=%+v", err, diffMixed)
	}
}

func TestParseBundleMarkdownRoundTripWithNestedSnapshotExample(t *testing.T) {
	inner := Bundle{
		Change: "inner",
		Files:  []File{{Path: "openspec/changes/inner/proposal.md", Body: "nested body"}},
	}
	nestedBody := "Example\n\n~~~md\n" + inner.Markdown() + "\n~~~"
	outer := Bundle{
		Change: "demo",
		Files: []File{
			{Path: "openspec/changes/demo/proposal.md", Body: nestedBody},
			{Path: "openspec/changes/demo/specs/alpha/spec.md", Body: "## ADDED Requirements\nbody"},
		},
	}

	rendered := outer.Markdown()
	parsed, err := ParseBundleMarkdown(rendered)
	if err != nil {
		t.Fatalf("ParseBundleMarkdown failed on nested example: %v", err)
	}
	if parsed.Change != outer.Change || len(parsed.Files) != len(outer.Files) {
		t.Fatalf("unexpected parsed bundle: %+v", parsed)
	}
	for i := range outer.Files {
		if parsed.Files[i] != outer.Files[i] {
			t.Fatalf("file %d mismatch:\nwant=%+v\ngot =%+v", i, outer.Files[i], parsed.Files[i])
		}
	}

	// File ending directly with a header-shaped snippet still preserves the next real file.
	trickyBody := "Prefix\n## fake.md\nSHA-256 " + SHA256Hex("fake")
	tricky := Bundle{
		Change: "demo",
		Files: []File{
			{Path: "openspec/changes/demo/a.md", Body: trickyBody},
			{Path: "openspec/changes/demo/b.md", Body: "second"},
		},
	}
	parsedTricky, err := ParseBundleMarkdown(tricky.Markdown())
	if err != nil || len(parsedTricky.Files) != 2 || parsedTricky.Files[0].Body != trickyBody || parsedTricky.Files[1].Body != "second" {
		t.Fatalf("tricky boundary round-trip failed: err=%v parsed=%+v", err, parsedTricky)
	}

	// Tampered content must still fail SHA-256 verification.
	tampered := strings.Replace(rendered, "nested body", "tampered body", 1)
	if _, err := ParseBundleMarkdown(tampered); err == nil {
		t.Fatal("expected checksum error for tampered snapshot with nested example")
	}
}

func TestDiffSummaryIdenticalAndFormattingOnlyInputs(t *testing.T) {
	for _, text := range []string{"", "alpha\n", "# Title\nline 1\nline 2\n", "строка\r\n"} {
		if got := DiffSummary(text, text); len(got) != 0 {
			t.Fatalf("DiffSummary(%q, %q) = %q, want empty", text, text, got)
		}
	}
	if got := DiffSummary("alpha\r\n", "alpha\n"); len(got) != 1 || !strings.Contains(got[0], "форматирование") {
		t.Fatalf("CRLF vs LF should report formatting difference, got %q", got)
	}
	if got := DiffSummary("alpha\n", "alpha\n\n"); len(got) != 1 || !strings.Contains(got[0], "форматирование") {
		t.Fatalf("blank-line-only edit should report formatting difference, got %q", got)
	}
}

func TestDiffSummaryIgnoresMixedSpaceTabIndentedHeading(t *testing.T) {
	for _, indent := range []string{" \t", "  \t", "   \t", "\t", "    "} {
		prefix := "# Actual\n\n" + indent + "### Requirement: Example\n"
		summary := DiffSummary(prefix+"old\n", prefix+"new\n")
		if !slices.Contains(summary, "# Actual") {
			t.Fatalf("indent %q: expected # Actual in %q", indent, summary)
		}
		if slices.Contains(summary, "### Requirement: Example") {
			t.Fatalf("indent %q: leaked indented heading in %q", indent, summary)
		}
	}

	// Three spaces is a real ATX heading in CommonMark.
	realPrefix := "# Actual\n\n   ### Requirement: Real\n"
	summary := DiffSummary(realPrefix+"old\n", realPrefix+"new\n")
	if !slices.Contains(summary, "### Requirement: Real") {
		t.Fatalf("3-space heading should be recognized, got %q", summary)
	}
}

func TestSpecRequirementGapsOptionalTestColonSpace(t *testing.T) {
	const specPath = "openspec/specs/alpha/spec.md"
	const deltaPath = "openspec/changes/demo/specs/alpha/spec.md"
	const req = "### Requirement: Save\nThe system SHALL save the record.\n\n#### Scenario: Write\n- **WHEN** a record arrives\n- **THEN** the system stores it\n"

	baselineNoSpace := "## Requirements\n\n" + req + "- Test:src/x/f_test.go#TestF\n"
	delta := "## ADDED Requirements\n\n" + req

	reqs, err := requirements(File{Path: specPath, Body: baselineNoSpace}, false, nil)
	if err != nil || len(reqs) != 1 || !slices.Equal(reqs[0].Scenarios[0].Tests, []string{"src/x/f_test.go#TestF"}) {
		t.Fatalf("unexpected requirements parse: err=%v reqs=%+v", err, reqs)
	}
	_, gaps, err := specRequirementGaps(File{Path: deltaPath, Body: delta}, map[string]string{specPath: baselineNoSpace})
	if err != nil || len(gaps) != 0 {
		t.Fatalf("optional space after - Test: created false gap: err=%v gaps=%q", err, gaps)
	}
}

func TestSpecRequirementGapsIgnoresSeparateLevelThreeNotesSection(t *testing.T) {
	const specPath = "openspec/specs/alpha/spec.md"
	const deltaPath = "openspec/changes/demo/specs/alpha/spec.md"
	const req = "### Requirement: Save\nThe system SHALL save the record.\n\n#### Scenario: Write\n- **WHEN** a record arrives\n- **THEN** the system stores it\n"

	baseline := "## Requirements\n\n" + req + "- Test: src/x/f_test.go#TestF\n\n### Notes\nold note\n"
	delta := "## ADDED Requirements\n\n" + req + "\n### Notes\nnew note\n"

	_, gaps, err := specRequirementGaps(File{Path: deltaPath, Body: delta}, map[string]string{specPath: baseline})
	if err != nil || len(gaps) != 0 {
		t.Fatalf("separate H3 Notes section leaked into requirement diff: err=%v gaps=%q", err, gaps)
	}
}

func TestSpecRequirementGapsIgnoresRequirementHeadingInsideCodeExample(t *testing.T) {
	const specPath = "openspec/specs/alpha/spec.md"
	const deltaPath = "openspec/changes/demo/specs/alpha/spec.md"
	const req = "### Requirement: Save\nThe system SHALL save data.\n\n#### Scenario: Write\n- **WHEN** a record arrives\n- **THEN** it is saved\n"

	cases := []struct {
		name string
		tail string
	}{
		{
			name: "indented code block after paragraph",
			tail: "\nExample output follows.\n\n    ### Requirement: Save\n    The system SHALL show an example.\n",
		},
		{
			name: "indented code block after blank line following list item",
			tail: "\n    ### Requirement: Save\n    The system SHALL show an example.\n",
		},
		{
			name: "fenced code block",
			tail: "\nExample output follows.\n\n~~~md\n### Requirement: Save\nThe system SHALL show an example.\n~~~\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			baseline := "## Requirements\n\n" + req + "- Test: src/x/f_test.go#TestF\n" + tc.tail
			delta := "## ADDED Requirements\n\n" + strings.Replace(req, "save data", "reject data", 1) + tc.tail
			_, gaps, err := specRequirementGaps(File{Path: deltaPath, Body: delta}, map[string]string{specPath: baseline})
			if err != nil {
				t.Fatalf("specRequirementGaps failed: %v", err)
			}
			joined := strings.Join(gaps, "\n")
			if len(gaps) == 0 || !strings.Contains(joined, "save data") || !strings.Contains(joined, "reject data") {
				t.Fatalf("expected normative SHALL change to be reported, got gaps=%q", gaps)
			}
		})
	}
}

func TestGuideWarningsSkipsHistoricalMentionsAndComments(t *testing.T) {
	const atlas = "docs/diagrams/atlas.html"
	const claim = "в next реализовано сравнение без записи"

	cases := []struct {
		name     string
		files    map[string]string
		wantLen  int
		wantText string
	}{
		{
			name:     "active claim triggers warning",
			files:    map[string]string{atlas: "<p>В Next реализовано сравнение без записи.</p>"},
			wantLen:  1,
			wantText: "строка 1",
		},
		{
			name:    "past belief phrasing suppressed",
			files:   map[string]string{atlas: "<p>Раньше считалось, что " + claim + ".</p>"},
			wantLen: 0,
		},
		{
			name:    "earlier phrasing suppressed",
			files:   map[string]string{atlas: "<p>Ранее " + claim + ", теперь добавлена запись.</p>"},
			wantLen: 0,
		},
		{
			name:    "historical annotation suppressed",
			files:   map[string]string{atlas: "<p>Историческое сравнение: " + claim + ".</p>"},
			wantLen: 0,
		},
		{
			name:    "html comment suppressed",
			files:   map[string]string{atlas: "<!-- " + claim + " -->"},
			wantLen: 0,
		},
		{
			name:    "deleted tag suppressed",
			files:   map[string]string{atlas: "<p><del>" + claim + "</del></p>"},
			wantLen: 0,
		},
		{
			name:     "separate live sentence after historical sentence still warns",
			files:    map[string]string{atlas: "<p>Раньше было иначе. В Next реализовано сравнение без записи.</p>"},
			wantLen:  1,
			wantText: "строка 1",
		},
		{
			name:     "live mention on second line after historical first line warns on line 2",
			files:    map[string]string{atlas: "<p>Раньше считалось, что " + claim + ".</p>\n<p>В Next реализовано сравнение без записи.</p>"},
			wantLen:  1,
			wantText: "строка 2",
		},
		{
			name:    "unrelated file produces no warning",
			files:   map[string]string{"docs/diagrams/guide.html": claim},
			wantLen: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := GuideWarnings(tc.files, nil)
			if len(got) != tc.wantLen {
				t.Fatalf("GuideWarnings = %q, want len %d", got, tc.wantLen)
			}
			if tc.wantText != "" && !strings.Contains(got[0], tc.wantText) {
				t.Fatalf("GuideWarnings[0] = %q, want substring %q", got[0], tc.wantText)
			}
		})
	}
}

func TestCountArchiveTasksIgnoresIndentedAndFencedCodeBlocks(t *testing.T) {
	cases := []struct {
		name        string
		body        string
		wantDone    int
		wantPending int
	}{
		{
			name:        "indented four-space code block after paragraph",
			body:        "- [x] Actual\n\nNotes about examples.\n\n    - [ ] Sample\n",
			wantDone:    1,
			wantPending: 0,
		},
		{
			name:        "indented tab code block after paragraph",
			body:        "- [x] Actual\n\nNotes about examples.\n\n\t- [ ] Sample\n",
			wantDone:    1,
			wantPending: 0,
		},
		{
			name:        "nested four-tilde fenced code block",
			body:        "- [x] Actual\n\n~~~~md\n~~~\n- [ ] Sample\n~~~\n~~~~\n",
			wantDone:    1,
			wantPending: 0,
		},
		{
			name:        "real nested checklist items remain counted",
			body:        "- [x] Parent\n  - [ ] Child\n    - [ ] Grandchild\n",
			wantDone:    1,
			wantPending: 2,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			done, pending := countArchiveTasks(tc.body)
			if done != tc.wantDone || pending != tc.wantPending {
				t.Fatalf("countArchiveTasks = (done=%d, pending=%d), want (%d, %d)", done, pending, tc.wantDone, tc.wantPending)
			}
		})
	}
}

func TestDriftAndRefreshHardeningProperties(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		text := rapid.StringMatching(`[a-z0-9 ]{1,30}`).Draw(rt, "text")
		if got := DiffSummary(text+"\n", text+"\n"); len(got) != 0 {
			rt.Fatalf("identical DiffSummary returned %q", got)
		}
		if got := DiffSummary(text+"\r\n", text+"\n"); len(got) != 1 {
			rt.Fatalf("CRLF vs LF DiffSummary returned %q", got)
		}

		// Bundle.Markdown -> ParseBundleMarkdown round-trips even with an embedded snapshot.
		inner := Bundle{
			Change: "inner",
			Files:  []File{{Path: "openspec/changes/inner/proposal.md", Body: text}},
		}
		outerBody := rapid.StringMatching(`[a-z]{1,10}`).Draw(rt, "outerBody") + "\n\n~~~\n" + inner.Markdown() + "\n~~~"
		secondBody := rapid.StringMatching(`[a-z0-9]{1,12}`).Draw(rt, "secondBody")
		outer := Bundle{
			Change: "demo",
			Files: []File{
				{Path: "openspec/changes/demo/proposal.md", Body: outerBody},
				{Path: "openspec/changes/demo/specs/alpha/spec.md", Body: secondBody},
			},
		}
		parsed, err := ParseBundleMarkdown(outer.Markdown())
		if err != nil {
			rt.Fatalf("ParseBundleMarkdown failed: %v", err)
		}
		if len(parsed.Files) != 2 || parsed.Files[0].Body != outerBody || parsed.Files[1].Body != secondBody {
			rt.Fatalf("round-trip mismatch: %+v", parsed)
		}

		// Slim CompareBundles matches full CompareBundles on change presence.
		other := rapid.StringMatching(`[a-z0-9 ]{1,30}`).Draw(rt, "other")
		slimA := Bundle{
			Change:      "demo",
			Files:       []File{{Path: "proposal.md"}},
			FileDigests: map[string]string{"proposal.md": SHA256Hex(text)},
		}
		slimB := Bundle{
			Change:      "demo",
			Files:       []File{{Path: "proposal.md"}},
			FileDigests: map[string]string{"proposal.md": SHA256Hex(other)},
		}
		diffs, err := CompareBundles(slimA, slimB)
		if err != nil {
			rt.Fatalf("CompareBundles slim failed: %v", err)
		}
		wantDiffs := 0
		if text != other {
			wantDiffs = 1
		}
		if len(diffs) != wantDiffs {
			rt.Fatalf("CompareBundles slim len=%d, want %d (text=%q other=%q)", len(diffs), wantDiffs, text, other)
		}

		// Mixed space/tab indentation reaching >= 4 columns never hijacks DiffSummary headings.
		spaces := rapid.IntRange(0, 3).Draw(rt, "spaces")
		indent := strings.Repeat(" ", spaces) + "\t"
		docPrefix := "# Actual\n\n" + indent + "### Requirement: Indented\n"
		if summary := DiffSummary(docPrefix+"old\n", docPrefix+"new\n"); !slices.Contains(summary, "# Actual") || slices.Contains(summary, "### Requirement: Indented") {
			rt.Fatalf("indent %q corrupted heading summary: %q", indent, summary)
		}
	})
}

func FuzzDriftAndRefreshHardening(f *testing.F) {
	f.Add(
		"alpha\n",
		"alpha\r\n",
		"## Requirements\n### Requirement: Save\nThe system SHALL save data.\n\n#### Scenario: Write\n- **WHEN** data arrives\n- **THEN** saved\n- Test:src/x/f_test.go#TestF\n\n### Notes\nold\n",
		"- [x] Actual\n\nExamples\n\n    - [ ] Sample\n",
		"<p>Раньше считалось, что в next реализовано сравнение без записи.</p>",
	)
	f.Add(
		"# Actual\n\n \t### Requirement: Example\nold\n",
		"# Actual\n\n \t### Requirement: Example\nnew\n",
		"## ADDED Requirements\n### Requirement: Save\nThe system SHALL reject data.\n\n#### Scenario: Write\n- **WHEN** data arrives\n- **THEN** saved\n\nExample.\n\n    ### Requirement: Save\n    The system SHALL show example.\n",
		"- [x] Done\n\n~~~~\n~~~\n- [ ] Hidden\n~~~\n~~~~\n",
		"<p>В Next реализовано сравнение без записи.</p>",
	)

	f.Fuzz(func(t *testing.T, before, after, specBody, tasksBody, atlasHTML string) {
		if same := DiffSummary(before, before); len(same) != 0 {
			t.Fatalf("DiffSummary on identical input returned %q", same)
		}
		_ = DiffSummary(before, after)

		// Any valid Bundle.Markdown round-trips cleanly.
		b := Bundle{
			Change: "demo",
			Files: []File{
				{Path: "openspec/changes/demo/proposal.md", Body: before},
				{Path: "openspec/changes/demo/specs/alpha/spec.md", Body: after},
			},
		}
		parsed, err := ParseBundleMarkdown(b.Markdown())
		if err != nil {
			t.Fatalf("ParseBundleMarkdown failed on serialized bundle: %v", err)
		}
		if len(parsed.Files) != 2 || parsed.Files[0].Body != before || parsed.Files[1].Body != after {
			t.Fatalf("ParseBundleMarkdown round-trip altered content")
		}
		_, _ = ParseBundleMarkdown(before)

		_ = requirementBlocks(specBody)
		done, pending := countArchiveTasks(tasksBody)
		if done < 0 || pending < 0 {
			t.Fatalf("negative task counts: done=%d pending=%d", done, pending)
		}
		_ = GuideWarnings(map[string]string{"docs/diagrams/atlas.html": atlasHTML}, []string{"consult-vs-handoff-run"})
	})
}
