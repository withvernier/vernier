package openspec

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func makeBaselineSpec(heading, preamble string, reqs ...string) string {
	var b strings.Builder
	if heading != "" {
		b.WriteString(heading)
		b.WriteString("\n\n")
	}
	if preamble != "" {
		b.WriteString(preamble)
		b.WriteString("\n\n")
	}
	b.WriteString("## Requirements\n")
	for _, r := range reqs {
		b.WriteString("\n")
		b.WriteString(strings.TrimSpace(r))
		b.WriteString("\n")
	}
	return b.String()
}

func makeReq(title, statement, scenario, whenClause, thenClause, testRef string) string {
	var b strings.Builder
	b.WriteString("### Requirement: " + title + "\n")
	b.WriteString(statement + "\n\n")
	b.WriteString("#### Scenario: " + scenario + "\n")
	b.WriteString("- **WHEN** " + whenClause + "\n")
	b.WriteString("- **THEN** " + thenClause + "\n")
	if testRef != "" {
		b.WriteString("- Test: `" + testRef + "`\n")
	}
	return b.String()
}

func TestParseBaselineSpecCapability(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"openspec/specs/mail/spec.md", "mail"},
		{"openspec/specs/spec-governance/spec.md", "spec-governance"},
		{"./openspec/specs/tui-cli/spec.md", "tui-cli"},
		{`openspec\specs\work-review\spec.md`, "work-review"},
		{"  openspec/specs/agent-inbox/spec.md  ", "agent-inbox"},
	}
	for _, tc := range valid {
		got, ok := ParseBaselineSpecCapability(tc.in)
		if !ok || got != tc.want {
			t.Fatalf("ParseBaselineSpecCapability(%q) = (%q, %v), want (%q, true)", tc.in, got, ok, tc.want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"openspec/specs/spec.md",
		"openspec/specs//spec.md",
		"openspec/specs/./spec.md",
		"openspec/specs/../spec.md",
		"openspec/specs/a/../b/spec.md",
		"openspec/specs/../specs/mail/spec.md",
		"../openspec/specs/mail/spec.md",
		"/openspec/specs/mail/spec.md",
		"openspec/specs/a/b/spec.md",
		"openspec/specs/mail/other.md",
		"openspec/changes/c1/specs/mail/spec.md",
		"openspec/specs/bad name/spec.md",
		"openspec/specs/bad\x00cap/spec.md",
	}
	for _, in := range invalid {
		if got, ok := ParseBaselineSpecCapability(in); ok || got != "" {
			t.Fatalf("ParseBaselineSpecCapability(%q) = (%q, %v), want (\"\", false)", in, got, ok)
		}
	}
}

func TestValidateSpecMarkdown(t *testing.T) {
	validBaseline := makeBaselineSpec(
		"# Capability: demo",
		"## Purpose\n\nDemo capability.",
		makeReq("Alpha", "The system SHALL run alpha.", "Runs alpha", "alpha runs", "returns ok", "internal/openspec/merge_test.go#TestValidateSpecMarkdown"),
	)
	if issues := ValidateSpecMarkdown("openspec/specs/demo/spec.md", validBaseline, false); len(issues) != 0 {
		t.Fatalf("expected valid baseline spec, got %+v", issues)
	}

	validDelta := "## ADDED Requirements\n\n" + makeReq("Alpha", "The system MUST run alpha.", "Runs alpha", "alpha runs", "returns ok", "")
	if issues := ValidateSpecMarkdown("openspec/changes/c1/specs/demo/spec.md", validDelta, true); len(issues) != 0 {
		t.Fatalf("expected valid delta spec, got %+v", issues)
	}

	noTestBaseline := makeBaselineSpec(
		"# Capability: demo",
		"",
		makeReq("Alpha", "The system SHALL run alpha.", "Runs alpha", "alpha runs", "returns ok", ""),
	)
	if issues := ValidateSpecMarkdown("openspec/specs/demo/spec.md", noTestBaseline, false); len(issues) == 0 {
		t.Fatalf("expected baseline spec without - Test: to fail ValidateSpecMarkdown")
	}

	noModal := makeBaselineSpec(
		"# Capability: demo",
		"",
		makeReq("Weak", "The system runs without modal verb.", "Weak scenario", "invoked", "works", "a_test.go#TestA"),
	)
	if issues := ValidateSpecMarkdown("openspec/specs/demo/spec.md", noModal, false); len(issues) == 0 || !strings.Contains(issues[0].String(), "openspec/specs/demo/spec.md:") {
		t.Fatalf("expected validation issue for missing SHALL/MUST, got %+v", issues)
	}

	if issues := ValidateSpecMarkdown("openspec/specs/demo/spec.md", validBaseline+"\x00", false); len(issues) == 0 {
		t.Fatalf("expected NUL byte to fail ValidateSpecMarkdown")
	}
}

func TestMergeBaselineSpec3WayCleanIndependentAdditionsAndEdits(t *testing.T) {
	reqBase := makeReq("Base Req", "The system SHALL keep base behavior.", "Base works", "invoked", "base works", "a_test.go#TestBase")
	reqSharedV1 := makeReq("Shared Req", "The system SHALL do shared thing v1.", "Shared v1", "invoked", "returns v1", "a_test.go#TestShared")
	reqSharedV2 := makeReq("Shared Req", "The system SHALL do shared thing v2.", "Shared v2", "invoked", "returns v2", "a_test.go#TestShared")
	reqOtherV1 := makeReq("Other Req", "The system SHALL do other thing v1.", "Other v1", "invoked", "other v1", "a_test.go#TestOther")
	reqOtherV2 := makeReq("Other Req", "The system SHALL do other thing v2.", "Other v2", "invoked", "other v2", "a_test.go#TestOther")
	reqA := makeReq("Feature A", "The system SHALL provide Feature A.", "Feature A works", "A is called", "A succeeds", "a_test.go#TestA")
	reqB := makeReq("Feature B", "The system SHALL provide Feature B.", "Feature B works", "B is called", "B succeeds", "a_test.go#TestB")

	base := makeBaselineSpec("# Capability: tui-cli", "## Purpose\n\nInitial purpose.", reqBase, reqSharedV1, reqOtherV1)
	ours := makeBaselineSpec("# Capability: tui-cli", "## Purpose\n\nUpdated purpose in ours.", reqBase, reqSharedV1, reqOtherV2, reqA)
	theirs := makeBaselineSpec("# Capability: tui-cli", "## Purpose\n\nInitial purpose.", reqBase, reqSharedV2, reqOtherV1, reqB)

	res, err := MergeBaselineSpec3Way(base, ours, theirs, "tui-cli")
	if err != nil {
		t.Fatalf("MergeBaselineSpec3Way: %v", err)
	}
	if !res.Clean || len(res.Conflicts) != 0 {
		t.Fatalf("expected clean merge, got res=%+v", res)
	}
	if !slices.Equal(res.AddedFromOurs, []string{"Feature A"}) {
		t.Fatalf("AddedFromOurs = %v, want [Feature A]", res.AddedFromOurs)
	}
	if !slices.Equal(res.AddedFromTheirs, []string{"Feature B"}) {
		t.Fatalf("AddedFromTheirs = %v, want [Feature B]", res.AddedFromTheirs)
	}
	for _, want := range []string{
		"Updated purpose in ours.",
		"### Requirement: Base Req",
		"shared thing v2",
		"other thing v2",
		"### Requirement: Feature A",
		"### Requirement: Feature B",
	} {
		if !strings.Contains(res.Merged, want) {
			t.Fatalf("expected %q in merged spec:\n%s", want, res.Merged)
		}
	}
	if issues := ValidateSpecMarkdown("openspec/specs/tui-cli/spec.md", res.Merged, false); len(issues) != 0 {
		t.Fatalf("merged spec failed ValidateSpecMarkdown: %+v", issues)
	}

	// Идентичное добавление и одинаковая правка с обеих сторон дедуплицируются без конфликта.
	resSame, err := MergeBaselineSpec3Way(base, ours, ours, "tui-cli")
	if err != nil || !resSame.Clean {
		t.Fatalf("expected clean identical merge, got err=%v res=%+v", err, resSame)
	}
	if strings.Count(resSame.Merged, "### Requirement: Feature A") != 1 {
		t.Fatalf("expected Feature A once, got:\n%s", resSame.Merged)
	}
	if len(resSame.AddedFromOurs) != 0 || len(resSame.AddedFromTheirs) != 0 {
		t.Fatalf("expected no one-sided additions for identical branches, got ours=%v theirs=%v", resSame.AddedFromOurs, resSame.AddedFromTheirs)
	}
}

func TestMergeBaselineSpec3WayAddAddAndFencesAndDefaultHeading(t *testing.T) {
	fencedReq := "### Requirement: Fenced\nThe system SHALL preserve fences and inline ```code``` snippets.\n\n~~~markdown\n## REMOVED Requirements\n### Requirement: FakeTilde\n~~~\n\n```markdown\n### Requirement: FakeBacktick\n```\n\n#### Scenario: Preserved\n- **WHEN** merged\n- **THEN** fences stay intact\n- Test: `a_test.go#TestFence`\n"
	extraReq := makeReq("Extra", "The system SHALL add extra.", "Extra works", "called", "ok", "a_test.go#TestExtra")

	ours := makeBaselineSpec("", "", fencedReq)
	theirs := makeBaselineSpec("", "", extraReq)

	res, err := MergeBaselineSpec3Way("", ours, theirs, "fenced")
	if err != nil || !res.Clean {
		t.Fatalf("expected clean add/add merge, got err=%v res=%+v", err, res)
	}
	if !strings.HasPrefix(res.Merged, "# Capability: fenced\n") {
		t.Fatalf("expected default heading '# Capability: fenced', got:\n%s", res.Merged)
	}
	if !strings.Contains(res.Merged, "### Requirement: Fenced") || !strings.Contains(res.Merged, "### Requirement: Extra") {
		t.Fatalf("expected both Fenced and Extra in merged spec:\n%s", res.Merged)
	}
	if !slices.Equal(res.AddedFromOurs, []string{"Fenced"}) || !slices.Equal(res.AddedFromTheirs, []string{"Extra"}) {
		t.Fatalf("unexpected additions: ours=%v theirs=%v", res.AddedFromOurs, res.AddedFromTheirs)
	}
	if issues := ValidateSpecMarkdown("openspec/specs/fenced/spec.md", res.Merged, false); len(issues) != 0 {
		t.Fatalf("merged fenced spec failed ValidateSpecMarkdown: %+v", issues)
	}

	// Парсер merge.go корректно различает вложенные 4-backtick ограждения CommonMark.
	nestedDoc := parseBaselineSpecDoc("# Capability: nested\n\n## Requirements\n\n### Requirement: Outer\nThe system SHALL keep nested.\n\n````markdown\n```\n### Requirement: NestedFake\n```\n````\n")
	if len(nestedDoc.reqs) != 1 || nestedDoc.reqs[0].Title != "Outer" {
		t.Fatalf("expected 1 Outer requirement for nested fence, got %+v", nestedDoc.reqs)
	}
}

func TestMergeBaselineSpec3WayRequirementDeletions(t *testing.T) {
	reqKeep := makeReq("Keep Req", "The system SHALL keep this.", "Keep", "called", "kept", "a_test.go#TestKeep")
	reqDropV1 := makeReq("Drop Req", "The system SHALL do old drop.", "Drop v1", "called", "v1", "a_test.go#TestDrop")
	reqDropV2 := makeReq("Drop Req", "The system SHALL do updated drop.", "Drop v2", "called", "v2", "a_test.go#TestDrop")

	base := makeBaselineSpec("# Capability: del", "", reqKeep, reqDropV1)
	dropped := makeBaselineSpec("# Capability: del", "", reqKeep)
	modified := makeBaselineSpec("# Capability: del", "", reqKeep, reqDropV2)

	// Безопасное удаление в ours при неизменённом theirs.
	resOursDel, err := MergeBaselineSpec3Way(base, dropped, base, "del")
	if err != nil || !resOursDel.Clean {
		t.Fatalf("expected clean deletion from ours, got err=%v res=%+v", err, resOursDel)
	}
	if strings.Contains(resOursDel.Merged, "Drop Req") {
		t.Fatalf("Drop Req should be deleted:\n%s", resOursDel.Merged)
	}

	// Безопасное удаление в theirs при неизменённом ours.
	resTheirsDel, err := MergeBaselineSpec3Way(base, base, dropped, "del")
	if err != nil || !resTheirsDel.Clean {
		t.Fatalf("expected clean deletion from theirs, got err=%v res=%+v", err, resTheirsDel)
	}
	if strings.Contains(resTheirsDel.Merged, "Drop Req") {
		t.Fatalf("Drop Req should be deleted:\n%s", resTheirsDel.Merged)
	}

	// Обе стороны удалили одно и то же требование.
	resBothDel, err := MergeBaselineSpec3Way(base, dropped, dropped, "del")
	if err != nil || !resBothDel.Clean || strings.Contains(resBothDel.Merged, "Drop Req") {
		t.Fatalf("expected clean dual deletion, got err=%v res=%+v", err, resBothDel)
	}

	// Конфликт: удалено в ours и изменено в theirs.
	resConflict1, err := MergeBaselineSpec3Way(base, dropped, modified, "del")
	if err != nil || resConflict1.Clean || !slices.Contains(resConflict1.Conflicts, "Drop Req") {
		t.Fatalf("expected conflict on Drop Req (ours deleted, theirs modified), got err=%v res=%+v", err, resConflict1)
	}

	// Конфликт: удалено в theirs и изменено в ours.
	resConflict2, err := MergeBaselineSpec3Way(base, modified, dropped, "del")
	if err != nil || resConflict2.Clean || !slices.Contains(resConflict2.Conflicts, "Drop Req") {
		t.Fatalf("expected conflict on Drop Req (theirs deleted, ours modified), got err=%v res=%+v", err, resConflict2)
	}
}

func TestMergeBaselineSpec3WayFileDeletions(t *testing.T) {
	req1 := makeReq("Alpha", "The system SHALL run alpha.", "Alpha", "run", "ok", "a_test.go#TestAlpha")
	req2 := makeReq("Beta", "The system SHALL run beta.", "Beta", "run", "ok", "a_test.go#TestBeta")
	base := makeBaselineSpec("# Capability: cap", "", req1)
	modified := makeBaselineSpec("# Capability: cap", "", req1, req2)

	cases := []struct {
		name         string
		ours, theirs string
		wantConflict string
	}{
		{"ours deleted vs theirs modified", "", modified, "file deleted in ours vs modified in theirs"},
		{"theirs deleted vs ours modified", modified, "", "file deleted in theirs vs modified in ours"},
		{"ours deleted vs theirs unchanged", "", base, "file deleted"},
		{"theirs deleted vs ours unchanged", base, "", "file deleted"},
		{"both deleted", "", "", "file deleted"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := MergeBaselineSpec3Way(base, tc.ours, tc.theirs, "cap")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Clean || res.Merged != "" || !slices.Equal(res.Conflicts, []string{tc.wantConflict}) {
				t.Fatalf("got res=%+v, want Clean=false Merged=\"\" Conflicts=[%q]", res, tc.wantConflict)
			}
		})
	}
}

func TestMergeBaselineSpec3WayConflictsAndInvalidArgs(t *testing.T) {
	reqBase := makeReq("Shared", "The system SHALL do v1.", "Shared", "run", "v1", "a_test.go#TestShared")
	reqOurs := makeReq("Shared", "The system SHALL do ours.", "Shared", "run", "ours", "a_test.go#TestShared")
	reqTheirs := makeReq("Shared", "The system SHALL do theirs.", "Shared", "run", "theirs", "a_test.go#TestShared")

	base := makeBaselineSpec("# Capability: demo", "## Purpose\n\nBase purpose.", reqBase)

	// Конфликт заголовка.
	oursHead := makeBaselineSpec("# Capability: demo-ours", "## Purpose\n\nBase purpose.", reqBase)
	theirsHead := makeBaselineSpec("# Capability: demo-theirs", "## Purpose\n\nBase purpose.", reqBase)
	resHead, err := MergeBaselineSpec3Way(base, oursHead, theirsHead, "demo")
	if err != nil || resHead.Clean || !slices.Contains(resHead.Conflicts, "heading") {
		t.Fatalf("expected heading conflict, got err=%v res=%+v", err, resHead)
	}

	// Конфликт преамбулы.
	oursPre := makeBaselineSpec("# Capability: demo", "## Purpose\n\nOurs purpose.", reqBase)
	theirsPre := makeBaselineSpec("# Capability: demo", "## Purpose\n\nTheirs purpose.", reqBase)
	resPre, err := MergeBaselineSpec3Way(base, oursPre, theirsPre, "demo")
	if err != nil || resPre.Clean || !slices.Contains(resPre.Conflicts, "preamble") {
		t.Fatalf("expected preamble conflict, got err=%v res=%+v", err, resPre)
	}

	// Конфликт одного требования.
	oursEdit := makeBaselineSpec("# Capability: demo", "## Purpose\n\nBase purpose.", reqOurs)
	theirsEdit := makeBaselineSpec("# Capability: demo", "## Purpose\n\nBase purpose.", reqTheirs)
	resReq, err := MergeBaselineSpec3Way(base, oursEdit, theirsEdit, "demo")
	if err != nil || resReq.Clean || !slices.Contains(resReq.Conflicts, "Shared") {
		t.Fatalf("expected Shared conflict, got err=%v res=%+v", err, resReq)
	}

	// Конфликт одноимённого нового требования с разным телом.
	newOurs := makeBaselineSpec("# Capability: demo", "", reqBase, makeReq("NewReq", "The system SHALL do A.", "A", "run", "A", "a_test.go#TestA"))
	newTheirs := makeBaselineSpec("# Capability: demo", "", reqBase, makeReq("NewReq", "The system SHALL do B.", "B", "run", "B", "a_test.go#TestB"))
	resNew, err := MergeBaselineSpec3Way(base, newOurs, newTheirs, "demo")
	if err != nil || resNew.Clean || !slices.Contains(resNew.Conflicts, "NewReq") {
		t.Fatalf("expected NewReq conflict, got err=%v res=%+v", err, resNew)
	}

	// Некорректное имя capability.
	for _, badCap := range []string{"", "   ", "a/b", "..", ".", "bad cap"} {
		if _, err := MergeBaselineSpec3Way(base, base, base, badCap); err == nil {
			t.Fatalf("expected error for invalid capability name %q", badCap)
		}
	}
}

func TestMergeBaselineSpec3WayRejectsInvalidOpenSpecMarkdown(t *testing.T) {
	validReq := makeReq("Valid", "The system SHALL work.", "Works", "run", "ok", "a_test.go#TestValid")
	base := makeBaselineSpec("# Capability: demo", "", validReq)

	// 1. Новое требование без SHALL/MUST.
	badModal := makeBaselineSpec("# Capability: demo", "", validReq, makeReq("Weak", "The system does stuff.", "Weak", "run", "ok", "a_test.go#TestWeak"))
	resModal, err := MergeBaselineSpec3Way(base, badModal, base, "demo")
	if err != nil || resModal.Clean || len(resModal.Conflicts) == 0 || !strings.HasPrefix(resModal.Conflicts[0], "openspec validation:") {
		t.Fatalf("expected openspec validation failure for missing modal verb, got err=%v res=%+v", err, resModal)
	}

	// 2. Новое требование без ссылки - Test: в baseline-спецификации.
	noTest := makeBaselineSpec("# Capability: demo", "", validReq, makeReq("Untested", "The system SHALL work.", "Untested", "run", "ok", ""))
	resNoTest, err := MergeBaselineSpec3Way(base, noTest, base, "demo")
	if err != nil || resNoTest.Clean || len(resNoTest.Conflicts) == 0 || !strings.HasPrefix(resNoTest.Conflicts[0], "openspec validation:") {
		t.Fatalf("expected openspec validation failure for missing - Test:, got err=%v res=%+v", err, resNoTest)
	}

	// 3. Все требования удалены -> пустая секция ## Requirements не проходит валидацию.
	emptyReqs := "# Capability: demo\n\n## Requirements\n"
	resEmpty, err := MergeBaselineSpec3Way(base, emptyReqs, base, "demo")
	if err != nil || resEmpty.Clean || len(resEmpty.Conflicts) == 0 || !strings.HasPrefix(resEmpty.Conflicts[0], "openspec validation:") {
		t.Fatalf("expected openspec validation failure when all requirements deleted, got err=%v res=%+v", err, resEmpty)
	}
}

func TestMergeBaselineSpec3WayRepositoryBaselineSpecsRoundTrip(t *testing.T) {
	specsDir := filepath.Join("..", "..", "openspec", "specs")
	entries, err := os.ReadDir(specsDir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", specsDir, err)
	}
	checked := 0
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		capName := e.Name()
		rel := "openspec/specs/" + capName + "/spec.md"
		if parsed, ok := ParseBaselineSpecCapability(rel); !ok || parsed != capName {
			t.Fatalf("ParseBaselineSpecCapability(%q) = (%q, %v)", rel, parsed, ok)
		}
		raw, err := os.ReadFile(filepath.Join(specsDir, capName, "spec.md"))
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", rel, err)
		}
		content := string(raw)
		if issues := ValidateSpecMarkdown(rel, content, false); len(issues) != 0 {
			t.Fatalf("%s failed ValidateSpecMarkdown: %+v", rel, issues)
		}
		res, err := MergeBaselineSpec3Way(content, content, content, capName)
		if err != nil || !res.Clean {
			t.Fatalf("%s self-merge failed: err=%v res=%+v", rel, err, res)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("expected at least one baseline spec in openspec/specs")
	}
}
