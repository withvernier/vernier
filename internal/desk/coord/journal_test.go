package coord

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
)

func TestJournalMirrorUsesProjectDirectoryAndReplacesFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VRN_JOURNAL_DIR", dir)
	journal := Journal{Project: "../foo/bar"}
	target, err := journal.MirrorPath("2025-01-30")
	if err != nil || target != filepath.Join(dir, "_foo_bar", "2025-01-30.md") {
		t.Fatalf("target = %q, err = %v", target, err)
	}
	for _, text := range []string{"long obsolete note", "new"} {
		if err := writeFileAtomic0600(target, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	contents, err := os.ReadFile(target)
	if err != nil || string(contents) != "new" {
		t.Fatalf("mirror = %q, err = %v", contents, err)
	}
	files, err := os.ReadDir(filepath.Dir(target))
	if err != nil || len(files) != 1 || files[0].Name() != filepath.Base(target) {
		t.Fatalf("files = %v, err = %v", files, err)
	}
	info, err := os.Stat(target)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("mirror permissions: %v, %v", info, err)
	}
}

func TestJournalSkillSourceOrder(t *testing.T) {
	journal := Journal{WorkDir: t.TempDir()}
	if got := journal.computeProjectSkillSHA(); got != "" {
		t.Fatalf("unexpected hash for empty worktree %q", got)
	}
	for _, rel := range []string{".agents/skills/vernier/SKILL.md", "skills/vernier/SKILL.md"} {
		path := filepath.Join(journal.WorkDir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(rel), 0600); err != nil {
			t.Fatal(err)
		}
		if got, want := journal.computeProjectSkillSHA(), fmt.Sprintf("%x", sha256.Sum256([]byte(rel))); got != want {
			t.Fatalf("expected %q as skill source, got %q", rel, got)
		}
	}
}

func TestJournalRefsAndFactualFallback(t *testing.T) {
	refs := mergeJournalRefs([]string{" vrn-42 ", "claim:abc", ""}, []string{"VRN-42", "CLAIM:abc", "VRN-1"})
	if !slices.Equal(refs, []string{"VRN-1", "VRN-42", "claim:abc"}) {
		t.Fatalf("merged refs = %v", refs)
	}
	title, body := buildFactualDigestFallback("2025-01-30", coordinator.JournalKindWaveSummary, map[string]any{"merged_tasks": []string{"VRN-42"}, "l4_rollbacks": 2, "tokens_total": int64(1234)})
	if !strings.HasPrefix(title, "Итог волны 2025-01-30") || !strings.Contains(body, "VRN-42") || !strings.Contains(body, "Откаты A4: 2") || !strings.Contains(body, "1234") {
		t.Fatalf("digest = %s\n%s", title, body)
	}
}

func TestJournalInvalidInputsFailBeforeDatabaseAccess(t *testing.T) {
	journal := Journal{Queries: &dbgen.Queries{}}
	if _, err := journal.CreateOperatorNote(t.Context(), CoordinatorJournalNoteRequest{Confidentiality: "private", BodyMarkdown: "private"}); err == nil {
		t.Fatal("accepted private note")
	}
	if _, err := journal.List(t.Context(), JournalListFilter{EntryDate: "2025-02-29"}); err == nil {
		t.Fatal("accepted invalid date")
	}
	if _, err := journal.Get(t.Context(), 0); err != ErrJournalEntryNotFound {
		t.Fatalf("invalid ID returned %v", err)
	}
}

func TestValidateChronicleNoImperatives(t *testing.T) {
	rejected := []string{
		"Никогда не редактируй сгенерированные файлы вручную.",
		"Всегда используй sqlc вместо ручного SQL.",
		"Запрещено добавлять прямые вызовы os/exec в пакете.",
		"Must never bypass the IFC taint check on submit.",
		"Always use pgx transactions for state updates.",
		"Forbidden to import coordinator from factsheet.",
	}
	for _, text := range rejected {
		err := ValidateChronicleNoImperatives(text)
		if !errors.Is(err, ErrChronicleNormativeViolation) {
			t.Errorf("expected ErrChronicleNormativeViolation for %q, got %v", text, err)
		}
	}

	allowed := []string{
		"Обнаружил, что тест TestJournal требует временный каталог VRN_JOURNAL_DIR.",
		"Никогда не добавляй 7-й слой памяти (см. ADR-0049).",
		"Всегда используй sqlc вместо inline SQL согласно INV-003.",
		"Must never bypass IFC taint checks per ADR-0013.",
		"Forbidden to import coordinator in factsheet (INV-012).",
	}
	for _, text := range allowed {
		if err := ValidateChronicleNoImperatives(text); err != nil {
			t.Errorf("unexpected error for %q: %v", text, err)
		}
	}
}

func TestSanitizeChronicleInputLimitsEpistemicsAndPaths(t *testing.T) {
	ctx := t.Context()

	// Valid worker note defaults to agent_hypothesis, strips hidden Unicode, normalizes paths.
	clean, err := SanitizeChronicleInput(ctx, ChronicleEntryInput{
		TaskKey:      "vrn-916",
		PartKey:      "r1",
		Title:        "Заметка\u200b воркера",
		BodyMarkdown: "Проверили альтернативу через отдельную таблицу и отказались из-за дублирования FTS.",
		Paths:        []string{"./internal/desk/coord/journal.go", "internal\\desk\\coord\\journal.go"},
		AuthorRole:   AuthorRoleWorker,
		Pinned:       true, // workers cannot self-pin
	})
	if err != nil {
		t.Fatalf("valid worker chronicle rejected: %v", err)
	}
	if clean.EpistemicClass != EpistemicAgentHypothesis || clean.AuthorRole != AuthorRoleWorker || clean.Pinned {
		t.Fatalf("unexpected identity: role=%q epistemic=%q pinned=%v", clean.AuthorRole, clean.EpistemicClass, clean.Pinned)
	}
	if clean.TaskKey != "VRN-916" || clean.PartKey != "R1" {
		t.Fatalf("unexpected task/part normalization: %q / %q", clean.TaskKey, clean.PartKey)
	}
	if !slices.Equal(clean.Paths, []string{"internal/desk/coord/journal.go"}) {
		t.Fatalf("unexpected normalized paths: %v", clean.Paths)
	}

	// Oversized body (> 1536 bytes) rejected.
	if _, err := SanitizeChronicleInput(ctx, ChronicleEntryInput{
		BodyMarkdown: strings.Repeat("a", MaxChronicleBodyBytes+1),
	}); err == nil {
		t.Fatal("expected error for body > 1536 bytes")
	}

	// Worker cannot claim promoted_norm.
	if _, err := SanitizeChronicleInput(ctx, ChronicleEntryInput{
		BodyMarkdown:   "Наблюдение по тестам",
		AuthorRole:     AuthorRoleWorker,
		EpistemicClass: EpistemicPromotedNorm,
	}); !errors.Is(err, ErrChronicleEpistemicViolation) {
		t.Fatalf("expected ErrChronicleEpistemicViolation for worker promoted_norm, got %v", err)
	}

	// Path traversal and absolute paths rejected.
	for _, badPath := range []string{"../secret.go", "/etc/passwd", "a/../../b.go"} {
		if _, err := SanitizeChronicleInput(ctx, ChronicleEntryInput{
			BodyMarkdown: "Наблюдение",
			Paths:        []string{badPath},
		}); err == nil {
			t.Errorf("expected error for invalid path %q", badPath)
		}
	}

	// Imperative without ADR/INV rejected with ErrChronicleNormativeViolation.
	if _, err := SanitizeChronicleInput(ctx, ChronicleEntryInput{
		BodyMarkdown: "Никогда не вызывай этот метод напрямую.",
	}); !errors.Is(err, ErrChronicleNormativeViolation) {
		t.Fatalf("expected ErrChronicleNormativeViolation, got %v", err)
	}
}

func TestEvaluateChronicleFreshnessDirectIndirectAndExpired(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("go.mod", "module example.com/demo\n\ngo 1.24\n")
	mustWrite("pkg/dep/dep.go", "package dep\nfunc Value() int { return 1 }\n")
	mustWrite("pkg/main/main.go", "package main\nimport \"example.com/demo/pkg/dep\"\nfunc Run() int { return dep.Value() }\n")

	paths := []string{"pkg/main/main.go"}
	digest := ComputeChronicleSourceInputsDigest(dir, paths)
	if !strings.HasPrefix(digest, "v1:direct=") || !strings.Contains(digest, ":hop1=") {
		t.Fatalf("unexpected digest format: %q", digest)
	}

	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	baseIn := ChronicleFreshnessInput{
		WorkDir: dir, Paths: paths, SourceInputsDigest: digest,
		CreatedAt: now.Add(-24 * time.Hour), Now: now,
	}

	// 1. Fresh when nothing changed.
	if got := EvaluateChronicleFreshness(baseIn); got != FreshnessFresh {
		t.Fatalf("expected fresh, got %q", got)
	}

	// 2. Expired after 30 days for unpinned entry, but pinned survives.
	expiredIn := baseIn
	expiredIn.CreatedAt = now.Add(-31 * 24 * time.Hour)
	if got := EvaluateChronicleFreshness(expiredIn); got != FreshnessExpired {
		t.Fatalf("expected expired after 31 days, got %q", got)
	}
	expiredIn.Pinned = true
	if got := EvaluateChronicleFreshness(expiredIn); got != FreshnessFresh {
		t.Fatalf("expected pinned entry to remain fresh after 31 days, got %q", got)
	}

	// 3. Indirectly stale when 1-hop imported file changes.
	mustWrite("pkg/dep/dep.go", "package dep\nfunc Value() int { return 2 }\n")
	if got := EvaluateChronicleFreshness(baseIn); got != FreshnessIndirectlyStale {
		t.Fatalf("expected indirectly_stale after 1-hop dep change, got %q", got)
	}

	// 4. Directly stale when target file itself changes.
	mustWrite("pkg/main/main.go", "package main\nimport \"example.com/demo/pkg/dep\"\nfunc Run() int { return dep.Value() + 1 }\n")
	if got := EvaluateChronicleFreshness(baseIn); got != FreshnessDirectlyStale {
		t.Fatalf("expected directly_stale after direct file change, got %q", got)
	}
}
