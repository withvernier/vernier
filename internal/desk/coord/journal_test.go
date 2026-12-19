package coord

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
