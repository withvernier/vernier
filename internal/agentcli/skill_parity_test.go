package agentcli

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"vernier/skills"
)

func TestSkillCommandParity(t *testing.T) {
	files, err := skills.ListSkillFiles()
	if err != nil {
		t.Fatalf("skills.ListSkillFiles failed: %v", err)
	}
	if !slices.Contains(files, "SKILL.md") {
		t.Fatalf("expected SKILL.md in ListSkillFiles, got %v", files)
	}
	if !slices.Contains(files, "agents/openai.yaml") {
		t.Fatalf("expected agents/openai.yaml in ListSkillFiles, got %v", files)
	}

	skillRaw, err := skills.ReadFile(skills.SkillPath)
	if err != nil {
		t.Fatalf("read SKILL.md: %v", err)
	}
	skillText := string(skillRaw)

	// 1. Verify every references/<name>.md and recipes/<name>.md link in SKILL.md exists and has no orphans.
	assertSkillDirLinks(t, skillText, files, "references/", 6)
	assertSkillDirLinks(t, skillText, files, "recipes/", 4)

	// 2. Concatenate all markdown documentation in skills/vernier/ (SKILL.md + recipes/*.md + references/*.md).
	var corpus strings.Builder
	for _, f := range files {
		if !strings.HasSuffix(f, ".md") {
			continue
		}
		raw, rerr := skills.ReadFile("vernier/" + f)
		if rerr != nil {
			t.Fatalf("read %s: %v", f, rerr)
		}
		corpus.Write(raw)
		corpus.WriteByte('\n')
	}
	allDocs := corpus.String()

	// 3. Verify every public `vrn agent` subcommand is documented across skills/vernier/.
	agentCommands := []string{
		"inbox", "watch", "ack", "review", "brief", "doctor", "worktree",
		"spec", "adr", "arch", "code", "context", "next", "show", "thread",
		"search", "proposal", "ask", "critical", "progress", "discover",
		"plan", "check", "start", "check-write", "test-guard", "evaluate",
		"audit", "stop", "submit", "consult", "handoff", "wait", "merge-sync",
		"wave", "metrics", "uri", "artifact", "discovery", "journal",
		"attention", "rag", "research", "friction", "merge-checks", "intake",
		"fleet",
	}
	for _, cmd := range agentCommands {
		pattern := regexp.MustCompile(`(?m)(?:^|[^a-zA-Z0-9_-])` + regexp.QuoteMeta(cmd) + `(?:$|[^a-zA-Z0-9_-])`)
		if !pattern.MatchString(allDocs) {
			t.Errorf("vrn agent subcommand %q is not documented in skills/vernier/", cmd)
		}
	}

	// 4. Verify key operator boundaries are documented across skills/vernier/.
	operatorBoundaries := []string{
		"vrn setup",
		"vrn init",
		"vrn pair",
		"vrn close",
		"vrn backup",
		"vrn worktree prune",
		"vrn plugin",
		"vrn rag",
		"vrn config",
		"vrn doctor",
		"vrn login",
		"vrn logout",
	}
	for _, op := range operatorBoundaries {
		if !strings.Contains(allDocs, op) {
			t.Errorf("operator boundary %q is not documented in skills/vernier/", op)
		}
	}
}

func assertSkillDirLinks(t *testing.T, skillText string, files []string, prefix string, minCount int) {
	t.Helper()
	linkRe := regexp.MustCompile(regexp.QuoteMeta(prefix) + `[a-z0-9][a-z0-9-]*\.md`)
	linked := linkRe.FindAllString(skillText, -1)
	linkedSet := map[string]bool{}
	for _, rel := range linked {
		linkedSet[rel] = true
		if !slices.Contains(files, rel) {
			t.Fatalf("SKILL.md references %q which does not exist in skills.FS (%v)", rel, files)
		}
		raw, rerr := skills.ReadFile("vernier/" + rel)
		if rerr != nil || len(strings.TrimSpace(string(raw))) == 0 {
			t.Fatalf("linked asset %q unreadable or empty: err=%v", rel, rerr)
		}
	}
	if len(linkedSet) < minCount {
		t.Fatalf("expected at least %d unique %s*.md links in SKILL.md, got %d (%v)", minCount, prefix, len(linkedSet), linked)
	}
	for _, f := range files {
		if strings.HasPrefix(f, prefix) && strings.HasSuffix(f, ".md") && !linkedSet[f] {
			t.Fatalf("embedded asset %q is not linked from SKILL.md", f)
		}
	}
}

func TestSkillOperationalContracts(t *testing.T) {
	files, err := skills.ListSkillFiles()
	if err != nil {
		t.Fatalf("skills.ListSkillFiles failed: %v", err)
	}
	skillRaw, err := skills.ReadFile(skills.SkillPath)
	if err != nil {
		t.Fatalf("read SKILL.md: %v", err)
	}
	skillText := string(skillRaw)

	// Verify all expected reference and recipe files are embedded and linked from SKILL.md.
	expectedAssets := []string{
		"recipes/adversarial-self-review.md",
		"recipes/error-recovery.md",
		"recipes/evaluate-and-submit.md",
		"recipes/plan-l2.md",
		"references/coordinator-chief.md",
		"references/git-and-worktrees.md",
		"references/inbox-and-watch.md",
		"references/openspec-and-adr.md",
		"references/ui-and-docs-verification.md",
		"references/verification-and-security.md",
	}
	for _, asset := range expectedAssets {
		if !slices.Contains(files, asset) {
			t.Errorf("expected asset %q in skills.ListSkillFiles(), got %v", asset, files)
		}
		if !strings.Contains(skillText, asset) {
			t.Errorf("expected SKILL.md to link %q", asset)
		}
	}

	var corpus strings.Builder
	for _, f := range files {
		if !strings.HasSuffix(f, ".md") {
			continue
		}
		raw, rerr := skills.ReadFile("vernier/" + f)
		if rerr != nil {
			t.Fatalf("read %s: %v", f, rerr)
		}
		corpus.Write(raw)
		corpus.WriteByte('\n')
	}
	allDocs := corpus.String()

	// Verify key operational contracts are documented across skills/vernier/.
	contracts := []string{
		"ScenarioEvidence",
		`"scenario"`,
		`"status"`,
		"outcome_recorded",
		".scenario_evidence",
		"vrn agent code",
		"checks_due",
		"-impact",
		"-target",
		"-all",
		"wait -request",
		"headless",
		"Chrome",
		"600",
		"120",
		"sqlc",
		"TestNoInlineSQLInDeskGoFiles",
		"make dogfood",
		"vrn init --git-hooks",
		"/api/oob/",
		"spec archive",
		"vrn agent spec archive",
		"when_changed",
		".vrn/checks.json",
		"ToolsBridge",
		"Vernier stack v1",
		"ADR-0064",
		"ADR-0065",
		"ADR-0066",
		"PolicyLease",
		"coedit_conflict",
	}
	for _, token := range contracts {
		if !strings.Contains(allDocs, token) {
			t.Errorf("operational contract token %q is not documented in skills/vernier/", token)
		}
	}
}

func TestSkillParitySpecArchive(t *testing.T) {
	skillRaw, err := skills.ReadFile(skills.SkillPath)
	if err != nil {
		t.Fatalf("read SKILL.md: %v", err)
	}
	skillText := string(skillRaw)
	for _, token := range []string{"spec archive", "vrn agent spec archive", "promote"} {
		if !strings.Contains(skillText, token) {
			t.Errorf("expected %q to be documented in skills/vernier/SKILL.md", token)
		}
	}

	refRaw, err := skills.ReadFile("vernier/references/openspec-and-adr.md")
	if err != nil {
		t.Fatalf("read references/openspec-and-adr.md: %v", err)
	}
	refText := string(refRaw)
	for _, token := range []string{"spec archive", "--dry-run", "vrn agent spec archive", "openspec/changes/archive/", "sqlc", "TestNoInlineSQLInDeskGoFiles"} {
		if !strings.Contains(refText, token) {
			t.Errorf("expected %q to be documented in skills/vernier/references/openspec-and-adr.md", token)
		}
	}
}
