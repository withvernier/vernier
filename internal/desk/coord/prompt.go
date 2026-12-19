package coord

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"vernier/internal/coordinator"
	"vernier/internal/openspec"
)

type PromptPartContext struct {
	DeskRev        int64
	Criterion      string
	ReturnReason   string
	RequiredChecks []string
	DiffComments   []coordinator.DiffCommentContext
}

type promptStateSnapshot struct {
	Rev   int64             `json:"rev"`
	Tasks []promptStateTask `json:"tasks"`
}

type promptStateTask struct {
	ID    string            `json:"id"`
	Parts []promptStatePart `json:"parts"`
}

type promptStatePart struct {
	Key            string                   `json:"key"`
	Text           string                   `json:"text"`
	RequiredChecks []string                 `json:"required_checks"`
	Reason         string                   `json:"reason"`
	DiffComments   []promptStateDiffComment `json:"diff_comments"`
}

type promptStateDiffComment struct {
	FilePath   string `json:"file_path"`
	LineNumber int    `json:"line_number"`
	CommitSHA  string `json:"commit_sha"`
	Body       string `json:"body"`
	Author     string `json:"author"`
}

func ExtractPromptPartContext(rawState json.RawMessage, taskID, partKey string) PromptPartContext {
	var snap promptStateSnapshot
	if err := json.Unmarshal(rawState, &snap); err != nil {
		return PromptPartContext{}
	}
	out := PromptPartContext{DeskRev: snap.Rev}
	wantTask := strings.TrimSpace(taskID)
	wantPart := strings.TrimSpace(partKey)
	for _, task := range snap.Tasks {
		if task.ID != wantTask {
			continue
		}
		for _, part := range task.Parts {
			if !strings.EqualFold(strings.TrimSpace(part.Key), wantPart) {
				continue
			}
			out.Criterion = strings.TrimSpace(part.Text)
			out.ReturnReason = strings.TrimSpace(part.Reason)
			out.RequiredChecks = part.RequiredChecks
			if len(part.DiffComments) > 0 {
				out.DiffComments = make([]coordinator.DiffCommentContext, 0, len(part.DiffComments))
				for _, dc := range part.DiffComments {
					out.DiffComments = append(out.DiffComments, coordinator.DiffCommentContext{
						FilePath:   dc.FilePath,
						LineNumber: dc.LineNumber,
						CommitSHA:  dc.CommitSHA,
						Body:       dc.Body,
						Author:     dc.Author,
					})
				}
			}
			return out
		}
	}
	return out
}

func CollectPromptFileBudgets(wtPath string, allowedPaths []string) []coordinator.FileLineBudget {
	if strings.TrimSpace(wtPath) == "" || len(allowedPaths) == 0 {
		return nil
	}
	root, err := os.OpenRoot(wtPath)
	if err != nil {
		return nil
	}
	defer root.Close()

	budgets := make([]coordinator.FileLineBudget, 0, len(allowedPaths))
	for _, raw := range allowedPaths {
		rel := cleanPromptRelPath(raw)
		if rel == "" {
			continue
		}
		info, statErr := root.Stat(rel)
		if statErr != nil {
			if errors.Is(statErr, fs.ErrNotExist) {
				budgets = append(budgets, coordinator.FileLineBudget{
					Path:    rel,
					New:     true,
					MaxFile: openspec.DefaultMaxFileLines,
					MaxFunc: openspec.DefaultMaxFuncLines,
				})
			}
			continue
		}
		if info.IsDir() {
			continue
		}
		data, readErr := root.ReadFile(rel)
		if readErr != nil {
			continue
		}
		budgets = append(budgets, coordinator.FileLineBudget{
			Path:    rel,
			Lines:   countPromptFileLines(data),
			MaxFile: openspec.DefaultMaxFileLines,
			MaxFunc: openspec.DefaultMaxFuncLines,
		})
	}
	return budgets
}

func CollectPromptComponentBoundaries(wtPath string, allowedPaths []string) []coordinator.ComponentBoundary {
	if strings.TrimSpace(wtPath) == "" || len(allowedPaths) == 0 {
		return nil
	}
	arch, err := openspec.LoadArchitecture(wtPath)
	if err != nil {
		return nil
	}
	hints := openspec.ResolvePathHints(arch, allowedPaths)
	if len(hints) == 0 {
		return nil
	}
	outgoingByComp := make(map[string]map[string]struct{}, len(arch.Relations))
	for _, rel := range arch.Relations {
		from := strings.TrimSpace(rel.From)
		to := strings.TrimSpace(rel.To)
		if from == "" || to == "" {
			continue
		}
		set := outgoingByComp[from]
		if set == nil {
			set = make(map[string]struct{})
			outgoingByComp[from] = set
		}
		set[from+" -> "+to] = struct{}{}
	}
	out := make([]coordinator.ComponentBoundary, 0, len(hints))
	for _, hint := range hints {
		var outgoing []string
		for edge := range outgoingByComp[hint.Component] {
			outgoing = append(outgoing, edge)
		}
		slices.Sort(outgoing)
		out = append(out, coordinator.ComponentBoundary{
			ID:              hint.Component,
			Name:            hint.Name,
			Container:       hint.Container,
			MatchedPaths:    hint.Matched,
			AllowedOutgoing: outgoing,
		})
	}
	return out
}

func CollectPromptGoPackages(wtPath string, allowedPaths []string) []string {
	if len(allowedPaths) == 0 {
		return nil
	}
	seen := make(map[string]struct{})
	var pkgs []string
	addPkg := func(dir string) {
		pkg := "."
		if dir != "" && dir != "." && dir != "/" {
			pkg = "./" + strings.TrimPrefix(dir, "./")
		}
		if _, ok := seen[pkg]; ok {
			return
		}
		seen[pkg] = struct{}{}
		pkgs = append(pkgs, pkg)
	}
	for _, raw := range allowedPaths {
		rel := cleanPromptRelPath(raw)
		if rel == "" {
			continue
		}
		if strings.HasSuffix(rel, ".go") {
			addPkg(path.Dir(rel))
			continue
		}
		if strings.TrimSpace(wtPath) != "" && dirHasGoFiles(filepath.Join(wtPath, filepath.FromSlash(rel))) {
			addPkg(rel)
		}
	}
	slices.Sort(pkgs)
	return pkgs
}

func dirHasGoFiles(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".go") {
			return true
		}
	}
	return false
}

func cleanPromptRelPath(raw string) string {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if trimmed == "" {
		return ""
	}
	clean := path.Clean(strings.TrimPrefix(trimmed, "./"))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "../") {
		return ""
	}
	return clean
}

func countPromptFileLines(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	n := bytes.Count(data, []byte{'\n'})
	if data[len(data)-1] != '\n' {
		n++
	}
	return n
}
