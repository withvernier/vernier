package skills

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestListSkillFilesAndReadFile(t *testing.T) {
	files, err := ListSkillFiles()
	if err != nil {
		t.Fatalf("ListSkillFiles failed: %v", err)
	}
	if !slices.IsSorted(files) {
		t.Fatalf("ListSkillFiles must return sorted paths, got %v", files)
	}
	want := []string{
		"SKILL.md",
		"agents/openai.yaml",
		"recipes/adversarial-self-review.md",
		"recipes/error-recovery.md",
		"recipes/evaluate-and-submit.md",
		"recipes/plan-l2.md",
		"recipes/discovery.md",
		"references/coordinator-chief.md",
		"references/git-and-worktrees.md",
		"references/inbox-and-watch.md",
		"references/openspec-and-adr.md",
		"references/ui-and-docs-verification.md",
		"references/verification-and-security.md",
	}
	for _, w := range want {
		if !slices.Contains(files, w) {
			t.Fatalf("ListSkillFiles missing %q (got %v)", w, files)
		}
	}
	skillRaw, err := ReadFile(SkillPath)
	if err != nil || len(skillRaw) == 0 {
		t.Fatalf("ReadFile(SkillPath) failed: err=%v len=%d", err, len(skillRaw))
	}
	for _, indexed := range want[2:] {
		if !strings.Contains(string(skillRaw), indexed) {
			t.Fatalf("SKILL.md must index %q", indexed)
		}
		if raw, err := ReadFile("vernier/" + indexed); err != nil || len(strings.TrimSpace(string(raw))) == 0 {
			t.Fatalf("ReadFile(vernier/%s) failed: err=%v len=%d", indexed, err, len(raw))
		}
	}
	if raw, err := ReadFile(OpenAIYAMLPath); err != nil || len(raw) == 0 {
		t.Fatalf("ReadFile(OpenAIYAMLPath) failed: err=%v len=%d", err, len(raw))
	}
}

func TestSkillMarkdownSizeBudget(t *testing.T) {
	const (
		maxSkillBytes  = 6500
		maxRecipeBytes = 3000
	)
	skillRaw, err := ReadFile(SkillPath)
	if err != nil {
		t.Fatalf("ReadFile(SkillPath) failed: %v", err)
	}
	if len(skillRaw) == 0 {
		t.Fatalf("SKILL.md must not be empty")
	}
	if len(skillRaw) > maxSkillBytes {
		t.Fatalf("SKILL.md size %d bytes exceeds budget of %d bytes", len(skillRaw), maxSkillBytes)
	}
	skillText := string(skillRaw)
	requiredInvariants := []string{
		"operator.token",
		"PreToolUse",
		"ErrTaintBlocked",
		"check-write",
		"wait -request",
		"watch -consumer",
	}
	for _, token := range requiredInvariants {
		if !strings.Contains(skillText, token) {
			t.Errorf("SKILL.md missing required invariant token %q", token)
		}
	}
	forbiddenHardcodes := []string{
		"go test -race",
		"TestNoInlineSQLInDeskGoFiles",
	}
	for _, token := range forbiddenHardcodes {
		if strings.Contains(skillText, token) {
			t.Errorf("SKILL.md must remain language-agnostic and not hardcode %q", token)
		}
	}

	files, err := ListSkillFiles()
	if err != nil {
		t.Fatalf("ListSkillFiles failed: %v", err)
	}
	recipeCount := 0
	for _, rel := range files {
		if !strings.HasPrefix(rel, "recipes/") || !strings.HasSuffix(rel, ".md") {
			continue
		}
		recipeCount++
		raw, rerr := ReadFile("vernier/" + rel)
		if rerr != nil {
			t.Fatalf("ReadFile(vernier/%s) failed: %v", rel, rerr)
		}
		if len(strings.TrimSpace(string(raw))) == 0 {
			t.Errorf("%s must not be empty", rel)
		}
		if len(raw) > maxRecipeBytes {
			t.Errorf("%s size %d bytes exceeds budget of %d bytes", rel, len(raw), maxRecipeBytes)
		}
	}
	if recipeCount != 5 {
		t.Fatalf("expected 5 recipes/*.md files, got %d", recipeCount)
	}

	verRaw, err := ReadFile("vernier/references/verification-and-security.md")
	if err != nil {
		t.Fatalf("ReadFile(verification-and-security.md) failed: %v", err)
	}
	verText := string(verRaw)
	for _, token := range []string{"outcome_recorded", ".scenario_evidence"} {
		if !strings.Contains(verText, token) {
			t.Errorf("references/verification-and-security.md missing required token %q", token)
		}
	}
	if strings.Contains(verText, `"PASS (evaluate evidence_sha256:`) {
		t.Errorf("references/verification-and-security.md must not retain outdated manual report template")
	}
}

func TestSkillSHA256Deterministic(t *testing.T) {
	first, err := SkillSHA256()
	if err != nil {
		t.Fatalf("SkillSHA256() error: %v", err)
	}
	if len(first) != 64 {
		t.Fatalf("expected 64-char hex digest, got len=%d %q", len(first), first)
	}
	for _, ch := range first {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
			t.Fatalf("digest contains non-hex char %q: %s", ch, first)
		}
	}
	second, err := SkillSHA256()
	if err != nil || second != first {
		t.Fatalf("SkillSHA256() not deterministic: %q vs %q (err=%v)", first, second, err)
	}

	treeA := fstest.MapFS{
		"vernier/SKILL.md":      {Data: []byte("body-1")},
		"vernier/recipes/a.md":  {Data: []byte("recipe-a")},
		"vernier/.hidden":       {Data: []byte("ignored")},
		"vernier/.dir/skip.md":  {Data: []byte("ignored-dir")},
	}
	treeASame := fstest.MapFS{
		"vernier/recipes/a.md": {Data: []byte("recipe-a")},
		"vernier/SKILL.md":     {Data: []byte("body-1")},
	}
	treeB := fstest.MapFS{
		"vernier/SKILL.md":     {Data: []byte("body-2")},
		"vernier/recipes/a.md": {Data: []byte("recipe-a")},
	}
	treeC := fstest.MapFS{
		"vernier/SKILL.md":     {Data: []byte("body-1")},
		"vernier/recipes/b.md": {Data: []byte("recipe-a")},
	}

	shaA, err := computeSkillTreeSHA256(treeA, "vernier")
	if err != nil {
		t.Fatalf("treeA: %v", err)
	}
	shaASame, err := computeSkillTreeSHA256(treeASame, "vernier")
	if err != nil {
		t.Fatalf("treeASame: %v", err)
	}
	if shaA != shaASame {
		t.Fatalf("hidden files or map order affected digest: %s != %s", shaA, shaASame)
	}
	shaB, err := computeSkillTreeSHA256(treeB, "vernier")
	if err != nil {
		t.Fatalf("treeB: %v", err)
	}
	if shaB == shaA {
		t.Fatalf("content change must change digest: %s", shaB)
	}
	shaC, err := computeSkillTreeSHA256(treeC, "vernier")
	if err != nil {
		t.Fatalf("treeC: %v", err)
	}
	if shaC == shaA {
		t.Fatalf("path rename must change digest: %s", shaC)
	}
}
