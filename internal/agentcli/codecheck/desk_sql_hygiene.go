package codecheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing/fstest"
	"time"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/openspec"
)

func checkDeskInlineSQLGit(ctx context.Context, dir, explicitBase string) (openspec.DeskInlineSQLReport, error) {
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	explicitBase = strings.TrimSpace(explicitBase)
	if explicitBase != "" && strings.Trim(explicitBase, "0") == "" && len(explicitBase) >= 40 {
		return openspec.DeskInlineSQLReport{}, fmt.Errorf("базовый коммит %q недоступен (нулевой SHA)", explicitBase)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return openspec.DeskInlineSQLReport{}, err
	}
	if physical, err := filepath.EvalSymlinks(absDir); err == nil {
		absDir = physical
	}

	headReport, err := openspec.CheckDeskInlineSQL(absDir)
	if err != nil {
		return openspec.DeskInlineSQLReport{}, err
	}
	if headReport.OK && explicitBase == "" {
		return headReport, nil
	}

	root, err := deskclient.GitResolveTopLevel(ctx, absDir)
	if err != nil {
		if explicitBase != "" {
			return openspec.DeskInlineSQLReport{}, fmt.Errorf("базовое сравнение desk inline SQL недоступно: %w", err)
		}
		return headReport, nil
	}
	ref, baseSHA, err := resolveRatchetBaseRef(ctx, root, explicitBase)
	if err != nil {
		if explicitBase != "" {
			return openspec.DeskInlineSQLReport{}, fmt.Errorf("базовый коммит %q недоступен: %w", explicitBase, err)
		}
		return headReport, nil
	}
	if baseSHA == "" {
		return headReport, nil
	}
	if headReport.OK {
		headReport.BaseRef = ref
		headReport.BaseSHA = baseSHA
		return headReport, nil
	}

	relSub := "."
	if rel, rerr := filepath.Rel(root, absDir); rerr == nil {
		rel = filepath.ToSlash(rel)
		if rel != "." && !strings.HasPrefix(rel, "..") {
			relSub = rel
		}
	}
	baseFS, err := gitTreeFSForDeskSQL(ctx, root, baseSHA, relSub)
	if err != nil {
		return openspec.DeskInlineSQLReport{}, fmt.Errorf("не удалось прочитать базовое дерево %s для проверки inline SQL: %w", baseSHA, err)
	}
	baseReport, err := openspec.CheckDeskInlineSQLFS(baseFS)
	if err != nil {
		return openspec.DeskInlineSQLReport{}, fmt.Errorf("проверка inline SQL базового коммита %s: %w", baseSHA, err)
	}
	report := openspec.CompareDeskInlineSQLReports(&baseReport, headReport)
	report.BaseRef = ref
	report.BaseSHA = baseSHA
	return report, nil
}

func gitTreeFSForDeskSQL(ctx context.Context, root, sha, relSub string) (fs.FS, error) {
	const maxFiles, maxBytes = 4096, 32 << 20
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	gitEnv := []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
	}
	runGit := func(stdin io.Reader, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(runCtx, "git", append([]string{"-C", root, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)...)
		cmd.Env, cmd.Stdin = gitEnv, stdin
		return cmd.Output()
	}

	prefix := ""
	deskSpec := "internal/desk"
	if relSub != "" && relSub != "." {
		prefix = relSub + "/"
		deskSpec = prefix + deskSpec
	}
	listRaw, err := runGit(nil, "--literal-pathspecs", "ls-tree", "-rlz", "--full-tree", sha, "--", deskSpec)
	if err != nil {
		return nil, fmt.Errorf("git ls-tree %s: %w", sha, err)
	}
	type blobEntry struct {
		path, oid string
		size      int
	}
	entries, batchInput, total := []blobEntry(nil), strings.Builder{}, 0
	for line := range strings.SplitSeq(string(listRaw), "\x00") {
		meta, name, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		rel := name
		if prefix != "" {
			if !strings.HasPrefix(name, prefix) {
				continue
			}
			rel = strings.TrimPrefix(name, prefix)
		}
		if !openspec.IsDeskInlineSQLCheckedPath(rel) {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) != 4 || (fields[0] != "100644" && fields[0] != "100755") || fields[1] != "blob" {
			continue
		}
		sz, err := strconv.Atoi(fields[3])
		if err != nil || sz < 0 || sz > maxBytes-total || len(entries) >= maxFiles {
			return nil, errors.New("превышен лимит чтения дерева Git")
		}
		total += sz
		entries = append(entries, blobEntry{path: rel, oid: fields[2], size: sz})
		batchInput.WriteString(fields[2] + "\n")
	}
	mapFS := make(fstest.MapFS, len(entries))
	if len(entries) == 0 {
		return mapFS, nil
	}
	data, err := runGit(strings.NewReader(batchInput.String()), "cat-file", "--batch")
	if err != nil {
		return nil, fmt.Errorf("git cat-file --batch: %w", err)
	}
	for _, entry := range entries {
		header, rest, ok := bytes.Cut(data, []byte("\n"))
		if !ok || string(header) != entry.oid+" blob "+strconv.Itoa(entry.size) || len(rest) <= entry.size || rest[entry.size] != '\n' {
			return nil, errors.New("некорректный ответ git cat-file")
		}
		mapFS[entry.path] = &fstest.MapFile{Data: rest[:entry.size:entry.size], Mode: 0o644}
		data = rest[entry.size+1:]
	}
	return mapFS, nil
}

func formatDeskInlineSQLError(report openspec.DeskInlineSQLReport) error {
	if len(report.Violations) == 0 {
		return fmt.Errorf("нарушение SQL-гигиены internal/desk: обнаружен inline SQL")
	}
	first := report.Violations[0]
	return fmt.Errorf("нарушение SQL-гигиены internal/desk: обнаружен inline SQL (%d нарушений, первое: %s:%d)", len(report.Violations), first.File, first.Line)
}
