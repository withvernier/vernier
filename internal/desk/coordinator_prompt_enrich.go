package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/openspec"
)

type promptPartContext struct {
	deskRev        int64
	criterion      string
	returnReason   string
	requiredChecks []string
	diffComments   []coordinator.DiffCommentContext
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

func (s *DeskCoordinatorSupervisor) buildEnrichedPromptInput(
	ctx context.Context, q *dbgen.Queries, d CoordinatorDispatch,
	taskID string, workRunID int64, holder, wtPath, branch, baseRef string,
) coordinator.PromptInput {
	partCtx := s.loadPromptPartContext(ctx, q, taskID, d.PartKey)
	return coordinator.PromptInput{
		TaskKey:        d.TaskKey,
		TaskTitle:      d.TaskTitle,
		PartKey:        d.PartKey,
		PlanVersion:    d.PlanVersion,
		WorkRunID:      workRunID,
		DeskRev:        partCtx.deskRev,
		Holder:         holder,
		Branch:         branch,
		BaseRef:        baseRef,
		WorktreePath:   wtPath,
		Criterion:      partCtx.criterion,
		ReturnReason:   partCtx.returnReason,
		DiffComments:   partCtx.diffComments,
		AllowedPaths:   d.Paths,
		FileBudgets:    collectPromptFileBudgets(wtPath, d.Paths),
		Components:     collectPromptComponentBoundaries(wtPath, d.Paths),
		GoPackages:     collectPromptGoPackages(wtPath, d.Paths),
		RequiredChecks: partCtx.requiredChecks,
	}
}

func (s *DeskCoordinatorSupervisor) loadPromptPartContext(
	ctx context.Context, q *dbgen.Queries, taskID, partKey string,
) promptPartContext {
	var out promptPartContext
	if s != nil && s.app != nil && s.app.db != nil {
		var rawState json.RawMessage
		if err := s.app.db.QueryRow(ctx, stateQuery).Scan(&rawState); err == nil {
			out = extractPromptPartContext(rawState, taskID, partKey)
		}
	}
	if q != nil {
		if out.deskRev <= 0 {
			if rev, err := q.GetDeskRev(ctx); err == nil && rev > 0 {
				out.deskRev = rev
			}
		}
		if len(out.requiredChecks) == 0 && strings.TrimSpace(taskID) != "" && strings.TrimSpace(partKey) != "" {
			if row, err := q.WorkGetApprovedPartForSubmit(ctx, dbgen.WorkGetApprovedPartForSubmitParams{
				TaskID: taskID, Part: partKey,
			}); err == nil {
				out.requiredChecks = row.RequiredChecks
			}
		}
	}
	return out
}

func extractPromptPartContext(rawState json.RawMessage, taskID, partKey string) promptPartContext {
	var snap promptStateSnapshot
	if err := json.Unmarshal(rawState, &snap); err != nil {
		return promptPartContext{}
	}
	out := promptPartContext{deskRev: snap.Rev}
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
			out.criterion = strings.TrimSpace(part.Text)
			out.returnReason = strings.TrimSpace(part.Reason)
			out.requiredChecks = part.RequiredChecks
			if len(part.DiffComments) > 0 {
				out.diffComments = make([]coordinator.DiffCommentContext, 0, len(part.DiffComments))
				for _, dc := range part.DiffComments {
					out.diffComments = append(out.diffComments, coordinator.DiffCommentContext{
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

func collectPromptFileBudgets(wtPath string, allowedPaths []string) []coordinator.FileLineBudget {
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

func collectPromptComponentBoundaries(wtPath string, allowedPaths []string) []coordinator.ComponentBoundary {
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

func collectPromptGoPackages(wtPath string, allowedPaths []string) []string {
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
