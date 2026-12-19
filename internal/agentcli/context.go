package agentcli

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"vernier/internal/agentcli/contextdelta"
	"vernier/internal/agentcli/workflow"
	"vernier/internal/openspec"
)

func (c client) taskContext(ctx context.Context, args []string) (object, error) {
	var key string
	if len(args) > 0 && strings.HasPrefix(args[0], "VRN-") {
		key, args = args[0], args[1:]
	}
	f := flags("context")
	since := f.String("since", "", "")
	search := f.String("search", "", "")
	partArg := f.String("part", "", "")
	tierArg := f.String("tier", openspec.TierAuto, "")
	withCursor := f.Bool("with-cursor", false, "")
	if f.Parse(args) != nil || f.NArg() != 0 {
		return nil, errors.New(usage)
	}
	tier, err := openspec.ParseTier(*tierArg)
	if err != nil {
		return nil, err
	}
	s, err := c.read(ctx)
	if err != nil {
		return nil, err
	}
	t, checkout, choices, err := c.contextTask(ctx, s, key)
	if err != nil {
		return nil, err
	}
	if choices != nil {
		if *search != "" {
			return object{"project": s.Project, "rev": s.Data.Rev, "mode": "search", "search": c.contextSearchResult(ctx, *search)}, nil
		}
		return object{"project": s.Project, "rev": s.Data.Rev, "next": "select_task", "choices": choices}, nil
	}

	step, err := c.projectNext(s, t, checkout)
	if err != nil {
		return nil, err
	}
	if checkout == nil && t.Repo != "" && s.Project != "" {
		step["checkout_warning"] = "Рабочая копия не подтверждена. Перед записью проверьте next и check-write."
		if step["next"] == "prepare_result" {
			step["next"] = "inspect"
		}
	}
	focus, otherParts, err := focusPart(t, step, *partArg)
	if err != nil {
		return nil, err
	}
	// Keep the action and its restrictions visible even for an empty delta.
	delete(step, "parts")
	delete(step, "checkout")
	pins := step["sources"]
	delete(step, "sources")
	show := c.show(s, t)
	compactL0 := tier == openspec.TierL0
	work := object{"children": show["children"], "parts": contextParts(t, focus, compactL0)}
	if diffComments := contextDiffComments(t, focus); len(diffComments) > 0 {
		work["diff_comments"] = diffComments
	}
	if parent := show["parent"]; parent != nil {
		work["parent"] = parent
	}
	if pins != nil {
		work["sources"] = pins
	}
	plan, files := c.contextPlan(t)
	work["plan"] = plan
	if len(t.Handoffs) > 0 {
		work["handoffs"] = t.Handoffs
	}
	if drift, driftWarning := c.contextDrift(s, t, checkout); drift != nil {
		work["drift"] = drift
		if driftWarning != "" {
			step["drift_warning"] = driftWarning
		}
	}
	letters := c.contextLetters(s, t)
	if compactL0 {
		letters = compactL0Letters(s, t, letters)
	} else {
		expandPrimaryTaskLetter(s, t, letters, false)
	}
	git, snap, gitLib, gitVersion, catalogWarning := contextGit(ctx, s, t, checkout, files)
	attachContextBranchMismatch(step, git, s, t)
	if warning := divergenceWarning(git); warning != "" {
		step["divergence_warning"] = warning
	}
	materials := c.contextMaterialsWithOptions(ctx, s, t, step, git, gitLib, gitVersion, catalogWarning, focus, otherParts, contextMaterialsOptions{
		tier: tier,
	})
	scope := c.scope(s, "context-v1/"+t.key()+"/"+t.ID)
	ContextChanges(step, scope, *since, s.Data.Rev, work, letters, git, snap, materials)
	if compactL0 && !*withCursor && *since == "" {
		delete(step, "cursor")
	}

	if *search != "" {
		step["search"] = c.contextSearchResult(ctx, *search)
	}
	return step, nil
}

// ContextChanges augments the CLI action with the sections updated since the supplied cursor.
func ContextChanges(out Object, scope, since string, rev int64, work Object, letters []Object, git Object, snap FileSnapshot, materials Object) {
	snapshot := contextdelta.Snapshot[Object]{
		Rev: rev, Work: work, Letters: letters, Git: git, Materials: materials,
		FileScope: snap.scope, Files: snap.files,
	}
	snapshot.Apply(out, scope, since)
}

func (c client) contextSearchResult(ctx context.Context, query string) object {
	resp, err := c.searchDiagnostics(ctx, query)
	if err != nil {
		return object{
			"available": false,
			"status":    "index_unavailable",
			"reason":    "Не удалось выполнить поиск: сервис поиска недоступен.",
			"hits":      []object{},
		}
	}
	return formatSearchObject(resp, 5, true)
}

const (
	primaryTaskLetterMaxRunes   = 4000
	primaryTaskLetterL0MaxRunes = 600
)

// Match both the physical worktree and its active branch. A title is never a binding.
func (c client) contextTask(ctx context.Context, s state, key string) (task, object, []object, error) {
	var checkout object
	if repo := s.Repos[s.Project]; s.Project != "" && repo.Path != "" {
		if cwd, err := os.Getwd(); err == nil {
			checkout, _ = workflow.InspectCheckout(ctx, repo.Path, cwd)
		}
	}
	activeBranch := effectiveActiveBranch(s)
	inProject := func(t task) bool {
		return t.Repo == "" || s.Project == "" || t.Repo == s.Project
	}
	if key != "" {
		t, err := s.lookup(key)
		if err != nil || !inProject(t) {
			return task{}, nil, nil, errors.New("задача не найдена в этом проекте")
		}
		return t, checkout, nil, nil
	}
	choices := []object{}
	var matches []task
	for _, t := range s.Data.Tasks {
		if !inProject(t) || t.State == "evidence_complete" {
			continue
		}
		if t.Repo == "" || activeBranch == "" || t.Branch == activeBranch {
			choices = append(choices, object{"task": t.key(), "title": t.Title, "url": c.link("task", t.Number)})
		}
		if checkout == nil || t.Repo == "" || t.State != "results_due" || t.Verdict != "approve" {
			continue
		}
		for _, run := range t.Runs {
			if run.Plan == t.Plan && run.Root == checkout["root"] && run.Branch != "" && run.Branch == checkout["branch"] {
				matches = append(matches, t)
				break
			}
		}
	}
	if len(matches) == 1 {
		return matches[0], checkout, nil, nil
	}
	return task{}, nil, choices, nil
}

func textDigest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func excerpt(text string, n int) string {
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	return string([]rune(text)[:n]) + "..."
}

func contextParts(t task, focus *part, focusOnly bool) []object {
	parts := make([]object, 0, len(t.Parts))
	for _, p := range t.Parts {
		if focusOnly && focus != nil && p.Key != focus.Key {
			continue
		}
		item := object{"key": p.Key, "state": p.State, "version": p.Version, "criterion": excerpt(p.Text, 360), "paths": p.Paths}
		if len(p.RequiredChecks) > 0 {
			item["required_checks"] = p.RequiredChecks
		}
		if p.Request > 0 {
			item["request"] = p.Request
		}
		if p.Reason != "" {
			item["reason"] = excerpt(p.Reason, 240)
		}
		if p.Critical != nil {
			item["critical"] = p.Critical
		}
		diffComments := p.DiffComments
		for _, r := range t.History {
			if r.Key == p.Key && r.ID == p.Request && t.current(r) {
				item["result_plan"] = r.Plan
				if r.Reason != "" {
					item["reason"] = excerpt(r.Reason, 240)
				}
				if len(diffComments) == 0 && len(r.DiffComments) > 0 {
					diffComments = r.DiffComments
				}
				break
			}
		}
		if len(diffComments) > 0 {
			item["diff_comments"] = formatContextDiffComments(diffComments)
		}
		parts = append(parts, item)
	}
	return parts
}

func formatContextDiffComments(comments []diffComment) []object {
	out := make([]object, 0, len(comments))
	for _, dc := range comments {
		entry := object{
			"id":          dc.ID,
			"file_path":   dc.FilePath,
			"line_number": dc.LineNumber,
			"body":        excerpt(dc.Body, 500),
		}
		if dc.LineKey != "" {
			entry["line_key"] = dc.LineKey
		}
		if dc.CommitSHA != "" {
			entry["commit_sha"] = dc.CommitSHA
		}
		if dc.Author != "" {
			entry["author"] = dc.Author
		}
		if dc.CreatedAt != "" {
			entry["created_at"] = dc.CreatedAt
		}
		out = append(out, entry)
	}
	return out
}

func contextDiffComments(t task, focus *part) []object {
	var out []object
	for _, p := range t.Parts {
		if focus != nil && p.Key != focus.Key {
			continue
		}
		comments := p.DiffComments
		if len(comments) == 0 && p.Request > 0 {
			for _, r := range t.History {
				if r.Key == p.Key && r.ID == p.Request && t.current(r) {
					comments = r.DiffComments
					break
				}
			}
		}
		for _, dc := range formatContextDiffComments(comments) {
			dc["part"] = p.Key
			if p.Request > 0 {
				dc["request"] = p.Request
			}
			out = append(out, dc)
		}
	}
	return out
}

func (c client) contextPlan(t task) (object, map[string]string) {
	files := map[string]string{}
	if t.Request == 0 {
		return nil, files
	}
	for _, r := range t.History {
		if r.Key != "" || !t.current(r) {
			continue
		}
		plan := c.reviewSummary(t, r)
		plan["ref"] = r.Ref
		if r.Reason != "" {
			plan["reason"] = excerpt(r.Reason, 300)
		}
		if r.OpenSpec == nil {
			plan["summary"] = excerpt(r.Spec, 480)
			return plan, files
		}
		plan["change"] = r.OpenSpec.Change
		docs := []object{}
		for _, f := range r.OpenSpec.Files {
			files[f.Path] = f.Body
			doc := object{"path": f.Path, "sha256": textDigest(f.Body)}
			switch {
			case strings.HasSuffix(f.Path, "/proposal.md"):
				body := f.Body
				if _, text, ok := strings.Cut(body, "\n---\n"); ok && strings.HasPrefix(body, "---\n") {
					body = text
				}
				plan["summary"] = excerpt(body, 480)
			case strings.HasPrefix(f.Path, "docs/adr/"):
				name := strings.TrimPrefix(f.Path, "docs/adr/")
				if strings.HasPrefix(name, "ADR-") && len(name) >= 8 {
					doc["current"] = "adr show " + name[:8]
				}
			case f.Path == "openspec/architecture.yaml":
				doc["current"] = "arch trace"
			default:
				if _, rest, ok := strings.Cut(f.Path, "/specs/"); ok {
					capability, _, _ := strings.Cut(rest, "/")
					doc["current"] = "spec show " + capability
				}
			}
			docs = append(docs, doc)
		}
		plan["snapshot"] = docs
		return plan, files
	}
	return object{"available": false, "request": t.Request}, files
}

func resolveContextRepoRoot(s state, t task, git object) (string, string) {
	var root string
	if checkout, ok := git["checkout"].(object); ok && checkout != nil {
		if r, ok := checkout["root"].(string); ok {
			root = strings.TrimSpace(r)
		}
	}
	if root == "" && t.Repo != "" {
		root = strings.TrimSpace(s.Repos[t.Repo].Path)
	}
	gitHead, _ := git["head"].(string)
	return root, strings.TrimSpace(gitHead)
}

func resolveMaterialUpdatedAt(ctx context.Context, repoRoot, gitHead string, mats []openspec.Material) map[string]time.Time {
	if repoRoot == "" || len(mats) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(mats))
	var paths []string
	addPath := func(p string) {
		p = strings.TrimSpace(strings.TrimPrefix(strings.TrimSuffix(p, "/"), "./"))
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		paths = append(paths, p)
	}
	for _, m := range mats {
		if m.Path != "" {
			addPath(m.Path)
		}
		if m.Kind == "component" {
			for _, c := range m.Code {
				addPath(c)
			}
			addPath("openspec/architecture.yaml")
		}
	}
	if len(paths) == 0 {
		return nil
	}
	out := make(map[string]time.Time, len(paths))
	for _, rel := range paths {
		if info, err := os.Stat(filepath.Join(repoRoot, filepath.FromSlash(rel))); err == nil {
			out[rel] = info.ModTime()
			continue
		}
		if gitHead == "" {
			continue
		}
		if ts, ok := gitFileCommitTime(ctx, repoRoot, gitHead, rel); ok {
			out[rel] = ts
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func gitFileCommitTime(ctx context.Context, repoRoot, gitHead, relPath string) (time.Time, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	tCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tCtx, "git", "-C", repoRoot, "log", "-1", "--format=%cI", gitHead, "--", relPath)
	raw, err := cmd.Output()
	if err != nil {
		return time.Time{}, false
	}
	ts, err := time.Parse(time.RFC3339, strings.TrimSpace(string(raw)))
	if err != nil {
		return time.Time{}, false
	}
	return ts, true
}

func contextMaterialScope(t task, focus *part) ([]string, []part, bool) {
	if focus != nil {
		return focus.Paths, []part{*focus}, true
	}
	var paths []string
	for _, p := range t.Parts {
		paths = append(paths, p.Paths...)
	}
	return paths, t.Parts, false
}

func currentPlanBundle(t task) *openspec.Bundle {
	if planRev := currentPlanReview(t); planRev != nil {
		return planRev.OpenSpec
	}
	return nil
}

func mergeContextMaterials(deskHints []deskMaterialHint, catMats []openspec.Material) ([]openspec.Material, map[string]object) {
	selected := make([]openspec.Material, 0, contextMaterialsLimit)
	extraByKey := make(map[string]object, len(deskHints))
	deskTake := min(len(deskHints), contextMaterialsLimit)
	if len(catMats) > 0 {
		deskTake = min(len(deskHints), max(2, contextMaterialsLimit-len(catMats)))
	}
	for _, h := range deskHints[:deskTake] {
		selected = append(selected, h.material)
		extraByKey[h.material.Kind+":"+h.material.ID] = h.extra
	}
	for _, m := range catMats {
		if len(selected) >= contextMaterialsLimit {
			break
		}
		selected = append(selected, m)
	}
	return selected, extraByKey
}

func listLocalVikingEntries(absRoot, dirPath, scope string, recursive bool) ([]vikingBrowseEntry, error) {
	const maxTreeDepth, maxTreeNodes = 8, 1000
	entries := []vikingBrowseEntry{}
	var walk func(cur string, depth int) error
	walk = func(cur string, depth int) error {
		items, err := os.ReadDir(cur)
		if err != nil {
			return err
		}
		for _, it := range items {
			if len(entries) >= maxTreeNodes {
				return nil
			}
			full := filepath.Join(cur, it.Name())
			rel, err := filepath.Rel(absRoot, full)
			slash := filepath.ToSlash(rel)
			if err != nil || !filepath.IsLocal(rel) || checkLocalVikingRelPath(slash) != nil || (recursive && it.Name() == "node_modules") {
				continue
			}
			resolved, err := filepath.EvalSymlinks(full)
			if err != nil {
				continue
			}
			resRel, err := filepath.Rel(absRoot, resolved)
			st, stErr := os.Stat(resolved)
			if err != nil || !filepath.IsLocal(resRel) || checkLocalVikingRelPath(filepath.ToSlash(resRel)) != nil || stErr != nil {
				continue
			}
			entryURI := scope + slash
			if st.IsDir() {
				entryURI += "/"
			}
			entries = append(entries, vikingBrowseEntry{URI: entryURI, Name: it.Name(), IsDir: st.IsDir()})
			if recursive && st.IsDir() && depth < maxTreeDepth {
				if err := walk(resolved, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(dirPath, 0); err != nil {
		return nil, errors.New("не удалось прочитать каталог локального репозитория")
	}
	slices.SortFunc(entries, func(a, b vikingBrowseEntry) int { return strings.Compare(a.URI, b.URI) })
	return entries, nil
}

func formatLocalDirTier(cleanRel string, entries []vikingBrowseEntry, isAbstract bool) string {
	label := cleanRel
	if label == "" {
		label = "/"
	}
	header := fmt.Sprintf("Directory %s (%d entries)", label, len(entries))
	if isAbstract || len(entries) == 0 {
		return header
	}
	var b strings.Builder
	b.WriteString(header)
	for _, e := range entries[:min(len(entries), 50)] {
		b.WriteString("\n- " + e.Name)
		if e.IsDir {
			b.WriteByte('/')
		}
	}
	if len(entries) > 50 {
		fmt.Fprintf(&b, "\n... (+%d more)", len(entries)-50)
	}
	return b.String()
}

func formatLocalVikingTiers(relPath, content string) (string, string) {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	start := 0
	if len(lines) >= 2 && strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < min(len(lines), 40); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				start = i + 1
				break
			}
		}
	}
	var title, first string
	var outline []string
	inFence, sectionLines := false, 0
	for _, raw := range lines[start:] {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence || line == "" || line == "---" || line == "***" {
			continue
		}
		if strings.HasPrefix(line, "#") && strings.Contains(line, " ") {
			if title == "" && strings.HasPrefix(line, "# ") {
				title = strings.TrimSpace(strings.TrimPrefix(line, "# "))
			}
			outline, sectionLines = append(outline, line), 0
			continue
		}
		if first == "" {
			first = line
		}
		if sectionLines < 2 && len(outline) < 40 {
			outline = append(outline, line)
			sectionLines++
		}
	}
	if title == "" {
		title = relPath
	}
	absText := title
	if first != "" && !strings.HasPrefix(strings.ToLower(first), strings.ToLower(title)) {
		absText = title + " — " + first
	} else if first != "" {
		absText = first
	}
	ovText := strings.Join(outline, "\n")
	if ovText == "" {
		ovText = absText
	}
	return excerpt(absText, 280), excerpt(ovText, 2000)
}
