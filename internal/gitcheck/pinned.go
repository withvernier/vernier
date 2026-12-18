package gitcheck

import (
	"context"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

// CheckPinnedFiles compares every pinned file and rejects additional Markdown under markdownRoot.
func (r Repository) CheckPinnedFiles(ctx context.Context, sha, markdownRoot string, files map[string]string) error {
	if !shaPattern.MatchString(sha) || !validPath(markdownRoot) || len(files) == 0 {
		return fmt.Errorf("проверьте коммит и каталог требований")
	}
	listing, err := r.git(ctx, "--literal-pathspecs", "ls-tree", "-rz", "--full-tree", "--name-only", sha, "--", markdownRoot+"/")
	if err != nil {
		return fmt.Errorf("не удалось проверить состав требований в коммите")
	}
	for name := range strings.SplitSeq(listing, "\x00") {
		if _, pinned := files[name]; !pinned && strings.EqualFold(path.Ext(name), ".md") {
			return fmt.Errorf("файл %q отсутствует в утверждённом плане", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err := r.checkPinnedFile(ctx, sha, name, files[name]); err != nil {
			return err
		}
	}
	return nil
}

// Read the literal tree entry and raw blob of a verified commit.
func (r Repository) checkPinnedFile(ctx context.Context, sha, path, body string) error {
	if !shaPattern.MatchString(sha) || !validPath(path) {
		return fmt.Errorf("некорректный коммит или путь %q", path)
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	entry, err := r.git(ctx, "--literal-pathspecs", "ls-tree", "-lz", "--full-tree", sha, "--", path)
	meta, name, ok := strings.Cut(entry, "\t")
	fields := strings.Fields(meta)
	if err != nil || !ok || name != path+"\x00" || len(fields) != 4 ||
		(fields[0] != "100644" && fields[0] != "100755") || fields[1] != "blob" || !shaPattern.MatchString(fields[2]) {
		return fmt.Errorf("в коммите нет обычного файла %q", path)
	}
	// Refuse a different size before allocating memory for an untrusted blob.
	if fields[3] == strconv.Itoa(len(body)) {
		raw, err := r.gitCommand(ctx, "cat-file", "blob", fields[2]).Output()
		if err != nil {
			return fmt.Errorf("не удалось прочитать файл %q из коммита", path)
		}
		if string(raw) == body {
			return nil
		}
	}
	return fmt.Errorf("файл %q в коммите отличается от утверждённого", path)
}
