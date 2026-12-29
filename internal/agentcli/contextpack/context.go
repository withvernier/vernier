package contextpack

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"go.yaml.in/yaml/v3"

	"vernier/internal/agentcli/contextdelta"
	"vernier/internal/agentcli/delivery"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/workflow"
	"vernier/internal/i18n"
	"vernier/internal/openspec"
)

type ContextDeps struct {
	ProjectNext func(deskclient.State, deskclient.Task, deskclient.Object) (deskclient.Object, error)
	Show        func(deskclient.State, deskclient.Task) deskclient.Object
}

type ContextOptions struct {
	Task       string
	Since      string
	Search     string
	Part       string
	Tier       string
	WithCursor bool
}

func RunTaskContext(ctx context.Context, c deskclient.Client, deps ContextDeps, opts ContextOptions) (deskclient.Object, error) {
	key := strings.TrimSpace(opts.Task)
	if key != "" && !deskclient.TaskKey.MatchString(key) {
		return nil, errors.New(deskclient.UsageText)
	}
	tierRaw := opts.Tier
	if tierRaw == "" {
		tierRaw = openspec.TierAuto
	}
	tier, err := openspec.ParseTier(tierRaw)
	if err != nil {
		return nil, err
	}
	s, err := c.ReadSummary(ctx)
	if err != nil {
		return nil, err
	}
	hydrated := false
	if key != "" {
		if _, lerr := s.Lookup(key); lerr != nil {
			if hs, _, herr := c.HydrateTaskFromSummary(ctx, s, key, true); herr == nil {
				s = hs
				hydrated = true
			}
		}
	}
	t, checkout, choices, err := ContextTask(c, ctx, s, key)
	if err != nil {
		return nil, err
	}
	if choices != nil {
		if opts.Search != "" {
			return object{"project": s.Project, "rev": s.Data.Rev, "mode": "search", "search": contextSearchResult(c, ctx, opts.Search)}, nil
		}
		return object{"project": s.Project, "rev": s.Data.Rev, "next": "select_task", "choices": choices}, nil
	}
	if !hydrated {
		hs, ht, herr := c.HydrateTaskFromSummary(ctx, s, t.Key(), true)
		if herr != nil {
			return nil, herr
		}
		s, t = hs, ht
	}

	step, err := deps.ProjectNext(s, t, checkout)
	if err != nil {
		return nil, err
	}
	if checkout == nil && t.Repo != "" && s.Project != "" {
		step["checkout_warning"] = "Рабочая копия не подтверждена. Перед записью проверьте next и check-write."
		if step["next"] == "prepare_result" {
			step["next"] = "inspect"
		}
	}
	focus, otherParts, err := FocusPart(t, step, opts.Part)
	if err != nil {
		return nil, err
	}
	// Keep the action and its restrictions visible even for an empty delta.
	delete(step, "parts")
	delete(step, "checkout")
	pins := step["sources"]
	delete(step, "sources")
	show := deps.Show(s, t)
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
	plan, files := ContextPlan(c, t)
	work["plan"] = plan
	if len(t.Handoffs) > 0 {
		work["handoffs"] = t.Handoffs
	}
	if drift, driftWarning := ContextDrift(c, s, t, checkout); drift != nil {
		work["drift"] = drift
		if driftWarning != "" {
			step["drift_warning"] = driftWarning
		}
	}
	letters := ContextLetters(c, s, t)
	if compactL0 {
		letters = compactL0Letters(s, t, letters)
	} else {
		expandPrimaryTaskLetter(s, t, letters, false)
	}
	git, snap, gitLib, gitVersion, catalogWarning := contextGit(ctx, c.Origin, s, t, checkout, files)
	attachContextBranchMismatch(step, git, s, t)
	if warning := divergenceWarning(git); warning != "" {
		step["divergence_warning"] = warning
	}
	materials := ContextMaterialsWithOptions(c, ctx, s, t, step, git, gitLib, gitVersion, catalogWarning, focus, otherParts, MaterialsOptions{
		Tier: tier,
	})
	if chronicleL0 := fetchChronicleL0ForContext(ctx, c, t.Key(), collectContextFocusPaths(t, focus)); len(chronicleL0) > 0 {
		if materials == nil {
			materials = object{}
		}
		materials["chronicle_l0"] = chronicleL0
	}
	if holdFacts := BuildHoldReleaseFacts(t, focus); len(holdFacts) > 0 {
		materials = AppendHoldReleaseFacts(materials, holdFacts)
	}
	scope := delivery.Scope(c, s, "context-v1/"+t.Key()+"/"+t.ID)
	applyContextPacket(step, scope, opts, s.Data.Rev, compactL0, work, letters, git, snap, materials, contextLanguages(s, t, git, workflow.IsRemoteOrigin(c.Origin)))

	if opts.Search != "" {
		step["search"] = contextSearchResult(c, ctx, opts.Search)
	}
	return step, nil
}

func contextLanguages(s state, t task, git object, remote bool) *ContextLanguages {
	repoPath, _ := resolveContextRepoRoot(s, t, git)
	if remote {
		checkout, _ := asObject(git["checkout"])
		repoPath, _ = checkout["root"].(string)
	} else if repoPath == "" && t.Repo == "" {
		repoPath = strings.TrimSpace(s.Repos[s.Project].Path)
	}
	if repoPath == "" {
		return nil
	}
	root, err := os.OpenRoot(repoPath)
	if err != nil {
		return nil
	}
	defer root.Close()
	const path = ".vernier/policy.yaml"
	const maxBytes = 1 << 20
	info, err := root.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return nil
	}
	f, err := root.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || len(raw) > maxBytes {
		return nil
	}
	var policy struct {
		Languages struct {
			Document      string `yaml:"document"`
			Communication string `yaml:"communication"`
			Enforce       string `yaml:"enforce"`
		} `yaml:"languages"`
	}
	if err := yaml.Unmarshal(raw, &policy); err != nil {
		return nil
	}
	doc, _ := i18n.MatchLocale(policy.Languages.Document)
	comm, _ := i18n.MatchLocale(policy.Languages.Communication)
	enforce := strings.ToLower(strings.TrimSpace(policy.Languages.Enforce))
	if enforce != "warn" && enforce != "block" {
		enforce = "off"
	}
	return &ContextLanguages{DocumentLanguage: doc, CommunicationLanguage: comm, Enforce: enforce}
}

func applyContextPacket(step object, scope string, opts ContextOptions, rev int64, compactL0 bool, work object, letters []object, git object, snap FileSnapshot, materials object, languages ...*ContextLanguages) {
	OrderContextMaterials(materials)
	packet := ContextPacket{
		Work:      work,
		Letters:   letters,
		Git:       git,
		Materials: materials,
	}
	if len(languages) > 0 {
		packet.Languages = languages[0]
	}
	packet.PromptCache = ComputePromptPrefixMeta(packet)
	ContextChanges(step, scope, opts.Since, rev, packet.Work, packet.Letters, packet.Git, snap, packet.Materials)
	if compactL0 && !opts.WithCursor && opts.Since == "" {
		delete(step, "cursor")
	}
	if packet.PromptCache != nil {
		step["prompt_cache"] = packet.PromptCache
	}
	if packet.Languages != nil {
		step["languages"] = packet.Languages
	}
	if includedMaterials, ok := asObject(step["materials"]); ok {
		if ch, ok := includedMaterials["chronicle_l0"]; ok && ch != nil {
			step["chronicle_l0"] = ch
		}
		if holdFacts := extractHoldReleaseFacts(includedMaterials); len(holdFacts) > 0 {
			step["hold_facts"] = holdFacts
		}
	}
}

func collectContextFocusPaths(t task, focus *part) []string {
	if focus != nil && len(focus.Paths) > 0 {
		return focus.Paths
	}
	var out []string
	for _, p := range t.Parts {
		out = append(out, p.Paths...)
	}
	return out
}

// ContextChanges augments the CLI action with the sections updated since the supplied cursor.
func ContextChanges(out deskclient.Object, scope, since string, rev int64, work deskclient.Object, letters []deskclient.Object, git deskclient.Object, snap FileSnapshot, materials deskclient.Object) {
	snapshot := contextdelta.Snapshot[deskclient.Object]{
		Rev: rev, Work: work, Letters: letters, Git: git, Materials: materials,
		FileScope: snap.Scope, Files: snap.Files,
	}
	snapshot.Apply(out, scope, since)
}

func contextSearchResult(c deskclient.Client, ctx context.Context, query string) object {
	resp, err := c.SearchDiagnostics(ctx, query)
	if err != nil {
		return object{
			"available": false,
			"status":    "index_unavailable",
			"reason":    "Не удалось выполнить поиск: сервис поиска недоступен.",
			"hits":      []object{},
		}
	}
	return deskclient.FormatSearchObject(resp, 5, true)
}

const (
	primaryTaskLetterMaxRunes   = 4000
	primaryTaskLetterL0MaxRunes = 600
)

// Match both the physical worktree and its active branch. A title is never a binding.
func ContextTask(c deskclient.Client, ctx context.Context, s state, key string) (task, object, []object, error) {
	var checkout object
	remote := workflow.IsRemoteOrigin(c.Origin)
	if repo := s.Repos[s.Project]; s.Project != "" && (remote || repo.Path != "") {
		if cwd, err := os.Getwd(); err == nil {
			if remote {
				checkout, _ = workflow.InspectLocalCheckout(ctx, cwd)
			} else {
				checkout, _ = workflow.InspectCheckout(ctx, repo.Path, cwd)
			}
		}
	}
	activeBranch := effectiveActiveBranch(s)
	inProject := func(t task) bool {
		return t.Repo == "" || s.Project == "" || t.Repo == s.Project
	}
	if key != "" {
		t, err := s.Lookup(key)
		if err != nil || !inProject(t) {
			return task{}, nil, nil, errors.New("задача не найдена в этом проекте")
		}
		return t, checkout, nil, nil
	}
	choices := []object{}
	var matches []task
	for _, t := range s.Data.Tasks {
		if strings.TrimSpace(t.TaskPrefix) == "" && strings.TrimSpace(s.TaskPrefix) != "" {
			t.TaskPrefix = s.TaskPrefix
		}
		if !inProject(t) || t.State == "evidence_complete" {
			continue
		}
		if t.Repo == "" || activeBranch == "" || t.Branch == activeBranch {
			choices = append(choices, object{"task": t.Key(), "title": t.Title, "url": c.Link("task", t.Number)})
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
			if r.Key == p.Key && r.ID == p.Request && t.Current(r) {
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
				if r.Key == p.Key && r.ID == p.Request && t.Current(r) {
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

func ContextPlan(c deskclient.Client, t task) (object, map[string]string) {
	files := map[string]string{}
	if t.Request == 0 {
		return nil, files
	}
	for _, r := range t.History {
		if r.Key != "" || !t.Current(r) {
			continue
		}
		plan := c.ReviewSummary(t, r)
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
