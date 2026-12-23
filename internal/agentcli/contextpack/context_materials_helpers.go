package contextpack

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/openspec"
)

func contextSourceHints(c deskclient.Client, s state, t task, parts []part) []deskMaterialHint {
	var out []deskMaterialHint
	seen := map[string]bool{}
	for _, p := range parts {
		if p.Source == 0 {
			continue
		}
		key := fmt.Sprintf("%s:%d", p.Key, p.Source)
		if seen[key] {
			continue
		}
		seen[key] = true
		mat := openspec.Material{
			Kind:    "source",
			ID:      fmt.Sprintf("source-%d", p.Source),
			Title:   fmt.Sprintf("Источник #%d", p.Source),
			Reason:  fmt.Sprintf("закреплённый источник для части %s", p.Key),
			Version: "unavailable",
			Open:    fmt.Sprintf("show %s", t.Key()),
			Pinned:  true,
		}
		available := false
		bodyBytes := 0
		hasBody := false
		for _, src := range s.Data.Sources {
			if src.ID != p.Source {
				continue
			}
			available = true
			if trimmedBody := strings.TrimSpace(src.Body); trimmedBody != "" {
				bodyBytes = len(trimmedBody)
				hasBody = true
			}
			if strings.TrimSpace(src.Title) != "" {
				mat.Title = excerpt(src.Title, 140)
			}
			switch {
			case src.Revision != "" && src.Digest != "":
				mat.Version = fmt.Sprintf("source rev %s (%s)", src.Revision, ShortRef(src.Digest))
			case src.Revision != "":
				mat.Version = fmt.Sprintf("source rev %s", src.Revision)
			case src.Digest != "":
				mat.Version = fmt.Sprintf("source %s", ShortRef(src.Digest))
			default:
				mat.Version = fmt.Sprintf("source #%d", src.ID)
			}
			break
		}
		out = append(out, deskMaterialHint{
			material:  mat,
			extra:     object{"part": p.Key, "available": available},
			bodyBytes: bodyBytes,
			hasBody:   hasBody,
		})
	}
	return out
}

func contextEvidence(c deskclient.Client, t task, git object, focus *part) []object {
	gitStatusByPart := map[string]string{}
	if commits, ok := git["commits"].([]object); ok {
		for _, row := range commits {
			partName, _ := row["part"].(string)
			status, _ := row["status"].(string)
			if partName != "" && status != "" {
				gitStatusByPart[partName] = status
			}
		}
	}

	var targets []part
	if focus != nil {
		targets = []part{*focus}
	} else {
		for _, p := range t.Parts {
			if p.State == "review" || p.State == "accepted" || p.Request > 0 {
				targets = append(targets, p)
			}
		}
	}

	evidence := []object{}
	for _, p := range targets {
		var rev *review
		for i := range t.History {
			r := &t.History[i]
			if r.Key == p.Key && r.ID == p.Request && t.Current(*r) {
				rev = r
				break
			}
		}
		if rev != nil {
			sha := rev.Commits[t.Repo]
			if sha == "" {
				sha = p.Commits[t.Repo]
			}
			status := rev.Decision
			reason := fmt.Sprintf("записанная подача результата и решение приёмки части %s", p.Key)
			if status == "" {
				status = "pending"
				reason = fmt.Sprintf("записанная подача результата части %s (ожидает приёмки)", p.Key)
			}
			ver := fmt.Sprintf("plan v%d, review #%d", rev.Plan, rev.ID)
			if sha != "" {
				ver += ", git:" + ShortRef(sha)
			}
			item := object{
				"kind":    "evidence",
				"part":    p.Key,
				"request": rev.ID,
				"title":   fmt.Sprintf("Подача %s (#review-%d)", p.Key, rev.ID),
				"status":  status,
				"reason":  reason,
				"version": ver,
				"open":    fmt.Sprintf("review %d", rev.ID),
				"url":     c.Link("review", rev.ID),
			}
			if strings.TrimSpace(rev.Body) != "" {
				item["report"] = excerpt(rev.Body, 240)
			}
			if strings.TrimSpace(rev.Reason) != "" {
				item["decision_reason"] = excerpt(rev.Reason, 200)
			}
			if sha != "" {
				item["commit"] = sha
			}
			if strings.TrimSpace(rev.Proof) != "" {
				item["git_proof"] = rev.Proof
			}
			if gs := gitStatusByPart[p.Key]; gs != "" {
				item["git_status"] = gs
			}
			evidence = append(evidence, item)
			continue
		}
		if sha := p.Commits[t.Repo]; sha != "" {
			item := object{
				"kind":    "evidence",
				"part":    p.Key,
				"title":   fmt.Sprintf("Коммит %s (%s)", p.Key, ShortRef(sha)),
				"status":  p.State,
				"commit":  sha,
				"reason":  fmt.Sprintf("записанный коммит части %s", p.Key),
				"version": "git:" + ShortRef(sha),
				"open":    fmt.Sprintf("show %s", t.Key()),
			}
			if gs := gitStatusByPart[p.Key]; gs != "" {
				item["git_status"] = gs
			}
			evidence = append(evidence, item)
		}
	}
	return evidence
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

func materialMetaKey(m openspec.Material) string {
	return m.Kind + ":" + m.ID + ":" + m.Reason
}

func mergeContextMaterials(deskHints []deskMaterialHint, catMats []openspec.Material) ([]openspec.Material, map[string]deskMaterialMeta) {
	selected := make([]openspec.Material, 0, ContextMaterialsLimit)
	metaByKey := make(map[string]deskMaterialMeta, len(deskHints))
	deskTake := min(len(deskHints), ContextMaterialsLimit)
	if len(catMats) > 0 {
		deskTake = min(len(deskHints), max(2, ContextMaterialsLimit-len(catMats)))
	}
	for _, h := range deskHints[:deskTake] {
		selected = append(selected, h.material)
		metaByKey[materialMetaKey(h.material)] = deskMaterialMeta{
			extra:     h.extra,
			bodyBytes: h.bodyBytes,
			hasBody:   h.hasBody,
		}
	}
	for _, m := range catMats {
		if len(selected) >= ContextMaterialsLimit {
			break
		}
		selected = append(selected, m)
	}
	return selected, metaByKey
}
