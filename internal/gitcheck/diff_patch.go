package gitcheck

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/bluekeyes/go-gitdiff/gitdiff"
)

const (
	defaultMaxDiffTotalBytes = 512 << 10 // 512 KiB
	defaultMaxDiffFileBytes  = 96 << 10  // 96 KiB
	defaultMaxBuiltFileBytes = 4 << 10   // 4 KiB for minified bundles
)

var shortOrFullSHAPattern = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)

// PatchFile represents one file inside a unified Git diff response.
type PatchFile struct {
	Path      string `json:"path"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Binary    bool   `json:"binary,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Patch     string `json:"patch"`
}

// DiffPatch holds parsed unified diff hunks for a commit or commit range.
type DiffPatch struct {
	Base      string      `json:"base,omitempty"`
	Head      string      `json:"head"`
	Files     []PatchFile `json:"files"`
	Truncated bool        `json:"truncated,omitempty"`
}

// DiffPatch returns a bounded unified diff for base..head (supporting both commit and tree
// objects), or the single-commit diff of head when base is empty.
func (r Repository) DiffPatch(ctx context.Context, base, head string, maxTotalBytes, maxFileBytes int) (DiffPatch, error) {
	head = strings.TrimSpace(head)
	base = strings.TrimSpace(base)
	if !shortOrFullSHAPattern.MatchString(head) {
		return DiffPatch{}, errors.New("некорректный SHA объекта head")
	}
	if base != "" && !shortOrFullSHAPattern.MatchString(base) {
		return DiffPatch{}, errors.New("некорректный SHA объекта base")
	}
	if maxTotalBytes <= 0 {
		maxTotalBytes = defaultMaxDiffTotalBytes
	}
	if maxFileBytes <= 0 {
		maxFileBytes = defaultMaxDiffFileBytes
	}

	resolvedHead, headIsCommit, err := r.resolveDiffObject(ctx, head)
	if err != nil {
		return DiffPatch{}, errors.New("объект head не найден в репозитории")
	}
	resolvedBase := ""
	if base != "" {
		rb, _, err := r.resolveDiffObject(ctx, base)
		if err != nil {
			return DiffPatch{}, errors.New("базовый объект не найден в репозитории")
		}
		resolvedBase = rb
		if resolvedBase == resolvedHead {
			return DiffPatch{
				Base:      resolvedBase,
				Head:      resolvedHead,
				Files:     []PatchFile{},
				Truncated: false,
			}, nil
		}
	} else if !headIsCommit {
		return DiffPatch{}, errors.New("для сравнения дерева требуется указать базовый объект base")
	}

	var args []string
	if resolvedBase != "" {
		args = []string{
			"-c", "core.fsmonitor=false",
			"diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames",
			"--unified=3", resolvedBase, resolvedHead, "--",
		}
	} else {
		args = []string{
			"-c", "core.fsmonitor=false",
			"show", "--format=", "--patch", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames",
			"--unified=3", resolvedHead, "--",
		}
	}
	raw, err := r.gitRaw(ctx, args...)
	if err != nil {
		return DiffPatch{}, errors.New("не удалось прочитать diff в Git")
	}

	files, totalTruncated, err := parseUnifiedDiff(string(raw), maxTotalBytes, maxFileBytes)
	if err != nil {
		return DiffPatch{}, errors.New("не удалось прочитать diff в Git")
	}
	return DiffPatch{
		Base:      resolvedBase,
		Head:      resolvedHead,
		Files:     files,
		Truncated: totalTruncated,
	}, nil
}

func parseUnifiedDiff(raw string, maxTotalBytes, maxFileBytes int) ([]PatchFile, bool, error) {
	if strings.TrimSpace(raw) == "" {
		return []PatchFile{}, false, nil
	}
	parsed, _, err := gitdiff.Parse(strings.NewReader(raw))
	if err != nil {
		return nil, false, err
	}
	files := make([]PatchFile, 0, len(parsed))
	totalBytes := 0
	totalTruncated := false
	for _, file := range parsed {
		pf := patchFileFromGit(file)
		limit := maxFileBytes
		if isBuiltBundlePath(pf.Path) && limit > defaultMaxBuiltFileBytes {
			limit = defaultMaxBuiltFileBytes
		}
		modeChanged := hasModeChange(file)
		if pf.Binary && !modeChanged {
			files = append(files, pf)
			continue
		}
		var buf strings.Builder
		curBytes := 0
		appendLine := func(text string) bool {
			if pf.Truncated || totalTruncated {
				pf.Truncated = true
				return false
			}
			need := len(text) + 1
			if curBytes+need > limit {
				pf.Truncated = true
				return false
			}
			if totalBytes+need > maxTotalBytes {
				pf.Truncated = true
				totalTruncated = true
				return false
			}
			buf.WriteString(text)
			buf.WriteByte('\n')
			curBytes += need
			totalBytes += need
			return true
		}
		if modeChanged {
			if appendLine(fmt.Sprintf("old mode %o", file.OldMode)) {
				appendLine(fmt.Sprintf("new mode %o", file.NewMode))
			}
		}
		if !pf.Binary {
			for _, frag := range file.TextFragments {
				if !appendLine(frag.Header()) {
					break
				}
				for _, line := range frag.Lines {
					if !appendLine(formatDiffLine(line)) {
						break
					}
					if line.NoEOL() {
						if !appendLine(`\ No newline at end of file`) {
							break
						}
					}
				}
			}
		}
		pf.Patch = strings.TrimRight(buf.String(), "\n")
		files = append(files, pf)
	}
	return files, totalTruncated, nil
}

func patchFileFromGit(file *gitdiff.File) PatchFile {
	path := file.NewName
	if path == "" || path == "/dev/null" {
		path = file.OldName
	}
	status := "modified"
	switch {
	case file.IsNew:
		status = "added"
	case file.IsDelete:
		status = "deleted"
	case file.IsRename:
		status = "renamed"
	}
	var additions, deletions int
	for _, frag := range file.TextFragments {
		additions += int(frag.LinesAdded)
		deletions += int(frag.LinesDeleted)
	}
	return PatchFile{
		Path:      path,
		Status:    status,
		Additions: additions,
		Deletions: deletions,
		Binary:    file.IsBinary,
	}
}

func hasModeChange(file *gitdiff.File) bool {
	return !file.IsNew && !file.IsDelete && file.OldMode != 0 && file.NewMode != 0 && file.OldMode != file.NewMode
}

func formatDiffLine(line gitdiff.Line) string {
	body := strings.TrimRight(line.Line, "\n")
	switch line.Op {
	case gitdiff.OpAdd:
		return "+" + body
	case gitdiff.OpDelete:
		return "-" + body
	default:
		return " " + body
	}
}

func isBuiltBundlePath(path string) bool {
	return path == "internal/desk/ui/app.js" ||
		path == "internal/desk/ui/style.css" ||
		strings.HasPrefix(path, "internal/desk/ui/assets/")
}
