package coord

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/renameio/v2"
	"vernier/internal/desk/dbgen"
)

func writeFileAtomic0600(targetPath string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o700); err != nil {
		return fmt.Errorf("создание каталога дневника: %w", err)
	}
	if err := renameio.WriteFile(targetPath, data, 0o600); err != nil {
		return fmt.Errorf("атомарная запись зеркала дневника: %w", err)
	}
	return nil
}

func renderJournalDayMarkdown(project, entryDate string, rows []dbgen.CoordinatorJournalListByDateRow) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Дневник Координатора — %s (%s)\n\n", entryDate, project)
	fmt.Fprintf(&b, "_Зеркало PG17 (`confidentiality: public`, derived-only)._\n\n")
	for _, r := range rows {
		pinTag := ""
		if r.Pinned {
			pinTag = " [PINNED]"
		}
		fmt.Fprintf(&b, "## [%s] %s: %s%s\n\n", r.CreatedAt.UTC().Format("15:04"), r.Kind, r.Title, pinTag)
		meta := []string{fmt.Sprintf("id=%d", r.ID), "confidentiality=" + r.Confidentiality}
		if r.TurnID != nil {
			meta = append(meta, fmt.Sprintf("turn_id=%d", *r.TurnID))
		}
		if r.SkillSha != "" {
			meta = append(meta, "skill="+r.SkillSha[:min(12, len(r.SkillSha))])
		}
		if refs := decodeJournalRefs(r.RefsJson); len(refs) > 0 {
			meta = append(meta, "refs="+strings.Join(refs, ", "))
		}
		fmt.Fprintf(&b, "- %s\n\n%s\n\n", strings.Join(meta, " · "), strings.TrimSpace(r.BodyMarkdown))
	}
	return b.String()
}

func SafeJournalProjectSlug(project string) string {
	trimmed := strings.TrimSpace(project)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return "default"
	}
	var b strings.Builder
	for _, r := range trimmed {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	slug := strings.Trim(b.String(), ".")
	if slug == "" {
		return "default"
	}
	return slug
}

func (e Journal) computeProjectSkillSHA() string {
	dir := e.WorkDir
	if strings.TrimSpace(dir) == "" {
		return ""
	}
	for _, rel := range []string{filepath.Join("skills", "vernier", "SKILL.md"), filepath.Join(".agents", "skills", "vernier", "SKILL.md")} {
		data, err := os.ReadFile(filepath.Join(dir, rel))
		if err == nil && len(data) > 0 {
			sum := sha256.Sum256(data)
			return hex.EncodeToString(sum[:])
		}
	}
	return ""
}

// JournalMirrorConfig controls where derived Markdown journal mirrors are written.
type JournalMirrorConfig struct {
	Dir string
}

// ResolveJournalMirrorConfig resolves the journal mirror directory from an environment lookup.
func ResolveJournalMirrorConfig(lookup func(string) (string, bool)) JournalMirrorConfig {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	dir, _ := lookup("VRN_JOURNAL_DIR")
	return JournalMirrorConfig{Dir: strings.TrimSpace(dir)}
}

func (e Journal) MirrorPathWithConfig(entryDate string, cfg JournalMirrorConfig) (string, error) {
	base := strings.TrimSpace(cfg.Dir)
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return "", errors.New("не удалось определить домашний каталог для зеркала дневника")
		}
		base = filepath.Join(home, ".vernier", "journal")
	}
	return filepath.Join(base, SafeJournalProjectSlug(e.Project), entryDate+".md"), nil
}

func (e Journal) MirrorPath(entryDate string) (string, error) {
	return e.MirrorPathWithConfig(entryDate, ResolveJournalMirrorConfig(nil))
}

func (e Journal) syncJournalDateMirror(ctx context.Context, entryDate string) error {
	targetPath, err := e.MirrorPath(entryDate)
	if err != nil {
		return err
	}
	rows, err := e.Queries.CoordinatorJournalListByDate(ctx, entryDate)
	if err != nil {
		return err
	}
	return writeFileAtomic0600(targetPath, []byte(renderJournalDayMarkdown(e.Project, entryDate, rows)))
}
