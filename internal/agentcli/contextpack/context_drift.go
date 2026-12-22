package contextpack

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/workflow"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

type SourceDriftInfo struct {
	Bound   source
	Found   bool
	Latest  source
	HasNew  bool
	Changes []string
}

func sourceVersionRef(src source) object {
	ref := object{"id": src.ID, "revision": src.Revision, "digest": src.Digest}
	if src.Title != "" {
		ref["title"] = src.Title
	}
	return ref
}

func sourceNewer(cand, base source) bool {
	if cand.ID == base.ID {
		return false
	}
	cRev, cErr := strconv.ParseInt(strings.TrimSpace(cand.Revision), 10, 64)
	bRev, bErr := strconv.ParseInt(strings.TrimSpace(base.Revision), 10, 64)
	if cErr == nil && bErr == nil && cRev != bRev {
		return cRev > bRev
	}
	return cand.ID > base.ID
}

func latestSourceRevision(sources []source, bound source) (source, bool) {
	if bound.ObjectKey == "" {
		return source{}, false
	}
	best := bound
	for _, cand := range sources {
		if cand.ObjectKey != bound.ObjectKey || cand.SourceID != bound.SourceID {
			continue
		}
		if sourceNewer(cand, best) {
			best = cand
		}
	}
	if best.ID == bound.ID {
		return source{}, false
	}
	return best, true
}

func ProjectSources(c deskclient.Client, s state, t task) ([]object, []object, map[string]SourceDriftInfo) {
	var pins []object
	var diffs []object
	byPart := map[string]SourceDriftInfo{}
	var changeSlug string
	if bundle, _ := TaskApprovedOpenSpec(t); bundle != nil {
		changeSlug = bundle.Change
	}
	for _, p := range t.Parts {
		if p.Source == 0 {
			continue
		}
		pin := object{"part": p.Key, "id": p.Source, "available": false}
		info := SourceDriftInfo{}
		for _, src := range s.Data.Sources {
			if src.ID == p.Source {
				info.Bound = src
				info.Found = true
				pin["revision"], pin["digest"], pin["available"] = src.Revision, src.Digest, true
				pin["source_version"] = sourceVersionRef(src)
				if src.SourceID != "" {
					pin["source_id"] = src.SourceID
				}
				if src.ObjectKey != "" {
					pin["object_key"] = src.ObjectKey
				}
				if src.Title != "" {
					pin["title"] = src.Title
				}
				if latest, hasNew := latestSourceRevision(s.Data.Sources, src); hasNew {
					info.Latest = latest
					info.HasNew = true
					info.Changes = openspec.DiffSummary(src.Body, latest.Body)
					pin["newer_available"] = true
					pin["part_state"] = p.State
					pin["latest"] = sourceVersionRef(latest)
					if t.Request > 0 {
						pin["plan_url"] = c.Link("review", t.Request)
					}
					pin["replan"] = ReplanHint(s, t, []string{p.Key}, changeSlug)
					diff := object{
						"part":           p.Key,
						"part_state":     p.State,
						"source_version": sourceVersionRef(src),
						"latest":         sourceVersionRef(latest),
						"changes":        info.Changes,
					}
					if src.SourceID != "" {
						diff["source_id"] = src.SourceID
					}
					if src.ObjectKey != "" {
						diff["object_key"] = src.ObjectKey
					}
					if src.Title != "" {
						diff["title"] = src.Title
					}
					diffs = append(diffs, diff)
				}
				break
			}
		}
		byPart[p.Key] = info
		pins = append(pins, pin)
	}
	return pins, diffs, byPart
}

func TaskApprovedOpenSpec(t task) (*openspec.Bundle, int64) {
	if t.Request == 0 || t.Verdict != "approve" {
		return nil, 0
	}
	for _, r := range t.History {
		if r.Key != "" || !t.Current(r) {
			continue
		}
		return r.OpenSpec, r.ID
	}
	return nil, 0
}

func ContextDrift(c deskclient.Client, s state, t task, checkout object) (object, string) {
	bundle, _ := TaskApprovedOpenSpec(t)
	pins, sourceDiffs, sourceByPart := ProjectSources(c, s, t)
	pathDriftsByPart := checkTaskCodePathDrift(c.Origin, s, t)
	if bundle == nil && len(pins) == 0 && len(pathDriftsByPart) == 0 {
		return nil, ""
	}

	worktreeObj, wtDrift := compareWorktreeDrift(bundle, checkout)
	scopes := make([]openspec.PartScope, 0, len(t.Parts))
	for _, p := range t.Parts {
		scopes = append(scopes, openspec.PartScope{Key: p.Key, Paths: p.Paths})
	}
	partDrifts := wtDrift.MapParts(scopes)

	changeSlug := ""
	if bundle != nil {
		changeSlug = bundle.Change
	}
	partSummaries, affectedParts, unaffectedParts, preserveAccepted := summarizePartDrifts(s, t, partDrifts, sourceByPart, pathDriftsByPart, changeSlug)

	sourcesObj := object{"status": "none"}
	if len(pins) > 0 {
		if len(sourceDiffs) > 0 {
			sourcesObj = object{"status": "outdated", "differences": sourceDiffs}
		} else {
			sourcesObj = object{"status": "clean"}
		}
	}

	hasPathDrift := len(pathDriftsByPart) > 0
	drifted := wtDrift.Drifted || len(sourceDiffs) > 0 || hasPathDrift
	out := object{
		"drifted":  drifted,
		"worktree": worktreeObj,
		"sources":  sourcesObj,
	}
	if hasPathDrift {
		out["plan_path_drift"] = buildCodePathDriftObject(t, pathDriftsByPart)
	}
	if t.Request > 0 {
		out["plan_url"] = c.Link("review", t.Request)
	}
	if t.Plan > 0 {
		out["plan"] = t.Plan
	}
	if changeSlug != "" {
		out["change"] = changeSlug
	}
	if len(partSummaries) > 0 {
		out["parts"] = partSummaries
	}

	var topWarning string
	if drifted {
		if len(affectedParts) > 0 {
			out["affected_parts"] = affectedParts
		}
		if len(unaffectedParts) > 0 {
			out["unaffected_parts"] = unaffectedParts
		}
		msg := replanMessage(affectedParts, preserveAccepted, wtDrift.Drifted, len(sourceDiffs) > 0, hasPathDrift)
		proposal := object{
			"action":  "replan",
			"command": ReplanHint(s, t, affectedParts, changeSlug),
			"message": msg,
		}
		if len(affectedParts) > 0 {
			proposal["affected_parts"] = affectedParts
		}
		if len(preserveAccepted) > 0 {
			proposal["preserve_accepted"] = preserveAccepted
		}
		if t.Request > 0 {
			proposal["plan_url"] = c.Link("review", t.Request)
		}
		out["proposal"] = proposal
		topWarning = msg
	}
	return out, topWarning
}

func checkTaskCodePathDrift(origin string, s state, t task) map[string][]gitcheck.PathDrift {
	if workflow.IsRemoteOrigin(origin) {
		cwd, _ := os.Getwd()
		s = workflow.ResolveStateForRemote(s, cwd, true)
	}
	if t.Repo == "" || s.Repos[t.Repo].Path == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	headCache := targetHeadCache{}
	byPart := map[string][]gitcheck.PathDrift{}
	for _, p := range t.Parts {
		if p.State == "accepted" || len(p.Paths) == 0 {
			continue
		}
		sb := workflow.StackBaseForPart(ctx, s, t, p)
		if reason := workflow.CheckPartPathDrift(ctx, s, t, p, sb, headCache); reason != nil && len(reason.Drifts) > 0 {
			byPart[p.Key] = reason.Drifts
		}
	}
	if len(byPart) == 0 {
		return nil
	}
	return byPart
}

func buildCodePathDriftObject(t task, byPart map[string][]gitcheck.PathDrift) object {
	var parts []object
	var all []gitcheck.PathDrift
	for _, p := range t.Parts {
		drifts := byPart[p.Key]
		if len(drifts) == 0 {
			continue
		}
		parts = append(parts, object{
			"part":    p.Key,
			"drifts":  drifts,
			"summary": workflow.FormatPathDriftList(drifts),
		})
		all = append(all, drifts...)
	}
	return object{
		"status": "drifted",
		"parts":  parts,
		"drifts": all,
	}
}

func compareWorktreeDrift(bundle *openspec.Bundle, checkout object) (object, openspec.Drift) {
	worktreeObj := object{"checked": false, "status": "no_openspec"}
	if bundle == nil {
		return worktreeObj, openspec.Drift{}
	}
	root, _ := checkout["root"].(string)
	if root == "" {
		worktreeObj["status"] = "unavailable"
		worktreeObj["warning"] = "Рабочая копия недоступна: сравнение снимка OpenSpec с файлами рабочей копии не выполнено."
		return worktreeObj, openspec.Drift{}
	}
	d, err := bundle.CompareWorktree(root)
	if err != nil {
		worktreeObj["status"] = "unavailable"
		worktreeObj["warning"] = "Не удалось сверить снимок OpenSpec с рабочей копией: " + err.Error()
		return worktreeObj, openspec.Drift{}
	}
	worktreeObj["checked"] = true
	if !d.Drifted {
		worktreeObj["status"] = "clean"
		return worktreeObj, d
	}
	worktreeObj["status"] = "drifted"
	worktreeObj["differences"] = d.Differences
	if len(d.Capabilities) > 0 {
		worktreeObj["capabilities"] = d.Capabilities
	}
	if len(d.Components) > 0 {
		worktreeObj["components"] = d.Components
	}
	if len(d.CodePaths) > 0 {
		worktreeObj["code_paths"] = d.CodePaths
	}
	return worktreeObj, d
}

func summarizePartDrifts(s state, t task, partDrifts []openspec.PartDrift, sourceByPart map[string]SourceDriftInfo, pathDriftsByPart map[string][]gitcheck.PathDrift, changeSlug string) ([]object, []string, []string, []string) {
	var affectedParts []string
	var unaffectedParts []string
	var preserveAccepted []string
	partSummaries := make([]object, 0, len(t.Parts))

	for i, p := range t.Parts {
		wtPart := partDrifts[i]
		srcInfo, hasSrc := sourceByPart[p.Key]
		srcDrifted := hasSrc && srcInfo.HasNew
		pathDrifts := pathDriftsByPart[p.Key]
		pathDrifted := len(pathDrifts) > 0
		driftedPart := wtPart.Drifted || srcDrifted || pathDrifted

		row := object{"key": p.Key, "state": p.State, "drifted": driftedPart}
		if wtPart.Drifted {
			row["worktree_drifted"] = true
			if len(wtPart.Files) > 0 {
				row["files"] = wtPart.Files
			}
			if len(wtPart.Capabilities) > 0 {
				row["capabilities"] = wtPart.Capabilities
			}
			if len(wtPart.Components) > 0 {
				row["components"] = wtPart.Components
			}
		}
		if hasSrc && srcInfo.Found {
			row["source_version"] = sourceVersionRef(srcInfo.Bound)
			if srcDrifted {
				row["source_drifted"] = true
				row["latest_source"] = sourceVersionRef(srcInfo.Latest)
			}
		}
		if pathDrifted {
			row["path_drifted"] = true
			row["path_drifts"] = pathDrifts
		}
		if driftedPart {
			affectedParts = append(affectedParts, p.Key)
			if pathDrifted && !wtPart.Drifted && !srcDrifted {
				row["proposal"] = workflow.FormatPathDriftMessage(t, p, s.Data.Rev, pathDrifts)
			} else {
				row["proposal"] = fmt.Sprintf("Пересмотрите часть %s через новый план (%s)", p.Key, ReplanHint(s, t, []string{p.Key}, changeSlug))
			}
		} else {
			unaffectedParts = append(unaffectedParts, p.Key)
			if p.State == "accepted" {
				preserveAccepted = append(preserveAccepted, p.Key)
			}
		}
		partSummaries = append(partSummaries, row)
	}
	return partSummaries, affectedParts, unaffectedParts, preserveAccepted
}

func ReplanHint(s state, t task, affected []string, change string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "plan %s -rev %d", t.Key(), s.Data.Rev)
	if change != "" {
		fmt.Fprintf(&b, " -change %s", change)
	}
	for _, key := range affected {
		fmt.Fprintf(&b, " -impact %s", key)
	}
	b.WriteString(" -replace")
	return b.String()
}

func replanMessage(affected, preserveAccepted []string, hasWorktree, hasSource, hasPathDrift bool) string {
	var reasons []string
	if hasWorktree {
		reasons = append(reasons, "расхождение OpenSpec с утверждённым снимком")
	}
	if hasSource {
		reasons = append(reasons, "доступна новая редакция привязанного источника")
	}
	if hasPathDrift {
		reasons = append(reasons, "дрейф кодовых путей плана (файлы переименованы или удалены)")
	}
	reason := strings.Join(reasons, " и ")
	var b strings.Builder
	fmt.Fprintf(&b, "Обнаружено: %s.", reason)
	if len(affected) > 0 {
		fmt.Fprintf(&b, " Пересмотрите затронутые части (%s) через новый план с -impact.", strings.Join(affected, ", "))
	} else {
		b.WriteString(" Сверьте изменения с утверждённым планом до сдачи результата.")
	}
	if len(preserveAccepted) > 0 {
		fmt.Fprintf(&b, " Приёмка незатронутых частей (%s) сохраняется.", strings.Join(preserveAccepted, ", "))
	}
	return b.String()
}
