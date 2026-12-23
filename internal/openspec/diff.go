package openspec

import (
	"fmt"
	"slices"
	"strings"

	udiff "github.com/aymanbagabas/go-udiff"
)

// DocumentDiff is a read-only comparison of one path across two plan snapshots.
type DocumentDiff struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Patch  string `json:"patch"`
}

func lineDiff(name, before, after string) (udiff.UnifiedDiff, error) {
	return udiff.ToUnifiedDiff("a/"+name, "b/"+name, before, udiff.Lines(before, after), udiff.DefaultContextLines)
}

type diffBundleEntry struct {
	body   string
	digest string
	slim   bool
}

func diffCollectBundleEntries(b Bundle) map[string]diffBundleEntry {
	entries := make(map[string]diffBundleEntry, len(b.Files))
	for _, f := range b.Files {
		if f.Body != "" {
			entries[f.Path] = diffBundleEntry{body: f.Body, digest: sha256Hex(f.Body)}
			continue
		}
		if digest := strings.ToLower(b.FileBodySHA256(f.Path)); digest != "" {
			entries[f.Path] = diffBundleEntry{digest: digest, slim: true}
			continue
		}
		entries[f.Path] = diffBundleEntry{digest: sha256Hex("")}
	}
	return entries
}

func diffSlimPatchNote(kind, beforeDigest, afterDigest string) string {
	switch kind {
	case "added":
		return fmt.Sprintf("файл добавлен (сокращённый снимок без текста; sha256 %s; сравнение строк недоступно)", afterDigest)
	case "deleted":
		return fmt.Sprintf("файл удалён (сокращённый снимок без текста; sha256 %s; сравнение строк недоступно)", beforeDigest)
	default:
		return fmt.Sprintf("содержимое изменилось (сокращённый снимок без текста; sha256 %s -> %s; сравнение строк недоступно)", beforeDigest, afterDigest)
	}
}

// CompareBundles only uses the files frozen in the two plans.
func CompareBundles(previous, current Bundle) ([]DocumentDiff, error) {
	old := diffCollectBundleEntries(previous)
	next := diffCollectBundleEntries(current)
	paths := make([]string, 0, len(old)+len(next))
	for p := range old {
		paths = append(paths, p)
	}
	for p := range next {
		if _, ok := old[p]; !ok {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	changes := make([]DocumentDiff, 0)
	for _, p := range paths {
		before, was := old[p]
		after, now := next[p]
		kind := "modified"
		switch {
		case !was:
			kind = "added"
		case !now:
			kind = "deleted"
		case !before.slim && !after.slim && before.body == after.body:
			continue
		case (before.slim || after.slim) && before.digest == after.digest:
			continue
		}
		if (was && before.slim) || (now && after.slim) {
			changes = append(changes, DocumentDiff{
				Path:   p,
				Status: kind,
				Patch:  diffSlimPatchNote(kind, before.digest, after.digest),
			})
			continue
		}
		diff, err := lineDiff(p, before.body, after.body)
		if err != nil {
			return nil, err
		}
		changes = append(changes, DocumentDiff{Path: p, Status: kind, Patch: diff.String()})
	}
	return changes, nil
}

func diffSummary(filePath, before, after string) []string {
	if before == after {
		return nil
	}
	before = strings.ReplaceAll(before, "\r\n", "\n")
	after = strings.ReplaceAll(after, "\r\n", "\n")
	diff, err := lineDiff(filePath, before, after)
	if err != nil {
		return []string{"Не удалось сравнить строки. Откройте обе версии."}
	}
	markdown := filePath == "" || strings.HasSuffix(strings.ToLower(filePath), ".md")
	oldHeads := trackHeadings(splitLines(before), markdown)
	newHeads := trackHeadings(splitLines(after), markdown)
	const maxHeadings, maxLines = 4, 8
	var headings, changes []string
	hidden := 0
	for _, h := range diff.Hunks {
		i, j := h.FromLine-1, h.ToLine-1
		for _, line := range h.Lines {
			var sign string
			var head string
			switch line.Kind {
			case udiff.Equal:
				i++
				j++
				continue
			case udiff.Delete:
				sign = "- "
				if i < len(oldHeads) {
					head = oldHeads[i]
				}
				i++
			case udiff.Insert:
				sign = "+ "
				if j < len(newHeads) {
					head = newHeads[j]
				}
				j++
			}
			content := strings.TrimSpace(line.Content)
			if content == "" {
				continue
			}
			if len(changes) >= maxLines {
				hidden++
				continue
			}
			if head != "" && head != content && len(headings) < maxHeadings {
				headings = appendUnique(headings, truncateRunes(head, 160))
			}
			changes = append(changes, sign+truncateRunes(content, 160))
		}
	}
	if hidden > 0 {
		changes = append(changes, fmt.Sprintf("Скрыто строк изменений: %d", hidden))
	}
	if len(changes) == 0 {
		return []string{"отличается форматирование или переводы строк"}
	}
	return append(headings, changes...)
}
